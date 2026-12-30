// Package front serves the server's front page, and the page for an address
// with nothing at it. They're plain HTML: no script, nothing from another site.
package front

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/castwright/questwright/internal/look"
	"github.com/castwright/questwright/internal/play"
)

//go:embed front.html
var markup string

//go:embed front.css
var style string

var sheet = look.CSS + style

// The pictures are a raid, drawn by the play page: see TestBrowserFrontPicture.
var (
	//go:embed raid.png
	wide []byte
	//go:embed raid-narrow.png
	narrow []byte
)

// Channel is somewhere a world streams.
type Channel struct {
	Platform, Channel string
	Title             string // what people call it, if we know
}

// Platform names, and where a channel is on each.
var platforms = map[string]struct{ name, url string }{
	"twitch":  {"Twitch", "https://www.twitch.tv/"},
	"youtube": {"YouTube", "https://www.youtube.com/channel/"},
	"kick":    {"Kick", "https://kick.com/"},
}

// Name is what to call the channel. YouTube's are IDs nobody would recognize.
func (c Channel) Name() string {
	p := platforms[c.Platform].name
	if c.Title != "" && p != "" {
		return c.Title + " on " + p
	}
	if c.Platform == "youtube" || p == "" {
		return p
	}
	return c.Channel + " on " + p
}

// URL is the channel's own page.
func (c Channel) URL() string {
	return platforms[c.Platform].url + url.PathEscape(c.Channel)
}

// World is one to send people to.
type World struct {
	ID       string
	Classic  bool // talking costs you
	Live     bool
	Channels []Channel
}

// Path is where its play page is.
func (w World) Path() string { return "/w/" + w.ID + "/" }

// Stream is a channel that's live, and the world it plays in.
type Stream struct {
	Channel
	World  string
	Shared bool // with other streamers
	// PageOnly is no bot in its chat, so there's no use typing there.
	PageOnly bool
}

// Path is where its world's play page is.
func (s Stream) Path() string { return "/w/" + s.World + "/" }

// maxStreams is how many live streams the page shows. Which ones, and in what order,
// is up to chance: everyone gets a turn at the top.
const maxStreams = 24

func (c Config) streams() []Stream {
	if c.LiveNow == nil {
		return nil
	}
	out := c.LiveNow()
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out[:min(len(out), maxStreams)]
}

// Config is what the front page needs to know.
type Config struct {
	Worlds    func() []World  // the ones that are public, asked for every time
	LiveNow   func() []Stream // likewise; nil for none
	PublicURL string          // for the picture in link previews; "" leaves it out
	Login     bool            // viewers can sign in on the play page
	Studio    bool            // streamers can connect at /studio
	Invite    bool            // but only with a code
	Contact   look.Contact    // from them
}

var pages = template.Must(template.New("front").Parse(look.Who +
	`{{define "top"}}` + look.Head(sheet) + `{{end}}` +
	`{{define "bar"}}` + look.Bar(`{{if .Studio}}<a href="#streamers">For streamers</a> {{end}}`) + `{{end}}` +
	`{{define "foot"}}` + look.Foot + `{{end}}` + markup))

// policy lets the pages load what's here and nothing else.
var policy = "default-src 'none'; img-src 'self'; style-src " + look.Hash(sheet) +
	"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Handler serves the front page at /, its files under /front/, and NotFound
// everywhere else. Mount it at /.
func Handler(c Config) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		data := struct {
			Config
			Worlds  []World
			World   *World // the only one there is to show
			Streams []Stream
		}{Config: c, Worlds: c.Worlds(), Streams: c.streams()}
		if len(data.Worlds) == 1 {
			data.World = &data.Worlds[0]
		}
		render(w, http.StatusOK, "home", data)
	})
	mux.HandleFunc("GET /front/live.json", func(w http.ResponseWriter, _ *http.Request) {
		type row struct {
			Name  string `json:"name"`
			URL   string `json:"url"`
			World string `json:"world"`
		}
		rows := []row{}
		for _, s := range c.streams() {
			rows = append(rows, row{Name: s.Name(), URL: s.URL(), World: s.World})
		}
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache")
		_ = json.NewEncoder(w).Encode(rows)
	})
	mux.HandleFunc("GET /front/raid.png", file("image/png", wide))
	mux.HandleFunc("GET /front/raid-narrow.png", file("image/png", narrow))
	mux.HandleFunc("GET /front/icon.svg", file("image/svg+xml", play.Icon))
	mux.HandleFunc("/", NotFound)
	return mux
}

// NotFound answers for an address with nothing at it: with a page and a way
// back for a browser, and plain text for anything else.
func NotFound(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Accept")
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.NotFound(w, r)
		return
	}
	render(w, http.StatusNotFound, "missing", Config{})
}

func render(w http.ResponseWriter, status int, name string, data any) {
	var b bytes.Buffer
	if err := pages.ExecuteTemplate(&b, name, data); err != nil {
		http.Error(w, "something went wrong", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", policy)
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	_, _ = w.Write(b.Bytes())
}

func file(ct string, data []byte) http.HandlerFunc {
	sum := sha256.Sum256(data)
	tag := `"` + hex.EncodeToString(sum[:8]) + `"`
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", ct)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-cache") // revalidate: an upgrade shows on the next load
		h.Set("ETag", tag)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}
}
