package play

import (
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

// The old dashboard is going away (#68), so nothing here may lean on it. The
// footer's pages live in the client instead.
func TestStandsAlone(t *testing.T) {
	read := func(f string) string {
		data, err := fs.ReadFile(embedded, f)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for _, glob := range []string{"static/*.html", "static/*.js"} {
		files, _ := fs.Glob(embedded, glob)
		for _, f := range files {
			if strings.Contains(read(f), "classic/") {
				t.Errorf("%s links to the old dashboard", f)
			}
		}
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
		Sprites map[string]struct {
			Image              string
			X, Y, W, H, Frames int
		}
		Biomes map[string]struct {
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
	bounds := map[string]image.Rectangle{}
	for name, s := range m.Sprites {
		if _, ok := bounds[s.Image]; !ok {
			f, err := embedded.Open("static/sprites/" + s.Image)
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
