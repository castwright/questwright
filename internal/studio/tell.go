package studio

import (
	"fmt"
	"net/url"

	"github.com/castwright/questwright/internal/alert"
	"github.com/castwright/questwright/internal/login"
)

var channelPages = map[string]string{
	"twitch":  "https://www.twitch.tv/",
	"youtube": "https://www.youtube.com/channel/",
	"kick":    "https://kick.com/",
}

// who is a channel in an alert: its name, and a link to look at. Strangers pick their
// names.
func who(c Channel) string {
	return fmt.Sprintf("**%s** (%s, <%s%s>)", alert.Plain(c.Title), login.Title(c.Platform), channelPages[c.Platform], url.PathEscape(c.Name))
}

func (s *Service) places(c Channel) string {
	return fmt.Sprintf("%d of %d %s places taken.", s.playing(c.Adapter), s.c.MaxChannels, login.Title(c.Platform))
}

// tellJoined tells the operator about a channel that's new here.
func (s *Service) tellJoined(c Channel) {
	if s.c.Alert == nil {
		return
	}
	where := "They have a world of their own, " + c.World + "."
	if c.World == s.c.SharedWorld {
		where = "They're in the shared world."
	}
	s.c.Alert(fmt.Sprintf("%s signed up. %s %s", who(c), where, s.places(c)))
	if s.isFull(c.Adapter) {
		s.c.Alert("That was the last " + login.Title(c.Platform) + " place. New streamers are told that sign-ups are full.")
	}
}

// tellLeft tells the operator about channels their streamer took out.
func (s *Service) tellLeft(cs []Channel) {
	if s.c.Alert == nil {
		return
	}
	for _, c := range cs {
		s.c.Alert(fmt.Sprintf("%s left. %s", who(c), s.places(c)))
	}
}
