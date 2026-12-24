package server

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/live"
)

// minStreamToken catches a placeholder left in the environment.
const minStreamToken = 16

// Twitch logins get renamed and then taken by someone else, so both ways are
// kept: a login only counts for the user who chatted under it last.
func chatLoginKey(user string) string   { return "overlay:login:" + user }
func loginOwnerKey(login string) string { return "overlay:owner:" + login }

// setupOverlay reads the world's stream token, if it has one, and gets ready
// to say which chatters its heroes are.
func (w *World) setupOverlay(wc WorldConfig, taken map[string]string) error {
	if wc.StreamTokenEnv == "" {
		return nil
	}
	token := os.Getenv(wc.StreamTokenEnv)
	if len(token) < minStreamToken {
		return fmt.Errorf("world %s: %s is empty or under %d characters: set a long random stream token", wc.ID, wc.StreamTokenEnv, minStreamToken)
	}
	if other, ok := taken[token]; ok {
		return fmt.Errorf("world %s: %s holds the same stream token as world %s: give each world its own", wc.ID, wc.StreamTokenEnv, other)
	}
	taken[token] = wc.ID
	w.streamToken = token
	return nil
}

// sawLogin remembers the login a Twitch user chats under. It comes from chat
// and nowhere else: the name a viewer signs in with on the web isn't one.
func (w *World) sawLogin(msg chat.Message) {
	if w.streamToken == "" && w.fixed || msg.Account == "" || msg.Nick == "" || w.netPlatform[msg.Network] != "twitch" {
		return
	}
	ctx, login := context.Background(), strings.ToLower(msg.Nick)
	if old, _ := w.Store.GetStr(ctx, chatLoginKey(msg.Account)); old != login {
		_ = w.Store.SetStr(ctx, chatLoginKey(msg.Account), login)
	}
	if old, _ := w.Store.GetStr(ctx, loginOwnerKey(login)); old != msg.Account {
		_ = w.Store.SetStr(ctx, loginOwnerKey(login), msg.Account)
	}
}

// chatters is who a hero is in this world's own chats. Identities on platforms
// the world isn't bound to are left out: they're none of the streamer's
// business.
func (w *World) chatters(ctx context.Context, key string) []live.Chatter {
	return w.chattersOn(ctx, key, w.channels())
}

// identities is everyone a hero is.
func (w *World) identities(ctx context.Context, key string) []string {
	ids := w.accounts.Identities(ctx, key)
	if len(ids) == 0 && w.accounts.Current(ctx, key) == key {
		return []string{key} // never linked: the key is the identity
	}
	return ids
}

// inChatOn reports whether Twitch lists a hero in one of these channels' chats. It
// only knows in a strict world: elsewhere, being on that list puts them online.
func (w *World) inChatOn(ctx context.Context, key string, cs []worldChannel) bool {
	if w.watch == nil || !w.watch.strict.Load() {
		return false
	}
	for _, id := range w.identities(ctx, key) {
		user, ok := strings.CutPrefix(id, "twitch|")
		if ok && slices.ContainsFunc(w.watch.chattingIn(user), func(in worldChannel) bool {
			return slices.ContainsFunc(cs, func(c worldChannel) bool { return c.key == in.key })
		}) {
			return true
		}
	}
	return false
}

// chattersOn is chatters for someone who may only know about these channels.
func (w *World) chattersOn(ctx context.Context, key string, bound []worldChannel) []live.Chatter {
	ids := w.identities(ctx, key)
	var out []live.Chatter
	for _, id := range ids {
		platform, user, ok := strings.Cut(id, "|")
		if !ok || !account.IsPlatform(platform) ||
			!slices.ContainsFunc(bound, func(c worldChannel) bool { return c.platform == platform }) {
			continue
		}
		c := live.Chatter{Platform: platform, UserID: user}
		if platform == "twitch" {
			login, _ := w.Store.GetStr(ctx, chatLoginKey(user))
			if owner, _ := w.Store.GetStr(ctx, loginOwnerKey(login)); login != "" && owner == user {
				c.Login = login
			}
		}
		out = append(out, c)
	}
	return out
}

// tip gives one online hero a hand. Nobody picks which: a tip only carries a
// name its donor typed.
func (w *World) tip(cents int64) bool { return w.Game.StreamEvent(tipOn(w.channels(), cents)) }

// tipAmong is tip for the streamer with these channels, whose viewers these are.
func (w *World) tipAmong(cs []worldChannel, viewers []string, cents int64) bool {
	return w.Game.StreamEventAmong(tipOn(cs, cents), viewers)
}

// tipOn is a tip whose news goes to the first of these channels.
func tipOn(cs []worldChannel, cents int64) game.StreamEvent {
	var home worldChannel
	if len(cs) > 0 {
		home = cs[0]
	}
	return game.StreamEvent{Kind: game.Tip, Network: home.network, Channel: home.channel, Amount: cents}
}
