package presence

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Heartbeat timing. Browsers throttle a hidden tab's timers to once a minute,
// so tabs beat every 60s and the window forgives one missed beat.
const (
	BeatEvery     = 60 * time.Second
	BeatWindow    = 150 * time.Second
	beatMinGap    = 20 * time.Second // closer beats from one tab are acknowledged, not counted
	beatRate      = 10               // beats per session per minute; more are refused
	beatRateSpan  = time.Minute
	maxSuperseded = 8 // superseded tabs remembered per account
)

// Beat is one heartbeat from an open game tab.
type Beat struct {
	World   string // the world the tab is showing
	Account string // the signed-in account
	Session string // the browser session, for the rate cap
	Tab     string // an ID the tab made up for itself
}

// BeatResult is what a beat did.
type BeatResult struct {
	Present    bool   // the account is present in this world through its tab
	Superseded bool   // a newer tab took over: this one should stop beating
	Limited    bool   // over the rate cap
	Reason     string // why the beat didn't count, from the world's gate; "" if it did
}

// Heartbeat is presence by open game tab. One Heartbeat covers every world,
// because an account is present in one world at a time: the latest beat wins,
// and the world it left drops it at once. Within a world only the newest tab
// counts.
//
// Sinks are called with Heartbeat's lock held, so a world sees its presence
// changes in order. They must not call back in.
type Heartbeat struct {
	now func() time.Time

	mu       sync.Mutex
	worlds   map[string]*beatWorld
	seen     map[string]*tab        // account → its counting tab
	sessions map[string][]time.Time // session → recent beats
}

type beatWorld struct {
	sink Sink
	gate func(account string) string
}

type tab struct {
	world, id string
	last      time.Time
	old       []string // tabs this one superseded, newest last
}

// NewHeartbeat returns a heartbeat source with no worlds. now is the clock.
func NewHeartbeat(now func() time.Time) *Heartbeat {
	return &Heartbeat{now: now, worlds: map[string]*beatWorld{}, seen: map[string]*tab{}, sessions: map[string][]time.Time{}}
}

// AddWorld lets world receive beats. sink gets Present on every counted beat
// (so a hero made after the tab opened comes online) and Absent with Timeout.
// Its nick argument is the account, and network and channel are empty. gate
// says why an account's beats don't count right now, or "" if they do. A
// beat that doesn't count doesn't drop anyone; it just doesn't keep them.
func (h *Heartbeat) AddWorld(world string, sink Sink, gate func(account string) string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.worlds[world] = &beatWorld{sink: sink, gate: gate}
}

// RemoveWorld stops world's beats and forgets who was in it. Once it returns,
// the world's sink isn't called again.
func (h *Heartbeat) RemoveWorld(world string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.worlds, world)
	for account, t := range h.seen {
		if t.world == world {
			delete(h.seen, account)
		}
	}
}

// Beat records one beat.
func (h *Heartbeat) Beat(b Beat) BeatResult {
	h.mu.Lock()
	limited := h.limited(b.Session)
	w, ok := h.worlds[b.World]
	h.mu.Unlock()
	switch {
	case limited:
		return BeatResult{Limited: true}
	case !ok:
		return BeatResult{Reason: "unsupported"}
	}
	reason := w.gate(b.Account) // reads stores: not under the lock

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.worlds[b.World] != w {
		return BeatResult{Reason: "unsupported"} // removed while we asked
	}
	now := h.now()
	cur := h.seen[b.Account]
	if cur != nil && now.Sub(cur.last) >= BeatWindow {
		h.drop(b.Account, cur)
		cur = nil
	}
	here := cur != nil && cur.world == b.World
	if here && cur.id != b.Tab && slices.Contains(cur.old, b.Tab) {
		return BeatResult{Present: true, Superseded: true}
	}
	if reason != "" {
		return BeatResult{Present: here, Reason: reason}
	}
	switch {
	case here && cur.id == b.Tab:
		if now.Sub(cur.last) < beatMinGap {
			return BeatResult{Present: true}
		}
	case here:
		cur.old = append(cur.old, cur.id)
		if len(cur.old) > maxSuperseded {
			cur.old = cur.old[1:]
		}
		cur.id = b.Tab
	default:
		if cur != nil {
			h.drop(b.Account, cur) // moved worlds
		}
		cur = &tab{world: b.World, id: b.Tab}
		h.seen[b.Account] = cur
	}
	cur.last = now
	w.sink.Present("", b.Account, b.Account, "")
	return BeatResult{Present: true}
}

// limited counts a beat against its session's rate. Caller holds h.mu.
func (h *Heartbeat) limited(session string) bool {
	now := h.now()
	recent := h.sessions[session]
	for len(recent) > 0 && now.Sub(recent[0]) >= beatRateSpan {
		recent = recent[1:]
	}
	if len(recent) >= beatRate {
		h.sessions[session] = recent
		return true
	}
	h.sessions[session] = append(recent, now)
	return false
}

// drop takes an account offline in the world it was in. Caller holds h.mu.
func (h *Heartbeat) drop(account string, t *tab) {
	delete(h.seen, account)
	if w, ok := h.worlds[t.world]; ok {
		w.sink.Absent("", account, account, Timeout)
	}
}

// Sweep takes everyone offline whose tab has been silent for the window.
func (h *Heartbeat) Sweep() {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for account, t := range h.seen {
		if now.Sub(t.last) >= BeatWindow {
			h.drop(account, t)
		}
	}
	for s, recent := range h.sessions {
		if now.Sub(recent[len(recent)-1]) >= beatRateSpan {
			delete(h.sessions, s)
		}
	}
}

// Run sweeps until ctx is cancelled.
func (h *Heartbeat) Run(ctx context.Context) error {
	t := time.NewTicker(BeatWindow / 15)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			h.Sweep()
		}
	}
}
