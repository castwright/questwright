package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/castwright/questwright/internal/pgtest"
	"github.com/castwright/questwright/internal/storetest"
	"github.com/castwright/questwright/store"
	"github.com/castwright/questwright/store/sqlite"
)

var ctx = context.Background()

func open(t testing.TB, url string) store.Store {
	t.Helper()
	s, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store { return open(t, pgtest.NewDB(t, "")) })
}

func TestScoped(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		return store.Scoped(open(t, pgtest.NewDB(t, "")), "alpha")
	})
}

func TestReopenKeepsEverything(t *testing.T) {
	db := pgtest.NewDB(t, "")
	s := open(t, db)
	_, e1 := s.Incr(ctx, "c", 4)
	_, e2 := s.HIncr(ctx, "h", "f", 6)
	_, e3 := s.ZIncr(ctx, "z", "m", 7)
	e4 := s.SetStr(ctx, "s", "v")
	e5 := s.ListPush(ctx, "l", "x", 3)
	if err := errors.Join(e1, e2, e3, e4, e5, s.Close()); err != nil {
		t.Fatal(err)
	}
	s = open(t, db)
	c, _ := s.Get(ctx, "c")
	h, _ := s.HGetAll(ctx, "h")
	z, _ := s.ZScore(ctx, "z", "m")
	str, _ := s.GetStr(ctx, "s")
	l, _ := s.ListRange(ctx, "l", 5)
	if got, want := fmt.Sprintf("%d %v %d %s %v", c, h, z, str, l), "4 map[f:6] 7 v [x]"; got != want {
		t.Errorf("after reopening: %s; want %s", got, want)
	}
}

// Two pools stand in for two servers. Every key starts out missing, so the
// first increments race to create it. The database defaults to a stricter
// isolation level, which would turn those races into errors.
func TestTwoPoolsLoseNothing(t *testing.T) {
	db := pgtest.NewDB(t, "")
	u, _ := url.Parse(db)
	pgtest.Exec(t, db, "ALTER DATABASE "+u.Path[1:]+" SET default_transaction_isolation = 'repeatable read'")
	pools := []store.Store{open(t, db), open(t, db)}
	const workers, rounds, keys = 4, 100, 5
	var wg sync.WaitGroup
	for _, s := range pools {
		for range workers {
			wg.Go(func() {
				for i := range rounds {
					k := fmt.Sprint(i % keys)
					_, e1 := s.Incr(ctx, "c"+k, 1)
					_, e2 := s.HIncr(ctx, "h", k, 1)
					_, e3 := s.ZIncr(ctx, "z", k, 1)
					e4 := s.ListPush(ctx, "l", k, 0)
					if err := errors.Join(e1, e2, e3, e4); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
	}
	wg.Wait()
	const want = 2 * workers * rounds / keys
	for i := range keys {
		k := fmt.Sprint(i)
		c, e1 := pools[0].Get(ctx, "c"+k)
		h, e2 := pools[1].HIncr(ctx, "h", k, 0)
		z, e3 := pools[0].ZScore(ctx, "z", k)
		if err := errors.Join(e1, e2, e3); err != nil || c != want || h != want || z != want {
			t.Errorf("key %s: counter %d, hash %d, score %d, %v; want %d each", k, c, h, z, err, want)
		}
	}
	if l, err := pools[1].ListRange(ctx, "l", 10_000); err != nil || len(l) != want*keys {
		t.Errorf("list has %d entries, %v; want %d", len(l), err, want*keys)
	}
}

// Two servers using one new key as different types: one of them gets it.
func TestOneTypePerKeyAcrossPools(t *testing.T) {
	db := pgtest.NewDB(t, "")
	a, b := open(t, db), open(t, db)
	for i := range 100 {
		k := fmt.Sprint("k", i)
		var e1, e2 error
		var wg sync.WaitGroup
		wg.Go(func() { _, e1 = a.HIncr(ctx, k, "f", 1) })
		wg.Go(func() { _, e2 = b.ZIncr(ctx, k, "m", 1) })
		wg.Wait()
		if (e1 == nil) == (e2 == nil) {
			t.Fatalf("%s: as a hash: %v; as a sorted set: %v; want exactly one error", k, e1, e2)
		}
	}
}

func TestManyOpenAnEmptyDatabaseAtOnce(t *testing.T) {
	for range 5 {
		db := pgtest.NewDB(t, "")
		var wg sync.WaitGroup
		for range 6 {
			wg.Go(func() {
				s, err := Open(ctx, db)
				if err != nil {
					t.Error(err)
					return
				}
				defer s.Close()
				if _, err := s.Incr(ctx, "opened", 1); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if n, err := open(t, db).Get(ctx, "opened"); n != 6 || err != nil {
			t.Errorf("opened = %d, %v; want 6", n, err)
		}
	}
}

func TestUpgrade(t *testing.T) {
	db := pgtest.NewDB(t, "")
	if err := open(t, db).SetStr(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	old := migrations
	t.Cleanup(func() { migrations = old })
	migrations = append(slices.Clone(old),
		`CREATE TABLE questwright.later (x int)`,
		`ALTER TABLE questwright.later ADD COLUMN y int`)

	var wg sync.WaitGroup
	for range 4 { // each step fails if it runs twice
		wg.Go(func() {
			s, err := Open(ctx, db)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			if v, err := s.GetStr(ctx, "k"); v != "v" || err != nil {
				t.Errorf("after the upgrade k = %q, %v", v, err)
			}
		})
	}
	wg.Wait()
	pgtest.Exec(t, db, `INSERT INTO questwright.later (x, y) VALUES (1, 2)`)

	migrations = old
	if _, err := Open(ctx, db); err == nil || !strings.Contains(err.Error(), "newer questwright") {
		t.Errorf("opening a newer schema: %v; want it refused", err)
	}
}

// A step that fails leaves the database as it was.
func TestFailedUpgradeChangesNothing(t *testing.T) {
	db := pgtest.NewDB(t, "")
	_ = open(t, db)
	old := migrations
	t.Cleanup(func() { migrations = old })
	migrations = append(slices.Clone(old), `CREATE TABLE questwright.half (x int); SELECT 1/0`)
	if _, err := Open(ctx, db); err == nil {
		t.Fatal("a broken upgrade succeeded")
	}
	migrations = old
	_ = open(t, db)
	pgtest.Exec(t, db, `CREATE TABLE questwright.half (x int)`) // fails if it was left behind
}

func TestSharesADatabaseButNotASchema(t *testing.T) {
	db := pgtest.NewDB(t, "")
	pgtest.Exec(t, db, `CREATE TABLE public.strs (mine int)`)
	if err := open(t, db).SetStr(ctx, "k", "v"); err != nil {
		t.Errorf("beside another program's tables: %v", err)
	}

	db = pgtest.NewDB(t, "")
	pgtest.Exec(t, db, `CREATE SCHEMA questwright CREATE TABLE questwright.theirs (x int)`)
	if _, err := Open(ctx, db); err == nil || !strings.Contains(err.Error(), "some other program's") {
		t.Errorf("somebody else's questwright schema: %v; want it refused", err)
	}
}

// Postgres won't take a NUL or invalid UTF-8 as text. The other stores take
// both, so this one has to as well: the same calls give the same answers.
func TestOddTextMatchesTheOtherStores(t *testing.T) {
	file, err := sqlite.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	odd := []string{"", "\x00", "a\x00b", "a\x00", "a", "\xff\xfe", "\xc3", "\xed\xa0\x80", `\x00`, `\000`, "é", "e\u0301", "\ufffd", "\n"}
	play := func(s store.Store) string {
		var out strings.Builder
		for _, x := range odd {
			e1 := s.SetStr(ctx, "s"+x, x)
			v, e2 := s.GetStr(ctx, "s"+x)
			_, e3 := s.Incr(ctx, "s"+x, 1) // none of these is a number
			n, e4 := s.Incr(ctx, "n"+x, 2)
			_, e5 := s.HIncr(ctx, "h", x, 3)
			_, e6 := s.ZIncr(ctx, "z", x, 4)
			e7 := s.ListPush(ctx, "l", x, 0)
			fmt.Fprintf(&out, "%q: %q %d %v %v\n", x, v, n, errors.Join(e1, e2, e4, e5, e6, e7), e3 != nil)
		}
		h, e1 := s.HGetAll(ctx, "h")
		z, e2 := s.ZTop(ctx, "z", 100)
		l, e3 := s.ListRange(ctx, "l", 100)
		fmt.Fprintf(&out, "%#v\n%#v\n%q\n%v", h, z, l, errors.Join(e1, e2, e3))
		return out.String()
	}
	want := play(store.NewMem())
	if got := play(file); got != want {
		t.Errorf("sqlite:\n%s\nmemory:\n%s", got, want)
	}
	if got := play(open(t, pgtest.NewDB(t, ""))); got != want {
		t.Errorf("postgres:\n%s\nmemory:\n%s", got, want)
	}
}

// Ties rank by bytes, in a database that sorts text by language and one whose
// text isn't even UTF-8.
func TestOrderIgnoresTheDatabase(t *testing.T) {
	names := []string{"bob", "Bob", "alice", "Zed", "émile", "eve", "_x", "a b", "ab", "a-c", "10", "9"}
	board := func(s store.Store) string {
		for _, n := range names {
			if _, err := s.ZIncr(ctx, "z", n, 1); err != nil {
				t.Fatal(err)
			}
		}
		top, err := s.ZTop(ctx, "z", 100)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(top)
	}
	want := board(store.NewMem())
	for _, options := range []string{
		`TEMPLATE template0 ENCODING 'UTF8' LC_COLLATE 'en_US.UTF-8' LC_CTYPE 'en_US.UTF-8'`,
		`TEMPLATE template0 ENCODING 'UTF8' LC_COLLATE 'C' LC_CTYPE 'C'`,
		`TEMPLATE template0 ENCODING 'LATIN1' LC_COLLATE 'C' LC_CTYPE 'C'`,
	} {
		db := pgtest.NewDB(t, options)
		if got := board(open(t, db)); got != want {
			t.Errorf("%s:\n got %s\nwant %s", options, got, want)
		}
		if strings.Contains(options, "en_US") {
			// An Alpine Postgres has the name but sorts by byte, and proves little.
			c, err := pgx.Connect(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			var byLanguage bool
			err = c.QueryRow(ctx, `SELECT 'a'::text < 'B'::text`).Scan(&byLanguage)
			_ = c.Close(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("en_US sorts by language here: %v", byLanguage)
		}
	}
}

// Everything that can go wrong with a URL, with a password in it that's easy
// to spot in pieces.
func TestErrorsNeverShowThePassword(t *testing.T) {
	const a, b = "hunter", "31337"
	for _, u := range []string{
		"postgres://u:hunter31337@127.0.0.1:1/db", // nothing listens on port 1
		"postgres://u:hunter31337@no-such-host.invalid/db",
		"postgres://u:hunter31337@127.0.0.1:1/db?sslmode=bogus",
		"postgres://u:hunter31337@127.0.0.1:1/db?pool_max_conns=lots",
		"postgres://u:hunter31337@127.0.0.1:1/db?connect_timeout=lots",
		"postgres://u:hunter31337@127.0.0.1:port/db",
		"postgres://u:hunter31337@127.0.0.1:1/%zz",
		// Characters that needed percent-encoding.
		"postgres://u:hunter/31337@127.0.0.1:1/db",
		"postgres://u:31337/hunter@127.0.0.1:1/db",
		"postgres://u:hunter?31337@127.0.0.1:1/db",
		"postgres://u:31337?hunter@127.0.0.1:1/db",
		"postgres://u:31337#hunter@127.0.0.1:1/db",
		"postgres://u:hunter#31337@127.0.0.1:1/db",
		"postgres://u:hunter@31337@127.0.0.1:1/db",
		"postgres://u:hunter%31337%zz@127.0.0.1:1/db",
		"postgres://u:hunter 31337@127.0.0.1:1/db",
		"postgres://u:hunter[31337]@127.0.0.1:1/db",
		"postgres://u:hunter\n31337@127.0.0.1:1/db",
		"postgres://u:hunter,31337@127.0.0.1:1/db",
		"postgres://u:hunter:31337@127.0.0.1:1/db",
		"postgres://u:hunter\\31337@127.0.0.1:1/db",
		"postgres://u:hunter%@31337@127.0.0.1:1/db",
		"postgres://u:hunter%2F31337@127.0.0.1:1/db",
		// Not the URL we asked for.
		"postgres://127.0.0.1:1/db?user=u&password=hunter31337",
		"postgres://127.0.0.1:1/db?user=u&password=hunter&31337=x",
		"postgres://127.0.0.1:1/db?user=u&PASSWORD=hunter31337",
		"host=127.0.0.1 port=1 user=u password=hunter31337",
		"postgres:/u:hunter31337@127.0.0.1:1/db",
		"u:hunter31337@127.0.0.1:1/db",
		"hunter31337",
		"",
	} {
		short, cancel := context.WithTimeout(ctx, 5*time.Second)
		s, err := Open(short, u)
		cancel()
		if err == nil {
			_ = s.Close()
			t.Errorf("Open(%q) succeeded", u)
			continue
		}
		for e := err; e != nil; e = errors.Unwrap(e) {
			if text := fmt.Sprintf("%v %+v", e, e); strings.Contains(text, a) || strings.Contains(text, b) {
				t.Errorf("Open(%q) shows the password: %s", u, text)
			}
		}
	}
}

// The same when a real server turns the password down.
func TestWrongPasswordIsNotShown(t *testing.T) {
	db := pgtest.NewDB(t, "")
	u, _ := url.Parse(db)
	u.User = url.UserPassword("nobody_by_this_name", "hunter31337")
	if _, err := Open(ctx, u.String()); err == nil || strings.Contains(err.Error(), "hunter31337") {
		t.Errorf("err = %v; want one that doesn't show the password", err)
	}
}

// A server that takes the connection and then says nothing can't hang us.
func TestSilentServer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := Open(short, "postgres://u:p@"+l.Addr().String()+"/db"); err == nil {
		t.Error("opened a store on a server that never answered")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("gave up after %v; the context allowed 300ms", d)
	}
}

// pgBin finds Postgres's own programs, which Debian keeps out of PATH.
func pgBin(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("pg_ctl"); err == nil {
		return filepath.Dir(p)
	}
	found, _ := filepath.Glob("/usr/lib/postgresql/*/bin/pg_ctl")
	if len(found) == 0 {
		t.Skip("needs pg_ctl, to stop and start a Postgres of its own")
	}
	return filepath.Dir(found[len(found)-1])
}

// Postgres stops in the middle of a run and comes back. While it's gone every
// call is an error, never an empty answer. Afterwards the same store works
// again, with every write it had confirmed.
func TestPostgresStopsAndComesBack(t *testing.T) {
	if os.Getenv(pgtest.Env) == "" {
		t.Skipf("starts a Postgres of its own; set %s to run it with the rest", pgtest.Env)
	}
	bin, dir := pgBin(t), t.TempDir()
	data := filepath.Join(dir, "data")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, name), args...)
		// Not a pipe: the server pg_ctl leaves running would hold it open.
		log, err := os.Create(filepath.Join(dir, "out.log"))
		if err != nil {
			t.Fatal(err)
		}
		defer log.Close()
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Run(); err != nil {
			out, _ := os.ReadFile(log.Name())
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	run("initdb", "-D", data, "-U", "postgres", "-A", "trust", "-E", "UTF8", "--no-locale")
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	start := func() {
		t.Helper()
		run("pg_ctl", "-D", data, "-w", "-l", filepath.Join(dir, "server.log"),
			"-o", fmt.Sprintf("-p %d -c listen_addresses=127.0.0.1 -c unix_socket_directories=''", port), "start")
	}
	running := true
	start()
	stop := func() { t.Helper(); run("pg_ctl", "-D", data, "-w", "-m", "immediate", "stop"); running = false }
	t.Cleanup(func() {
		if running {
			stop()
		}
	})

	s := open(t, fmt.Sprintf("postgres://postgres@127.0.0.1:%d/postgres", port))
	_, e1 := s.HIncr(ctx, "h", "f", 1)
	_, e2 := s.ZIncr(ctx, "z", "m", 1)
	e3 := s.SetStr(ctx, "s", "v")
	e4 := s.ListPush(ctx, "l", "v", 5)
	if err := errors.Join(e1, e2, e3, e4); err != nil {
		t.Fatal(err)
	}

	// Stop it while increments are in flight.
	var confirmed, tried int64
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			tried++
			if _, err := s.Incr(ctx, "n", 1); err != nil {
				return
			}
			confirmed++
		}
	})
	time.Sleep(200 * time.Millisecond)
	stop()
	wg.Wait()

	for name, op := range map[string]func() error{
		"Get":       func() error { _, err := s.Get(ctx, "n"); return err },
		"GetStr":    func() error { _, err := s.GetStr(ctx, "s"); return err },
		"HGetAll":   func() error { _, err := s.HGetAll(ctx, "h"); return err },
		"ZScore":    func() error { _, err := s.ZScore(ctx, "z", "m"); return err },
		"ZTop":      func() error { _, err := s.ZTop(ctx, "z", 5); return err },
		"ListRange": func() error { _, err := s.ListRange(ctx, "l", 5); return err },
		"Incr":      func() error { _, err := s.Incr(ctx, "n", 1); return err },
		"HIncr":     func() error { _, err := s.HIncr(ctx, "h", "f", 1); return err },
		"HSet":      func() error { return s.HSet(ctx, "h", "f", 9) },
		"ZIncr":     func() error { _, err := s.ZIncr(ctx, "z", "m", 1); return err },
		"ZRem":      func() error { return s.ZRem(ctx, "z", "m") },
		"SetStr":    func() error { return s.SetStr(ctx, "s", "x") },
		"ListPush":  func() error { return s.ListPush(ctx, "l", "x", 5) },
		"Del":       func() error { return s.Del(ctx, "s") },
	} {
		began := time.Now()
		if op() == nil {
			t.Errorf("%s with Postgres stopped: no error", name)
		}
		if d := time.Since(began); d > 2*opTimeout {
			t.Errorf("%s with Postgres stopped took %v", name, d)
		}
	}

	start()
	running = true
	var n int64
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if n, err = s.Get(ctx, "n"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still failing after Postgres came back: %v", err)
		}
	}
	// The one that failed may have been written before the connection dropped.
	if confirmed == 0 || n < confirmed || n > tried {
		t.Errorf("n = %d after the restart; %d increments were confirmed of %d", n, confirmed, tried)
	}
	str, e1 := s.GetStr(ctx, "s")
	h, e2 := s.HGetAll(ctx, "h")
	z, e3 := s.ZScore(ctx, "z", "m")
	list, e4 := s.ListRange(ctx, "l", 5)
	if got, want := fmt.Sprintf("%s %v %d %v %v", str, h, z, list, errors.Join(e1, e2, e3, e4)), "v map[f:1] 1 [v] <nil>"; got != want {
		t.Errorf("after the restart: %s; want %s", got, want)
	}
}
