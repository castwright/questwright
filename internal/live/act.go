package live

import (
	"encoding/json"
	"net/http"

	"github.com/castwright/questwright/internal/ratelimit"
)

const (
	maxActBody = 1 << 10
	actRate    = 60 // a minute, from one address
)

// actRequest is POST /api/act: an offer from the hero's sheet, or
// {"do": "travel", "what": "<town>"}.
type actRequest struct {
	Do   string `json:"do"`
	What string `json:"what"`
}

type actView struct {
	meView
	Said string `json:"said"` // what came of it, as the command would say in chat
}

// act has the viewer's hero do something, like the chat command would.
func (a *API) act(w http.ResponseWriter, r *http.Request) {
	v, ok := a.poster(w, r)
	if !ok {
		return
	}
	if wait, ok := a.acts.Take(ratelimit.ClientIP(r, a.c.TrustForwarded), a.c.Now()); !ok {
		ratelimit.SetRetryAfter(w.Header(), wait)
		writeErr(w, http.StatusTooManyRequests, "too many at once")
		return
	}
	var req actRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxActBody)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad JSON")
		return
	}
	said, ok := a.c.Game.Act(v.Account, req.Do, req.What)
	if !ok {
		writeErr(w, http.StatusBadRequest, "do: no such thing")
		return
	}
	writeJSON(w, http.StatusOK, actView{meView: a.meView(r, v.Account), Said: said})
}
