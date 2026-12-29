// Package play serves the play client: the tab viewers keep open. It's plain
// ES modules and a canvas, embedded in the binary — no build step. Everything
// it shows comes from the world's live API (internal/live).
package play

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
)

//go:generate go run -tags browser ./gentopdown static/topdown

//go:embed static
var embedded embed.FS

// Icon is the page's icon, an SVG.
//
//go:embed static/icon.svg
var Icon []byte

// playerHosts are the platforms with a player the client can embed, and the
// host its script and iframe come from.
var playerHosts = map[string]string{
	"twitch":  "https://player.twitch.tv",
	"youtube": "https://www.youtube.com",
}

// types covers what's embedded, so a system's own MIME table can't change it.
var types = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".json": "application/json",
	".png":  "image/png",
	".svg":  "image/svg+xml",
	".md":   "text/markdown; charset=utf-8",
}

// policy is the page's Content-Security-Policy: this origin only, plus the
// player hosts of the platforms the world streams on.
func policy(platforms []string) string {
	hosts := ""
	for _, p := range []string{"twitch", "youtube"} {
		if slices.Contains(platforms, p) {
			hosts += " " + playerHosts[p]
		}
	}
	frames := strings.TrimSpace(hosts)
	if frames == "" {
		frames = "'none'"
	}
	return "default-src 'none'; script-src 'self'" + hosts + "; frame-src " + frames +
		"; style-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
}

// Handler serves the client for a world streaming on platforms. Mount it with
// the world prefix stripped; the page only uses relative URLs.
func Handler(platforms ...string) http.Handler {
	static, err := fs.Sub(embedded, "static")
	if err != nil {
		panic(err) // the embed directive above guarantees the directory
	}
	csp := policy(platforms)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := ""
		if r.URL.Path == "/" {
			name = "index.html"
		} else if f, ok := strings.CutPrefix(r.URL.Path, "/static/"); ok && f != "index.html" {
			name = f
		}
		data, err := fs.ReadFile(static, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		ct := types[path.Ext(name)]
		if ct == "" {
			ct = mime.TypeByExtension(path.Ext(name))
		}
		sum := sha256.Sum256(data)
		h := w.Header()
		h.Set("Content-Type", ct)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", csp)
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin") // YouTube's player refuses to run without one
		h.Set("Cache-Control", "no-cache")                          // revalidate: an upgrade shows on the next load
		h.Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}
