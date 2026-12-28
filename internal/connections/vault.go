// Package connections holds the OAuth tokens a streamer grants when they
// connect a channel, and the bot accounts' own tokens. Tokens are encrypted at
// rest, refreshed before they expire, and saved again when they change.
package connections

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/castwright/questwright/store"
)

// ErrNoKey means no encryption key is configured, so tokens can't be stored.
var ErrNoKey = errors.New("no secrets key: set secrets_key_env to an environment variable holding a base64 32-byte key")

// ErrUnreadable means there's a grant that this key doesn't open. Trying again
// won't help.
var ErrUnreadable = errors.New("can't read the stored grant")

// Token is one stored grant.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Expiry       time.Time `json:"expiry,omitzero"`
	Scopes       []string  `json:"scopes,omitempty"`
	Account      Account   `json:"account,omitzero"` // empty if it was stored before these were kept
}

// Account is who a grant belongs to on its platform.
type Account struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ParseKey decodes a base64 (standard or URL, padded or not) 32-byte key.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, ErrNoKey
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if k, err := enc.DecodeString(s); err == nil {
			if len(k) != 32 {
				return nil, fmt.Errorf("secrets key is %d bytes; want 32 (e.g. `openssl rand -base64 32`)", len(k))
			}
			return k, nil
		}
	}
	return nil, errors.New("secrets key isn't base64")
}

// Vault stores tokens in a store, sealed with AES-256-GCM. Each token is bound
// to its storage key, so a sealed token copied to another slot won't open.
type Vault struct {
	st   store.Store
	aead cipher.AEAD

	// writes makes changes to grants take turns, so a refresh can't put back one
	// that was just deleted or replaced. It's held over the store calls that
	// takes. Only grant writes wait for it: nothing that plays the game does.
	writes sync.Mutex
	live   map[string]*grant // by key: the grants in use. Needs writes
}

// NewVault seals tokens with key (32 bytes) into st.
func NewVault(st store.Store, key []byte) (*Vault, error) {
	if len(key) == 0 {
		return nil, ErrNoKey
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &Vault{st: st, aead: aead, live: map[string]*grant{}}, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secrets key is %d bytes; want 32", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// WorldKey is where a world's grant for an adapter lived when a world had one
// channel per platform. Grants stored there still count.
func WorldKey(world, adapter string) string { return store.WorldPrefix(world) + "conn:" + adapter }

// BotKey is where an adapter's own bot-account grant lives.
func BotKey(adapter string) string { return "conn:bot:" + adapter }

// ChannelKey is where the grant for one channel on an adapter lives. It isn't
// under a world: the streamer granted it for their channel, whichever world
// that plays in.
func ChannelKey(adapter, channel string) string {
	return "conn:channel:" + adapter + ":" + strings.ToLower(channel)
}

// Put seals t and stores it at key.
func (v *Vault) Put(ctx context.Context, key string, t Token) error {
	v.writes.Lock()
	defer v.writes.Unlock()
	return v.replaced(key, v.put(ctx, key, t))
}

// replaced has whoever asks for the grant at key next read it again. If err says
// the store still has the old one, that's still in use. The caller holds writes.
func (v *Vault) replaced(key string, err error) error {
	if err == nil {
		delete(v.live, key)
	}
	return err
}

// refreshed saves t over the grant whose access token was old. A grant that's
// been replaced since keeps its replacement, and one that's been deleted stays
// deleted.
func (v *Vault) refreshed(ctx context.Context, key, old string, t Token) error {
	v.writes.Lock()
	defer v.writes.Unlock()
	cur, ok, err := v.Get(ctx, key)
	switch {
	case err != nil:
		return err
	case !ok:
		return fmt.Errorf("%s: the grant was removed: %w", key, ErrReconnect)
	case cur.AccessToken != old:
		return nil
	}
	t.Account = cur.Account // a refresh doesn't change whose it is
	return v.put(ctx, key, t)
}

func (v *Vault) put(ctx context.Context, key string, t Token) error {
	plain, err := json.Marshal(t)
	if err != nil {
		return err
	}
	return v.st.SetStr(ctx, key, seal(v.aead, plain, []byte(key)))
}

// withdrawn is what's stored where a grant was taken back. It isn't a sealed
// value, so nothing can pass for it.
const withdrawn = "withdrawn"

// Withdraw forgets the token at key, like Delete, and remembers that it did
// until the next Put. That's how a caller with an older grant to fall back on
// knows not to.
func (v *Vault) Withdraw(ctx context.Context, key string) error {
	v.writes.Lock()
	defer v.writes.Unlock()
	return v.replaced(key, v.st.SetStr(ctx, key, withdrawn))
}

// Withdrawn reports whether the grant at key was withdrawn and not replaced.
func (v *Vault) Withdrawn(ctx context.Context, key string) (bool, error) {
	s, err := v.st.GetStr(ctx, key)
	return s == withdrawn, err
}

// Get opens the token at key. ok is false when there's none.
func (v *Vault) Get(ctx context.Context, key string) (t Token, ok bool, err error) {
	sealed, err := v.st.GetStr(ctx, key)
	if err != nil || sealed == "" || sealed == withdrawn {
		return Token{}, false, err
	}
	plain, err := open(v.aead, sealed, []byte(key))
	if err != nil {
		return Token{}, false, fmt.Errorf("token at %s: %w: %w", key, ErrUnreadable, err)
	}
	if err := json.Unmarshal(plain, &t); err != nil {
		return Token{}, false, fmt.Errorf("token at %s: %w: %w", key, ErrUnreadable, err)
	}
	return t, true, nil
}

// Delete forgets the token at key.
func (v *Vault) Delete(ctx context.Context, key string) error {
	v.writes.Lock()
	defer v.writes.Unlock()
	return v.replaced(key, v.st.Del(ctx, key))
}

// seal returns base64(nonce ‖ ciphertext) with ad as additional data.
func seal(aead cipher.AEAD, plain, ad []byte) string {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, ad))
}

func open(aead cipher.AEAD, sealed string, ad []byte) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < aead.NonceSize() {
		return nil, errors.New("not a sealed value")
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], ad)
	if err != nil {
		return nil, errors.New("can't decrypt: wrong key, or it was moved or tampered with")
	}
	return plain, nil
}

// Sealer seals small values (cookies, flow state) with AES-256-GCM, bound to
// an additional-data label so a value sealed for one use won't open as another.
type Sealer struct{ aead cipher.AEAD }

// NewSealer seals with key (32 bytes).
func NewSealer(key []byte) (*Sealer, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// Seal returns plain sealed under ad, URL-safe.
func (s *Sealer) Seal(plain []byte, ad string) string { return seal(s.aead, plain, []byte(ad)) }

// Open reverses Seal.
func (s *Sealer) Open(sealed, ad string) ([]byte, error) { return open(s.aead, sealed, []byte(ad)) }
