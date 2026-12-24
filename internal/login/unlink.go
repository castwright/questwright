package login

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"

	"github.com/castwright/questwright/account"
)

var unlinkPage = template.Must(template.New("unlink").Funcs(template.FuncMap{"title": Title}).Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>questwright — unlink</title><style>` + Style + `</style>
<h1>Unlink {{title .Platform}} <code>{{.ID}}</code>?</h1>
{{if .Changed}}<div class="warn"><p><strong>Something changed since you last saw this,</strong> so nothing's unlinked yet. Have another look.</p></div>{{end}}
<ul>
{{if .Plan.Heroes}}<li>It goes back to its own heroes, and starts a new one anywhere else:
<ul>{{range $w, $lvl := .Plan.Heroes}}<li>{{$w}} — level {{$lvl}}</li>{{end}}</ul></li>
{{else}}<li>It starts a new hero.</li>{{end}}
<li>The heroes you're playing now stay with what's still linked. Want this one to keep them? Unlink the others instead.</li>
{{if .SignsIn}}{{if .Plan.EndsSessions}}<li>Browsers signed in with it are signed out{{if .Here}}, this one included{{end}}.</li>
{{else}}<li>Browsers signed in with it stay signed in{{if .Here}}, this one included{{end}}, but on its own account and not this one.</li>{{end}}{{end}}
{{if .Old}}<li>This browser is signed out: it signed in too long ago to tell which account it used.</li>{{end}}
{{if .Plan.Password}}<li>This account has a password, and unlinking doesn't change it: whoever knows it can come back from chat with <code>!link {{.Plan.Account}} &lt;password&gt;</code>. To stop that, <a href="/login">remove the password</a> as well.</li>{{end}}
</ul>
{{if or .Runs.Channels .Runs.Worlds}}<div class="warn">
<p><strong>What it runs here goes with it.</strong> Whoever signs in with it next runs these. You won't from this account.</p>
<ul>{{range .Runs.Channels}}<li>{{.Title}} on {{title .Platform}}, playing in {{.World}}</li>{{end}}
{{range .Runs.Worlds}}<li>The world {{.}}, and its settings</li>{{end}}</ul>
</div>{{end}}
{{with .Runs.Tokens}}<div class="warn">
<p><strong>This account's stream token stops working</strong> in {{range $i, $w := .}}{{if $i}}, {{end}}{{$w}}{{end}}. If you still stream there, make a new one at <a href="/studio">/studio</a> and put it in your overlay and tip tools.</p>
</div>{{end}}
<form method="post" action="/login/unlink"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="id" value="{{.Plan.Identity}}"><input type="hidden" name="seen" value="{{.Seen}}">
<button name="confirm" value="1">Unlink it</button><a class="btn" href="/login">Never mind</a></form>`))

// unlink takes an identity off the account, once they've seen what goes with it.
func (s *Service) unlink(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.Session(r)
	if !ok {
		http.Error(w, "signed out", http.StatusUnauthorized)
		return
	}
	if !CheckCSRF(r, sess) {
		http.Error(w, "bad CSRF token", http.StatusForbidden)
		return
	}
	ctx, id := r.Context(), r.PostFormValue("id")
	platform, name, _ := strings.Cut(id, "|")
	plan, err := s.accts.PlanLeave(ctx, sess.Account, sess.ident, id)
	if err != nil {
		s.cantUnlink(w, err)
		return
	}
	var runs Runs
	if s.runs != nil {
		runs = s.runs(ctx, sess.Account, id)
	}
	seen := digest(plan, runs)
	confirmed := r.PostFormValue("confirm") != ""
	if confirmed && r.PostFormValue("seen") == seen {
		if err := s.accts.Leave(ctx, plan); err != nil {
			s.cantUnlink(w, err)
			return
		}
		s.message(w, http.StatusOK, "Unlinked", Title(platform)+" "+name+" is on its own now.")
		return
	}
	v := struct {
		Plan               account.LeavePlan
		Platform, ID, CSRF string
		SignsIn, Here, Old bool
		Runs               Runs
		Seen               string // what this page says, so a confirm can't be for anything else
		Changed            bool
	}{
		Plan: plan, Platform: platform, ID: name, CSRF: sess.CSRF, Runs: runs, Seen: seen, Changed: confirmed,
		SignsIn: account.IsPlatform(platform), Here: sess.ident == id, Old: sess.ident == "",
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if confirmed {
		w.WriteHeader(http.StatusConflict)
	}
	_ = unlinkPage.Execute(w, v)
}

// digest sums up what a page says will happen, so a confirm can't be for
// anything else.
func digest(said ...any) string {
	blob, _ := json.Marshal(said)
	h := sha256.Sum256(blob)
	return hex.EncodeToString(h[:])
}

func (s *Service) cantUnlink(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, account.ErrNotLinked):
		s.message(w, http.StatusNotFound, "Not linked", "That isn't linked to your account.")
	case errors.Is(err, account.ErrOnlyIdentity):
		s.message(w, http.StatusConflict, "That's the only one", "Without it, nobody could sign in to this account again. Link another one first.")
	case errors.Is(err, account.ErrAskerLeft):
		s.askerLeft(w)
	case errors.Is(err, account.ErrStalePlan):
		s.message(w, http.StatusConflict, "Couldn't unlink", "Something changed just now, so nothing's unlinked. Try again.")
	case errors.Is(err, account.ErrHeroesUnread):
		s.log.Error("login: unlinking failed", "err", err)
		s.message(w, http.StatusServiceUnavailable, "Couldn't unlink", "Couldn't check every world for heroes just now. Try again.")
	default:
		s.log.Error("login: unlinking failed", "err", err)
		s.message(w, http.StatusInternalServerError, "Something broke", "Unlinking failed. Try again.")
	}
}
