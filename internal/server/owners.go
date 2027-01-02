package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/internal/live"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/studio"
	"github.com/castwright/questwright/store"
)

// Who owns what
//
// A streamer proves a channel is theirs by signing in to the platform, so what's
// stored with it is the platform's ID for them, not a questwright account. Whose
// it is gets looked up when it matters: the account that identity is linked to at
// that moment. Linking two accounts, or unlinking an identity, moves the channel
// along with it and there's nothing to update. A world made for a streamer works
// the same way, through its founder.
//
// The game asks whose stream a channel is far too often to look it up each time,
// so a binding remembers the last answer. leftAccount looks again as soon as an
// identity leaves an account or two are merged, followOwners does every so often
// in case one was missed, and anything that decides what someone may see or do looks it up itself.

// ownersEvery is how often remembered owners are looked up again, and stream tokens
// that couldn't be taken out of the store are tried again.
var ownersEvery = time.Minute

// newPeople is an account front end that only looks people up. It takes a
// platform for a network, so it knows identities whatever the adapters are called.
func newPeople(base store.Store, log *slog.Logger) *account.Manager {
	m := account.New(base, nil, log)
	for typ := range login.Platforms {
		m.SetNetworkType(typ, typ)
	}
	return m
}

// Holder is the account a platform identity ("twitch|1234") is linked to, or ""
// if there's none. Both sides have to agree: an account can be
// named after an identity that has since left it.
func (s *Server) Holder(ctx context.Context, ident string) (string, error) {
	platform, id, ok := strings.Cut(ident, "|")
	if !ok || id == "" || !account.IsPlatform(platform) {
		return "", nil
	}
	// Not Resolve: that gives an identity an account to play on, and this only asks.
	acct, ok, err := s.people.CheckSession(ctx, "", ident)
	if err != nil || !ok {
		return "", err
	}
	if on, err := s.people.CheckIdentities(ctx, acct); err != nil || !slices.Contains(on, ident) {
		return "", err
	}
	return acct, nil
}

// lookUpOwner brings what b remembers up to date and returns it. It's an error if
// there's no telling right now.
func (s *Server) lookUpOwner(ctx context.Context, b *binding) (string, error) {
	if ident := b.ident(); ident != "" {
		now, err := s.Holder(ctx, ident)
		if err != nil {
			return "", err
		}
		if now != b.ownedBy() {
			b.owner.Store(&now)
		}
	}
	return b.ownedBy(), nil
}

// RefreshOwners looks up every channel's owner again.
func (s *Server) RefreshOwners(ctx context.Context) {
	for _, b := range s.topo.Load().bindings {
		_, _ = s.lookUpOwner(ctx, b) // next time, then
	}
}

func (s *Server) followOwners(ctx context.Context) {
	t := time.NewTicker(ownersEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.RefreshOwners(ctx)
			s.dropRevoked(ctx)
		}
	}
}

// StreamToken is what's kept of a token one streamer's tools use in a world.
type StreamToken struct {
	Account string    `json:"account"` // whoever made it. Links are followed from here, as they are for a session
	Hash    string    `json:"hash"`    // hex SHA-256. The token is 130 random bits, so there's nothing to slow down
	Made    time.Time `json:"made"`
	// On is who was on the account then. Any of them could have a copy, so the
	// token's no good once one has left. Tokens from before this was kept have none.
	On []string `json:"on,omitempty"`
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func (w *World) setTokens(ts []StreamToken) { w.tokens.Store(&ts) }

func (w *World) streamTokens() []StreamToken {
	if ts := w.tokens.Load(); ts != nil {
		return *ts
	}
	return nil
}

// NewStreamToken makes a token for acct's own tools in a world, in place of any
// they had. This is the only time anyone sees it. It reaches whatever acct has in
// the world when it's used, which may by then be nothing.
func (s *Server) NewStreamToken(ctx context.Context, world, acct string) (string, error) {
	return s.newStreamToken(ctx, world, acct, func(context.Context) error { return nil })
}

// newStreamToken is NewStreamToken for whoever still is about; see studio.Network.
func (s *Server) newStreamToken(ctx context.Context, world, acct string, still func(context.Context) error) (string, error) {
	if acct == "" {
		return "", errors.New("a stream token needs an account")
	}
	on, err := s.people.CheckIdentities(ctx, acct)
	if err != nil {
		return "", err
	}
	if len(on) == 0 {
		return "", studio.ErrNobody // it was merged away, or emptied, just now
	}
	if err := still(ctx); err != nil {
		return "", err
	}
	token := "qws_" + rand.Text()
	err = s.changeTokens(ctx, world, func(ts []StreamToken) []StreamToken {
		return append(s.tokensWithout(ctx, ts, acct), StreamToken{Account: acct, Hash: hashToken(token), Made: time.Now().UTC().Truncate(time.Second), On: on})
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// DeleteStreamToken forgets acct's token in a world, if they have one.
func (s *Server) DeleteStreamToken(ctx context.Context, world, acct string) error {
	if w := s.World(world); w == nil || len(s.tokensWithout(ctx, w.streamTokens(), acct)) == len(w.streamTokens()) {
		return nil
	}
	return s.changeTokens(ctx, world, func(ts []StreamToken) []StreamToken { return s.tokensWithout(ctx, ts, acct) })
}

// HasStreamToken says when acct's token in a world was made, if they have one.
func (s *Server) HasStreamToken(ctx context.Context, world, acct string) (made time.Time, ok bool) {
	if w := s.World(world); w != nil {
		for _, t := range w.streamTokens() {
			if now, _ := s.tokenFor(ctx, t); now == acct {
				return t.Made, true
			}
		}
	}
	return time.Time{}, false
}

// tokenFor is the account a token works for, or "" if it doesn't any more. It's
// an error if there's no telling right now.
func (s *Server) tokenFor(ctx context.Context, t StreamToken) (string, error) {
	if r, ok := s.revoked.Load(t.Hash); ok {
		if r.(revocation).unsure {
			return "", errUnsureToken
		}
		return "", nil
	}
	acct, err := s.people.CheckCurrent(ctx, t.Account)
	if err != nil {
		return "", err
	}
	for _, id := range t.On {
		if now, ok, err := s.people.CheckSession(ctx, "", id); err != nil || !ok || now != acct {
			return "", err
		}
	}
	return acct, nil
}

// revocation is a stream token that was stopped because someone left acct. unsure
// is when we couldn't tell if it was acct's: it's stopped until we can.
type revocation struct {
	acct   string
	unsure bool
}

var errUnsureToken = errors.New("can't tell yet if that stream token was stopped")

// revokeTokens stops acct's tokens in every world, at once. Taking them out of
// the store waits its turn in the background: this can be called from a world
// that the change being made is waiting for.
func (s *Server) revokeTokens(acct string) {
	some := false
	for _, w := range s.topo.Load().worlds {
		for _, t := range w.streamTokens() {
			now, err := s.people.CheckCurrent(context.Background(), t.Account)
			if err == nil && now != acct {
				continue
			}
			some = true
			r := revocation{acct: acct, unsure: err != nil}
			if was, ok := s.revoked.Load(t.Hash); ok && was != r {
				r.unsure = false // stopped already, or in doubt twice over
			}
			s.revoked.Store(t.Hash, r)
		}
	}
	if !some {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.dropRevoked(ctx)
	}()
}

// dropRevoked takes stopped tokens out of the store, and lets go of the ones that
// turn out to be someone else's. followOwners tries again what fails.
func (s *Server) dropRevoked(ctx context.Context) {
	var gone []string
	for _, w := range s.topo.Load().worlds {
		for _, t := range w.streamTokens() {
			v, ok := s.revoked.Load(t.Hash)
			if !ok {
				continue
			}
			if r := v.(revocation); r.unsure {
				now, err := s.people.CheckCurrent(ctx, t.Account)
				if err != nil {
					continue
				}
				if now != r.acct {
					s.revoked.CompareAndDelete(t.Hash, r)
					continue
				}
				s.revoked.Store(t.Hash, revocation{acct: r.acct})
			}
			gone = append(gone, t.Hash)
		}
	}
	if len(gone) == 0 {
		return
	}
	if err := s.dropTokens(ctx, gone); err != nil && ctx.Err() == nil {
		s.log.Error("couldn't take stopped stream tokens out of the store; trying again in a while", "err", err)
	}
}

func (s *Server) dropTokens(ctx context.Context, hashes []string) error {
	return s.inTurn(ctx, func() error {
		next := forget(s.stored, nil)
		for i := range next {
			next[i].Tokens = slices.DeleteFunc(next[i].Tokens, func(t StreamToken) bool { return slices.Contains(hashes, t.Hash) })
		}
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		t := s.topo.Load()
		for _, spec := range next {
			if w := t.byID[spec.ID]; w != nil && w.open {
				w.setTokens(spec.Tokens)
			}
		}
		return nil
	})
}

func (s *Server) tokensWithout(ctx context.Context, ts []StreamToken, acct string) []StreamToken {
	return slices.DeleteFunc(slices.Clone(ts), func(t StreamToken) bool { return s.people.Current(ctx, t.Account) == acct })
}

func (s *Server) changeTokens(ctx context.Context, world string, change func([]StreamToken) []StreamToken) error {
	return s.inTurn(ctx, func() error {
		w, err := s.topo.Load().changeable(world)
		if err != nil {
			return err
		}
		next := forget(s.stored, nil)
		i := slices.IndexFunc(next, func(o WorldSpec) bool { return o.ID == world })
		if i < 0 {
			return fmt.Errorf("world %s: %w", world, ErrNoWorld)
		}
		next[i].Tokens = change(next[i].Tokens)
		if err := s.saveWorlds(ctx, next); err != nil {
			return err
		}
		w.setTokens(next[i].Tokens)
		return nil
	})
}

// streamer is what a token's tools may see and do in w: everything, in a world
// of the streamer's own, and otherwise their own channels, the viewers in them
// and nothing about anyone else. It's an error if there's no telling right now
// whose token it is.
func (s *Server) streamer(ctx context.Context, w *World, token string) (live.Streamer, bool, error) {
	if w.streamToken != "" {
		got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(w.streamToken))
		if subtle.ConstantTimeCompare(got[:], want[:]) == 1 { // the operator's own, from the config
			mine := slices.DeleteFunc(slices.Clone(w.channels()), func(c worldChannel) bool { return !c.b.fixed })
			return s.streamerOn(ctx, w, "", mine), true, nil
		}
	}
	hash, acct := hashToken(token), ""
	for _, t := range w.streamTokens() {
		if subtle.ConstantTimeCompare([]byte(t.Hash), []byte(hash)) == 1 {
			var err error
			if acct, err = s.tokenFor(ctx, t); err != nil {
				return live.Streamer{}, false, err
			}
		}
	}
	if acct == "" {
		return live.Streamer{}, false, nil
	}
	if founder, err := s.Holder(ctx, w.founder); err != nil {
		return live.Streamer{}, false, err
	} else if founder == acct {
		return live.Streamer{Key: acct, Online: w.Game.Online, Chatters: w.chatters, Tip: w.tip,
			GoingLive: func() int { return s.goingLive(w.channels()) }}, true, nil
	}
	var mine []worldChannel
	for _, c := range w.channels() {
		// Look up the ones we think are theirs. That's also what stops the game
		// counting one that isn't any more as part of their stream.
		if c.b.ownedBy() != acct {
			continue
		}
		now, err := s.lookUpOwner(ctx, c.b)
		if err != nil {
			return live.Streamer{}, false, err
		}
		if now == acct {
			mine = append(mine, c)
		}
	}
	if len(mine) == 0 {
		return live.Streamer{}, false, nil
	}
	return s.streamerOn(ctx, w, acct, mine), true, nil
}

// streamerOn is the streamer whose channels in w are mine.
func (s *Server) streamerOn(ctx context.Context, w *World, key string, mine []worldChannel) live.Streamer {
	among := func(network, channel string) bool {
		key := bindingKey(network, channel)
		return slices.ContainsFunc(mine, func(c worldChannel) bool { return c.key == key })
	}
	viewers := func() []string {
		listed := w.listedIn(mine)
		return w.Game.OnlineIn(func(who, network, channel string) bool {
			return among(network, channel) || slices.ContainsFunc(listed[who], func(in string) bool { return among(network, in) })
		}, func(hero string) bool { return w.inChatOn(ctx, hero, mine) })
	}
	return live.Streamer{
		Key: key, Online: viewers,
		Chatters: func(ctx context.Context, key string) []live.Chatter { return w.chattersOn(ctx, key, mine) },
		Tip:      func(cents int64) bool { return w.tipAmong(mine, viewers(), cents) },

		GoingLive: func() int { return s.goingLive(mine) },
	}
}
