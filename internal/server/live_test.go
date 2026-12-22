package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/castwright/questwright/chat"
)

// The live API sits under each world, behind the real session cookie.
func TestLiveAPIMountedPerWorld(t *testing.T) {
	srv, web, _ := loginServer(t)
	srv.Deliver("default", chat.Message{Network: "tw", Channel: "somestreamer", Nick: "bob", Account: "1234", Text: "!rpg"})

	anon, err := http.Get(web.URL + "/w/default/api/me")
	if err != nil {
		t.Fatal(err)
	}
	_ = anon.Body.Close()
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("signed-out me = %d", anon.StatusCode)
	}

	c, _ := signInBrowser(t, web)
	resp, err := c.Get(web.URL + "/w/default/api/me")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"key":"twitch|1234"`) {
		t.Fatalf("signed-in me = %d %s", resp.StatusCode, body)
	}

	world, err := http.Get(web.URL + "/w/default/api/world")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(world.Body)
	_ = world.Body.Close()
	if world.StatusCode != http.StatusOK || !strings.Contains(string(body), `"online":[{"key":"twitch|1234"`) {
		t.Fatalf("world = %d %s", world.StatusCode, body)
	}
}

func TestLiveAPIWithoutLogin(t *testing.T) {
	srv, err := New(testConfig("classic"), nil, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/w/default/api/me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("me without login = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/w/default/api/boards", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("boards = %d", rec.Code)
	}
}
