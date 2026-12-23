package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/castwright/questwright/game"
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
