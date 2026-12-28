package server

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Someone who asks for page after page and never reads them mustn't hold up a
// change to the world, or keep it from coming back.
func TestStalledVisitorDoesNotHoldUpChanges(t *testing.T) {
	defer func(d time.Duration) { stallTimeout = d }(stallTimeout)
	stallTimeout = 300 * time.Millisecond
	for _, path := range []string{"static/den.js", "api/bestiary"} {
		t.Run(path, func(t *testing.T) {
			n := mustNetwork(t)
			defer n.Close()
			must(t, n.AddWorld(t.Context(), slow("w", tw("chan")...)))
			web := httptest.NewServer(n.Handler())
			defer web.Close()
			c, err := net.Dial("tcp", web.Listener.Addr().String())
			must(t, err)
			defer c.Close()
			_ = c.(*net.TCPConn).SetReadBuffer(2048)
			cut := make(chan struct{})
			go func() {
				defer close(cut)
				for {
					if _, err := fmt.Fprintf(c, "GET /w/w/%s HTTP/1.1\r\nHost: x\r\n\r\n", path); err != nil {
						return
					}
				}
			}()
			select {
			case <-cut:
			case <-time.After(10 * time.Second):
				t.Fatal("still connected")
			}
			start := time.Now()
			must(t, n.RemoveWorld(t.Context(), "w"))
			if took := time.Since(start); took > drainTimeout/2 {
				t.Errorf("removing the world took %v", took)
			}
			must(t, n.AddWorld(t.Context(), slow("w", tw("chan")...)))
		})
	}
}

// The event stream is one answer that never ends. It isn't a stalled one.
func TestEventStreamOutlivesTheStallTimeout(t *testing.T) {
	defer func(d time.Duration) { stallTimeout = d }(stallTimeout)
	stallTimeout = 50 * time.Millisecond
	n := mustNetwork(t)
	startServer(t, n.Server)
	must(t, n.AddWorld(t.Context(), slow("w", tw("chan")...)))
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	resp, err := http.Get(web.URL + "/w/w/api/stream")
	must(t, err)
	defer resp.Body.Close()
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			lines <- sc.Text()
		}
	}()
	time.Sleep(5 * stallTimeout)
	w := n.World("w")
	w.Game.Enlist("twitch|id-bob", "tw", "bob")
	w.Game.PresentHero("twitch|id-bob", "tw", "chan")
	timeout := time.After(5 * time.Second)
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("the stream was cut off")
			}
			if strings.HasPrefix(l, "event: ") {
				return
			}
		case <-timeout:
			t.Fatal("no event after a quiet spell")
		}
	}
}
