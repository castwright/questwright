package game

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"

	"github.com/castwright/questwright/store"
)

// A hero's key can be a platform user ID, or an account that others are linked
// to, so nothing public carries it. What the public gets is an ID: the key
// hashed with a secret the world keeps. Without the secret, trying every user
// ID there is would turn it back into the key.

// idSecretKey is under "overlay:" because the overlay had these IDs first.
const idSecretKey = "overlay:idkey"

const (
	idScan      = 5000 // the most heroes looked through for an ID, as in ReadRanking
	shortID     = 8    // characters of an ID that chat shows, and accepts
	secretBytes = 32
)

// loadHeroIDs makes the world's secret on its first run.
func (m *Manager) loadHeroIDs(ctx context.Context) error {
	enc, err := m.store.GetStr(ctx, idSecretKey)
	if err != nil || enc != "" {
		return err
	}
	return m.store.SetStr(ctx, idSecretKey, base64.StdEncoding.EncodeToString(newSecret()))
}

func newSecret() []byte {
	b := make([]byte, secretBytes)
	_, _ = rand.Read(b) // never fails: it crashes the program instead
	return b
}

// fallbackSecret is for a reader whose world has no secret yet, or can't be
// asked. Its IDs only mean something to this process.
var fallbackSecret = sync.OnceValue(newSecret)

// heroIDs hashes keys for one world.
type heroIDs []byte

func readHeroIDs(ctx context.Context, st store.Store) heroIDs {
	enc, _ := st.GetStr(ctx, idSecretKey)
	if b, err := base64.StdEncoding.DecodeString(enc); err == nil && len(b) > 0 {
		return b
	}
	return fallbackSecret()
}

func (h heroIDs) of(key string) string {
	mac := hmac.New(sha256.New, h)
	mac.Write([]byte(key))
	return hex.EncodeToString(mac.Sum(nil)[:12])
}

// HeroID is the hero under key as the public knows them. It stays the same
// across restarts.
func HeroID(ctx context.Context, st store.Store, key string) string {
	return readHeroIDs(ctx, st).of(key)
}

// HeroByID finds the key behind a HeroID, for a hero on the boards.
func HeroByID(ctx context.Context, st store.Store, id string) (string, bool) {
	if len(id) != len(heroIDs(nil).of("")) {
		return "", false
	}
	keys, err := heroesByID(ctx, st, id)
	if err != nil || len(keys) == 0 {
		return "", false
	}
	return keys[0], true
}

// HeroRef is a hero on the boards: the key we keep them under, which is
// private, and the ID the public gets.
type HeroRef struct {
	Key string `json:"-"`
	ID  string `json:"key"`
}

// ReadHeroRefs lists the heroes on the boards, highest level first, as many as
// HeroByID can find. It's for callers that look up many IDs, or page through.
func ReadHeroRefs(ctx context.Context, st store.Store) ([]HeroRef, error) {
	top, err := st.ZTop(ctx, boardKey(), idScan)
	if err != nil {
		return nil, fmt.Errorf("heroes on the boards: %w", err)
	}
	ids := readHeroIDs(ctx, st)
	out := make([]HeroRef, len(top))
	for i, e := range top {
		out[i] = HeroRef{Key: e.Member, ID: ids.of(e.Member)}
	}
	return out, nil
}

// heroesByID finds every hero on the boards whose ID starts with prefix.
func heroesByID(ctx context.Context, st store.Store, prefix string) ([]string, error) {
	prefix = strings.ToLower(prefix)
	if len(prefix) < shortID || strings.Trim(prefix, "0123456789abcdef") != "" {
		return nil, nil // not an ID: don't read the boards for it
	}
	top, err := st.ZTop(ctx, boardKey(), idScan)
	if err != nil {
		return nil, fmt.Errorf("heroes by ID: %w", err)
	}
	ids := readHeroIDs(ctx, st)
	var out []string
	for _, e := range top {
		if strings.HasPrefix(ids.of(e.Member), prefix) {
			out = append(out, e.Member)
		}
	}
	return out, nil
}
