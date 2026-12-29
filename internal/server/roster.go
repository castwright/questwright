package server

import (
	"context"
	"sync"
	"time"

	"github.com/castwright/questwright/game"
)

// rosterAge is how old the roster can get. It's also how long someone's first
// !rpg can take to count in the other worlds.
const rosterAge = time.Minute

// roster is who has a hero in which world. It's asked about everyone in every
// chat, so it's read a world at a time and kept for a while.
type roster struct {
	mu   sync.Mutex
	read time.Time
	in   map[*World]map[string]bool // world → its heroes' keys
}

// playsOutside reports whether key has a hero in a world other than w.
func (r *roster) playsOutside(w *World, key string, topo func() *topology) bool {
	t := topo()
	if t == nil || len(t.worlds) < 2 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := time.Now(); r.in == nil || now.Sub(r.read) >= rosterAge {
		in := make(map[*World]map[string]bool, len(t.worlds))
		for _, o := range t.worlds {
			keys, err := game.ReadHeroKeys(context.Background(), o.Store)
			if err != nil {
				in[o] = r.in[o] // what we knew
				continue
			}
			in[o] = keys
		}
		r.in, r.read = in, now
	}
	for o, keys := range r.in {
		if o != w && keys[key] {
			return true
		}
	}
	return false
}
