package live

import (
	"net/http"
	"testing"
)

func postLive(t *testing.T, r *rig, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/api/live", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestGoingLiveEndpoint(t *testing.T) {
	calls := 0
	r := newRig(t, func(c *Config) {
		c.StreamToken = overlayToken
		c.GoingLive = func() int { calls++; return 2 }
	})
	if resp := postLive(t, r, "wrong"); resp.StatusCode != http.StatusUnauthorized || calls != 0 {
		t.Errorf("wrong token: %d after %d calls; want a 401 and none", resp.StatusCode, calls)
	}
	resp := postLive(t, r, overlayToken)
	if got := decode[map[string]int](t, resp); resp.StatusCode != http.StatusOK || got["checking"] != 2 {
		t.Errorf("= %d %v", resp.StatusCode, got)
	}
	for range liveRate {
		resp = postLive(t, r, overlayToken)
	}
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" || calls != liveRate {
		t.Errorf("one too many = %d after %d calls; want 429 after %d", resp.StatusCode, calls, liveRate)
	}
	if off := postLive(t, newRig(t, nil), overlayToken); off.StatusCode != http.StatusNotFound {
		t.Errorf("no token configured: %d; want 404", off.StatusCode)
	}
}
