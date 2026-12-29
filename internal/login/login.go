// Package login is viewer sign-in for the play client: OAuth with the platform
// a viewer watches on, server-side sessions, and linking more platforms (or an
// IRC nick, by code) onto one account.
//
//	GET  /login               who you are, sign-in and link buttons, a pending link to confirm
//	GET  /login/me            the same as JSON, with the CSRF token, for the client
//	GET  /login/{platform}    → the platform's sign-in (PKCE); ?next=/local/path
//	GET  /login/callback      ← the platform; signs in, or links when already signed in
//	POST /login/confirm       carry out (or, with cancel, drop) a link that retires a hero
//	POST /login/unlink        what unlinking an identity takes with it; with confirm, do it
//	POST /login/password      what removing the account's password means; with confirm, do it
//	POST /login/code          a one-time code for !link <code> on IRC
//	POST /logout
//
// POSTs need the session's CSRF token in X-CSRF-Token or a csrf form field.
package login

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"golang.org/x/oauth2"

	"github.com/castwright/questwright/account"
	"github.com/castwright/questwright/internal/connections"
	"github.com/castwright/questwright/store"
)

// Platform is where a provider's sign-in and "who am I" live, and the scopes a
// viewer grants: identity only, never chat.
type Platform struct {
	AuthURL, TokenURL string
	APIURL            string // base for the "who am I" call
	Scopes            []string
	AuthParams        map[string]string
}

// Platforms are the built-in sign-in providers, by type. Each is also an
// adapter type, so a signed-in viewer and their chat messages share an identity.
var Platforms = map[string]Platform{
	"twitch": {
		AuthURL: "https://id.twitch.tv/oauth2/authorize", TokenURL: "https://id.twitch.tv/oauth2/token",
		APIURL: "https://api.twitch.tv",
	},
	"youtube": {
		AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token",
		APIURL: "https://www.googleapis.com",
		// The channel ID is what YouTube chat carries, and it takes this scope to read.
		Scopes: []string{"https://www.googleapis.com/auth/youtube.readonly"},
	},
	"kick": {
		AuthURL: "https://id.kick.com/oauth/authorize", TokenURL: "https://id.kick.com/oauth/token",
		APIURL: "https://api.kick.com", Scopes: []string{"user:read"},
	},
	"discord": {
		AuthURL: "https://discord.com/oauth2/authorize", TokenURL: "https://discord.com/api/oauth2/token",
		APIURL: "https://discord.com", Scopes: []string{"identify"},
	},
}

// Provider is one platform's OAuth app.
type Provider struct {
	Type                   string
	ClientID, ClientSecret string
	Platform               Platform
}

// Config is what New needs.
type Config struct {
	Accounts  *account.Manager
	Store     store.Store // unscoped: sessions are global
	Key       []byte      // 32 bytes; seals the flow cookie
	PublicURL string      // https://questwright.example
	Providers map[string]Provider
	Runs      func(ctx context.Context, acct, ident string) Runs // nil when nobody runs anything
	Log       *slog.Logger
	Now       func() time.Time
	Client    *http.Client // for the "who am I" calls; nil is a 10s-timeout client
}

// Runs is what unlinking an identity from an account does to a streamer.
type Runs struct {
	// What they run here by way of that identity. It goes wherever that goes.
	Channels []RunsChannel
	Worlds   []string // IDs

	Tokens []string // the worlds the account has a stream token in, which stops working
}

// RunsChannel is a channel in Runs.
type RunsChannel struct{ Title, Platform, World string }

// Service serves sign-in and answers "who is this request?".
type Service struct {
	accts     *account.Manager
	store     store.Store
	sealer    *connections.Sealer
	publicURL string
	providers map[string]Provider
	runs      func(ctx context.Context, acct, ident string) Runs
	log       *slog.Logger
	now       func() time.Time
	client    *http.Client

	saving sync.Mutex // so a session that's just been signed out isn't saved again
}

// New builds the service.
func New(c Config) (*Service, error) {
	sealer, err := connections.NewSealer(c.Key)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	s := &Service{
		accts: c.Accounts, store: c.Store, sealer: sealer,
		publicURL: strings.TrimRight(c.PublicURL, "/"), providers: c.Providers, runs: c.Runs,
		log: c.Log, now: c.Now, client: c.Client,
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.client == nil {
		s.client = &http.Client{Timeout: 10 * time.Second}
	}
	return s, nil
}

const (
	sessionCookie = "qw_session"
	flowCookie    = "qw_login"
	flowTTL       = 10 * time.Minute
	sessionTTL    = 30 * 24 * time.Hour
	flowAD        = "questwright login flow"
)

// Session is a signed-in browser.
type Session struct {
	id      string
	ident   string // the identity that signed in; "" in sessions from before it was kept
	Account string
	CSRF    string
	Expires time.Time
	Pending *Pending // a link waiting on confirm
}

// Key is a stable, non-secret id for the session: safe to log or count by.
func (s Session) Key() string { return sessionKey(s.id) }

// Pending is a link that would retire a hero, held until the viewer confirms.
type Pending struct {
	Plan    account.LinkPlan `json:"plan"`
	Display string           `json:"display"`
}

type sessionRecord struct {
	Account string    `json:"a"`
	Ident   string    `json:"i,omitempty"`
	CSRF    string    `json:"c"`
	Expires time.Time `json:"e"`
	Pending *Pending  `json:"p,omitempty"`
}

func sessionKey(id string) string {
	h := sha256.Sum256([]byte(id))
	return "sess:" + hex.EncodeToString(h[:])
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Lookup returns the request's session, sliding its expiry forward at most once a
// day. ok is false when signed out or expired, or when the identity that signed in
// has been unlinked since. An error means nobody knows: don't treat them as signed
// out, ask them to try again.
func (s *Service) Lookup(r *http.Request) (sess Session, ok bool, err error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return Session{}, false, nil
	}
	ctx := r.Context()
	blob, err := s.store.GetStr(ctx, sessionKey(c.Value))
	if err != nil || blob == "" {
		return Session{}, false, err
	}
	var rec sessionRecord
	if json.Unmarshal([]byte(blob), &rec) != nil {
		return Session{}, false, nil
	}
	now := s.now()
	if now.After(rec.Expires) {
		_ = s.store.Del(ctx, sessionKey(c.Value))
		return Session{}, false, nil
	}
	acct, ok, err := s.accts.CheckSession(ctx, rec.Account, rec.Ident)
	if err != nil || !ok {
		return Session{}, false, err
	}
	sess = Session{id: c.Value, ident: rec.Ident, Account: acct, CSRF: rec.CSRF, Expires: rec.Expires, Pending: rec.Pending}
	if acct != rec.Account {
		sess.Pending = nil // it was for the account they were on
	}
	if rec.Expires.Sub(now) < sessionTTL-24*time.Hour || sess.Account != rec.Account {
		sess.Expires = now.Add(sessionTTL)
		_ = s.save(ctx, sess)
	}
	return sess, true, nil
}

// posted is the session behind a form, with its CSRF token. If there isn't one
// it has answered already.
func (s *Service) posted(w http.ResponseWriter, r *http.Request) (Session, bool) {
	sess, ok, err := s.Lookup(r)
	switch {
	case err != nil:
		s.unsure(w, r, err)
	case !ok:
		http.Error(w, "signed out", http.StatusUnauthorized)
	case !CheckCSRF(r, sess):
		http.Error(w, "bad CSRF token", http.StatusForbidden)
	default:
		return sess, true
	}
	return Session{}, false
}

// unsure answers when we can't tell who's asking. They may well be signed in.
func (s *Service) unsure(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() == nil {
		s.log.Warn("login: can't tell who's signed in", "err", err)
	}
	s.message(w, http.StatusServiceUnavailable, "Try again in a moment", "Couldn't check your sign-in just now. Nothing changed.")
}

// Still reports whether a session from a while ago is still for its account.
// Whoever signed in may have been unlinked since, so ask before doing something
// for them that lasts.
func (s *Service) Still(ctx context.Context, sess Session) (bool, error) {
	acct, ok, err := s.accts.CheckSession(ctx, sess.Account, sess.ident)
	return ok && acct == sess.Account, err
}

// save updates a session. One that was signed out meanwhile stays that way.
func (s *Service) save(ctx context.Context, sess Session) error {
	s.saving.Lock()
	defer s.saving.Unlock()
	if cur, err := s.store.GetStr(ctx, sessionKey(sess.id)); err != nil || cur == "" {
		return err
	}
	return s.put(ctx, sess)
}

func (s *Service) put(ctx context.Context, sess Session) error {
	blob, err := json.Marshal(sessionRecord{Account: sess.Account, Ident: sess.ident, CSRF: sess.CSRF, Expires: sess.Expires, Pending: sess.Pending})
	if err != nil {
		return err
	}
	return s.store.SetStr(ctx, sessionKey(sess.id), string(blob))
}

func (s *Service) secure() bool { return strings.HasPrefix(s.publicURL, "https://") }

func (s *Service) startSession(ctx context.Context, w http.ResponseWriter, acct, ident string) error {
	sess := Session{id: randomToken(), ident: ident, Account: acct, CSRF: randomToken(), Expires: s.now().Add(sessionTTL)}
	if err := s.put(ctx, sess); err != nil {
		return err
	}
	s.setCookie(w, sess)
	return nil
}

// setCookie has the browser keep its session for as long as we do.
func (s *Service) setCookie(w http.ResponseWriter, sess Session) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: sess.id, Path: "/", MaxAge: int(sess.Expires.Sub(s.now()).Seconds()),
		HttpOnly: true, Secure: s.secure(), SameSite: http.SameSiteLaxMode,
	})
}

// Display is the name of whoever is signed in.
func (s *Service) Display(ctx context.Context, sess Session) string {
	return s.accts.Display(ctx, sess.Account)
}

// CheckCSRF reports whether a POST carries sess's CSRF token.
func CheckCSRF(r *http.Request, sess Session) bool {
	got := r.Header.Get("X-CSRF-Token")
	if got == "" {
		got = r.PostFormValue("csrf")
	}
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRF)) == 1
}

// Handler serves the routes in the package doc.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", s.page)
	mux.HandleFunc("GET /login/me", s.me)
	mux.HandleFunc("GET /login/callback", s.callback)
	mux.HandleFunc("GET /login/{platform}", s.start)
	mux.HandleFunc("POST /login/confirm", s.confirm)
	mux.HandleFunc("POST /login/unlink", s.unlink)
	mux.HandleFunc("POST /login/password", s.removePassword)
	mux.HandleFunc("POST /login/code", s.code)
	mux.HandleFunc("POST /logout", s.logout)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

// providerTypes lists configured providers in a fixed order.
func (s *Service) providerTypes() []string {
	var out []string
	for _, t := range []string{"twitch", "youtube", "kick", "discord"} {
		if _, ok := s.providers[t]; ok {
			out = append(out, t)
		}
	}
	for t := range s.providers {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// localPath keeps ?next on this site: a path, never a scheme or another host.
// Browsers drop control characters from an address and read \ as /, so either
// could turn a path into a host. No page here has them in its path.
func localPath(next string) string {
	odd := func(r rune) bool { return r == '\\' || unicode.IsControl(r) }
	if !strings.HasPrefix(next, "/") || strings.ContainsFunc(next, odd) {
		return "/login"
	}
	if p, _, _ := strings.Cut(next, "?"); strings.Contains(p, "//") { // "/.//host" too, once the dots are gone
		return "/login"
	}
	return next
}

type flowState struct {
	State    string    `json:"s"`
	Verifier string    `json:"v"`
	Platform string    `json:"p"`
	Next     string    `json:"n"`
	Expires  time.Time `json:"e"`
}

func (s *Service) redirectURL() string { return s.publicURL + "/login/callback" }

func (p Provider) config(redirect string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: p.ClientID, ClientSecret: p.ClientSecret, RedirectURL: redirect, Scopes: p.Platform.Scopes,
		Endpoint: oauth2.Endpoint{AuthURL: p.Platform.AuthURL, TokenURL: p.Platform.TokenURL},
	}
}

func (s *Service) start(w http.ResponseWriter, r *http.Request) {
	typ := r.PathValue("platform")
	p, ok := s.providers[typ]
	if !ok {
		s.message(w, http.StatusNotFound, "Unknown platform", "There's no sign-in for "+typ+" here.")
		return
	}
	st := flowState{
		State: randomToken(), Verifier: oauth2.GenerateVerifier(), Platform: typ,
		Next: localPath(r.URL.Query().Get("next")), Expires: s.now().Add(flowTTL),
	}
	plain, _ := json.Marshal(st)
	http.SetCookie(w, &http.Cookie{
		Name: flowCookie, Value: s.sealer.Seal(plain, flowAD), Path: "/login",
		MaxAge: int(flowTTL.Seconds()), HttpOnly: true, Secure: s.secure(),
		SameSite: http.SameSiteLaxMode, // the platform's redirect back is a top-level GET
	})
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier)}
	for k, v := range p.Platform.AuthParams {
		opts = append(opts, oauth2.SetAuthURLParam(k, v))
	}
	http.Redirect(w, r, p.config(s.redirectURL()).AuthCodeURL(st.State, opts...), http.StatusSeeOther)
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(flowCookie)
	if err != nil {
		s.message(w, http.StatusBadRequest, "Sign-in expired", "Start again from the sign-in page in this browser.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Path: "/login", MaxAge: -1})
	var st flowState
	plain, err := s.sealer.Open(c.Value, flowAD)
	if err != nil || json.Unmarshal(plain, &st) != nil || s.now().After(st.Expires) {
		s.message(w, http.StatusBadRequest, "Sign-in expired", "Start again from the sign-in page.")
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		s.log.Warn("login: state mismatch", "remote", r.RemoteAddr)
		s.message(w, http.StatusBadRequest, "Sign-in didn't match", "Start again from the sign-in page.")
		return
	}
	if e := q.Get("error"); e != "" {
		s.message(w, http.StatusBadRequest, "Sign-in declined", "The platform said: "+e)
		return
	}
	p, ok := s.providers[st.Platform]
	if !ok {
		s.message(w, http.StatusBadRequest, "Unknown platform", "That sign-in isn't configured any more.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tok, err := p.config(s.redirectURL()).Exchange(ctx, q.Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		s.log.Warn("login: code exchange failed", "platform", st.Platform, "err", err)
		s.message(w, http.StatusBadGateway, "Sign-in failed", "The platform didn't accept the sign-in. Try again.")
		return
	}
	id, display, err := s.whoami(ctx, p, tok)
	if err != nil {
		s.log.Warn("login: who-am-I failed", "platform", st.Platform, "err", err)
		detail := "Couldn't read your " + st.Platform + " account. Try again."
		if errors.Is(err, errNoChannel) {
			detail = "That Google account has no YouTube channel. Sign in with one that does."
		}
		s.message(w, http.StatusBadGateway, "Sign-in failed", detail)
		return
	}
	ident := account.PlatformIdentity(st.Platform, id)

	// Not knowing isn't the same as signed out: that would make a new account for
	// a platform they meant to link to the one they have.
	sess, signedIn, err := s.Lookup(r)
	if err != nil {
		s.unsure(w, r, err)
		return
	}
	if err := s.accts.NameIdentity(ctx, ident, display); err != nil {
		s.log.Warn("login: couldn't keep a name; the account page will show an ID", "platform", st.Platform, "err", err)
	}
	if !signedIn {
		acct, err := s.accts.SignIn(ctx, ident, display)
		if err == nil {
			err = s.startSession(ctx, w, acct, ident)
		}
		if err != nil {
			s.log.Error("login: sign-in failed", "err", err)
			s.message(w, http.StatusInternalServerError, "Something broke", "Signing in failed. Try again.")
			return
		}
		s.log.Info("signed in", "platform", st.Platform, "account", acct)
		http.Redirect(w, r, st.Next, http.StatusSeeOther)
		return
	}

	plan, err := s.accts.PlanLinkFor(ctx, sess.Account, sess.ident, ident)
	if errors.Is(err, account.ErrAlreadyLinked) {
		http.Redirect(w, r, st.Next, http.StatusSeeOther)
		return
	}
	if err != nil {
		s.linkFailed(w, ident, err)
		return
	}
	if len(plan.Retire) > 0 {
		sess.Pending = &Pending{Plan: plan, Display: display}
		_ = s.save(ctx, sess)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if err := s.link(ctx, &sess, plan); err != nil {
		s.linkFailed(w, plan.Identity, err)
		return
	}
	http.Redirect(w, r, st.Next, http.StatusSeeOther)
}

// linkFailed tells the viewer why ident wasn't linked. What the store said goes
// to the log.
func (s *Service) linkFailed(w http.ResponseWriter, ident string, err error) {
	platform, _, _ := strings.Cut(ident, "|")
	switch {
	case errors.Is(err, account.ErrLinkedElsewhere):
		s.message(w, http.StatusConflict, "Already someone else's",
			"That "+platform+" account is linked to another questwright account. If that one's yours, sign out and sign in with it instead. You can unlink it there, too.")
	case errors.Is(err, account.ErrAlreadyLinked):
		s.message(w, http.StatusConflict, "Already linked", "That "+platform+" account is already linked to yours.")
	case errors.Is(err, account.ErrAskerLeft):
		s.askerLeft(w)
	case errors.Is(err, account.ErrStalePlan):
		s.message(w, http.StatusConflict, "Couldn't link", "Things changed since this link was planned. Try again.")
	case errors.Is(err, account.ErrHeroesUnread):
		s.log.Error("login: link failed", "err", err)
		s.message(w, http.StatusServiceUnavailable, "Couldn't link", "Couldn't check every world for heroes just now. Try again.")
	default:
		s.log.Error("login: link failed", "err", err)
		s.message(w, http.StatusInternalServerError, "Something broke", "Linking failed. Try again.")
	}
}

func (s *Service) askerLeft(w http.ResponseWriter) {
	s.message(w, http.StatusConflict, "You've been unlinked", "The account this browser signed in with isn't on that questwright account any more, so nothing changed.")
}

func (s *Service) link(ctx context.Context, sess *Session, plan account.LinkPlan) error {
	if err := s.accts.Link(ctx, plan); err != nil {
		return err
	}
	sess.Account = plan.Survivor
	sess.Pending = nil
	return s.save(ctx, *sess)
}

func (s *Service) confirm(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.posted(w, r)
	if !ok {
		return
	}
	if sess.Pending != nil {
		plan := sess.Pending.Plan
		if r.PostFormValue("cancel") != "" {
			sess.Pending = nil
			_ = s.save(r.Context(), sess)
		} else if err := s.link(r.Context(), &sess, plan); err != nil {
			if !errors.Is(err, account.ErrHeroesUnread) { // that one can be confirmed again
				sess.Pending = nil
				_ = s.save(r.Context(), sess)
			}
			s.linkFailed(w, plan.Identity, err)
			return
		}
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Service) code(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.posted(w, r)
	if !ok {
		return
	}
	code, exp, err := s.accts.NewLinkCode(r.Context(), sess.Account, sess.ident)
	if errors.Is(err, account.ErrAskerLeft) {
		http.Error(w, "signed out", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "couldn't make a code", http.StatusInternalServerError)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "expires": exp})
		return
	}
	s.message(w, http.StatusOK, "Your link code",
		"DM the bot on IRC: !link "+code+" — it works once, for the next 10 minutes.")
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	sess, ok, err := s.Lookup(r)
	if err != nil {
		s.unsure(w, r, err)
		return
	}
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if !CheckCSRF(r, sess) {
		http.Error(w, "bad CSRF token", http.StatusForbidden)
		return
	}
	s.saving.Lock()
	err = s.store.Del(r.Context(), sessionKey(sess.id))
	s.saving.Unlock()
	if err != nil { // they're still signed in, so don't say otherwise
		s.unsure(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// meView is /login/me.
type meView struct {
	SignedIn   bool         `json:"signed_in"`
	Account    string       `json:"account,omitempty"`
	Display    string       `json:"display,omitempty"`
	Identities []string     `json:"identities,omitempty"`
	CSRF       string       `json:"csrf,omitempty"`
	Pending    *pendingView `json:"pending,omitempty"`
	Platforms  []string     `json:"platforms"`
}

type pendingView struct {
	Identity string           `json:"identity"`
	Display  string           `json:"display"`
	Retire   map[string]int64 `json:"retire"`
}

// view is who's signed in. It renews their cookie every time, not just when the
// session slides: that may have been on a request that couldn't set one.
func (s *Service) view(w http.ResponseWriter, r *http.Request) (meView, error) {
	v := meView{Platforms: s.providerTypes()}
	sess, ok, err := s.Lookup(r)
	if err != nil || !ok {
		return v, err
	}
	s.setCookie(w, sess)
	ctx := r.Context()
	v.SignedIn, v.Account, v.CSRF = true, sess.Account, sess.CSRF
	v.Display = s.accts.Display(ctx, sess.Account)
	v.Identities = s.accts.Identities(ctx, sess.Account)
	if p := sess.Pending; p != nil {
		v.Pending = &pendingView{Identity: p.Plan.Identity, Display: p.Display, Retire: p.Plan.Retire}
	}
	return v, nil
}

func (s *Service) me(w http.ResponseWriter, r *http.Request) {
	v, err := s.view(w, r)
	if err != nil {
		s.unsure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
