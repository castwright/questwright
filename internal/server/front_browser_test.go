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
