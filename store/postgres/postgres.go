// Package postgres is a store.Store in a Postgres database, for hosting many
// worlds. It behaves the way the Redis store does, down to tie order on
// leaderboards and errors on mistyped keys.
//
// It's a package of its own because the driver adds about 4 MB to a binary:
// programs that import store and don't want Postgres don't carry it.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/castwright/questwright/store"
)

const (
	opTimeout      = 3 * time.Second // as for Redis
	connectTimeout = 5 * time.Second // unless the URL has its own connect_timeout
)

// migrations take the schema from nothing to current, one version each. Add to
// the end, and never edit one that has shipped.
//
// Everything lives in a schema called questwright, so it can share a database.
//
// Keys, names and values are BYTEA, not TEXT. They come from chat, and TEXT
// refuses NUL bytes and invalid UTF-8, which the other stores keep. BYTEA also
// sorts by byte, whatever the database's collation, and that's Redis's order.
//
// Redis keeps every type in one keyspace; here each has its table, and the
// slow paths below check that a key lives in only one of them. Scores are
// doubles because Redis's are.
var migrations = []string{`
CREATE TABLE questwright.strs (
	key   BYTEA PRIMARY KEY,
	value BYTEA NOT NULL
);
CREATE TABLE questwright.hashes (
	key   BYTEA NOT NULL,
	field BYTEA NOT NULL,
	value BIGINT NOT NULL,
	PRIMARY KEY (key, field)
);
CREATE TABLE questwright.zsets (
	key    BYTEA NOT NULL,
	member BYTEA NOT NULL,
	score  DOUBLE PRECISION NOT NULL,
	PRIMARY KEY (key, member)
);
CREATE INDEX zsets_rank ON questwright.zsets (key, score, member);
CREATE TABLE questwright.lists (
	id    BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, -- higher is newer
	key   BYTEA NOT NULL,
	value BYTEA NOT NULL
);
CREATE INDEX lists_key ON questwright.lists (key, id);
`}

const (
	qLock = `SELECT pg_advisory_xact_lock($1)`

	qKind = `SELECT CASE
		WHEN EXISTS (SELECT 1 FROM questwright.strs   WHERE key = $1) THEN 'string'
		WHEN EXISTS (SELECT 1 FROM questwright.hashes WHERE key = $1) THEN 'hash'
		WHEN EXISTS (SELECT 1 FROM questwright.zsets  WHERE key = $1) THEN 'sorted set'
		WHEN EXISTS (SELECT 1 FROM questwright.lists  WHERE key = $1) THEN 'list'
		ELSE '' END`

	// A counter is a string of digits. encode turns any bytes into text that's
	// safe to match on; Redis takes "5", not "+5" or "05".
	isInt   = `encode(s.value, 'escape') ~ '^(0|-?[1-9][0-9]*)$'`
	plusInt = `convert_to((encode(s.value, 'escape')::bigint + $2::bigint)::text, 'UTF8')`

	qStrGet    = `SELECT value FROM questwright.strs WHERE key = $1`
	qStrUpdate = `UPDATE questwright.strs SET value = $2 WHERE key = $1`
	qStrInsert = `INSERT INTO questwright.strs (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`
	qStrIncr = `UPDATE questwright.strs s SET value = ` + plusInt + `
		WHERE key = $1 AND ` + isInt + ` RETURNING value`
	qStrIncrNew = `INSERT INTO questwright.strs AS s (key, value) VALUES ($1, convert_to(($2::bigint)::text, 'UTF8'))
		ON CONFLICT (key) DO UPDATE SET value = ` + plusInt + ` WHERE ` + isInt + ` RETURNING value`

	qHashIncr    = `UPDATE questwright.hashes SET value = value + $3::bigint WHERE key = $1 AND field = $2 RETURNING value`
	qHashIncrNew = `INSERT INTO questwright.hashes AS h (key, field, value) VALUES ($1, $2, $3)
		ON CONFLICT (key, field) DO UPDATE SET value = h.value + excluded.value RETURNING value`
	qHashUpdate = `UPDATE questwright.hashes SET value = $3 WHERE key = $1 AND field = $2`
	qHashInsert = `INSERT INTO questwright.hashes (key, field, value) VALUES ($1, $2, $3)
		ON CONFLICT (key, field) DO UPDATE SET value = excluded.value`
	qHashAll = `SELECT field, value FROM questwright.hashes WHERE key = $1`

	qSetIncr    = `UPDATE questwright.zsets SET score = score + $3::float8 WHERE key = $1 AND member = $2 RETURNING score`
	qSetIncrNew = `INSERT INTO questwright.zsets AS z (key, member, score) VALUES ($1, $2, $3)
		ON CONFLICT (key, member) DO UPDATE SET score = z.score + excluded.score RETURNING score`
	qSetScore = `SELECT score FROM questwright.zsets WHERE key = $1 AND member = $2`
	qSetTop   = `SELECT member, score FROM questwright.zsets WHERE key = $1 ORDER BY score DESC, member DESC LIMIT $2::bigint`
	qSetRem   = `DELETE FROM questwright.zsets WHERE key = $1 AND member = $2`

	qListPush = `INSERT INTO questwright.lists (key, value) VALUES ($1, $2)`
	qListTrim = `DELETE FROM questwright.lists WHERE key = $1 AND id <= (
		SELECT id FROM questwright.lists WHERE key = $1 ORDER BY id DESC LIMIT 1 OFFSET $2::bigint)`
	qListRange = `SELECT value FROM questwright.lists WHERE key = $1 ORDER BY id DESC LIMIT $2::bigint`

	qStrDel  = `DELETE FROM questwright.strs WHERE key = $1`
	qHashDel = `DELETE FROM questwright.hashes WHERE key = $1`
	qSetDel  = `DELETE FROM questwright.zsets WHERE key = $1`
	qListDel = `DELETE FROM questwright.lists WHERE key = $1`
)

type db struct{ pool *pgxpool.Pool }

// Open connects to the Postgres at rawURL, a postgres:// URL, and creates or
// upgrades the schema. Servers opening one database at the same moment take
// turns. Errors never include the URL, since there's a password in it.
//
// Settings in the URL's query work as in libpq, plus pgx's pool_max_conns. A
// key, or a key and its field or member, has to fit in an index entry: around
// 2,700 bytes. Longer ones are an error.
//
// If Postgres goes away, calls fail until it's back. The store reconnects by
// itself. A write that failed that way may still have been made.
func Open(ctx context.Context, rawURL string) (store.Store, error) {
	cfg, err := parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	d := &db{pool: pool}
	if err := d.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: %w", err)
	}
	return d, nil
}

// parse reads the URL. A password with a bare @ / ? or # in it splits the URL
// in the wrong place, and its pieces would turn up in errors as a host, a port
// or a setting. So those are refused here, and no error repeats what it was
// given: pgx's own hide the password only as best they can.
func parse(rawURL string) (*pgxpool.Config, error) {
	rest, ok := strings.CutPrefix(rawURL, "postgres://")
	if !ok {
		rest, ok = strings.CutPrefix(rawURL, "postgresql://")
	}
	if !ok {
		return nil, errors.New("want a URL that starts with postgres://")
	}
	u, err := url.Parse(rawURL)
	at, end := strings.Index(rest, "@"), strings.IndexAny(rest, "/?#")
	if err != nil || strings.Count(rest, "@") > 1 || (end >= 0 && at > end) {
		return nil, errors.New("the URL doesn't parse: percent-encode any special characters in the password (/ is %2F, @ is %40)")
	}
	for k := range u.Query() {
		if strings.EqualFold(k, "password") {
			return nil, errors.New("put the password before the host, as in postgres://user:password@host/database, not in the URL's query")
		}
	}
	cfg, err := pgxpool.ParseConfig(rawURL)
	if err != nil {
		return nil, errors.New("the URL has a setting Postgres's driver doesn't accept: check the port and everything after the ?")
	}
	if cfg.ConnConfig.ConnectTimeout == 0 {
		cfg.ConnConfig.ConnectTimeout = connectTimeout
	}
	// Whatever the database defaults to. Read committed is what makes a
	// statement wait for a row, or a lock, and then see what the last holder
	// wrote; the stricter levels fail it instead. This is a SET and not a
	// startup parameter because PgBouncer turns away startup parameters.
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET default_transaction_isolation = 'read committed'`)
		return err
	}
	return cfg, nil
}

// migrate brings the schema up to date, in one transaction.
func (d *db) migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		// Held until the transaction ends, so a second server waits here and
		// then finds the work done.
		if _, err := tx.Exec(ctx, qLock, lockID("questwright schema")); err != nil {
			return err
		}
		var schema, versioned bool
		err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'questwright'),
			EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'questwright' AND tablename = 'schema_version')`).
			Scan(&schema, &versioned)
		if err != nil {
			return err
		}
		version := 0
		switch {
		case versioned:
			if err := tx.QueryRow(ctx, `SELECT version FROM questwright.schema_version`).Scan(&version); err != nil {
				return fmt.Errorf("reading the schema version: %w", err)
			}
		case schema:
			// An empty one is fine: an admin may have made it for us.
			var tables int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'questwright'`).Scan(&tables); err != nil {
				return err
			}
			if tables > 0 {
				return errors.New("the questwright schema is some other program's")
			}
		default:
			if _, err := tx.Exec(ctx, `CREATE SCHEMA questwright`); err != nil {
				return err
			}
		}
		if version > len(migrations) {
			return fmt.Errorf("written by a newer questwright (schema %d, this one knows %d)", version, len(migrations))
		}
		if version == len(migrations) {
			return nil
		}
		if !versioned {
			if _, err := tx.Exec(ctx, `CREATE TABLE questwright.schema_version (version INT NOT NULL)`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO questwright.schema_version VALUES (0)`); err != nil {
				return err
			}
		}
		for i, m := range migrations[version:] {
			if _, err := tx.Exec(ctx, m); err != nil {
				return fmt.Errorf("upgrading to schema %d: %w", version+i+1, err)
			}
		}
		_, err = tx.Exec(ctx, `UPDATE questwright.schema_version SET version = $1`, len(migrations))
		return err
	})
}

// lockID is the advisory lock for a key. Two keys that share one only wait for
// each other.
func lockID(key string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return int64(h.Sum64())
}

// querier is the pool or a transaction.
type querier interface {
	Exec(ctx context.Context, q string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, q string, args ...any) pgx.Row
}

// want fails if key holds something other than a kind. A missing key is fine.
func want(ctx context.Context, q querier, key, kind string) error {
	var got string
	if err := q.QueryRow(ctx, qKind, []byte(key)).Scan(&got); err != nil {
		return err
	}
	if got != "" && got != kind {
		return fmt.Errorf("postgres: key %q holds a %s, not a %s", key, got, kind)
	}
	return nil
}

// create runs f, which may add rows for key, once key is known to be a kind or
// missing. An empty kind takes any.
//
// The lock is what keeps a key to one type. No row exists yet for two servers
// to queue on, and without it one could make a hash while the other makes a
// list. Changing or deleting a row that's there doesn't need it.
func (d *db) create(ctx context.Context, key, kind string, f func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, qLock, lockID(key)); err != nil {
			return err
		}
		if kind != "" {
			if err := want(ctx, tx, key, kind); err != nil {
				return err
			}
		}
		return f(tx)
	})
}

// incr adds to a value of one kind and scans the result into dest: update if
// it's there, insert if not. It's pgx.ErrNoRows if neither could.
func (d *db) incr(ctx context.Context, key, kind, update, insert string, dest any, args ...any) error {
	args = append([]any{[]byte(key)}, args...)
	err := d.pool.QueryRow(ctx, update, args...).Scan(dest)
	if errors.Is(err, pgx.ErrNoRows) {
		err = d.create(ctx, key, kind, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, insert, args...).Scan(dest)
		})
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "22003" { // numeric_value_out_of_range
		return errors.New("postgres: increment or decrement would overflow")
	}
	return err
}

func (d *db) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	var b []byte
	err := d.incr(ctx, key, "string", qStrIncr, qStrIncrNew, &b, delta)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("postgres: key %q is not an integer", key)
	}
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(string(b), 10, 64)
}

func (d *db) Get(ctx context.Context, key string) (int64, error) {
	s, ok, err := d.getStr(ctx, key)
	if err != nil || !ok {
		return 0, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("postgres: key %q is not an integer", key)
	}
	return n, nil
}

func (d *db) GetStr(ctx context.Context, key string) (string, error) {
	s, _, err := d.getStr(ctx, key)
	return s, err
}

func (d *db) getStr(ctx context.Context, key string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	var b []byte
	err := d.pool.QueryRow(ctx, qStrGet, []byte(key)).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, want(ctx, d.pool, key, "string")
	}
	return string(b), err == nil, err
}

// SetStr replaces whatever key held, of any type.
func (d *db) SetStr(ctx context.Context, key, value string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	if tag, err := d.pool.Exec(ctx, qStrUpdate, []byte(key), []byte(value)); err != nil || tag.RowsAffected() > 0 {
		return err
	}
	return d.create(ctx, key, "", func(tx pgx.Tx) error {
		if err := del(ctx, tx, key); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, qStrInsert, []byte(key), []byte(value))
		return err
	})
}

func (d *db) Del(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return d.create(ctx, key, "", func(tx pgx.Tx) error { return del(ctx, tx, key) })
}

func del(ctx context.Context, tx pgx.Tx, key string) error {
	for _, q := range []string{qStrDel, qHashDel, qSetDel, qListDel} {
		if _, err := tx.Exec(ctx, q, []byte(key)); err != nil {
			return err
		}
	}
	return nil
}

func (d *db) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	var n int64
	if err := d.incr(ctx, key, "hash", qHashIncr, qHashIncrNew, &n, []byte(field), delta); err != nil {
		return 0, err
	}
	return n, nil
}

func (d *db) HSet(ctx context.Context, key, field string, value int64) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	args := []any{[]byte(key), []byte(field), value}
	if tag, err := d.pool.Exec(ctx, qHashUpdate, args...); err != nil || tag.RowsAffected() > 0 {
		return err
	}
	return d.create(ctx, key, "hash", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, qHashInsert, args...)
		return err
	})
}

func (d *db) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	out := map[string]int64{}
	var field []byte
	var n int64
	err := d.each(ctx, key, "hash", qHashAll, nil, []any{&field, &n}, func() { out[string(field)] = n })
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *db) ZIncr(ctx context.Context, key, member string, delta int64) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	var score float64
	if err := d.incr(ctx, key, "sorted set", qSetIncr, qSetIncrNew, &score, []byte(member), float64(delta)); err != nil {
		return 0, err
	}
	return int64(score), nil
}

func (d *db) ZScore(ctx context.Context, key, member string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	var score float64
	err := d.pool.QueryRow(ctx, qSetScore, []byte(key), []byte(member)).Scan(&score)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, want(ctx, d.pool, key, "sorted set")
	}
	return int64(score), err
}

func (d *db) ZTop(ctx context.Context, key string, n int) ([]store.Entry, error) {
	if n <= 0 {
		return nil, nil
	}
	out := []store.Entry{}
	var member []byte
	var score float64
	err := d.each(ctx, key, "sorted set", qSetTop, []any{n}, []any{&member, &score}, func() {
		out = append(out, store.Entry{Member: string(member), Score: int64(score)})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (d *db) ZRem(ctx context.Context, key, member string) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	if tag, err := d.pool.Exec(ctx, qSetRem, []byte(key), []byte(member)); err != nil || tag.RowsAffected() > 0 {
		return err
	}
	return want(ctx, d.pool, key, "sorted set")
}

func (d *db) ListPush(ctx context.Context, key, value string, limit int) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	return d.create(ctx, key, "list", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, qListPush, []byte(key), []byte(value)); err != nil || limit <= 0 {
			return err
		}
		_, err := tx.Exec(ctx, qListTrim, []byte(key), limit)
		return err
	})
}

func (d *db) ListRange(ctx context.Context, key string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	out := []string{}
	var value []byte
	err := d.each(ctx, key, "list", qListRange, []any{n}, []any{&value}, func() { out = append(out, string(value)) })
	if err != nil {
		return nil, err
	}
	return out, nil
}

// each runs q on key, scanning every row into dest and calling f after each.
// No rows is an error if key holds something other than a kind.
func (d *db) each(ctx context.Context, key, kind, q string, args, dest []any, f func()) error {
	ctx, cancel := context.WithTimeout(ctx, opTimeout)
	defer cancel()
	rows, err := d.pool.Query(ctx, q, append([]any{[]byte(key)}, args...)...)
	if err != nil {
		return err
	}
	tag, err := pgx.ForEachRow(rows, dest, func() error { f(); return nil })
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	return want(ctx, d.pool, key, kind)
}

// Close waits for calls in progress and closes every connection.
func (d *db) Close() error {
	d.pool.Close()
	return nil
}
