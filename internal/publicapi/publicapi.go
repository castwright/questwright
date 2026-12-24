// Package publicapi is the versioned, read-only JSON API for third parties,
// served under /api/v1/ across every world. Anyone can call it, so it says no
// more than the public pages do: heroes go by their public ID and name, never
// by the account they're kept under.
//
// v1 is a promise. Its answers are the structs in v1.go and nothing else, so a
// change to a game type can't change them. docs/public-api.md documents every
// route, and a test holds the two together.
package publicapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/ratelimit"
	"github.com/castwright/questwright/store"
)

// Prefix is where the API is mounted.
const Prefix = "/api/v1/"

const (
	perMinute    = 120             // requests a minute per address
	maxAge       = 5 * time.Second // how long an answer is kept, here and by clients
	buildTimeout = 10 * time.Second
	keptAnswers  = 1000
	keptRosters  = 100

	defaultLimit = 25
	maxLimit     = 100
)

// World is one world as the API reads it.
type World struct {
	ID       string
	Ruleset  string
	Live     bool      // it's on air, so open game tabs count
	Channels []Channel // where to watch
	Game     *game.Manager
	Store    store.Store // the world-scoped store
}

// Worlds finds the running worlds. It's asked on every request, so worlds can
// come and go while the server runs. Both methods must be safe to call from
// many goroutines.
type Worlds interface {
	PublicWorlds() []World
	PublicWorld(id string) (World, bool)
}

// Config builds an API.
type Config struct {
	Worlds         Worlds
	TrustForwarded bool // see ratelimit.ClientIP
	Log            *slog.Logger
	Now            func() time.Time // nil is time.Now
}

// API serves /api/v1/.
type API struct {
	c       Config
	limit   ratelimit.ByAddress
	answers cache[answerKey, answer]
	rosters cache[*game.Manager, roster]
}

// answerKey names a kept answer. The world goes by its game, not its ID, so a
// world that's removed and made again never gets the old one's answers.
type answerKey struct {
	game *game.Manager
	what string
}

// answer is an encoded body, ready to send.
type answer struct {
	body []byte
	etag string
}

// New builds the API.
func New(c Config) *API {
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &API{
		c: c, limit: ratelimit.ByAddress{Max: perMinute},
		answers: cache[answerKey, answer]{ttl: maxAge, max: keptAnswers},
		rosters: cache[*game.Manager, roster]{ttl: maxAge, max: keptRosters},
	}
}

// failure is every error the API gives.
type failure struct {
	status int
	Text   string `json:"error"` // for people
	Code   string `json:"code"`  // for programs
}

func (f *failure) Error() string { return f.Text }

var (
	errNoRoute     = &failure{http.StatusNotFound, "no such route", "not_found"}
	errNoWorld     = &failure{http.StatusNotFound, "no such world", "no_such_world"}
	errNoHero      = &failure{http.StatusNotFound, "no such hero", "no_such_hero"}
	errMethod      = &failure{http.StatusMethodNotAllowed, "this API is read-only: use GET", "method_not_allowed"}
	errTooMany     = &failure{http.StatusTooManyRequests, "too many requests", "rate_limited"}
	errUnavailable = &failure{http.StatusServiceUnavailable, "the realm can't be read right now", "unavailable"}
)

type route struct {
	path  string
	serve func(*API, *http.Request) (answer, error)
}

var routes = []route{
	{"/api/v1/worlds", (*API).worlds},
	{"/api/v1/worlds/{id}", (*API).world},
	{"/api/v1/worlds/{id}/leaderboard", (*API).leaderboard},
	{"/api/v1/worlds/{id}/heroes/{hero}", (*API).hero},
	{"/api/v1/worlds/{id}/feed", (*API).feed},
}

// Routes lists every route's path, with {id} for a world and {hero} for a hero.
func Routes() []string {
	out := make([]string, len(routes))
	for i, rt := range routes {
		out[i] = rt.path
	}
	return out
}

// Handler serves everything under Prefix, at its full path.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.HandleFunc(rt.path, func(w http.ResponseWriter, r *http.Request) { a.serve(w, r, rt.serve) })
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { a.serve(w, r, nil) })
	return mux
}

// serve does what every route shares. A nil get is a route that isn't there.
func (a *API) serve(w http.ResponseWriter, r *http.Request, get func(*API, *http.Request) (answer, error)) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Expose-Headers", "ETag, Retry-After")
	h.Set("X-Content-Type-Options", "nosniff")
	if r.Method == http.MethodOptions && get != nil { // a CORS preflight: If-None-Match needs one
		h.Set("Allow", "GET, HEAD, OPTIONS")
		h.Set("Access-Control-Allow-Methods", "GET, HEAD")
		h.Set("Access-Control-Allow-Headers", "*")
		h.Set("Access-Control-Max-Age", "86400")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if wait, ok := a.limit.Take(ratelimit.ClientIP(r, a.c.TrustForwarded), a.c.Now()); !ok {
		ratelimit.SetRetryAfter(h, wait)
		a.fail(w, errTooMany)
		return
	}
	switch {
	case get == nil:
		a.fail(w, errNoRoute)
		return
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		h.Set("Allow", "GET, HEAD, OPTIONS")
		a.fail(w, errMethod)
		return
	}
	ans, err := get(a, r)
	if err != nil {
		a.fail(w, err)
		return
	}
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(int(maxAge/time.Second)))
	h.Set("ETag", ans.etag)
	if matches(r.Header.Values("If-None-Match"), ans.etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(ans.body)))
	_, _ = w.Write(ans.body)
}

// fail answers with err. Anything that isn't a failure is logged and kept from
// the client.
func (a *API) fail(w http.ResponseWriter, err error) {
	f, ok := err.(*failure)
	if !ok {
		a.c.Log.Warn("public API: can't answer", "err", err)
		f = errUnavailable
	}
	body, _ := json.Marshal(f)
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(f.status)
	_, _ = w.Write(append(body, '\n'))
}

// matches reports whether any If-None-Match header names etag. A proxy that
// compresses marks tags weak (W/), which is still the same answer.
func matches(headers []string, etag string) bool {
	for _, h := range headers {
		for tag := range strings.SplitSeq(h, ",") {
			tag = strings.TrimSpace(tag)
			if tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
				return true
			}
		}
	}
	return false
}

func encode(v any) (answer, error) {
	body, err := json.Marshal(v)
	if err != nil {
		return answer{}, err
	}
	sum := sha256.Sum256(body)
	return answer{body: append(body, '\n'), etag: `"` + hex.EncodeToString(sum[:16]) + `"`}, nil
}

// kept answers from the cache, or builds the answer to what about w.
func (a *API) kept(r *http.Request, w World, what string, build func(context.Context) (any, error)) (answer, error) {
	return a.answers.get(answerKey{w.Game, what}, a.c.Now(), func() (answer, error) {
		ctx, cancel := shared(r)
		defer cancel()
		v, err := build(ctx)
		if err != nil {
			return answer{}, err
		}
		return encode(v)
	})
}

// shared is the context for work others may be waiting on too: the client that
// happened to ask first can't cancel it.
func shared(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(r.Context()), buildTimeout)
}

func (a *API) findWorld(r *http.Request) (World, error) {
	w, ok := a.c.Worlds.PublicWorld(r.PathValue("id"))
	if !ok {
		return World{}, errNoWorld
	}
	return w, nil
}

// roster is a world's heroes, highest level first.
type roster struct {
	heroes []game.HeroRef
	byID   map[string]int // ID → place in heroes
}

// roster reads who's on w's boards, at most once every maxAge: finding a hero
// by ID means hashing every key there is.
func (a *API) roster(r *http.Request, w World) (roster, error) {
	return a.rosters.get(w.Game, a.c.Now(), func() (roster, error) {
		ctx, cancel := shared(r)
		defer cancel()
		refs, err := game.ReadHeroRefs(ctx, w.Store)
		if err != nil {
			return roster{}, err
		}
		out := roster{heroes: refs, byID: make(map[string]int, len(refs))}
		for i, ref := range refs {
			out.byID[ref.ID] = i
		}
		return out, nil
	})
}

// span is the part of a list a request asked for.
type span struct{ limit, offset int }

func readSpan(r *http.Request) (span, error) {
	q := r.URL.Query()
	s := span{limit: defaultLimit}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return span{}, &failure{http.StatusBadRequest, "limit: want a number from 1 to " + strconv.Itoa(maxLimit), "bad_request"}
		}
		s.limit = min(n, maxLimit)
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return span{}, &failure{http.StatusBadRequest, "offset: want 0 or more", "bad_request"}
		}
		s.offset = n
	}
	return s, nil
}

func (s span) String() string { return strconv.Itoa(s.offset) + "+" + strconv.Itoa(s.limit) }

// cut returns the part of all that s asks for.
func cut[T any](all []T, s span) []T {
	from := min(s.offset, len(all))
	return all[from:min(from+s.limit, len(all))]
}

// newPage wraps items, the part of a total-long list that s asked for.
func newPage[T any](items []T, total int, s span) page[T] {
	p := page[T]{Items: items, Total: total, Limit: s.limit, Offset: s.offset}
	if s.offset < total && total-s.offset > s.limit {
		next := s.offset + s.limit
		p.Next = &next
	}
	return p
}
