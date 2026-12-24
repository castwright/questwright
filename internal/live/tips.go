package live

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/castwright/questwright/internal/ratelimit"
)

const (
	tipRate     = 30    // tips a minute per streamer
	maxTipBody  = 4096  // bytes
	maxTipID    = 200   // bytes
	maxTipCents = 50000 // $500: past this it's more likely a mistake than a tip

	// tipMaxAge is how far a tip's time may be from ours: late ones are news
	// nobody remembers by now. tipMemory has to outlast it, both ways.
	tipMaxAge = 10 * time.Minute
	tipMemory = time.Hour
)

// tipRequest is everything a tip may say. The donor types their own name and
// message on a tip, so neither can mean anything here, and neither is taken.
type tipRequest struct {
	ID    string    `json:"id"`    // the tip's own ID, so it counts once
	At    time.Time `json:"at"`    // when it was given
	Cents int64     `json:"cents"` // US cents; 0 when there's no exchange rate
}

type tipResult struct {
	Accepted bool   `json:"accepted"`
	Reason   string `json:"reason,omitempty"` // why it didn't count
}

// tipLog remembers which tips have been counted. It's in memory, so a restart
// within tipMaxAge can count one twice. The rate limit keeps it small.
type tipLog struct {
	mu   sync.Mutex
	seen map[string]time.Time
}

// first reports whether id is new, and remembers it.
func (l *tipLog) first(id string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, at := range l.seen {
		if now.Sub(at) > tipMemory {
			delete(l.seen, k)
		}
	}
	if _, dup := l.seen[id]; dup {
		return false
	}
	if l.seen == nil {
		l.seen = map[string]time.Time{}
	}
	l.seen[id] = now
	return true
}

// tip takes one tip from the streamer's own tools. A tip that doesn't count is
// still a 200: sending it again wouldn't change the answer.
func (a *API) tip(w http.ResponseWriter, r *http.Request) {
	who, t, ok := a.streamer(w, r, func(t *tools) *ratelimit.Limit { return &t.tip })
	if !ok {
		return
	}
	var req tipRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTipBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "want JSON with id, at and cents, and nothing else")
		return
	}
	switch {
	case req.ID == "" || len(req.ID) > maxTipID:
		writeErr(w, http.StatusBadRequest, "id: want 1-200 characters")
		return
	case req.At.IsZero():
		writeErr(w, http.StatusBadRequest, "at: want the time of the tip")
		return
	case req.Cents < 0:
		writeErr(w, http.StatusBadRequest, "cents: must not be negative")
		return
	}
	res := a.countTip(req, who, t)
	a.log.Info("tip", "id", req.ID, "cents", req.Cents, "accepted", res.Accepted, "reason", res.Reason)
	writeJSON(w, http.StatusOK, res)
}

func (a *API) countTip(req tipRequest, who Streamer, t *tools) tipResult {
	now := a.c.Now()
	switch age := now.Sub(req.At); {
	case age > tipMaxAge:
		return tipResult{Reason: "stale"}
	case age < -tipMaxAge:
		return tipResult{Reason: "future"} // somebody's clock is off
	}
	if !t.tips.first(req.ID, now) {
		return tipResult{Reason: "duplicate"}
	}
	if !who.Tip(min(req.Cents, maxTipCents)) {
		return tipResult{Reason: "no_effect"}
	}
	return tipResult{Accepted: true}
}
