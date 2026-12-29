package server

import (
	"net/http"
	"strings"

	"github.com/castwright/questwright/internal/front"
	"github.com/castwright/questwright/internal/studio"
)

// front is the page at /, and everywhere nothing else is.
func (s *Server) front() http.Handler {
	return front.Handler(front.Config{
		Worlds: s.frontWorlds, PublicURL: strings.TrimRight(s.cfg.HTTP.PublicURL, "/"), Login: s.login != nil, Studio: s.cfg.Network.on(),
		Invite: s.cfg.Network.Enrollment == studio.Invite, Contact: s.cfg.Network.Contact.look(),
	})
}

// frontWorlds is the worlds the front page may name: all of them if the public
// API already does, else the config's own if there's just the one. Any others
// are for whoever runs them to tell people about.
func (s *Server) frontWorlds() []front.World {
	var out []front.World
	for _, w := range s.topo.Load().worlds {
		if !s.cfg.HTTP.PublicAPI && !w.fixed {
			continue
		}
		info := w.streamInfo()
		fw := front.World{ID: w.ID, Classic: info.Ruleset == "classic", Live: info.Live && w.watch != nil && w.watch.waits()}
		for _, c := range info.Channels {
			fw.Channels = append(fw.Channels, front.Channel{Platform: c.Platform, Channel: c.Channel})
		}
		out = append(out, fw)
	}
	if !s.cfg.HTTP.PublicAPI && len(out) != 1 {
		return nil
	}
	return out
}
