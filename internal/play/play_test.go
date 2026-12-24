package play

import (
	"context"
	"encoding/json"
	"image"
	_ "image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/store"
)

func fetch(t *testing.T, h http.Handler, method, url string, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestServesEveryAsset(t *testing.T) {
	h := Handler()
	err := fs.WalkDir(embedded, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		url := "/" + p
		if p == "static/index.html" {
			url = "/"
		}
		rec := fetch(t, h, http.MethodGet, url)
		want := types[path.Ext(p)]
		if rec.Code != http.StatusOK || want == "" || rec.Header().Get("Content-Type") != want {
			t.Errorf("%s = %d %q; want %q", url, rec.Code, rec.Header().Get("Content-Type"), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, url := range []string{"/nope", "/static/", "/static/nope.js", "/static/index.html", "/static/../play.go", "/index.html"} {
		if rec := fetch(t, h, http.MethodGet, url); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d; want 404", url, rec.Code)
		}
	}
	if rec := fetch(t, h, http.MethodPost, "/"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", rec.Code)
	}
}

func TestRevalidates(t *testing.T) {
	h := Handler()
	etag := fetch(t, h, http.MethodGet, "/").Header().Get("ETag")
	if rec := fetch(t, h, http.MethodGet, "/", "If-None-Match", etag); etag == "" || rec.Code != http.StatusNotModified {
		t.Errorf("etag %q = %d; want 304", etag, rec.Code)
	}
}

// Only a world that streams on a platform lets that platform's player in.
func TestPolicy(t *testing.T) {
	csp := func(platforms ...string) string {
		return fetch(t, Handler(platforms...), http.MethodGet, "/").Header().Get("Content-Security-Policy")
	}
	none := csp("kick")
	if !strings.Contains(none, "script-src 'self';") || !strings.Contains(none, "frame-src 'none'") {
		t.Errorf("no player: %s", none)
	}
	tw := csp("twitch", "twitch")
	if !strings.Contains(tw, "script-src 'self' https://player.twitch.tv;") || strings.Contains(tw, "youtube") {
		t.Errorf("twitch: %s", tw)
	}
	for _, p := range []string{none, tw, csp("twitch", "youtube")} {
		if strings.Contains(p, "unsafe") || !strings.Contains(p, "default-src 'none'") || !strings.Contains(p, "frame-ancestors 'none'") {
			t.Errorf("too loose: %s", p)
		}
	}
}

// The policy bans inline code and styles, so the page can't have any; and hero
// names come from strangers, so nothing may go in as markup.
func TestClientKeepsToThePolicy(t *testing.T) {
	inline := regexp.MustCompile(`(?i)\son[a-z]+=|\sstyle=|<style|<script(?:\s+type="module")?>`)
	markup := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(`)
	files, _ := fs.Glob(embedded, "static/*")
	for _, f := range files {
		data, err := fs.ReadFile(embedded, f)
		if err != nil {
			continue // a directory
		}
		if path.Ext(f) == ".html" && inline.Match(data) {
			t.Errorf("%s has inline code or styles: %s", f, inline.Find(data))
		}
		if path.Ext(f) == ".js" && markup.Match(data) {
			t.Errorf("%s writes markup: %s", f, markup.Find(data))
		}
	}
}

// Every page the footer links to is there, and so is a word for browsers
// without JavaScript.
func TestFooterPages(t *testing.T) {
	read := func(f string) string {
		data, err := fs.ReadFile(embedded, f)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	page, script := read("static/index.html"), read("static/pages.js")
	for _, name := range []string{"help", "hall", "bestiary"} {
		if !strings.Contains(page, `href="#`+name+`"`) || !strings.Contains(script, "\n  "+name+": {") {
			t.Errorf("no %s page, or no link to it", name)
		}
	}
	if !strings.Contains(page, "<noscript>") {
		t.Error("nothing for browsers without JavaScript")
	}
}

// Whatever art is in place has to cover everything the game can show.
func TestManifestCoversTheGame(t *testing.T) {
	var m struct {
		Sprites map[string]sprite
		Biomes  map[string]struct {
			Ground string
			Props  []string
			Sky    []string
			Ridge  string
		}
	}
	data, err := fs.ReadFile(embedded, "static/sprites/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	need := []string{"hero/adventurer", "town", "boss", "tombstone"}
	for _, c := range game.Classes() {
		need = append(need, "hero/"+c.Name)
	}
	for _, p := range game.Pets() {
		need = append(need, "pet/"+p.Name)
	}
	hex := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	for _, b := range append(game.Biomes(), "dungeon") {
		biome, ok := m.Biomes[b]
		if !ok || len(biome.Props) == 0 || len(biome.Sky) != 2 || !hex.MatchString(biome.Ridge) {
			t.Errorf("biome %s is missing or incomplete: %+v", b, biome)
		}
		need = append(append(need, biome.Ground), biome.Props...)
	}
	for _, n := range need {
		if _, ok := m.Sprites[n]; !ok {
			t.Errorf("no sprite %q", n)
		}
	}
	inBounds(t, "static/sprites/", m.Sprites)
}

type sprite struct {
	Image              string
	X, Y, W, H, Frames int
}

// inBounds checks that every frame is inside its sheet.
func inBounds(t *testing.T, dir string, sprites map[string]sprite) {
	t.Helper()
	bounds := map[string]image.Rectangle{}
	for name, s := range sprites {
		if _, ok := bounds[s.Image]; !ok {
			f, err := embedded.Open(dir + s.Image)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			cfg, _, err := image.DecodeConfig(f)
			_ = f.Close()
			if err != nil {
				t.Fatalf("%s: %v", s.Image, err)
			}
			bounds[s.Image] = image.Rect(0, 0, cfg.Width, cfg.Height)
		}
		r := image.Rect(s.X, s.Y, s.X+s.W*s.Frames, s.Y+s.H)
		if r.Empty() || !r.In(bounds[s.Image]) {
			t.Errorf("%s: %v is outside %s", name, r, s.Image)
		}
	}
}

// The top-down view can draw anyone, anywhere, fighting anything in the game.
func TestTopdownCoversTheGame(t *testing.T) {
	var m struct {
		Sprites         map[string]sprite
		Foes, Backdrops map[string]string
		Rooms           map[string]struct {
			Image  string
			Path   [][]int
			At     []int
			Keeper []any
			Set    [][]any
			Lights [][]int
			Fires  [][]int
		}
	}
	data, err := fs.ReadFile(embedded, "static/topdown/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	need := map[string]int{"grave": 1, "cave": 1, "fight": 1, "ground/water": 4, "ground/road": 3, "ground/plaza": 3}
	classes := []string{"adventurer"}
	for _, c := range game.Classes() {
		classes = append(classes, c.Name)
	}
	for _, c := range classes {
		need["battle/"+c] = 2
		for _, d := range []string{"up", "down", "left"} {
			need["walk/"+c+"/"+d] = 3
		}
	}
	for _, p := range game.Pets() {
		need["pet/"+p.Name], need["battlepet/"+p.Name] = 2, 2
	}
	for _, b := range append(game.Biomes(), "dungeon") {
		if b != "dungeon" {
			need["ground/"+b] = 3
		}
		if _, err := fs.Stat(embedded, "static/topdown/"+m.Backdrops[b]); m.Backdrops[b] == "" || err != nil {
			t.Errorf("nothing behind a fight in %s", b)
		}
	}
	beasts, err := game.ReadBestiary(context.Background(), store.NewMem())
	if err != nil {
		t.Fatal(err)
	}
	foes := append(game.WorldBosses(), "lord")
	for _, b := range beasts {
		foes = append(foes, b.Name)
	}
	for _, f := range foes {
		if m.Foes[f] == "" {
			t.Errorf("no picture of %s", f)
		}
		need[m.Foes[f]] = 1
	}
	for _, name := range []string{"crypt", "hall", "inn", "market", "temple"} {
		r := m.Rooms[name]
		if _, err := fs.Stat(embedded, "static/topdown/"+r.Image); r.Image == "" || err != nil {
			t.Errorf("no room for the %s", name)
			continue
		}
		if len(r.Path) < 2 || len(r.At) != 2 || len(r.Lights) == 0 || r.Fires == nil {
			t.Errorf("the %s is missing its path, spot or lights", name)
		}
		for _, p := range r.Set {
			need["room/"+p[0].(string)] = 1
		}
		if len(r.Keeper) > 0 {
			need["walk/"+r.Keeper[0].(string)+"/down"] = 3
		}
	}
	for _, n := range []string{"room/chest", "room/opened", "room/hoard"} {
		need[n] = 1
	}
	for n, frames := range need {
		if s, ok := m.Sprites[n]; !ok || s.Frames != frames {
			t.Errorf("sprite %q has %d frames; want %d", n, s.Frames, frames)
		}
	}
	inBounds(t, "static/topdown/", m.Sprites)
}
