package live

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/ratelimit"
)

const (
	streamRate    = 60  // overlay requests a minute per streamer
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

// Streamer is what one streamer's tools may see and do in a world.
type Streamer struct {
	Key      string                                          // the streamer: their tools share a rate limit
	Online   func() []string                                 // the heroes they may see, sorted by key
	Chatters func(ctx context.Context, key string) []Chatter // as Config.Chatters
	Tip      func(cents int64) bool                          // as Config.Tip

	GoingLive func() int // as Config.GoingLive
}

// tools is what one streamer's tools have used up.
type tools struct {
	overlay, tip, live ratelimit.Limit
	tips               tipLog
}

// toolsOf is the tools of the streamer with this key.
func (a *API) toolsOf(key string) *tools {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.tools[key]
	if t == nil {
		t = &tools{overlay: ratelimit.Limit{Max: streamRate}, tip: ratelimit.Limit{Max: tipRate}, live: ratelimit.Limit{Max: liveRate}}
		a.tools[key] = t
	}
	return t
}

// whose finds the streamer a token is for.
func (a *API) whose(ctx context.Context, token string) (Streamer, bool, error) {
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(a.c.StreamToken))
	if a.c.StreamToken != "" && subtle.ConstantTimeCompare(got[:], want[:]) == 1 {
		return Streamer{Online: a.c.Game.Online, Chatters: a.c.Chatters, Tip: a.c.Tip, GoingLive: a.c.GoingLive}, true, nil
	}
	if token == "" || a.c.Streamer == nil {
		return Streamer{}, false, nil
	}
	return a.c.Streamer(ctx, token)
}

// streamer checks the stream token and then the rate limit, so strangers can't
// use up the overlay's share. When it's false, it has already answered.
func (a *API) streamer(w http.ResponseWriter, r *http.Request, limit func(*tools) *ratelimit.Limit) (Streamer, *tools, bool) {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	var who Streamer
	ok := strings.EqualFold(scheme, "Bearer")
	if ok {
		var err error
		if who, ok, err = a.whose(r.Context(), token); err != nil {
			// Not a 401: tools take that as a bad token and give up.
			if r.Context().Err() == nil {
				a.log.Warn("can't tell whose stream token this is", "err", err)
			}
			writeErr(w, http.StatusServiceUnavailable, "can't check the stream token right now; try again in a moment")
			return who, nil, false
		}
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeErr(w, http.StatusUnauthorized, "missing or wrong stream token")
		return who, nil, false
	}
	t := a.toolsOf(who.Key)
	if wait, ok := limit(t).Take(a.c.Now()); !ok {
		ratelimit.SetRetryAfter(w.Header(), wait)
		writeErr(w, http.StatusTooManyRequests, "too many requests")
		return who, nil, false
	}
	return who, t, true
}

// overlay lists who's online and which chatters they are, for a trusted
// overlay to draw. It's behind the stream token because no public endpoint may
// say which accounts belong together.
func (a *API) overlay(w http.ResponseWriter, r *http.Request) {
	who, _, ok := a.streamer(w, r, func(t *tools) *ratelimit.Limit { return &t.overlay })
	if !ok {
		return
	}
	heroes, err := a.overlayHeroes(r.Context(), who)
	if err != nil {
		// Not a shorter list: the overlay would walk everyone off the stream.
		if r.Context().Err() == nil {
			a.log.Warn("can't read the heroes for the overlay", "err", err)
		}
		writeErr(w, http.StatusServiceUnavailable, "can't read the heroes right now; try again in a moment")
		return
	}
	body, err := json.Marshal(overlayView{Heroes: heroes})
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

func (a *API) overlayHeroes(ctx context.Context, who Streamer) ([]OverlayHero, error) {
	type entry struct {
		key string
		game.Brief
	}
	var online []entry
	for _, key := range who.Online() {
		if b, ok := game.ReadBrief(ctx, a.c.Store, key); ok {
			online = append(online, entry{key, b})
		} else if err := a.noHero(ctx, key); err != nil {
			return nil, err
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
			ID: a.heroID(ctx, e.key), Name: e.Name, Class: e.Class, Race: e.Race,
			Level: e.Level, HP: e.HP, MaxHP: e.MaxHP, Chat: []Chatter{},
		}
		if h.Name == "" {
			h.Name = "Hero" // the key is the only other name there is, and it's private
		}
		if who.Chatters != nil {
			h.Chat = append(h.Chat, who.Chatters(ctx, e.key)...)
		}
		out = append(out, h)
	}
	return out, nil
}
