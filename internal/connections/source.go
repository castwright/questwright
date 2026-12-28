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

// TokenSource returns live access tokens for the grant at key, refreshing
// them RefreshEarly before expiry through cfg and saving every new token back
// to the vault. Errors wrap ErrReconnect when only a new sign-in will help.
//
// Once ctx ends no refresh begins, but one that has begun is seen through: the
// provider may already have swapped the refresh token, and losing the new one
// would mean signing in again.
func (v *Vault) TokenSource(ctx context.Context, cfg *oauth2.Config, key string) (oauth2.TokenSource, error) {
	t, ok, err := v.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%s: no grant stored: %w", key, ErrReconnect)
	}
	ref := &refresher{ctx: ctx, cfg: cfg, refresh: t.RefreshToken}
	s := &savingSource{
		base:  oauth2.ReuseTokenSourceWithExpiry(t.OAuth2(), ref, RefreshEarly),
		vault: v, ctx: ctx, key: key, last: t.AccessToken, scopes: t.Scopes,
	}
	return s, nil
}

// refresher trades the refresh token for a new access token every time it's
// asked; ReuseTokenSourceWithExpiry decides when to ask.
type refresher struct {
	ctx     context.Context
	cfg     *oauth2.Config
	mu      sync.Mutex
	refresh string
}

func (r *refresher) Token() (*oauth2.Token, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refresh == "" {
		return nil, fmt.Errorf("token expired and there's no refresh token: %w", ErrReconnect)
	}
	if err := r.ctx.Err(); err != nil {
		return nil, fmt.Errorf("refresh: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), refreshTimeout)
	defer cancel()
	t, err := r.cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: r.refresh}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil && refused(re.Response.StatusCode) {
			return nil, fmt.Errorf("refresh rejected: %v: %w", err, ErrReconnect)
		}
		return nil, fmt.Errorf("refresh: %w", err) // a blip, or they're busy; try again later
	}
	if t.RefreshToken != "" {
		r.refresh = t.RefreshToken // some providers rotate it
	} else {
		t.RefreshToken = r.refresh
	}
	return t, nil
}

// refused reports whether a token endpoint's status is a no to this grant, and not
// just to asking right now.
func refused(status int) bool {
	return status >= 400 && status < 500 &&
		status != http.StatusRequestTimeout && status != http.StatusTooManyRequests
}

// savingSource writes every new token back to the vault.
type savingSource struct {
	base   oauth2.TokenSource
	vault  *Vault
	ctx    context.Context
	key    string
	scopes []string

	mu   sync.Mutex
	last string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	t, err := s.base.Token()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.AccessToken != s.last {
		scopes := scopesOf(t)
		if scopes == nil {
			scopes = s.scopes
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), saveTimeout)
		defer cancel()
		if err := s.vault.refreshed(ctx, s.key, s.last, fromOAuth2(t, scopes)); err != nil {
			return nil, fmt.Errorf("saving refreshed token: %w", err)
		}
		s.last = t.AccessToken
	}
	return t, nil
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
