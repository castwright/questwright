package login

import (
	"errors"
	"html/template"
	"net/http"
	"strings"

	"github.com/castwright/questwright/account"
)

var passwordPage = template.Must(template.New("password").Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>questwright — remove the password</title><style>` + Style + `</style>
<h1>Remove the password of <code>{{.Plan.Account}}</code>?</h1>
{{if .Changed}}<div class="warn"><p><strong>Something changed since you last saw this,</strong> so the password's still there. Have another look.</p></div>{{end}}
<ul>
<li><code>!link {{.Plan.Account}} &lt;password&gt;</code> stops working for everyone, you included. You can't set another one.</li>
<li>Nobody's unlinked. These stay on the account, so if there's one you don't want, unlink it too:
<ul>{{range .Stays}}<li><code>{{.ID}}</code>{{if not .SignsIn}} — can't sign in on the web{{end}}</li>{{end}}</ul></li>
{{if .Stuck}}<li>The ones that can't sign in on the web keep playing. If one's ever unlinked, it takes a link code from somebody signed in to get it back.</li>{{end}}
</ul>
<form method="post" action="/login/password"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="seen" value="{{.Seen}}">
<button name="confirm" value="1">Remove it</button><a class="btn" href="/login">Never mind</a></form>`))

type stays struct {
	ID      string
	SignsIn bool
}

// removePassword takes the password off the account, once they've seen what that
// means. Whoever asks has signed in here with an identity on the account, and can
// again, so there's always a way in without it.
func (s *Service) removePassword(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.Session(r)
	if !ok {
		http.Error(w, "signed out", http.StatusUnauthorized)
		return
	}
	if !CheckCSRF(r, sess) {
		http.Error(w, "bad CSRF token", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	plan, err := s.accts.PlanRemovePassword(ctx, sess.Account, sess.ident)
	if err != nil {
		s.cantRemovePassword(w, err)
		return
	}
	if platform, _, _ := strings.Cut(sess.ident, "|"); !s.signsIn(platform) {
		s.message(w, http.StatusConflict, "You might need it",
			"This server has no "+Title(platform)+" sign-in any more, so you couldn't sign in like this again. Sign in with something else that's linked, and remove the password from there.")
		return
	}
	seen := digest(plan)
	confirmed := r.PostFormValue("confirm") != ""
	if confirmed && r.PostFormValue("seen") == seen {
		if err := s.accts.RemovePassword(ctx, plan); err != nil {
			s.cantRemovePassword(w, err)
			return
		}
		s.message(w, http.StatusOK, "Password removed", "Nobody can use it to get on this account any more.")
		return
	}
	v := struct {
		Plan    account.PasswordPlan
		Stays   []stays
		Stuck   bool // some of them can't sign in
		CSRF    string
		Seen    string
		Changed bool
	}{Plan: plan, CSRF: sess.CSRF, Seen: seen, Changed: confirmed}
	for _, id := range plan.Identities {
		platform, _, _ := strings.Cut(id, "|")
		on := stays{ID: id, SignsIn: s.signsIn(platform)}
		v.Stays = append(v.Stays, on)
		v.Stuck = v.Stuck || !on.SignsIn
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if confirmed {
		w.WriteHeader(http.StatusConflict)
	}
	_ = passwordPage.Execute(w, v)
}

func (s *Service) signsIn(platform string) bool {
	_, ok := s.providers[platform]
	return ok
}

func (s *Service) cantRemovePassword(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, account.ErrNoPassword):
		s.message(w, http.StatusNotFound, "No password", "This account doesn't have one.")
	case errors.Is(err, account.ErrAskerLeft):
		s.askerLeft(w)
	case errors.Is(err, account.ErrSignInAgain):
		s.message(w, http.StatusConflict, "Sign in again first", "This browser signed in too long ago to tell which account it used. Sign out, sign in again and then remove the password.")
	case errors.Is(err, account.ErrStalePlan):
		s.message(w, http.StatusConflict, "Couldn't remove it", "Something changed just now, so the password's still there. Try again.")
	default:
		s.log.Error("login: removing a password failed", "err", err)
		s.message(w, http.StatusInternalServerError, "Something broke", "Removing the password failed. Try again.")
	}
}
