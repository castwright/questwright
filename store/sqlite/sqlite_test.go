package sqlite

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/castwright/questwright/internal/storetest"
	"github.com/castwright/questwright/store"
)

var ctx = context.Background()

func open(t *testing.T, path string) store.Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestStore(t *testing.T) {
	fresh := func(t *testing.T) store.Store { return open(t, filepath.Join(t.TempDir(), "q.db")) }
	storetest.Run(t, fresh)
	storetest.RunShared(t, fresh)
}

func TestScoped(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		return store.Scoped(open(t, filepath.Join(t.TempDir(), "q.db")), "alpha")
	})
}

func TestReopenKeepsEverything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.db")
	s := open(t, path)
	_, _ = s.Incr(ctx, "c", 4)
	_, _ = s.HIncr(ctx, "h", "f", 5)
	_, _ = s.HIncr(ctx, "h", "f", 1)
	_, _ = s.ZIncr(ctx, "z", "m", 7)
	_ = s.SetStr(ctx, "s", "v")
	_ = s.ListPush(ctx, "l", "x", 3)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(path + "-*"); len(left) != 0 {
		t.Errorf("left behind after Close: %v", left)
	}

	s = open(t, path)
	c, _ := s.Get(ctx, "c")
	h, _ := s.HGetAll(ctx, "h")
	z, _ := s.ZScore(ctx, "z", "m")
	str, _ := s.GetStr(ctx, "s")
	l, _ := s.ListRange(ctx, "l", 5)
	if got, want := fmt.Sprintf("%d %v %d %s %v", c, h, z, str, l), "4 map[f:6] 7 v [x]"; got != want {
		t.Errorf("after reopening: %s; want %s", got, want)
	}
}

func TestOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no mode bits; the file takes the folder's ACL")
	}
	path := filepath.Join(t.TempDir(), "q.db")
	s := open(t, path)
	if err := s.SetStr(ctx, "session", "secret"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v; want -rw-------", filepath.Base(p), fi.Mode().Perm())
		}
	}
}

// Characters that mean something in a URI are only characters in a path.
func TestOddPaths(t *testing.T) {
	names := []string{"with space.db", "100%25 #1.db", "é&x=1.db"}
	if runtime.GOOS != "windows" {
		names = append(names, "what?.db", ":memory:")
	}
	for _, name := range names {
		path := filepath.Join(t.TempDir(), name)
		s := open(t, path)
		if err := s.SetStr(ctx, "k", "v"); err != nil {
			t.Fatal(err)
		}
		_ = s.Close()
		if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
			t.Errorf("%s: nothing was written there (%v)", name, err)
		}
	}
}

func TestOpenRefuses(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(text, []byte(strings.Repeat("not a database\n", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	foreign := func(name, stmt string) string {
		path := filepath.Join(dir, name)
		d, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if _, err := d.Exec(stmt); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for path, want := range map[string]string{
		"":                               "empty path",
		dir:                              "",
		filepath.Join(dir, "no", "q.db"): "",
		text:                             "not a database",
		foreign("other.db", "CREATE TABLE t (x)"):       "some other program's",
		foreign("newer.db", "PRAGMA user_version = 99"): "newer questwright",
	} {
		s, err := Open(path)
		if err == nil {
			_ = s.Close()
			t.Errorf("Open(%q) succeeded", path)
		} else if !strings.Contains(err.Error(), want) {
			t.Errorf("Open(%q) = %v; want it to mention %q", path, err, want)
		}
	}
}

// Two handles on one file stand in for two processes: writers wait their turn.
func TestTwoWritersOnOneFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.db")
	a, b := open(t, path), open(t, path)
	errs := make(chan error, 2)
	for _, s := range []store.Store{a, b} {
		go func() {
			for range 300 {
				if _, err := s.Incr(ctx, "c", 1); err != nil {
					errs <- err
					return
				}
				if _, err := s.HIncr(ctx, "h", "f", 1); err != nil {
					errs <- err
					return
				}
			}
			errs <- nil
		}()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	c, _ := a.Get(ctx, "c")
	h, _ := b.HIncr(ctx, "h", "f", 0)
	if c != 600 || h != 600 {
		t.Errorf("counts = %d, %d; want 600 each", c, h)
	}
}

const crashEnv = "QUESTWRIGHT_TEST_CRASH_DB"

// TestCrashChild is the process TestKilledMidWrite kills, not a test itself.
func TestCrashChild(t *testing.T) {
	path := os.Getenv(crashEnv)
	if path == "" {
		t.Skip("run by TestKilledMidWrite")
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for {
		n, err := s.Incr(ctx, "n", 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.HIncr(ctx, "h", fmt.Sprint(n%50), 1); err != nil {
			t.Fatal(err)
		}
		if err := s.ListPush(ctx, "l", strings.Repeat("x", 500), 20); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("wrote %d\n", n)
	}
}

// Kill a process in the middle of writing, a few times over. Every write it
// had reported is there, and the file is sound.
func TestKilledMidWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "q.db")
	for round := range 3 {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashChild$", "-test.v")
		cmd.Env = append(os.Environ(), crashEnv+"="+path)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var last int64
		seen := 0
		for sc := bufio.NewScanner(out); sc.Scan(); {
			if _, err := fmt.Sscanf(sc.Text(), "wrote %d", &last); err != nil {
				continue
			}
			if seen++; seen == 200+100*round {
				_ = cmd.Process.Kill() // keep reading: what it printed, it had written
			}
		}
		_ = cmd.Wait()
		if seen < 200 {
			t.Fatalf("round %d: the child stopped after %d writes", round, seen)
		}

		s, err := Open(path)
		if err != nil {
			t.Fatalf("round %d: reopening: %v", round, err)
		}
		if n, err := s.Get(ctx, "n"); err != nil || n < last || n > last+1 {
			t.Errorf("round %d: n = %d, %v; the child had reported %d", round, n, err, last)
		}
		var check string
		if err := s.(*db).sql.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil || check != "ok" {
			t.Errorf("round %d: integrity_check = %q, %v", round, check, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
