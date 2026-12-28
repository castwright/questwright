// Package store is a small key/counter/leaderboard store: counters, sorted
// sets, integer hashes, strings and capped lists. The Redis implementation
// shares state between every process that points at the same Redis, even on
// other hosts; the in-memory one is for tests and single-process use. Package
// store/sqlite keeps state in a file, and store/postgres in a Postgres database.
package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Entry is one ranked member of a leaderboard.
type Entry struct {
	Member string
	Score  int64
}

// Store is the persistence surface features use. Counters are plain integers;
// leaderboards are sorted sets (ZIncr maintains the ranking as it increments).
type Store interface {
	Incr(ctx context.Context, key string, delta int64) (int64, error)
	Get(ctx context.Context, key string) (int64, error)
	ZIncr(ctx context.Context, key, member string, delta int64) (int64, error)
	ZScore(ctx context.Context, key, member string) (int64, error)
	ZTop(ctx context.Context, key string, n int) ([]Entry, error)
	ZRem(ctx context.Context, key, member string) error // remove a member from a sorted set
	// Hash ops — structured per-entity records (e.g. an IdleRPG player sheet).
	HIncr(ctx context.Context, key, field string, delta int64) (int64, error)
	HSet(ctx context.Context, key, field string, value int64) error
	HGetAll(ctx context.Context, key string) (map[string]int64, error)
	// String ops — small text values (identity→account links, password hashes).
	SetStr(ctx context.Context, key, value string) error
	GetStr(ctx context.Context, key string) (string, error)
	Del(ctx context.Context, key string) error
	// List ops — a capped, newest-first log (e.g. the IdleRPG activity feed).
	ListPush(ctx context.Context, key, value string, limit int) error // prepend, then trim to cap newest
	ListRange(ctx context.Context, key string, n int) ([]string, error)
	Close() error
}

const opTimeout = 3 * time.Second

// --- Redis-backed (shared across bots/hosts) ---

type redisStore struct {
	c      *redis.Client
	prefix string
}

// NewRedis returns a Store on its own Redis client.
// prefix namespaces all keys (e.g. "questwright:").
func NewRedis(addr, password, prefix string) Store {
	return &redisStore{
		// Or opTimeout wouldn't cover waiting for a reply.
		c:      redis.NewClient(&redis.Options{Addr: addr, Password: password, ContextTimeoutEnabled: true}),
		prefix: prefix,
	}
}

func (s *redisStore) k(key string) string { return s.prefix + key }

func (s *redisStore) ctx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, opTimeout)
}

// onceInt and onceFloat are commands the client mustn't send again by itself.
// If only the reply got lost, that would add the same thing twice.
type (
	onceInt   struct{ *redis.IntCmd }
	onceFloat struct{ *redis.FloatCmd }
)

func (onceInt) NoRetry() bool   { return true }
func (onceFloat) NoRetry() bool { return true }

func (s *redisStore) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	cmd := redis.NewIntCmd(ctx, "incrby", s.k(key), delta)
	_ = s.c.Process(ctx, onceInt{cmd})
	return cmd.Result()
}

func (s *redisStore) Get(ctx context.Context, key string) (int64, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	v, err := s.c.Get(ctx, s.k(key)).Int64()
	if err == redis.Nil {
		return 0, nil
	}
	return v, err
}

func (s *redisStore) ZIncr(ctx context.Context, key, member string, delta int64) (int64, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	cmd := redis.NewFloatCmd(ctx, "zincrby", s.k(key), float64(delta), member)
	_ = s.c.Process(ctx, onceFloat{cmd})
	f, err := cmd.Result()
	return int64(f), err
}

func (s *redisStore) ZScore(ctx context.Context, key, member string) (int64, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	f, err := s.c.ZScore(ctx, s.k(key), member).Result()
	if err == redis.Nil {
		return 0, nil
	}
	return int64(f), err
}

func (s *redisStore) ZTop(ctx context.Context, key string, n int) ([]Entry, error) {
	if n <= 0 {
		return nil, nil
	}
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	zs, err := s.c.ZRevRangeWithScores(ctx, s.k(key), 0, int64(n-1)).Result()
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(zs))
	for _, z := range zs {
		m, _ := z.Member.(string)
		out = append(out, Entry{Member: m, Score: int64(z.Score)})
	}
	return out, nil
}

func (s *redisStore) ZRem(ctx context.Context, key, member string) error {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	return s.c.ZRem(ctx, s.k(key), member).Err()
}

func (s *redisStore) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	cmd := redis.NewIntCmd(ctx, "hincrby", s.k(key), field, delta)
	_ = s.c.Process(ctx, onceInt{cmd})
	return cmd.Result()
}

func (s *redisStore) HSet(ctx context.Context, key, field string, value int64) error {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	return s.c.HSet(ctx, s.k(key), field, value).Err()
}

func (s *redisStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	raw, err := s.c.HGetAll(ctx, s.k(key)).Result()
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(raw))
	for f, v := range raw {
		n, _ := strconv.ParseInt(v, 10, 64)
		out[f] = n
	}
	return out, nil
}

func (s *redisStore) SetStr(ctx context.Context, key, value string) error {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	return s.c.Set(ctx, s.k(key), value, 0).Err()
}

func (s *redisStore) GetStr(ctx context.Context, key string) (string, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	v, err := s.c.Get(ctx, s.k(key)).Result()
	if err == redis.Nil {
		return "", nil
	}
	return v, err
}

func (s *redisStore) Del(ctx context.Context, key string) error {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	return s.c.Del(ctx, s.k(key)).Err()
}

func (s *redisStore) ListPush(ctx context.Context, key, value string, limit int) error {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	pipe := s.c.TxPipeline()
	pipe.LPush(ctx, s.k(key), value)
	if limit > 0 {
		pipe.LTrim(ctx, s.k(key), 0, int64(limit-1))
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (s *redisStore) ListRange(ctx context.Context, key string, n int) ([]string, error) {
	ctx, cancel := s.ctx(ctx)
	defer cancel()
	if n <= 0 {
		return nil, nil
	}
	return s.c.LRange(ctx, s.k(key), 0, int64(n-1)).Result()
}

func (s *redisStore) Close() error { return s.c.Close() }

// --- In-memory (single process; for tests and trying things out) ---

// memStore behaves as the Redis store does, so what passes on it passes there:
// one type per key, errors on overflow, the same order for ties.
type memStore struct {
	mu   sync.Mutex
	keys map[string]any // a string, memHash, memSet or memList
}

type (
	memHash map[string]int64
	memSet  map[string]float64 // Redis scores are doubles
	memList []string           // newest first
)

// NewMem returns an in-process Store.
func NewMem() Store { return &memStore{keys: map[string]any{}} }

// memGet returns what key holds, or a zero T if there's no such key. It fails if
// key holds another type. The caller must hold mu.
func memGet[T any](ctx context.Context, m *memStore, key string) (v T, found bool, err error) {
	if err := ctx.Err(); err != nil {
		return v, false, err
	}
	held, found := m.keys[key]
	if !found {
		return v, false, nil
	}
	v, ok := held.(T)
	if !ok {
		return v, false, fmt.Errorf("store: key %q holds another type", key)
	}
	return v, true, nil
}

// addInt is a + b, or an error if that doesn't fit.
func addInt(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, errors.New("store: increment or decrement would overflow")
	}
	return a + b, nil
}

func (m *memStore) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, found, err := memGet[string](ctx, m, key)
	if err != nil {
		return 0, err
	}
	var n int64
	if found {
		n, err = strconv.ParseInt(s, 10, 64)
		if err != nil || strconv.FormatInt(n, 10) != s { // Redis takes "5", not "+5" or "05"
			return 0, fmt.Errorf("store: key %q is not an integer", key)
		}
	}
	if n, err = addInt(n, delta); err != nil {
		return 0, err
	}
	m.keys[key] = strconv.FormatInt(n, 10)
	return n, nil
}

func (m *memStore) Get(ctx context.Context, key string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, found, err := memGet[string](ctx, m, key)
	if err != nil || !found {
		return 0, err
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("store: key %q is not an integer", key)
	}
	return n, nil
}

func (m *memStore) ZIncr(ctx context.Context, key, member string, delta int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	z, found, err := memGet[memSet](ctx, m, key)
	if err != nil {
		return 0, err
	}
	if !found {
		z = memSet{}
		m.keys[key] = z
	}
	z[member] += float64(delta)
	return int64(z[member]), nil
}

func (m *memStore) ZScore(ctx context.Context, key, member string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	z, _, err := memGet[memSet](ctx, m, key)
	return int64(z[member]), err
}

func (m *memStore) ZTop(ctx context.Context, key string, n int) ([]Entry, error) {
	if n <= 0 {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	z, _, err := memGet[memSet](ctx, m, key)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(z))
	for member, score := range z {
		out = append(out, Entry{Member: member, Score: int64(score)})
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := z[out[i].Member], z[out[j].Member]; a != b {
			return a > b
		}
		return out[i].Member > out[j].Member
	})
	return out[:min(n, len(out))], nil
}

func (m *memStore) ZRem(ctx context.Context, key, member string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	z, _, err := memGet[memSet](ctx, m, key)
	if err != nil {
		return err
	}
	delete(z, member)
	if len(z) == 0 {
		delete(m.keys, key) // an empty set is no key at all
	}
	return nil
}

// hash returns the hash at key, making it if it isn't there. The caller must
// hold mu, and put something in it.
func (m *memStore) hash(ctx context.Context, key string) (memHash, error) {
	h, found, err := memGet[memHash](ctx, m, key)
	if err == nil && !found {
		h = memHash{}
		m.keys[key] = h
	}
	return h, err
}

func (m *memStore) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, err := m.hash(ctx, key)
	if err != nil {
		return 0, err
	}
	n, err := addInt(h[field], delta)
	if err != nil {
		return 0, err
	}
	h[field] = n
	return n, nil
}

func (m *memStore) HSet(ctx context.Context, key, field string, value int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, err := m.hash(ctx, key)
	if err != nil {
		return err
	}
	h[field] = value
	return nil
}

func (m *memStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, _, err := memGet[memHash](ctx, m, key)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(h))
	maps.Copy(out, h)
	return out, nil
}

// SetStr replaces whatever key held, of any type.
func (m *memStore) SetStr(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys[key] = value
	return nil
}

func (m *memStore) GetStr(ctx context.Context, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, _, err := memGet[string](ctx, m, key)
	return s, err
}

func (m *memStore) Del(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.keys, key)
	return nil
}

func (m *memStore) ListPush(ctx context.Context, key, value string, limit int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, _, err := memGet[memList](ctx, m, key)
	if err != nil {
		return err
	}
	l = append(memList{value}, l...)
	if limit > 0 && len(l) > limit {
		l = l[:limit]
	}
	m.keys[key] = l
	return nil
}

func (m *memStore) ListRange(ctx context.Context, key string, n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l, _, err := memGet[memList](ctx, m, key)
	if err != nil {
		return nil, err
	}
	return append([]string{}, l[:min(n, len(l))]...), nil
}

func (m *memStore) Close() error { return nil }
