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
	mu   sync.RWMutex // held to write while a sheet is deleted, so no write lands just after
	here sync.Map     // the sheets known to be there. Only add one under mu
	dels int          // how many sheets have been deleted, under mu
}

// recheck forgets who's known to be there. A tick starts with it, so a sheet that
// somebody deleted behind our back isn't written to for longer than that.
func (s *heroStore) recheck() { s.here.Clear() }

// HGetAll also notes that a hero is there, which saves exists from asking.
func (s *heroStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if !isSheet(key) {
		return s.Store.HGetAll(ctx, key)
	}
	s.mu.RLock()
	before := s.dels
	s.mu.RUnlock()
	sheet, err := s.Store.HGetAll(ctx, key) // not under mu: a wipe needn't wait for every read
	if _, ok := sheet["level"]; ok && err == nil {
		s.mu.RLock()
		if s.dels == before { // or it may be gone since
			s.here.Store(key, true)
		}
		s.mu.RUnlock()
	}
	return sheet, err
}

// wonBy is what a hero picks up in a fight, kept outside the sheet, and the look
// they picked. A fight can end after its hero was wiped, and so can a visit to
// the mirror, so these need a hero to be there too.
func wonBy(hero string) []string {
	return []string{petKey(hero), bestiaryKey(hero), collectionKey(hero), dungeonKey(hero), lookKey(hero), beenKey(hero)}
}

// winner is the hero who writes to key, if it's one of wonBy's.
func winner(key string) (hero string, ok bool) {
	if key == realmBestiaryKey() {
		return "", false
	}
	if key == bestiaryKey("realm") { // the one hero whose key isn't the prefix and their name
		return "realm", true
	}
	for _, prefix := range wonBy("") {
		if hero, ok = strings.CutPrefix(key, prefix); ok {
			return hero, true
		}
	}
	return "", false
}

func isSheet(key string) bool { return strings.HasPrefix(key, sheetKey("")) }

// exists is errNoHero if there's no hero on the sheet at key. Hold mu.
func (s *heroStore) exists(ctx context.Context, key string) error {
	if _, ok := s.here.Load(key); ok {
		return nil
	}
	sheet, err := s.Store.HGetAll(ctx, key)
	if err != nil {
		return err
	}
	if _, ok := sheet["level"]; !ok {
		return errNoHero
	}
	s.here.Store(key, true)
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
	if hero, ok := winner(key); ok {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if err := s.exists(ctx, sheetKey(hero)); err != nil {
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

func (s *heroStore) SetStr(ctx context.Context, key, value string) error {
	if hero, ok := winner(key); ok {
		s.mu.RLock()
		defer s.mu.RUnlock()
		if err := s.exists(ctx, sheetKey(hero)); err != nil {
			return err
		}
	}
	return s.Store.SetStr(ctx, key, value)
}

// Del on a sheet takes what its hero won with it, in one go: a fight that ends
// before is erased, and one that ends after finds nobody there.
func (s *heroStore) Del(ctx context.Context, key string) error {
	if isSheet(key) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.dels++
		s.here.Delete(key)
		for _, k := range wonBy(strings.TrimPrefix(key, sheetKey(""))) {
			if err := s.Store.Del(ctx, k); err != nil {
				return err
			}
		}
	}
	return s.Store.Del(ctx, key)
}
