package game

import (
	"fmt"
	"slices"
	"strings"
)

// Announce is how much a world says in chat that nobody asked for. Replies to
// commands always go to chat, and whatever chat doesn't hear goes in the
// activity feed, so the play page has it.
type Announce int

const (
	AnnounceAll  Announce = iota // everything, like IRC IdleRPG
	AnnounceBig                  // only the moments the whole chat shares
	AnnounceNone                 // nothing
)

// AnnounceByName returns the level a world config names. Empty means the
// ruleset's own: a stream's chat is for talking, so there it's the big moments.
func AnnounceByName(name string, rules Ruleset) (Announce, error) {
	switch strings.ToLower(name) {
	case "all":
		return AnnounceAll, nil
	case "big":
		return AnnounceBig, nil
	case "none":
		return AnnounceNone, nil
	case "":
		if rules.Name() == "stream" {
			return AnnounceBig, nil
		}
		return AnnounceAll, nil
	default:
		return 0, fmt.Errorf("unknown announce %q (want all, big or none)", name)
	}
}

// SetAnnounce picks how much this world says unprompted. The default is
// everything. Call it before the world starts ticking or handling messages.
func (m *Manager) SetAnnounce(a Announce) { m.announce = a }

// A voice is one of the ways below to tell people something happened. Pass
// heroes as players, not nicks: chat hears the nick they go by there, and the
// feed, which anyone can read, gets their public name.
type voice func(network, channel, format string, args ...any)

// drama is a highlight of one hero's own story: a kill, a level, a feat. It
// always makes the feed.
func (m *Manager) drama(network, channel, format string, args ...any) {
	if m.announce == AnnounceAll {
		m.out.Say(network, channel, fmt.Sprintf(format, args...))
	}
	m.recordPublic(format, args...)
}

// big is a moment the whole chat shares: a world boss, a quest, what a sub or a
// raid did. It always makes the feed.
func (m *Manager) big(network, channel, format string, args ...any) {
	if m.announce != AnnounceNone {
		m.out.Say(network, channel, fmt.Sprintf(format, args...))
	}
	text, _ := m.inPublic(format, args)
	m.record(text) // everyone's business, whoever's in it
}

// answer is a highlight somebody's command caused, so chat always hears it. It
// always makes the feed.
func (m *Manager) answer(network, channel, format string, args ...any) {
	m.out.Say(network, channel, fmt.Sprintf(format, args...))
	m.recordPublic(format, args...)
}

// aside is routine chatter. It only clutters the feed when chat doesn't hear it.
func (m *Manager) aside(network, channel, format string, args ...any) {
	if m.announce == AnnounceAll {
		m.out.Say(network, channel, fmt.Sprintf(format, args...))
		return
	}
	m.recordPublic(format, args...)
}

// recordPublic adds a line to the feed, with heroes under their public names. It's
// those heroes' own news, or everyone's if there are none in it.
func (m *Manager) recordPublic(format string, args ...any) {
	text, about := m.inPublic(format, args)
	m.record(text, about...)
}

// inPublic is a line as anyone can read it, and the heroes in it.
func (m *Manager) inPublic(format string, args []any) (text string, about []player) {
	public := slices.Clone(args)
	for i, a := range public {
		if p, ok := a.(player); ok {
			public[i] = m.publicName(p)
			about = append(about, p)
		}
	}
	return fmt.Sprintf(format, public...), about
}
