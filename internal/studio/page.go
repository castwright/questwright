package studio

import (
	"html/template"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/castwright/questwright/internal/login"
	"github.com/castwright/questwright/internal/look"
)

// page is a whole page. title and body are both templates.
func page(name, title, body string) *template.Template {
	return look.Page(name, title, body, template.FuncMap{
		"title": login.Title,
		"day":   func(t time.Time) string { return t.UTC().Format("2 Jan 2006") },
	})
}

// revokePages is where someone takes our access back on the platform itself.
var revokePages = map[string]string{
	"twitch":  "https://www.twitch.tv/settings/connections",
	"youtube": "https://myaccount.google.com/permissions",
	"kick":    "https://kick.com/settings/connections",
}

var messagePage = page("message", `{{.Title}}`, `<h1>{{.Title}}</h1><p>{{.Detail}}</p>
<p>{{if .Link}}<a class="btn" href="{{.Link}}">{{.Label}}</a>{{end}}<a class="btn" href="/studio">Back to the studio</a></p>`)

func (s *Service) message(w http.ResponseWriter, p *problem) {
	s.render(w, p.status, messagePage, struct{ Title, Detail, Link, Label string }{p.title, p.detail, p.link, p.label})
}

func (s *Service) render(w http.ResponseWriter, status int, t *template.Template, v any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := t.Execute(w, v); err != nil {
		s.c.Log.Warn("studio: a page didn't finish", "page", t.Name(), "err", err)
	}
}

var onwardPage = page("onward", `connect`, `<h1>Over to {{title .Platform}}</h1>
<p>Sign in there with the account you stream on, and allow what it asks. You'll come straight back here.</p>
<p><a class="btn go" href="{{.URL}}">Continue to {{title .Platform}}</a><a class="btn" href="/studio">Never mind</a></p>`)

var leftPage = page("left", `you've left`, `{{define "at"}}<ul>{{range .}}<li><a href="{{.URL}}" rel="noreferrer">Apps connected to your {{title .Type}} account</a></li>{{end}}</ul>{{end}}
<h1>{{if .Gone}}{{range $i, $c := .Gone}}{{if $i}}, {{end}}{{.Title}}{{end}} {{if eq (len .Gone) 1}}is{{else}}are{{end}} out{{else}}That world is gone{{end}}</h1>
{{if .Gone}}<p>We've stopped playing there and deleted the access you gave us.</p>{{end}}
<p>Heroes stay on the server. Come back and they'll be where they were.</p>
{{with .Told}}<p>We've told {{range $i, $p := .}}{{if $i}} and {{end}}{{title $p.Type}}{{end}} too. To check, or to remove anything that's left:</p>
{{template "at" .}}{{end}}
{{with .Refused}}<p>We couldn't cancel it on the platform's side as well, so do that yourself:</p>
{{template "at" .}}{{end}}
{{with .Spared}}<p>We haven't asked Google to cancel it. Something else on this server uses the same YouTube channel, like its bot, and Google would disconnect that too. If you want all of it gone, do that yourself:</p>
{{template "at" .}}{{end}}
<p><a class="btn" href="/studio">Back to the studio</a></p>`)

type revokeAt struct{ Type, URL string }

func (s *Service) left(w http.ResponseWriter, out []owed, went map[string]outcome) {
	var v struct {
		Gone                  []Channel
		Told, Refused, Spared []revokeAt
	}
	for _, o := range out {
		v.Gone = append(v.Gone, o.Channel)
		list := &v.Refused
		switch went[o.ID] {
		case cancelled:
			list = &v.Told
		case spared:
			list = &v.Spared
		}
		if at := (revokeAt{Type: o.Channel.Platform, URL: revokePages[o.Channel.Platform]}); !slices.Contains(*list, at) {
			*list = append(*list, at)
		}
	}
	s.render(w, http.StatusOK, leftPage, v)
}

var tokenPage = page("token", `stream token`, `<h1>Your stream token</h1>
<div class="once"><code>{{.Token}}</code></div>
<p><strong>Copy it now.</strong> We only keep a fingerprint of it, so this is the one time you'll see it. If you had another, it's stopped working.</p>
<p>Your overlay or tip tool sends it as <code>Authorization: Bearer …</code> to:</p>
<ul><li>Heroes: <code>{{.URL}}/api/overlay</code></li><li>Tips: <code>{{.URL}}/api/tips</code></li></ul>
<p>Treat it like a password, and keep it off screen.</p>
<p><a class="btn" href="/studio">Back to the studio</a></p>`)

// platformView is one platform's part of the page.
type platformView struct {
	Type    string
	Linked  bool
	Full    bool     // there's no room for another
	Channel *Channel // nil if there's nothing connected
	Link    string   // where its viewers play
	Join    joinView
}

// joinView is the form that connects a channel, or connects it again.
type joinView struct {
	CSRF, Platform, Button string
	NeedsInvite            bool
	Contact                look.Contact // who has the codes
	Listed, PageOnly       bool         // what the boxes start as
	Quiet                  bool         // it can be page-only at all
	Own                    bool         // it plays in their own world already
	OwnWorld               string       // the ID of the one they have
	Room                   bool         // they have one, or could
	Shared                 string
}

type worldView struct {
	World
	CSRF   string
	Twitch bool // strict has something to check
}

type toolsView struct {
	CSRF, World string
	Made        time.Time
	Has         bool
}

type homeView struct {
	SignedIn  bool
	Invite    bool // joining takes a code
	Full      bool // there's no room for anybody new
	Barred    bool // they're kept out
	Contact   look.Contact
	Display   string
	CSRF      string
	Notice    string
	Member    bool
	Logins    []string
	Platforms []platformView
	Worlds    []worldView
	Tools     []toolsView
}

var notices = map[string]string{
	"connected":      "Connected. Type !rpg in your chat in a few seconds to check.",
	"connected-page": "Connected. The bot stays out of your chat, so tell your viewers where to play. There's something to paste below.",
	"saved":          "Saved.",
}

var homePage = page("home", `studio`, `{{define "join"}}<form method="post" action="/studio/connect"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="platform" value="{{.Platform}}">
<fieldset><legend>Where should it play?</legend>
<label><input type="radio" name="world" value="shared"{{if not .Own}} checked{{end}}> The shared world. Your viewers keep one hero across every streamer in it.</label>
{{if .Room}}<label><input type="radio" name="world" value="own"{{if .Own}} checked{{end}}> {{if .OwnWorld}}Your own world, <code>{{.OwnWorld}}</code>.{{else}}A world of your own. Your viewers' heroes only live there.{{end}}</label>
{{else}}<p class="dim">There's no room for more separate worlds right now.</p>{{end}}</fieldset>
<label><input type="checkbox" name="listed" value="1"{{if .Listed}} checked{{end}}> <strong>List my stream while I'm live.</strong> It goes on this site's front page, so other people's viewers can find you.</label>
{{if .Quiet}}<label><input type="checkbox" name="page_only" value="1"{{if .PageOnly}} checked{{end}}> <strong>Keep the bot out of my chat.</strong> It won't read or post anything there. It still sees who's watching, and your subs and cheers. Your viewers sign up and play on the game's page, so you'll need to tell them where it is.</label>{{end}}
{{if .NeedsInvite}}<label>Invite code <input type="text" name="invite" autocomplete="off" autocapitalize="characters" spellcheck="false" required></label>
<p class="dim">No code? Ask {{template "who" .Contact}} for one.</p>{{end}}
<button class="go">{{.Button}}</button></form>{{end}}
{{if not .SignedIn}}<h1>Bring your stream</h1>
<p>questwright is an idle RPG your viewers play from your chat. Connect your channel and it starts there. It works with OBS or anything else you stream with, and there's nothing to install.</p>
{{if .Full}}<p class="warn">Sign-ups are full right now. If your channel's in already, sign in to look after it.</p>
{{else if .Invite}}<p class="warn">It's invite only for now. If your channel isn't in yet, you'll need a code from {{template "who" .Contact}}, so get that first.</p>{{end}}
<p>Sign in with the account you stream on:</p>
<p>{{range .Logins}}<a class="btn go" href="/login/{{.}}?next=/studio">{{title .}}</a>{{end}}</p>
{{else}}<h1>{{.Display}}'s studio</h1>
{{with .Notice}}<p class="ok">{{.}}</p>{{end}}
{{if .Barred}}<p class="warn">Whoever runs this server took your channel out, so you can't connect one here. If that's a mistake, it's them to ask. You can still play.</p>
{{else}}{{if not .Member}}<p>Connect a channel and the game starts in its chat. You'll allow it on the platform's own page.</p>{{end}}
{{range .Platforms}}{{$type := .Type}}<h2>{{title .Type}}</h2>
{{if .Channel}}{{with .Channel}}<p><strong>{{.Title}}</strong> plays in <a href="/w/{{.World}}/">{{.World}}</a>.</p>{{end}}
<form method="post" action="/studio/listed"><input type="hidden" name="csrf" value="{{.Join.CSRF}}"><input type="hidden" name="platform" value="{{$type}}"><input type="hidden" name="channel" value="{{.Channel.Name}}">
{{if .Channel.Listed}}<p>Your stream's on the front page while you're live. <button>Take it off the list</button></p>{{else}}<p>Your stream isn't on the front page's list of who's live. <input type="hidden" name="listed" value="1"><button>List it</button></p>{{end}}</form>
{{if .Join.Quiet}}<form method="post" action="/studio/page-only"><input type="hidden" name="csrf" value="{{.Join.CSRF}}"><input type="hidden" name="platform" value="{{$type}}"><input type="hidden" name="channel" value="{{.Channel.Name}}">
{{if .Channel.PageOnly}}<p>The bot stays out of your chat. Your viewers sign up and play on <a href="/w/{{.Channel.World}}/">the game's page</a>, so tell them where it is. <button>Let the bot into my chat</button></p>{{else}}<p>The bot reads your chat and posts big moments there. <input type="hidden" name="page_only" value="1"><button>Keep it out of my chat</button></p>{{end}}</form>{{end}}
<h3>Tell your viewers</h3>
<p>For a panel, or a chat command of your own. Change it however you like.</p>
<p class="paste"><code>I'm playing questwright! It's an idle RPG: your hero fights and levels up while you watch. {{if .Channel.PageOnly}}Sign in at {{.Link}} and press "Make my hero", then keep the page open.{{else}}Type !rpg in chat to make one, or sign in at {{.Link}} and play from there.{{end}}</code></p>
<details><summary>Connect again, or switch worlds</summary>
<p>Do this if the game stopped hearing your chat, or you've renamed your channel.</p>{{template "join" .Join}}</details>
<details><summary>Take it out</summary>
<p>The game leaves your chat, and we delete the access you gave us. Heroes stay.</p>
<form method="post" action="/studio/leave"><input type="hidden" name="csrf" value="{{.Join.CSRF}}"><input type="hidden" name="platform" value="{{$type}}"><input type="hidden" name="channel" value="{{.Channel.Name}}"><button>Take {{.Channel.Title}} out</button></form></details>
{{else if .Full}}<p>Sign-ups are full. This server already plays in as many {{title .Type}} chats as it can.</p>
{{else if .Linked}}{{template "join" .Join}}
{{else}}<p>Stream here too? <a class="btn" href="/login/{{.Type}}?next=/studio">Link your {{title .Type}} account</a></p>{{end}}{{end}}{{end}}
{{range .Worlds}}<h2>Your world: {{.ID}}</h2>
<p><a href="/w/{{.ID}}/">Open its play page</a></p>
<form method="post" action="/studio/world"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="world" value="{{.ID}}">
<label><input type="checkbox" name="always_live" value="1"{{if .AlwaysLive}} checked{{end}}> <strong>Always live.</strong> Viewers with the game open gain levels even when you're not streaming.</label>
<label><input type="checkbox" name="strict" value="1"{{if .Strict}} checked{{end}}> <strong>Strict.</strong> Twitch viewers need the game open and a spot in your chat.{{if not .Twitch}} It does nothing until there's a Twitch channel here.{{end}}</label>
<button>Save</button></form>
<details><summary>Remove this world</summary>
<p>{{if .Channels}}This takes out {{range $i, $c := .Channels}}{{if $i}}, {{end}}{{.Title}}{{end}} too. {{end}}Its heroes stay on the server, so if you make a world of your own again, they're in it.</p>
<form method="post" action="/studio/world/remove"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="world" value="{{.ID}}"><button>Remove {{.ID}}</button></form></details>{{end}}
{{range .Tools}}<h2>Overlay and tips{{if gt (len $.Tools) 1}}: {{.World}}{{end}}</h2>
<p>A stream token lets your overlay see which of your viewers' heroes are online, and lets your tip tool help one of them. It never reaches another streamer's viewers.</p>
{{if .Has}}<p>You made one on {{day .Made}}.</p>{{end}}
<form method="post" action="/studio/token"><input type="hidden" name="csrf" value="{{.CSRF}}"><input type="hidden" name="world" value="{{.World}}"><button>{{if .Has}}Replace the token{{else}}Make a token{{end}}</button></form>{{end}}
<form method="post" action="/logout"><input type="hidden" name="csrf" value="{{.CSRF}}"><p><button>Sign out</button></p></form>
{{end}}`)

func (s *Service) home(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var v homeView
	sess, ok, err := s.c.Login.Lookup(r)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !ok {
		v.Invite, v.Contact = s.c.Enrollment == Invite, s.c.Contact
		v.Full = true
		for _, p := range s.c.Platforms {
			v.Logins = append(v.Logins, p.Type)
			v.Full = v.Full && s.isFull(p.Adapter)
		}
		s.render(w, http.StatusOK, homePage, v)
		return
	}
	h, err := s.holds(ctx, sess.Account)
	if err != nil {
		s.fail(w, err)
		return
	}
	v = homeView{
		SignedIn: true, Display: s.c.Login.Display(ctx, sess), CSRF: sess.CSRF,
		Notice: notices[r.URL.Query().Get("done")], Member: h.member(),
	}
	if v.Barred, err = s.barredNow(ctx, h.idents); err != nil {
		s.fail(w, err)
		return
	}
	join := joinView{
		CSRF: sess.CSRF, NeedsInvite: s.c.Enrollment == Invite && !v.Member, Contact: s.c.Contact, Listed: true,
		Room: len(h.worlds) > 0 || s.room() > 0, Shared: s.c.SharedWorld, OwnWorld: h.ownWorld(""),
	}
	for _, p := range s.c.Platforms {
		pv := platformView{Type: p.Type, Linked: h.linked(p.Type) != "", Full: s.isFull(p.Adapter), Join: join}
		pv.Join.Platform, pv.Join.Button, pv.Join.Quiet = p.Type, "Connect your "+login.Title(p.Type)+" channel", canBePageOnly(p.Type)
		had := false
		for _, c := range h.channels {
			if c.Platform != p.Type {
				continue
			}
			had = true
			cv := pv
			cv.Channel, cv.Link, cv.Join.OwnWorld, cv.Join.Button = &c, s.c.PublicURL+"/w/"+c.World+"/", h.ownWorld(c.World), "Connect again"
			cv.Join.Own, cv.Join.Listed, cv.Join.PageOnly = c.World == cv.Join.OwnWorld, c.Listed, c.PageOnly
			v.Platforms = append(v.Platforms, cv)
		}
		if !had {
			v.Platforms = append(v.Platforms, pv)
		}
	}
	var worlds []string // where they have anything
	for _, world := range h.worlds {
		worlds = append(worlds, world.ID)
		v.Worlds = append(v.Worlds, worldView{
			World: world, CSRF: sess.CSRF,
			Twitch: slices.ContainsFunc(world.Channels, func(c Channel) bool { return c.Platform == "twitch" }),
		})
	}
	for _, c := range h.channels {
		if !slices.Contains(worlds, c.World) {
			worlds = append(worlds, c.World)
		}
	}
	for _, id := range worlds {
		made, has := s.c.Net.HasStreamToken(ctx, id, sess.Account)
		v.Tools = append(v.Tools, toolsView{CSRF: sess.CSRF, World: id, Made: made, Has: has})
	}
	// Linked platforms first: the rest are an offer, not a job.
	slices.SortStableFunc(v.Platforms, func(a, b platformView) int {
		return strings.Compare(rank(a), rank(b))
	})
	s.render(w, http.StatusOK, homePage, v)
}

func rank(p platformView) string {
	switch {
	case p.Channel != nil:
		return "a"
	case p.Linked:
		return "b"
	}
	return "c"
}

var invitesPage = page("invites", `invites`, `<h1>{{if .Codes}}Invite codes{{else}}Streamers{{end}}</h1>
{{if not .In}}{{if .Codes}}<p>Each one lets a streamer connect their channel at <code>{{.URL}}</code>, once.</p>{{else}}<p>See who's connected a channel at <code>{{.URL}}</code>, and take them out if you need to.</p>{{end}}
<form method="post" action="/studio/invites/enter"><label>Admin token <input type="password" name="admin" autocomplete="off" required></label><button class="go">Continue</button></form>
{{else}}{{if .Codes}}{{with .Code}}<div class="once"><code>{{.}}</code></div>
<p><strong>Copy it now.</strong> It's stored hashed, so this is the one time you'll see it. Send it along with <code>{{$.URL}}</code>.</p>{{end}}
<h2>New code</h2>
<form method="post" action="/studio/invites"><input type="hidden" name="csrf" value="{{.CSRF}}">
<label>Who's it for? <span class="dim">Only you see this.</span> <input type="text" name="note" maxlength="80" autocomplete="off"></label>
<label>Works for <select name="days">{{range .Days}}<option value="{{.}}">{{.}} day{{if ne . 1}}s{{end}}</option>{{end}}</select></label>
<button class="go">Make a code</button></form>
<h2>Codes so far</h2>
{{if .Rows}}<ul>{{range .Rows}}<li>{{if .Note}}{{.Note}}{{else}}<span class="dim">no note</span>{{end}} — {{.Status}}<br><span class="dim">made {{day .Made}}, {{if .Open}}runs{{else}}ran{{end}} out {{day .Expires}}</span>
{{if .Open}}<form method="post" action="/studio/invites/revoke"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button>Revoke</button></form>{{end}}</li>{{end}}</ul>
{{else}}<p>None yet.</p>{{end}}{{end}}
{{if .Codes}}<h2>Who's in</h2>{{end}}
{{if .Streamers}}<ul>{{range .Streamers}}{{$first := index .Channels 0}}<li>{{range $i, $c := .Channels}}{{if $i}}, {{end}}<strong>{{$c.Title}}</strong> on {{title $c.Platform}} <span class="dim">in <a href="/w/{{$c.World}}/">{{$c.World}}</a></span>{{end}}
{{if $first.ID}}<details><summary>Take out</summary>
<p>The game leaves {{if eq (len .Channels) 1}}their chat{{else}}all of their chats{{end}}, and the access they gave is deleted. A world of their own goes too. Heroes stay. They can't come back until you let them.</p>
<form method="post" action="/studio/invites/remove"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="adapter" value="{{$first.Adapter}}"><input type="hidden" name="channel" value="{{$first.Name}}"><input type="hidden" name="id" value="{{$first.ID}}"><button>Take {{$first.Title}} out</button></form></details>{{end}}</li>{{end}}</ul>
{{else}}<p>Nobody's connected a channel yet.</p>{{end}}
{{if .Barred}}<h2>Kept out</h2>
<p>You took these out. They can't connect a channel until you let them back in.</p>
<ul>{{range .Barred}}<li>{{.Who}} <span class="dim">since {{day .Since}}</span>
<form method="post" action="/studio/invites/allow"><input type="hidden" name="csrf" value="{{$.CSRF}}"><input type="hidden" name="id" value="{{.ID}}"><button>Let them back in</button></form></li>{{end}}</ul>{{end}}
<form method="post" action="/studio/invites/done"><input type="hidden" name="csrf" value="{{.CSRF}}"><p><button>Done</button></p></form>{{end}}`)
