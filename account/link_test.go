package account

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeHeroes is the server's view of heroes: key → world → level.
type fakeHeroes struct {
	levels  map[string]map[string]int64
	retired []string
	reading func()       // called on every read
	unread  error        // what reading says went wrong
	retire  func() error // called on every Retire
}

func (f *fakeHeroes) Heroes(_ context.Context, key string) (map[string]int64, error) {
	if f.reading != nil {
		f.reading()
	}
	return f.levels[key], f.unread
}

func (f *fakeHeroes) Retire(_ context.Context, key string) error {
	if f.retire != nil {
		if err := f.retire(); err != nil {
			return err
		}
	}
	f.retired = append(f.retired, key)
	return nil
}

func newPlatformMgr() (*Manager, *recorder, *fakeHeroes) {
	m, r := newMgr()
	m.SetNetworkType("twitch-main", "twitch")
	m.SetNetworkType("disc", "discord")
	m.SetNetworkType("yt", "youtube")
	m.SetNetworkType("kk", "kick")
	h := &fakeHeroes{levels: map[string]map[string]int64{}}
	m.SetHeroes(h)
	return m, r, h
}

func TestPlatformIdentityIgnoresAdapterName(t *testing.T) {
	m, _, _ := newPlatformMgr()
	m.SetNetworkType("twitch-alt", "twitch")
	a := m.Resolve("twitch-main", "1234", "Bob")
	b := m.Resolve("twitch-alt", "1234", "bobby")
	if a != "twitch|1234" || b != a {
		t.Fatalf("resolve = %q, %q; want twitch|1234 for both adapters", a, b)
	}
	// IRC-style networks keep their own name, lowercased.
	if got := m.Resolve("Libera", "", "Bob"); got != "libera|bob" {
		t.Fatalf("irc resolve = %q", got)
	}
	// IDs are case-sensitive on YouTube.
	if got := m.Resolve("yt", "UCabcDEF", "x"); got != "youtube|UCabcDEF" {
		t.Fatalf("youtube resolve = %q", got)
	}
	if got := PlatformIdentity("youtube", "UCabcDEF"); got != "youtube|UCabcDEF" {
		t.Fatalf("PlatformIdentity = %q", got)
	}
}

func TestSignInCreatesAccountKeyedByIdentity(t *testing.T) {
	m, _, _ := newPlatformMgr()
	ctx := context.Background()
	acct, err := m.SignIn(ctx, "twitch|1234", "Bob")
	if err != nil {
		t.Fatal(err)
	}
	// The account key is the identity, so the hero Bob grew in chat is his.
	if acct != "twitch|1234" {
		t.Fatalf("account = %q", acct)
	}
	if got := m.Resolve("twitch-main", "1234", "bob"); got != acct {
		t.Fatalf("chat resolves to %q; want %q", got, acct)
	}
	if got := m.Display(ctx, acct); got != "Bob" {
		t.Fatalf("display = %q", got)
	}
	again, _ := m.SignIn(ctx, "twitch|1234", "Bob2")
	if again != acct {
		t.Fatalf("second sign-in = %q", again)
	}
}

func TestSignInFindsPasswordAccount(t *testing.T) {
	m, _, _ := newPlatformMgr()
	m.Handle(dm("twitch-main", "1234", "bob", "!register bob hunter2"))
	acct, _ := m.SignIn(context.Background(), "twitch|1234", "Bob")
	if acct != "bob" {
		t.Fatalf("sign-in = %q; want the password account bob", acct)
	}
}

func TestLinkSecondPlatform(t *testing.T) {
	m, _, h := newPlatformMgr()
	ctx := context.Background()
	acct, _ := m.SignIn(ctx, "twitch|1234", "Bob")
	plan, err := m.PlanLink(ctx, acct, "discord|99")
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Retire) != 0 {
		t.Fatalf("nothing to retire, got %v", plan.Retire)
	}
	if err := m.Link(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if got := m.Resolve("disc", "99", "bobd"); got != acct {
		t.Fatalf("discord resolves to %q; want %q", got, acct)
	}
	if ids := m.Identities(ctx, acct); strings.Join(ids, ",") != "discord|99,twitch|1234" {
		t.Fatalf("identities = %v", ids)
	}
	if len(h.retired) != 0 {
		t.Fatalf("retired %v", h.retired)
	}
}

func TestLinkRefusedWhenIdentityBelongsToAnotherAccount(t *testing.T) {
	m, _, _ := newPlatformMgr()
	ctx := context.Background()
	other, _ := m.SignIn(ctx, "discord|99", "Eve")
	p, _ := m.PlanLink(ctx, other, "twitch|555")
	_ = m.Link(ctx, p) // Eve now has two identities
	mine, _ := m.SignIn(ctx, "twitch|1234", "Bob")
	if _, err := m.PlanLink(ctx, mine, "discord|99"); !errors.Is(err, ErrLinkedElsewhere) {
		t.Fatalf("err = %v; want ErrLinkedElsewhere", err)
	}
	// Password accounts aren't absorbed either.
	m.Handle(dm("disc", "77", "carol", "!register carol pw"))
	if _, err := m.PlanLink(ctx, mine, "discord|77"); !errors.Is(err, ErrLinkedElsewhere) {
		t.Fatalf("password account: err = %v; want ErrLinkedElsewhere", err)
	}
}

func TestLinkAlreadyLinked(t *testing.T) {
	m, _, _ := newPlatformMgr()
	ctx := context.Background()
	acct, _ := m.SignIn(ctx, "twitch|1234", "Bob")
	if _, err := m.PlanLink(ctx, acct, "twitch|1234"); !errors.Is(err, ErrAlreadyLinked) {
		t.Fatalf("err = %v; want ErrAlreadyLinked", err)
	}
}

func TestLinkMergeKeepsTheStrongerHero(t *testing.T) {
	m, _, h := newPlatformMgr()
	ctx := context.Background()
	// Signed in fresh on Discord (a level-2 hero), then links the Twitch
	// identity that's been playing for weeks (level 40) in chat.
	acct, _ := m.SignIn(ctx, "discord|99", "Bob")
	h.levels["discord|99"] = map[string]int64{"main": 2}
	h.levels["twitch|1234"] = map[string]int64{"main": 40, "side": 5}

	plan, err := m.PlanLink(ctx, acct, "twitch|1234")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Survivor != "twitch|1234" || plan.Loser != "discord|99" {
		t.Fatalf("survivor %q loser %q; want the level-40 side to survive", plan.Survivor, plan.Loser)
	}
	if plan.Retire["main"] != 2 || len(plan.Retire) != 1 {
		t.Fatalf("retire = %v; want main:2", plan.Retire)
	}
	if err := m.Link(ctx, plan); err != nil {
		t.Fatal(err)
	}
	for _, net := range [][2]string{{"disc", "99"}, {"twitch-main", "1234"}} {
		if got := m.Resolve(net[0], net[1], "x"); got != "twitch|1234" {
			t.Fatalf("%s resolves to %q", net[0], got)
		}
	}
	if strings.Join(h.retired, ",") != "discord|99" {
		t.Fatalf("retired = %v", h.retired)
	}
	// The old account key follows to the survivor, so a session on it carries on.
	if got := m.Current(ctx, "discord|99"); got != "twitch|1234" {
		t.Fatalf("Current(old) = %q", got)
	}
	if got := m.Display(ctx, "twitch|1234"); got != "Bob" {
		t.Fatalf("display = %q", got)
	}
}

func TestLinkPlanGoesStaleIfHeroesChange(t *testing.T) {
	m, _, h := newPlatformMgr()
	ctx := context.Background()
	acct, _ := m.SignIn(ctx, "twitch|1234", "Bob")
	h.levels["twitch|1234"] = map[string]int64{"main": 10}
	h.levels["discord|99"] = map[string]int64{"main": 3}
	plan, _ := m.PlanLink(ctx, acct, "discord|99")
	h.levels["discord|99"] = map[string]int64{"main": 30} // levelled while the confirm page sat open
	if err := m.Link(ctx, plan); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("err = %v; want ErrStalePlan", err)
	}
}

func TestLinkCodeFromIRC(t *testing.T) {
	m, r, _ := newPlatformMgr()
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	ctx := context.Background()
	acct, _ := m.SignIn(ctx, "twitch|1234", "Bob")
	code, exp, err := m.NewLinkCode(ctx, acct, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 8 || !exp.Equal(now.Add(linkCodeTTL)) {
		t.Fatalf("code %q expires %v", code, exp)
	}
	if !m.Handle(dm("libera", "", "bob", "!link "+code)) {
		t.Fatal("!link <code> should be consumed")
	}
	if !r.has("linked") {
		t.Fatalf("reply = %v", r.lines)
	}
	if got := m.Resolve("libera", "", "bob"); got != acct {
		t.Fatalf("irc resolves to %q", got)
	}
	// Single use.
	m.Handle(dm("oftc", "", "bob", "!link "+code))
	if m.Resolve("oftc", "", "bob") == acct || !strings.Contains(r.last(), "expired") {
		t.Fatalf("code reused; reply %q", r.last())
	}
}

func TestLinkCodeExpires(t *testing.T) {
	m, r, _ := newPlatformMgr()
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	acct, _ := m.SignIn(context.Background(), "twitch|1234", "Bob")
	code, _, _ := m.NewLinkCode(context.Background(), acct, "")
	now = now.Add(linkCodeTTL + time.Second)
	m.Handle(dm("libera", "", "bob", "!link "+code))
	if m.Resolve("libera", "", "bob") == acct || !strings.Contains(r.last(), "expired") {
		t.Fatalf("expired code linked; reply %q", r.last())
	}
}

func TestLinkCodeNeedsConfirmWhenAHeroWouldRetire(t *testing.T) {
	m, r, h := newPlatformMgr()
	ctx := context.Background()
	acct, _ := m.SignIn(ctx, "twitch|1234", "Bob")
	h.levels["twitch|1234"] = map[string]int64{"main": 20}
	h.levels["libera|bob"] = map[string]int64{"main": 4}
	code, _, _ := m.NewLinkCode(ctx, acct, "")
	m.Handle(dm("libera", "", "bob", "!link "+code))
	if m.Resolve("libera", "", "bob") == acct {
		t.Fatal("linked without confirm")
	}
	if !strings.Contains(r.last(), "confirm") || !strings.Contains(r.last(), "main") {
		t.Fatalf("reply %q should ask to confirm and name the world", r.last())
	}
	m.Handle(dm("libera", "", "bob", "!link "+code+" confirm"))
	if m.Resolve("libera", "", "bob") != acct {
		t.Fatalf("confirm didn't link; reply %q", r.last())
	}
	if strings.Join(h.retired, ",") != "libera|bob" {
		t.Fatalf("retired = %v", h.retired)
	}
}

func TestRegisterClosed(t *testing.T) {
	m, r, _ := newPlatformMgr()
	m.CloseRegistration("sign in on the web")
	m.Handle(dm("libera", "", "bob", "!register bob pw"))
	if !strings.Contains(r.last(), "sign in on the web") {
		t.Fatalf("reply %q", r.last())
	}
	if m.Resolve("libera", "", "bob") != "libera|bob" {
		t.Fatal("registered anyway")
	}
	// Existing password accounts still link.
	m2, r2, _ := newPlatformMgr()
	m2.Handle(dm("libera", "", "bob", "!register bob pw"))
	m2.CloseRegistration("closed")
	m2.Handle(dm("oftc", "", "bob", "!link bob pw"))
	if m2.Resolve("oftc", "", "bob") != "bob" {
		t.Fatalf("password link failed: %v", r2.lines)
	}
}
