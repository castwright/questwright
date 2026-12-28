package connections

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// ErrReconnect means a grant is missing or can't be refreshed: the streamer
// (or the bot's owner) has to connect again.
var ErrReconnect = errors.New("needs reconnecting")

// Limits on a refresh once it has begun.
const (
	refreshTimeout = 15 * time.Second
	saveTimeout    = 10 * time.Second
)

// RefreshEarly is how long before expiry a token is refreshed.
const RefreshEarly = 5 * time.Minute

// source is a grant's live access tokens.
type source struct {
	ctx context.Context
	cfg *oauth2.Config
	g   *grant
}

// TokenSource returns live access tokens for the grant at key, refreshing
// them RefreshEarly before expiry through cfg and saving every new token back
// to the vault. Errors wrap ErrReconnect when only a new sign-in will help.
//
// Once ctx ends no refresh begins, but one that has begun is seen through: the
// provider may already have swapped the refresh token, and losing the new one
// would mean signing in again.
func (v *Vault) TokenSource(ctx context.Context, cfg *oauth2.Config, key string) (oauth2.TokenSource, error) {
	v.writes.Lock()
	defer v.writes.Unlock()
	g := v.live[key]
	if g == nil {
		t, ok, err := v.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, fmt.Errorf("%s: no grant stored: %w", key, ErrReconnect)
		}
		g = &grant{vault: v, key: key, tok: t, saved: t.AccessToken}
		v.live[key] = g
	}
	return &source{ctx: ctx, cfg: cfg, g: g}, nil
}

// Token is the current token, or a new one if that's about to run out.
func (s *source) Token() (*oauth2.Token, error) {
	return s.g.token(s.ctx, s.cfg, func(t Token) bool {
		return t.AccessToken == "" || !t.Expiry.IsZero() && time.Until(t.Expiry) <= RefreshEarly
	})
}

// Renew is a new token in place of bad, which the platform has stopped taking
// before its time. If bad has been replaced already, it's what replaced it.
func (s *source) Renew(bad string) (*oauth2.Token, error) {
	return s.g.token(s.ctx, s.cfg, func(t Token) bool { return t.AccessToken == bad })
}

// grant is what everyone using one stored grant shares. A refresh token may work
// only once, so they take turns, and a new one that couldn't be saved is kept
// here until it is.
type grant struct {
	vault *Vault
	key   string

	mu    sync.Mutex
	tok   Token
	saved string // the access token that's in the vault
}

// token is the grant's token, refreshed first if it's stale.
func (g *grant) token(ctx context.Context, cfg *oauth2.Config, stale func(Token) bool) (*oauth2.Token, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if stale(g.tok) {
		t, err := refresh(ctx, cfg, g.tok)
		if err != nil {
			return nil, err
		}
		g.tok = t
	}
	if g.tok.AccessToken != g.saved {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
		defer cancel()
		if err := g.vault.refreshed(ctx, g.key, g.saved, g.tok); err != nil {
			return nil, fmt.Errorf("saving refreshed token: %w", err)
		}
		g.saved = g.tok.AccessToken
	}
	return g.tok.OAuth2(), nil
}

// refresh trades old's refresh token for a new token.
func refresh(ctx context.Context, cfg *oauth2.Config, old Token) (Token, error) {
	if old.RefreshToken == "" {
		return Token{}, fmt.Errorf("token expired and there's no refresh token: %w", ErrReconnect)
	}
	if err := ctx.Err(); err != nil {
		return Token{}, fmt.Errorf("refresh: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshTimeout)
	defer cancel()
	t, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: old.RefreshToken}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil && refused(re.Response.StatusCode) {
			return Token{}, fmt.Errorf("refresh rejected: %v: %w", err, ErrReconnect)
		}
		return Token{}, fmt.Errorf("refresh: %w", err) // a blip, or they're busy; try again later
	}
	if t.RefreshToken == "" { // only some providers rotate it
		t.RefreshToken = old.RefreshToken
	}
	scopes := scopesOf(t)
	if scopes == nil {
		scopes = old.Scopes
	}
	return fromOAuth2(t, scopes), nil
}

// refused reports whether a token endpoint's status is a no to this grant, and not
// just to asking right now.
func refused(status int) bool {
	return status >= 400 && status < 500 &&
		status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// OAuth2 is t as the oauth2 package has it.
func (t Token) OAuth2() *oauth2.Token {
	return &oauth2.Token{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, TokenType: t.TokenType, Expiry: t.Expiry}
}

func fromOAuth2(t *oauth2.Token, scopes []string) Token {
	return Token{AccessToken: t.AccessToken, RefreshToken: t.RefreshToken, TokenType: t.TokenType, Expiry: t.Expiry, Scopes: scopes}
}

// scopesOf reads the granted scopes from a token response, which providers
// send as a space-separated string or a JSON array.
func scopesOf(t *oauth2.Token) []string {
	switch v := t.Extra("scope").(type) {
	case string:
		return strings.Fields(v)
	case []any:
		var out []string
		for _, s := range v {
			if str, ok := s.(string); ok {
				out = append(out, str)
			}
		}
		return out
	}
	return nil
}
