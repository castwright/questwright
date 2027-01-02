package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/presence"
	"github.com/castwright/questwright/store"
)

// theirs is a channel whose streamer has proved it's theirs.
func theirs(channel string) ChannelSpec {
	return ChannelSpec{Network: "tw", Channel: channel, ID: "id-" + channel, Title: channel}
}

func signIn(t *testing.T, n *network, ident string) string {
	t.Helper()
	acct, err := n.people.SignIn(t.Context(), ident, ident)
	must(t, err)
	return acct
}

// unlink is the !unlink command, as whoever this is.
func unlink(n *network, user string) {
	m := n.World("default").accounts
	m.Handle(chat.Message{Network: "tw", Nick: user, Account: "id-" + user, Channel: user, Private: true, Text: "!unlink"})
}

func link(t *testing.T, n *network, acct, ident string) account.LinkPlan {
	t.Helper()
	m := n.World("default").accounts
	p, err := m.PlanLink(t.Context(), acct, ident)
	must(t, err)
	must(t, m.Link(t.Context(), p))
	return p
}

// Two streamers share a world. Each one's token sees their own viewers, and
// their tips help nobody else's.
func TestStreamerTokensStayApart(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	ann, bob := signIn(t, n, "twitch|id-ann"), signIn(t, n, "twitch|id-bob")
	must(t, n.AddWorld(t.Context(), slow("shared", theirs("ann"), theirs("bob"))))
	goLive(n.Server, "ann", "bob")
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	for _, who := range []string{"ann", "bob"} {
		n.hub("tw").Deliver(line(who, who+"fan", "!rpg"))
	}
	ttl := func(who string) int64 {
		sheet, err := n.World("shared").Store.HGetAll(t.Context(), "rpg:p:twitch|id-"+who)
		must(t, err)
		return sheet["ttl"]
	}
	annToken, err := n.NewStreamToken(t.Context(), "shared", ann)
	must(t, err)
	bobToken, err := n.NewStreamToken(t.Context(), "shared", bob)
	must(t, err)

	code, body, heroes := getOverlay(t, web, "shared", annToken)
	if code != http.StatusOK || len(heroes) != 1 || heroes[0].Name != "annfan" || strings.Contains(body, "bob") {
		t.Fatalf("ann's overlay = %d %s; want just annfan", code, body)
	}
	if _, body, heroes = getOverlay(t, web, "shared", bobToken); len(heroes) != 1 || heroes[0].Name != "bobfan" {
		t.Fatalf("bob's overlay = %s; want just bobfan", body)
	}
	before := ttl("bobfan")
	for i := range 10 {
		if code, body := postTipAs(t, web, "shared", annToken, "t"+string(rune('a'+i))); code != 200 || !strings.Contains(body, `"accepted":true`) {
			t.Fatalf("ann's tip = %d %s", code, body)
		}
	}
	if ttl("bobfan") != before {
		t.Error("a tip to ann helped bob's viewer")
	}
	if n.tw.saidTo("bob") != "" && strings.Contains(n.tw.saidTo("bob"), "tip") {
		t.Error("bob's chat heard about ann's tip")
	}
	// The same tip ID from two streamers is two tips.
	if _, body := postTipAs(t, web, "shared", bobToken, "ta"); !strings.Contains(body, `"accepted":true`) {
		t.Errorf("bob's tip = %s; ann had used that id", body)
	}

	// A new token ends the old one, and it's never kept as it is.
	again, err := n.NewStreamToken(t.Context(), "shared", ann)
	must(t, err)
	if code, _, _ := getOverlay(t, web, "shared", annToken); code != http.StatusUnauthorized {
		t.Errorf("the replaced token = %d; want 401", code)
	}
	if code, _, _ := getOverlay(t, web, "shared", again); code != http.StatusOK {
		t.Errorf("the new token = %d", code)
	}
	blob, _ := n.base.GetStr(t.Context(), worldsKey)
	if strings.Contains(blob, again) || strings.Contains(blob, bobToken) {
		t.Error("a token is in the store as it is")
	}
	for _, bad := range []string{"", "nope", hashToken(again)} {
		if code, _, _ := getOverlay(t, web, "shared", bad); code != http.StatusUnauthorized {
			t.Errorf("token %q = %d; want 401", bad, code)
		}
	}
	must(t, n.Unbind(t.Context(), "shared", "tw", "ann"))
	if code, _, _ := getOverlay(t, web, "shared", again); code != http.StatusUnauthorized {
		t.Errorf("a token with no channel left = %d; want 401", code)
	}
}

// An overlay in a shared world must not say that a viewer is also on a platform
// only another streamer there uses.
func TestStreamerTokenHidesOtherPlatforms(t *testing.T) {
	cfg := networkConfig()
	cfg.Adapters = append(cfg.Adapters, AdapterConfig{Name: "yt", Type: "youtube"})
	st := store.NewMem()
	types := fakeTypes(map[string]*fakeAdapter{"net": newFake(), "tw": newFake(), "yt": newFake()})
	types["twitch"], types["youtube"] = types["fake"], types["fake"]
	s, err := newServer(cfg, types, quietLog(), st)
	must(t, err)
	defer s.Close()
	n := &network{Server: s}
	ann := signIn(t, n, "twitch|id-ann")
	yt := ChannelSpec{Network: "yt", Channel: "UCaaaaaaaaaaaaaaaaaaaaaa", ID: "UCaaaaaaaaaaaaaaaaaaaaaa"}
	must(t, n.AddWorld(t.Context(), slow("shared", theirs("ann"), yt)))
	goLive(s, "ann")
	link(t, n, "twitch|id-fan", "youtube|UCfan")
	n.hub("tw").Deliver(line("ann", "fan", "!rpg"))
	token, err := n.NewStreamToken(t.Context(), "shared", ann)
	must(t, err)
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	if _, body, heroes := getOverlay(t, web, "shared", token); len(heroes) != 1 || strings.Contains(body, "UCfan") {
		t.Fatalf("ann's overlay = %s; want fan, without their YouTube", body)
	}
}

func postTipAs(t *testing.T, web *httptest.Server, world, token, id string) (int, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"id": id, "at": time.Now(), "cents": 500})
	req, _ := http.NewRequest(http.MethodPost, web.URL+"/w/"+world+"/api/tips", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

// A channel goes wherever its platform identity goes: along with a merge, and
// away with an unlink. A token made then reaches only what's left.
func TestOwnershipFollowsTheIdentity(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	ctx := t.Context()
	signIn(t, n, "twitch|id-ann")
	must(t, n.AddWorld(ctx, slow("shared", theirs("ann"), theirs("ann2"))))
	own := slow("own", theirs("ann3"))
	own.Founder = "twitch|id-ann3"
	must(t, n.AddWorld(ctx, own))
	goLive(n.Server, "ann", "ann2", "ann3")
	if got := holder(t, n, "twitch|id-ann2"); got != "" {
		t.Fatalf("holder of an identity nobody signed in with = %q", got)
	}

	// Merged into an account with another key.
	other := signIn(t, n, "youtube|UCann")
	must(t, n.World("default").Store.HSet(ctx, "rpg:p:"+other, "level", 9)) // the stronger side survives
	if p := link(t, n, other, "twitch|id-ann"); p.Survivor != other {
		t.Fatalf("survivor = %s", p.Survivor)
	}
	link(t, n, other, "twitch|id-ann2")
	if got := holder(t, n, "twitch|id-ann"); got != other {
		t.Fatalf("after a merge, ann's channel belongs to %q; want %q", got, other)
	}
	for _, ch := range []string{"ann", "ann2"} {
		if c, _ := n.Channel("tw", ch); c.Owner != other {
			t.Errorf("%s's owner = %q; want %q", ch, c.Owner, other)
		}
		n.hub("tw").Deliver(line(ch, ch+"fan", "!rpg"))
	}
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	token, err := n.NewStreamToken(ctx, "shared", other)
	must(t, err)
	if _, body, heroes := getOverlay(t, web, "shared", token); len(heroes) != 2 {
		t.Fatalf("overlay = %s; want both channels' viewers", body)
	}

	// Unlinked: nobody on the old account keeps it.
	unlink(n, "ann")
	if got := holder(t, n, "twitch|id-ann"); got == other {
		t.Fatal("the old account still holds an identity that left it")
	}
	if c, _ := n.Channel("tw", "ann"); c.Owner == other {
		t.Error("the game still counts the channel as the old account's stream")
	}
	if code, _, _ := getOverlay(t, web, "shared", token); code != http.StatusUnauthorized {
		t.Errorf("the token ann could have copied = %d; want 401", code)
	}
	token, err = n.NewStreamToken(ctx, "shared", other)
	must(t, err)
	if _, body, heroes := getOverlay(t, web, "shared", token); len(heroes) != 1 || heroes[0].Name != "ann2fan" {
		t.Errorf("overlay after ann's identity left = %s; want just ann2fan", body)
	}
	sheet := func() int64 {
		s, _ := n.World("shared").Store.HGetAll(ctx, "rpg:p:twitch|id-annfan")
		return s["ttl"]
	}
	before := sheet()
	for i := range 10 {
		postTipAs(t, web, "shared", token, string(rune('a'+i)))
	}
	if sheet() != before {
		t.Error("a tip still reached a viewer of the channel that left")
	}
}

// An account keyed by an identity doesn't hold it once it's unlinked.
func TestUnlinkedFromTheAccountNamedAfterIt(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	acct := signIn(t, n, "twitch|id-ann")
	link(t, n, acct, "youtube|UCann")
	if holder(t, n, "twitch|id-ann") != acct {
		t.Fatal("not the holder to begin with")
	}
	unlink(n, "ann")
	if got := holder(t, n, "twitch|id-ann"); got == acct {
		t.Errorf("the account it left still holds it: %q", got)
	}
	if got := holder(t, n, "youtube|UCann"); got != acct {
		t.Errorf("the identity that stayed is held by %q", got)
	}
}

func TestMoveChannel(t *testing.T) {
	st := &brokenStore{Store: store.NewMem()}
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	defer n.Close()
	ctx := t.Context()
	must(t, n.AddWorld(ctx, slow("a", theirs("ann"), theirs("bob"))))
	must(t, n.AddWorld(ctx, slow("b")))
	n.hub("tw").Deliver(line("ann", "v", "!rpg"))
	old := n.hub("tw").Presence("ann")

	st.noWrite.Store(true)
	if err := n.MoveChannel(ctx, "b", theirs("ann")); err == nil {
		t.Fatal("a move that wasn't saved went ahead")
	}
	st.noWrite.Store(false)
	if c, _ := n.Channel("tw", "ann"); c.World != "a" {
		t.Fatalf("after a failed move ann is in %q", c.World)
	}
	renamed := theirs("ann")
	renamed.Channel = "ann_new"
	must(t, n.MoveChannel(ctx, "b", renamed, theirs("ann")))
	if _, ok := n.Channel("tw", "ann"); ok {
		t.Error("the old name is still bound")
	}
	if c, _ := n.Channel("tw", "ann_new"); c.World != "b" || c.ID != "id-ann" {
		t.Errorf("the new name = %+v", c)
	}
	if n.World("a").Game.IsOnline("twitch|id-v") {
		t.Error("ann's viewer is still online in the world she left")
	}
	old.Present("", "v", "id-v", "ann")
	if n.World("a").Game.IsOnline("twitch|id-v") {
		t.Error("the old channel's sink still works")
	}
	if c, _ := n.Channel("tw", "bob"); c.World != "a" {
		t.Error("bob moved too")
	}
	if err := n.MoveChannel(ctx, "b", ChannelSpec{Network: "net", Channel: "#home"}); !errors.Is(err, ErrConfigWorld) {
		t.Errorf("moving the config's channel = %v", err)
	}
	if err := n.MoveChannel(ctx, "default", theirs("bob")); !errors.Is(err, ErrConfigWorld) {
		t.Errorf("moving into the config's world = %v", err)
	}
}

func TestSetWorldRules(t *testing.T) {
	st := store.NewMem()
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	ctx := t.Context()
	must(t, n.AddWorld(ctx, slow("a", theirs("ann"))))
	w := n.World("a")
	n.hub("tw").Deliver(line("ann", "chatty", "!rpg"))
	n.hub("tw").Deliver(line("ann", "tabbed", "!rpg"))
	if w.gate("twitch|id-tabbed") != "offline" {
		t.Fatal("live with nothing on air")
	}
	must(t, n.SetWorldRules(ctx, "a", true, false))
	if got := w.gate("twitch|id-tabbed"); got != "" {
		t.Fatalf("always live, but heartbeats don't count: %s", got)
	}
	w.Game.PresentHero("twitch|id-tabbed", "tw", "ann")
	nudges := n.tw.nudged()
	must(t, n.SetWorldRules(ctx, "a", true, true))
	if n.World("a") != w {
		t.Error("the world started over")
	}
	if w.Game.IsOnline("twitch|id-chatty") || !w.Game.IsOnline("twitch|id-tabbed") {
		t.Error("strict should send chat-only viewers offline and keep the ones with the game open")
	}
	if n.tw.nudged() == nudges {
		t.Error("the Twitch channel wasn't started over, so nobody knows who's in chat")
	}
	n.hub("tw").Deliver(line("ann", "chatty", "hello"))
	if w.Game.IsOnline("twitch|id-chatty") {
		t.Error("chat alone still counts")
	}
	signIn(t, n, "twitch|id-tabbed")
	if got := w.gate("twitch|id-tabbed"); got != "not_in_chat" {
		t.Errorf("gate = %q; want not_in_chat", got)
	}
	n.hub("tw").Presence("ann").Present("", "tabbed", "id-tabbed", "ann")
	if got := w.gate("twitch|id-tabbed"); got != "" {
		t.Errorf("gate for someone in chat = %q", got)
	}
	must(t, n.Unbind(ctx, "a", "tw", "ann")) // strict has nothing left to check
	if got := w.gate("twitch|id-tabbed"); got != "" {
		t.Errorf("gate with no Twitch channel = %q", got)
	}
	if err := n.SetWorldRules(ctx, "default", true, true); !errors.Is(err, ErrConfigWorld) {
		t.Errorf("changing the config's world = %v", err)
	}
	if err := n.SetWorldRules(ctx, "nope", true, true); !errors.Is(err, ErrNoWorld) {
		t.Errorf("changing nothing = %v", err)
	}
	must(t, n.Close())
	n, err = newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	defer n.Close()
	for _, wi := range n.Worlds() {
		if wi.ID == "a" && (!wi.AlwaysLive || !wi.Strict) {
			t.Errorf("after a restart = %+v", wi)
		}
	}
}

// A removed world's heroes only ever go back to whoever it was made for.
func TestPastWorldsHaveHeirs(t *testing.T) {
	ctx := t.Context()
	n := mustNetwork(t)
	defer n.Close()
	made := func(id, founder string) WorldSpec {
		spec := slow(id)
		spec.Founder = founder
		return spec
	}
	must(t, n.AddWorld(ctx, made("ann", "twitch|1")))
	must(t, n.RemoveWorld(ctx, "ann"))
	for _, founder := range []string{"twitch|2", ""} {
		if err := n.AddWorld(ctx, made("ann", founder)); !errors.Is(err, ErrWorldExists) {
			t.Errorf("ann's old world for %q = %v; want ErrWorldExists", founder, err)
		}
	}
	if id, err := n.PastWorld(ctx, "twitch|1"); err != nil || id != "ann" {
		t.Errorf("PastWorld = %q, %v", id, err)
	}
	must(t, n.AddWorld(ctx, made("ann", "twitch|1")))
	if id, _ := n.PastWorld(ctx, "twitch|1"); id != "" {
		t.Errorf("a running world is past: %q", id)
	}
	// Heroes from a world the config used to have.
	must(t, n.base.HSet(ctx, "w:old:rpg:p:x", "level", 3))
	_, err := n.base.ZIncr(ctx, "w:old:rpg:lvl", "x", 3)
	must(t, err)
	if err := n.AddWorld(ctx, made("old", "twitch|2")); !errors.Is(err, ErrWorldExists) {
		t.Errorf("a new world over someone's heroes = %v", err)
	}
}

// readOnly notices anything being written.
type readOnly struct {
	store.Store
	on     atomic.Bool
	writes atomic.Int32
}

func (r *readOnly) note() {
	if r.on.Load() {
		r.writes.Add(1)
	}
}

func (r *readOnly) SetStr(ctx context.Context, key, value string) error {
	r.note()
	return r.Store.SetStr(ctx, key, value)
}

func (r *readOnly) HSet(ctx context.Context, key, field string, value int64) error {
	r.note()
	return r.Store.HSet(ctx, key, field, value)
}

func (r *readOnly) Del(ctx context.Context, key string) error {
	r.note()
	return r.Store.Del(ctx, key)
}

// Looking up whose a channel is only looks, even for an identity that's been
// unlinked, one nobody's signed in with, and one from before accounts kept track
// of who left.
func TestLookingUpAnOwnerWritesNothing(t *testing.T) {
	st := &readOnly{Store: store.NewMem()}
	n, err := newNetwork(networkConfig(), quietLog(), st)
	must(t, err)
	defer n.Close()
	ctx := t.Context()
	acct := signIn(t, n, "twitch|id-ann")
	link(t, n, acct, "youtube|UCann")
	unlink(n, "ann")
	must(t, st.HSet(ctx, "acct:links:twitch|id-old", "twitch|id-old", 0))
	st.on.Store(true)
	for _, ident := range []string{"twitch|id-ann", "twitch|id-nobody", "twitch|id-old", "youtube|UCann"} {
		n.Holder(ctx, ident)
	}
	if got := st.writes.Load(); got != 0 {
		t.Errorf("%d writes", got)
	}
}

// An open game tab says nothing about whose viewer someone is, so it takes being
// in a streamer's chat to be on their overlay or get their tip.
func TestStreamerTokensDontGuessFromTabs(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	ctx := t.Context()
	ann, bob := signIn(t, n, "twitch|id-ann"), signIn(t, n, "twitch|id-bob")
	must(t, n.AddWorld(ctx, slow("shared", theirs("ann"), theirs("bob"))))
	goLive(n.Server, "ann", "bob")
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	annToken, err := n.NewStreamToken(ctx, "shared", ann)
	must(t, err)
	bobToken, err := n.NewStreamToken(ctx, "shared", bob)
	must(t, err)
	names := func(token string) string {
		t.Helper()
		_, _, heroes := getOverlay(t, web, "shared", token)
		var out []string
		for _, h := range heroes {
			out = append(out, h.Name)
		}
		return strings.Join(out, " ")
	}
	w := n.World("shared")
	fan := signIn(t, n, "twitch|id-bobfan")
	n.hub("tw").Deliver(line("bob", "bobfan", "!rpg"))
	beat := func() {
		t.Helper()
		if r := n.heartbeat.Beat(presence.Beat{World: "shared", Account: fan, Session: "s", Tab: "t"}); !r.Present {
			t.Fatalf("beat = %+v", r)
		}
	}
	beat()
	tip := func(id string) string { _, body := postTipAs(t, web, "shared", annToken, id); return body }
	if a, b := names(annToken), names(bobToken); a != "" || b != "bobfan" {
		t.Errorf("ann sees %q and bob sees %q; bobfan has only been in bob's chat", a, b)
	}
	if got := tip("1"); !strings.Contains(got, "no_effect") {
		t.Errorf("ann's tip with none of her viewers here = %s", got)
	}

	// Just the tab, and nobody knows whose chat they're in.
	w.Game.Absent("tw", "bobfan", "id-bobfan", presence.Timeout)
	if a, b := names(annToken), names(bobToken); a != "" || b != "" {
		t.Errorf("with only a tab, ann sees %q and bob sees %q", a, b)
	}

	// In a strict world chat puts nobody online, so there the chatters list says.
	must(t, n.SetWorldRules(ctx, "shared", false, true))
	n.hub("tw").Presence("ann").Present("", "bobfan", "id-bobfan", "ann")
	beat()
	if a, b := names(annToken), names(bobToken); a != "bobfan" || b != "" {
		t.Errorf("in ann's chat with the tab open, ann sees %q and bob sees %q", a, b)
	}
	if got := tip("2"); !strings.Contains(got, `"accepted":true`) {
		t.Errorf("ann's tip with her viewer here = %s", got)
	}

	// Who was in chat the last time strict was on is no guide to who's there now.
	must(t, n.SetWorldRules(ctx, "shared", false, false))
	must(t, n.SetWorldRules(ctx, "shared", false, true))
	if a := names(annToken); a != "" {
		t.Errorf("strict off and on again, ann still sees %q", a)
	}
	if got := w.gate(fan); got != "not_in_chat" {
		t.Errorf("and their gate = %q", got)
	}
}

// Someone in two chats is on both overlays, whichever list was read last.
func TestViewerInTwoChatsIsOnBothOverlays(t *testing.T) {
	n := mustNetwork(t)
	defer n.Close()
	ctx := t.Context()
	ann, bob := signIn(t, n, "twitch|id-ann"), signIn(t, n, "twitch|id-bob")
	must(t, n.AddWorld(ctx, slow("shared", theirs("ann"), theirs("bob"))))
	goLive(n.Server, "ann", "bob")
	web := httptest.NewServer(n.Handler())
	defer web.Close()
	annToken, err := n.NewStreamToken(ctx, "shared", ann)
	must(t, err)
	bobToken, err := n.NewStreamToken(ctx, "shared", bob)
	must(t, err)
	see := func(when string, atAnn, atBob int) {
		t.Helper()
		_, _, a := getOverlay(t, web, "shared", annToken)
		_, _, b := getOverlay(t, web, "shared", bobToken)
		if len(a) != atAnn || len(b) != atBob {
			t.Errorf("%s: ann sees %d and bob sees %d; want %d and %d", when, len(a), len(b), atAnn, atBob)
		}
	}
	tw := n.hub("tw")
	tw.Deliver(line("ann", "fan", "!rpg"))
	see("chats at ann", 1, 0)
	list := func(c string) { tw.Presence(c).Present("", "fan", "id-fan", c) }
	list("ann")
	list("bob")
	see("bob's list was last", 1, 1)
	list("ann")
	see("ann's list was last", 1, 1)
	tw.Presence("ann").Absent("", "fan", "id-fan", presence.Part)
	see("left ann", 0, 1)
	tw.Presence("bob").Absent("", "fan", "id-fan", presence.Part)
	see("left bob", 0, 0)
}

func holder(t *testing.T, n *network, ident string) string {
	t.Helper()
	acct, err := n.Holder(t.Context(), ident)
	must(t, err)
	return acct
}
