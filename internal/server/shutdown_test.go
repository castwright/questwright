package server

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// Open pages don't hold up a restart.
func TestStopsWithAPageOpen(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := ln.Addr().String()
	must(t, ln.Close())
	n := mustNetwork(t, func(c *Config) { c.HTTP.Addr = addr })
	defer n.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()

	var resp *http.Response
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if resp, err = http.Get("http://" + addr + "/w/default/api/stream"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	start := time.Now()
	cancel()
	must(t, <-done)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("took %v to stop with a page open", took)
	}
}
