// Package pack reads Spritewright sprite packs, so one set of hero sprites can be
// on stream and on the play page. The format is Spritewright's:
// https://github.com/castwright/spritewright/blob/main/docs/sprite-packs.md
package pack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	maxManifest = 1 << 20
	maxSheet    = 4 << 20 // Spritewright's own limits
	maxFrame    = 512
	maxFrames   = 64
	maxFPS      = 60
	maxSide     = 16384 // no browser is sure to draw a picture bigger than this
)

// Size is a frame's, in pixels.
type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Point is a spot in a frame.
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// Animation is one row of every sheet.
type Animation struct {
	Row    int  `json:"row"`
	Frames int  `json:"frames"`
	FPS    int  `json:"fps"`
	Loop   bool `json:"loop"`
}

// Hero is what one class looks like.
type Hero struct {
	Sheet string  `json:"sheet"` // a path under the handler
	Scale float64 `json:"scale"`
}

// View is the pack as the play page reads it.
type View struct {
	Name       string               `json:"name"`
	Author     string               `json:"author"`
	License    string               `json:"license"`
	Homepage   string               `json:"homepage,omitempty"`
	Frame      Size                 `json:"frame"`
	Anchor     Point                `json:"anchor"` // where the feet touch the ground
	Animations map[string]Animation `json:"animations"`
	Heroes     map[string]Hero      `json:"heroes"` // by class; the ones it leaves out keep the built-in art
}

// Pack is a loaded pack, ready to serve.
type Pack struct {
	View  View
	files map[string][]byte
}

// manifest is pack.json, format 0.
type manifest struct {
	Format *int `json:"format"`
	View
	Avatars []struct {
		ID    string   `json:"id"`
		Sheet string   `json:"sheet"`
		Scale *float64 `json:"scale"`
	} `json:"avatars"`
}

// Load reads the pack in dir. Only avatars named after one of classes are used,
// and only the files they need are read. Keys it doesn't know are fine:
// `spritewright pack check` is the strict one.
func Load(dir string, classes []string) (*Pack, error) {
	root, err := os.OpenRoot(dir) // a sheet can't point out of the folder, by name or by link
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	data, err := read(root, "pack.json", maxManifest)
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("pack.json: %w", err)
	}
	if err := m.check(); err != nil {
		return nil, fmt.Errorf("pack.json: %w", err)
	}
	p := &Pack{View: m.View, files: map[string][]byte{}}
	p.View.Heroes = map[string]Hero{}
	for _, a := range m.Avatars {
		if !slices.Contains(classes, a.ID) {
			continue
		}
		scale := 1.0
		if a.Scale != nil {
			scale = *a.Scale
		}
		if scale < 0.25 || scale > 4 {
			return nil, fmt.Errorf("pack.json: %s: scale %v: want 0.25 to 4", a.ID, scale)
		}
		sheet, err := read(root, a.Sheet, maxSheet)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.ID, err)
		}
		if err := m.fits(sheet); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", a.ID, a.Sheet, err)
		}
		p.files[a.ID+".png"] = sheet
		p.View.Heroes[a.ID] = Hero{Sheet: a.ID + ".png", Scale: scale}
	}
	if len(p.files) == 0 {
		return nil, fmt.Errorf("pack.json: no avatar is named after a class (%s)", strings.Join(classes, ", "))
	}
	return p, nil
}

func read(root *os.Root, name string, most int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > most {
		return nil, fmt.Errorf("%s: over %d MiB", name, most>>20)
	}
	return data, nil
}

func (m *manifest) check() error {
	if m.Format == nil || *m.Format != 0 {
		return errors.New("format: want 0, the only one this version knows")
	}
	if f := m.Frame; f.Width < 1 || f.Height < 1 || f.Width > maxFrame || f.Height > maxFrame {
		return fmt.Errorf("frame: %dx%d: want 1 to %d", f.Width, f.Height, maxFrame)
	}
	if a := m.Anchor; a.X < 0 || a.Y < 0 || a.X >= m.Frame.Width || a.Y >= m.Frame.Height {
		return fmt.Errorf("anchor: %d,%d is outside the frame", a.X, a.Y)
	}
	for _, need := range []string{"idle", "walk"} {
		if _, ok := m.Animations[need]; !ok {
			return fmt.Errorf("animations: no %s", need)
		}
	}
	for name, a := range m.Animations {
		if a.Row < 0 || a.Row > maxSide || a.Frames < 1 || a.Frames > maxFrames || a.FPS < 1 || a.FPS > maxFPS {
			return fmt.Errorf("animations: %s: want 1-%d frames at 1-%d fps, on a row from 0", name, maxFrames, maxFPS)
		}
	}
	if m.Homepage != "" { // the page links to it
		if u, err := url.Parse(m.Homepage); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return fmt.Errorf("homepage: %q isn't a web address", m.Homepage)
		}
	}
	return nil
}

// fits checks that a sheet is a PNG with room for every animation.
func (m *manifest) fits(sheet []byte) error {
	c, err := png.DecodeConfig(bytes.NewReader(sheet))
	if err != nil {
		return err
	}
	if c.Width > maxSide || c.Height > maxSide {
		return fmt.Errorf("%dx%d pixels: want at most %d a side", c.Width, c.Height, maxSide)
	}
	for name, a := range m.Animations {
		if w, h := a.Frames*m.Frame.Width, (a.Row+1)*m.Frame.Height; w > c.Width || h > c.Height {
			return fmt.Errorf("%dx%d pixels, but %s needs %dx%d", c.Width, c.Height, name, w, h)
		}
	}
	return nil
}

// Handler serves pack.json, the View, and the sheets it names. A nil Pack serves
// null for one, so the page can ask without knowing.
func (p *Pack) Handler() http.Handler {
	files := map[string][]byte{"pack.json": []byte("null")}
	if p != nil {
		view, err := json.Marshal(p.View)
		if err != nil {
			panic(err) // it's strings and numbers
		}
		files["pack.json"] = view
		for name, data := range p.files {
			files[name] = data
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		sum := sha256.Sum256(data)
		h := w.Header()
		h.Set("Content-Type", "image/png")
		if name == "pack.json" {
			h.Set("Content-Type", "application/json")
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache") // revalidate: a new pack shows on the next load
		h.Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}
