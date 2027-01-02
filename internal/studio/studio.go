// Package studio is where streamers join a hosted network without anyone
// editing a config file.
//
//	GET  /studio               what you have here, and the forms to change it
//	POST /studio/connect       a link to the platform, to grant access to a channel
//	GET  /studio/callback      ← the platform; the channel starts playing
//	POST /studio/leave         take a channel out
//	POST /studio/world         change your own world's settings
//	POST /studio/world/remove  remove it, and everything playing in it
//	POST /studio/token         a new stream token, shown once
//	     /studio/invites       the operator's page: invite codes, and who's in; see invites.go
//
// Nobody types which channel is theirs. It comes from the platform, asked with
// the grant it just issued, and it's kept as the platform's own ID for whoever
// owns it. A signed-in account runs a channel, or a world made for one, for as
// long as that platform identity is linked to it. So a merge takes everything
// along, and unlinking the identity leaves it for whoever signs in with it next.
//
// Everything is server-rendered and works without JavaScript.
package studio

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/look"
	"github.com/castwright/questwright/internal/ratelimit"
	"github.com/castwright/questwright/store"
)

// How streamers get in.
const (
	Off    = "off"
	Invite = "invite"
	Open   = "open"
)

// ErrWorldTaken is AddWorld refusing an ID.
var ErrWorldTaken = errors.New("that world ID is taken")

// Channel is one channel playing on the network.
type Channel struct {
	Adapter, Platform string // the adapter's name and type
	Name              string // what the platform's URLs call it
	ID                string // the platform's ID for whoever owns it; "" if they never proved it
	Title             string
	World             string
	FromConfig        bool // the config's, so not ours to touch
	Listed            bool // on the list of who's live
	PageOnly          bool // no bot in its chat
}

func (c Channel) ident() string {
	if c.ID == "" {
		return ""
	}
	return c.Platform + "|" + c.ID
}

// World is one world on the network.
type World struct {
	ID                 string
	Founder            string // the platform identity it was made for; "" if it's nobody's
	FromConfig         bool   // and streamers can't join it
	AlwaysLive, Strict bool
	Channels           []Channel
}

// Network is the server, as far as the studio needs it.
type Network interface {
	// Holder is the account a platform identity is linked to right now, or "".
	Holder(ctx context.Context, ident string) (string, error)
	// Identities is every identity linked to an account.
	Identities(ctx context.Context, acct string) ([]string, error)

	Worlds() []World
	Channel(adapter, name string) (Channel, bool)
	AddWorld(ctx context.Context, w World) error      // ErrWorldTaken if the ID is
	RemoveWorld(ctx context.Context, id string) error // nil if it's gone already, or the config's
	// RemoveIfEmpty removes a world that was made for someone and has no channels,
	// even if it isn't running.
	RemoveIfEmpty(ctx context.Context, id string) error
	SetWorldRules(ctx context.Context, id string, alwaysLive, strict bool) error
	PastWorld(ctx context.Context, founder string) (id string, err error)
	// MoveChannel binds c in world and unbinds it from wherever it was, along
	// with was, all in one step.
	MoveChannel(ctx context.Context, world string, c Channel, was ...Channel) error
	SetListed(ctx context.Context, c Channel, listed bool) error
	SetPageOnly(ctx context.Context, c Channel, pageOnly bool) error
	Unbind(ctx context.Context, c Channel) error // from c.World, and nil if it isn't there

	PutGrant(ctx context.Context, adapter, name string, t connections.Token) error
	// Grant is as it's stored, so it may have run out. It's empty if there's none, and
	// connections.ErrUnreadable if there's no reading it.
	Grant(ctx context.Context, adapter, name string) (connections.Token, error)
	DeleteGrant(ctx context.Context, adapter, name string) error
	// UsesYouTube reports whether the server holds any grant from this YouTube
	// channel: a bot's, or for playing there. It's an error if it can't tell.
	UsesYouTube(ctx context.Context, channelID string) (bool, error)

	// NewStreamToken replaces acct's token in a world. It's ErrNobody if there's nobody
	// on acct. still is asked once it has noted who is, before anything changes: if
	// whoever wants the token leaves after that, it stops working.
	NewStreamToken(ctx context.Context, world, acct string, still func(context.Context) error) (string, error)
	DeleteStreamToken(ctx context.Context, world, acct string) error
	HasStreamToken(ctx context.Context, world, acct string) (made time.Time, ok bool)
}

// Platform is one a streamer can connect a channel on.
type Platform struct {
	Type     string // twitch, youtube or kick
	Adapter  string // the adapter that plays there
	Provider connections.Provider
}

// Config is what New needs.
type Config struct {
	Net            Network
	Login          *login.Service
	Store          store.Store  // unscoped
	Key            []byte       // 32 bytes; seals cookies
	AdminToken     string       // guards the invites page
	PublicURL      string       // https://questwright.example
	Contact        look.Contact // who has the invite codes
	Enrollment     string       // Invite or Open. With Off there's only Run to call
	SharedWorld    string
	MaxWorlds      int               // how many worlds of their own streamers can have, between them
	Alert          func(text string) // tells the operator something, and doesn't wait; nil if nobody's listening
	MaxChannels    int               // how many channels each adapter plays in at most, the config's included
	Platforms      []Platform
	TrustForwarded bool
	Log            *slog.Logger
	Now            func() time.Time
	Client         *http.Client // for calls to the platforms; nil is one with a 10s timeout
}

// Service serves /studio.
type Service struct {
	c      Config
	sealer *connections.Sealer

	taken sync.Map // the owed.IDs someone's cancelling right now

	turn  chan struct{}    // held by the one change being made
	st    state            // only touch these in a turn
	tried map[string]bool  // owed.ID → the platform wouldn't, since we started
	gone  map[string]goner // identity → the channel it last took out, since we started

	wake chan struct{} // there's something for Run to cancel

	signups, returns, admins ratelimit.ByAddress

	cancels cancels
}

const (
	signupRate = 10 // connects a minute per address. A guess at a code is one of them
	adminRate  = 10 // tries at the admin token a minute per address
	maxForm    = 8 << 10

	exchangeTimeout = 20 * time.Second // the platform's part of coming back
	revokeTimeout   = 10 * time.Second // and of leaving
	changeTimeout   = time.Minute      // ours
)

// New builds the service and finishes, or undoes, whatever the last run was in
// the middle of.
func New(ctx context.Context, c Config) (*Service, error) {
	sealer, err := connections.NewSealer(c.Key)
	if err != nil {
		return nil, fmt.Errorf("studio: %w", err)
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 10 * time.Second}
	}
	c.PublicURL = strings.TrimRight(c.PublicURL, "/")
	s := &Service{
		c: c, sealer: sealer, turn: make(chan struct{}, 1),
		tried: map[string]bool{}, gone: map[string]goner{}, wake: make(chan struct{}, 1),
		signups: ratelimit.ByAddress{Max: signupRate}, returns: ratelimit.ByAddress{Max: signupRate}, admins: ratelimit.ByAddress{Max: adminRate},
	}
	if err := s.load(ctx); err != nil {
		return nil, err
	}
	if err := s.settle(ctx); err != nil {
		c.Log.Error("couldn't tidy up after the last run; trying again at the next change", "err", err)
	}
	return s, nil
}

// contentPolicy lets a page have its own stylesheet and forms, and nothing else.
// Chrome holds a form to form-action through every redirect, and a platform can
// send someone through a login page on any host. So no form here ends up at one:
// connecting goes through a page with a link.
var contentPolicy = "default-src 'none'; img-src 'self'; style-src " + look.Hash(look.CSS) + "; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

// Handler serves the routes in the package doc.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /studio", s.home)
	mux.HandleFunc("POST /studio/connect", s.signedIn(s.connect))
	mux.HandleFunc("GET /studio/callback", s.callback)
	mux.HandleFunc("POST /studio/leave", s.signedIn(s.leave))
	mux.HandleFunc("POST /studio/world", s.signedIn(s.rules))
	mux.HandleFunc("POST /studio/listed", s.signedIn(s.setting("listed", s.c.Net.SetListed)))
	mux.HandleFunc("POST /studio/page-only", s.signedIn(s.setting("page_only", s.setPageOnly)))
	mux.HandleFunc("POST /studio/world/remove", s.signedIn(s.removeWorld))
	mux.HandleFunc("POST /studio/token", s.signedIn(s.token))
	mux.HandleFunc("GET /studio/invites", s.invites)
	mux.HandleFunc("POST /studio/invites/enter", s.enterInvites)
	mux.HandleFunc("POST /studio/invites/remove", s.operator(s.removeStreamer))
	mux.HandleFunc("POST /studio/invites/allow", s.operator(s.letBack))
	mux.HandleFunc("POST /studio/invites/done", s.operator(s.leaveInvites))
	if s.c.Enrollment == Invite {
		mux.HandleFunc("POST /studio/invites", s.operator(s.newInvite))
		mux.HandleFunc("POST /studio/invites/revoke", s.operator(s.revokeInvite))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", contentPolicy)
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		mux.ServeHTTP(w, r)
	})
}

// problem is an error with something to tell whoever's asking.
type problem struct {
	status        int
	title, detail string
	link, label   string // where to go about it; back to /studio if empty
}

func (p *problem) Error() string { return p.title + ": " + p.detail }

// notYours is the answer for anything that isn't the asker's, whether or not
// there is such a thing.
var notYours = &problem{status: http.StatusNotFound, title: "Nothing here", detail: "You don't have a channel or a world like that."}

func (s *Service) fail(w http.ResponseWriter, err error) {
	var p *problem
	if !errors.As(err, &p) {
		s.c.Log.Error("studio", "err", err)
		p = &problem{status: http.StatusInternalServerError, title: "Something broke", detail: "That didn't work, and it's on our side. Try again in a minute."}
	}
	s.message(w, p)
}

// signedIn is a POST from someone signed in, with their CSRF token.
func (s *Service) signedIn(do func(http.ResponseWriter, *http.Request, login.Session) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok, err := s.c.Login.Lookup(r)
		if err != nil {
			s.fail(w, err)
			return
		}
		if !ok {
			s.fail(w, signedOut)
			return
		}
		if !login.CheckCSRF(r, sess) {
			s.fail(w, stale)
			return
		}
		if err := do(w, r, sess); err != nil {
			s.fail(w, err)
		}
	}
}

var (
	signedOut           = &problem{status: http.StatusUnauthorized, title: "You're signed out", detail: "Sign in and try that again."}
	signedInDifferently = &problem{status: http.StatusForbidden, title: "You're signed in differently now", detail: "Nothing changed. Start again from here."}
	stale               = &problem{status: http.StatusForbidden, title: "That page was out of date", detail: "Nothing changed. Go back and try again."}
)

// limited says no to an address that's asked too often.
func (s *Service) limited(w http.ResponseWriter, r *http.Request, l *ratelimit.ByAddress) error {
	if wait, ok := l.Take(ratelimit.ClientIP(r, s.c.TrustForwarded), s.c.Now()); !ok {
		ratelimit.SetRetryAfter(w.Header(), wait)
		return &problem{status: http.StatusTooManyRequests, title: "Slow down", detail: "That's a lot of tries. Give it a minute."}
	}
	return nil
}

// holdings is what one account runs here.
type holdings struct {
	idents   []string // the platform identities it holds
	channels []Channel
	worlds   []World // the ones made for it
}

// holds is what acct runs right now.
func (s *Service) holds(ctx context.Context, acct string) (holdings, error) {
	var h holdings
	ids, err := s.c.Net.Identities(ctx, acct)
	if err != nil {
		return h, err
	}
	for _, id := range ids {
		on, err := s.c.Net.Holder(ctx, id)
		if err != nil {
			return h, err
		}
		if on == acct {
			h.idents = append(h.idents, id)
		}
	}
	for _, w := range s.c.Net.Worlds() {
		if w.FromConfig {
			continue
		}
		if w.Founder != "" && slices.Contains(h.idents, w.Founder) {
			h.worlds = append(h.worlds, w)
		}
		for _, c := range w.Channels {
			if c.ID != "" && slices.Contains(h.idents, c.ident()) {
				h.channels = append(h.channels, c)
			}
		}
	}
	return h, nil
}

// member reports whether they're on the network already, so they don't need
// another invite.
func (h holdings) member() bool { return len(h.channels)+len(h.worlds) > 0 }

func (h holdings) world(id string) (World, bool) {
	i := slices.IndexFunc(h.worlds, func(w World) bool { return w.ID == id })
	if i < 0 {
		return World{}, false
	}
	return h.worlds[i], true
}

// ownWorld is the world of their own for a channel that plays in in: that one if
// it's theirs, since linked accounts can have two. "" if they have none.
func (h holdings) ownWorld(in string) string {
	if _, ok := h.world(in); ok {
		return in
	}
	if len(h.worlds) > 0 {
		return h.worlds[0].ID
	}
	return ""
}

// in reports whether they have anything in a world.
func (h holdings) in(world string) bool {
	_, own := h.world(world)
	return own || slices.ContainsFunc(h.channels, func(c Channel) bool { return c.World == world })
}

// linked is the account's identity on a platform, or "".
func (h holdings) linked(platform string) string {
	for _, id := range h.idents {
		if strings.HasPrefix(id, platform+"|") {
			return id
		}
	}
	return ""
}

func (s *Service) platform(typ string) (Platform, bool) {
	i := slices.IndexFunc(s.c.Platforms, func(p Platform) bool { return p.Type == typ })
	if i < 0 {
		return Platform{}, false
	}
	return s.c.Platforms[i], true
}

// lock waits for a turn. Call free when it's over.
func (s *Service) lock(ctx context.Context) (free func(), err error) {
	select {
	case s.turn <- struct{}{}:
		return func() { <-s.turn }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// inTurn makes one change at a time. Once it's begun, the browser going away
// doesn't stop it half way.
func (s *Service) inTurn(ctx context.Context, change func(ctx context.Context) error) error {
	free, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer free()
	defer s.wakeRun()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), changeTimeout)
	defer cancel()
	if err := s.settle(ctx); err != nil {
		return fmt.Errorf("finishing an earlier change: %w", err)
	}
	return change(ctx)
}

// ErrNobody is an account with no identities left on it.
var ErrNobody = errors.New("nobody's on that account")

// inTurnFor is inTurn for what somebody signed in asked for. They may have been
// unlinked from the account since their request came in, or while it waited.
func (s *Service) inTurnFor(ctx context.Context, sess login.Session, change func(ctx context.Context) error) error {
	return s.inTurn(ctx, func(ctx context.Context) error {
		if err := s.still(ctx, sess); err != nil {
			return err
		}
		return change(ctx)
	})
}

// still is an error unless they're signed in the way they were.
func (s *Service) still(ctx context.Context, sess login.Session) error {
	ok, err := s.c.Login.Still(ctx, sess)
	if err == nil && !ok {
		return signedInDifferently
	}
	return err
}

// wakeRun tells Run if there's a grant to cancel that nobody has seen to. Call it
// in a turn.
func (s *Service) wakeRun() {
	if slices.ContainsFunc(s.st.Owed, func(w owed) bool { return !s.isTaken(w) && !s.tried[w.ID] }) {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *Service) handshake() *connections.Handshake {
	return &connections.Handshake{
		Key: s.c.Key, Label: "questwright studio", Cookie: "qw_studio", Path: "/studio",
		PublicURL: s.c.PublicURL, Callback: "/studio/callback", Now: s.c.Now,
	}
}

// purpose is what a trip to the platform is for. It never says which channel:
// that's for the platform to tell us.
type purpose struct {
	Account  string `json:"a"`
	Platform string `json:"p"`
	Own      bool   `json:"o"`           // in a world of their own
	Invite   string `json:"i,omitempty"` // the code's hash
	Listed   bool   `json:"l,omitempty"` // on the list of who's live
	PageOnly bool   `json:"q,omitempty"` // no bot in its chat
}

var noPlatform = &problem{status: http.StatusBadRequest, title: "Can't connect that", detail: "Pick a platform from the list."}

func (s *Service) connect(w http.ResponseWriter, r *http.Request, sess login.Session) error {
	if err := s.limited(w, r, &s.signups); err != nil {
		return err
	}
	p, ok := s.platform(r.PostFormValue("platform"))
	if !ok {
		return noPlatform
	}
	h, err := s.holds(r.Context(), sess.Account)
	if err != nil {
		return err
	}
	if h.linked(p.Type) == "" {
		return linkFirst(p.Type)
	}
	// Both checked again when they're back, like the code. This only saves a trip.
	barred, err := s.barredNow(r.Context(), h.idents)
	if err != nil {
		return err
	}
	if barred {
		return keptOut
	}
	if s.isFull(p.Adapter) && !slices.ContainsFunc(h.channels, func(c Channel) bool { return c.Adapter == p.Adapter }) {
		return noRoom(p.Type)
	}
	why := purpose{Account: sess.Account, Platform: p.Type, Own: r.PostFormValue("world") == "own", Listed: r.PostFormValue("listed") != "",
		PageOnly: r.PostFormValue("page_only") != "" && pageOnly[p.Type] != ""}
	if s.c.Enrollment == Invite && !h.member() {
		why.Invite = hashCode(r.PostFormValue("invite"))
		// Checked again when they're back. This only saves a trip.
		if err := s.inTurn(r.Context(), func(context.Context) error { return s.checkInvite(why.Invite) }); err != nil {
			return err
		}
	}
	to, err := s.handshake().Start(w, p.Provider, p.Provider.Endpoint.ChannelScopes, why)
	if err != nil {
		return err
	}
	s.render(w, http.StatusOK, onwardPage, map[string]string{"Platform": p.Type, "URL": to})
	return nil
}

func linkFirst(typ string) *problem {
	name := login.Title(typ)
	return &problem{
		status: http.StatusForbidden, title: "Link your " + name + " account first",
		detail: "The " + name + " account that owns the channel has to be the one you're signed in with here, or linked to it. " +
			"If it's already on another questwright account, sign out and sign in with it instead.",
		link: "/login/" + typ + "?next=/studio", label: "Link " + name,
	}
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	var why purpose
	back, err := s.handshake().Open(w, r, &why)
	var declined *connections.Declined
	switch {
	case errors.As(err, &declined):
		s.fail(w, &problem{status: http.StatusBadRequest, title: "Nothing connected", detail: "The platform says you didn't allow it, so nothing changed."})
		return
	case errors.Is(err, connections.ErrHandshakeMismatch):
		s.c.Log.Warn("studio: state mismatch", "remote", r.RemoteAddr)
		fallthrough
	case err != nil:
		s.fail(w, &problem{status: http.StatusBadRequest, title: "That took too long", detail: "Or it started in another browser. Start again from here."})
		return
	}
	// The cookie's good for one try, but only a browser that plays along drops it.
	// Anything that got this far started here, so strangers can't use these up.
	if err := s.limited(w, r, &s.returns); err != nil {
		w.Header().Del("Set-Cookie") // they can try this one again in a minute
		s.fail(w, err)
		return
	}
	sess, ok, err := s.c.Login.Lookup(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !ok || sess.Account != why.Account {
		s.fail(w, signedInDifferently)
		return
	}
	p, ok := s.platform(why.Platform)
	if !ok {
		s.fail(w, noPlatform)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), exchangeTimeout)
	defer cancel()
	asked := s.cancels.now()
	grant, err := back.Grant(ctx, p.Provider)
	if err != nil {
		s.c.Log.Warn("studio: code exchange failed", "platform", p.Type, "err", err)
		s.fail(w, &problem{status: http.StatusBadGateway, title: "Nothing connected", detail: login.Title(p.Type) + " didn't accept the sign-in. Try again."})
		return
	}
	who, err := s.channelOwner(ctx, p, grant)
	if err != nil {
		s.c.Log.Warn("studio: asking whose channel it is failed", "platform", p.Type, "err", err)
		s.discard(ctx, p, "", grant)
		detail := "Couldn't tell which " + login.Title(p.Type) + " channel is yours. Try again."
		var none login.NoChannel
		if errors.As(err, &none) {
			detail = "Couldn't tell which " + login.Title(p.Type) + " channel is yours: " + none.Error() + "."
		}
		s.fail(w, &problem{status: http.StatusBadGateway, title: "Nothing connected", detail: detail})
		return
	}
	c := Channel{Adapter: p.Adapter, Platform: p.Type, Name: who.Channel, ID: who.ID, Title: who.Display, Listed: why.Listed, PageOnly: why.PageOnly}
	if c.Title == "" {
		c.Title = c.Name
	}
	if err := s.enroll(r.Context(), sess, why, c, grant, asked); err != nil {
		s.discard(r.Context(), p, c.ident(), grant)
		s.fail(w, err)
		return
	}
	s.c.Log.Info("streamer connected a channel", "platform", p.Type, "channel", c.Name)
	done := "connected"
	if c.PageOnly {
		done = "connected-page"
	}
	http.Redirect(w, r, "/studio?done="+done, http.StatusSeeOther)
}

func (s *Service) channelOwner(ctx context.Context, p Platform, t connections.Token) (login.Person, error) {
	asks := login.Provider{Type: p.Type, ClientID: p.Provider.ClientID, Platform: login.Platform{APIURL: p.Provider.Endpoint.APIURL}}
	return asks.ChannelOwner(ctx, s.c.Client, t.OAuth2())
}

// discard gives back a grant we've no use for, if that's safe. On YouTube,
// revoking one token ends every grant that person gave this app, and any channel
// of theirs that's already playing could be using another.
func (s *Service) discard(ctx context.Context, p Platform, ident string, t connections.Token) {
	if p.Type == "youtube" {
		return
	}
	for _, w := range s.c.Net.Worlds() {
		if slices.ContainsFunc(w.Channels, func(c Channel) bool { return ident != "" && c.ident() == ident }) {
			return
		}
	}
	s.revoke(context.WithoutCancel(ctx), p, t, nil)
}

// revoke tells the platform we're done with a grant, and reports whether it took
// that in. Nothing depends on it. If that takes a new token, renewed gets it first.
func (s *Service) revoke(ctx context.Context, p Platform, t connections.Token, renewed func(connections.Token)) bool {
	if t.AccessToken == "" {
		return false
	}
	asking := func(ask func(ctx context.Context) error) error {
		ctx, cancel := context.WithTimeout(ctx, revokeTimeout)
		defer cancel()
		return ask(ctx)
	}
	fresh := t
	err := asking(func(ctx context.Context) (err error) {
		fresh, err = p.Provider.Refreshed(ctx, t) // Twitch won't take back a token that's run out
		return err
	})
	if err == nil {
		if renewed != nil && (fresh.AccessToken != t.AccessToken || fresh.RefreshToken != t.RefreshToken) {
			renewed(fresh)
		}
		err = asking(func(ctx context.Context) error { return connections.Revoke(ctx, s.c.Client, p.Type, p.Provider, fresh) })
	}
	if err != nil {
		s.c.Log.Warn("studio: couldn't revoke a grant on the platform", "platform", p.Type, "err", err)
		return false
	}
	return true
}

func (s *Service) leave(w http.ResponseWriter, r *http.Request, sess login.Session) error {
	var grants []owed
	var before *goner // if it was out before, with nothing left to cancel
	err := s.inTurnFor(r.Context(), sess, func(ctx context.Context) error {
		h, err := s.holds(ctx, sess.Account)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(h.channels, func(c Channel) bool {
			return c.Platform == r.PostFormValue("platform") && c.Name == r.PostFormValue("channel")
		})
		if i < 0 {
			// It may be out already, if the last try only got that far, or if it's
			// been finished since.
			theirs := func(c Channel) bool {
				return c.Platform == r.PostFormValue("platform") && c.Name == r.PostFormValue("channel") && slices.Contains(h.idents, c.ident())
			}
			if grants = s.owing(func(w owed) bool { return theirs(w.Channel) }); len(grants) > 0 {
				return nil
			}
			for _, g := range s.gone {
				if theirs(g.Channel) {
					before = &g
					return nil
				}
			}
			return notYours
		}
		if grants, err = s.takeOut(ctx, sess.Account, h.channels[i].World, h.channels[i:i+1], false); err != nil {
			return err
		}
		s.tellLeft(h.channels[i : i+1])
		return nil
	})
	if err != nil {
		return err
	}
	if before != nil {
		s.left(w, []owed{{Channel: before.Channel}}, map[string]outcome{"": before.went})
		return nil
	}
	s.left(w, grants, s.cancel(context.WithoutCancel(r.Context()), grants))
	return nil
}

func (s *Service) removeWorld(w http.ResponseWriter, r *http.Request, sess login.Session) error {
	var grants []owed
	var before []goner // what was out of it before, with nothing left to cancel
	err := s.inTurnFor(r.Context(), sess, func(ctx context.Context) error {
		h, err := s.holds(ctx, sess.Account)
		if err != nil {
			return err
		}
		id := r.PostFormValue("world")
		world, ok := h.world(id)
		if !ok {
			// It may be gone already, as in leave.
			if removed, err := s.removed(ctx, h, id); err != nil {
				return err
			} else if !removed {
				return notYours
			}
			theirs := func(c Channel) bool {
				return c.World == id && slices.Contains(h.idents, c.ident()) &&
					!slices.ContainsFunc(h.channels, func(now Channel) bool { return now.ident() == c.ident() })
			}
			grants = s.owing(func(w owed) bool { return theirs(w.Channel) })
			for _, g := range s.gone {
				if theirs(g.Channel) && !slices.ContainsFunc(grants, func(w owed) bool { return w.Channel.ident() == g.ident() }) {
					before = append(before, g)
				}
			}
			return nil
		}
		if grants, err = s.takeOut(ctx, sess.Account, world.ID, world.Channels, true); err != nil {
			return err
		}
		s.tellLeft(world.Channels)
		return nil
	})
	if err != nil {
		return err
	}
	went := s.cancel(context.WithoutCancel(r.Context()), grants)
	for _, g := range before {
		grants = append(grants, owed{ID: g.ident(), Channel: g.Channel})
		went[g.ident()] = g.went
	}
	s.left(w, grants, went)
	return nil
}

// removed reports whether id is a world that was made for them and is gone.
func (s *Service) removed(ctx context.Context, h holdings, id string) (bool, error) {
	for _, ident := range h.idents {
		if past, err := s.c.Net.PastWorld(ctx, ident); err != nil || id != "" && past == id {
			return err == nil, err
		}
	}
	return false, nil
}

func (s *Service) rules(w http.ResponseWriter, r *http.Request, sess login.Session) error {
	err := s.inTurnFor(r.Context(), sess, func(ctx context.Context) error {
		h, err := s.holds(ctx, sess.Account)
		if err != nil {
			return err
		}
		world, ok := h.world(r.PostFormValue("world"))
		if !ok {
			return notYours
		}
		return s.c.Net.SetWorldRules(ctx, world.ID, r.PostFormValue("always_live") != "", r.PostFormValue("strict") != "")
	})
	if err != nil {
		return err
	}
	http.Redirect(w, r, "/studio?done=saved", http.StatusSeeOther)
	return nil
}

// pageOnly has the platforms that can tell us about a stream without its chat, and
// what still counts there. Kick only does together with it.
var pageOnly = map[string]string{
	"twitch":  "It still sees who's watching, and your subs and cheers.",
	"youtube": "Your Super Chats still count. New memberships don't, since YouTube only tells us about those in chat.",
}

// CanPageOnly reports whether a channel on platform can play without a bot in its chat.
func CanPageOnly(platform string) bool { return pageOnly[platform] != "" }

func (s *Service) setPageOnly(ctx context.Context, c Channel, on bool) error {
	if on && !CanPageOnly(c.Platform) {
		return &problem{status: http.StatusBadRequest, title: "Not on " + login.Title(c.Platform), detail: "Playing without a bot in chat doesn't work there."}
	}
	return s.c.Net.SetPageOnly(ctx, c, on)
}

// setting is a streamer turning something about their own channel on or off. field is
// the form's, and set changes it.
func (s *Service) setting(field string, set func(context.Context, Channel, bool) error) func(http.ResponseWriter, *http.Request, login.Session) error {
	return func(w http.ResponseWriter, r *http.Request, sess login.Session) error {
		if err := s.inTurnFor(r.Context(), sess, func(ctx context.Context) error {
			h, err := s.holds(ctx, sess.Account)
			if err != nil {
				return err
			}
			i := slices.IndexFunc(h.channels, func(c Channel) bool {
				return c.Platform == r.PostFormValue("platform") && c.Name == r.PostFormValue("channel")
			})
			if i < 0 {
				return notYours
			}
			return set(ctx, h.channels[i], r.PostFormValue(field) != "")
		}); err != nil {
			return err
		}
		http.Redirect(w, r, "/studio?done=saved", http.StatusSeeOther)
		return nil
	}
}

func (s *Service) token(w http.ResponseWriter, r *http.Request, sess login.Session) error {
	var token string
	world := r.PostFormValue("world")
	err := s.inTurnFor(r.Context(), sess, func(ctx context.Context) (err error) {
		h, err := s.holds(ctx, sess.Account)
		if err != nil {
			return err
		}
		if !h.in(world) {
			return notYours
		}
		token, err = s.c.Net.NewStreamToken(ctx, world, sess.Account, func(ctx context.Context) error { return s.still(ctx, sess) })
		if errors.Is(err, ErrNobody) {
			return signedInDifferently
		}
		return err
	})
	if err != nil {
		return err
	}
	s.render(w, http.StatusOK, tokenPage, map[string]string{"Token": token, "URL": s.c.PublicURL + "/w/" + world})
	return nil
}
