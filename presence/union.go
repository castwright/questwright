package presence

import "sync"

// Union lets several sources vouch for the same people in one world. Someone
// is present while any source has them, and a Timeout only gets through once
// the last source lets go. Part, Quit and Kick are the person leaving, not one
// source losing sight of them, so those get through at once.
//
// The sink is called with Union's lock held, so it sees changes in order. It
// must not call back in.
type Union struct {
	Shared SharedNicks // set it before the first call

	sink Sink

	mu   sync.Mutex
	held map[string]map[string]bool // who → the sources that have them
}

// NewUnion returns a union feeding sink.
func NewUnion(sink Sink) *Union { return &Union{sink: sink, held: map[string]map[string]bool{}} }

// From is the sink for one source. Sources with the same name count as one.
func (u *Union) From(source string) Sink { return unionSource{u: u, name: source} }

// Rename moves a person's sources to their new nick, except the ones in drop:
// sources that will go on reporting them under the old nick. It's for networks
// where the nick is the person, so not ones with SharedNicks.
func (u *Union) Rename(network, oldNick, newNick string, drop ...string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	from := u.Shared.Key(network, oldNick, "")
	names := u.held[from]
	delete(u.held, from)
	for _, d := range drop {
		delete(names, d)
	}
	for name := range names {
		u.holdLocked(u.Shared.Key(network, newNick, ""), name)
	}
}

func (u *Union) holdLocked(k, source string) {
	if u.held[k] == nil {
		u.held[k] = map[string]bool{}
	}
	u.held[k][source] = true
}

type unionSource struct {
	u    *Union
	name string
}

func (s unionSource) Present(network, nick, account, channel string) {
	s.u.mu.Lock()
	defer s.u.mu.Unlock()
	s.u.holdLocked(s.u.Shared.Key(network, nick, account), s.name)
	s.u.sink.Present(network, nick, account, channel)
}

func (s unionSource) Absent(network, nick, account string, reason AbsentReason) {
	s.u.mu.Lock()
	defer s.u.mu.Unlock()
	k := s.u.Shared.Key(network, nick, account)
	if reason == Timeout {
		delete(s.u.held[k], s.name)
		if len(s.u.held[k]) > 0 {
			return
		}
	}
	delete(s.u.held, k)
	s.u.sink.Absent(network, nick, account, reason)
}
