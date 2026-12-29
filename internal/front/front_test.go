package front

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func get(t *testing.T, c Config, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Accept", "text/html,*/*;q=0.8")
	rec := httptest.NewRecorder()
	Handler(c).ServeHTTP(rec, r)
	return rec
}

func worlds(ws ...World) func() []World { return func() []World { return ws } }

func TestHome(t *testing.T) {
	ann := World{ID: "ann", Live: true, Channels: []Channel{{Platform: "twitch", Channel: "ann"}, {Platform: "youtube", Channel: "UC123"}}}
	bob := World{ID: "bob", Channels: []Channel{{Platform: "kick", Channel: `bob"><b>`}}}
	for name, tc := range map[string]struct {
		c         Config
		has, lack []string
	}{
		"one world": {
			Config{Worlds: worlds(ann), Login: true, PublicURL: "https://q.example"},
			[]string{`href="/w/ann/"`, `href="/w/ann/#help"`, "Live now", `href="https://www.twitch.tv/ann">ann on Twitch`, `channel/UC123">YouTube`, "leave it open", `content="https://q.example/front/raid.png"`},
			[]string{"Pick a realm", "/studio", "For streamers", "Go quiet"},
		},
		"several": {
			Config{Worlds: worlds(ann, bob), Studio: true},
			[]string{"Pick a realm", `href="/w/ann/"`, `href="/w/bob/"`, `href="/studio">Add it to your channel`, "For streamers"},
			[]string{"invite code", "See the realm", "<b>", "leave it open", "og:image"},
		},
		"invite only":  {Config{Worlds: worlds(ann), Studio: true, Invite: true}, []string{"Add it to your channel", "invite code"}, nil},
		"none to show": {Config{Worlds: worlds()}, []string{"Get questwright", "Any stream"}, []string{"/w/", "Live now"}},
		"classic":      {Config{Worlds: worlds(World{ID: "old", Classic: true})}, []string{"Go quiet"}, []string{"Chatting keeps", "Playing with"}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := get(t, tc.c, "/")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			body := rec.Body.String()
			for _, s := range tc.has {
				if !strings.Contains(body, s) {
					t.Errorf("no %q", s)
				}
			}
			for _, s := range tc.lack {
				if strings.Contains(body, s) {
					t.Errorf("has %q", s)
				}
			}
		})
	}
}

func TestFiles(t *testing.T) {
	for path, want := range map[string]string{"/front/raid.png": "image/png", "/front/raid-narrow.png": "image/png", "/front/icon.svg": "image/svg+xml"} {
		rec := get(t, Config{}, path)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != want || rec.Body.Len() == 0 {
			t.Errorf("%s: %d, %s, %d bytes", path, rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
		}
	}
}

func TestNotFound(t *testing.T) {
	rec := get(t, Config{}, "/play")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `<a class="btn go" href="/">`) {
		t.Errorf("a browser gets %d: %s", rec.Code, rec.Body)
	}
	// Whatever's reading an API doesn't want a web page.
	r := httptest.NewRequest(http.MethodGet, "/api/v1/worlds", nil)
	r.Header.Set("Accept", "application/json")
	rec = httptest.NewRecorder()
	NotFound(rec, r)
	if rec.Code != http.StatusNotFound || rec.Body.String() != "404 page not found\n" {
		t.Errorf("a program gets %d: %s", rec.Code, rec.Body)
	}
}
