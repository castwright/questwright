//go:build browser

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/presence"
)

// These drive the play client in a real headless Chrome, against the real
// server with fake adapters and a fake sign-in provider:
//
//	go test -tags browser -run TestBrowser ./internal/server
//
// Nothing waits out a real minute between heartbeats: skip moves the page's
// clock and the heartbeat's together. Find things by ID or visible text, not
// by layout.

const (
	pageWait = 20 * time.Second // how long a page gets to show something

	online  = "Online and gaining levels"
	resting = "The stream isn't live, so your hero is resting."

	// The longest name Twitch allows, in its widest letter.
	phoneViewer = "WWWWWWWWWWWWWWWWWWWWWWWWW"
)

// pageClock runs before the page's own scripts. __clock.skip(ms) moves
// Date.now and every pending setTimeout forward. __clock.armed() says whether
// heartbeat.js has its next beat scheduled: skipping while a beat is still in
// flight would leave the one after it a real minute away. __streaming says the
// live connection is open: scenes from before it are gone for good.
const pageClock = `(() => {
  const now = Date.now.bind(Date), set = window.setTimeout.bind(window), clear = window.clearTimeout.bind(window);
  const pending = new Map();
  let skew = 0, ids = 0;
  Date.now = () => now() + skew;
  window.setTimeout = (fn, ms = 0, ...args) => {
    const id = ++ids;
    const t = { due: Date.now() + ms, beat: new Error().stack.includes('/heartbeat.js') };
    t.run = () => { pending.delete(id); fn(...args); };
    t.real = set(t.run, ms);
    pending.set(id, t);
    return id;
  };
  window.clearTimeout = (id) => {
    const t = pending.get(id);
    if (t) { clear(t.real); pending.delete(id); }
  };
  window.EventSource = class extends EventSource {
    constructor(...args) { super(...args); this.addEventListener('open', () => { window.__streaming = true; }); }
  };
  window.__clock = {
    armed: () => [...pending.values()].some((t) => t.beat),
    skip(ms) {
      skew += ms;
      for (const t of pending.values()) {
        clear(t.real);
        t.real = set(t.run, Math.max(0, t.due - Date.now()));
      }
    },
  };
})()`

// playWorld is one server with one stream world and the viewer who'll sign in.
type playWorld struct {
	srv   *Server
	web   *httptest.Server
	tw    *hub
	skew  atomic.Int64 // how far the heartbeat's clock is ahead
	beats atomic.Int64 // beats that counted
}

// countingSink counts the beats that reach a world.
type countingSink struct {
	presence.Sink
	n *atomic.Int64
}

func (s countingSink) Present(network, nick, account, channel string) {
	s.Sink.Present(network, nick, account, channel)
	s.n.Add(1)
}

// signInAs is a Twitch stand-in that signs everyone in as name, no questions.
func signInAs(t *testing.T, name string) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		back := q.Get("redirect_uri") + "?" + url.Values{"code": {"x"}, "state": {q.Get("state")}}.Encode()
		http.Redirect(w, r, back, http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"at","token_type":"bearer","expires_in":3600}`)
	})
	mux.HandleFunc("GET /helix/users", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"data":[{"id":"1234","login":"bob","display_name":%q}]}`, name)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newPlayWorld(t *testing.T, viewer string, tweaks ...func(*Config)) *playWorld {
	t.Helper()
	idp := signInAs(t, viewer)
	srv, web, _ := loginServer(t, streamWorld, func(c *Config) {
		p := c.Login.Providers["twitch"]
		p.AuthURL, p.TokenURL, p.APIURL = idp.URL+"/authorize", idp.URL+"/token", idp.URL
		c.Login.Providers["twitch"] = p
		c.Worlds[0].Admins = []AdminConfig{{Network: "tw", Account: "777"}} // so How to play lists their commands
		for _, tweak := range tweaks {
			tweak(c)
		}
	})
	pw := &playWorld{srv: srv, web: web, tw: twitchHub(srv)}
	// The server's heartbeat again, on a clock the test can move. In place,
	// because the live API already holds the pointer.
	*srv.heartbeat = *presence.NewHeartbeat(func() time.Time { return time.Now().Add(time.Duration(pw.skew.Load())) })
	w := srv.World("default")
	srv.heartbeat.AddWorld(w.ID, countingSink{tabSink{w}, &pw.beats}, w.gate)
	startServer(t, srv)
	return pw
}

func (p *playWorld) live(on bool) { p.tw.Live("somestreamer", on) }

func (p *playWorld) heroOnline() bool { return p.srv.World("default").Game.IsOnline(twitchBob) }

// skip moves only the heartbeat's clock, and takes silent tabs offline.
func (p *playWorld) skip(d time.Duration) {
	p.skew.Add(int64(d))
	p.srv.heartbeat.Sweep()
}

// tab is one open tab. Its test fails if the page logs an error.
type tab struct {
	t   *testing.T
	pw  *playWorld
	ctx context.Context

	close func()

	mu   sync.Mutex
	errs []string
}

// openTab opens the world in a new tab. With a tab's context for parent, the
// new one shares its cookies.
func openTab(parent context.Context, t *testing.T, pw *playWorld, opts ...chromedp.ContextOption) *tab {
	t.Helper()
	ctx, cancel := chromedp.NewContext(parent, opts...)
	b := &tab{t: t, pw: pw, ctx: ctx, close: cancel}
	t.Cleanup(cancel)
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("open a tab: %v", err)
	}
	if err := chromedp.Listen(ctx, b.listen); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.noErrors) // before the tab closes
	if _, err := chromedp.Call(ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: pageClock}); err != nil {
		t.Fatal(err)
	}
	b.load("")
	return b
}

// load opens the world from scratch, at a page's address if hash names one.
// Going there from about:blank makes it a real load: from the world itself, a
// new hash wouldn't be one.
func (b *tab) load(hash string) {
	b.t.Helper()
	if err := chromedp.Do(b.ctx, chromedp.Navigate("about:blank"), chromedp.Navigate(b.pw.web.URL+"/w/default/"+hash)); err != nil {
		b.t.Fatalf("open the world at %q: %v", hash, err)
	}
}

func (b *tab) listen(ev any) {
	var msg string
	switch e := ev.(type) {
	case *runtime.EventExceptionThrown:
		msg = "uncaught: " + e.ExceptionDetails.Text
		if x := e.ExceptionDetails.Exception; x != nil {
			msg += " " + x.Description
		}
	case *runtime.EventConsoleAPICalled:
		if e.Type != "error" && e.Type != "assert" {
			return
		}
		msg = "console." + string(e.Type) + ":"
		for _, a := range e.Args {
			msg += " " + string(a.Value) + a.Description
		}
	case *log.EventEntryAdded:
		if e.Entry.Level != "error" || strings.HasSuffix(e.Entry.URL, "/favicon.ico") { // Chrome asks for one, and there isn't one
			return
		}
		msg = e.Entry.Text + " " + e.Entry.URL
	default:
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.errs = append(b.errs, msg)
}

func (b *tab) noErrors() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, e := range b.errs {
		b.t.Errorf("the page logged an error: %s", e)
	}
}

func eval[T any](b *tab, js string) (T, error) {
	ctx, cancel := context.WithTimeout(b.ctx, pageWait)
	defer cancel()
	return chromedp.Run(ctx, chromedp.Evaluate[T](js))
}

func (b *tab) must(js string) string {
	b.t.Helper()
	s, err := eval[string](b, js)
	if err != nil {
		b.t.Fatalf("%s: %v", js, err)
	}
	return s
}

// until waits for a JavaScript condition. An error counts as "not yet": the
// page may be between two documents.
func (b *tab) until(what, js string) {
	b.t.Helper()
	deadline := time.Now().Add(pageWait)
	for {
		ok, err := eval[bool](b, js)
		if ok {
			return
		}
		if time.Now().After(deadline) {
			seen, _ := eval[string](b, `location.href + "\n" + document.body.innerText`)
			b.t.Fatalf("timed out waiting for %s (last error: %v). The page:\n%s", what, err, seen)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// visibleText is JavaScript for what a viewer can read in the element with id.
func visibleText(id string) string {
	return fmt.Sprintf(`((e) => e?.checkVisibility() ? e.innerText : '')(document.getElementById(%q))`, id)
}

// sees waits for text to show in the element with id.
func (b *tab) sees(id, text string) {
	b.t.Helper()
	b.until(fmt.Sprintf("%q in #%s", text, id), fmt.Sprintf(`%s.includes(%q)`, visibleText(id), text))
}

// click waits for a visible, enabled button or link with exactly this text in
// the element with id, and clicks it.
func (b *tab) click(id, text string) {
	b.t.Helper()
	b.until(fmt.Sprintf("a %q button in #%s", text, id), fmt.Sprintf(`(() => {
		const e = [...document.getElementById(%q).querySelectorAll('button, a')]
			.find((e) => e.innerText.trim() === %q && e.checkVisibility() && !e.disabled);
		e?.click();
		return !!e;
	})()`, id, text))
}

// pageClosed waits for the footer page to close and leave the address.
func (b *tab) pageClosed(how string) {
	b.t.Helper()
	b.until("the page to close with "+how, `!document.getElementById('page').open && !location.href.includes('#')`)
}

func (b *tab) realmTab(name string) {
	b.t.Helper()
	b.until("the "+name+" tab", fmt.Sprintf(`(() => {
		document.getElementById('tab-%[1]s').click();
		return document.getElementById('panel-%[1]s').checkVisibility();
	})()`, name))
}

// skip moves the page and the server on together, once the next beat is due to
// be sent, so a skip of a minute sends exactly one.
func (b *tab) skip(d time.Duration) {
	b.t.Helper()
	b.until("the next heartbeat to be scheduled", `__clock.armed()`)
	b.pw.skip(d)
	b.must(fmt.Sprintf(`(__clock.skip(%d), '')`, d.Milliseconds()))
}

// beat skips to the next heartbeat and waits until it has counted.
func (b *tab) beat() {
	b.t.Helper()
	before := b.pw.beats.Load()
	b.skip(presence.BeatEvery)
	b.eventually("the heartbeat to count", func() bool { return b.pw.beats.Load() > before })
}

func (b *tab) eventually(what string, cond func() bool) {
	b.t.Helper()
	for deadline := time.Now().Add(pageWait); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			b.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (b *tab) signIn(viewer string) {
	b.t.Helper()
	b.click("hero", "Sign in with Twitch")
	b.sees("session", viewer)
	b.sees("hero", "You have no hero here yet")
}

func (b *tab) makeHero(viewer string) {
	b.t.Helper()
	b.signIn(viewer)
	b.click("hero", "Make my hero")
	b.sees("hero", viewer)
	b.sees("hero", "Level 0")
}

// startChrome starts a Chrome with a throwaway profile. A busy CI machine can take
// longer to start one than chromedp waits, so it gets a second try.
func startChrome(t *testing.T) context.Context {
	t.Helper()
	var err error
	for range 2 {
		chrome, stop := chromedp.NewContext(context.Background())
		if err = chromedp.Do(chrome); err == nil {
			t.Cleanup(stop)
			return chrome
		}
		stop()
		t.Logf("start Chrome: %v", err)
	}
	t.Fatalf("start Chrome (these tests need Chrome or Chromium installed): %v", err)
	return nil
}

func TestBrowser(t *testing.T) {
	cases := []struct {
		name, viewer string
		run          func(*testing.T, *playWorld, *tab)
	}{
		{"signed out", "Bob", browserSignedOut},
		{"heartbeat keeps a new hero online", "Bob", browserHeartbeat},
		{"stream ends and comes back", "Bob", browserStreamReturns},
		{"second tab takes over", "Bob", browserTwoTabs},
		{"opens while the game is away", "Bob", browserOpensLate},
		{"fits a phone", phoneViewer, browserPhone},
		{"hostile names are text", "<b>x</b>", browserHostileNames},
		{"footer links open their pages", "Bob", browserPages},
		{"pages open from the address", "Bob", browserPageAddresses},
		{"the Hall of Fame opens hero sheets", "Bob", browserHallHero},
		{"pages fit a phone", phoneViewer, browserPagesPhone},
		{"the map fits a phone", phoneViewer, browserMap},
		{"heroes walk where the game says", "Bob", browserWalk},
		{"the sea has things in it", "Bob", browserSea},
		{"it snows in midwinter", "Bob", browserSnow},
		{"an early answer keeps quiet", "Bob", browserEarlyAnswer},
		{"fights are acted out", "Bob", browserFights},
		{"a replay adds up", "Bob", browserReplay},
		{"towns have scenes", "Bob", browserScenes},
		{"world events show on the map", "", browserOmens},
		{"duels are acted out", "Bob", browserDuel},
		{"a delve stays underground", "Bob", browserDelve},
		{"captions fit a phone", "Bob", browserCaptions},
		{"raids are acted out", "Bob", browserRaid},
		{"heroes have their own looks", "Bob", browserLooks},
		{"heroes ride what they own", "Bob", browserMounts},
		{"you can pick your look", phoneViewer, browserMirror},
		{"towns have buttons", phoneViewer, browserTown},
		{"your hero is yours to shape", phoneViewer, browserOwn},
		{"you can deal with others", phoneViewer, browserDealings},
		{"guilds work from the page", phoneViewer, browserGuild},
		{"parties hunt from the page", phoneViewer, browserParty},
		{"a wiped hero is gone", "Bob", browserWiped},
		{"offline during a fight stays offline", "Bob", browserOfflineMidFight},
		{"a dead connection is noticed", "Bob", browserSilence},
		{"leaving and coming back works", "Bob", browserComesBack},
		{"a slow snapshot undoes nothing", "Bob", browserSlowSnapshot},
		{"old news goes under new", "Bob", browserOldNews},
		{"your feed is yours in a crowd", "Bob", browserYourFeed},
		{"a second try clears the notice", "Bob", browserSecondTry},
		{"the raid button goes with the boss", "Bob", browserBossGone},
		{"the clock starts again after a break", "Bob", browserClockAfterBreak},
	}
	// Built here because loginServer sets environment variables, which a
	// parallel test can't.
	worlds := make([]*playWorld, len(cases))
	for i, c := range cases {
		worlds[i] = newPlayWorld(t, c.viewer)
	}

	// One Chrome; every case gets its own cookies.
	chrome := startChrome(t)
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.run(t, worlds[i], openTab(chrome, t, worlds[i], chromedp.WithNewBrowserContext()))
		})
	}
}

// With nobody to use them, How to play doesn't list the admin commands.
func TestBrowserHelpWithoutAdmins(t *testing.T) {
	pw := newPlayWorld(t, "Bob", func(c *Config) { c.Worlds[0].Admins = nil })
	chrome := startChrome(t)
	b := openTab(chrome, t, pw)
	b.click("more", "How to play")
	b.sees("page-body", game.Affixes()[0].Cmd) // the last section before them
	if s := b.must(`document.getElementById('page-body').innerText`); strings.Contains(s, game.AdminHelp().Items[0].Cmd) || strings.Contains(s, "admins") {
		t.Errorf("How to play lists admin commands in a world without admins:\n%s", s)
	}
}

func browserSignedOut(_ *testing.T, pw *playWorld, b *tab) {
	b.sees("hero", "Sign in to play")
	b.sees("hero", "Sign in with Twitch")
	b.sees("presence", "0 heroes online")
	b.sees("stream", "Stream offline")
	if s := b.must(visibleText("session")); s != "" {
		b.t.Errorf("signed out, but the session corner says %q", s)
	}
	if n := pw.beats.Load(); n != 0 {
		b.t.Errorf("a signed-out tab sent %d heartbeats that counted", n)
	}
}

func browserHeartbeat(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.signIn("Bob")
	if _, ok := pw.srv.World("default").Game.HeroLevel(twitchBob); ok {
		t.Fatal("signing in made a hero by itself")
	}
	b.click("hero", "Make my hero")
	b.sees("hero", "Bob")
	b.sees("hero", "Level 0")
	b.sees("presence", online)
	b.sees("stream", "Live")

	// Longer than the server waits for a silent tab, so only beats explain it.
	for passed := time.Duration(0); passed <= presence.BeatWindow; passed += presence.BeatEvery {
		b.beat()
		if !pw.heroOnline() {
			t.Fatalf("offline %s in, with the tab open", passed+presence.BeatEvery)
		}
	}
	b.sees("presence", online)

	b.close()
	pw.skip(presence.BeatWindow)
	if pw.heroOnline() {
		t.Error("still online with the tab closed")
	}
}

// The viewer touches nothing after making their hero.
func browserStreamReturns(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)

	pw.live(false)
	b.skip(presence.BeatEvery)
	b.sees("stream", "Stream offline")
	for passed := presence.BeatEvery; passed < presence.BeatWindow; passed += presence.BeatEvery {
		b.skip(presence.BeatEvery)
	}
	b.sees("presence", resting)
	if pw.heroOnline() {
		t.Fatal("still online with the stream over")
	}

	pw.live(true)
	b.beat()
	b.sees("presence", online)
	b.sees("stream", "Live")
	if !pw.heroOnline() {
		t.Error("the page says online but the game doesn't")
	}
}

// A page opened while the game can't say who's signed in, or whose hero is whose,
// says so and tries again. It used to take you for signed out and stop there.
func browserOpensLate(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.makeHero("Bob")
	// Each try fails at the next of these. It's answered in the page, because
	// Chrome logs an error for a real 503.
	if _, err := chromedp.Call(b.ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: `(() => {
  const real = window.fetch.bind(window);
  window.__away = ['api/me', 'api/world', '/login/me']; // last asked first, or one try would meet two
  window.fetch = (url, opts) => {
    if (String(url) !== window.__away[0]) return real(url, opts);
    window.__away.shift();
    return Promise.resolve(new Response('{}', { status: 503 }));
  };
})()`}); err != nil {
		t.Fatal(err)
	}
	b.load("")
	before := pw.beats.Load()
	for left := 2; left >= 0; left-- {
		b.until("the next try to fail", fmt.Sprintf(`window.__away.length === %d`, left))
		b.sees("notice", "Can't reach the game. Trying again")
		if s := b.must(visibleText("hero")); strings.Contains(s, "Sign in") || strings.Contains(s, "no hero") {
			t.Errorf("with %d more to fail, the page says %q", left, s)
		}
		pw.skip(presence.BeatEvery) // beats have to be apart to count
		b.must(`(__clock.skip(60000), '')`)
	}
	b.sees("hero", "Level ")
	b.eventually("a heartbeat", func() bool { return pw.beats.Load() > before })
	b.until("the notice to go", `document.getElementById('notice').hidden`)
}

func browserTwoTabs(t *testing.T, pw *playWorld, first *tab) {
	const elsewhere = "Your hero is playing from another tab."
	pw.live(true)
	first.makeHero("Bob")
	first.sees("presence", online)

	second := openTab(first.ctx, t, pw)
	second.sees("presence", online)
	first.skip(presence.BeatEvery)
	first.sees("notice", elsewhere)
	if s := second.must(visibleText("notice")); s != "" {
		t.Errorf("the tab that took over says %q", s)
	}

	// Someone else turning up redraws the page. A keyboard user on the button
	// keeps their place.
	first.realmTab("boards")
	first.must(`(document.querySelector('#notice button').focus(), '')`)
	pw.aliceJoins()
	first.sees("panel-boards", "Alice")
	if s := first.must(`document.activeElement.innerText`); s != "Play in this tab" {
		t.Errorf("focus went from the button to %q", s)
	}

	before := pw.beats.Load()
	first.click("notice", "Play in this tab")
	first.eventually("the first tab's beat to count again", func() bool { return pw.beats.Load() > before })
	first.until("the notice to go", visibleText("notice")+` === ''`)
	second.skip(presence.BeatEvery)
	second.sees("notice", elsewhere)
	first.beat()
	if s := first.must(visibleText("notice")); s != "" {
		t.Errorf("the tab that took it back says %q", s)
	}
	if !pw.heroOnline() {
		t.Error("the hero went offline in the shuffle")
	}
}

// phone narrows the tab to a small phone's screen.
func (b *tab) phone() {
	b.t.Helper()
	if err := chromedp.Do(b.ctx, chromedp.EmulateViewport(375, 812)); err != nil {
		b.t.Fatal(err)
	}
	b.until("the narrow viewport", `innerWidth === 375`)
}

// fits fails the test if anything is wider than the phone. An open footer page
// is checked by itself: it scrolls on its own, so the document never gets wider.
func (b *tab) fits(when string) {
	b.t.Helper()
	wide := b.must(`[document.documentElement, ...document.querySelectorAll('#page[open], #page[open] .page-scroll')]
		.filter((box) => box.scrollWidth > box.clientWidth || box.getBoundingClientRect().right > 375)
		.map((box) => {
			const edge = Math.min(375, box.getBoundingClientRect().left + box.clientLeft + box.clientWidth);
			const name = (e) => e.tagName.toLowerCase() + (e.id && '#' + e.id) + (e.className && '.' + e.className);
			return name(box) + ' is ' + box.scrollWidth + 'px wide in ' + box.clientWidth + ', past the edge: ' +
				[...box.querySelectorAll('*')].filter((e) => e.getBoundingClientRect().right > edge).map(name).join(', ');
		}).join('\n')`)
	if wide != "" {
		b.t.Errorf("%s: scrolls sideways at 375px: %s", when, wide)
	}
}

func browserPhone(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	b.sees("hero", "Sign in to play")
	b.fits("signed out")
	pw.live(true)
	b.signIn(phoneViewer)
	b.fits("no hero yet")
	b.click("hero", "Make my hero")
	b.sees("hero", "Level 0")
	b.sees("presence", online)
	b.fits("hero sheet")
	b.realmTab("map")
	b.fits("map")
	b.realmTab("boards")
	b.sees("panel-boards", phoneViewer)
	b.fits("leaderboard")

	second := openTab(b.ctx, t, pw)
	second.sees("presence", online)
	b.skip(presence.BeatEvery)
	b.sees("notice", "Play in this tab")
	b.fits("playing in another tab")
}

func browserHostileNames(t *testing.T, pw *playWorld, b *tab) {
	const viewer, rival, raider = "<b>x</b>", "<b>rival</b>", "<b>raider</b>"
	pw.live(true)
	var h adapter.Hub = pw.tw
	h.Deliver(chat.Message{Channel: "somestreamer", Nick: rival, Account: "666", Text: "!rpg"})
	b.makeHero(viewer)
	b.sees("presence", online)
	h.StreamEvent(game.StreamEvent{Kind: game.Raid, Channel: "somestreamer", Actor: raider, Count: 10})

	b.sees("session", viewer)
	b.sees("feed", raider)
	b.realmTab("boards")
	b.sees("panel-boards", viewer)
	b.click("panel-boards", rival)
	b.sees("other", rival)
	noMarkup := func(where string) {
		t.Helper()
		if n := b.must(`String(document.querySelectorAll('b').length)`); n != "0" {
			t.Errorf("%s: %s names came out as markup:\n%s", where, n, b.must(`[...document.querySelectorAll('b')].map((e) => e.parentElement.outerHTML).join('\n')`))
		}
	}
	noMarkup("the world")
	// The raid's scene may still be playing, and that's labelled with the boss.
	b.until("the hero's name as typed on the scene", fmt.Sprintf(`document.getElementById('scene').getAttribute('aria-label').includes(%q)`, viewer))

	// Guild names, founders and raid foes only show up in the Hall of Fame.
	const guild, foe = "<b>guild</b>", "<b>foe</b>"
	pw.foundGuild(t, guild, "twitch|666", foe)
	b.click("other", "Close")
	b.click("more", "Hall of Fame")
	b.sees("page-body", viewer)
	b.sees("page-body", guild)
	b.sees("page-body", "Founded by "+rival)
	b.sees("page-body", "Raiding "+foe)
	noMarkup("the Hall of Fame")
}

// foundGuild writes a guild that's out raiding straight to the store: founding
// one takes gold, and the game picks the foe.
func (p *playWorld) foundGuild(t *testing.T, name, founder, foe string) {
	t.Helper()
	book, err := json.Marshal(map[string]any{"guilds": map[string]any{strings.ToLower(name): map[string]any{
		"name": name, "founder": founder, "members": []string{founder}, "vault": 1234567,
		"perks": map[string]int{"swiftness": 5, "fortune": 5, "might": 3},
		"raid":  map[string]any{"name": foe, "hp": 40, "maxhp": 100, "deadline": time.Now().Add(time.Hour).Unix()},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.srv.World("default").Store.SetStr(t.Context(), "rpg:guilds", string(book)); err != nil {
		t.Fatal(err)
	}
}

// slay records kills of every foe in the bestiary but the first, and returns
// the name of one that's been met.
func (p *playWorld) slay(t *testing.T, kills int64) string {
	t.Helper()
	st := p.srv.World("default").Store
	foes, err := game.ReadBestiary(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range foes[1:] {
		if err := st.HSet(t.Context(), "rpg:bt:realm", f.Name, kills); err != nil {
			t.Fatal(err)
		}
	}
	return foes[1].Name
}

// aliceJoins makes another viewer's hero.
func (p *playWorld) aliceJoins() {
	p.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "Alice", Account: "9", Text: "!rpg"})
}

func browserPages(t *testing.T, pw *playWorld, b *tab) {
	pw.aliceJoins()
	pw.foundGuild(t, "Night Watch", "twitch|9", "the Iron Sepulchre")
	met := pw.slay(t, 3)

	b.click("more", "How to play")
	b.sees("page-title", "How to play")
	b.sees("page-body", game.CommandHelp()[0].Items[0].Cmd)
	b.sees("page-body", game.Classes()[0].Blurb)
	b.sees("page-body", game.AdminHelp().Items[0].Cmd)
	b.click("page", "Close")
	b.pageClosed("Close")

	b.click("more", "Hall of Fame")
	b.sees("page-title", "Hall of Fame")
	for _, want := range []string{"Duel wins", "Alice", "Night Watch", "Founded by Alice", "swiftness 5", "Raiding the Iron Sepulchre, 40% left"} {
		b.sees("page-body", want)
	}
	b.click("page", "Close")
	b.pageClosed("Close")

	b.click("more", "Bestiary")
	b.sees("page-title", "Bestiary")
	b.sees("page-body", "foes met in this realm")
	b.sees("page-body", met)
	b.sees("page-body", "3 slain")
	if row := b.must(`[...document.querySelectorAll('#page-body .unmet')].map((e) => e.innerText.trim()).join('|')`); row != "Not met yet" {
		t.Errorf("the one foe nobody has met shows as %q", row)
	}

	// The links at the top of a page go straight to the others.
	b.click("page", "How to play")
	b.sees("page-title", "How to play")
	b.sees("page-body", game.Classes()[0].Blurb)
	if s := b.must(`[...document.querySelectorAll('#page nav [aria-current]')].map((a) => a.innerText).join()`); s != "How to play" {
		t.Errorf("the page links mark %q as the current page", s)
	}
}

func browserPageAddresses(_ *testing.T, pw *playWorld, b *tab) {
	pw.aliceJoins()
	for _, p := range []struct{ hash, title, shows string }{
		{"#help", "How to play", game.Classes()[0].Blurb},
		{"#hall", "Hall of Fame", "Alice"},
		{"#bestiary", "Bestiary", "Not met yet"},
	} {
		b.load(p.hash)
		b.sees("page-title", p.title)
		b.sees("page-body", p.shows)
		b.click("page", "Close")
		b.pageClosed("Close")

		b.click("more", p.title)
		b.sees("page-body", p.shows)
		b.until("the address to say "+p.hash, fmt.Sprintf(`location.hash === %q`, p.hash))
		b.must(`(history.back(), '')`)
		b.pageClosed("the back button")
	}
}

func browserHallHero(t *testing.T, pw *playWorld, b *tab) {
	pw.aliceJoins()
	b.click("more", "Hall of Fame")
	b.click("page-body", "Alice")
	b.sees("other", "Alice")
	b.sees("other", "Level 0")
	b.scenery()
	b.click("other", "Close")
	b.click("page-body", "Alice")
	b.until("the sheet again", `document.getElementById('other').open`) // shut, it still has the last portrait in it
	b.until("their portrait", fmt.Sprintf(portrait, "other"))
	if s := b.must(`(() => {
		const r = document.querySelector('#other .close').getBoundingClientRect();
		return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)?.closest('dialog')?.id ?? 'nothing';
	})()`); s != "other" {
		t.Errorf("the hero sheet is under %s", s)
	}
	b.click("other", "Close")
	b.until("the sheet to close", `!document.getElementById('other').open`)
	b.sees("page-body", "Alice") // back where they were
}

func browserPagesPhone(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: phoneViewer, Account: "1234", Text: "!rpg"})
	st := pw.srv.World("default").Store
	for _, field := range []string{"gold", "kills", "duelw", "reb"} { // a row on every board
		if err := st.HSet(t.Context(), "rpg:p:"+twitchBob, field, 1234567); err != nil {
			t.Fatal(err)
		}
	}
	guild := phoneViewer[:24] // the longest a guild can be called
	pw.foundGuild(t, guild, twitchBob, "Ymirrath, the Frost Colossus")
	met := pw.slay(t, 1234567)
	for _, p := range []struct{ title, shows string }{
		{"How to play", game.Classes()[0].Blurb},
		{"Hall of Fame", "Founded by " + phoneViewer},
		{"Bestiary", met},
	} {
		b.click("more", p.title)
		b.sees("page-title", p.title)
		b.sees("page-body", p.shows)
		b.fits(p.title)
		b.click("page", "Close")
		b.pageClosed("Close")
	}
}

// scenery waits for the pictures: something drawn, and not one flat color.
func (b *tab) scenery() {
	b.t.Helper()
	b.until("a picture", `(() => {
		const c = document.getElementById('scene'), d = c.getContext('2d').getImageData(0, 0, c.width, c.height).data, seen = new Set();
		for (let i = 0; i < d.length; i += 404) seen.add(d[i] << 16 | d[i + 1] << 8 | d[i + 2]);
		return seen.size > 8;
	})()`)
}

// The map is there for anyone, and fits a phone with or without a hero on it.
func browserMap(_ *testing.T, pw *playWorld, b *tab) {
	b.phone()
	b.scenery()
	b.fits("the map, signed out")
	pw.live(true)
	b.signIn(phoneViewer)
	b.click("hero", "Make my hero")
	b.sees("presence", online)
	b.scenery()
	b.fits("the map, with a hero")
}

// A tick's moves walk heroes there over the tick. Someone who's suddenly far away
// didn't walk, and someone who asked for less motion doesn't see it.
func browserWalk(_ *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	const script = `(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js');
		const c = document.createElement('canvas');
		c.width = c.height = 200;
		document.body.append(c);
		const v = new TopDown(c, await loadSprites(), { towns: [{ name: 'Home', x: 250, y: 250, service: 'inn', terrain: 'plains' }], size: 500 });
		v.stop();
		v.set({ weather: 'clear', lead: null, party: [{ key: 'a', name: 'A', level: 2, x: 100, y: 100 }, { key: 'b', name: 'B', level: 9, x: 10, y: 10 }, { key: 'c', name: 'C', level: 1, x: 0, y: 0 }] });
		const at = () => { const p = v.people.get('a'); return v.where(p).map(Math.round).join() + p.dir; }, seen = [v.follow, v.people.size, at()];
		v.moves({ secs: 10, heroes: [{ key: 'a', x: 110, y: 100 }, { key: 'gone', x: 1, y: 1 }] });
		seen.push(at());
		v.step(5); seen.push(at());
		v.step(6); seen.push(at());
		v.moves({ secs: 10, heroes: [{ key: 'a', x: 300, y: 300 }] });
		seen.push(at());
		v.set({ weather: 'clear', lead: null, party: [{ key: 'a', name: 'A', level: 2, x: 300, y: 300 }] });
		seen.push(v.follow);
		// The camera goes with them: whoever you follow stays put on the screen.
		const spots = {}, figure = v.figure;
		v.figure = (n, x, y, ...rest) => { if (n.startsWith('walk/')) (spots[v.w] ||= new Set()).add(x + ',' + y); figure.call(v, n, x, y, ...rest); };
		for (const wide of [390, 392]) for (const [x, y] of [[304, 300], [300, 303], [297, 301]]) {
			c.style.cssText = ` + "`display:block;width:${wide}px;height:${wide}px`" + `;
			v.resize();
			v.moves({ secs: 5, heroes: [{ key: 'a', x, y }] });
			for (let i = 0; i < 300; i++) v.step(1 / 60);
		}
		seen.push(...Object.values(spots).map((s) => s.size));
		c.remove();
		window.walked = seen.join(' ');
	})().catch((e) => { window.walked = String(e); })`
	b.must(script + `, ''`)
	b.until("the walk", `!!window.walked`)
	const want = "b 2 100,100down 100,100right 105,100right 110,100right 300,300down a 1 1"
	if got := b.must(`window.walked`); got != want {
		b.t.Errorf("walked %q; want %q", got, want)
	}
}

// Midwinter puts snow on the ground and takes the flowers in, and it all goes
// back afterwards.
func browserSnow(_ *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js');
		const { map } = await (await fetch('api/world')).json(), c = document.createElement('canvas');
		c.style.cssText = 'width:600px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, await loadSprites(), map), town = map.towns.find((t) => t.terrain === 'plains');
		v.stop();
		v.resize();
		const look = (winter) => {
			v.set({ weather: winter ? 'snow' : 'clear', winter, lead: { key: 'a', name: 'A', class: 'bard', online: true, hp: 5, x: town.x + 9, y: town.y + 9 }, party: [] });
			v.step(0.1);
			let white = 0, all = 0, flowers = 0;
			for (let y = town.y - 24; y < town.y + 24; y += 8) for (let x = town.x - 24; x < town.x + 24; x += 8) {
				const k = v.land.chunk(x >> 3, y >> 3), d = k.getContext('2d').getImageData(0, 0, k.width, k.height).data;
				for (let i = 0; i < d.length; i += 4) { all++; if (d[i] > 190 && d[i + 2] > 225) white++; }
			}
			for (let y = town.y - 40; y < town.y + 40; y++) for (let x = town.x - 40; x < town.x + 40; x++) if (v.land.prop(x, y) === 'prop/flower') flowers++;
			return [white / all > 0.4, flowers > 0].join();
		};
		window.snowed = [look(false), look(true), look(false)].join(' ');
		c.remove();
	})().catch((e) => { window.snowed = String(e.stack || e); }), ''`)
	b.until("the snow", `!!window.snowed`)
	if got := b.must(`window.snowed`); got != "false,true true,false false,true" {
		b.t.Errorf("snow, flowers before, during and after: %v", got)
	}
}

// While a world event is on, the light on the map says so. The page reads which one
// from the snapshot, and it's gone when the event is.
func browserOmens(t *testing.T, pw *playWorld, b *tab) {
	event := func(kind string) {
		t.Helper()
		blob := ""
		if kind != "" {
			blob = fmt.Sprintf(`{"kind":%q,"name":"a Test","desc":"things happen","deadline":%d}`, kind, time.Now().Add(time.Hour).Unix())
		}
		if err := pw.srv.World("default").Store.SetStr(t.Context(), "rpg:wevent", blob); err != nil {
			t.Fatal(err)
		}
		b.load("")
		b.scenery()
	}
	// Averaged over the whole view, so where the camera is doesn't matter much.
	const light = `(() => {
		const c = document.getElementById('scene'), d = c.getContext('2d').getImageData(0, 0, c.width, c.height).data, sum = [0, 0, 0];
		for (let i = 0; i < d.length; i += 4) for (let k = 0; k < 3; k++) sum[k] += d[i + k];
		return sum.map((n) => n / (d.length / 4));
	})()`
	b.scenery()
	b.must(`sessionStorage.plain = JSON.stringify(` + light + `), ''`)
	for kind, tint := range map[string]string{
		"bloodmoon": "now[1] < plain[1] * 0.6 && now[2] < plain[2] * 0.6 && now[0] > plain[0] * 0.7",
		"harvest":   "now[2] < plain[2] * 0.85 && now[0] > plain[0] * 0.9",
		"tempest":   "now[1] < plain[1] * 0.8 && now[2] > plain[2] * 0.8",
	} {
		event(kind)
		b.until("the light of "+kind, `(() => { const plain = JSON.parse(sessionStorage.plain), now = `+light+`; return `+tint+`; })()`)
	}
	event("some later one")
	b.until("a plain map for one we don't know", `(() => { const plain = JSON.parse(sessionStorage.plain), now = `+light+`; return now.every((n, i) => Math.abs(n - plain[i]) < 6); })()`)
	event("")
}

// There's something to see on open water, it's the same for everyone, and a hero
// out there has a boat. By the shore they wade.
func browserSea(_ *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { Terrain, DEEP } = await import('./static/terrain.js');
		const sprites = await loadSprites(), { map } = await (await fetch('api/world')).json(), land = new Terrain(sprites, map), again = new Terrain(sprites, map), bad = [], seen = new Set();
		let shore = null, open = null;
		for (let y = 300; y < 500; y++) for (let x = 0; x < 200; x++) {
			const c = land.cell(x, y), d = land.depth(x, y), wet = c.ground === 'water';
			if (wet !== d > 0) bad.push('depth ' + d + ' on ' + c.ground);
			if (wet && c.prop) seen.add(c.prop);
			if (c.reef) seen.add('reef');
			if (d === 1) shore ??= [x, y];
			if (d === DEEP && x > 20) open ??= [x, y]; // 0 is off the map
		}
		for (let y = 499; y >= 300; y -= 7) for (let x = 199; x >= 0; x -= 3) if (again.cell(x, y).ground !== land.cell(x, y).ground || again.cell(x, y).prop !== land.cell(x, y).prop) bad.push('changes with the way you came');
		for (const s of ['reef', 'prop/skerry', 'prop/wreck']) if (!seen.has(s)) bad.push('no ' + s);
		const c = document.createElement('canvas');
		c.style.cssText = 'width:600px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, sprites, map), drawn = [], figure = v.figure;
		v.stop();
		v.resize();
		v.figure = (name, ...rest) => { drawn.push(name); figure.call(v, name, ...rest); };
		for (const [where, at, rows] of [['by the shore', shore, false], ['out at sea', open, true]]) {
			v.set({ weather: 'clear', lead: { key: where, name: 'A', class: 'bard', online: true, hp: 5, x: at[0], y: at[1] }, party: [] });
			drawn.length = 0;
			v.step(0.1);
			if (drawn.some((n) => n.startsWith('boat/')) !== rows || !drawn.some((n) => n.startsWith('walk/bard/down/'))) bad.push(where + ': ' + drawn);
		}
		drawn.length = 0;
		for (let i = 0; i < 600; i++) v.step(0.1);
		for (const n of ['sea/fish', 'sea/gull']) if (!drawn.includes(n)) bad.push('a minute at sea and no ' + n);
		c.remove();
		window.sailed = [...new Set(bad)].join('; ') || 'fine';
	})().catch((e) => { window.sailed = String(e.stack || e); }), ''`)
	b.until("the trip to sea", `!!window.sailed`)
	if got := b.must(`window.sailed`); got != "fine" {
		b.t.Error(got)
	}
}

// inLastRoom puts the hero under key in the last room of a dungeon, so the next
// tick has them fight its lord.
func (p *playWorld) inLastRoom(t *testing.T, key string) {
	t.Helper()
	ctx, st := context.Background(), p.srv.World("default").Store
	for field, n := range map[string]int64{"dgn": 1, "dmg": 0} { // unhurt: nobody fights while they're down
		if err := st.HSet(ctx, "rpg:p:"+key, field, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetStr(ctx, "rpg:dgn:"+key, "the Test Cellar"); err != nil {
		t.Fatal(err)
	}
}

// Your own fight takes over the view, and the page keeps quiet about how it went
// until you've seen it. Somebody else's is there to watch if you like.
func browserFights(t *testing.T, pw *playWorld, b *tab) {
	const fighting = `document.getElementById('scene').getAttribute('aria-label').includes(%q)`
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.scenery()
	g := pw.srv.World("default").Game
	pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "<b>rival</b>", Account: "666", Text: "!rpg"})
	for deadline := time.Now().Add(pageWait); !g.IsOnline("twitch|666"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the rival never came online")
		}
	}
	g.Tick() // onto the map
	b.until("the hero on the map", `!document.getElementById('where').innerText.startsWith('Not on')`)

	// The lord has 60 HP and a new hero about 12. It's not close.
	pw.inLastRoom(t, twitchBob)
	g.Tick()
	b.until("the battle", fmt.Sprintf(fighting, "Bob is fighting the lord of the Test Cellar"))
	told := `(document.getElementById('feed').innerText + document.getElementById('hero').innerText).match(/felled|\b0 of /) !== null`
	time.Sleep(time.Second) // long enough for the news to have arrived
	if spoiled := b.must(fmt.Sprintf(`String(%s && %s)`, fmt.Sprintf(fighting, "is fighting"), told)); spoiled != "false" {
		t.Error("the page said how the fight went before showing it")
	}
	b.until("the battle to end", "!"+fmt.Sprintf(fighting, "is fighting"))
	b.until("the news", told)

	pw.inLastRoom(t, "twitch|666")
	g.Tick()
	b.click("shows", "Watch <b>rival</b> fight the lord of the Test Cellar")
	b.until("the rival's battle", fmt.Sprintf(fighting, "<b>rival</b> is fighting"))
	b.until("the way back", "!"+fmt.Sprintf(fighting, "is fighting"))
}

// A duel plays on the page of whoever's in it, with them on the left even if they
// were the one challenged. Anyone else's can be watched.
func browserDuel(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.scenery()
	g := pw.srv.World("default").Game
	say := func(nick, account, text string) {
		pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: nick, Account: account, Text: text})
	}
	say("<b>rival</b>", "666", "!rpg")
	b.eventually("the rival to come online", func() bool { return g.IsOnline("twitch|666") })
	g.Tick() // onto the map
	b.until("the hero on the map", `!document.getElementById('where').innerText.startsWith('Not on')`)
	say("<b>rival</b>", "666", "!rpg duel Bob")
	const scene = `document.getElementById('scene').getAttribute('aria-label')`
	b.until("the duel", scene+` === 'Bob is dueling <b>rival</b>'`)
	b.until("the end of it", scene+`.startsWith('Bob, level')`)

	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js');
		const sprites = await loadSprites(), c = document.createElement('canvas'), bad = [];
		c.style.cssText = 'width:300px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, sprites, { towns: [], size: 500 });
		v.stop();
		v.resize();
		const at = (key, name, cls) => ({ key, name, class: cls, level: 3, online: true, hp: 5, x: 9, y: 9 });
		v.set({ weather: 'clear', lead: at('me', 'Me', 'bard'), party: [at('you', 'M'.padEnd(25, 'aplewick'), 'wizard'), at('her', 'Her', 'rogue')] });
		const duel = (key, rival, rounds) => ({ key, name: key, power: 5, rival: { key: rival, name: rival, power: 7 }, rounds, won: rounds.filter(Boolean).length > 1 });
		const play = () => {
			const s = v.show, said = [];
			let secs = 0;
			while (!s.over && secs < 20) { v.labels = []; s.draw(v); said.push(v.labels.map((l) => l.text).join(' ')); s.step(0.1); secs += 0.1; }
			if (secs > 9) bad.push('takes ' + secs);
			if (/undefined|null|NaN/.test(said.join())) bad.push('says ' + said.join('; '));
			v.show = null;
			return said[said.length - 1];
		};
		v.duel(duel('you', 'me', [true, false, true]));
		if (v.show?.label !== 'me is dueling you') bad.push('challenged: ' + v.show?.label);
		else if (!play().includes('you wins, 2 to 1!')) bad.push('the wrong winner when challenged');
		v.duel(duel('you', 'me', [true, false, true]));
		if (v.show || v.queue.length) bad.push('challenged again at once, and it took over');
		else if (v.watchable()[0]?.key !== 'you') bad.push('the second challenge can\'t be watched');
		v.dueled -= 61;
		v.duel(duel('you', 'me', [false, false, true]));
		if (!v.show) bad.push('challenged a minute later, and nothing happened');
		else if (!play().includes('me wins, 2 to 1!')) bad.push('the wrong winner a minute later');
		v.duel(duel('me', 'you', [true, true, true]));
		if (!play().includes('me wins, 3 to 0!')) bad.push('the wrong winner when challenging');
		v.duel(duel('you', 'her', [false, false, true]));
		if (v.show) bad.push('someone else\'s took over');
		const f = v.watchable()[0];
		if (f?.rival?.key !== 'her') bad.push('nothing to watch');
		else { v.watch(f); if (!play().includes('her wins, 2 to 1!')) bad.push('the wrong winner when watching'); }
		v.duel(duel('gone', 'her', [false, true, true]));
		if (v.watchable()[0]?.key !== 'her') bad.push('lost a duel with someone who just left');
		c.remove();
		window.dueled = bad.join('; ') || 'fine';
	})().catch((e) => { window.dueled = String(e.stack || e); }), ''`)
	b.until("every kind of duel", `!!window.dueled`)
	if got := b.must(`window.dueled`); got != "fine" {
		t.Error(got)
	}
}

// However long the fight, its replay is short and ends where the fight did; and
// with less motion it's one still picture, then the map again.
func browserReplay(t *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	const script = `(async () => {
		const real = window.matchMedia;
		window.matchMedia = (q) => (q.includes('reduced-motion') ? { matches: true } : real.call(window, q));
		const { TopDown } = await import('./static/topdown.js?still'), { loadSprites } = await import('./static/sprites.js'), { script } = await import('./static/battle.js');
		const fight = (n, last) => {
			let foe = n * 10, hp = 500;
			const rounds = Array.from({ length: n }, (_, i) => ({ dealt: 10, taken: 3, hp: hp -= 3, foe_hp: foe -= 10 }));
			rounds[n - 1].foe_hp = last;
			return { key: 'a', name: 'A', foe: 'something new', biome: 'nowhere', hp: 500, max_hp: 500, foe_hp: n * 10, result: last ? 'fled' : 'won', rounds };
		};
		const bad = [];
		for (const n of [1, 2, 3, 4, 5, 9, 29, 30]) for (const last of [0, 5]) {
			const f = fight(n, last), s = script(f), end = s.beats.at(-1);
			const sum = (who) => s.beats.filter((x) => x.who === who).reduce((t, x) => t + x.n, 0);
			if (s.over > 8.01) bad.push(n + ' rounds take ' + s.over);
			if (end.hp !== 500 - n * 3 || end.foe !== last || sum('hero') !== n * 10 || sum('foe') !== n * 3) bad.push(n + ' rounds end wrong');
			if (!last && end.who !== 'hero') bad.push('a fallen foe hit back');
		}
		const c = document.createElement('canvas');
		c.width = c.height = 200;
		document.body.append(c);
		const v = new TopDown(c, await loadSprites(), { towns: [], size: 500 });
		v.set({ weather: 'clear', lead: { key: 'a', name: 'A', class: 'bard', pet: 'imp', online: true, hp: 5, x: 9, y: 9 }, party: [] });
		v.fight(fight(3, 0));
		if (!v.busy || v.show.t < v.show.s.end) bad.push('it moves');
		const t0 = performance.now();
		while (v.busy && performance.now() - t0 < 15000) await new Promise((r) => setTimeout(r, 50));
		if (v.busy) bad.push('it never ends');
		v.stop();
		c.remove();
		window.replayed = bad.join('; ') || 'fine';
	})().catch((e) => { window.replayed = String(e.stack || e); })`
	b.must(script + `, ''`)
	b.until("the replays", `!!window.replayed`)
	if got := b.must(`window.replayed`); got != "fine" {
		t.Error(got)
	}
}

// A night at the inn, from the command in chat to the picture, and then one of
// everything: each scene draws, says something, and ends.
func browserScenes(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.scenery()
	w := pw.srv.World("default")
	place := func(field string, n int64) {
		t.Helper()
		if err := w.Store.HSet(t.Context(), "rpg:p:"+twitchBob, field, n); err != nil {
			t.Fatal(err)
		}
	}
	w.Game.Tick() // onto the map
	b.until("the hero on the map", `!document.getElementById('where').innerText.startsWith('Not on')`)
	inn, ok := game.Town{}, false
	view, err := game.ReadWorld(t.Context(), w.Store, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range view.Towns {
		if tn.Service == "inn" {
			inn, ok = tn, true
		}
	}
	if !ok {
		t.Fatal("no inn on the map")
	}
	place("mx", int64(inn.X))
	place("my", int64(inn.Y))
	place("dmg", 3)
	_, account, _ := strings.Cut(twitchBob, "|")
	pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "Bob", Account: account, Text: "!rpg rest"})
	const scene = `document.getElementById('scene').getAttribute('aria-label')`
	b.until("the night at the inn", fmt.Sprintf(`%s === %q`, scene, "Bob rests. Back to full health at "+inn.Name))
	b.until("the morning", fmt.Sprintf(`%s.startsWith('Bob, level')`, scene))

	const script = `(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { worthwhile, Visit } = await import('./static/rooms.js');
		const sprites = await loadSprites(), c = document.createElement('canvas'), bad = [];
		c.style.cssText = 'width:300px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, sprites, { towns: [], size: 500 });
		v.stop();
		v.resize();
		const base = { key: 'a', name: 'A', hp: 5, max_hp: 9 }, call = (service, did, item) => ({ ...base, town: 'T', service, did, item, paid: 5 });
		const show = [call('inn', 'rest'), call('market', 'buy', 'helm'), call('market', 'buy', 'potion'), call('market', 'buy', 'mount'), call('market', 'enchant', 'ring'), call('temple', 'bless'), call('temple', 'revive')];
		const skip = [call('market', 'something new')];
		for (const e of skip) if (worthwhile(e)) bad.push('shows ' + JSON.stringify(e));
		for (const e of show) for (const calm of [false, true]) {
			if (!worthwhile(e)) { bad.push('skips ' + JSON.stringify(e)); continue; }
			const s = v.show = new Visit(sprites, e, { cls: 'nobody', pet: 'imp' }, calm);
			let secs = 0;
			while (!s.over && secs < 20) { s.step(0.25); secs += 0.25; if (!s.over) v.draw(); }
			if (secs > 7) bad.push(e.did + ' takes ' + secs);
			if (/undefined|null|NaN/.test(s.line + s.more) || !s.label.includes('A')) bad.push('says ' + s.line + ' / ' + s.more);
		}
		c.remove();
		window.shown = bad.join('; ') || 'fine';
	})().catch((e) => { window.shown = String(e.stack || e); })`
	b.must(script + `, ''`)
	b.until("one of everything", `!!window.shown`)
	if got := b.must(`window.shown`); got != "fine" {
		t.Error(got)
	}
}

// A dungeon keeps the view from the way in to the way out, whoever you follow,
// and its map comes out whole and the same every time.
func browserDelve(t *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	const script = `(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { plan } = await import('./static/den.js');
		const bad = [], names = ['the Sunken Crypt', 'the Warrens of Ash', 'the Hollow Spire', 'the Drowned Vault', 'the Gloomforge', 'the Barrow of Kings', "the Serpent's Coil", 'the Pit'];
		for (const name of names) for (let n = 1; n <= 9; n++) {
			const { rooms, w, h } = plan(name, n), id = name + ' ' + n;
			if (rooms.length !== n + 1) bad.push(id + ' has ' + rooms.length);
			if (JSON.stringify(plan(name, n).rooms) !== JSON.stringify(rooms)) bad.push(id + ' moves');
			rooms.forEach((r, i) => {
				if (r.x - r.rw < 1 || r.y - r.rh < 3 || r.x + r.rw >= w - 1 || r.y + r.rh >= h - 1) bad.push(id + ' leaves the map');
				if (i && r.x !== rooms[i - 1].x && r.y !== rooms[i - 1].y) bad.push(id + ' has a bent hall');
				for (const o of rooms.slice(0, i)) if (Math.abs(r.x - o.x) <= r.rw + o.rw && Math.abs(r.y - o.y) <= r.rh + o.rh) bad.push(id + ' has rooms on top of each other');
			});
		}
		const c = document.createElement('canvas');
		c.style.cssText = 'width:300px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, await loadSprites(), { towns: [], size: 500 });
		v.stop();
		v.resize();
		let maps = 0;
		const map = v.map;
		v.map = function () { maps++; map.call(this); };
		const who = { key: 'a', name: 'A', class: 'bard', pet: 'imp', level: 3, online: true, hp: 5, x: 9, y: 9 };
		v.set({ weather: 'clear', lead: null, party: [who] });
		const run = (secs) => { for (let s = 0; s < secs; s += 0.1) v.step(0.1); };
		const says = (what, want) => { const got = v.show?.label || 'nothing'; if (!got.includes(want)) bad.push(what + ' says ' + got); };
		const room = (room, left, more) => v.delve({ key: 'a', name: 'A', hp: 5, max_hp: 9, dungeon: 'the Pit', room, left, rooms: 4, ...more });
		const fight = (foe) => v.fight({ key: 'a', name: 'A', foe, dungeon: 'the Pit', hp: 9, max_hp: 9, foe_hp: 4, result: 'won', rounds: [{ dealt: 4, taken: 0, hp: 9, foe_hp: 0 }] });
		const at = (what, pos) => { if (v.show || v.den?.pos !== pos) bad.push(what + ' is in room ' + v.den?.pos + ', not ' + pos); };
		v.draw();
		if (!maps) bad.push('starts underground');
		maps = 0;
		room('found', 4); says('the way in', 'finds'); run(10); at('the way in', 0);
		fight('rat'); room('foe', 3); says('the rat', 'rat'); if (v.den.pos !== 0) bad.push('the fight is over before they walk in'); run(12); at('the rat', 1);
		room('chest', 2, { gold: 5 }); says('the chest', 'chest'); run(10); at('the chest', 2);
		if (JSON.stringify(v.den.seen) !== '{"0":"found","1":"foe","2":"chest"}') bad.push('remembers ' + JSON.stringify(v.den.seen));
		fight('a wanderer'); room('trap', 1, { damage: 2 }); run(20); at('the trap', 3);
		if (v.den.seen[3] !== 'trap') bad.push('the wanderer hid the trap: ' + v.den.seen[3]);
		fight('lord'); room('lord', 0, { gold: 9, end: 'cleared' }); run(8); says('the end', 'clears');
		if (v.den.seen[4] !== 'lord') bad.push('no hoard, but ' + v.den.seen[4]);
		if (maps) bad.push('the world showed ' + maps + ' times');
		run(10);
		if (v.den || !maps) bad.push('never came out');
		v.set({ weather: 'clear', lead: { ...who, dungeon: 'the Pit', rooms: 1, rooms_total: 4 }, party: [] });
		v.draw(); at('a reload', 3);
		room('trap', 0, { damage: 9, end: 'lost' }); run(10);
		if (v.den) bad.push('a felled hero stays in');
		v.set({ weather: 'clear', lead: who, party: [{ ...who, key: 'b', name: 'B', dungeon: 'the Pit', rooms: 2, rooms_total: 4 }] });
		v.draw();
		if (v.den) bad.push("in somebody else's dungeon");
		c.remove();
		window.delved = bad.slice(0, 9).join('; ') || 'fine';
	})().catch((e) => { window.delved = String(e.stack || e); })`
	b.must(script + `, ''`)
	b.until("the delve", `!!window.delved`)
	if got := b.must(`window.delved`); got != "fine" {
		t.Error(got)
	}
}

// The longest names in the game don't push what happened off the end of a line.
func browserCaptions(t *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { Battle } = await import('./static/battle.js'), { Visit } = await import('./static/rooms.js');
		const sprites = await loadSprites(), c = document.createElement('canvas'), bad = new Set();
		c.style.cssText = 'width:358px;height:400px';
		document.body.append(c);
		const name = 'M'.padEnd(25, 'aplewick'), town = 'Whispering Harbor', dungeon = 'the Barrow of Kings', hero = { cls: 'wizard' }, base = { key: 'a', name, hp: 5, max_hp: 9 };
		const v = new TopDown(c, sprites, { towns: [], size: 500 });
		v.stop();
		v.resize();
		let lines = 0, head = 999;
		const draw = sprites.draw;
		sprites.draw = (g, n, x, y, ...rest) => { if (n.startsWith('foe/')) head = y - sprites.get(n).h; draw.call(sprites, g, n, x, y, ...rest); };
		// By letters, not by width: fonts differ from one machine to the next.
		const look = () => {
			for (let i = 0; v.show && i < 150; i++) {
				v.show.step(0.1);
				if (v.show.over) break;
				v.labels = [];
				head = 999;
				v.show.draw(v);
				if (v.labels.some((l) => l.align === 'left' && l.y < 40 && l.y + 6 > head)) bad.add('covers a head: ' + v.labels.map((l) => l.text).join(', '));
				for (const l of v.labels) if (l.align === 'left' && l.y < 40) { lines++; if ([...l.text].length > (l.size > 14 ? 42 : 52)) bad.add(l.text); }
			}
			v.show = null;
		};
		for (const [service, did, item] of [['inn', 'rest'], ['market', 'buy', 'potion'], ['market', 'buy', 'leggings'], ['market', 'enchant', 'leggings'], ['temple', 'bless'], ['temple', 'revive']]) {
			v.show = new Visit(sprites, { ...base, town, service, did, item, paid: 1250 }, hero, false);
			look();
		}
		for (const result of ['won', 'lost', 'fled']) for (const more of [{ foe: 'a kobold warren-scout' }, { foe: 'the lord of ' + dungeon, dungeon }]) {
			v.show = new Battle(sprites, { ...base, biome: 'plains', foe_hp: 4, result, gold: 1250, closer: 5000, rounds: [{ dealt: 4, taken: 4, hp: 5, foe_hp: 0 }], ...more }, hero, false);
			look();
		}
		v.set({ weather: 'clear', lead: { ...base, class: 'bard', level: 3, online: true, x: 9, y: 9 }, party: [] });
		for (const e of [{ room: 'found', left: 7 }, { room: 'chest', left: 5, gold: 1250 }, { room: 'trap', left: 4, damage: 2 }, { room: 'trap', left: 4, damage: 9, end: 'lost' }, { room: 'lord', left: 0, gold: 1250, end: 'cleared' }]) {
			v.delve({ ...base, dungeon, rooms: 7, ...e });
			if (!v.show) bad.add('no scene for ' + e.room);
			look();
		}
		c.remove();
		window.fitted = [...bad].join(' | ') || (lines > 100 ? 'fine' : 'only ' + lines + ' lines');
	})().catch((e) => { window.fitted = String(e.stack || e); }), ''`)
	b.until("every caption", `!!window.fitted`)
	if got := b.must(`window.fitted`); got != "fine" {
		t.Errorf("too long: %s", got)
	}
}

// Every hero gets a whole picture of their own, in their own colors.
func browserLooks(t *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	b.must(`(async () => {
		const { loadSprites } = await import('./static/sprites.js'), { look } = await import('./static/looks.js');
		const res = await fetch('./static/topdown/manifest.json'), { looks } = await res.json();
		const sprites = await loadSprites(), bad = [], pixels = (all, ...hero) => all.get(all.hero(...hero)).image.toDataURL();
		const classes = [...Object.keys(looks.hats), '', 'plumber'], races = [...Object.keys(looks.skins), 'dwarf', 'gnome', 'halfling', 'human', 'toaster', undefined];
		const dyes = new Set(Object.values(looks.dye).flat().map((c) => parseInt(c.slice(1), 16)));
		for (const cls of classes) {
			const seen = new Set();
			races.forEach((race, i) => { for (const pose of ['down', 'up', 'left', 'battle']) {
				const s = sprites.get(sprites.hero({ key: 'k' + i, cls, race }, pose)), d = s.image.getContext('2d').getImageData(0, 0, s.w * s.frames, s.h).data;
				let raw = 0, inked = 0;
				for (let j = 0; j < d.length; j += 4) if (d[j + 3]) { inked++; if (dyes.has(d[j] << 16 | d[j + 1] << 8 | d[j + 2])) raw++; }
				if (inked < 200 || raw) bad.push([cls, race, pose, inked, raw].join());
			} });
			for (let i = 0; i < 40; i++) seen.add(pixels(sprites, { key: 'hero' + i, cls, race: 'elf' }, 'battle'));
			if (seen.size < 36) bad.push(cls + ' has only ' + seen.size + ' looks in 40');
		}
		// The same hero is the same on every page, and a new class keeps the face.
		const again = await loadSprites(), who = { key: 'hero1', cls: 'bard', race: 'elf' };
		if (pixels(sprites, who, 'down') !== pixels(again, who, 'down')) bad.push('not the same twice');
		if (look(looks, who).dye.skin !== look(looks, { ...who, cls: 'rogue' }).dye.skin) bad.push('a new class changed the face');
		// A crowd doesn't pile up forever.
		for (let i = 0; i < 1000; i++) sprites.hero({ key: 'crowd' + i, cls: 'rogue' }, 'down');
		if (pixels(sprites, who, 'down') !== pixels(again, who, 'down')) bad.push('changed after a crowd');
		window.looked = bad.join('; ') || 'fine';
	})().catch((e) => { window.looked = String(e.stack); }), ''`)
	b.until("the looks to be checked", `!!window.looked`)
	if got := b.must(`window.looked`); got != "fine" {
		t.Error(got)
	}
}

// portrait is whether there's a picture of the hero in the element with this id.
const portrait = `(() => {
	const c = document.querySelector('#%s canvas.portrait');
	return !!c && c.getContext('2d').getImageData(0, 0, c.width, c.height).data.some(Boolean);
})()`

// A hero with a mount rides it on the map, every way it goes. In a boat, or knocked
// out, they don't.
func browserMounts(t *testing.T, _ *playWorld, b *tab) {
	b.scenery()
	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { map } = await (await fetch('api/world')).json();
		const sprites = await loadSprites(), c = document.createElement('canvas'), bad = [], drawn = [];
		c.style.cssText = 'width:300px;height:300px';
		document.body.append(c);
		const v = new TopDown(c, sprites, map), figure = v.figure, town = map.towns[0];
		v.stop();
		v.resize();
		v.figure = (name, ...rest) => { drawn.push(name); figure.call(v, name, ...rest); };
		const at = (mount, x, y, hp = 5) => {
			v.people.clear();
			v.set({ weather: 'clear', party: [], lead: { key: 'k', name: 'Ann', class: 'bard', race: 'elf', mount, level: 3, x, y, hp, online: true } });
			for (const dir of ['left', 'right', 'up', 'down']) {
				v.people.get('k').dir = dir;
				drawn.length = 0;
				v.draw();
				const own = drawn.filter((n) => n.startsWith('mount/')), want = 'mount/' + mount + '/' + (dir === 'right' ? 'left' : dir);
				const rides = own.length === 2 && own.every((n) => n === want) && drawn.some((n) => n.startsWith('walk/bard/'));
				const should = mount.startsWith('a ') && hp > 0 && !v.land.depth(x, y);
				if (rides !== should || (!should && own.length)) bad.push([mount, x, y, hp, dir, own].join());
			}
		};
		const { sprites: all } = await (await fetch('./static/topdown/manifest.json')).json();
		const mounts = [...new Set(Object.keys(all).filter((n) => n.startsWith('mount/')).map((n) => n.split('/')[1]))];
		if (mounts.length < 5) bad.push('only ' + mounts);
		for (const m of [...mounts, '', 'one from a later version']) at(m, town.x, town.y);
		at(mounts[0], town.x, town.y, 0);
		let sea = null;
		for (let y = 5; y < 500 && !sea; y += 7) for (let x = 5; x < 500 && !sea; x += 7) if (v.land.depth(x, y) >= 4) sea = [x, y];
		if (!sea) bad.push('no sea'); else at(mounts[0], ...sea);
		c.remove();
		window.rode = bad.join(' | ') || 'fine';
	})().catch((e) => { window.rode = String(e.stack || e); }), ''`)
	b.until("the rides", `!!window.rode`)
	if got := b.must(`window.rode`); got != "fine" {
		t.Error(got)
	}
}

// The mirror changes how your hero looks, for you and everyone else, and nothing
// but looks.
func browserMirror(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	if v := b.must(`String(document.getElementById('restyle').checkVisibility())`); v != "false" {
		t.Error("signed out, but there's a look to change")
	}
	pw.live(true)
	b.makeHero(phoneViewer)
	b.sees("presence", online)
	b.scenery()
	b.until("the live connection", `!!window.__streaming`)
	const mine = `(await (await fetch('api/me')).json()).hero.look`
	look := func(what, want string) {
		t.Helper()
		b.must(`(window.mine = null, (async () => { window.mine = ` + mine + `; })(), '')`)
		b.until("the answer", `window.mine !== null`)
		if got := b.must(`window.mine`); got != want {
			t.Errorf("%s: the look is %q; want %q", what, got, want)
		}
	}
	open := func() {
		t.Helper()
		b.until("the mirror", `(() => { const e = document.getElementById('restyle'); if (e.checkVisibility()) e.click(); return document.getElementById('mirror').open; })()`)
	}
	pick := func(part, value string) {
		t.Helper()
		b.until(part+" "+value, fmt.Sprintf(`(() => { const e = document.querySelector('#mirror [name=look-%s][value="%s"]'); e?.click(); return !!e?.checked; })()`, part, value))
	}

	open()
	if wide := b.must(`[...document.querySelectorAll('#mirror, #mirror *')].filter((e) => { const r = e.getBoundingClientRect(); return r.right > 375 || r.left < 0; }).map((e) => e.tagName).join()`); wide != "" {
		t.Errorf("off the side of a phone: %s", wide)
	}
	if blank := b.must(`[...document.querySelectorAll('#mirror canvas')].filter((c) => !c.getContext('2d').getImageData(0, 0, c.width, c.height).data.some(Boolean)).length + ' of ' + (document.querySelectorAll('#mirror canvas').length > 40)`); blank != "0 of true" {
		t.Errorf("blank pictures: %s", blank)
	}
	// Shut and opened again in one go: the news that it shut comes after.
	b.must(`(() => { const m = document.getElementById('mirror'); m.close(); document.getElementById('restyle').click(); return ''; })()`)
	b.must(`new Promise((done) => setTimeout(done, 50)) && ''`)
	pick("hat", "straw")
	pick("hair", "mohawk")
	b.sees("mirror", "it came off")
	b.until("no hat", `document.querySelector('#mirror [name=look-hat][value=none]').checked`)
	pick("hat", "straw")
	b.until("short hair", `document.querySelector('#mirror [name=look-hair][value=crop]').checked`)
	b.click("mirror", "Cancel")
	look("cancelled", "")

	open()
	pick("skin", "1")
	pick("hair", "bun")
	pick("shade", "7")
	pick("beard", "none")
	pick("eye", "2")
	pick("cloth", "3")
	pick("gear", "1")
	const want = "skin:1 eye:2 hair:bun shade:7 beard:none hat:none cloth:3 gear:1"
	b.click("mirror", "Save")
	b.until("the mirror to close", `!document.getElementById('mirror').open`)
	look("saved", want)
	b.until("everyone else to see it", fmt.Sprintf(`(() => {
		if (window.seen === undefined) { window.seen = ''; fetch('api/world').then((r) => r.json()).then((w) => { window.seen = w.online[0].look; }); }
		return window.seen === %q;
	})()`, want))

	b.until("their portrait", fmt.Sprintf(portrait, "hero"))
	b.fits("a portrait beside a long name")

	// What's picked is there next time, and the dealt one is a click away.
	b.load("")
	b.scenery()
	open()
	b.until("the bun", `document.querySelector('#mirror [name=look-hair][value=bun]').checked`)
	b.click("mirror", "Shuffle")
	b.click("mirror", "The look I was dealt")
	b.click("mirror", "Save")
	b.until("the mirror to close", `!document.getElementById('mirror').open`)
	look("put back", "")

	// A failed save says so and keeps what you'd picked.
	open()
	pick("hair", "curly")
	b.must(`(window.fetch = () => Promise.reject(new Error('no')), '')`)
	b.click("mirror", "Save")
	b.sees("mirror", "That didn't work")
	b.until("still curly", `document.querySelector('#mirror [name=look-hair][value=curly]').checked`)
}

// A raid shows itself when it starts and when it ends, and waits behind a button
// in between.
func browserRaid(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.scenery()
	w := pw.srv.World("default")
	w.Game.Tick() // onto the map
	b.until("the hero on the map", `!document.getElementById('where').innerText.startsWith('Not on')`)
	label := func(what, want string) {
		t.Helper()
		b.until(what, fmt.Sprintf(`document.getElementById('scene').getAttribute('aria-label').includes(%q)`, want))
	}
	pw.tw.StreamEvent(game.StreamEvent{Kind: game.Raid, Channel: "somestreamer", Actor: "raider", Count: 10})
	label("the boss rising", "is under attack")
	label("the map again", "Bob, level")
	b.click("shows", "Watch the raid")
	label("another look", "is under attack")
	b.until("the page's own boss box out of the way", `getComputedStyle(document.getElementById('boss')).display === 'none'`)
	label("the map again", "Bob, level")

	b.must(`(async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { Raid } = await import('./static/raid.js');
		const sprites = await loadSprites(), c = document.createElement('canvas'), bad = [], says = [];
		c.style.cssText = 'width:300px;height:400px';
		document.body.append(c);
		const v = new TopDown(c, sprites, { towns: [], size: 500 });
		v.stop();
		v.resize();
		const up = { name: 'Somebody New', biome: 'coast', hp: 40, max_hp: 100 }, over = { name: 'Gone', biome: 'plains', players: 2, top_name: 'Ann' };
		for (const e of [up, { ...up, risen: true }, { ...over, won: true }, { ...over, won: false }]) for (const n of [0, 1, 9]) for (const calm of [false, true]) {
			const s = v.show = new Raid(sprites, e, Array.from({ length: n }, () => ({ cls: 'wizard' })), calm);
			let secs = 0;
			while (!s.over && secs < 20) { s.step(0.2); secs += 0.2; if (!s.over) v.draw(); }
			if (secs > 8.5) bad.push('takes ' + secs);
			if (n === 1 && calm) says.push(s.says().join('. '));
		}
		// Nothing covers a boss's head, or cuts it off, on a phone or a desktop.
		const party = Array.from({ length: 6 }, () => ({ cls: 'wizard' })), draw = sprites.draw;
		for (const [w, h] of [[358, 400], [740, 448]]) {
			c.style.cssText = ` + "`width:${w}px;height:${h}px`" + `;
			v.resize();
			for (const name of Object.keys(sprites.foes)) for (const e of [{ ...up, name }, { ...over, name, won: false }]) {
				const s = v.show = new Raid(sprites, e, party, false);
				let head = -1;
				sprites.draw = (g, n, x, y, ...rest) => { if (n === s.art) head = y - sprites.get(n).h; draw.call(sprites, g, n, x, y, ...rest); };
				for (let i = 0; i < 20; i++) {
					s.step(0.25);
					v.labels = [];
					s.draw(v);
					if (head < 0) bad.push(name + ' loses its head at ' + w);
					if (v.labels.some((l) => l.y - l.size / v.scale < head + 20)) bad.push(name + ' is written over at ' + w);
				}
			}
		}
		sprites.draw = draw;
		c.remove();
		window.raided = [...new Set(bad)].join('; ') || says.join(' | ');
	})().catch((e) => { window.raided = String(e.stack || e); }), ''`)
	b.until("every ending", `!!window.raided`)
	const want = "Somebody New. 40 of 100 HP | Somebody New. 40 of 100 HP | " +
		"Gone. Slain by 2 heroes! Ann hit hardest | Gone. Departs unbroken. It ran out the clock"
	if got := b.must(`window.raided`); got != want {
		t.Errorf("raids say %q\nwant %q", got, want)
	}
}

// standIn puts Bob's hero in the first town of that kind, with those numbers on
// their sheet, and returns the town.
func (p *playWorld) standIn(t *testing.T, service string, sheet map[string]int64) game.Town {
	t.Helper()
	st := p.srv.World("default").Store
	view, err := game.ReadWorld(t.Context(), st, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range view.Towns {
		if tn.Service != service {
			continue
		}
		put := map[string]int64{"mx": int64(tn.X), "my": int64(tn.Y), "dest": 0}
		for f, n := range sheet {
			put[f] = n
		}
		for f, n := range put {
			if err := st.HSet(t.Context(), "rpg:p:"+twitchBob, f, n); err != nil {
				t.Fatal(err)
			}
		}
		return tn
	}
	t.Fatalf("no %s on the map", service)
	return game.Town{}
}

// Everything a town does is a button, and pressing one does what the command
// would, with nothing said in chat.
func browserTown(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	if s := b.must(visibleText("town")); s != "" {
		t.Errorf("signed out, but there's %q to do", s)
	}
	b.makeHero(phoneViewer)
	inn := pw.standIn(t, "inn", map[string]int64{"dmg": 3})
	b.load("")
	b.sees("town", "At the inn")
	b.scenery()
	b.until("the live connection", `!!window.__streaming`)
	b.click("town", "Rest")
	b.until("the night at the inn", fmt.Sprintf(`document.getElementById('scene').getAttribute('aria-label') === %q`, phoneViewer+" rests. Back to full health at "+inn.Name))
	b.sees("town", "recovers to full HP")
	b.sees("town", "Rest (already at full health)")

	pw.standIn(t, "market", map[string]int64{"level": 9, "gold": 100, "item:ring": 12, "ir:ring": 2})
	b.load("")
	b.sees("town", "You have 100g")
	b.fits("a market full of buttons")
	b.sees("town", "New gear, level 10, 80g each")
	b.click("town", "Weapon")
	b.sees("town", "buys a level-10 weapon for 80g")
	b.sees("town", "You have 20g")
	b.sees("own", "common weapon 10")
	if n := b.must(`String([...document.querySelectorAll('#town button:not(:disabled)')].map((b) => b.innerText))`); n != "Set out" {
		t.Errorf("with 20g you could still press %q", n)
	}

	b.must(`(document.getElementById('travel-to').value = 'Idlecrest', '')`)
	b.click("town", "Set out")
	b.sees("town", "sets out for Idlecrest")
	b.sees("town", "At the market") // until they're out of it
	b.sees("where", "Travelling to Idlecrest")
}

// Who your hero is, what they wear and starting over, all without a word in chat.
func browserOwn(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	if s := b.must(visibleText("own")); s != "" {
		t.Errorf("signed out, but there's %q to choose", s)
	}
	b.makeHero(phoneViewer)
	pw.standIn(t, "inn", map[string]int64{"level": 50, "gold": 100, "item:ring": 12, "ir:ring": 2, "item:boots": 7})
	b.load("")
	b.sees("own", "Who they are")
	b.fits("everything you can choose")
	pick := func(what, value string) {
		b.must(fmt.Sprintf(`(() => { const s = document.getElementById('own-%s'); s.value = %q; s.onchange(); s.form.requestSubmit(); return ''; })()`, what, value))
	}

	pick("class", "wizard")
	b.sees("own", "is now a wizard")
	b.sees("hero", "wizard")
	pick("align", "chaotic good")
	b.sees("own", "is now chaotic good")

	// A race is for good, so it asks first.
	pick("race", "elf")
	b.sees("own", "Be elf for good?")
	b.click("own", "Not now")
	b.until("the list again", `!!document.getElementById('own-race')`)
	pick("race", "dwarf")
	b.sees("own", "Be dwarf for good?")
	b.click("own", "Yes")
	b.sees("own", "is now a dwarf")
	b.until("no more races", `!document.getElementById('own-race')`)

	b.click("own", "Stash") // the first: rings come before boots, or the other way round
	b.sees("own", "Stash, 1 of 12")
	b.click("own", "Equip")
	b.sees("own", "Stash, 0 of 12")

	b.click("own", "Stash")
	b.sees("own", "Stash, 1 of 12")
	b.click("own", "Toss")
	b.sees("own", "Throw it away?")
	b.fits("throwing something away")
	b.click("own", "Not now")
	b.click("own", "Toss")
	b.click("own", "Yes")
	b.sees("own", "throws away the")
	b.sees("own", "Stash, 0 of 12")

	b.click("own", "Be reborn")
	b.sees("own", "Go back to level 0?")
	b.click("own", "Yes")
	b.sees("own", "REBORN")
	b.sees("hero", "Level 0")
	b.until("no second rebirth", `![...document.querySelectorAll('#own button')].some((b) => b.innerText === 'Be reborn')`)
	b.fits("a hero reborn")
}

// A duel and a gift start from the other hero's sheet, and chat hears neither.
func browserDealings(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	pw.live(true)
	pw.aliceJoins()
	b.makeHero(phoneViewer)
	b.sees("presence", online)
	pw.standIn(t, "inn", map[string]int64{"gold": 100, "item:ring": 12, "ir:ring": 2})
	b.load("")
	b.scenery()
	b.until("the live connection", `!!window.__streaming`)
	b.click("own", "Stash")
	b.sees("own", "Stash, 1 of 12")
	b.until("Alice to be here", `[...document.getElementById('own-who')?.options || []].some((o) => o.innerText === 'Alice')`)
	b.fits("with someone to visit")
	b.click("own", "Visit")
	b.sees("other", "You and Alice")
	b.until("the buttons to be in view", `(() => { const e = document.getElementById('give-gold').getBoundingClientRect(); return e.top > 0 && e.bottom < innerHeight; })()`)
	fill := func(id, value string) {
		b.must(fmt.Sprintf(`(() => { const i = document.getElementById(%q); i.value = %s; i.form.requestSubmit(); return ''; })()`, id, value))
	}
	fill("give-gold", `'40'`)
	b.sees("other", "gives 40g to Alice")
	if s := b.must(`document.getElementById('give-gold').value`); s != "" {
		t.Errorf("%q is still there to give again", s)
	}
	fill("give-item", `i.options[1].value`)
	b.sees("other", "gives Alice a rare ring lvl 12")
	b.sees("other", "To give an item, put it in your stash first.")
	b.sees("own", "Stash, 0 of 12")
	b.click("other", "Duel")
	b.until("the duel", `document.getElementById('scene').getAttribute('aria-label').includes('is dueling Alice')`)
	if b.must(`String(document.getElementById('other').open)`) == "true" {
		t.Error("her sheet's still over the scene")
	}
	b.sees("own", "spar")
	b.fits("after a duel")

	b.realmTab("boards")
	b.click("panel-boards", phoneViewer)
	b.until("your own sheet", `document.getElementById('other').open`)
	if s := b.must(visibleText("other")); strings.Contains(s, "You and") {
		t.Errorf("you can deal with yourself: %q", s)
	}
}

// Join a guild, pay in, spend it and leave, on a phone. A name can have anything in it.
func browserGuild(t *testing.T, pw *playWorld, b *tab) {
	const name = `"M" & 'W' [x]`
	b.phone()
	b.makeHero(phoneViewer)
	b.sees("guild", "Guild")
	toggle := func() { b.must(`(document.querySelector('#guild summary').click(), '')`) }
	toggle()
	b.sees("guild", "There are no guilds yet.")
	b.fits("no guilds")
	toggle()
	pw.aliceJoins()
	g := pw.srv.World("default").Game
	b.eventually("alice's hero", func() bool { _, ok := g.HeroLevel("twitch|9"); return ok })
	pw.standIn(t, "inn", map[string]int64{"gold": 5000})
	if err := pw.srv.World("default").Store.HSet(t.Context(), "rpg:p:twitch|9", "gold", 5000); err != nil {
		t.Fatal(err)
	}
	pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "Alice", Account: "9", Text: "!rpg guild create " + name})
	b.eventually("the guild", func() bool {
		all, _ := game.ReadGuilds(t.Context(), pw.srv.World("default").Store)
		return len(all) == 1
	})
	b.load("")
	toggle()
	b.sees("guild", name)
	b.must(`(document.querySelector('#guild li button').focus(), '')`)
	b.click("guild", "Join")
	b.sees("guild", "joins "+name)
	b.sees("guild", "Alice, "+phoneViewer)
	b.fits("in a guild")
	b.must(`(() => { const i = document.getElementById('guild-gold'); i.value = '2000'; i.form.requestSubmit(); return ''; })()`)
	b.sees("guild", "the vault holds 2000g")
	b.sees("guild", "Call a guild raid, 1,000g")
	b.click("guild", "Raise, 600g")
	b.sees("guild", "Fortune 1/5")
	b.sees("hero", "of "+name)
	b.click("guild", "Leave the guild")
	b.sees("guild", "Leave "+name+"?")
	b.click("guild", "Yes, leave")
	b.sees("guild", "leaves "+name)
	b.until("the list again", `[...document.querySelectorAll('#guild button')].some((b) => b.innerText === 'Join')`)
}

// Ask someone along, set off, and see the hunt through, on a phone.
func browserParty(t *testing.T, pw *playWorld, b *tab) {
	b.phone()
	pw.live(true)
	pw.aliceJoins()
	b.makeHero(phoneViewer)
	b.sees("presence", online)
	b.until("the live connection", `!!window.__streaming`)
	g := pw.srv.World("default").Game
	me, alice := game.HeroID(t.Context(), pw.srv.World("default").Store, twitchBob), "twitch|9"
	b.must(`(document.querySelector('#party summary').click(), '')`)
	b.sees("party", "Nobody's getting one together")
	b.fits("no parties")
	b.click("party", "Start a party")
	b.sees("party", "It takes at least two of you.")
	b.sees("party", "Hunting party: 1 of 4")

	b.until("Alice to be here", `[...document.getElementById('own-who')?.options || []].some((o) => o.innerText === 'Alice')`)
	b.click("own", "Visit")
	b.click("other", "Ask along on a hunt")
	b.sees("other", "asks Alice along on a hunt")
	b.must(`(document.getElementById('other').close(), '')`)
	if n := g.PartyNote(alice); n == nil || n.By != phoneViewer {
		t.Errorf("Alice is told %+v", n)
	}
	g.Act(alice, game.ActParty, "join "+me)
	g.Tick() // which is when the page hears
	b.sees("party", "Hunting party: 2 of 4")
	b.click("party", "Set off")
	b.sees("party", "set off on a hunt")
	b.sees("party", "Monsters felled")
	b.fits("a hunt")
	b.click("party", "Leave the party")
	b.sees("party", "leaves the hunting party")
	b.sees("party", "Start a party")
}

// playing makes Bob's hero and waits until the page hears everything.
func (b *tab) playing(pw *playWorld) *game.Manager {
	b.t.Helper()
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.until("the live connection", `!!window.__streaming`)
	return pw.srv.World("default").Game
}

// inPage runs a script before the page's own, from the next load on.
func (b *tab) inPage(js string) {
	b.t.Helper()
	if _, err := chromedp.Call(b.ctx, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{Source: js}); err != nil {
		b.t.Fatal(err)
	}
}

// An admin wipes the world, or one hero. The page notices, and offers a new one.
func browserWiped(_ *testing.T, pw *playWorld, b *tab) {
	g := b.playing(pw)
	for _, cmd := range []string{"!rpg reset all yes", "!rpg reset Bob"} {
		pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "boss", Account: "777", Text: cmd})
		b.eventually("the hero to go: "+cmd, func() bool { _, ok := g.HeroLevel(twitchBob); return !ok })
		b.click("hero", "Make my hero")
		b.sees("hero", "Level 0")
		b.skip(presence.BeatEvery)
		b.sees("presence", online)
	}
}

// Your fight's still playing when you go offline. The sheet from before that
// waits for the end, and doesn't bring you back.
func browserOfflineMidFight(t *testing.T, pw *playWorld, b *tab) {
	const fighting = `document.getElementById('scene').getAttribute('aria-label').includes('is fighting')`
	g := b.playing(pw)
	b.scenery()
	g.Tick()
	b.until("the hero on the map", `!document.getElementById('where').innerText.startsWith('Not on')`)
	pw.inLastRoom(t, twitchBob)
	g.Tick()
	b.until("the battle", fighting)
	pw.live(false)
	pw.skip(presence.BeatWindow)
	b.until("offline", fmt.Sprintf(`!%s.includes(%q)`, visibleText("presence"), online))
	if b.must(fmt.Sprintf(`String(%s)`, fighting)) != "true" {
		t.Fatal("the battle was over before the hero went offline")
	}
	b.until("the battle to end", "!"+fighting)
	b.until("how it went", `document.getElementById('feed').innerText.includes('felled')`)
	if s := b.must(visibleText("presence")); strings.Contains(s, online) {
		t.Errorf("offline, and the page says %q", s)
	}
}

// A connection that goes silent without closing is opened again.
func browserSilence(t *testing.T, pw *playWorld, b *tab) {
	b.inPage(`(() => {
  const Real = window.EventSource;
  window.__opened = 0;
  window.EventSource = class extends Real {
    constructor(...args) { super(...args); this.nth = ++window.__opened; }
    // The first one is cut off once __cut is set: nothing it hears gets through.
    addEventListener(name, fn) { super.addEventListener(name, (e) => { if (this.nth > 1 || !window.__cut) fn(e); }); }
  };
})()`)
	pw.live(true)
	b.load("")
	b.until("the live connection", `!!window.__streaming`)
	b.must(`(window.__cut = true, '')`)
	pw.aliceJoins()
	time.Sleep(500 * time.Millisecond)
	if s := b.must(visibleText("presence")); !strings.Contains(s, "0 heroes") {
		t.Fatalf("cut off, and the page says %q", s)
	}
	b.must(`(__clock.skip(45000), '')`)
	b.sees("presence", "1 hero online")
	if n := b.must(`String(window.__opened)`); n != "2" {
		t.Errorf("opened %s connections; want 2", n)
	}
}

// Alice leaves while a snapshot that still has her is on its way.
func browserSlowSnapshot(_ *testing.T, pw *playWorld, b *tab) {
	b.inPage(`(() => {
  const real = window.fetch.bind(window);
  window.fetch = async (url, opts) => {
    const res = await real(url, opts);
    if (String(url) !== 'api/world' || !window.__hold) return res;
    window.__hold = false;
    const body = await res.text();
    window.__got = true;
    await new Promise((go) => { window.__go = go; });
    return new Response(body, { status: 200 });
  };
})()`)
	pw.live(true)
	pw.aliceJoins()
	b.load("")
	b.sees("presence", "1 hero online")
	b.until("the live connection", `!!window.__streaming`)
	b.must(`(window.__hold = true, document.getElementById('tab-map').click(), '')`)
	b.until("the snapshot", `!!window.__got`)
	pw.srv.World("default").Game.Absent("tw", "Alice", "9", presence.Timeout)
	b.sees("presence", "0 heroes online")
	b.must(`(window.__go(), '')`)
	time.Sleep(time.Second)
	b.sees("presence", "0 heroes online")
	if s := b.must(visibleText("presence")); !strings.Contains(s, "0 heroes") {
		b.t.Errorf("Alice is back: %q", s)
	}
}

// The page asks how the world is, and Bob's fight starts before the answer's here.
// The answer knows how it went, so it waits like the rest of the news.
func browserEarlyAnswer(t *testing.T, pw *playWorld, b *tab) {
	b.inPage(`(() => {
  const real = window.fetch.bind(window);
  window.fetch = async (url, opts) => {
    if (String(url) !== 'api/world' || !window.__hold) return real(url, opts);
    window.__hold = false;
    await new Promise((go) => { window.__go = go; });
    const res = await real(url, opts);
    window.__got = true;
    return res;
  };
})()`)
	b.load("")
	pw.live(true)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.scenery()
	g := pw.srv.World("default").Game
	g.Tick() // onto the map
	b.until("the hero on the map", `!document.getElementById('where').innerText.startsWith('Not on')`)
	b.must(`(window.__hold = true, document.getElementById('tab-map').click(), document.getElementById('tab-feed').click(), '')`)
	b.until("the question", `!!window.__go`)
	pw.inLastRoom(t, twitchBob)
	g.Tick()
	const fighting = `document.getElementById('scene').getAttribute('aria-label').includes('Bob is fighting the lord')`
	const told = `document.getElementById('feed').innerText.includes('Test Cellar')`
	b.until("the battle", fighting)
	b.must(`(window.__go(), '')`)
	b.until("the answer", `!!window.__got`)
	time.Sleep(500 * time.Millisecond)
	if got := b.must(`String(` + fighting + `) + ' ' + String(` + told + `)`); got != "true false" {
		t.Errorf("fighting, told = %s; want the fight, and no word of how it went", got)
	}
	b.until("the news, once it's over", told)
}

// A line from before the newest one goes under it, not on top.
func browserOldNews(t *testing.T, _ *playWorld, b *tab) {
	b.inPage(keepStream)
	b.load("")
	b.until("the live connection", `!!window.__streaming`)
	b.scenery()
	b.must(`(() => {
		const now = Math.floor(Date.now() / 1000);
		for (const [ts, text] of [[now, 'newest'], [now - 60, 'oldest'], [now - 30, 'middle']])
			window.__say('feed', { ts, text });
		return '';
	})()`)
	b.sees("feed", "middle")
	if s := b.must(`document.getElementById('feed').innerText.match(/newest|middle|oldest/g).join()`); s != "newest,middle,oldest" {
		t.Errorf("the feed goes %s", s)
	}
}

// With a crowd online, the feed has your own hero's news and everyone's business.
// Others' is a press away, and a refresh or a reload loses none of yours.
func browserYourFeed(t *testing.T, pw *playWorld, b *tab) {
	pw.live(true)
	b.until("no choice without a hero", `document.getElementById('whose').hidden`)
	b.makeHero("Bob")
	b.sees("presence", online)
	b.scenery()
	ctx, st := t.Context(), pw.srv.World("default").Store
	bob := game.HeroID(ctx, st, twitchBob)
	push := func(text string, who ...string) {
		t.Helper()
		blob, _ := json.Marshal(game.FeedEvent{Ts: time.Now().Unix(), Text: text, Who: who})
		if err := st.ListPush(ctx, "rpg:feed", string(blob), 600); err != nil {
			t.Fatal(err)
		}
	}
	push("Bob did a thing", bob)
	push("a comet for everyone")
	for i := range 40 { // more than a refresh goes back
		push(fmt.Sprintf("someone else's news %d", i), "somebody")
	}
	b.load("")
	b.sees("feed", "Bob did a thing")
	b.sees("feed", "a comet for everyone")
	b.scenery()
	for _, text := range []string{"Bob, first", "Bob, second", "Bob, third"} { // the stream never says
		push(text, bob)
	}
	b.realmTab("map") // fetches the world again
	b.realmTab("feed")
	b.sees("feed", "Bob, first")
	if s := b.must(`document.getElementById('feed').innerText.match(/first|second|third/g).join()`); s != "third,second,first" {
		t.Errorf("what a refresh brought goes %s", s)
	}
	if s := b.must(visibleText("feed")); strings.Contains(s, "someone else") || !strings.Contains(s, "Bob did a thing") {
		t.Errorf("your feed: %q", s)
	}
	b.click("whose", "Everyone")
	b.sees("feed", "someone else's news 39")
	b.click("whose", "Yours")
	b.until("only yours", `!document.getElementById('feed').innerText.includes('someone else')`)
	if s := b.must(`document.getElementById('feed-yours').getAttribute('aria-pressed')`); s != "true" {
		t.Errorf("Yours is pressed: %s", s)
	}
}

// Making a hero fails once, and then works.
func browserSecondTry(_ *testing.T, pw *playWorld, b *tab) {
	b.inPage(`(() => {
  const real = window.fetch.bind(window);
  let failed = false;
  window.fetch = (url, opts) => {
    if (failed || String(url) !== 'api/enlist') return real(url, opts);
    failed = true;
    return Promise.resolve(new Response('{}', { status: 503 }));
  };
})()`)
	pw.live(true)
	b.load("")
	b.signIn("Bob")
	b.click("hero", "Make my hero")
	b.sees("notice", "That didn't work")
	b.click("hero", "Make my hero")
	b.sees("hero", "Level 0")
	b.until("the notice to go", `document.getElementById('notice').hidden`)
}

// keepStream has the page's live connection in __es, so a test can say things on it.
const keepStream = `(() => {
  const Real = window.EventSource;
  window.EventSource = class extends Real { constructor(...args) { super(...args); window.__es = this; } };
  window.__say = (kind, data) => window.__es.dispatchEvent(new MessageEvent(kind, { data: JSON.stringify(data) }));
})()`

// The boss goes while the page isn't listening, so a snapshot is all that says so.
func browserBossGone(_ *testing.T, _ *playWorld, b *tab) {
	b.inPage(keepStream)
	b.inPage(`(() => {
  const real = window.fetch.bind(window);
  window.__boss = { name: 'Somebody', biome: 'coast', hp: 40, max_hp: 100 };
  window.fetch = async (url, opts) => {
    const res = await real(url, opts);
    if (String(url) !== 'api/world') return res;
    return new Response(JSON.stringify({ ...await res.json(), boss: window.__boss }), { status: 200 });
  };
})()`)
	b.load("")
	b.until("the live connection", `!!window.__streaming`)
	b.sees("shows", "Watch the raid")
	b.must(`(window.__boss = null, window.__say('reset', {}), '')`)
	b.until("the button to go", `!document.getElementById('watch-raid')`)
}

// Your hero's clock stands still while they're away, so it can't have run out.
func browserClockAfterBreak(t *testing.T, pw *playWorld, b *tab) {
	b.inPage(keepStream)
	pw.live(true)
	b.load("")
	b.makeHero("Bob")
	b.sees("presence", online)
	b.until("the live connection", `!!window.__streaming`)
	b.must(`(fetch('api/me').then((r) => r.json()).then((me) => { window.__key = me.hero.key; }), '')`)
	b.until("the hero's key", `!!window.__key`)
	b.must(`(() => {
		const say = (online) => window.__say('online', { key: window.__key, name: 'Bob', online });
		say(false);
		const now = Date.now;
		Date.now = () => now() + 7200000;
		say(true);
		return '';
	})()`)
	time.Sleep(1500 * time.Millisecond) // for the clock to tick
	if s := b.must(`document.querySelector('#hero [data-ttl]').innerText`); s == "0s" {
		t.Error("back from a break, and the next level is 0s away")
	}
}

// Browsers keep pages you've left, for the Back button. Ours lets go of its event
// stream then, or the next one runs out of connections. Back again, it catches up.
func browserComesBack(_ *testing.T, pw *playWorld, b *tab) {
	for range 8 { // a browser makes six connections to a site
		b.load("#help")
		b.scenery()
	}
	b.must(`window.kept = 'yes', ''`)
	b.load("")
	b.scenery()
	pw.live(true)
	pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "Bob", Account: "666", Text: "!rpg"})
	b.sees("presence", "1 hero online")
	b.must(`setTimeout(() => history.go(-2), 0), ''`) // past about:blank
	b.until("the page from before", `window.kept === 'yes'`)
	b.sees("presence", "1 hero online") // it wasn't there to hear about it
}
