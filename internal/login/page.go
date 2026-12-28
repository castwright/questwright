package login

import (
	"html/template"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// Style is every sign-in page's stylesheet.
const Style = `body{font:16px system-ui;max-width:34rem;margin:3rem auto;padding:0 1rem;line-height:1.45}
a.btn,button{display:inline-block;font:inherit;padding:.45rem .9rem;margin:.2rem .3rem .2rem 0;border:1px solid #888;border-radius:6px;background:none;color:inherit;text-decoration:none;cursor:pointer}
.warn{border-left:4px solid #c80;padding:.4rem .9rem;margin:1.2rem 0}
code{font-size:1.1em}ul{padding-left:1.2rem}form.in{display:inline}`

var loginPage = template.Must(template.New("login").Funcs(template.FuncMap{"title": Title}).Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>questwright — sign in</title><style>` + Style + `</style>
{{if not .SignedIn}}
<h1>Sign in to play</h1>
<p>Use the account you watch on. You have one hero in each world on this server, the same one in chat and in the game.</p>
<p>{{range .Platforms}}<a class="btn" href="/login/{{.}}">{{title .}}</a>{{end}}</p>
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
{{end}}`))

var messagePage = template.Must(template.New("msg").Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>questwright — {{.Title}}</title><style>` + Style + `</style>
<h1>{{.Title}}</h1><p>{{.Detail}}</p><p><a class="btn" href="/login">Back</a></p>`))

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
