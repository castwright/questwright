package live

import (
	"net/http"

	"github.com/castwright/questwright/internal/ratelimit"
)

const liveRate = 6 // a minute per streamer: each one can cost YouTube quota

// goingLive is the streamer's own tools saying they've gone live, or are about
// to. It's safe to repeat. There's nothing to say about it, so a body is ignored.
func (a *API) goingLive(w http.ResponseWriter, r *http.Request) {
	who, _, ok := a.streamer(w, r, func(t *tools) *ratelimit.Limit { return &t.live })
	if !ok {
		return
	}
	n := who.GoingLive()
	a.log.Info("told the stream is going live", "looking_at", n)
	writeJSON(w, http.StatusOK, map[string]int{"checking": n})
}
