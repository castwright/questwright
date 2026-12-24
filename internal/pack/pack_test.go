package pack

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `{"$schema": "x", "format": 0, "name": "Mine", "author": "Me", "license": "CC0-1.0", "homepage": "https://example.com",
	"frame": {"width": 8, "height": 10}, "anchor": {"x": 4, "y": 9},
	"animations": {"idle": {"row": 0, "frames": 2, "fps": 4, "loop": true}, "walk": {"row": 1, "frames": 3, "fps": 8, "loop": true}},
	"avatars": [{"id": "bard", "name": "Bard", "sheet": "art/b.png", "scale": 2}, {"id": "cat", "name": "Cat", "sheet": "missing.png"}, {"id": "wizard", "name": "W", "sheet": "art/b.png", "speed": 2}]}`

var classes = []string{"adventurer", "bard", "wizard"}

func write(t *testing.T, manifest string, w, h int) string {
	t.Helper()
	dir := t.TempDir()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "art"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"pack.json": []byte(manifest), "art/b.png": b.Bytes(), "art/text.png": []byte("hello"), "secret.txt": []byte("x")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadAndServe(t *testing.T) {
	p, err := Load(write(t, good, 24, 20), classes)
	if err != nil {
		t.Fatal(err)
	}
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	h := p.Handler()
	var v View
	if err := json.Unmarshal(get(h, "/pack.json").Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Heroes) != 2 || v.Heroes["bard"] != (Hero{"bard.png", 2}) || v.Heroes["wizard"].Scale != 1 || v.Animations["walk"].FPS != 8 || v.Author != "Me" {
		t.Errorf("view = %+v", v)
	}
	if r := get(h, "/bard.png"); r.Code != http.StatusOK || r.Header().Get("Content-Type") != "image/png" {
		t.Errorf("bard.png = %d %s", r.Code, r.Header())
	}
	for _, path := range []string{"/", "/cat.png", "/secret.txt", "/art/b.png", "/../pack.go"} {
		if r := get(h, path); r.Code != http.StatusNotFound {
			t.Errorf("%s = %d; want 404", path, r.Code)
		}
	}
	if r := get((*Pack)(nil).Handler(), "/pack.json"); r.Code != http.StatusOK || r.Body.String() != "null" {
		t.Errorf("no pack = %d %q", r.Code, r.Body)
	}
}

func TestLoadRefuses(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "out.png")
	if err := os.WriteFile(outside, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ old, new, want string }{
		{`"format": 0`, `"format": 1`, "format"},
		{`"format": 0, `, ``, "format"},
		{`"width": 8`, `"width": 0`, "frame"},
		{`"y": 9`, `"y": 10`, "anchor"},
		{`"walk"`, `"stroll"`, "no walk"},
		{`"frames": 3`, `"frames": 4`, "needs 32x20"},
		{`"row": 1`, `"row": 2`, "needs 24x30"},
		{`"fps": 4`, `"fps": 0`, "fps"},
		{`"scale": 2`, `"scale": 9`, "scale"},
		{`https://example.com`, `javascript:alert(1)`, "homepage"},
		{`art/b.png`, `art/none.png`, "none.png"},
		{`art/b.png`, `art/text.png`, "png"},
		{`art/b.png`, `../out.png`, "escapes"},
		{`art/b.png`, outside, "escapes"},
		{`"bard"`, `"knight"`, ""}, // wizard's still there
		{`{`, ``, "pack.json"},
	} {
		_, err := Load(write(t, strings.Replace(good, c.old, filepath.ToSlash(c.new), 1), 24, 20), classes)
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.new, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q for %q: %v; want something about %q", c.new, c.old, err, c.want)
		}
	}
	if _, err := Load(write(t, good, 24, 20), []string{"monk"}); err == nil || !strings.Contains(err.Error(), "monk") {
		t.Errorf("a pack with no heroes: %v", err)
	}
	if _, err := Load(t.TempDir(), classes); err == nil {
		t.Error("an empty folder loaded")
	}
}
