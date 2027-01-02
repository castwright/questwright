package presence

import (
	"maps"
	"slices"
	"strings"
	"sync"
)

// Union lets several sources vouch for the same people in one world. Someone
// is present while any source has them, and a Timeout only gets through once
// the last source lets go. Part, Quit and Kick are the person leaving, not one
// source losing sight of them, so those get through at once. (With Follow, only
// a Quit does.)
//
// A source can report someone again where it already has them. The sink hears it
// again too, but it's no news about where they are.
//
// The sink is called with Union's lock held, so it sees changes in order. It
// must not call back in.
type Union struct {
	Shared SharedNicks // set it before the first call

	// Follow keeps the sink's idea of where someone is true: when the source it
	// heard from last lets go of them, they're reported present again in a
	// channel that still has them. It also makes a Part or a Kick about the one
	// channel: it only gets through when no other source has them. Set it before
	// the first call, in a world where it matters whose channel someone is in.
	Follow bool

	// Counts says whether being in a channel makes someone present right now: a
	// stream that's off air doesn't, say. The union remembers who's in one that
	// doesn't count, so they're present as soon as it does. Call Recheck when the
	// answer changes. nil means every channel counts. Set it before the first call.
	Counts func(network, channel string) bool

	// Met hears about someone a source has who isn't present, because nowhere they
	// are counts. Like the sink, it's called with the lock held. nil is nobody asked.
	Met func(network, nick, account, channel string)

	sink Sink

	mu   sync.Mutex
	held map[string]*holding // who → who has them
}

// holding is one person some source has.
type holding struct {
	network, nick, account string
	by                     map[string]string // source → the channel it has them in
	last                   string            // the source the sink heard from last
	on                     bool              // the sink has them: they're somewhere that counts
}

// NewUnion returns a union feeding sink.
func NewUnion(sink Sink) *Union { return &Union{sink: sink, held: map[string]*holding{}} }

// From is the sink for one source. Sources with the same name count as one.
func (u *Union) From(source string) Sink { return unionSource{u: u, name: source} }

func (u *Union) counts(h *holding, source string) bool {
	return u.Counts == nil || u.Counts(h.network, h.by[source])
}

// Recheck goes by what Counts says now: whoever's only in channels that no longer
// count times out, and whoever's in one that now does is present.
func (u *Union) Recheck() {
	if u.Counts == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	known := map[[2]string]bool{}
	for _, h := range u.held {
		at := [2]string{h.network, h.by[h.last]}
		ok, asked := known[at]
		if !asked {
			ok = u.counts(h, h.last)
			known[at] = ok
		}
		if !ok || !h.on {
			u.moveOn(h, h.by[h.last])
		}
	}
}

// Present reports whether the sink has this person, through any source.
func (u *Union) Present(network, nick, account string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	h := u.held[u.Shared.Key(network, nick, account)]
	return h != nil && h.on
}

// Rename moves a person's sources to their new nick, except the ones in drop:
// sources that will go on reporting them under the old nick. It's for networks
// where the nick is the person, so not ones with SharedNicks.
func (u *Union) Rename(network, oldNick, newNick string, drop ...string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	from, to := u.Shared.Key(network, oldNick, ""), u.Shared.Key(network, newNick, "")
	h := u.held[from]
	if h == nil {
		return
	}
	delete(u.held, from)
	in := h.by[h.last] // where the sink has them
	for _, d := range drop {
		delete(h.by, d)
	}
	if there := u.held[to]; there != nil {
		maps.Copy(there.by, h.by)
		if there.account == "" {
			there.account = h.account
		}
		if _, ok := h.by[h.last]; ok {
			there.last = h.last
		}
		there.on = there.on || h.on
		h = there
	}
	if len(h.by) == 0 {
		return
	}
	h.nick = newNick
	u.held[to] = h
	if h.by[h.last] != in {
		u.moveOn(h, in)
	}
}

// moveOn makes the last source one that still has them, preferably in the
// channel in, and with Follow tells the sink. If nowhere they are counts, they time
// out. Caller holds u.mu.
func (u *Union) moveOn(h *holding, in string) {
	names := slices.Sorted(maps.Keys(h.by))
	counting := slices.DeleteFunc(slices.Clone(names), func(s string) bool { return !u.counts(h, s) })
	if len(counting) == 0 {
		h.last = names[0]
		if h.on {
			h.on = false
			u.sink.Absent(h.network, h.nick, h.account, Timeout)
		}
		return
	}
	names = counting
	h.last = names[0]
	if i := slices.IndexFunc(names, func(s string) bool { return strings.EqualFold(h.by[s], in) }); i >= 0 {
		h.last = names[i]
	}
	if was := h.on; u.Follow || !was {
		h.on = true
		u.sink.Present(h.network, h.nick, h.account, h.by[h.last])
	}
}

// Release is a source going away for good, like a channel the world has left:
// everyone it had times out, unless another source has them too.
func (u *Union) Release(source string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for k, h := range u.held {
		if _, ok := h.by[source]; ok && u.letGo(k, source) && h.on {
			u.sink.Absent(h.network, h.nick, h.account, Timeout)
		}
	}
}

// Where is the channel each person present on network is in, as far as the sources
// know, by SharedNicks.Key.
func (u *Union) Where(network string) map[string]string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]string{}
	for k, h := range u.held {
		if h.network == network && h.on {
			out[k] = h.by[h.last]
		}
	}
	return out
}

// In is every channel the sources have each person on network in, by
// SharedNicks.Key.
func (u *Union) In(network string) map[string][]string {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string][]string{}
	for k, h := range u.held {
		if h.network == network {
			out[k] = slices.Compact(slices.Sorted(maps.Values(h.by)))
		}
	}
	return out
}

// letGo takes source off the person under k and reports whether that was the
// last one. Caller holds u.mu.
func (u *Union) letGo(k, source string) bool {
	h := u.held[k]
	if h == nil {
		return true
	}
	delete(h.by, source)
	if len(h.by) == 0 {
		delete(u.held, k)
		return true
	}
	if h.last == source {
		u.moveOn(h, "")
	}
	return false
}

type unionSource struct {
	u    *Union
	name string
}

func (s unionSource) Present(network, nick, account, channel string) {
	s.u.mu.Lock()
	defer s.u.mu.Unlock()
	k := s.u.Shared.Key(network, nick, account)
	h := s.u.held[k]
	if h == nil {
		h = &holding{by: map[string]string{}}
		s.u.held[k] = h
	}
	h.network, h.nick = network, nick
	if account != "" {
		h.account = account
	}
	was, again := h.by[s.name]
	if !again || !strings.EqualFold(was, channel) {
		h.by[s.name] = channel
		if h.last == "" || s.u.counts(h, s.name) {
			h.last = s.name
		}
	}
	if !s.u.counts(h, h.last) {
		s.u.moveOn(h, h.by[h.last])
		if !h.on && s.u.Met != nil {
			s.u.Met(network, nick, account, channel)
		}
		return
	}
	h.on = true
	s.u.sink.Present(network, nick, account, h.by[h.last])
}

func (s unionSource) Absent(network, nick, account string, reason AbsentReason) {
	s.u.mu.Lock()
	defer s.u.mu.Unlock()
	k := s.u.Shared.Key(network, nick, account)
	h := s.u.held[k]
	oneSource := reason == Timeout || s.u.Follow && reason != Quit
	if oneSource && !s.u.letGo(k, s.name) {
		return
	}
	delete(s.u.held, k)
	if h != nil && !h.on {
		return // the sink has had them leave already
	}
	s.u.sink.Absent(network, nick, account, reason)
}
