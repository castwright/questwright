package studio

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/castwright/questwright/internal/connections"
)

// Someone who leaves was promised that the platform cancels the access they gave.
// That can't be part of the change itself: the platform could be slow, or down.
// So a change that takes channels out leaves behind what it owes, and that's
// crossed off once the platform has been asked. Whoever left has it done while
// they wait. Run does the rest: whatever a failure or a restart got in the way of,
// and platforms that didn't answer.

const (
	revokeEvery = time.Hour      // between tries at a platform that won't
	revokeFor   = 24 * time.Hour // and then we give up: they may have done it themselves
	owedLabel   = "questwright studio revoke"
)

// owed is a channel that's out, and the grant that's still to be cancelled.
type owed struct {
	ID      string    `json:"id"`
	Channel Channel   `json:"channel"`
	Grant   string    `json:"grant"`          // sealed
	Since   time.Time `json:"since,omitzero"` // when the platform first didn't take it
}

func (s *Service) owe(c Channel, t connections.Token) (owed, error) {
	w := owed{ID: rand.Text(), Channel: c}
	return w, s.seal(&w, t)
}

func (s *Service) seal(w *owed, t connections.Token) error {
	plain, err := json.Marshal(t)
	if err == nil {
		w.Grant = s.sealer.Seal(plain, owedLabel)
	}
	return err
}

func (s *Service) unseal(w owed) (t connections.Token, err error) {
	plain, err := s.sealer.Open(w.Grant, owedLabel)
	if err == nil {
		err = json.Unmarshal(plain, &t)
	}
	return t, err
}

// goner is a channel that's out, and what came of cancelling its grant.
type goner struct {
	Channel
	went outcome
}

// take marks these as being cancelled, so nobody else tries as well. Pass them to
// cancel after the turn.
func (s *Service) take(ws []owed) {
	for _, w := range ws {
		s.taken.Store(w.ID, true)
		s.gone[w.Channel.ident()] = goner{Channel: w.Channel}
		s.cancels.begin(w.Channel.ident())
	}
}

func (s *Service) isTaken(w owed) bool {
	_, ok := s.taken.Load(w.ID)
	return ok
}

// owing takes whatever nobody's cancelling yet and which wants. Call it in a turn.
func (s *Service) owing(which func(owed) bool) []owed {
	ws := slices.DeleteFunc(slices.Clone(s.st.Owed), func(w owed) bool { return s.isTaken(w) || !which(w) })
	s.take(ws)
	return ws
}

// outcome is what came of asking a platform to cancel a grant.
type outcome int

const (
	refused   outcome = iota // or it couldn't be asked. Try again later
	cancelled                // it's done
	spared                   // it'd have cancelled something else here too, so we didn't ask
)

// cancel has the platforms take grants back, and says how each of them went, by
// owed.ID. If ctx is a request's, take the cancelling off it first: the browser
// may be gone.
func (s *Service) cancel(ctx context.Context, ws []owed) map[string]outcome {
	went := map[string]outcome{}
	if len(ws) == 0 {
		return went
	}
	ws = slices.Clone(ws) // cancelOne changes them
	defer func() {        // even if crossOff never got a turn, or nobody would try these again
		for _, w := range ws {
			s.taken.Delete(w.ID)
		}
	}()
	for i := range ws {
		went[ws[i].ID] = s.cancelOne(ctx, &ws[i])
		s.cancels.end(ws[i].Channel.ident())
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer stop()
	if err := s.crossOff(ctx, ws, went); err != nil {
		s.c.Log.Warn("studio: couldn't note which grants were cancelled; asking the platform again later", "err", err)
	}
	return went
}

func (s *Service) cancelOne(ctx context.Context, w *owed) outcome {
	log := s.c.Log.With("platform", w.Channel.Platform, "channel", w.Channel.Name)
	t, err := s.unseal(*w)
	if err != nil {
		log.Warn("studio: a grant to cancel can't be read", "err", err)
		return refused
	}
	p, ok := s.platform(w.Channel.Platform)
	if !ok {
		return refused
	}
	if p.Type == "youtube" {
		// Google cancels everything this person allowed us, not just the one grant.
		ctx, stop := context.WithTimeout(ctx, revokeTimeout)
		used, err := s.c.Net.UsesYouTube(ctx, w.Channel.ID)
		stop()
		switch {
		case err != nil:
			log.Warn("studio: can't tell if something else here uses this channel, so its grant isn't cancelled yet", "err", err)
			return refused
		case used:
			log.Info("studio: something else here uses this channel, so Google wasn't asked to cancel its grant")
			return spared
		}
	}
	if !s.revoke(ctx, p, t, func(fresh connections.Token) { s.renew(ctx, w, fresh) }) {
		return refused
	}
	return cancelled
}

// renew swaps the grant in w for a fresh one, here and in the store. The old one
// may have stopped working when we got this. If the store won't have it, crossOff
// tries again.
func (s *Service) renew(ctx context.Context, w *owed, fresh connections.Token) {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer stop()
	err := s.seal(w, fresh)
	if err == nil {
		err = s.saveGrant(ctx, *w)
	}
	if err != nil {
		s.c.Log.Warn("studio: couldn't save the new token for a grant that's to be cancelled", "platform", w.Channel.Platform, "channel", w.Channel.Name, "err", err)
	}
}

func (s *Service) saveGrant(ctx context.Context, w owed) error {
	free, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer free()
	next := s.st.clone()
	for i := range next.Owed {
		if next.Owed[i].ID == w.ID {
			next.Owed[i].Grant = w.Grant
		}
	}
	return s.save(ctx, next)
}

// crossOff forgets the ones that are done, and the ones that never will be.
func (s *Service) crossOff(ctx context.Context, ws []owed, went map[string]outcome) error {
	free, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer free()
	now := s.c.Now().UTC()
	next := s.st.clone()
	next.Owed = next.Owed[:0:0]
	for _, w := range s.st.Owed {
		i := slices.IndexFunc(ws, func(tried owed) bool { return tried.ID == w.ID })
		if i < 0 {
			next.Owed = append(next.Owed, w)
			continue
		}
		w.Grant = ws[i].Grant // it may be a newer one
		s.gone[w.Channel.ident()] = goner{Channel: w.Channel, went: went[w.ID]}
		if went[w.ID] != refused {
			continue
		}
		s.tried[w.ID] = true
		if w.Since.IsZero() {
			w.Since = now
		}
		if now.Sub(w.Since) >= revokeFor {
			s.c.Log.Warn("studio: giving up on cancelling a grant on the platform", "platform", w.Channel.Platform, "channel", w.Channel.Name)
			continue
		}
		next.Owed = append(next.Owed, w)
	}
	return s.save(ctx, next)
}

// Run cancels the grants nobody's waiting for, until ctx is done.
func (s *Service) Run(ctx context.Context) {
	round := func(again bool) {
		var ws []owed
		err := s.inTurn(ctx, func(context.Context) error {
			ws = s.owing(func(w owed) bool { return again || !s.tried[w.ID] })
			return nil
		})
		if err != nil && ctx.Err() == nil {
			s.c.Log.Error("studio: a change still isn't finished", "err", err)
		}
		s.cancel(ctx, ws)
	}
	t := time.NewTicker(revokeEvery)
	defer t.Stop()
	round(true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			round(false)
		case <-t.C:
			round(true)
		}
	}
}

// cancels knows whose grants are being taken back. Google takes back everything
// someone granted us at once, so a new grant that's issued before that's over goes
// with the old.
type cancels struct {
	mu    sync.Mutex
	clock int            // counts the ones that have ended
	open  map[string]int // identity → how many are going on
	ended map[string]int // identity → the clock when its last one ended
}

func (c *cancels) begin(ident string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open, c.ended = map[string]int{}, map[string]int{}
	}
	c.open[ident]++
}

func (c *cancels) end(ident string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clock++
	c.ended[ident] = c.clock
	if c.open[ident]--; c.open[ident] == 0 {
		delete(c.open, ident)
	}
}

// now is for since.
func (c *cancels) now() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.clock
}

// since reports whether any of ident's were going on at any point after then.
func (c *cancels) since(ident string, then int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.open[ident] > 0 || c.ended[ident] > then
}
