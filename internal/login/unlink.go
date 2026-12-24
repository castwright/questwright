package login

import (
	"errors"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"github.com/castwright/questwright/account"
)

var unlinkPage = template.Must(template.New("unlink").Funcs(template.FuncMap{"title": Title}).Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>questwright — unlink</title><style>` + Style + `</style>
<h1>Unlink {{title .Platform}} <code>{{.ID}}</code>?</h1>
<ul>
{{if .Plan.Heroes}}<li>It goes back to its own heroes, and starts a new one anywhere else:
<ul>{{range $w, $lvl := .Plan.Heroes}}<li>{{$w}} — level {{$lvl}}</li>{{end}}</ul></li>
{{else}}<li>It starts a new hero.</li>{{end}}
<li>The heroes you're playing now stay with what's still linked. Want this one to keep them? Unlink the others instead.</li>
{{if .SignsIn}}{{if .Plan.EndsSessions}}<li>Browsers signed in with it are signed out{{if .Here}}, this one included{{end}}.</li>
{{else}}<li>Browsers signed in with it stay signed in{{if .Here}}, this one included{{end}}, but on its own account and not this one.</li>{{end}}{{end}}
{{if .Old}}<li>This browser is signed out: it signed in too long ago to tell which account it used.</li>{{end}}
</ul>
{{if or .Runs.Channels .Runs.Worlds}}<div class="warn">
<p><strong>What it runs here goes with it.</strong> Whoever signs in with it next runs these. You won't from this account, and its stream tokens stop working for them.</p>
<ul>{{range .Runs.Channels}}<li>{{.Title}} on {{title .Platform}}, playing in {{.World}}</li>{{end}}
{{range .Runs.Worlds}}<li>The world {{.}}, and its settings</li>{{end}}</ul>
</div>{{end}}
<form method="post" action="/login/unlink"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="id" value="{{.Plan.Identity}}">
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
	ids := s.accts.Identities(ctx, sess.Account)
	if slices.Contains(ids, id) && len(ids) == 1 { // a password could get back in, but not from here
		s.cantUnlink(w, account.ErrOnlyIdentity)
		return
	}
	if r.PostFormValue("confirm") != "" {
		if err := s.accts.Leave(ctx, sess.Account, id); err != nil {
			s.cantUnlink(w, err)
			return
		}
		s.message(w, http.StatusOK, "Unlinked", Title(platform)+" "+name+" is on its own now.")
		return
	}
	plan, err := s.accts.PlanLeave(ctx, sess.Account, id)
	if err != nil {
		s.cantUnlink(w, err)
		return
	}
	v := struct {
		Plan               account.LeavePlan
		Platform, ID, CSRF string
		SignsIn, Here, Old bool
		Runs               Runs
	}{
		Plan: plan, Platform: platform, ID: name, CSRF: sess.CSRF,
		SignsIn: account.IsPlatform(platform), Here: sess.ident == id, Old: sess.ident == "",
	}
	if s.runs != nil {
		v.Runs = s.runs(ctx, id)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = unlinkPage.Execute(w, v)
}

func (s *Service) cantUnlink(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, account.ErrNotLinked):
		s.message(w, http.StatusNotFound, "Not linked", "That isn't linked to your account.")
	case errors.Is(err, account.ErrOnlyIdentity):
		s.message(w, http.StatusConflict, "That's the only one", "Without it, nobody could sign in to this account again. Link another one first.")
	case errors.Is(err, account.ErrHeroesUnread):
		s.log.Error("login: unlinking failed", "err", err)
		s.message(w, http.StatusServiceUnavailable, "Couldn't unlink", "Couldn't check every world for heroes just now. Try again.")
	default:
		s.log.Error("login: unlinking failed", "err", err)
		s.message(w, http.StatusInternalServerError, "Something broke", "Unlinking failed. Try again.")
	}
}
