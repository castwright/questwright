package pace

import (
	"context"
	"testing"
	"time"
)

func TestBurstThenPace(t *testing.T) {
	now := time.Unix(0, 0)
	l := New(2, 0.5, func() time.Time { return now })
	for i := range 2 {
		if d := l.Reserve(); d != 0 {
			t.Fatalf("burst line %d waits %v; want 0", i, d)
		}
	}
	if d := l.Reserve(); d != 2*time.Second {
		t.Fatalf("third line waits %v; want 2s", d)
	}
	now = now.Add(10 * time.Second)
	if d := l.Reserve(); d != 0 {
		t.Fatalf("after a long pause, wait %v; want 0", d)
	}
}

func TestWaitStopsOnCancel(t *testing.T) {
	l := New(1, 0.001, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	if !l.Wait(ctx) {
		t.Fatal("the first line should go straight out")
	}
	cancel()
	if l.Wait(ctx) {
		t.Fatal("Wait returned true after cancel")
	}
}
