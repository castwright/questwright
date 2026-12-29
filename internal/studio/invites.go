package studio

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/castwright/questwright/internal/login"
)

// invite is a code that lets one streamer in, once. The code itself is only
// ever shown to the operator who made it.
type invite struct {
	ID      string    `json:"id"`   // to list and revoke it by
	Hash    string    `json:"hash"` // hex SHA-256. The code is 80 random bits, so there's nothing to slow down
	Note    string    `json:"note,omitempty"`
	Made    time.Time `json:"made"`
	Expires time.Time `json:"expires"`
	Used    time.Time `json:"used,omitzero"`
	UsedBy  string    `json:"used_by,omitempty"` // the channel it let in
	Revoked bool      `json:"revoked,omitempty"`
}

const (
	maxNote      = 80
	keepInvites  = 90 * 24 * time.Hour // how long the list remembers one that's no use any more
	operatorTime = time.Hour
)

// inviteDays is how long a code can last.
var inviteDays = []int{7, 1, 30}

// newCode is a code for reading out or pasting: base32, so no 0, 1, 8 or 9.
func newCode() string {
	t := rand.Text()
	return t[:4] + "-" + t[4:8] + "-" + t[8:12] + "-" + t[12:16]
}

// hashCode takes a code however someone typed it.
func hashCode(code string) string {
	code = strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, strings.ToUpper(code))
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

// badInvite is the same whether a code never was, was used, ran out or was
// revoked: a stranger guessing learns nothing.
func (s *Service) badInvite() error {
	return &problem{status: http.StatusForbidden, title: "That invite code doesn't work", detail: "Check it for typos. Codes work once and run out, so you may need a new one from " + s.c.Contact.String() + "."}
}

// status is what's become of an invite. Call it in a turn.
func (s *Service) status(v invite) string {
	switch {
	case !v.Used.IsZero():
		return "used by " + v.UsedBy
	case v.Revoked:
		return "revoked"
	case !s.c.Now().Before(v.Expires):
		return "expired"
	case slices.ContainsFunc(s.st.Open, func(o op) bool { return o.Invite == v.Hash }):
		return "being used"
	}
	return "open"
}

// checkInvite says whether the code with this hash can let someone in. Call it in
// the turn that uses it, and two people with one code can't both get in.
func (s *Service) checkInvite(hash string) error {
	for _, v := range s.st.Invites {
		if subtle.ConstantTimeCompare([]byte(v.Hash), []byte(hash)) == 1 && s.status(v) == "open" {
			return nil
		}
	}
	return s.badInvite()
}

// pass is the operator's browser once it's shown the admin token. It's sealed in
// a cookie, so there's nothing to store.
type pass struct {
	CSRF    string    `json:"c"`
	Admin   string    `json:"a"` // the admin token's hash, so changing the token ends every pass
	Expires time.Time `json:"e"`
}

const (
	passCookie = "qw_studio_admin"
	passLabel  = "questwright studio operator"
	passPath   = "/studio/invites"
)

func (s *Service) adminHash() string {
	h := sha256.Sum256([]byte(s.c.AdminToken))
	return hex.EncodeToString(h[:])
}

func (s *Service) pass(r *http.Request) (pass, bool) {
	c, err := r.Cookie(passCookie)
	if err != nil {
		return pass{}, false
	}
	var p pass
	plain, err := s.sealer.Open(c.Value, passLabel)
	if err != nil || json.Unmarshal(plain, &p) != nil || !s.c.Now().Before(p.Expires) ||
		subtle.ConstantTimeCompare([]byte(p.Admin), []byte(s.adminHash())) != 1 {
		return pass{}, false
	}
	return p, true
}

func (s *Service) setPass(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: passCookie, Value: value, Path: passPath, MaxAge: maxAge, HttpOnly: true,
		Secure: strings.HasPrefix(s.c.PublicURL, "https://"), SameSite: http.SameSiteStrictMode,
	})
}

func (s *Service) enterInvites(w http.ResponseWriter, r *http.Request) {
	if err := s.limited(w, r, &s.admins); err != nil {
		s.fail(w, err)
		return
	}
	got, want := sha256.Sum256([]byte(r.PostFormValue("admin"))), sha256.Sum256([]byte(s.c.AdminToken))
	if s.c.AdminToken == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		s.c.Log.Warn("studio: wrong admin token", "remote", r.RemoteAddr)
		s.fail(w, &problem{status: http.StatusForbidden, title: "Not allowed", detail: "That admin token isn't right.", link: passPath, label: "Back"})
		return
	}
	plain, err := json.Marshal(pass{CSRF: rand.Text(), Admin: s.adminHash(), Expires: s.c.Now().Add(operatorTime)})
	if err != nil {
		s.fail(w, err)
		return
	}
	s.setPass(w, s.sealer.Seal(plain, passLabel), int(operatorTime.Seconds()))
	http.Redirect(w, r, passPath, http.StatusSeeOther)
}

// operator is a POST from someone who's shown the admin token.
func (s *Service) operator(do func(http.ResponseWriter, *http.Request, pass) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.pass(r)
		if !ok || subtle.ConstantTimeCompare([]byte(r.PostFormValue("csrf")), []byte(p.CSRF)) != 1 {
			s.fail(w, &problem{status: http.StatusForbidden, title: "Not allowed", detail: "Nothing changed. Enter the admin token again.", link: passPath, label: "Back"})
			return
		}
		if err := do(w, r, p); err != nil {
			s.fail(w, err)
		}
	}
}

type inviteRow struct {
	ID, Note, Status string
	Made, Expires    time.Time
	Open             bool
}

// streamerRow is somebody with a channel here.
type streamerRow struct {
	Channels []Channel // the first one says who, if they're to be taken out
}

type invitesView struct {
	In        bool
	Codes     bool // joining takes one
	Streamers []streamerRow
	Barred    []barred
	CSRF      string
	Code      string // the one just made
	Rows      []inviteRow
	Days      []int
	URL       string
}

func (s *Service) invites(w http.ResponseWriter, r *http.Request) {
	p, ok := s.pass(r)
	if err := s.showInvites(w, r, invitesView{In: ok, CSRF: p.CSRF}); err != nil {
		s.fail(w, err)
	}
}

func (s *Service) showInvites(w http.ResponseWriter, r *http.Request, v invitesView) error {
	v.Days, v.URL, v.Codes = inviteDays, s.c.PublicURL+"/studio", s.c.Enrollment == Invite
	if v.In {
		if err := s.inTurn(r.Context(), func(ctx context.Context) error {
			var err error
			if v.Streamers, err = s.streamers(ctx); err != nil {
				return err
			}
			v.Barred = s.st.Barred
			for _, i := range slices.Backward(s.st.Invites) {
				st := s.status(i)
				v.Rows = append(v.Rows, inviteRow{ID: i.ID, Note: i.Note, Status: st, Made: i.Made, Expires: i.Expires, Open: st == "open"})
			}
			return nil
		}); err != nil {
			return err
		}
	}
	s.render(w, http.StatusOK, invitesPage, v)
	return nil
}

func (s *Service) newInvite(w http.ResponseWriter, r *http.Request, p pass) error {
	days, err := strconv.Atoi(r.PostFormValue("days"))
	if err != nil || !slices.Contains(inviteDays, days) {
		days = inviteDays[0]
	}
	note := []rune(strings.TrimSpace(r.PostFormValue("note")))
	code, now := newCode(), s.c.Now().UTC()
	v := invite{
		ID: strings.ToLower(rand.Text()[:10]), Hash: hashCode(code), Note: string(note[:min(len(note), maxNote)]),
		Made: now, Expires: now.Add(time.Duration(days) * 24 * time.Hour),
	}
	if err := s.inTurn(r.Context(), func(ctx context.Context) error {
		next := s.st.clone()
		next.Invites = append(slices.DeleteFunc(next.Invites, func(o invite) bool { return now.Sub(o.Expires) > keepInvites }), v)
		return s.save(ctx, next)
	}); err != nil {
		return err
	}
	return s.showInvites(w, r, invitesView{In: true, CSRF: p.CSRF, Code: code})
}

func (s *Service) revokeInvite(w http.ResponseWriter, r *http.Request, _ pass) error {
	if err := s.inTurn(r.Context(), func(ctx context.Context) error {
		next := s.st.clone()
		i := slices.IndexFunc(next.Invites, func(v invite) bool { return v.ID == r.PostFormValue("id") })
		if i < 0 || s.status(next.Invites[i]) != "open" {
			return nil // it's already no use to anyone
		}
		next.Invites[i].Revoked = true
		return s.save(ctx, next)
	}); err != nil {
		return err
	}
	http.Redirect(w, r, passPath, http.StatusSeeOther)
	return nil
}

// streamers is everyone who's connected a channel, in the order of their first.
func (s *Service) streamers(ctx context.Context) ([]streamerRow, error) {
	var out []streamerRow
	at := map[string]int{} // account → its row
	for _, w := range s.c.Net.Worlds() {
		for _, c := range w.Channels {
			if c.FromConfig {
				continue
			}
			acct, err := s.runs(ctx, c)
			if err != nil {
				return nil, err
			}
			i, ok := at[acct]
			if !ok {
				i = len(out)
				at[acct], out = i, append(out, streamerRow{})
			}
			out[i].Channels = append(out[i].Channels, c)
		}
	}
	return out, nil
}

// runs is the account behind a channel.
func (s *Service) runs(ctx context.Context, c Channel) (string, error) {
	if c.ID == "" {
		return "", nil
	}
	acct, err := s.c.Net.Holder(ctx, c.ident())
	if acct == "" {
		acct = c.ident()
	}
	return acct, err
}

// removeStreamer takes out whoever runs a channel, with every channel they have.
func (s *Service) removeStreamer(w http.ResponseWriter, r *http.Request, _ pass) error {
	var grants []owed
	var who string
	if err := s.inTurn(r.Context(), func(ctx context.Context) error {
		c, ok := s.c.Net.Channel(r.PostFormValue("adapter"), r.PostFormValue("channel"))
		// The ID too: someone else can have the name by now.
		if !ok || c.FromConfig || c.ID == "" || c.ID != r.PostFormValue("id") {
			return &problem{status: http.StatusNotFound, title: "They're not in", detail: "That channel isn't playing here any more, so there's nothing to take out.", link: passPath, label: "Back to the list"}
		}
		who = c.Title
		acct, err := s.runs(ctx, c)
		if err != nil {
			return err
		}
		h, err := s.holds(ctx, acct)
		if err != nil {
			return err
		}
		in := map[string][]Channel{}
		for _, c := range h.channels {
			in[c.World] = append(in[c.World], c)
		}
		if !slices.ContainsFunc(h.channels, func(o Channel) bool { return o.ident() == c.ident() }) {
			in[c.World] = append(in[c.World], c) // nobody's on the account, and it's still playing
		}
		// First of all, so they can't be back before they're out.
		b := barred{ID: strings.ToLower(rand.Text()[:10]), Who: c.Title + " on " + login.Title(c.Platform), Idents: slices.Compact(slices.Sorted(slices.Values(append(h.idents, c.ident())))), Since: s.c.Now().UTC()}
		next := s.st.clone()
		next.Barred = append(slices.DeleteFunc(next.Barred, func(o barred) bool { return slices.Contains(o.Idents, c.ident()) }), b)
		if err := s.save(ctx, next); err != nil {
			return err
		}
		for _, world := range slices.Sorted(maps.Keys(in)) {
			g, err := s.takeOut(ctx, acct, world, in[world], false)
			if err != nil {
				return err
			}
			grants = append(grants, g...)
		}
		return nil
	}); err != nil {
		return err
	}
	s.c.Log.Info("studio: the operator took a streamer out", "streamer", who, "channels", len(grants))
	went := s.cancel(context.WithoutCancel(r.Context()), grants)
	p := &problem{status: http.StatusOK, title: who + " is out", detail: "The game's left their chat, and the access they gave is deleted here. Heroes stay.", link: passPath, label: "Back to the list"}
	p.detail += " They can't connect again until you let them back in, on the list."
	for _, how := range went {
		if how == refused {
			p.detail += " The platform hasn't confirmed cancelling it on their side yet. We'll keep asking for a day."
			break
		}
	}
	s.message(w, p)
	return nil
}

func (s *Service) leaveInvites(w http.ResponseWriter, r *http.Request, _ pass) error {
	s.setPass(w, "", -1)
	http.Redirect(w, r, passPath, http.StatusSeeOther)
	return nil
}
