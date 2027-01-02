package server

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/castwright/questwright/account"
)

// How worlds change while the server runs
//
// Which worlds there are, and which channels they play in, is one immutable
// value: a topology. Everything that needs to know (chat, HTTP, heartbeats,
// stream events, account links) loads the current one from Server.topo and
// uses it. Nothing on those paths waits for a change, and none sees half of one.
//
// A change builds the next topology beside the current one, saves it, and only
// then swaps it in. Changes take turns on Server.turn, which nothing else ever
// waits for. A turn lasts through store writes, and through waiting for a
// removed world to finish, so that adding it back can't run two games over one
// set of heroes. Server.mu covers only the swap and starting goroutines. No
// mutex here is held while calling into the game, the store or an adapter.
//
// A caller can still be using the old topology after a swap. So every world and
// every binding counts the calls inside it. Removing one refuses new calls,
// waits for the ones already in, and then tidies up after them.

// topology is which worlds there are and where they play. It's never modified.
type topology struct {
	worlds []*World // the config's, then the stored ones, each in order
	byID   map[string]*World
	idle   []string              // worlds with heroes in the store that aren't running: removed, or skipped at start
	bound  map[*World][]*binding // in order

	bindings      map[string]*binding       // bindingKey(network, channel) → who plays there
	firstWorld    map[string]*World         // network → its first bound world, for private messages
	networkWorlds map[string][]*World       // network → every world bound on it, once each
	channels      map[string][]string       // network → its bound channels
	played        map[*World][]worldChannel // bound, as the world's own code sees it
}

// binding is one channel in one world.
type binding struct {
	key              string // bindingKey(network, channel)
	network, channel string
	platform         string // the adapter's type
	id, title        string // the platform's own ID for it, and what people call it; "" when nobody proved it
	w                *World
	fixed            bool // it's in the config, so it stays
	calls            inflight
	onAir            atomic.Bool // as the adapter last said
	listed           atomic.Bool // see ChannelSpec
	pageOnly         atomic.Bool // see ChannelSpec

	// owner is whose channel it is; nil or "" when nobody is known to own it. For
	// a channel with an id it's only what we last looked up: see owners.go.
	owner atomic.Pointer[string]
}

func (b *binding) ownedBy() string {
	if o := b.owner.Load(); o != nil {
		return *o
	}
	return ""
}

// ident is the platform identity that owns the channel, or "" if nobody proved
// one.
func (b *binding) ident() string {
	if b.id == "" {
		return ""
	}
	return account.PlatformIdentity(b.platform, b.id)
}

// stream names whose stream this is: the same for all of one owner's channels,
// and the channel's own when it has no owner. The config's are the operator's.
func (b *binding) stream() string {
	if b.fixed {
		return "config"
	}
	if o := b.ownedBy(); o != "" {
		return "owner:" + o
	}
	return "channel:" + b.key
}

func (b *binding) info() ChannelInfo {
	return ChannelInfo{World: b.w.ID, Network: b.network, Channel: b.channel, ID: b.id, Title: b.title, Owner: b.ownedBy(), FromConfig: b.fixed, Listed: b.listed.Load(), PageOnly: b.pageOnly.Load()}
}

func newTopology(worlds []*World, bound map[*World][]*binding) *topology {
	t := &topology{
		worlds: worlds, bound: bound, byID: map[string]*World{},
		bindings: map[string]*binding{}, firstWorld: map[string]*World{},
		networkWorlds: map[string][]*World{}, channels: map[string][]string{},
		played: map[*World][]worldChannel{},
	}
	for _, w := range worlds {
		t.byID[w.ID] = w
		for _, b := range bound[w] {
			t.bindings[b.key] = b
			if t.firstWorld[b.network] == nil {
				t.firstWorld[b.network] = w
			}
			if !slices.Contains(t.networkWorlds[b.network], w) {
				t.networkWorlds[b.network] = append(t.networkWorlds[b.network], w)
			}
			t.channels[b.network] = append(t.channels[b.network], b.channel)
			t.played[w] = append(t.played[w], worldChannel{
				key: b.key, network: b.network, channel: b.channel, platform: b.platform, b: b,
			})
		}
	}
	return t
}

// with is the topology with w playing in bs, added at the end if it's new.
func (t *topology) with(w *World, bs []*binding) *topology {
	worlds := t.worlds
	if !slices.Contains(worlds, w) {
		worlds = append(slices.Clone(worlds), w)
	}
	bound := make(map[*World][]*binding, len(t.bound)+1)
	for k, v := range t.bound {
		bound[k] = v
	}
	bound[w] = bs
	return newTopology(worlds, bound)
}

// without is the topology with w gone.
func (t *topology) without(w *World) *topology {
	bound := make(map[*World][]*binding, len(t.bound))
	for k, v := range t.bound {
		if k != w {
			bound[k] = v
		}
	}
	return newTopology(slices.DeleteFunc(slices.Clone(t.worlds), func(o *World) bool { return o == w }), bound)
}

// inflight counts the calls inside something that can go away.
type inflight struct {
	mu   sync.Mutex
	n    int
	gone chan struct{} // set once it's closed to new calls; closed when the last one leaves
}

// enter reports whether a call may go ahead. If so, leave must follow.
func (f *inflight) enter() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone != nil {
		return false
	}
	f.n++
	return true
}

func (f *inflight) leave() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n--; f.n == 0 && f.gone != nil {
		close(f.gone)
	}
}

// refuse turns new calls away. The channel closes once nobody is left inside.
func (f *inflight) refuse() <-chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone == nil {
		f.gone = make(chan struct{})
		if f.n == 0 {
			close(f.gone)
		}
	}
	return f.gone
}

// do runs fn unless f is closed, and reports whether it did.
func (f *inflight) do(fn func()) bool {
	if !f.enter() {
		return false
	}
	defer f.leave()
	fn()
	return true
}
