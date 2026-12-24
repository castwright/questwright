package game

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/castwright/questwright/store"
)

// errNoHero is a write to the sheet of a hero who doesn't exist.
var errNoHero = errors.New("no hero under that key")

// heroStore refuses to write to a sheet that isn't there. A quest or a boss
// remembers who took part, and one of them can be wiped before it pays out: a
// plain write would leave them half a sheet. Every write a Manager makes goes
// through here, so no payout has to check. Setting "level" is what makes a hero,
// so that's always allowed.
type heroStore struct {
	store.Store
	mu sync.RWMutex // held to write while a sheet is deleted, so no write lands just after
}

func isSheet(key string) bool { return strings.HasPrefix(key, sheetKey("")) }

// exists is errNoHero if there's no hero on the sheet at key.
func (s *heroStore) exists(ctx context.Context, key string) error {
	sheet, err := s.HGetAll(ctx, key)
	if err != nil {
		return err
	}
	if _, ok := sheet["level"]; !ok {
		return errNoHero
	}
	return nil
}

func (s *heroStore) HIncr(ctx context.Context, key, field string, delta int64) (int64, error) {
	if isSheet(key) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if err := s.exists(ctx, key); err != nil {
			return 0, err
		}
	}
	return s.Store.HIncr(ctx, key, field, delta)
}

func (s *heroStore) HSet(ctx context.Context, key, field string, value int64) error {
	if isSheet(key) && field != "level" {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if err := s.exists(ctx, key); err != nil {
			return err
		}
	}
	return s.Store.HSet(ctx, key, field, value)
}

func (s *heroStore) Del(ctx context.Context, key string) error {
	if isSheet(key) {
		s.mu.Lock()
		defer s.mu.Unlock()
	}
	return s.Store.Del(ctx, key)
}
