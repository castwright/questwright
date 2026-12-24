//go:build browser

package server

import (
	"context"
	"testing"

	"github.com/chromedp/chromedp"
)

// A streamer signs up on a phone, in a real Chrome. That's
// the only thing that holds a form's redirects to the page's
// Content-Security-Policy.
func TestBrowserStudio(t *testing.T) {
	r := newStudio(t)
	chrome, stop := chromedp.NewContext(context.Background())
	t.Cleanup(stop)
	if err := chromedp.Do(chrome); err != nil {
		t.Fatalf("start Chrome (these tests need Chrome or Chromium installed): %v", err)
	}
	b := openTab(chrome, t, &playWorld{web: r.web})
	b.phone()
	open := func(path string) {
		t.Helper()
		if err := chromedp.Do(b.ctx, chromedp.Navigate(r.web.URL+path)); err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
	}
	says := func(what string) {
		t.Helper()
		b.until(what, `document.body.innerText.includes(`+"`"+what+"`"+`)`)
		b.fits(what)
	}
	press := func(button string) {
		t.Helper()
		b.must("(() => { for (const d of document.querySelectorAll('details')) d.open = true;" +
			"[...document.querySelectorAll('button, a.btn')].find((e) => e.innerText === `" + button + "`).click(); return '' })()")
	}

	open("/studio/invites")
	b.must(`document.querySelector('[name=admin]').value = 'let-me-in'`)
	press("Continue")
	says("None yet.")
	b.must(`document.querySelector('[name=note]').value = 'Ann, from the Tuesday raid train'`)
	press("Make a code")
	says("Copy it now.")
	code := b.must(`document.querySelector('.once code').innerText`)

	r.at.set(func() { r.at.person = "1 Ann" })
	open("/studio")
	says("Bring your stream")
	press("Twitch")
	says("Ann's studio")
	b.must(`document.querySelector('[name=invite]').value = '` + code + `'`)
	b.must(`(document.querySelector('[value=own]').checked = true, '')`)
	press("Connect your Twitch channel")
	says("Your world: ann")
	b.must(`(document.querySelector('[name=strict]').checked = true, '')`)
	press("Save")
	says("Saved.")
	if !r.studio0("ann").Strict {
		t.Error("the setting didn't take")
	}
	press("Make a token")
	says("Your stream token")
	open("/studio")
	press("Take Ann out")
	says("Ann is out")
	r.consistent("left")
}
