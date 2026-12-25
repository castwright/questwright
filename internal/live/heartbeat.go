package live

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"time"

	"github.com/castwright/questwright/presence"
)

const (
	maxBeatBody = 4 << 10
	maxTabID    = 64
)

// beatRequest is POST /api/heartbeat. Visible and Player are only logged:
// the game tab is a second tab by design, so hidden or muted is normal.
type beatRequest struct {
	Tab     string `json:"tab"`
	Visible bool   `json:"visible"`
	Player  *struct {
		Playing bool `json:"playing"`
		Muted   bool `json:"muted"`
	} `json:"player"`
}

type beatView struct {
	Present    bool   `json:"present"`
	Superseded bool   `json:"superseded,omitempty"` // stop beating: a newer tab has it
	Reason     string `json:"reason,omitempty"`     // why this beat didn't count
	Next       int    `json:"next"`                 // seconds until the next beat
}

// poster is the signed-in viewer behind a POST. When there isn't one, or the
// CSRF token is off, it has already answered.
func (a *API) poster(w http.ResponseWriter, r *http.Request) (Viewer, bool) {
	v, ok, err := a.viewer(r)
	if err != nil {
		a.writeUnsure(w, r, err)
		return Viewer{}, false
	}
	if !ok {
		writeErr(w, http.StatusUnauthorized, "not signed in")
		return Viewer{}, false
	}
	if got := r.Header.Get("X-CSRF-Token"); got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(v.CSRF)) != 1 {
		writeErr(w, http.StatusForbidden, "missing or wrong X-CSRF-Token")
		return Viewer{}, false
	}
	return v, true
}

func (a *API) heartbeat(w http.ResponseWriter, r *http.Request) {
	v, ok := a.poster(w, r)
	if !ok {
		return
	}
	var req beatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBeatBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad JSON")
		return
	}
	if req.Tab == "" || len(req.Tab) > maxTabID {
		writeErr(w, http.StatusBadRequest, "tab: want an ID of 1-64 characters")
		return
	}
	res := a.c.Beat(presence.Beat{World: a.c.World, Account: v.Account, Session: v.Session, Tab: req.Tab})
	if res.Limited {
		w.Header().Set("Retry-After", "60")
		writeErr(w, http.StatusTooManyRequests, "too many heartbeats")
		return
	}
	log := a.log.With("account", v.Account, "visible", req.Visible)
	if req.Player != nil {
		log = log.With("playing", req.Player.Playing, "muted", req.Player.Muted)
	}
	log.Debug("heartbeat", "present", res.Present, "superseded", res.Superseded, "reason", res.Reason)
	writeJSON(w, http.StatusOK, beatView{
		Present: res.Present, Superseded: res.Superseded, Reason: res.Reason,
		Next: int(presence.BeatEvery / time.Second),
	})
}
