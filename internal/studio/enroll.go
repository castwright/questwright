package studio

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/login"
)

// Joining and leaving each take several writes: a grant, a world or a channel in
// one, an invite. So what's about to happen is written down first, as an op, and
// crossed off at the end. finish looks at how far an op got and either completes
// it or undoes it. That's how a change ends when all goes well, how it's rolled
// back when something fails, and what happens at the next start, or the next
// change, if the server stopped or the store went away in the middle.

const (
	stateKey     = "studio:state"
	stateVersion = 1
)

// state is what's stored under stateKey.
type state struct {
	Version int      `json:"version"`
	Invites []invite `json:"invites,omitempty"`
	Open    []op     `json:"open,omitempty"` // changes that aren't finished
}

const (
	joining = "join"
	leaving = "leave"
)

// op is one change.
type op struct {
	Kind    string `json:"kind"`
	Account string `json:"account"`
	World   string `json:"world"` // joining: where to. leaving: where from

	// joining
	Channel  Channel   `json:"channel,omitzero"`
	Was      []Channel `json:"was,omitempty"` // the same streamer's channel before: another world, or an old name
	NewWorld bool      `json:"new_world,omitempty"`
	Invite   string    `json:"invite,omitempty"` // the code's hash. It's spoken for while the op is open

	// leaving
	Gone []Channel `json:"gone,omitempty"`
	Drop bool      `json:"drop,omitempty"` // the world goes too
}

func (s *Service) load(ctx context.Context) error {
	blob, err := s.c.Store.GetStr(ctx, stateKey)
	if err != nil {
		return fmt.Errorf("studio: can't read the invites: %w", err)
	}
	if blob == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(blob), &s.st); err != nil {
		return fmt.Errorf("studio: can't read the invites: %w", err)
	}
	if s.st.Version != stateVersion {
		return fmt.Errorf("studio: the stored invites are version %d and this server reads %d: run the version that wrote them", s.st.Version, stateVersion)
	}
	return nil
}

// save stores next and then remembers it. If that fails, what we remember is
// still what was there before.
func (s *Service) save(ctx context.Context, next state) error {
	next.Version = stateVersion
	blob, err := json.Marshal(next)
	if err != nil {
		return err
	}
	if err := s.c.Store.SetStr(ctx, stateKey, string(blob)); err != nil {
		return fmt.Errorf("saving the studio's state: %w", err)
	}
	s.st = next
	return nil
}

func (st state) clone() state {
	st.Invites, st.Open = slices.Clone(st.Invites), slices.Clone(st.Open)
	return st
}

// begin writes o down. Nothing else is open: inTurn saw to that.
func (s *Service) begin(ctx context.Context, o op) error {
	next := s.st.clone()
	next.Open = append(next.Open, o)
	return s.save(ctx, next)
}

// settle finishes whatever is open.
func (s *Service) settle(ctx context.Context) error {
	for len(s.st.Open) > 0 {
		if _, err := s.finish(ctx, s.st.Open[0]); err != nil {
			return err
		}
	}
	return nil
}

// finish completes or undoes o, the first open op, and crosses it off.
// done is false if it was undone. It can be run again if it fails.
func (s *Service) finish(ctx context.Context, o op) (done bool, err error) {
	next := s.st.clone()
	next.Open = next.Open[1:]
	if o.Kind == leaving {
		if err := s.finishLeaving(ctx, o); err != nil {
			return false, err
		}
		return true, s.save(ctx, next)
	}
	at, bound := s.c.Net.Channel(o.Channel.Adapter, o.Channel.Name)
	done = bound && at.ID == o.Channel.ID && at.World == o.World
	if done {
		for _, was := range o.Was {
			if err := s.dropGrant(ctx, was); err != nil { // still in use if only the world changed
				return true, err
			}
			if err := s.tidy(ctx, was.World, o.Account); err != nil {
				return true, err
			}
		}
		if i := slices.IndexFunc(next.Invites, func(v invite) bool { return o.Invite != "" && v.Hash == o.Invite }); i >= 0 {
			next.Invites[i].Used = s.c.Now().UTC()
			next.Invites[i].UsedBy = o.Channel.Title + " on " + login.Title(o.Channel.Platform)
		}
		return true, s.save(ctx, next)
	}
	if w, ok := s.world(o.World); ok && o.NewWorld && w.Founder == o.Channel.ident() { // not one whose ID we wanted
		if err := s.tidy(ctx, o.World, o.Account); err != nil {
			return false, err
		}
	}
	if err := s.dropGrant(ctx, o.Channel); err != nil {
		return false, err
	}
	return false, s.save(ctx, next)
}

func (s *Service) finishLeaving(ctx context.Context, o op) error {
	if _, ok := s.world(o.World); ok && o.Drop {
		if err := s.c.Net.RemoveWorld(ctx, o.World); err != nil {
			return err
		}
	}
	for _, c := range o.Gone {
		if at, ok := s.c.Net.Channel(c.Adapter, c.Name); ok && at.ID == c.ID && at.World == o.World {
			if err := s.c.Net.Unbind(ctx, at); err != nil {
				return err
			}
		}
		if err := s.dropGrant(ctx, c); err != nil {
			return err
		}
	}
	return s.tidy(ctx, o.World, o.Account)
}

// dropGrant forgets a channel's grant unless the channel is playing.
func (s *Service) dropGrant(ctx context.Context, c Channel) error {
	if _, bound := s.c.Net.Channel(c.Adapter, c.Name); bound {
		return nil
	}
	return s.c.Net.DeleteGrant(ctx, c.Adapter, c.Name)
}

// tidy cleans up a world acct just left: one made for a streamer goes with its
// last channel, and a stream token goes with its maker's.
func (s *Service) tidy(ctx context.Context, id, acct string) error {
	w, ok := s.world(id)
	if !ok || w.FromConfig {
		return nil
	}
	if w.Founder != "" && len(w.Channels) == 0 {
		return s.c.Net.RemoveWorld(ctx, id)
	}
	if !s.holds(ctx, acct).in(id) {
		return s.c.Net.DeleteStreamToken(ctx, id, acct)
	}
	return nil
}

func (s *Service) world(id string) (World, bool) {
	ws := s.c.Net.Worlds()
	i := slices.IndexFunc(ws, func(w World) bool { return w.ID == id })
	if i < 0 {
		return World{}, false
	}
	return ws[i], true
}

var (
	operators = &problem{status: http.StatusConflict, title: "Already set up", detail: "Whoever runs this server has that channel in their config. Ask them about it."}
	full      = &problem{status: http.StatusConflict, title: "No room for another world", detail: "This network has all the worlds it takes right now. You can still join the shared one."}
)

// enroll makes c play for the account in why. c and grant are the platform's
// word: this is where the account has to match it.
func (s *Service) enroll(ctx context.Context, why purpose, c Channel, grant connections.Token) error {
	return s.inTurn(ctx, func(ctx context.Context) error {
		// The account that holds the channel's identity runs the channel, so it has
		// to be this one. Otherwise they'd connect it for somebody else.
		if s.c.Net.Holder(ctx, c.ident()) != why.Account {
			return linkFirst(c.Platform)
		}
		h := s.holds(ctx, why.Account)
		o := op{Kind: joining, Account: why.Account, Channel: c}
		if s.c.Enrollment == Invite && !h.member() {
			if err := s.checkInvite(why.Invite); err != nil {
				return err
			}
			o.Invite = why.Invite
		}
		var other *Channel
		for _, had := range h.channels {
			switch {
			case had.Adapter != c.Adapter:
			case had.ID == c.ID:
				o.Was = append(o.Was, had)
			default:
				other = &had
			}
		}
		if other != nil && len(o.Was) == 0 {
			return &problem{status: http.StatusConflict, title: "One channel per platform",
				detail: "You already have " + other.Title + " on " + login.Title(c.Platform) + ". Take it out first."}
		}
		at, bound := s.c.Net.Channel(c.Adapter, c.Name)
		if bound && at.ID != c.ID {
			if at.FromConfig || at.ID == "" {
				return operators
			}
			// Names get given up and taken by someone else. The platform says this
			// one is c's now, so whoever had it can't be playing there.
			if _, err := s.takeOut(ctx, s.c.Net.Holder(ctx, at.ident()), at.World, []Channel{at}, false); err != nil {
				return err
			}
		}

		var err error
		if o.World, o.NewWorld, err = s.pickWorld(ctx, why, h, c); err != nil {
			return err
		}
		return s.join(ctx, o, grant)
	})
}

// pickWorld is where c should play, and whether that has to be made first.
func (s *Service) pickWorld(ctx context.Context, why purpose, h holdings, c Channel) (id string, fresh bool, err error) {
	if !why.Own {
		return s.c.SharedWorld, false, nil
	}
	if len(h.worlds) > 0 {
		return h.worlds[0].ID, false, nil
	}
	if s.room() <= 0 {
		return "", false, full
	}
	// The one they had before still has its heroes.
	if id, err = s.c.Net.PastWorld(ctx, c.ident()); err != nil || id != "" {
		return id, true, err
	}
	return slug(c), true, nil
}

// room is how many more worlds of their own streamers can have.
func (s *Service) room() int {
	n := s.c.MaxWorlds
	for _, w := range s.c.Net.Worlds() {
		if w.Founder != "" {
			n--
		}
	}
	return n
}

const maxSlug = 24 // leaves room for a suffix in a world ID's 32

// slug is a world ID made from the channel's name.
func slug(c Channel) string {
	name := c.Name
	if c.Platform == "youtube" {
		name = c.Title // the name's an ID
	}
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
		if b.Len() == maxSlug {
			break
		}
	}
	if id := strings.Trim(b.String(), "-"); id != "" {
		return id
	}
	return c.Platform
}

// join carries out o, or leaves things as they were.
func (s *Service) join(ctx context.Context, o op, grant connections.Token) error {
	base := o.World
	for try := range 5 {
		if try > 0 {
			o.World = base + "-" + strings.ToLower(rand.Text()[:6])
		}
		err := s.tryJoin(ctx, o, grant)
		if !errors.Is(err, ErrWorldTaken) || !o.NewWorld {
			return err
		}
	}
	return fmt.Errorf("no free world ID like %s", base)
}

func (s *Service) tryJoin(ctx context.Context, o op, grant connections.Token) error {
	if err := s.begin(ctx, o); err != nil {
		return err
	}
	why := s.place(ctx, o, grant)
	done, err := s.finish(ctx, o)
	if err != nil {
		s.c.Log.Error("studio: a change isn't finished; trying again at the next one", "joining", o.Channel.Name, "err", err)
	}
	if why == nil && done {
		return nil // whatever's left to tidy up isn't their problem
	}
	return errors.Join(why, err)
}

func (s *Service) place(ctx context.Context, o op, grant connections.Token) error {
	if err := s.c.Net.PutGrant(ctx, o.Channel.Adapter, o.Channel.Name, grant); err != nil {
		return err
	}
	if o.NewWorld {
		w := World{ID: o.World, Founder: o.Channel.ident()}
		if len(o.Was) == 0 {
			w.Channels = []Channel{o.Channel}
			return s.c.Net.AddWorld(ctx, w)
		}
		if err := s.c.Net.AddWorld(ctx, w); err != nil {
			return err
		}
	}
	if len(o.Was) == 1 && o.Was[0].World == o.World && o.Was[0].Name == o.Channel.Name {
		return nil // it's there already, with a new grant
	}
	return s.c.Net.MoveChannel(ctx, o.World, o.Channel, o.Was...)
}

// takeOut unbinds channels from a world, which goes too if drop is set, and
// forgets their grants. revoked is whether every platform took its grant back.
func (s *Service) takeOut(ctx context.Context, acct, world string, cs []Channel, drop bool) (revoked bool, err error) {
	grants := make([]connections.Token, len(cs))
	for i, c := range cs {
		if grants[i], err = s.c.Net.Grant(ctx, c.Adapter, c.Name); err != nil {
			s.c.Log.Info("studio: no working grant to revoke", "platform", c.Platform, "channel", c.Name, "err", err)
		}
	}
	o := op{Kind: leaving, Account: acct, World: world, Gone: cs, Drop: drop}
	if err := s.begin(ctx, o); err != nil {
		return false, err
	}
	if _, err := s.finish(ctx, o); err != nil {
		return false, err
	}
	revoked = true
	for i, c := range cs {
		p, _ := s.platform(c.Platform)
		revoked = s.revoke(ctx, p, grants[i]) && revoked
	}
	return revoked, nil
}
