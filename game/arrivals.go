package game

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	arrivalGap   = 5 * time.Minute // between two arrival lines in one channel
	arrivalAgain = 12 * time.Hour  // before the same hero is news again: about once a stream
	arrivalNames = 3               // how many a line names before it counts the rest
)

// arrive notes that the hero under key just came online, for tellArrivals.
func (m *Manager) arrive(key string) {
	if m.announce == AnnounceNone {
		return
	}
	m.amu.Lock()
	defer m.amu.Unlock()
	if !slices.Contains(m.arrivals, key) {
		m.arrivals = append(m.arrivals, key)
	}
}

// markArrived stops key's hero being news for a while.
func (m *Manager) markArrived(ctx context.Context, key string) {
	_ = m.store.HSet(ctx, sheetKey(key), "arrived", m.now().Unix())
}

// tellArrivals says who came online, in the channel each of them is in. A
// channel that heard a line lately waits, and whoever arrives meanwhile goes in
// its next one, unless they've left by then. It's not in the feed: the play page
// lists who's online.
func (m *Manager) tellArrivals(ctx context.Context) {
	m.amu.Lock()
	pending := m.arrivals
	m.arrivals = nil
	m.amu.Unlock()
	if len(pending) == 0 {
		return
	}
	here := map[string]player{}
	for _, p := range m.snapshot() {
		here[p.key] = p
	}
	now := m.now()
	type place struct{ network, channel string }
	var places []place // in the order they'll be told
	came := map[place][]player{}
	var wait []string
	for _, key := range pending {
		p, ok := here[key]
		if !ok || p.network == "" {
			continue
		}
		sheet, err := m.store.HGetAll(ctx, sheetKey(key))
		if err != nil || now.Sub(time.Unix(sheet["arrived"], 0)) < arrivalAgain {
			continue
		}
		at := place{p.network, p.channel}
		if now.Sub(m.arrivalsTold[p.network+"\x00"+p.channel]) < arrivalGap {
			wait = append(wait, key)
			continue
		}
		if came[at] == nil {
			places = append(places, at)
		}
		came[at] = append(came[at], p)
	}
	for _, at := range places {
		m.arrivalsTold[at.network+"\x00"+at.channel] = now
		for _, p := range came[at] {
			m.markArrived(ctx, p.key)
		}
		m.out.Say(at.network, at.channel, arrivalLine(came[at]))
	}
	m.amu.Lock()
	for _, key := range m.arrivals { // came while we were looking
		if !slices.Contains(wait, key) {
			wait = append(wait, key)
		}
	}
	m.arrivals = wait
	m.amu.Unlock()
}

func arrivalLine(came []player) string {
	var names []string
	for _, p := range came[:min(len(came), arrivalNames)] {
		names = append(names, p.nick)
	}
	switch more := len(came) - len(names); {
	case more == 1:
		names = append(names, "1 other")
	case more > 1:
		names = append(names, fmt.Sprintf("%d others", more))
	}
	if len(names) == 1 {
		return fmt.Sprintf("🚪 %s enters the realm.", names[0])
	}
	last := len(names) - 1
	return fmt.Sprintf("🚪 %s and %s enter the realm.", strings.Join(names[:last], ", "), names[last])
}
