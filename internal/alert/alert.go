// Package alert tells the operator things on Discord, through a webhook: an address
// that posts to one channel and needs no bot. Whoever has the address can post, so
// it's never logged.
package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	timeout  = 10 * time.Second
	waiting  = 50               // alerts that can queue up behind a slow Discord
	tries    = 4                // for each
	longest  = 30 * time.Second // the most we wait between them
	maxChars = 1900             // Discord takes 2000
)

// Discord sends alerts one at a time, in order. A nil one sends nothing.
type Discord struct {
	url   string
	http  *http.Client
	log   *slog.Logger
	queue chan string
	pause time.Duration // before the first retry
}

// New checks address and returns what sends to it. Nothing's sent until Run.
func New(address string, log *slog.Logger) (*Discord, error) {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" { // err has the address in it
		return nil, errors.New("not an https:// address")
	}
	return newDiscord(address, log), nil
}

func newDiscord(address string, log *slog.Logger) *Discord {
	return &Discord{url: address, http: &http.Client{Timeout: timeout}, log: log, queue: make(chan string, waiting), pause: time.Second}
}

// Send queues text and returns at once. What strangers wrote has to go through Plain
// first.
func (d *Discord) Send(text string) {
	if d == nil {
		return
	}
	select {
	case d.queue <- text:
	default:
		d.log.Warn("alert dropped: too many are waiting for Discord")
	}
}

// Run sends what's queued until ctx is over.
func (d *Discord) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case text := <-d.queue:
			if err := d.deliver(ctx, text); err != nil && ctx.Err() == nil {
				d.log.Warn("alert not delivered", "err", err)
			}
		}
	}
}

// deliver tries text until Discord takes it, or says it never will.
func (d *Discord) deliver(ctx context.Context, text string) (err error) {
	wait := d.pause
	for try := range tries {
		if try > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(min(wait, longest)):
			}
			wait *= 2
		}
		var again bool
		var asked time.Duration
		if again, asked, err = d.post(ctx, text); err == nil || !again {
			return err
		}
		wait = max(wait, asked)
	}
	return err
}

// post says whether it's worth trying again, and how long Discord wants us to wait.
func (d *Discord) post(ctx context.Context, text string) (again bool, wait time.Duration, err error) {
	if r := []rune(text); len(r) > maxChars {
		text = string(r[:maxChars]) + "…"
	}
	body, err := json.Marshal(map[string]any{
		"content":          text,
		"allowed_mentions": map[string]any{"parse": []string{}}, // nobody gets pinged, whatever a name says
		"flags":            1 << 2,                              // no previews of links
	})
	if err != nil {
		return false, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.url, bytes.NewReader(body))
	if err != nil {
		return false, 0, errors.New("can't make a request to that address")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.http.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the rest of it is the address
		}
		return true, 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 300 {
		return false, 0, nil
	}
	secs, _ := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64)
	again = resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
	return again, time.Duration(secs * float64(time.Second)), fmt.Errorf("Discord says %s", resp.Status)
}

var plain = strings.NewReplacer(func() (pairs []string) {
	for _, c := range "\\*_~`|>#[]()<@:-" {
		pairs = append(pairs, string(c), "\\"+string(c))
	}
	return append(pairs, "\n", " ", "\r", " ")
}()...)

// Plain is s the way it was written, with nothing in it that Discord would format,
// link or turn into a mention.
func Plain(s string) string { return plain.Replace(s) }
