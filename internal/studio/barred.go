package studio

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/castwright/questwright/internal/login"
)

// barred is a streamer the operator took out. They stay out until the operator lets
// them back, whatever they're called by then.
type barred struct {
	ID     string    `json:"id"`     // to let them back by
	Who    string    `json:"who"`    // for the operator
	Idents []string  `json:"idents"` // every platform identity they had
	Since  time.Time `json:"since"`
}

var keptOut = &problem{status: http.StatusForbidden, title: "You can't connect a channel here", detail: "Whoever runs this server took your channel out. If that's a mistake, it's them to ask. You can still play."}

func noRoom(typ string) *problem {
	return &problem{status: http.StatusConflict, title: "Sign-ups are full", detail: "This server already plays in as many " + login.Title(typ) + " chats as it can. Try again another day, or run your own server."}
}

// isBarred reports whether any of these identities is kept out. Call it in a turn.
func (s *Service) isBarred(idents []string) bool {
	return slices.ContainsFunc(s.st.Barred, func(b barred) bool {
		return slices.ContainsFunc(b.Idents, func(id string) bool { return slices.Contains(idents, id) })
	})
}

// barredNow is isBarred in a turn of its own.
func (s *Service) barredNow(ctx context.Context, idents []string) (is bool, err error) {
	err = s.inTurn(ctx, func(context.Context) error { is = s.isBarred(idents); return nil })
	return is, err
}

// isFull reports whether an adapter plays in all the channels it may.
func (s *Service) isFull(adapter string) bool { return s.playing(adapter) >= s.c.MaxChannels }

// playing is how many channels an adapter plays in, the config's included.
func (s *Service) playing(adapter string) (n int) {
	for _, w := range s.c.Net.Worlds() {
		for _, c := range w.Channels {
			if c.Adapter == adapter {
				n++
			}
		}
	}
	return n
}

// letBack lifts a bar. They still have to connect again themselves.
func (s *Service) letBack(w http.ResponseWriter, r *http.Request, _ pass) error {
	if err := s.inTurn(r.Context(), func(ctx context.Context) error {
		next := s.st.clone()
		next.Barred = slices.DeleteFunc(next.Barred, func(b barred) bool { return b.ID == r.PostFormValue("id") })
		if len(next.Barred) == len(s.st.Barred) {
			return nil // they're back already
		}
		return s.save(ctx, next)
	}); err != nil {
		return err
	}
	http.Redirect(w, r, passPath, http.StatusSeeOther)
	return nil
}
