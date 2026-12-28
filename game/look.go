package game

import (
	"context"
	"regexp"
	"strings"
)

// lookKey holds the parts of a hero's look their player picked, for the play
// page: "hair:long hat:none skin:2". Empty means the look they were dealt. The
// page knows what the parts and values mean. Here they're only words, so new art
// needs nothing from the game.
func lookKey(player string) string { return "rpg:look:" + player }

const lookParts = 8 // skin, eye, hair, shade, beard, hat, cloth and gear

var lookPart = regexp.MustCompile(`^(skin|eye|hair|shade|beard|hat|cloth|gear):([a-z]{1,12}|[0-9]{1,2})$`)

// lookOK says whether a look is well formed: each part once at most. Everyone's
// page gets it, so nothing else goes in.
func lookOK(look string) bool {
	if look == "" {
		return true
	}
	parts := strings.Split(look, " ")
	if len(parts) > lookParts {
		return false
	}
	seen := map[string]bool{}
	for _, p := range parts {
		m := lookPart.FindStringSubmatch(p)
		if m == nil || seen[m[1]] {
			return false
		}
		seen[m[1]] = true
	}
	return true
}

// setLook changes how a hero is drawn, and tells the pages watching.
func (m *Manager) setLook(p player, look string) string {
	ctx := context.Background()
	if _, ok := m.HeroLevel(p.key); !ok {
		return "you have no hero to dress yet."
	}
	var err error
	if look == "" {
		err = m.store.Del(ctx, lookKey(p.key))
	} else {
		err = m.store.SetStr(ctx, lookKey(p.key), look)
	}
	if err != nil {
		m.log.Warn("look not saved", "err", err)
		return "that didn't go through. try again in a moment."
	}
	m.publish(Event{Kind: EventLook, Hero: p.key})
	if look == "" {
		return "Back to the look you were dealt."
	}
	return "Your new look is saved."
}
