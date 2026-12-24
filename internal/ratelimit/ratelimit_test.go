package ratelimit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientIP(t *testing.T) {
	for name, tc := range map[string]struct {
		xff   []string
		trust bool
		want  string
	}{
		"the peer":                     {nil, false, "192.0.2.1"},
		"untrusted header":             {[]string{"6.6.6.6, 1.2.3.4"}, false, "192.0.2.1"},
		"the proxy's own entry":        {[]string{"6.6.6.6, 1.2.3.4"}, true, "1.2.3.4"},
		"a proxy that adds its own":    {[]string{"6.6.6.6", "1.2.3.4"}, true, "1.2.3.4"},
		"trusted, but nothing sent it": {nil, true, "192.0.2.1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, v := range tc.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := ClientIP(r, tc.trust); got != tc.want {
			t.Errorf("%s: %q; want %q", name, got, tc.want)
		}
	}
}

func TestLimitRefills(t *testing.T) {
	l, now := Limit{Max: 2}, time.Unix(1000, 0)
	for range 2 {
		if _, ok := l.Take(now); !ok {
			t.Fatal("refused inside the limit")
		}
	}
	if wait, ok := l.Take(now.Add(20 * time.Second)); ok || wait != 40*time.Second {
		t.Fatalf("over the limit: %v, %v; want a 40s wait", wait, ok)
	}
	if _, ok := l.Take(now.Add(time.Minute)); !ok {
		t.Fatal("still refused a minute on")
	}
}

func TestByAddressCountsEachOnItsOwn(t *testing.T) {
	l, now := ByAddress{Max: 1}, time.Unix(1000, 0)
	take := func(ip string) bool { _, ok := l.Take(ip, now); return ok }
	if !take("1.2.3.4") || take("1.2.3.4") {
		t.Fatal("want one call, then a refusal")
	}
	if !take("1.2.3.5") {
		t.Fatal("one address used up another's share")
	}
	if take("::ffff:1.2.3.4") {
		t.Fatal("the same IPv4 address in IPv6 clothes got a second share")
	}
	// One IPv6 customer gets a whole /64 to pick addresses from.
	if !take("2001:db8::1") || take("2001:db8::2") || !take("2001:db8:0:1::1") {
		t.Fatal("want IPv6 counted by /64")
	}
	if wait, ok := l.Take("1.2.3.4", now.Add(45*time.Second)); ok || wait != 15*time.Second {
		t.Fatalf("%v, %v; want a 15s wait", wait, ok)
	}
	if _, ok := l.Take("1.2.3.4", now.Add(time.Minute)); !ok {
		t.Fatal("still refused a minute on")
	}
}

func TestByAddressIsBounded(t *testing.T) {
	l, now := ByAddress{Max: 5}, time.Unix(1000, 0)
	for i := range maxAddresses + 1000 {
		l.Take(fmt.Sprintf("10.%d.%d.%d", i>>16, i>>8&255, i&255), now)
	}
	for i := range 1000 {
		l.Take(fmt.Sprintf("not an address %d", i), now)
	}
	if len(l.used) > maxAddresses+1 {
		t.Fatalf("remembers %d addresses; want %d at most", len(l.used), maxAddresses+1)
	}
	if _, ok := l.Take("10.0.0.0", now); !ok {
		t.Fatal("a crowd used up the share of an address that was here first")
	}
	l.Take("10.0.0.0", now.Add(time.Minute))
	if len(l.used) != 1 {
		t.Fatalf("remembers %d addresses a minute on; want 1", len(l.used))
	}
}
