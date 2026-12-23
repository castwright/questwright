//go:build browser

package server

import (
	"context"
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
// flight would leave the one after it a real minute away.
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

func newPlayWorld(t *testing.T, viewer string) *playWorld {
	t.Helper()
	idp := signInAs(t, viewer)
	srv, web, _ := loginServer(t, streamWorld, func(c *Config) {
		p := c.Login.Providers["twitch"]
		p.AuthURL, p.TokenURL, p.APIURL = idp.URL+"/authorize", idp.URL+"/token", idp.URL
		c.Login.Providers["twitch"] = p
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
	if err := chromedp.Do(ctx, chromedp.Navigate(pw.web.URL+"/w/default/")); err != nil {
		t.Fatalf("open the page: %v", err)
	}
	return b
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
		if e.Entry.Level != "error" {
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

func TestBrowser(t *testing.T) {
	cases := []struct {
		name, viewer string
		run          func(*testing.T, *playWorld, *tab)
	}{
		{"signed out", "Bob", browserSignedOut},
		{"heartbeat keeps a new hero online", "Bob", browserHeartbeat},
		{"stream ends and comes back", "Bob", browserStreamReturns},
		{"second tab takes over", "Bob", browserTwoTabs},
		{"fits a phone", phoneViewer, browserPhone},
		{"hostile names are text", "<b>x</b>", browserHostileNames},
	}
	// Built here because loginServer sets environment variables, which a
	// parallel test can't.
	worlds := make([]*playWorld, len(cases))
	for i, c := range cases {
		worlds[i] = newPlayWorld(t, c.viewer)
	}

	// One Chrome with a throwaway profile; every case gets its own cookies.
	chrome, stop := chromedp.NewContext(context.Background())
	t.Cleanup(stop)
	if err := chromedp.Do(chrome); err != nil {
		t.Fatalf("start Chrome (these tests need Chrome or Chromium installed): %v", err)
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.run(t, worlds[i], openTab(chrome, t, worlds[i], chromedp.WithNewBrowserContext()))
		})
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
	pw.tw.Deliver(chat.Message{Channel: "somestreamer", Nick: "Alice", Account: "9", Text: "!rpg"})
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

func browserPhone(t *testing.T, pw *playWorld, b *tab) {
	if err := chromedp.Do(b.ctx, chromedp.EmulateViewport(375, 812)); err != nil {
		t.Fatal(err)
	}
	fits := func(when string) {
		t.Helper()
		wide := b.must(`document.documentElement.scrollWidth <= 375 ? '' : document.documentElement.scrollWidth + 'px wide, past the edge: ' +
			[...document.body.querySelectorAll('*')].filter((e) => e.getBoundingClientRect().right > 375)
				.map((e) => e.tagName.toLowerCase() + (e.id && '#' + e.id) + (e.className && '.' + e.className)).join(', ')`)
		if wide != "" {
			t.Errorf("%s: scrolls sideways at 375px: %s", when, wide)
		}
	}
	b.until("the narrow viewport", `innerWidth === 375`)
	b.sees("hero", "Sign in to play")
	fits("signed out")
	pw.live(true)
	b.signIn(phoneViewer)
	fits("no hero yet")
	b.click("hero", "Make my hero")
	b.sees("hero", "Level 0")
	b.sees("presence", online)
	fits("hero sheet")
	b.realmTab("map")
	fits("map")
	b.realmTab("boards")
	b.sees("panel-boards", phoneViewer)
	fits("leaderboard")

	second := openTab(b.ctx, t, pw)
	second.sees("presence", online)
	b.skip(presence.BeatEvery)
	b.sees("notice", "Play in this tab")
	fits("playing in another tab")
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
	if n := b.must(`String(document.querySelectorAll('b').length)`); n != "0" {
		t.Errorf("%s names came out as markup:\n%s", n, b.must(`[...document.querySelectorAll('b')].map((e) => e.parentElement.outerHTML).join('\n')`))
	}
	if label := b.must(`document.getElementById('scene').getAttribute('aria-label')`); !strings.Contains(label, viewer) {
		t.Errorf("the scene is labelled %q; want the hero's name as typed", label)
	}
}
