package game

// Recheck looks again at everyone who's online in chat as the hero under key,
// after somebody was unlinked from it. Whoever it isn't any more goes offline,
// or comes back as their own hero if they have one. It costs nobody anything.
// So does anyone the store can't place just now: it might be them who left.
// Open game tabs go by their own sign-in.
func (m *Manager) Recheck(key string) {
	type entry struct {
		at string
		p  player
	}
	var here []entry
	m.mu.Lock()
	for at, p := range m.online {
		if p.key == key && !p.web {
			here = append(here, entry{at, p})
		}
	}
	m.mu.Unlock()

	for _, e := range here {
		now := m.resolve(e.p.network, e.p.account, e.p.seenAs)
		if now == key {
			continue
		}
		m.mu.Lock()
		same := m.online[e.at] == e.p
		if same {
			delete(m.online, e.at)
		}
		gone := same && !m.onlineKeyLocked(key)
		m.mu.Unlock()
		if gone {
			m.publish(Event{Kind: EventOffline, Hero: key})
		}
		if _, ok := m.HeroLevel(now); ok && same {
			m.setOnline(e.p.network, e.p.nick, e.p.account, e.p.channel, now)
		}
	}
}
