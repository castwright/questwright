package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/castwright"
)

func postTip(t *testing.T, web *httptest.Server, world, id string) (int, string) {
	t.Helper()
	body := fmt.Sprintf(`{"id":%q,"at":%q,"cents":500}`, id, time.Now().UTC().Format(time.RFC3339))
	req, _ := http.NewRequest(http.MethodPost, web.URL+"/w/"+world+"/api/tips", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testStreamToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

func TestTipReachesTheWorld(t *testing.T) {
	srv, web := overlayServer(t)
	if code, body := postTip(t, web, "default", "early"); code != http.StatusOK || !strings.Contains(body, "no_effect") {
		t.Errorf("nobody online: %d %s; want no_effect", code, body)
	}
	playsAs(srv, "yt", "UCx", "Carol C", "UCcarol")
	if code, body := postTip(t, web, "default", "t1"); code != http.StatusOK || !strings.Contains(body, `"accepted":true`) {
		t.Fatalf("%d %s", code, body)
	}
	events, err := game.ReadFeed(t.Context(), srv.World("default").Store, 20)
	if err != nil {
		t.Fatal(err)
	}
	feed := fmt.Sprint(events)
	if strings.Count(feed, "a tip") != 1 || !strings.Contains(feed, "Carol C") {
		t.Errorf("feed = %s; want one tip for Carol", feed)
	}
	if code, _ := postTip(t, web, "other", "t2"); code != http.StatusNotFound {
		t.Errorf("a world with no token: %d; want 404", code)
	}
}

// The plugin's own tests use a stand-in for the tips endpoint. This one holds
// the two ends together.
func TestCastwrightPluginDeliversATip(t *testing.T) {
	srv, web := overlayServer(t)
	playsAs(srv, "yt", "UCx", "Carol C", "UCcarol")

	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		var hello map[string]any
		_ = c.ReadJSON(&hello)
		_ = c.WriteJSON(map[string]any{"id": hello["id"], "result": map[string]any{"granted": []string{"events:read"}}})
		_ = c.WriteJSON(map[string]any{"event": "stream.event", "data": map[string]any{
			"id": 7, "platform_id": "sl:1", "at": time.Now().UTC().Format(time.RFC3339),
			"platform": "external", "kind": "donation", "usd_cents": 500,
			"user": map[string]any{"display": "Generous Gail"},
		}})
		_, _, _ = c.ReadMessage() // the catch-up call; no answer
		_, _, _ = c.ReadMessage() // until the plugin hangs up
	}))
	defer engine.Close()

	p, err := castwright.New(engine.URL, "engine-token", "1.0.0",
		castwright.Config{URL: web.URL + "/w/default", Token: testStreamToken}, quietLog())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	var feed string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		events, err := game.ReadFeed(t.Context(), srv.World("default").Store, 20)
		if err != nil {
			t.Fatal(err)
		}
		if feed = fmt.Sprint(events); strings.Contains(feed, "a tip") {
			break
		}
	}
	if strings.Count(feed, "a tip") != 1 || !strings.Contains(feed, "Carol C") || strings.Contains(feed, "Gail") {
		t.Errorf("feed = %s; want one tip for Carol, and no donor", feed)
	}
}
