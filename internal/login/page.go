package login

import (
	"html/template"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/castwright/questwright/internal/look"
)

var loginPage = look.Page("login", "sign in", `{{if not .SignedIn}}
<h1>Sign in to play</h1>
<p>Use the account you watch on. You have one hero in each world on this server, the same one in chat and in the game.</p>
<p>{{range .Platforms}}<a class="btn go" href="/login/{{.}}">{{title .}}</a>{{end}}</p>
{{else}}
<h1>Signed in as {{.Display}}</h1>
{{with .Pending}}
<div class="warn">
<p><strong>Linking {{.Display}} ({{.Identity}}) retires a hero.</strong> Both sides had heroes; the stronger side stays and these stop:</p>
<ul>{{range $w, $lvl := .Retire}}<li>{{$w}} — level {{$lvl}}</li>{{end}}</ul>
<form method="post" action="/login/confirm"><input type="hidden" name="csrf" value="{{$.CSRF}}">
<button>Link and retire</button><button name="cancel" value="1">Cancel</button></form>
</div>
{{end}}
<h2>Linked</h2>
<ul>{{range .Identities}}<li><code>{{.}}</code>{{if gt (len $.Identities) 1}}
<form class="in" method="post" action="/login/unlink"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.}}">
<button aria-label="Unlink {{.}}">Unlink</button></form>{{end}}</li>{{end}}</ul>
{{with .Unlinked}}<p>Link another: {{range .}}<a class="btn" href="/login/{{.}}">{{title .}}</a>{{end}}</p>{{end}}
{{if .Password}}<h2>Password</h2>
<p>Whoever knows this account's password can link themselves to it from chat. You don't need it to sign in here.</p>
<form method="post" action="/login/password"><input type="hidden" name="csrf" value="{{.CSRF}}">
<button>Remove the password</button></form>{{end}}
<h2>Play on IRC</h2>
<form method="post" action="/login/code"><input type="hidden" name="csrf" value="{{.CSRF}}">
<button>Get a link code</button></form>
<form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><p><button>Sign out</button></p></form>
{{end}}`, template.FuncMap{"title": Title})

var messagePage = look.Page("msg", `{{.Title}}`, `<h1>{{.Title}}</h1><p>{{.Detail}}</p><p><a class="btn" href="/login">Back</a></p>`, nil)

var titles = map[string]string{"twitch": "Twitch", "youtube": "YouTube", "kick": "Kick", "discord": "Discord"}

// Title is a platform's name as people write it.
func Title(typ string) string {
	if t, ok := titles[typ]; ok {
		return t
	}
	return typ
}

type pageView struct {
	meView
	Unlinked []string
	Password bool // the account has one
}

func (s *Service) page(w http.ResponseWriter, r *http.Request) {
	me, err := s.view(w, r)
	if err != nil {
		s.unsure(w, r, err)
		return
	}
	v := pageView{meView: me}
	for _, p := range v.Platforms {
		if !slices.ContainsFunc(v.Identities, func(id string) bool { return strings.HasPrefix(id, p+"|") }) {
			v.Unlinked = append(v.Unlinked, p)
		}
	}
	v.Password = v.SignedIn && s.accts.HasPassword(r.Context(), v.Account)
	sort.Strings(v.Identities)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = loginPage.Execute(w, v)
}

func (s *Service) message(w http.ResponseWriter, status int, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = messagePage.Execute(w, struct{ Title, Detail string }{title, detail})
}
