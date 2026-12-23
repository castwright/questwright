// Package sqlite is a store.Store in one file on disk, so a single server can
// keep its state without running Redis. It behaves the way the Redis store
// does, down to tie order on leaderboards and errors on mistyped keys.
//
// It's a package of its own because the driver adds about 4 MB to a
// binary: programs that import store and don't want SQLite don't carry it.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver, pure Go

	"github.com/castwright/questwright/store"
)

// schemaVersion is stored in the file's user_version. Raise it, and migrate in
// (*db).init, when the tables change.
const schemaVersion = 1

// Redis keeps every type in one keyspace; here each has its table, and the
// slow paths below check that a key lives in only one of them.
//
// Scores are REAL because Redis's are doubles. SQLite still stores whole
// numbers as integers on disk.
const schema = `
CREATE TABLE strs (
	key   TEXT NOT NULL PRIMARY KEY,
	value TEXT NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE hashes (
	key   TEXT NOT NULL,
	field TEXT NOT NULL,
	value INTEGER NOT NULL,
	PRIMARY KEY (key, field)
) STRICT, WITHOUT ROWID;
CREATE TABLE zsets (
	key    TEXT NOT NULL,
	member TEXT NOT NULL,
	score  REAL NOT NULL,
	PRIMARY KEY (key, member)
) STRICT, WITHOUT ROWID;
CREATE INDEX zsets_rank ON zsets (key, score, member);
CREATE TABLE lists (
	id    INTEGER PRIMARY KEY, -- higher is newer
	key   TEXT NOT NULL,
	value TEXT NOT NULL
) STRICT;
CREATE INDEX lists_key ON lists (key, id);
`

const (
	qKind = `SELECT CASE
		WHEN EXISTS (SELECT 1 FROM strs   WHERE key = ?1) THEN 'string'
		WHEN EXISTS (SELECT 1 FROM hashes WHERE key = ?1) THEN 'hash'
		WHEN EXISTS (SELECT 1 FROM zsets  WHERE key = ?1) THEN 'sorted set'
		WHEN EXISTS (SELECT 1 FROM lists  WHERE key = ?1) THEN 'list'
		ELSE '' END`

	qStrGet    = `SELECT value FROM strs WHERE key = ?`
	qStrUpdate = `UPDATE strs SET value = ?2 WHERE key = ?1`
	qStrInsert = `INSERT INTO strs (key, value) VALUES (?, ?)`

	// typeof turns 'real' when the sum leaves int64, so an overflow matches no
	// row and falls through to the slow path, which reports it.
	qHashIncr = `UPDATE hashes SET value = value + ?3
		WHERE key = ?1 AND field = ?2 AND typeof(value + ?3) = 'integer' RETURNING value`
	qHashGet    = `SELECT value FROM hashes WHERE key = ? AND field = ?`
	qHashUpdate = `UPDATE hashes SET value = ?3 WHERE key = ?1 AND field = ?2`
	qHashInsert = `INSERT INTO hashes (key, field, value) VALUES (?1, ?2, ?3)
		ON CONFLICT DO UPDATE SET value = excluded.value`
	qHashAll = `SELECT field, value FROM hashes WHERE key = ?`

	qSetIncr   = `UPDATE zsets SET score = score + ?3 WHERE key = ?1 AND member = ?2 RETURNING score`
	qSetInsert = `INSERT INTO zsets (key, member, score) VALUES (?1, ?2, ?3)
		ON CONFLICT DO UPDATE SET score = score + excluded.score RETURNING score`
	qSetScore = `SELECT score FROM zsets WHERE key = ? AND member = ?`
	qSetTop   = `SELECT member, score FROM zsets WHERE key = ? ORDER BY score DESC, member DESC LIMIT ?`
	qSetRem   = `DELETE FROM zsets WHERE key = ? AND member = ?`

	qListPush = `INSERT INTO lists (key, value) VALUES (?, ?)`
	qListTrim = `DELETE FROM lists WHERE key = ?1 AND id <= (
		SELECT id FROM lists WHERE key = ?1 ORDER BY id DESC LIMIT 1 OFFSET ?2)`
	qListRange = `SELECT value FROM lists WHERE key = ? ORDER BY id DESC LIMIT ?`

	qStrDel  = `DELETE FROM strs WHERE key = ?`
	qHashDel = `DELETE FROM hashes WHERE key = ?`
	qSetDel  = `DELETE FROM zsets WHERE key = ?`
	qListDel = `DELETE FROM lists WHERE key = ?`
)

var queries = []string{
	qKind, qStrGet, qStrUpdate, qStrInsert,
	qHashIncr, qHashGet, qHashUpdate, qHashInsert, qHashAll,
	qSetIncr, qSetInsert, qSetScore, qSetTop, qSetRem,
	qListPush, qListTrim, qListRange,
	qStrDel, qHashDel, qSetDel, qListDel,
}

type db struct {
	sql  *sql.DB
	stmt map[string]*sql.Stmt // by query; read-only after Open
}

// Open opens the store in the file at path, creating it if it isn't there. A
// new file is readable by its owner only; on Windows it takes the folder's
// permissions instead.
//
// While the store is open SQLite keeps two more files beside it, path-wal and
// path-shm. They're part of the database: a copy of a live path alone is not a
// backup. Keep all three on a local disk, not a network share.
//
// A write is safe from the process dying as soon as the call returns. After a
// power cut the file is still sound, but the last moments of play may be gone.
func Open(path string) (store.Store, error) {
	if path == "" {
		return nil, errors.New("sqlite: empty path")
	}
	// An absolute path also keeps SQLite from reading ":memory:" as special.
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("sqlite: %w", err)
	}
	// SQLite would create the file with the umask's permissions. It copies the
	// file's own onto the -wal and -shm files.
	f, err := os.OpenFile(abs, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("sqlite: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("sqlite: %w", err)
	}
	sdb, err := sql.Open("sqlite", dsn(abs))
	if err != nil {
		return nil, fmt.Errorf("sqlite: %s: %w", path, err)
	}
	// One connection: SQLite allows one writer at a time anyway, and queueing
	// for it here can't fail the way "database is locked" does.
	sdb.SetMaxOpenConns(1)
	d := &db{sql: sdb, stmt: make(map[string]*sql.Stmt, len(queries))}
	if err := d.init(); err != nil {
		_ = sdb.Close()
		return nil, fmt.Errorf("sqlite: %s: %w", path, err)
	}
	return d, nil
}

func dsn(abs string) string {
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/dir → /C:/dir
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	q.Set("_txlock", "immediate") // take the write lock up front, never upgrade into a deadlock
	// Another process (a backup, the sqlite3 shell) can still hold the lock.
	q.Add("_pragma", "busy_timeout(3000)")
	q.Add("_pragma", "journal_mode(WAL)")
	// In WAL mode NORMAL can't corrupt the file. It skips the fsync per commit,
	// which would cost far more than the write.
	q.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = q.Encode()
	return u.String()
}

func (d *db) init() error {
	ctx := context.Background()
	err := d.tx(ctx, func(tx *sql.Tx) error {
		var version, tables int
		if err := tx.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_schema`).Scan(&tables); err != nil {
			return err
		}
		switch {
		case version == schemaVersion:
			return nil
		case version > schemaVersion:
			return fmt.Errorf("written by a newer questwright (schema %d, this one knows %d)", version, schemaVersion)
		case tables > 0:
			return errors.New("is some other program's SQLite database")
		}
		_, err := tx.Exec(schema + fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion))
		return err
	})
	if err != nil {
		return err
	}
	for _, q := range queries {
		if d.stmt[q], err = d.sql.PrepareContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// runner runs prepared queries on the database or inside a transaction.
type runner struct {
	d  *db
	tx *sql.Tx
}

func (r runner) stmt(ctx context.Context, q string) *sql.Stmt {
	s := r.d.stmt[q]
	if r.tx != nil {
		return r.tx.StmtContext(ctx, s)
	}
	return s
}

func (r runner) row(ctx context.Context, q string, args ...any) *sql.Row {
	return r.stmt(ctx, q).QueryRowContext(ctx, args...)
}

// exec returns how many rows changed.
func (r runner) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := r.stmt(ctx, q).ExecContext(ctx, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// want fails if key holds something other than a kind. A missing key is fine.
func (r runner) want(ctx context.Context, key, kind string) error {
	var got string
	if err := r.row(ctx, qKind, key).Scan(&got); err != nil {
		return err
	}
	if got != "" && got != kind {
		return fmt.Errorf("sqlite: key %q holds a %s, not a %s", key, got, kind)
	}
	return nil
}

func (d *db) run() runner { return runner{d: d} }

func (d *db) tx(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (d *db) update(ctx context.Context, f func(runner) error) error {
	return d.tx(ctx, func(tx *sql.Tx) error { return f(runner{d: d, tx: tx}) })
}

// add is a + b, or an error where Redis would report an overflow.
func add(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errors.New("sqlite: increment or decrement would overflow")
	}
	return a + b, nil
}

func (d *db) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	var n int64
	err := d.update(ctx, func(r runner) error {
		var s string
		switch err := r.row(ctx, qStrGet, key).Scan(&s); {
		case errors.Is(err, sql.ErrNoRows):
			if err := r.want(ctx, key, "string"); err != nil {
				return err
			}
			n = delta
			_, err := r.exec(ctx, qStrInsert, key, strconv.FormatInt(n, 10))
			return err
		case err != nil:
			return err
		}
		old, err := strconv.ParseInt(s, 10, 64)
		if err != nil || strconv.FormatInt(old, 10) != s { // Redis takes "5", not "+5" or "05"
			return fmt.Errorf("sqlite: key %q is not an integer", key)
		}
		if n, err = add(old, delta); err != nil {
			return err
		}
		_, err = r.exec(ctx, qStrUpdate, key, strconv.FormatInt(n, 10))
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (d *db) Get(ctx context.Context, key string) (int64, error) {
	s, ok, err := d.getStr(ctx, key)
	if err != nil || !ok {
		return 0, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("sqlite: key %q is not an integer", key)
	}
	return n, nil
}

func (d *db) GetStr(ctx context.Context, key string) (string, error) {
	s, _, err := d.getStr(ctx, key)
	return s, err
}

func (d *db) getStr(ctx context.Context, key string) (string, bool, error) {
	var s string
	err := d.run().row(ctx, qStrGet, key).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, d.run().want(ctx, key, "string")
	}
	return s, err == nil, err
}

// SetStr replaces whatever key held, of any type.
func (d *db) SetStr(ctx context.Context, key, value string) error {
	if n, err := d.run().exec(ctx, qStrUpdate, key, value); err != nil || n > 0 {
		return err
	}
	return d.update(ctx, func(r runner) error {
		if err := r.del(ctx, key); err != nil {
			return err
		}
		_, err := r.exec(ctx, qStrInsert, key, value)
		return err
	})
}

func (d *db) Del(ctx context.Context, key string) error {
	return d.update(ctx, func(r runner) error { return r.del(ctx, key) })
}

func (r runner) del(ctx context.Context, key string) error {
	for _, q := range []string{qStrDel, qHashDel, qSetDel, qListDel} {
		if _, err := r.exec(ctx, q, key); err != nil {
			return err
		}
	}
	return nil
}

func (d *db) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	var n int64
	err := d.run().row(ctx, qHashIncr, key, field, delta).Scan(&n)
	if !errors.Is(err, sql.ErrNoRows) {
		return n, err
	}
	// A new field, or an overflow.
	err = d.update(ctx, func(r runner) error {
		var old int64
		switch err := r.row(ctx, qHashGet, key, field).Scan(&old); {
		case errors.Is(err, sql.ErrNoRows):
			if err := r.want(ctx, key, "hash"); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		var err error
		if n, err = add(old, delta); err != nil {
			return err
		}
		_, err = r.exec(ctx, qHashInsert, key, field, n)
		return err
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (d *db) HSet(ctx context.Context, key, field string, value int64) error {
	if n, err := d.run().exec(ctx, qHashUpdate, key, field, value); err != nil || n > 0 {
		return err
	}
	return d.update(ctx, func(r runner) error {
		if err := r.want(ctx, key, "hash"); err != nil {
			return err
		}
		_, err := r.exec(ctx, qHashInsert, key, field, value)
		return err
	})
}

func (d *db) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	out := map[string]int64{}
	var field string
	var n int64
	err := d.each(ctx, qHashAll, []any{key}, []any{&field, &n}, func() { out[field] = n })
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		if err := d.run().want(ctx, key, "hash"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (d *db) ZIncr(ctx context.Context, key, member string, delta int64) (int64, error) {
	var score float64
	err := d.run().row(ctx, qSetIncr, key, member, float64(delta)).Scan(&score)
	if errors.Is(err, sql.ErrNoRows) {
		err = d.update(ctx, func(r runner) error {
			if err := r.want(ctx, key, "sorted set"); err != nil {
				return err
			}
			return r.row(ctx, qSetInsert, key, member, float64(delta)).Scan(&score)
		})
	}
	if err != nil {
		return 0, err
	}
	return int64(score), nil
}

func (d *db) ZScore(ctx context.Context, key, member string) (int64, error) {
	var score float64
	err := d.run().row(ctx, qSetScore, key, member).Scan(&score)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, d.run().want(ctx, key, "sorted set")
	}
	return int64(score), err
}

func (d *db) ZTop(ctx context.Context, key string, n int) ([]store.Entry, error) {
	if n <= 0 {
		return nil, nil
	}
	out := []store.Entry{}
	var member string
	var score float64
	err := d.each(ctx, qSetTop, []any{key, n}, []any{&member, &score}, func() {
		out = append(out, store.Entry{Member: member, Score: int64(score)})
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		if err := d.run().want(ctx, key, "sorted set"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (d *db) ZRem(ctx context.Context, key, member string) error {
	if n, err := d.run().exec(ctx, qSetRem, key, member); err != nil || n > 0 {
		return err
	}
	return d.run().want(ctx, key, "sorted set")
}

func (d *db) ListPush(ctx context.Context, key, value string, limit int) error {
	return d.update(ctx, func(r runner) error {
		if err := r.want(ctx, key, "list"); err != nil {
			return err
		}
		if _, err := r.exec(ctx, qListPush, key, value); err != nil || limit <= 0 {
			return err
		}
		_, err := r.exec(ctx, qListTrim, key, limit)
		return err
	})
}

func (d *db) ListRange(ctx context.Context, key string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	out := []string{}
	var value string
	err := d.each(ctx, qListRange, []any{key, n}, []any{&value}, func() { out = append(out, value) })
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		if err := d.run().want(ctx, key, "list"); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// each runs q, scanning every row into dest and calling f after each.
func (d *db) each(ctx context.Context, q string, args, dest []any, f func()) error {
	rows, err := d.stmt[q].QueryContext(ctx, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		f()
	}
	return rows.Err()
}

// Close folds the -wal file back into the database and closes it.
func (d *db) Close() error { return d.sql.Close() }
