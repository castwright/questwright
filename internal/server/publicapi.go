package server

import (
	"net/http"

	"github.com/castwright/questwright/internal/publicapi"
)

// publicAPI is the read-only API third parties use, over every world.
func (s *Server) publicAPI() http.Handler {
	return publicapi.New(publicapi.Config{
		Worlds: publicWorlds{s}, TrustForwarded: s.cfg.HTTP.TrustForwarded, Log: s.log,
	}).Handler()
}

// publicWorlds is how the public API finds the running worlds.
type publicWorlds struct{ s *Server }

func (p publicWorlds) PublicWorlds() []publicapi.World {
	out := make([]publicapi.World, 0, len(p.s.worlds))
	for _, w := range p.s.worlds {
		out = append(out, w.public())
	}
	return out
}

func (p publicWorlds) PublicWorld(id string) (publicapi.World, bool) {
	w := p.s.World(id)
	if w == nil {
		return publicapi.World{}, false
	}
	return w.public(), true
}

func (w *World) public() publicapi.World {
	info := w.streamInfo()
	out := publicapi.World{ID: w.ID, Ruleset: info.Ruleset, Live: info.Live, Game: w.Game, Store: w.Store}
	for _, c := range info.Channels {
		out.Channels = append(out.Channels, publicapi.Channel(c))
	}
	return out
}
