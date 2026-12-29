package alert

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// discord answers with codes in turn, then 204s, and keeps what it's sent.
type discord struct {
	mu    sync.Mutex
	codes []int
	got   []map[string]any
	asked int
}

func (d *discord) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked++
	if len(d.codes) > 0 {
		code := d.codes[0]
		d.codes = d.codes[1:]
		w.Header().Set("Retry-After", "0.01")
		w.WriteHeader(code)
		return
	}
	var m map[string]any
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &m)
	d.got = append(d.got, m)
	w.WriteHeader(http.StatusNoContent)
}

func (d *discord) seen() (got []map[string]any, asked int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.got, d.asked
}

type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *syncLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func rig(t *testing.T, h http.Handler) (*Discord, *syncLog) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	log := &syncLog{}
	d := newDiscord(srv.URL+"/webhooks/1/s3cret", slog.New(slog.NewTextHandler(log, nil)))
	d.pause = time.Millisecond
	go d.Run(t.Context())
	return d, log
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func TestSendsInOrderAndPingsNobody(t *testing.T) {
	far := &discord{codes: []int{429, 500}}
	d, _ := rig(t, far)
	d.Send("one")
	d.Send("two")
	eventually(t, "both", func() bool { got, _ := far.seen(); return len(got) == 2 })
	got, _ := far.seen()
	if got[0]["content"] != "one" || got[1]["content"] != "two" {
		t.Errorf("got %v", got)
	}
	mentions, _ := got[0]["allowed_mentions"].(map[string]any)
	if parse, ok := mentions["parse"].([]any); !ok || len(parse) != 0 {
		t.Errorf("mentions = %v; want none allowed", got[0]["allowed_mentions"])
	}
}

// A webhook that's gone stays gone. The next alert still gets its chance.
func TestGivesUpWhenDiscordSaysNo(t *testing.T) {
	far := &discord{codes: []int{404}}
	d, log := rig(t, far)
	d.Send("one")
	eventually(t, "the log", func() bool { return strings.Contains(log.String(), "404") })
	if _, asked := far.seen(); asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	d.Send("two")
	eventually(t, "the next one", func() bool { got, _ := far.seen(); return len(got) == 1 })
}

// The address is a password. A failure's log mustn't have it.
func TestTheAddressIsNeverLogged(t *testing.T) {
	log := &syncLog{}
	d := newDiscord("http://127.0.0.1:1/webhooks/1/s3cret", slog.New(slog.NewTextHandler(log, nil)))
	d.pause = time.Millisecond
	go d.Run(t.Context())
	d.Send("hi")
	eventually(t, "the log", func() bool { return strings.Contains(log.String(), "not delivered") })
	if strings.Contains(log.String(), "s3cret") {
		t.Errorf("logged the address: %s", log)
	}
	for _, bad := range []string{"", "http://discord.example/s3cret", "s3cret", "https://%zz/s3cret"} {
		if _, err := New(bad, slog.Default()); err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("New(%q) = %v", bad, err)
		}
	}
}

func TestAFullQueueDoesntBlock(t *testing.T) {
	log := &syncLog{}
	d := newDiscord("http://127.0.0.1:1/", slog.New(slog.NewTextHandler(log, nil))) // not running
	for range waiting + 1 {
		d.Send("hi")
	}
	if !strings.Contains(log.String(), "dropped") {
		t.Error("nothing said about the one that didn't fit")
	}
	(*Discord)(nil).Send("alerts are off")
}

func TestPlain(t *testing.T) {
	if got := Plain("@everyone **Ann** <@1>\n[x](http://y)"); got != `\@everyone \*\*Ann\*\* \<\@1\> \[x\]\(http\://y\)` {
		t.Errorf("got %s", got)
	}
}
