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
		LiveNow: s.liveNow, Invite: s.cfg.Network.Enrollment == studio.Invite, Contact: s.cfg.Network.Contact.look(),
	})
}

// liveNow is the streams to send people to: whoever's on air and wants to be found,
// and the config's own world if the front page has it anyway.
func (s *Server) liveNow() []front.Stream {
	t := s.topo.Load()
	public := map[string]bool{}
	for _, w := range s.frontWorlds() {
		public[w.ID] = true
	}
	var out []front.Stream
	for _, w := range t.worlds {
		for _, b := range t.bound[w] {
			if !b.onAir.Load() || !platformsWithStreams[b.platform] || !b.listed.Load() && (!w.fixed || !public[w.ID]) {
				continue
			}
			out = append(out, front.Stream{Channel: front.Channel{Platform: b.platform, Channel: b.channel, Title: b.title}, World: w.ID, Shared: w.ID == s.cfg.Network.SharedWorld, PageOnly: b.pageOnly.Load()})
		}
	}
	return out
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
