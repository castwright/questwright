package store

import (
	"context"
	"fmt"
	"regexp"
)

// DefaultWorld is the world a self-hosted install runs when none is configured.
const DefaultWorld = "default"

var worldRE = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

// ValidWorld reports whether id is a usable world ID: 1–32 characters of
// lowercase letters, digits and hyphens.
func ValidWorld(id string) bool { return worldRE.MatchString(id) }

// WorldPrefix is the key prefix Scoped adds for world.
func WorldPrefix(world string) string { return "w:" + world + ":" }

// Scoped returns a view of s in which every key is prefixed with
// "w:<world>:", so worlds sharing one backing store never see each other's
// state. Sorted-set members, hash fields and values pass through unchanged.
//
// Scoped panics on an invalid world ID: validate config with ValidWorld first.
// Closing a scoped view is a no-op; whoever opened s closes it.
func Scoped(s Store, world string) Store {
	if !ValidWorld(world) {
		panic(fmt.Sprintf("store: invalid world ID %q", world))
	}
	return &scoped{s: s, prefix: WorldPrefix(world)}
}

type scoped struct {
	s      Store
	prefix string
}

func (w *scoped) k(key string) string { return w.prefix + key }

func (w *scoped) Incr(ctx context.Context, key string, delta int64) (int64, error) {
	return w.s.Incr(ctx, w.k(key), delta)
}

func (w *scoped) Get(ctx context.Context, key string) (int64, error) {
	return w.s.Get(ctx, w.k(key))
}

func (w *scoped) ZIncr(ctx context.Context, key, member string, delta int64) (int64, error) {
	return w.s.ZIncr(ctx, w.k(key), member, delta)
}

func (w *scoped) ZScore(ctx context.Context, key, member string) (int64, error) {
	return w.s.ZScore(ctx, w.k(key), member)
}

func (w *scoped) ZTop(ctx context.Context, key string, n int) ([]Entry, error) {
	return w.s.ZTop(ctx, w.k(key), n)
}

func (w *scoped) ZRem(ctx context.Context, key, member string) error {
	return w.s.ZRem(ctx, w.k(key), member)
}

func (w *scoped) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	return w.s.HIncr(ctx, w.k(key), field, delta)
}

func (w *scoped) HSet(ctx context.Context, key, field string, value int64) error {
	return w.s.HSet(ctx, w.k(key), field, value)
}

func (w *scoped) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	return w.s.HGetAll(ctx, w.k(key))
}

func (w *scoped) SetStr(ctx context.Context, key, value string) error {
	return w.s.SetStr(ctx, w.k(key), value)
}

func (w *scoped) GetStr(ctx context.Context, key string) (string, error) {
	return w.s.GetStr(ctx, w.k(key))
}

func (w *scoped) Del(ctx context.Context, key string) error {
	return w.s.Del(ctx, w.k(key))
}

func (w *scoped) ListPush(ctx context.Context, key, value string, limit int) error {
	return w.s.ListPush(ctx, w.k(key), value, limit)
}

func (w *scoped) ListRange(ctx context.Context, key string, n int) ([]string, error) {
	return w.s.ListRange(ctx, w.k(key), n)
}

func (w *scoped) Close() error { return nil }
