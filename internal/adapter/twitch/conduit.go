package twitch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"
)

// Twitch lists a bot under Chat Bots only where its chat is read with the app's own
// token, and a plain WebSocket won't take that one. A conduit will, and can deliver
// over the WebSocket we have anyway, so there's still no public address to set up.
//
// The conduit lasts as long as the chat session: made before it, deleted after it.
// One left behind by a crash is Twitch's to clear away, 72 hours on. An app can have
// five, and we don't delete ones we didn't make: they may be another server's.

const (
	// attachWithin leaves time to fall back to the bot's token: Twitch hangs up on a
	// session that has nothing to do 10 seconds in.
	attachWithin = 5 * time.Second
	createWithin = 5 * time.Second
	deleteWithin = 5 * time.Second
	attachTries  = 4
)

// route is how the chat session's subscriptions are made: as whom, and to where.
type route struct {
	api     *helix
	to      transport
	conduit bool
}

// transport is where Twitch sends a subscription's events.
type transport map[string]string

func toSession(id string) transport { return transport{"method": "websocket", "session_id": id} }
func toConduit(id string) transport { return transport{"method": "conduit", "conduit_id": id} }

// conduit is one of the app's, with a single shard.
type conduit struct {
	api    *helix
	tokens oauth2.TokenSource
	id     string
}

// openConduit makes a conduit for the chat session. nil means doing without: being
// on the list isn't worth going deaf for.
func (r *connection) openConduit(ctx context.Context) *conduit {
	if !r.a.cfg.Conduit {
		return nil
	}
	api, ts := r.appAPI(ctx)
	if api == nil {
		return nil // appAPI has said why
	}
	// Seen through even if ctx ends meanwhile: one we never got the ID of can't be deleted.
	create, cancel := context.WithTimeout(context.WithoutCancel(ctx), createWithin)
	defer cancel()
	id, err := api.createConduit(create)
	if err != nil {
		r.withoutConduit(ctx, err)
		return nil
	}
	return &conduit{api: api, tokens: ts, id: id}
}

func (r *connection) withoutConduit(ctx context.Context, err error) {
	if ctx.Err() == nil {
		r.a.log.Warn("no conduit, so chat is read with the bot's token and the bot isn't listed under Chat Bots", "err", err)
	}
}

// attach points the conduit at a WebSocket session.
func (c *conduit) attach(ctx context.Context, session string) error {
	ctx, cancel := context.WithTimeout(ctx, attachWithin)
	defer cancel()
	return c.api.attachShard(ctx, c.id, session)
}

// follow is attach for a session Twitch is moving. It's worth more than one try, and
// the old connection is read until it's done.
func (c *conduit) follow(ctx context.Context, session string) error {
	wait := subscribeRetry
	for try := 1; ; try++ {
		err := c.attach(ctx, session)
		if err == nil || try == attachTries || !sleep(ctx, wait) {
			return err
		}
		wait *= 2
	}
}

// close deletes the conduit, and its subscriptions with it, even when ctx is over.
func (c *conduit) close(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deleteWithin)
	defer cancel()
	return c.api.deleteConduit(ctx, c.id)
}

// createConduit makes a conduit with one shard and returns its ID.
func (h *helix) createConduit(ctx context.Context) (string, error) {
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := h.do(ctx, http.MethodPost, "/eventsub/conduits", nil, map[string]int{"shard_count": 1}, &resp); err != nil {
		return "", fmt.Errorf("creating a conduit: %w", err)
	}
	if len(resp.Data) == 0 || resp.Data[0].ID == "" {
		return "", errors.New("creating a conduit: Twitch gave no ID")
	}
	return resp.Data[0].ID, nil
}

// attachShard sends the conduit's only shard to a WebSocket session. Twitch can
// accept the request and still turn the shard down.
func (h *helix) attachShard(ctx context.Context, conduit, session string) error {
	var resp struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	err := h.do(ctx, http.MethodPatch, "/eventsub/conduits/shards", nil, map[string]any{
		"conduit_id": conduit,
		"shards":     []any{map[string]any{"id": "0", "transport": toSession(session)}},
	}, &resp)
	if err == nil && len(resp.Errors) > 0 {
		err = errors.New(resp.Errors[0].Message)
	}
	if err != nil {
		return fmt.Errorf("attaching to the conduit: %w", err)
	}
	return nil
}

// deleteConduit ends a conduit. One that's already gone is fine.
func (h *helix) deleteConduit(ctx context.Context, id string) error {
	err := h.do(ctx, http.MethodDelete, "/eventsub/conduits", url.Values{"id": {id}}, nil, nil)
	if notFound(err) {
		return nil
	}
	return err
}

func notFound(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}
