package server

import (
	"net/http"
	"time"
)

// stallTimeout is how long somebody gets to take each piece of an answer. It's
// less than drainTimeout: a change waits for the requests inside a world.
var stallTimeout = 10 * time.Second

// cutStalled hangs up on whoever stops reading what h sends them. Each write has
// its own time, so a slow line or a stream that never ends is fine.
func cutStalled(h http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w := timedWriter{ResponseWriter: rw, rc: http.NewResponseController(rw)}
		w.extend()
		h.ServeHTTP(w, r)
		w.extend() // the end of it is sent after we return
	})
}

// timedWriter gives every write a fresh deadline.
type timedWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

// extend can't fail on a real connection, and a test recorder never stalls.
func (w timedWriter) extend() { _ = w.rc.SetWriteDeadline(time.Now().Add(stallTimeout)) }

func (w timedWriter) WriteHeader(status int) {
	w.extend()
	w.ResponseWriter.WriteHeader(status)
}

func (w timedWriter) Write(p []byte) (int, error) {
	w.extend()
	return w.ResponseWriter.Write(p)
}

// Unwrap is for http.ResponseController: the event stream flushes through it.
func (w timedWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
