package publicapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/store"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const lindaKey = "twitch|77" // the account Linda's hero is kept under

type nopSender struct{}

func (nopSender) Say(_, _, _ string)    {}
func (nopSender) Action(_, _, _ string) {}

// spyStore counts reads of the boards and can be told to fail.
type spyStore struct {
	store.Store
	tops atomic.Int64
	down atomic.Bool
}

var errDown = errors.New("store down: secret-host:6379")

func (s *spyStore) ZTop(ctx context.Context, key string, n int) ([]store.Entry, error) {
	s.tops.Add(1)
	if s.down.Load() {
		return nil, errDown
	}
	return s.Store.ZTop(ctx, key, n)
}

func (s *spyStore) HGetAll(ctx context.Context, key string) (map[string]int64, error) {
	if s.down.Load() {
		return nil, errDown
	}
	return s.Store.HGetAll(ctx, key)
}

// rig is an API over worlds a test can add, remove and wind forward.
type rig struct {
	t   *testing.T
	h   http.Handler
	now time.Time

	mu     sync.Mutex
	worlds map[string]World
}

func (r *rig) PublicWorlds() []World {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []World
	for _, w := range r.worlds {
		out = append(out, w)
	}
	return out
}

func (r *rig) PublicWorld(id string) (World, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w, ok := r.worlds[id]
	return w, ok
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, now: time.Unix(1766500000, 0), worlds: map[string]World{}}
	r.h = New(Config{Worlds: r, Now: func() time.Time { return r.now }}).Handler()
	return r
}

func (r *rig) addWorld(id string) *spyStore {
	r.t.Helper()
	st := &spyStore{Store: store.NewMem()}
	// A fixed secret, so hero IDs are the same on every run.
	r.must(st.SetStr(r.t.Context(), "overlay:idkey", base64.StdEncoding.EncodeToString([]byte("golden"))))
	g := game.New(st, nopSender{}, nil, time.Second, time.Minute, time.Hour, time.Hour, nil)
	r.mu.Lock()
	r.worlds[id] = World{ID: id, Ruleset: "stream", Game: g, Store: st}
	r.mu.Unlock()
	return st
}

func (r *rig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) addHero(st store.Store, key, name string, level int64) {
	r.t.Helper()
	ctx := r.t.Context()
	_, err := st.ZIncr(ctx, "rpg:lvl", key, level)
	r.must(err)
	r.must(st.HSet(ctx, "rpg:p:"+key, "level", level))
	if name != "" {
		r.must(st.SetStr(ctx, "rpg:shown:"+key, name))
	}
}

func (r *rig) do(method, path string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	return w
}

// get wants a 200 and decodes it into a T.
func get[T any](r *rig, path string) T {
	r.t.Helper()
	w := r.do(http.MethodGet, path)
	var out T
	if w.Code != http.StatusOK {
		r.t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	r.must(json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func (r *rig) wantError(w *httptest.ResponseRecorder, status int, code string) {
	r.t.Helper()
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != status || body["code"] != code || body["error"] == "" || len(body) != 2 {
		r.t.Errorf("%d %s; want %d with code %s", w.Code, w.Body, status, code)
	}
	for k, want := range map[string]string{
		"Content-Type": "application/json", "Access-Control-Allow-Origin": "*", "Cache-Control": "no-store",
	} {
		if got := w.Header().Get(k); got != want {
			r.t.Errorf("%s on an error = %q; want %q", k, got, want)
		}
	}
}

// goldenWorld fills in every field v1 has.
func goldenWorld(r *rig) {
	st := r.addWorld("default")
	w := r.worlds["default"]
	w.Live, w.Channels = true, []Channel{{Platform: "twitch", Channel: "streamer"}}
	r.worlds["default"] = w
	r.addHero(st, lindaKey, "linda_tv", 42)
	r.addHero(st, "libera|bob", "bob", 7)
	ctx := r.t.Context()
	for f, v := range map[string]int64{
		"ttl": 5400, "reb": 1, "hp": 210, "gold": 1250, "kills": 96, "duelw": 4, "align": 200, "law": 200,
		"mx": 120, "my": 200, "feats": 1, "item:weapon": 31, "ir:weapon": 3, "af:weapon": 1, "item:boots": 12,
		"str": 10, "dex": 14, "con": 12, "int": 17, "wis": 13, "cha": 8,
	} {
		r.must(st.HSet(ctx, "rpg:p:"+lindaKey, f, v))
	}
	for k, v := range map[string]string{
		"rpg:class:" + lindaKey: "wizard", "rpg:race:" + lindaKey: "elf",
		"rpg:pet:" + lindaKey: "wolf", "rpg:mount:" + lindaKey: "warhorse",
		"rpg:in:" + lindaKey + ":weapon": "Stormcaller",
		"rpg:guilds":                     `{"guilds":{"owls":{"name":"Night Owls","founder":"linda_tv","members":["` + lindaKey + `"]}}}`,
		"rpg:quest":                      `{"kind":"map","net":"tw","chan":"streamer","members":{"` + lindaKey + `":"linda_tv","libera|bob":"bob"},"desc":"carry the ember to the coast","x":100,"y":120,"x1":150,"y1":200,"x2":300,"y2":320}`,
		"rpg:wboss":                      `{"name":"Ashmaw","hp":600,"maxhp":1000,"net":"tw","chan":"streamer","players":{"` + lindaKey + `":"linda_tv"},"dmg":{"` + lindaKey + `":400}}`,
		"rpg:wevent":                     fmt.Sprintf(`{"kind":"harvest","name":"Harvest Moon","desc":"gold runs freely","deadline":%d}`, r.now.Unix()+900),
		"rpg:weather":                    `{"biomes":{"coast":"fog","mountain":"snow"}}`,
	} {
		r.must(st.SetStr(ctx, k, v))
	}
	r.must(st.ListPush(ctx, "rpg:feed", `{"ts":1766499000,"text":"bob reached level 7!"}`, 150))
	r.must(st.ListPush(ctx, "rpg:feed", `{"ts":1766499900,"text":"linda_tv reached level 42!"}`, 150))
	w.Game.PresentHero(lindaKey, "tw", "streamer")
}

func (r *rig) heroID(world, key string) string {
	return game.HeroID(r.t.Context(), r.worlds[world].Store, key)
}

// goldens maps each route to its golden file.
var goldens = map[string]string{
	"/api/v1/worlds":                    "worlds.json",
	"/api/v1/worlds/{id}":               "world.json",
	"/api/v1/worlds/{id}/leaderboard":   "leaderboard.json",
	"/api/v1/worlds/{id}/heroes/{hero}": "hero.json",
	"/api/v1/worlds/{id}/feed":          "feed.json",
}

// v1's JSON is a promise. If this fails, the change breaks someone's client:
// -update is for a new field, or for game content (a new species, a town moved).
func TestGolden(t *testing.T) {
	r := newRig(t)
	goldenWorld(r)
	for _, route := range Routes() {
		file := goldens[route]
		if file == "" {
			t.Errorf("%s has no golden file", route)
			continue
		}
		w := r.do(http.MethodGet, strings.NewReplacer("{id}", "default", "{hero}", r.heroID("default", lindaKey)).Replace(route))
		var got bytes.Buffer
		if err := json.Indent(&got, w.Body.Bytes(), "", "  "); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body)
		}
		for _, private := range []string{lindaKey, "libera|bob"} {
			if strings.Contains(got.String(), private) {
				t.Errorf("%s shows the key %q", route, private)
			}
		}
		path := filepath.Join("testdata", file)
		if *update {
			r.must(os.WriteFile(path, got.Bytes(), 0o644))
		}
		want, err := os.ReadFile(path)
		r.must(err)
		if want = bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")); !bytes.Equal(got.Bytes(), want) {
			t.Errorf("%s changed.\ngot:\n%s\nwant:\n%s", route, got.Bytes(), want)
		}
	}
}

// Each route has a section in the docs headed by its path, with an example
// that's exactly what the golden files say it answers.
func TestDocsMatchRoutes(t *testing.T) {
	b, err := os.ReadFile("../../docs/public-api.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(b), "\r\n", "\n")
	heading := regexp.MustCompile("(?m)^#+ `GET (/[^`]*)`$")
	example := regexp.MustCompile("(?s)```json\n(.*?)```")
	var documented []string
	for _, m := range heading.FindAllStringSubmatchIndex(doc, -1) {
		route, section := doc[m[2]:m[3]], doc[m[1]:]
		documented = append(documented, route)
		if i := strings.Index(section, "\n#"); i >= 0 {
			section = section[:i]
		}
		ex := example.FindStringSubmatch(section)
		if ex == nil {
			t.Errorf("%s has no example", route)
			continue
		}
		var got, want any
		if err := json.Unmarshal([]byte(ex[1]), &got); err != nil {
			t.Errorf("%s: its example isn't JSON: %v", route, err)
			continue
		}
		golden, err := os.ReadFile(filepath.Join("testdata", goldens[route]))
		if err != nil {
			t.Errorf("%s is documented but has no golden file", route)
			continue
		}
		if err := json.Unmarshal(golden, &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: its example isn't what testdata/%s says", route, goldens[route])
		}
	}
	served := Routes()
	slices.Sort(served)
	slices.Sort(documented)
	if !slices.Equal(served, documented) {
		t.Errorf("docs cover %q\nthe API serves %q", documented, served)
	}
}

func TestOneErrorShape(t *testing.T) {
	r := newRig(t)
	r.addHero(r.addWorld("default"), lindaKey, "linda_tv", 1)
	for path, code := range map[string]string{
		"/api/v1/":                                      "not_found",
		"/api/v1/nope":                                  "not_found",
		"/api/v1/worlds/":                               "not_found",
		"/api/v1/worlds/default/nope":                   "not_found",
		"/api/v1/worlds/gone":                           "no_such_world",
		"/api/v1/worlds/gone/leaderboard":               "no_such_world",
		"/api/v1/worlds/gone/feed":                      "no_such_world",
		"/api/v1/worlds/gone/heroes/x":                  "no_such_world",
		"/api/v1/worlds/default/heroes/nope":            "no_such_hero",
		"/api/v1/worlds/default/heroes/twitch%7C77":     "no_such_hero",
		"/api/v1/worlds/default/heroes/" + "0123456789": "no_such_hero",
	} {
		r.wantError(r.do(http.MethodGet, path), http.StatusNotFound, code)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, "BREW"} {
		w := r.do(method, "/api/v1/worlds")
		r.wantError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		if w.Header().Get("Allow") == "" {
			t.Errorf("%s: no Allow header", method)
		}
		r.wantError(r.do(method, "/api/v1/nope"), http.StatusNotFound, "not_found")
	}
	for _, q := range []string{"limit=0", "limit=-1", "limit=x", "offset=-1", "offset=x", "limit=99999999999999999999"} {
		for _, list := range []string{"worlds", "worlds/default/leaderboard", "worlds/default/feed"} {
			r.wantError(r.do(http.MethodGet, "/api/v1/"+list+"?"+q), http.StatusBadRequest, "bad_request")
		}
	}
}

func TestStoreTroubleIsNotAMissingHero(t *testing.T) {
	r := newRig(t)
	st := r.addWorld("default")
	r.addHero(st, lindaKey, "linda_tv", 1)
	hero := "/api/v1/worlds/default/heroes/" + r.heroID("default", lindaKey)
	get[page[heroRow]](r, "/api/v1/worlds/default/leaderboard") // the roster is known from here on
	st.down.Store(true)
	for _, path := range []string{hero, "/api/v1/worlds/default/leaderboard?limit=7"} {
		w := r.do(http.MethodGet, path)
		r.wantError(w, http.StatusServiceUnavailable, "unavailable")
		if strings.Contains(w.Body.String(), "secret-host") {
			t.Errorf("the store's error got out: %s", w.Body)
		}
	}
	st.down.Store(false)
	if get[heroView](r, hero).Name != "linda_tv" {
		t.Error("the failure was kept")
	}
}

func TestPaging(t *testing.T) {
	r := newRig(t)
	st := r.addWorld("default")
	for i := range 130 {
		r.addHero(st, fmt.Sprintf("twitch|%d", i), fmt.Sprintf("hero%d", i), int64(1000-i))
		r.must(st.ListPush(t.Context(), "rpg:feed", fmt.Sprintf(`{"ts":%d,"text":"line %d"}`, i, i), 150))
	}
	const board = "/api/v1/worlds/default/leaderboard"
	seen := map[string]bool{}
	offset, pages := 0, 0
	for {
		p := get[page[heroRow]](r, fmt.Sprintf("%s?limit=50&offset=%d", board, offset))
		pages++
		for i, h := range p.Items {
			if h.Rank != offset+i+1 || h.Name != fmt.Sprintf("hero%d", offset+i) {
				t.Fatalf("at %d: %+v", offset+i, h)
			}
			seen[h.Key] = true
		}
		if p.Next == nil {
			break
		}
		offset = *p.Next
	}
	if len(seen) != 130 || pages != 3 {
		t.Fatalf("%d heroes over %d pages; want 130 over 3", len(seen), pages)
	}
	if p := get[page[heroRow]](r, board); len(p.Items) != defaultLimit || p.Total != 130 {
		t.Errorf("by default: %d of %d", len(p.Items), p.Total)
	}
	if p := get[page[heroRow]](r, board+"?limit=5000"); len(p.Items) != maxLimit || p.Limit != maxLimit {
		t.Errorf("limit=5000: %d heroes, limit %d; want %d", len(p.Items), p.Limit, maxLimit)
	}
	if p := get[page[heroRow]](r, board+"?offset=9223372036854775807"); p.Items == nil || len(p.Items) != 0 || p.Next != nil {
		t.Errorf("past the end: %+v; want an empty list", p)
	}
	if p := get[page[feedRow]](r, "/api/v1/worlds/default/feed?limit=1&offset=1"); p.Total != 130 || p.Items[0].Text != "line 128" || *p.Next != 2 {
		t.Errorf("feed: %+v; want newest first", p)
	}
}

// The fallback for a hero with no public name is their key, minus the
// platform: a user ID, which isn't ours to give out.
func TestNamelessHeroStaysNameless(t *testing.T) {
	r := newRig(t)
	// Longer than a hero ID, so one can't contain it by chance.
	r.addHero(r.addWorld("default"), "twitch|7654321765432176543217654321", "", 3)
	id := r.heroID("default", "twitch|7654321765432176543217654321")
	for _, path := range []string{"leaderboard", "heroes/" + id} {
		w := r.do(http.MethodGet, "/api/v1/worlds/default/"+path)
		if body := w.Body.String(); w.Code != http.StatusOK || strings.Contains(body, "7654321765432176543217654321") || !strings.Contains(body, `"name":"Hero"`) {
			t.Errorf("%s: %d %s", path, w.Code, body)
		}
	}
}

func TestWorldsComeAndGo(t *testing.T) {
	r := newRig(t)
	if p := get[page[worldRow]](r, "/api/v1/worlds"); p.Items == nil || len(p.Items) != 0 {
		t.Fatalf("no worlds: %+v", p)
	}
	r.addHero(r.addWorld("beta"), "a|1", "first", 1)
	r.addWorld("alpha")
	if p := get[page[worldRow]](r, "/api/v1/worlds"); len(p.Items) != 2 || p.Items[0].ID != "alpha" {
		t.Fatalf("%+v; want alpha, then beta", p)
	}
	const board = "/api/v1/worlds/beta/leaderboard"
	get[page[heroRow]](r, board)
	delete(r.worlds, "beta")
	r.wantError(r.do(http.MethodGet, board), http.StatusNotFound, "no_such_world")
	r.addHero(r.addWorld("beta"), "a|2", "second", 1) // a new world under an old name
	if p := get[page[heroRow]](r, board); len(p.Items) != 1 || p.Items[0].Name != "second" {
		t.Fatalf("%+v; want the new world's hero, not the old one's", p)
	}
}

func TestReadsAreCheap(t *testing.T) {
	r := newRig(t)
	st := r.addWorld("default")
	r.addHero(st, lindaKey, "linda_tv", 1)
	before := st.tops.Load()
	hero := "/api/v1/worlds/default/heroes/" + r.heroID("default", lindaKey)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			r.do(http.MethodGet, hero)
			r.do(http.MethodGet, fmt.Sprintf("/api/v1/worlds/default/heroes/missing%d", i))
		})
	}
	wg.Wait()
	if n := st.tops.Load() - before; n != 1 {
		t.Errorf("80 requests read the boards %d times; want once", n)
	}
	r.must(st.HSet(t.Context(), "rpg:p:"+lindaKey, "gold", 99))
	r.now = r.now.Add(maxAge)
	if g := get[heroView](r, hero).Gold; g != 99 {
		t.Errorf("gold = %d after the cache ran out; want 99", g)
	}
}

func TestCacheIsBounded(t *testing.T) {
	c, now := cache[int, int]{ttl: time.Second, max: 10}, time.Unix(1000, 0)
	for i := range 100 {
		if v, err := c.get(i, now, func() (int, error) { return i, nil }); v != i || err != nil {
			t.Fatalf("%d: %d, %v", i, v, err)
		}
	}
	if len(c.m) != 10 {
		t.Fatalf("keeps %d; want 10", len(c.m))
	}
	_, _ = c.get(1000, now.Add(time.Second), func() (int, error) { return 0, nil })
	if len(c.m) != 1 {
		t.Fatalf("keeps %d once they're stale; want 1", len(c.m))
	}
}

func TestCachingHeaders(t *testing.T) {
	r := newRig(t)
	r.addWorld("default")
	const path = "/api/v1/worlds/default/leaderboard"
	w := r.do(http.MethodGet, path)
	tag := w.Header().Get("ETag")
	if tag == "" || w.Header().Get("Cache-Control") != "public, max-age=5" || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("headers = %v", w.Header())
	}
	for _, have := range []string{tag, "W/" + tag, `"other", ` + tag} {
		if w := r.do(http.MethodGet, path, "If-None-Match", have); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
			t.Errorf("If-None-Match %s: %d with %d bytes; want an empty 304", have, w.Code, w.Body.Len())
		}
	}
	if w := r.do(http.MethodGet, path, "If-None-Match", `"other"`); w.Code != http.StatusOK {
		t.Errorf("another tag: %d; want 200", w.Code)
	}
	w = r.do(http.MethodOptions, path, "Access-Control-Request-Method", "GET", "Access-Control-Request-Headers", "if-none-match")
	if w.Code != http.StatusNoContent || w.Header().Get("Access-Control-Allow-Headers") != "*" {
		t.Errorf("preflight: %d %v", w.Code, w.Header())
	}
}

func TestRateLimitPerAddress(t *testing.T) {
	for _, trust := range []bool{false, true} {
		r := newRig(t)
		r.h = New(Config{Worlds: r, TrustForwarded: trust, Now: func() time.Time { return r.now }}).Handler()
		for i := range perMinute {
			if w := r.do(http.MethodGet, "/api/v1/worlds", "X-Forwarded-For", "9.9.9.9, 1.2.3.4"); w.Code != http.StatusOK {
				t.Fatalf("trust %v: request %d got %d", trust, i, w.Code)
			}
		}
		r.now = r.now.Add(18 * time.Second)
		// A client can make up any entry but the proxy's own.
		w := r.do(http.MethodGet, "/api/v1/worlds", "X-Forwarded-For", "8.8.8.8, 1.2.3.4")
		r.wantError(w, http.StatusTooManyRequests, "rate_limited")
		if got := w.Header().Get("Retry-After"); got != "42" {
			t.Errorf("Retry-After = %q; want 42", got)
		}
		want := http.StatusTooManyRequests // same peer, and the header means nothing
		if trust {
			want = http.StatusOK
		}
		if w := r.do(http.MethodGet, "/api/v1/worlds", "X-Forwarded-For", "5.6.7.8"); w.Code != want {
			t.Errorf("trust %v: another forwarded address got %d; want %d", trust, w.Code, want)
		}
		r.now = r.now.Add(42 * time.Second)
		if w := r.do(http.MethodGet, "/api/v1/worlds", "X-Forwarded-For", "1.2.3.4"); w.Code != http.StatusOK {
			t.Errorf("trust %v: a minute on: %d", trust, w.Code)
		}
	}
}
