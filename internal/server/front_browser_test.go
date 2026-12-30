//go:build browser

package server

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// The front page leads into the world, on a desktop and a phone, and so does the
// page for an address with nothing at it.
func TestBrowserFront(t *testing.T) {
	pw := newPlayWorld(t, "Bob")
	b := openTab(startChrome(t), t, pw)
	open := func(path string) {
		t.Helper()
		if err := chromedp.Do(b.ctx, chromedp.Navigate(pw.web.URL+path)); err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
	}
	follow := func(text, to string) {
		t.Helper()
		b.must(`[...document.querySelectorAll('a')].find((a) => a.innerText.trim() === '` + text + `').click(), ''`)
		b.until("the page "+text+" leads to", `location.pathname + location.hash === '`+to+`'`)
	}
	for _, size := range []string{"desktop", "phone"} {
		if size == "phone" {
			b.phone()
		}
		open("/")
		b.until("the picture", `(() => { const i = document.querySelector('.picture'); return i.complete && i.naturalWidth > 0; })()`)
		if size == "phone" {
			b.fits("the front page")
		}
		follow("How to play", "/w/default/#help")
		open("/")
		follow("See the realm", "/w/default/")
		b.until("the play page", `!!document.getElementById('scene')`)
		follow("questwright", "/")
	}
	pw.live(true)
	open("/w/default/") // the front page itself may not fetch anything
	b.until("the stream being live", `fetch('/').then((r) => r.text()).then((s) => { window.__front = s; }), (window.__front || '').includes('Live now')`)

	open("/play")
	b.fits("the page for nothing")
	follow("Go to the front page", "/")
	b.mu.Lock()
	b.errs = slices.DeleteFunc(b.errs, func(e string) bool { return strings.Contains(e, "404") && strings.HasSuffix(e, "/play") }) // as it should be
	b.mu.Unlock()
}

// In a world several streamers share, the play page links to the ones who are live, by
// name. Everyone else who's live and listed is under it.
func TestBrowserLiveStreams(t *testing.T) {
	r := newStudio(t, func(c *Config) { c.Network.Enrollment = "open" })
	startServer(t, r.Server)
	for _, c := range []struct{ who, world string }{{"1 Ann", "shared"}, {"2 Bob", "shared"}, {"3 Cat", "own"}} {
		who := r.browser().signIn("twitch", c.who)
		p := who.post("/studio/connect", "platform", "twitch", "world", c.world, "listed", "1")
		who.get("/studio/callback?code=" + strings.ReplaceAll(c.who, " ", "+") + "&state=" + stateOf(p))
	}
	r.hub("tw").Live("ann", true)
	r.hub("tw").Live("cat", true)
	b := openTab(startChrome(t), t, &playWorld{web: r.web})
	b.phone()
	open := func(path string) {
		t.Helper()
		if err := chromedp.Do(b.ctx, chromedp.Navigate("about:blank"), chromedp.Navigate(r.web.URL+path)); err != nil {
			t.Fatal(err)
		}
	}
	open("/w/everyone/")
	b.sees("others", "Cat on Twitch")
	b.sees("watch", "Watch Ann on Twitch")
	if got := b.must(`document.getElementById('watch').innerText + document.getElementById('others').innerText`); strings.Contains(got, "Bob") || strings.Count(got, "Ann") != 1 {
		t.Errorf("the page links to %q; want Ann once, Cat, and not Bob, who isn't live", got)
	}
	b.fits("the play page")
	open("/w/everyone/#help")
	b.sees("page-body", "type it in the stream chat")
	must(t, r.SetPageOnly(t.Context(), "tw", "cat", true)) // hers has nowhere to type it
	open("/w/cat/#help")
	b.sees("page-body", "There's no bot in this stream's chat")
	open("/")
	b.sees("live", "Ann on Twitch")
	b.sees("live", "plays in the shared realm")
	b.sees("live", "plays in cat")
	b.fits("the front page")
	if dir := os.Getenv("QUESTWRIGHT_SHOTS"); dir != "" { // to look at
		for name, path := range map[string]string{"live-front": "/", "live-play": "/w/everyone/"} {
			open(path)
			b.until(path, `document.body.innerText.includes('Cat on Twitch')`)
			img, err := chromedp.Run(b.ctx, chromedp.FullScreenshot(100))
			must(t, err)
			must(t, os.WriteFile(filepath.Join(dir, name+".png"), img, 0o600))
		}
	}
}

// TestBrowserFrontPicture draws the front page's pictures, a wide one and one for
// phones, with the play page's own art. Run it after the art changes:
//
//	QUESTWRIGHT_PICTURES=$PWD/internal/front go test -tags browser -run TestBrowserFrontPicture ./internal/server
func TestBrowserFrontPicture(t *testing.T) {
	out := os.Getenv("QUESTWRIGHT_PICTURES")
	if out == "" {
		t.Skip("only when asked: it writes files")
	}
	b := openTab(startChrome(t), t, newPlayWorld(t, "Bob"))
	for name, size := range map[string]string{"raid.png": "width:1080px;height:450px", "raid-narrow.png": "width:640px;height:440px"} {
		b.must(`window.__picture = '', (async () => {
		const { TopDown } = await import('./static/topdown.js'), { loadSprites } = await import('./static/sprites.js'), { Raid } = await import('./static/raid.js');
		const sprites = await loadSprites(), c = document.createElement('canvas');
		c.style.cssText = 'position:fixed;left:0;top:0;` + size + `';
		document.body.append(c);
		const v = new TopDown(c, sprites, { towns: [], size: 500 });
		v.stop();
		v.resize();
		const party = [['fighter', 'human'], ['wizard', 'elf'], ['ranger', 'halfling'], ['cleric', 'dwarf'], ['rogue', 'tiefling'], ['bard', 'half-orc']]
			.map(([cls, race], i) => ({ key: 'hero' + i, cls, race }));
		const s = v.show = new Raid(sprites, { name: 'Old Frostbite, the Snowman Who Stayed', biome: 'mountain', hp: 2140, max_hp: 9000 }, party, false);
		s.step(s.end - 0.3);
		v.labels = [];
		v.draw();
		window.__picture = c.toDataURL('image/png');
		c.remove();
	})().catch((e) => { window.__picture = String(e.stack || e); }), ''`)
		b.until("the picture", `!!window.__picture`)
		data, ok := strings.CutPrefix(b.must(`window.__picture`), "data:image/png;base64,")
		if !ok {
			t.Fatal(data)
		}
		img, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, name), img, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
