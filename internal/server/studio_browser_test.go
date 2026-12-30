//go:build browser

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// A streamer signs up on a phone, in a real Chrome. That's
// the only thing that holds a form's redirects to the page's
// Content-Security-Policy.
func TestBrowserStudio(t *testing.T) {
	// Twitch may send someone who's signed out through a login page on another
	// host, and the pages can't know which.
	var platform string
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, platform+"/twitch/authorize?"+q.URL.RawQuery, http.StatusFound)
	}))
	defer elsewhere.Close()
	authorize := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, elsewhere.URL+"/?"+q.URL.RawQuery, http.StatusFound)
	}))
	defer authorize.Close()
	r := newStudio(t, func(c *Config) {
		p := c.Connections.Providers["twitch"]
		p.AuthURL = authorize.URL + "/authorize"
		c.Connections.Providers["twitch"] = p
	})
	platform = r.at.URL
	chrome := startChrome(t)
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
	open("/")
	says("You'll need an invite code")
	press("Add it to your channel")
	says("It's invite only for now")
	press("Twitch")
	says("Ann's studio")
	b.must(`document.querySelector('[name=invite]').value = '` + code + `'`)
	b.must(`(document.querySelector('[value=own]').checked = true, '')`)
	press("Connect your Twitch channel")
	says("Over to Twitch")
	press("Continue to Twitch")
	says("Your world: ann")
	says("Type !rpg in chat to make one, or sign in at " + r.cfg().HTTP.PublicURL + "/w/ann/")
	press("Keep it out of my chat")
	says("The bot stays out of your chat.")
	says("Sign in at " + r.cfg().HTTP.PublicURL + "/w/ann/ and press \"Make my hero\"")
	if got := b.must(`document.querySelector('.paste').innerText`); strings.Contains(got, "!rpg") {
		t.Errorf("no bot, and they're to tell people %q", got)
	}
	press("Let the bot into my chat")
	says("The bot reads your chat")
	b.must(`(document.querySelector('[name=strict]').checked = true, '')`)
	press("Save")
	says("Saved.")
	if !r.studio0("ann").Strict {
		t.Error("the setting didn't take")
	}
	press("Make a token")
	says("Your stream token")
	open("/studio/invites")
	says("Who's in")
	press("Take Ann out") // by the operator
	says("Ann is out")
	press("Back to the list")
	says("Nobody's connected a channel yet.")

	r.at.set(func() { r.at.person = "UCannieannieannieanniean AnnTube" })
	open("/login")
	press("YouTube")
	says("YouTube: AnnTube")
	press("Unlink") // Twitch, which is first
	says("Unlink Twitch: Ann?")
	press("Unlink it")
	says("Twitch: Ann is on its own now.")
	r.consistent("left")
}
