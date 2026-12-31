package youtube

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/castwright/questwright/store"
)

func testQuota(daily int64, at string) (*quota, *time.Time) {
	now, err := time.Parse(time.RFC3339, at)
	if err != nil {
		panic(err)
	}
	q := newQuota(daily, slog.New(slog.NewTextHandler(io.Discard, nil)))
	q.now = func() time.Time { return now }
	return q, &now
}

// spendAll spends on one kind of call until it's refused.
func spendAll(t *testing.T, q *quota, cost int64) (calls int) {
	t.Helper()
	for {
		err := q.spend(context.Background(), cost)
		if errors.Is(err, errQuota) {
			return calls
		}
		if err != nil {
			t.Fatal(err)
		}
		calls++
	}
}

// Replies stop first, then reading, and what's left is for finding broadcasts.
func TestQuotaIsSetAside(t *testing.T) {
	q, _ := testQuota(10_000, "2026-12-31T20:00:00Z")
	if n := spendAll(t, q, costReply); n != 125 {
		t.Errorf("%d replies in a day, want 125 (a quarter of it)", n)
	}
	if n := spendAll(t, q, costRead); n != 1300 {
		t.Errorf("%d reads after that, want 1300 (up to 90 %%)", n)
	}
	if q.canRead() {
		t.Error("canRead with nothing left for it")
	}
	if n := spendAll(t, q, costLookup); n != 1000 {
		t.Errorf("%d lookups after that, want the last 1000", n)
	}
}

func TestRepliesCantEatReadingsReserve(t *testing.T) {
	q, _ := testQuota(10_000, "2026-12-31T20:00:00Z")
	spendAll(t, q, costRead)
	if n := spendAll(t, q, costReply); n != 0 {
		t.Errorf("%d replies out of what's kept for finding broadcasts", n)
	}
}

// The day turns at midnight Pacific, in summer too.
func TestQuotaResetsAtMidnightPacific(t *testing.T) {
	for _, c := range []struct{ before, after string }{
		{"2026-12-31T07:59:00Z", "2026-12-31T08:00:00Z"},
		{"2026-07-04T06:59:00Z", "2026-07-04T07:00:00Z"},
	} {
		q, now := testQuota(100, c.before)
		spendAll(t, q, costLookup)
		q.refused(&apiError{Status: http.StatusForbidden, Reason: "quotaExceeded"})
		if d := untilReset(*now); d != time.Minute {
			t.Errorf("at %s, reset in %s, want 1m", c.before, d)
		}
		*now, _ = time.Parse(time.RFC3339, c.after)
		if err := q.spend(context.Background(), costRead); err != nil {
			t.Errorf("at %s: %v, want a new day", c.after, err)
		}
	}
}

// Reading as often as we say, five chats at once last nearly the whole day.
func TestReadGapLastsTheDay(t *testing.T) {
	for _, chats := range []int{1, 3, 5} {
		q, now := testQuota(10_000, "2026-12-31T08:00:00Z") // midnight Pacific
		q.readingOne(chats)
		for end := now.Add(22 * time.Hour); now.Before(end); {
			for range chats {
				if err := q.spend(context.Background(), costRead); err != nil {
					t.Fatalf("%d chats: ran out at %s", chats, now)
				}
			}
			gap := max(30*time.Second, q.readGap())
			if gap > maxReadGap {
				t.Fatalf("%d chats: a gap of %s", chats, gap)
			}
			*now = now.Add(gap)
		}
	}
}

// With nothing left to read with, don't sit on it: find out now, and go over to
// checking on the broadcast.
func TestNoGapWithNothingLeft(t *testing.T) {
	q, _ := testQuota(10_000, "2026-12-31T20:00:00Z")
	spendAll(t, q, costRead)
	if g := q.readGap(); g != 0 {
		t.Errorf("waits %s before noticing", g)
	}
}

func TestReadGapOnAFreshDay(t *testing.T) {
	q, now := testQuota(10_000, "2026-12-31T08:00:00Z")
	q.readingOne(1)
	if g := q.readGap(); g > 30*time.Second {
		t.Errorf("one chat waits %s, want no more than the default 30s", g)
	}
	q.readingOne(4)
	if g := q.readGap(); g != 2*time.Minute {
		t.Errorf("five chats wait %s, want 2m", g)
	}
	*now = now.Add(23 * time.Hour) // an hour to spend it all in
	if g := q.readGap(); g != 10*time.Second {
		t.Errorf("five chats wait %s near the reset, want 10s", g)
	}
}

// The count outlives a restart, and one the store wouldn't give up at first is
// added when it does.
func TestQuotaIsRemembered(t *testing.T) {
	ctx := context.Background()
	mem := &flakyMemory{Store: store.NewMem()}
	q, _ := testQuota(100, "2026-12-31T20:00:00Z")
	q.mem = mem
	if q.spend(ctx, costReply) != nil || q.spend(ctx, costRead) != nil {
		t.Fatal("spending refused")
	}

	again, now := testQuota(100, "2026-12-31T20:05:00Z")
	again.mem = mem
	mem.set(errors.New("away"))
	if err := again.spend(ctx, costRead); err != nil {
		t.Fatal(err)
	}
	mem.set(nil)
	if err := again.spend(ctx, costRead); err != nil {
		t.Fatal(err)
	}
	if again.used != 35 || again.replies != 20 {
		t.Errorf("used %d, %d on replies; want 35 and 20", again.used, again.replies)
	}
	if s, _ := mem.GetStr(ctx, quotaKey); s != "2026-12-31 35 20" {
		t.Errorf("saved %q", s)
	}

	*now = now.Add(24 * time.Hour)
	next, _ := testQuota(100, now.Format(time.RFC3339))
	next.mem = mem
	if err := next.spend(ctx, costLookup); err != nil || next.used != 1 {
		t.Errorf("next day: %v, used %d; want a fresh start", err, next.used)
	}
}

type flakyMemory struct {
	store.Store
	mu  sync.Mutex
	err error
}

func (m *flakyMemory) set(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

func (m *flakyMemory) GetStr(ctx context.Context, key string) (string, error) {
	m.mu.Lock()
	err := m.err
	m.mu.Unlock()
	if err != nil {
		return "", err
	}
	return m.Store.GetStr(ctx, key)
}

func quickChecks(t *testing.T) {
	was := checkEvery
	checkEvery = 5 * time.Millisecond
	t.Cleanup(func() { checkEvery = was })
}

// Out of units to read with, we stop reading but still notice the stream end.
func TestOutOfReadsStillSeesTheEnd(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })

	a.quota.mu.Lock()
	a.quota.used = a.quota.readMax()
	a.quota.mu.Unlock()
	looks := f.looks()
	waitFor(t, "checks on the broadcast", func() bool { return f.looks() > looks+3 })
	read := f.pages()
	looks = f.looks()
	waitFor(t, "more checks", func() bool { return f.looks() > looks+3 })
	if n := f.pages(); n != read {
		t.Errorf("read chat %d more times with nothing left for it", n-read)
	}
	if hub.lastLive() != "UCstreamer:true" {
		t.Errorf("last status %s while the stream's on", hub.lastLive())
	}
	f.set(func(f *fakeYouTube) { f.live = false })
	waitFor(t, "the end", func() bool { return hub.lastLive() == "UCstreamer:false" })
}

// With units again, reading carries on from now: what was said meanwhile is old.
func TestReadingComesBack(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	a := start(t, f, hub, onlyWhenTold)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	set := func(used int64) {
		a.quota.mu.Lock()
		defer a.quota.mu.Unlock()
		a.quota.used = used
	}
	set(a.quota.readMax())
	looks := f.looks()
	waitFor(t, "checks on the broadcast", func() bool { return f.looks() > looks+1 })
	f.say(text("UCviewer", "Ann", "said while we were out"))
	read := f.pages()
	set(0)
	waitFor(t, "reading again", func() bool { return f.pages() > read+1 })
	f.say(text("UCviewer", "Ann", "hello again"))
	waitFor(t, "a line", func() bool { l, _ := hub.snapshot(); return len(l) > 0 })
	if l, _ := hub.snapshot(); len(l) != 1 || l[0].Text != "hello again" {
		t.Errorf("lines = %+v, want only the new one", l)
	}
}

// When YouTube says it's all gone, nothing's asked until the reset, and we don't
// claim to know the stream's on.
func TestQuotaExceededStopsEverything(t *testing.T) {
	quickChecks(t)
	f := newFakeYouTube(t)
	f.set(func(f *fakeYouTube) { f.live = true })
	hub := streamerHub()
	a := start(t, f, hub)
	waitFor(t, "live", func() bool { return hub.lastLive() == "UCstreamer:true" })
	a.quota.refused(&apiError{Status: http.StatusForbidden, Reason: "quotaExceeded"})
	waitFor(t, "off", func() bool { return hub.lastLive() == "UCstreamer:false" })
	asked := f.looks() + f.pages()
	time.Sleep(100 * time.Millisecond)
	if n := f.looks() + f.pages(); n != asked {
		t.Errorf("%d more requests after YouTube said no", n-asked)
	}
}

func (f *fakeYouTube) pages() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.served
}
