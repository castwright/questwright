package connections

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Handshake is an OAuth sign-in with PKCE that ends in a grant for us to keep.
// What it's for travels with the browser in a short-lived cookie, sealed so the
// browser can neither read nor change it.
type Handshake struct {
	Key       []byte // seals the cookie; the vault's key is fine
	Label     string // what the cookie is sealed as, so one page's won't do for another's
	Cookie    string // its name
	Path      string // where it's sent back to
	PublicURL string // https://questwright.example
	Callback  string // the callback's path on it
	Now       func() time.Time
}

const handshakeTTL = 10 * time.Minute

// What can be wrong with a browser coming back from the platform.
var (
	ErrHandshakeExpired  = errors.New("the sign-in expired, or started in another browser")
	ErrHandshakeMismatch = errors.New("the sign-in isn't the one this browser started")
)

// Declined is the platform sending the browser back without a grant.
type Declined struct{ Code, Description string }

func (d *Declined) Error() string { return "declined: " + d.Code }

type handshakeState struct {
	State    string          `json:"s"`
	Verifier string          `json:"v"`
	Expires  time.Time       `json:"e"`
	For      json.RawMessage `json:"f"`
}

func (h *Handshake) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handshake) redirectURL() string { return strings.TrimRight(h.PublicURL, "/") + h.Callback }

func (h *Handshake) cookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: h.Cookie, Value: value, Path: h.Path, MaxAge: maxAge, HttpOnly: true,
		Secure:   strings.HasPrefix(h.PublicURL, "https://"),
		SameSite: http.SameSiteLaxMode, // the provider's redirect back is a top-level GET
	}
}

// Begin sends the browser to p to grant scopes. purpose comes back from Open.
func (h *Handshake) Begin(w http.ResponseWriter, r *http.Request, p Provider, scopes []string, purpose any) error {
	to, err := h.Start(w, p, scopes, purpose)
	if err != nil {
		return err
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
	return nil
}

// Start is Begin for a page that links to p instead. It returns the address.
func (h *Handshake) Start(w http.ResponseWriter, p Provider, scopes []string, purpose any) (string, error) {
	what, err := json.Marshal(purpose)
	if err != nil {
		return "", err
	}
	st := handshakeState{State: randomString(), Verifier: oauth2.GenerateVerifier(), Expires: h.now().Add(handshakeTTL), For: what}
	plain, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	aead, err := newAEAD(h.Key)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, h.cookie(seal(aead, plain, []byte(h.Label)), int(handshakeTTL.Seconds())))
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(st.Verifier)}
	for k, v := range p.Endpoint.AuthParams {
		opts = append(opts, oauth2.SetAuthURLParam(k, v))
	}
	return p.config(h.redirectURL(), scopes).AuthCodeURL(st.State, opts...), nil
}

// Returned is a browser back from the platform with a code.
type Returned struct {
	h              *Handshake
	code, verifier string
}

// Open checks a browser that came back, and reads what Begin was told into
// purpose. The cookie's good for one try. The error is ErrHandshakeExpired,
// ErrHandshakeMismatch or a *Declined.
func (h *Handshake) Open(w http.ResponseWriter, r *http.Request, purpose any) (*Returned, error) {
	c, err := r.Cookie(h.Cookie)
	if err != nil {
		return nil, ErrHandshakeExpired
	}
	http.SetCookie(w, h.cookie("", -1))
	aead, err := newAEAD(h.Key)
	if err != nil {
		return nil, err
	}
	var st handshakeState
	plain, err := open(aead, c.Value, []byte(h.Label))
	if err != nil || json.Unmarshal(plain, &st) != nil || h.now().After(st.Expires) {
		return nil, ErrHandshakeExpired
	}
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(st.State)) != 1 {
		return nil, ErrHandshakeMismatch
	}
	if e := q.Get("error"); e != "" {
		return nil, &Declined{Code: e, Description: q.Get("error_description")}
	}
	if json.Unmarshal(st.For, purpose) != nil {
		return nil, ErrHandshakeExpired
	}
	return &Returned{h: h, code: q.Get("code"), verifier: st.Verifier}, nil
}

// Grant trades the code for what was granted.
func (b *Returned) Grant(ctx context.Context, p Provider) (Token, error) {
	tok, err := p.config(b.h.redirectURL(), nil).Exchange(ctx, b.code, oauth2.VerifierOption(b.verifier))
	if err != nil {
		return Token{}, err
	}
	return fromOAuth2(tok, scopesOf(tok)), nil
}

// Refreshed is t, or a new token for the same grant if t has run out.
func (p Provider) Refreshed(ctx context.Context, t Token) (Token, error) {
	tok, err := p.config("", nil).TokenSource(ctx, t.OAuth2()).Token()
	if err != nil {
		return Token{}, err
	}
	return fromOAuth2(tok, t.Scopes), nil
}

// Revoke asks the platform to forget a grant. typ is the adapter type. On YouTube
// that ends everything the person granted this app, not just the one token.
func Revoke(ctx context.Context, client *http.Client, typ string, p Provider, t Token) error {
	if p.Endpoint.RevokeURL == "" {
		return fmt.Errorf("%s has nowhere to revoke a grant", typ)
	}
	form := url.Values{"token": {t.AccessToken}}
	if typ == "twitch" {
		form.Set("client_id", p.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Endpoint.RevokeURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if typ == "kick" {
		req.SetBasicAuth(p.ClientID, p.ClientSecret)
	}
	resp, err := client.Do(req)
	if err != nil {
		// A url.Error only names the address, which has no token in it.
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("revoking: %s", resp.Status)
	}
	return nil
}

func randomString() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
