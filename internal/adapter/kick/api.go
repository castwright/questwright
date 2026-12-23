package kick

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"golang.org/x/oauth2"
)

// api is Kick's public API as one grant's owner (tokens nil: unauthenticated).
type api struct {
	http   *http.Client
	base   string
	tokens oauth2.TokenSource
}

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("kick %d: %s", e.Status, e.Message) }

func (a *api) do(ctx context.Context, method, path string, q url.Values, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := a.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if a.tokens != nil {
		tok, err := a.tokens.Token()
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		return &apiError{Status: resp.StatusCode, Message: e.Message}
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// publicKey fetches the key Kick signs webhooks with.
func (a *api) publicKey(ctx context.Context) (*rsa.PublicKey, error) {
	var resp struct {
		Data struct {
			PublicKey string `json:"public_key"`
		} `json:"data"`
	}
	if err := a.do(ctx, http.MethodGet, "/public-key", nil, nil, &resp); err != nil {
		return nil, err
	}
	return parseKey(resp.Data.PublicKey)
}

// me is the grant owner's user ID.
func (a *api) me(ctx context.Context) (int64, error) {
	var resp struct {
		Data []struct {
			UserID int64 `json:"user_id"`
		} `json:"data"`
	}
	if err := a.do(ctx, http.MethodGet, "/users", nil, nil, &resp); err != nil {
		return 0, err
	}
	if len(resp.Data) == 0 {
		return 0, errors.New("no user for this grant")
	}
	return resp.Data[0].UserID, nil
}

// channel looks a channel up by slug: its ID, which on Kick is the
// broadcaster's user ID, and whether it's live.
func (a *api) channel(ctx context.Context, slug string) (id int64, live bool, err error) {
	var resp struct {
		Data []struct {
			BroadcasterUserID int64  `json:"broadcaster_user_id"`
			Slug              string `json:"slug"`
			Stream            struct {
				IsLive bool `json:"is_live"`
			} `json:"stream"`
		} `json:"data"`
	}
	if err := a.do(ctx, http.MethodGet, "/channels", url.Values{"slug": {slug}}, nil, &resp); err != nil {
		return 0, false, err
	}
	if len(resp.Data) == 0 {
		return 0, false, fmt.Errorf("no channel %q", slug)
	}
	return resp.Data[0].BroadcasterUserID, resp.Data[0].Stream.IsLive, nil
}

// ensureSubscribed subscribes the grant owner's channel to the events it isn't
// already subscribed to, so a restart doesn't double them.
func (a *api) ensureSubscribed(ctx context.Context, events []string) error {
	var have struct {
		Data []struct {
			Event string `json:"event"`
		} `json:"data"`
	}
	if err := a.do(ctx, http.MethodGet, "/events/subscriptions", nil, nil, &have); err != nil {
		return err
	}
	var missing []map[string]any
	for _, e := range events {
		if !slices.ContainsFunc(have.Data, func(h struct {
			Event string `json:"event"`
		}) bool {
			return h.Event == e
		}) {
			missing = append(missing, map[string]any{"name": e, "version": 1})
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return a.do(ctx, http.MethodPost, "/events/subscriptions", nil, map[string]any{"events": missing, "method": "webhook"}, nil)
}

// send posts a chat line to a channel as the grant owner.
func (a *api) send(ctx context.Context, broadcasterID int64, text string) error {
	return a.do(ctx, http.MethodPost, "/chat", nil, map[string]any{
		"broadcaster_user_id": broadcasterID, "content": text, "type": "user",
	}, nil)
}
