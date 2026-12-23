package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/chat"
	"github.com/castwright/questwright/game"
	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/store"
)

// minStreamToken catches a placeholder left in the environment.
const minStreamToken = 16

// overlayIDKey is where a world keeps the secret its overlay IDs are hashed
// with. It's stored so the IDs survive a restart.
const overlayIDKey = "overlay:idkey"

// Twitch logins get renamed and then taken by someone else, so both ways are
// kept: a login only counts for the user who chatted under it last.
func chatLoginKey(user string) string   { return "overlay:login:" + user }
func loginOwnerKey(login string) string { return "overlay:owner:" + login }

// setupOverlay reads the world's stream token, if it has one, and gets ready
// to say which chatters its heroes are.
func (w *World) setupOverlay(wc WorldConfig, platforms map[string]string, taken map[string]string) error {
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
	key, err := loadIDKey(context.Background(), w.Store)
	if err != nil {
		return fmt.Errorf("world %s: overlay key: %w", wc.ID, err)
	}
	w.streamToken, w.idKey = token, key
	w.netPlatform, w.boundTo = platforms, map[string]bool{}
	if len(wc.Channels) > 0 {
		w.home = wc.Channels[0]
	}
	for _, b := range wc.Channels {
		w.boundTo[platforms[b.Network]] = true
	}
	return nil
}

func loadIDKey(ctx context.Context, st store.Store) ([]byte, error) {
	enc, err := st.GetStr(ctx, overlayIDKey)
	if err != nil {
		return nil, err
	}
	if enc != "" {
		return base64.StdEncoding.DecodeString(enc)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, st.SetStr(ctx, overlayIDKey, base64.StdEncoding.EncodeToString(key))
}

// sawLogin remembers the login a Twitch user chats under. It comes from chat
// and nowhere else: the name a viewer signs in with on the web isn't one.
func (w *World) sawLogin(msg chat.Message) {
	if w.streamToken == "" || msg.Account == "" || msg.Nick == "" || w.netPlatform[msg.Network] != "twitch" {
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
	ids := w.accounts.Identities(ctx, key)
	if len(ids) == 0 && w.accounts.Current(ctx, key) == key {
		ids = []string{key} // never linked: the key is the identity
	}
	var out []live.Chatter
	for _, id := range ids {
		platform, user, ok := strings.Cut(id, "|")
		if !ok || !account.IsPlatform(platform) || !w.boundTo[platform] {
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
func (w *World) tip(cents int64) bool {
	return w.Game.StreamEvent(game.StreamEvent{
		Kind: game.Tip, Network: w.home.Network, Channel: w.home.Channel, Amount: cents,
	})
}
