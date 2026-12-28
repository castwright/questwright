package twitch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/oauth2"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// checking is an adapter whose token checks get these answers, then only good ones.
func checking(log io.Writer, statuses ...int) (a *Adapter, calls *int) {
	calls = new(int)
	return &Adapter{log: slog.New(slog.NewTextHandler(log, nil)), http: &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		status := http.StatusOK
		if *calls < len(statuses) {
			status = statuses[*calls]
		}
		*calls++
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"client_id":"cid"}`))}, nil
	})}}, calls
}

var someToken = oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"})

// Twitch having trouble doesn't make a grant bad. Twitch turning it down does.
func TestRevalidateOutlastsTwitchTrouble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		a, calls := checking(&log, 503, 500, 429, 200, 503, 401)
		start := time.Now()
		if err := a.revalidate(t.Context(), someToken); !errors.Is(err, errInvalid) {
			t.Errorf("revalidate = %v; want the 401", err)
		}
		// An hour, three tries a minute apart, another hour, and one more try.
		if took := time.Since(start); *calls != 6 || took != 2*time.Hour+4*time.Minute {
			t.Errorf("%d checks in %v", *calls, took)
		}
		if n := strings.Count(log.String(), "WARN"); n != 2 {
			t.Errorf("%d warnings; want one for each spell:\n%s", n, &log)
		}
	})
}

// The app's token is only for the badge, so losing it doesn't stop the bot.
func TestDeadAppTokenIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _ := checking(io.Discard, 401)
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Minute)
		defer cancel()
		r := &connection{a: a, hub: connectedHub(), fail: func(err error) { t.Errorf("the run ended: %v", err) }}
		var app atomic.Pointer[helix]
		old := &helix{}
		app.Store(old)
		r.keepApp(ctx, &app, someToken)
		if got := app.Load(); got == nil || got == old {
			t.Errorf("app = %v; want a new one", got)
		}
	})
}
