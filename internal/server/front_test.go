package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func frontPage(t *testing.T, srv *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/ = %d", rec.Code)
	}
	return rec.Body.String()
}

// The front page names a world only if anybody could have found it already.
func TestFrontOnlyShowsPublicWorlds(t *testing.T) {
	cfg := testConfig("stream", "stream")
	srv, err := New(cfg, nil, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if body := frontPage(t, srv); strings.Contains(body, "/w/default/") || strings.Contains(body, "/w/other/") {
		t.Error("two worlds and no public API, and it names one")
	}
	srv.cfg.HTTP.PublicAPI = true
	if body := frontPage(t, srv); !strings.Contains(body, "/w/default/") || !strings.Contains(body, "/w/other/") {
		t.Error("the public API lists both worlds, and the front page doesn't")
	}
}

// A streamer's own world isn't ours to advertise. It doesn't hide the config's
// one either.
func TestFrontKeepsAddedWorldsToThemselves(t *testing.T) {
	srv, err := New(testConfig("stream"), nil, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	must(t, srv.AddWorld(t.Context(), WorldSpec{ID: "added"}))
	body := frontPage(t, srv)
	if !strings.Contains(body, `href="/w/default/"`) {
		t.Error("no way into the config's world")
	}
	if strings.Contains(body, "/w/added/") {
		t.Error("it names the world a streamer added")
	}
}

// Every address with nothing at it has a way back, inside a world or out.
func TestNothingHereLeadsBack(t *testing.T) {
	srv, err := New(testConfig("stream"), nil, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for _, path := range []string{"/play", "/w/", "/w/nope/", "/w/default/nope"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `href="/">Go to the front page`) {
			t.Errorf("%s = %d: %.80s", path, rec.Code, rec.Body)
		}
	}
}
