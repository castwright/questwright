// Package ratelimit is how the HTTP APIs decide who's asking and how often
// they may: the client's address, and call limits in one-minute windows.
package ratelimit

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

const window = time.Minute

// ClientIP is the address r counts against. With trustForwarded it's the last
// X-Forwarded-For entry, the one our own proxy added: everything before it is
// the client's word. Without, or with no such header, it's the TCP peer.
func ClientIP(r *http.Request, trustForwarded bool) string {
	if trustForwarded {
		// Some proxies add a header of their own instead of extending the
		// client's, so the last header is the one to believe.
		if all := r.Header.Values("X-Forwarded-For"); len(all) > 0 && all[len(all)-1] != "" {
			parts := strings.Split(all[len(all)-1], ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// SetRetryAfter tells a refused client how long to wait, in whole seconds.
func SetRetryAfter(h http.Header, wait time.Duration) {
	h.Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
}

// Limit allows Max calls a minute, in fixed windows.
type Limit struct {
	Max int

	mu    sync.Mutex
	start time.Time
	n     int
}

// Take uses one call, or says how long until there's another.
func (l *Limit) Take(now time.Time) (wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if since := now.Sub(l.start); since >= window || since < 0 {
		l.start, l.n = now, 0
	}
	if l.n >= l.Max {
		return window - now.Sub(l.start), false
	}
	l.n++
	return 0, true
}

// maxAddresses is the most addresses ByAddress counts one by one in a window.
const maxAddresses = 20000

// ByAddress allows each address Max calls a minute. Every address shares the
// same window, so forgetting them all at its end is all the cleaning up there
// is. IPv6 counts by /64, the least one customer gets.
type ByAddress struct {
	Max int

	mu    sync.Mutex
	start time.Time
	used  map[netip.Prefix]int
}

// Take uses one of ip's calls, or says how long until it has another. Anything
// that isn't an address, and any address past the first maxAddresses in a
// window, shares one allowance.
func (l *ByAddress) Take(ip string, now time.Time) (wait time.Duration, ok bool) {
	who := bucket(ip)
	l.mu.Lock()
	defer l.mu.Unlock()
	if since := now.Sub(l.start); l.used == nil || since >= window || since < 0 {
		l.start, l.used = now, map[netip.Prefix]int{}
	}
	if _, known := l.used[who]; !known && len(l.used) >= maxAddresses {
		who = netip.Prefix{}
	}
	if l.used[who] >= l.Max {
		return window - now.Sub(l.start), false
	}
	l.used[who]++
	return 0, true
}

// bucket is what ip is counted as; the zero Prefix if it isn't an address.
func bucket(ip string) netip.Prefix {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		ap, err := netip.ParseAddrPort(ip) // some proxies send the port too
		if err != nil {
			return netip.Prefix{}
		}
		a = ap.Addr()
	}
	a = a.Unmap().WithZone("")
	bits := a.BitLen()
	if a.Is6() {
		bits = 64
	}
	p, _ := a.Prefix(bits)
	return p
}
