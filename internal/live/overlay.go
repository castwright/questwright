package live

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/castwright/questwright/game"
)

const (
	streamRate    = 60  // overlay requests a minute per world
	overlayHeroes = 300 // the most heroes one answer lists
)

// Chatter is one chat identity behind a hero.
type Chatter struct {
	Platform string `json:"platform"`
	UserID   string `json:"user_id"`
	Login    string `json:"login"` // Twitch only: the login they last chatted under here, or ""
}

// OverlayHero is an online hero as a stream overlay sees them. It never
// carries the hero's key: that can be a linked account from somewhere else.
type OverlayHero struct {
	ID    string    `json:"id"` // stable, and says nothing about who they are
	Name  string    `json:"name"`
	Class string    `json:"class"`
	Race  string    `json:"race"`
	Level int64     `json:"level"`
	HP    int64     `json:"hp"`
	MaxHP int64     `json:"max_hp"`
	Chat  []Chatter `json:"chat"`
}

type overlayView struct {
	Heroes []OverlayHero `json:"heroes"`
}

// rateLimit allows max calls a minute, in fixed windows.
type rateLimit struct {
	max int

	mu    sync.Mutex
	start time.Time
	n     int
}

// take uses one call, or says how long until there's another.
func (l *rateLimit) take(now time.Time) (wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if since := now.Sub(l.start); since >= time.Minute || since < 0 {
		l.start, l.n = now, 0
	}
	if l.n >= l.max {
		return time.Minute - now.Sub(l.start), false
	}
	l.n++
	return 0, true
}

// streamer checks the world's stream token and then the rate limit, so
// strangers can't use up the overlay's share. When it's false, it has already
// answered.
func (a *API) streamer(w http.ResponseWriter, r *http.Request, l *rateLimit) bool {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(a.c.StreamToken))
	if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeErr(w, http.StatusUnauthorized, "missing or wrong stream token")
		return false
	}
	if wait, ok := l.take(a.c.Now()); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		writeErr(w, http.StatusTooManyRequests, "too many requests")
		return false
	}
	return true
}

// overlay lists who's online and which chatters they are, for a trusted
// overlay to draw. It's behind the stream token because no public endpoint may
// say which accounts belong together.
func (a *API) overlay(w http.ResponseWriter, r *http.Request) {
	if !a.streamer(w, r, &a.overlayLimit) {
		return
	}
	body, err := json.Marshal(overlayView{Heroes: a.overlayHeroes(r.Context())})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "can't list heroes")
		return
	}
	sum := sha256.Sum256(body)
	tag := `"` + hex.EncodeToString(sum[:16]) + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "private, no-cache")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func (a *API) overlayHeroes(ctx context.Context) []OverlayHero {
	type entry struct {
		key string
		game.Brief
	}
	var online []entry
	for _, key := range a.c.Game.Online() {
		if b, ok := game.ReadBrief(ctx, a.c.Store, key); ok {
			online = append(online, entry{key, b})
		}
	}
	// Online is sorted by key, so ties keep the same order between polls.
	sort.SliceStable(online, func(i, j int) bool { return online[i].Level > online[j].Level })
	if len(online) > overlayHeroes {
		online = online[:overlayHeroes]
	}
	out := make([]OverlayHero, 0, len(online))
	for _, e := range online {
		h := OverlayHero{
			ID: a.overlayID(e.key), Name: e.Name, Class: e.Class, Race: e.Race,
			Level: e.Level, HP: e.HP, MaxHP: e.MaxHP, Chat: []Chatter{},
		}
		if h.Name == "" {
			h.Name = "Hero" // the key is the only other name there is, and it's private
		}
		if a.c.Chatters != nil {
			h.Chat = append(h.Chat, a.c.Chatters(ctx, e.key)...)
		}
		out = append(out, h)
	}
	return out
}

// overlayID hides a hero's key. The hash is keyed with a secret the token's
// holder doesn't have: platform user IDs are short enough to guess otherwise.
func (a *API) overlayID(key string) string {
	mac := hmac.New(sha256.New, a.c.IDKey)
	mac.Write([]byte(key))
	return hex.EncodeToString(mac.Sum(nil)[:12])
}
