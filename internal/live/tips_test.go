package live

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

type tipRig struct {
	*rig
	now  time.Time
	got  []int64
	help bool // what the game answers
}

func newTipRig(t *testing.T) *tipRig {
	tr := &tipRig{now: time.Unix(1_800_000_000, 0), help: true}
	tr.rig = newRig(t, func(c *Config) {
		c.StreamToken = overlayToken
		c.Now = func() time.Time { return tr.now }
		c.Tip = func(cents int64) bool { tr.got = append(tr.got, cents); return tr.help }
	})
	return tr
}

func (r *tipRig) post(t *testing.T, token, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/api/tips", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (r *tipRig) tip(t *testing.T, id string, at time.Time, cents int64) tipResult {
	t.Helper()
	resp := r.post(t, overlayToken, fmt.Sprintf(`{"id":%q,"at":%q,"cents":%d}`, id, at.UTC().Format(time.RFC3339Nano), cents))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tip %s: %d", id, resp.StatusCode)
	}
	return decode[tipResult](t, resp)
}

func TestTipsNeedTheToken(t *testing.T) {
	r := newTipRig(t)
	if resp := r.post(t, "wrong", `{}`); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong token: %d; want 401", resp.StatusCode)
	}
	off := &tipRig{rig: newRig(t, nil)}
	if resp := off.post(t, overlayToken, `{}`); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no token configured: %d; want 404", resp.StatusCode)
	}
	if len(r.got) != 0 {
		t.Errorf("the game heard %v", r.got)
	}
}

func TestTipCountsOnce(t *testing.T) {
	r := newTipRig(t)
	if res := r.tip(t, "a", r.now, 500); !res.Accepted || res.Reason != "" {
		t.Fatalf("first = %+v", res)
	}
	r.now = r.now.Add(5 * time.Minute)
	if res := r.tip(t, "a", r.now.Add(-5*time.Minute), 500); res.Accepted || res.Reason != "duplicate" {
		t.Errorf("repeat = %+v; want duplicate", res)
	}
	r.tip(t, "b", r.now, 700)
	if len(r.got) != 2 || r.got[0] != 500 || r.got[1] != 700 {
		t.Errorf("the game heard %v; want 500 and 700", r.got)
	}
	r.now = r.now.Add(2 * time.Hour)
	r.tip(t, "c", r.now, 1)
	if n := len(r.api.toolsOf("").tips.seen); n != 1 {
		t.Errorf("%d tips remembered after two hours; want just the new one", n)
	}
}

func TestTipAge(t *testing.T) {
	r := newTipRig(t)
	for id, c := range map[string]struct {
		off    time.Duration
		reason string
	}{
		"old":       {-11 * time.Minute, "stale"},
		"future":    {11 * time.Minute, "future"},
		"late":      {-9 * time.Minute, ""},
		"clockskew": {time.Minute, ""},
	} {
		if res := r.tip(t, id, r.now.Add(c.off), 500); res.Reason != c.reason || res.Accepted != (c.reason == "") {
			t.Errorf("%s = %+v; want reason %q", id, res, c.reason)
		}
	}
	if len(r.got) != 2 {
		t.Errorf("the game heard %d tips; want 2", len(r.got))
	}
}

func TestTipAmounts(t *testing.T) {
	r := newTipRig(t)
	r.tip(t, "huge", r.now, 9_999_999)
	resp := r.post(t, overlayToken, `{"id":"norate","at":"`+r.now.UTC().Format(time.RFC3339)+`"}`)
	if res := decode[tipResult](t, resp); !res.Accepted {
		t.Errorf("no amount = %+v; want accepted", res)
	}
	if len(r.got) != 2 || r.got[0] != maxTipCents || r.got[1] != 0 {
		t.Errorf("the game heard %v; want %d and 0", r.got, maxTipCents)
	}
}

func TestTipThatHelpsNobody(t *testing.T) {
	r := newTipRig(t)
	r.help = false
	if res := r.tip(t, "a", r.now, 500); res.Accepted || res.Reason != "no_effect" {
		t.Errorf("= %+v; want no_effect", res)
	}
}

func TestBadTips(t *testing.T) {
	r := newTipRig(t)
	at := `"at":"` + r.now.UTC().Format(time.RFC3339) + `"`
	for name, body := range map[string]string{
		"not JSON":     `tip`,
		"no id":        `{` + at + `,"cents":5}`,
		"long id":      `{"id":"` + strings.Repeat("x", 201) + `",` + at + `}`,
		"no time":      `{"id":"a","cents":5}`,
		"negative":     `{"id":"a",` + at + `,"cents":-5}`,
		"a donor name": `{"id":"a",` + at + `,"cents":5,"name":"bob"}`,
		"huge body":    `{"id":"a",` + at + `,"cents":5` + strings.Repeat(" ", maxTipBody) + `}`,
	} {
		if resp := r.post(t, overlayToken, body); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d; want 400", name, resp.StatusCode)
		}
	}
	if len(r.got) != 0 {
		t.Errorf("the game heard %v", r.got)
	}
}

func TestTipRateLimitIsItsOwn(t *testing.T) {
	r := newTipRig(t)
	for i := range tipRate {
		r.tip(t, fmt.Sprint(i), r.now, 100)
	}
	if resp := r.post(t, overlayToken, `{}`); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("one too many: %d; want 429", resp.StatusCode)
	}
	if resp := r.overlay(t, overlayToken, ""); resp.StatusCode != http.StatusOK {
		t.Errorf("tips used up the overlay's share: %d", resp.StatusCode)
	}
}
