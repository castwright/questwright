package twitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/oauth2"
)

// helix talks to Twitch's API as one token's owner.
type helix struct {
	http     *http.Client
	apiURL   string // https://api.twitch.tv/helix
	idURL    string // https://id.twitch.tv
	clientID string
	tokens   oauth2.TokenSource
}

// identity is who a token belongs to and which app issued it.
type identity struct {
	ClientID string   `json:"client_id"`
	Login    string   `json:"login"`
	UserID   string   `json:"user_id"`
	Scopes   []string `json:"scopes"`
}

// How a line is tried again when Twitch is too busy. busyWait is a var so tests can
// shorten it.
var busyWait = time.Second

const (
	sendTries   = 3
	maxBusyWait = time.Minute // Twitch counts by the minute
)

// errInvalid is Twitch turning a token down, not failing to answer.
var errInvalid = errors.New("validate: Twitch doesn't accept the token")

// renewer is a token source that can replace a token before it runs out.
type renewer interface {
	Renew(bad string) (*oauth2.Token, error)
}

// validate asks Twitch who the token belongs to. Twitch wants every token
// validated at start and hourly after. It can turn one down before its time, so
// that's refreshed once before it counts as an answer.
func validate(ctx context.Context, hc *http.Client, idURL string, ts oauth2.TokenSource) (identity, error) {
	tok, err := ts.Token()
	if err != nil {
		return identity{}, err
	}
	id, err := whose(ctx, hc, idURL, tok)
	if r, ok := ts.(renewer); ok && errors.Is(err, errInvalid) {
		if tok, err = r.Renew(tok.AccessToken); err != nil {
			return identity{}, err
		}
		return whose(ctx, hc, idURL, tok)
	}
	return id, err
}

// whose is validate for one token.
func whose(ctx context.Context, hc *http.Client, idURL string, tok *oauth2.Token) (identity, error) {
	var id identity
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, idURL+"/oauth2/validate", nil)
	if err != nil {
		return id, err
	}
	req.Header.Set("Authorization", "OAuth "+tok.AccessToken)
	resp, err := hc.Do(req)
	if err != nil {
		return id, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return id, errInvalid
	}
	if resp.StatusCode != http.StatusOK {
		return id, fmt.Errorf("validate: %s", resp.Status)
	}
	err = json.NewDecoder(resp.Body).Decode(&id)
	return id, err
}

// apiError is a non-2xx answer from Helix.
type apiError struct {
	Status  int
	Message string
	Reset   time.Time // on a 429, when Twitch will listen again; zero if it didn't say
}

func (e *apiError) Error() string { return fmt.Sprintf("helix %d: %s", e.Status, e.Message) }

func (h *helix) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	tok, err := h.tokens.Token()
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := h.apiURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("Client-Id", h.clientID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		ae := &apiError{Status: resp.StatusCode, Message: e.Message}
		if at, err := strconv.ParseInt(resp.Header.Get("Ratelimit-Reset"), 10, 64); err == nil {
			ae.Reset = time.Unix(at, 0)
		}
		return ae
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); errors.Is(err, io.EOF) {
			return errEmpty
		} else if err != nil {
			return err
		}
	}
	return nil
}

// errEmpty is a good status with nothing after it.
var errEmpty = errors.New("empty answer")

type user struct {
	ID    string `json:"id"`
	Login string `json:"login"`
}

// knownUsers is users, except that a login Twitch won't even look up is left out
// and handed back in bad. One of those fails the whole request, so it's split
// until the bad one is on its own.
func (h *helix) knownUsers(ctx context.Context, logins []string) (found map[string]user, bad []string, err error) {
	found, err = h.users(ctx, logins)
	var ae *apiError
	if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		return found, nil, err
	}
	if len(logins) == 1 {
		return map[string]user{}, logins, nil
	}
	found = map[string]user{}
	for _, half := range [][]string{logins[:len(logins)/2], logins[len(logins)/2:]} {
		f, b, err := h.knownUsers(ctx, half)
		if err != nil {
			return nil, nil, err
		}
		maps.Copy(found, f)
		bad = append(bad, b...)
	}
	return found, bad, nil
}

// users looks up accounts by login.
func (h *helix) users(ctx context.Context, logins []string) (map[string]user, error) {
	out := map[string]user{}
	for i := 0; i < len(logins); i += 100 {
		q := url.Values{}
		for _, l := range logins[i:min(i+100, len(logins))] {
			q.Add("login", l)
		}
		var resp struct {
			Data []user `json:"data"`
		}
		if err := h.do(ctx, http.MethodGet, "/users", q, nil, &resp); err != nil {
			return nil, err
		}
		for _, u := range resp.Data {
			out[u.Login] = u
		}
	}
	return out, nil
}

// streams reports which of these broadcasters are on air, by user ID.
func (h *helix) streams(ctx context.Context, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for i := 0; i < len(ids); i += 100 {
		q := url.Values{"first": {"100"}}
		for _, id := range ids[i:min(i+100, len(ids))] {
			q.Add("user_id", id)
		}
		var resp struct {
			Data []struct {
				UserID string `json:"user_id"`
			} `json:"data"`
		}
		if err := h.do(ctx, http.MethodGet, "/streams", q, nil, &resp); err != nil {
			return nil, err
		}
		for _, s := range resp.Data {
			out[s.UserID] = true
		}
	}
	return out, nil
}

// subscribe creates an EventSub subscription on a WebSocket session and
// returns its ID. One that already exists is fine, but has no ID to give.
func (h *helix) subscribe(ctx context.Context, typ, version string, condition map[string]string, session string) (string, error) {
	body := map[string]any{
		"type": typ, "version": version, "condition": condition,
		"transport": map[string]string{"method": "websocket", "session_id": session},
	}
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	err := h.do(ctx, http.MethodPost, "/eventsub/subscriptions", nil, body, &resp)
	var ae *apiError
	switch {
	case errors.Is(err, errEmpty), errors.As(err, &ae) && ae.Status == http.StatusConflict:
		return "", nil
	case err != nil || len(resp.Data) == 0:
		return "", err
	}
	return resp.Data[0].ID, nil
}

// unsubscribe ends a subscription. One that's already gone is fine.
func (h *helix) unsubscribe(ctx context.Context, id string) error {
	err := h.do(ctx, http.MethodDelete, "/eventsub/subscriptions", url.Values{"id": {id}}, nil, nil)
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
		return nil
	}
	return err
}

// send posts a chat message as the token's owner.
//
// A line Twitch was too busy to take surely wasn't sent, so it's tried again.
func (h *helix) send(ctx context.Context, broadcasterID, senderID, text string) error {
	for try := 1; ; try++ {
		err := h.sendOnce(ctx, broadcasterID, senderID, text)
		var ae *apiError
		if !errors.As(err, &ae) || ae.Status != http.StatusTooManyRequests || try == sendTries {
			return err
		}
		if !sleep(ctx, min(max(time.Until(ae.Reset), busyWait), maxBusyWait)) {
			return err
		}
	}
}

func (h *helix) sendOnce(ctx context.Context, broadcasterID, senderID, text string) error {
	var resp struct {
		Data []struct {
			IsSent     bool `json:"is_sent"`
			DropReason *struct {
				Message string `json:"message"`
			} `json:"drop_reason"`
		} `json:"data"`
	}
	err := h.do(ctx, http.MethodPost, "/chat/messages", nil, map[string]string{
		"broadcaster_id": broadcasterID, "sender_id": senderID, "message": text,
	}, &resp)
	if err != nil {
		return err
	}
	if len(resp.Data) > 0 && !resp.Data[0].IsSent {
		reason := "unknown"
		if d := resp.Data[0].DropReason; d != nil {
			reason = d.Message
		}
		return fmt.Errorf("message dropped: %s", reason)
	}
	return nil
}

type chatter struct {
	UserID    string `json:"user_id"`
	UserLogin string `json:"user_login"`
}

// chatters lists who's in a channel's chat, lurkers included. The token's
// owner must be the broadcaster or one of their moderators.
func (h *helix) chatters(ctx context.Context, broadcasterID, moderatorID string) ([]chatter, error) {
	var all []chatter
	cursor := ""
	for {
		q := url.Values{"broadcaster_id": {broadcasterID}, "moderator_id": {moderatorID}, "first": {"1000"}}
		if cursor != "" {
			q.Set("after", cursor)
		}
		var resp struct {
			Data       []chatter `json:"data"`
			Pagination struct {
				Cursor string `json:"cursor"`
			} `json:"pagination"`
		}
		if err := h.do(ctx, http.MethodGet, "/chat/chatters", q, nil, &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Data...)
		if resp.Pagination.Cursor == "" || len(resp.Data) == 0 {
			return all, nil
		}
		cursor = resp.Pagination.Cursor
	}
}
