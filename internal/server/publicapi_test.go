package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/castwright/questwright/internal/publicapi"
)

func TestPublicAPIIsOffByDefault(t *testing.T) {
	const base = "store: memory\nworlds:\n  - id: default\n"
	for yaml, want := range map[string]int{
		base:                                  http.StatusNotFound,
		base + "http:\n  public_api: false\n": http.StatusNotFound,
		base + "http:\n  public_api: true\n":  http.StatusOK,
	} {
		cfg, err := Parse([]byte(yaml))
		if err != nil {
			t.Fatal(err)
		}
		srv, err := New(cfg, nil, quietLog())
		if err != nil {
			t.Fatal(err)
		}
		h := srv.Handler()
		for _, route := range append(publicapi.Routes(), "/api/v1/", "/api/v1/nope") {
			path := strings.NewReplacer("{id}", "default").Replace(route)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			api := w.Header().Get("Access-Control-Allow-Origin") != ""
			if on := want == http.StatusOK; api != on || (!on && w.Code != want) {
				t.Errorf("%q: %s = %d, from the API: %v; want %v", yaml, path, w.Code, api, on)
			}
			if route == "/api/v1/worlds" && w.Code != want {
				t.Errorf("%q: %s = %d; want %d", yaml, path, w.Code, want)
			}
		}
		_ = srv.Close()
	}
}

func TestPublicAPIListsTheRunningWorlds(t *testing.T) {
	srv, web := overlayServer(t)
	playsAs(srv, "tw", "streamer", "bob", "1234")
	resp, err := http.Get(web.URL + "/api/v1/worlds")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	body := string(b)
	for _, want := range []string{
		`{"id":"default","ruleset":"stream","live":false,"online":1,"channels":[{"platform":"twitch","channel":"streamer"},{"platform":"youtube","channel":"UCx"}]}`,
		`{"id":"other","ruleset":"stream","live":true,"online":0,"channels":[]}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%s; want %s", body, want)
		}
	}
}
