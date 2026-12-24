package connections

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Endpoint is a provider's OAuth endpoints and the scopes each kind of grant
// asks for. Bot scopes are for the account that chats; channel scopes are
// what a streamer grants for their channel.
type Endpoint struct {
	AuthURL, TokenURL string
	BotScopes         []string
	ChannelScopes     []string
	AuthParams        map[string]string // extra authorize-URL parameters
}

// Endpoints are the built-in providers, by adapter type.
var Endpoints = map[string]Endpoint{
	"twitch": {
		AuthURL:       "https://id.twitch.tv/oauth2/authorize",
		TokenURL:      "https://id.twitch.tv/oauth2/token",
		BotScopes:     []string{"user:read:chat", "user:write:chat", "user:bot"},
		ChannelScopes: []string{"channel:bot", "channel:read:subscriptions", "bits:read", "moderator:read:followers", "moderator:read:chatters"},
	},
	"youtube": {
		AuthURL:       "https://accounts.google.com/o/oauth2/v2/auth",
		TokenURL:      "https://oauth2.googleapis.com/token",
		BotScopes:     []string{"https://www.googleapis.com/auth/youtube.force-ssl"},
		ChannelScopes: []string{"https://www.googleapis.com/auth/youtube.force-ssl"},
		// Google only issues a refresh token with offline access, and only on
		// the first consent unless asked again.
		AuthParams: map[string]string{"access_type": "offline", "prompt": "consent"},
	},
	"kick": {
		AuthURL:       "https://id.kick.com/oauth/authorize",
		TokenURL:      "https://id.kick.com/oauth/token",
		BotScopes:     []string{"user:read", "chat:write"},
		ChannelScopes: []string{"user:read", "channel:read", "events:subscribe", "chat:write"},
	},
}

// Provider is one adapter's OAuth app: its client and endpoints.
type Provider struct {
	ClientID, ClientSecret string
	Endpoint               Endpoint
}

func (p Provider) config(redirect string, scopes []string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: p.ClientSecret,
		Endpoint:     oauth2.Endpoint{AuthURL: p.Endpoint.AuthURL, TokenURL: p.Endpoint.TokenURL},
		RedirectURL:  redirect,
		Scopes:       scopes,
	}
}

// Target is a grant the connect page offers: an adapter's bot account (World
// empty) or a channel a world plays in on that adapter. Without a Channel it's
// the world's one grant for the adapter.
type Target struct{ Adapter, World, Channel string }

func (t Target) String() string {
	if t.World == "" {
		return t.Adapter + " — bot account"
	}
	s := t.Adapter + " — channel for world " + t.World
	if t.Channel != "" {
		s += ": " + t.Channel
	}
	return s
}

func (t Target) value() string {
	v := t.Adapter + "|" + t.World
	if t.Channel != "" {
		v += "|" + t.Channel
	}
	return v
}

// Key is where the target's grant is stored.
func (t Target) Key() string {
	if t.World == "" {
		return BotKey(t.Adapter)
	}
	if t.Channel != "" {
		return ChannelKey(t.Adapter, t.Channel)
	}
	return WorldKey(t.World, t.Adapter)
}

// Flow serves the connect pages:
//
//	GET  /connect           the form: admin token and what to connect
//	POST /connect/start     → the provider's sign-in, with PKCE
//	GET  /connect/callback  ← the provider; stores the grant
//
// The admin token guards the start; the callback is tied to the browser that
// started it by a short-lived encrypted cookie carrying the state and PKCE
// verifier.
type Flow struct {
	Vault      *Vault
	Key        []byte // seals the flow cookie; the vault's key is fine
	AdminToken string
	PublicURL  string              // https://questwright.example, no trailing slash
	Providers  map[string]Provider // by adapter name
	Targets    []Target
	Log        *slog.Logger
	Now        func() time.Time
	// Connected hears about a grant once it's stored, so whatever uses it can
	// start. The page doesn't wait for it. nil means nothing needs telling.
	Connected func(Target)
}

const (
	flowCookie = "qw_connect"
	flowTTL    = 10 * time.Minute
)

type flowState struct {
	State    string    `json:"s"`
	Verifier string    `json:"v"`
	Adapter  string    `json:"a"`
	World    string    `json:"w"`
	Channel  string    `json:"c,omitempty"`
	Expires  time.Time `json:"e"`
}

// Handler serves the three routes.
func (f *Flow) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /connect", f.form)
	mux.HandleFunc("POST /connect/start", f.start)
	mux.HandleFunc("GET /connect/callback", f.callback)
	return noStore(mux)
}

func noStore(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

func (f *Flow) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f *Flow) redirectURL() string { return strings.TrimRight(f.PublicURL, "/") + "/connect/callback" }

var formPage = template.Must(template.New("form").Parse(`<!doctype html>
<meta charset="utf-8"><title>questwright — connect</title>
<style>body{font:16px system-ui;max-width:32rem;margin:3rem auto;padding:0 1rem}label{display:block;margin:1rem 0 .3rem}input,select,button{font:inherit;padding:.4rem;width:100%}</style>
<h1>Connect an account</h1>
<p>Sign in once per platform. questwright stores the grant encrypted and refreshes it on its own.</p>
<form method="post" action="connect/start">
<label for="target">Connect</label>
<select id="target" name="target">{{range .}}<option value="{{.Value}}">{{.Label}}</option>{{end}}</select>
<label for="admin">Admin token</label>
<input id="admin" name="admin" type="password" autocomplete="off" required>
<p><button>Continue to sign-in</button></p>
</form>`))

var donePage = template.Must(template.New("done").Parse(`<!doctype html>
<meta charset="utf-8"><title>questwright — connected</title>
<style>body{font:16px system-ui;max-width:32rem;margin:3rem auto;padding:0 1rem}</style>
<h1>{{.Title}}</h1><p>{{.Detail}}</p>`))

func (f *Flow) form(w http.ResponseWriter, _ *http.Request) {
	type opt struct{ Value, Label string }
	opts := make([]opt, 0, len(f.Targets))
	for _, t := range f.Targets {
		opts = append(opts, opt{Value: t.value(), Label: t.String()})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = formPage.Execute(w, opts)
}

func (f *Flow) page(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = donePage.Execute(w, struct{ Title, Detail string }{title, detail})
}

// target finds the target a form value names. "adapter|world" will do for a
// world with one channel on the adapter.
func (f *Flow) target(v string) (Target, bool) {
	var short []Target
	for _, t := range f.Targets {
		if t.value() == v {
			return t, true
		}
		if t.Channel != "" && t.Adapter+"|"+t.World == v {
			short = append(short, t)
		}
	}
	if len(short) == 1 {
		return short[0], true
	}
	return Target{}, false
}

func (f *Flow) start(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		f.page(w, http.StatusBadRequest, "Bad request", "The form didn't parse.")
		return
	}
	if f.AdminToken == "" || subtle.ConstantTimeCompare([]byte(r.PostForm.Get("admin")), []byte(f.AdminToken)) != 1 {
		f.Log.Warn("connect: wrong admin token", "remote", r.RemoteAddr)
		f.page(w, http.StatusForbidden, "Not allowed", "That admin token isn't right.")
		return
	}
	t, ok := f.target(r.PostForm.Get("target"))
	if !ok {
		f.page(w, http.StatusBadRequest, "Unknown target", "Pick something from the list.")
		return
	}
	p := f.Providers[t.Adapter]
	scopes := p.Endpoint.ChannelScopes
	if t.World == "" {
		scopes = p.Endpoint.BotScopes
	}
	st := flowState{
		State: randomString(), Verifier: oauth2.GenerateVerifier(),
		Adapter: t.Adapter, World: t.World, Channel: t.Channel, Expires: f.now().Add(flowTTL),
	}
	sealed, err := f.sealFlow(st)
	if err != nil {
		f.page(w, http.StatusInternalServerError, "Something broke", "Couldn't start the sign-in.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: flowCookie, Value: sealed, Path: "/connect",
		MaxAge: int(flowTTL.Seconds()), HttpOnly: true,
		Secure:   strings.HasPrefix(f.PublicURL, "https://"),
		SameSite: http.SameSiteLaxMode, // the provider's redirect back is a top-level GET
	})
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier)}
	for k, v := range p.Endpoint.AuthParams {
		opts = append(opts, oauth2.SetAuthURLParam(k, v))
	}
	http.Redirect(w, r, p.config(f.redirectURL(), scopes).AuthCodeURL(st.State, opts...), http.StatusSeeOther)
}

func (f *Flow) callback(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(flowCookie)
	if err != nil {
		f.page(w, http.StatusBadRequest, "Sign-in expired", "Start again from /connect in this browser.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: flowCookie, Path: "/connect", MaxAge: -1})
	st, err := f.openFlow(c.Value)
	if err != nil || f.now().After(st.Expires) {
		f.page(w, http.StatusBadRequest, "Sign-in expired", "Start again from /connect.")
		return
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		f.Log.Warn("connect: state mismatch", "remote", r.RemoteAddr)
		f.page(w, http.StatusBadRequest, "Sign-in didn't match", "Start again from /connect.")
		return
	}
	if e := q.Get("error"); e != "" {
		f.page(w, http.StatusBadRequest, "Sign-in declined", e+": "+q.Get("error_description"))
		return
	}
	t := Target{Adapter: st.Adapter, World: st.World, Channel: st.Channel}
	p, ok := f.Providers[t.Adapter]
	if !ok || !slices.Contains(f.Targets, t) {
		f.page(w, http.StatusBadRequest, "Unknown target", "That adapter isn't configured any more.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	tok, err := p.config(f.redirectURL(), nil).Exchange(ctx, q.Get("code"), oauth2.VerifierOption(st.Verifier))
	if err != nil {
		f.Log.Warn("connect: code exchange failed", "adapter", t.Adapter, "err", err)
		f.page(w, http.StatusBadGateway, "Sign-in failed", "The platform didn't accept the code. Try again.")
		return
	}
	if err := f.Vault.Put(ctx, t.Key(), fromOAuth2(tok, scopesOf(tok))); err != nil {
		f.Log.Error("connect: storing grant failed", "adapter", t.Adapter, "err", err)
		f.page(w, http.StatusInternalServerError, "Couldn't save it", "The sign-in worked, but saving the grant failed.")
		return
	}
	f.Log.Info("connected", "adapter", t.Adapter, "world", t.World, "channel", t.Channel)
	detail := t.String() + ". You can close this tab."
	if f.Connected != nil {
		go f.tell(t)
		detail = t.String() + ". It's picked up within a few seconds, with no restart. You can close this tab."
	}
	f.page(w, http.StatusOK, "Connected", detail)
}

func (f *Flow) tell(t Target) {
	defer func() {
		if p := recover(); p != nil {
			f.Log.Error("connect: starting what was connected failed; restart the server to use it", "adapter", t.Adapter, "world", t.World, "channel", t.Channel, "panic", p)
		}
	}()
	f.Connected(t)
}

func (f *Flow) aead() (cipher.AEAD, error) { return newAEAD(f.Key) }

var flowAD = []byte("questwright connect flow")

func (f *Flow) sealFlow(st flowState) (string, error) {
	aead, err := f.aead()
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	return seal(aead, plain, flowAD), nil
}

func (f *Flow) openFlow(s string) (flowState, error) {
	var st flowState
	aead, err := f.aead()
	if err != nil {
		return st, err
	}
	plain, err := open(aead, s, flowAD)
	if err != nil {
		return st, err
	}
	err = json.Unmarshal(plain, &st)
	return st, err
}

func randomString() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
