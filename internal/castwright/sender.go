package castwright

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	queueSize = 100

	// tipMaxAge matches the world's own limit: it turns down anything older.
	tipMaxAge = 10 * time.Minute

	// liveMaxAge is how long word that the stream has started is worth passing on.
	liveMaxAge = 10 * time.Minute

	postTimeout = 10 * time.Second
	maxWait     = time.Minute // between tries
)

// tip is all the world takes. No name: a donor types their own, so it can't
// mean anything there.
type tip struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Cents int64     `json:"cents"`
}

// sender hands tips to a world, one at a time and in order.
type sender struct {
	world, token string
	http         *http.Client
	log          *slog.Logger
	queue        chan tip
	onAir        chan struct{} // the stream has started, and the world hasn't heard
	maxAge       time.Duration
	backoff      time.Duration // first wait after a failure

	mu   sync.Mutex
	seen map[string]time.Time // tips already queued → when they were given
}

func newSender(cfg Config, log *slog.Logger) *sender {
	return &sender{
		world: cfg.URL, token: cfg.Token, log: log,
		http: &http.Client{
			Timeout: postTimeout,
			// A world doesn't redirect. Whatever does isn't getting the token.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		queue: make(chan tip, queueSize), onAir: make(chan struct{}, 1), maxAge: tipMaxAge, backoff: time.Second,
		seen: map[string]time.Time{},
	}
}

// add queues a tip, unless it's old or already been through here. Catching up
// after a reconnect sends the same ones again.
func (s *sender) add(t tip) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, at := range s.seen {
		if s.stale(at) { // too old to be let in again anyway
			delete(s.seen, id)
		}
	}
	if _, dup := s.seen[t.ID]; dup || s.stale(t.At) {
		return
	}
	select {
	case s.queue <- t:
		s.seen[t.ID] = t.At
	default:
		s.log.Warn("dropped a tip: the queue is full", "id", t.ID)
	}
}

func (s *sender) stale(at time.Time) bool { return time.Since(at) > s.maxAge }

func (s *sender) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-s.queue:
			s.send(ctx, t)
		}
	}
}

// send tries until the world answers for good or the tip is too old to matter.
func (s *sender) send(ctx context.Context, t tip) {
	log := s.log.With("id", t.ID, "cents", t.Cents)
	for wait := s.backoff; !s.stale(t.At); wait = min(2*wait, maxWait) {
		retry, after := s.post(ctx, log, t)
		if !retry || !sleep(ctx, max(wait, min(after, maxWait))) {
			return
		}
	}
	log.Warn("dropped a tip: too old by now")
}

// goingLive has the world told that the stream has started. It's fine to say so twice.
func (s *sender) goingLive() {
	select {
	case s.onAir <- struct{}{}:
	default:
	}
}

// runLive is run for going live, on its own so that a stuck tip can't hold it up.
func (s *sender) runLive(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.onAir:
		}
		for start, wait := time.Now(), s.backoff; time.Since(start) < liveMaxAge; wait = min(2*wait, maxWait) {
			retry, after := s.postLive(ctx)
			if !retry {
				break
			}
			if !sleep(ctx, max(wait, min(after, maxWait))) {
				return
			}
		}
	}
}

func (s *sender) postLive(ctx context.Context) (retry bool, after time.Duration) {
	resp, err := s.do(ctx, http.MethodPost, "/api/live", nil)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("can't tell Questwright the stream has started, will retry", "err", err)
		}
		return true, 0
	}
	defer func() { _ = resp.Body.Close() }()
	switch code := resp.StatusCode; {
	case code == http.StatusTooManyRequests || code >= 500:
		s.log.Warn("Questwright is busy, will retry", "status", code)
		return true, retryAfter(resp)
	case code == http.StatusNotFound || code == http.StatusMethodNotAllowed:
		s.log.Info("this Questwright is too old to hear that the stream has started; tips still work")
	case code != http.StatusOK:
		s.log.Error("couldn't say the stream has started: " + explain(code))
	default:
		s.log.Info("told Questwright the stream has started")
	}
	return false, 0
}

func retryAfter(resp *http.Response) time.Duration {
	secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return time.Duration(secs) * time.Second
}

// post sends a tip once. retry says it's worth another go, no sooner than after.
func (s *sender) post(ctx context.Context, log *slog.Logger, t tip) (retry bool, after time.Duration) {
	body, err := json.Marshal(t)
	if err != nil {
		log.Error("dropped a tip", "err", err)
		return false, 0
	}
	resp, err := s.do(ctx, http.MethodPost, "/api/tips", body)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("can't reach Questwright, will retry", "err", err)
		}
		return true, 0
	}
	defer func() { _ = resp.Body.Close() }()
	switch code := resp.StatusCode; {
	case code == http.StatusTooManyRequests || code >= 500:
		log.Warn("Questwright is busy, will retry", "status", code)
		return true, retryAfter(resp)
	case code != http.StatusOK:
		log.Error("dropped a tip: " + explain(code))
		return false, 0
	}
	var res struct {
		Accepted bool   `json:"accepted"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res); err != nil {
		log.Error("dropped a tip: whatever answers at url isn't a Questwright world")
		return false, 0
	}
	if res.Accepted {
		log.Info("a tip reached the gods")
	} else {
		log.Info("the tip didn't count", "reason", res.Reason)
	}
	return false, 0
}

// check tries the address and the token without sending a tip, so a mistake
// shows up in the log now and not on the night's first tip.
func (s *sender) check(ctx context.Context) {
	resp, err := s.do(ctx, http.MethodGet, "/api/overlay", nil)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("can't reach Questwright yet", "err", err)
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		s.log.Error("tips won't get through: " + explain(resp.StatusCode))
		return
	}
	s.log.Info("Questwright is ready for tips", "world", s.world)
}

func (s *sender) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.world+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	return s.http.Do(req)
}

func explain(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "Questwright refused the token: token_file has to hold the same one as the world's stream_token_env"
	case http.StatusNotFound:
		return "no tips endpoint there: check the world in url, and that it has a stream_token_env"
	}
	return fmt.Sprintf("Questwright answered %d", status)
}

// sleep waits for d, or says false once ctx is done.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
