package twitch

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/internal/adapter"
	"github.com/castwright/questwright/internal/adapter/pace"
)

// channelGap is how far apart two lines in one channel are. Twitch turns down a
// second one within a second, unless the bot is a moderator or VIP there. A var
// so tests can shorten it.
var channelGap = 1100 * time.Millisecond

// asBotFor is how long a channel that won't take the app's token is sent to with
// the bot's before the app's is tried again. The bot may be made a moderator
// meanwhile, and nothing tells us.
const asBotFor = time.Hour

// appAPI is Helix with the app's own token. Lines sent with it wear the Chat Bot
// badge. nil means doing without: the badge isn't worth stopping for.
func (r *connection) appAPI(ctx context.Context) (*helix, oauth2.TokenSource) {
	ts, err := r.hub.AppToken(ctx)
	var app identity
	if err == nil {
		app, err = validate(ctx, r.a.http, r.a.cfg.IDURL, ts)
	}
	if err != nil {
		if ctx.Err() == nil {
			r.a.log.Warn("no app token, so the bot's lines won't have the Chat Bot badge", "err", err)
		}
		return nil, nil
	}
	return &helix{http: r.a.http, apiURL: r.a.cfg.APIURL, idURL: r.a.cfg.IDURL, clientID: app.ClientID, tokens: ts}, ts
}

// keepApp swaps the app's token for a new one if it stops validating. Without one
// the bot sends with its own.
func (r *connection) keepApp(ctx context.Context, app *atomic.Pointer[helix], ts oauth2.TokenSource) {
	for ts != nil && r.a.revalidate(ctx, ts) != nil {
		var api *helix
		api, ts = r.appAPI(ctx)
		app.Store(api)
	}
}

// sendLoop sends queued lines as the bot, paced under Twitch's chat limits. app
// holds nil when there's no app token.
func (a *Adapter) sendLoop(ctx context.Context, hub adapter.Hub, app *atomic.Pointer[helix], bot *helix, botID string) {
	lim := pace.New(a.cfg.Rate.Burst, a.cfg.Rate.PerSecond, time.Now)
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-a.out:
			c := a.channel(m.channel)
			if c == nil {
				a.log.Warn("send to a channel this adapter isn't in", "channel", m.channel)
				continue
			}
			if !lim.Wait(ctx) || !sleep(ctx, time.Until(c.free)) {
				return
			}
			if hub.PageOnly(c.login) {
				continue // since it was queued
			}
			err := a.post(ctx, app.Load(), bot, c, botID, clip(m.text))
			c.free = time.Now().Add(channelGap)
			if err != nil && ctx.Err() == nil {
				a.log.Warn("send failed", "channel", m.channel, "err", err)
			}
		}
	}
}

// post sends one line with the app's token, or with the bot's in a channel that
// hasn't let the app in: no channel:bot grant, and the bot isn't a moderator.
func (a *Adapter) post(ctx context.Context, app, bot *helix, c *channel, botID, text string) error {
	c.mu.Lock()
	asBot := app == nil || time.Now().Before(c.asBotUntil)
	c.mu.Unlock()
	if !asBot {
		err := app.send(ctx, c.id, botID, text)
		if !turnedDown(err) {
			return err
		}
		a.log.Info("Twitch won't take the app's token here, so no Chat Bot badge: connect the channel at /connect, or make the bot a moderator",
			"channel", c.login, "err", err)
		c.mu.Lock()
		c.asBotUntil = time.Now().Add(asBotFor)
		c.mu.Unlock()
	}
	return bot.send(ctx, c.id, botID, text)
}

// turnedDown reports whether err is about the token, which means the line
// surely wasn't sent. Anything less certain isn't sent twice.
func turnedDown(err error) bool {
	var ae *apiError
	var re *oauth2.RetrieveError
	return errors.As(err, &re) || errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden)
}

// sleep waits for d. It returns false if ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return ctx.Err() == nil
	}
}
