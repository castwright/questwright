// Package look is what every page but the play page has in common: the top bar,
// the footer and the stylesheet.
package look

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"html/template"
)

// CSS is the shared stylesheet. Leave comments out of it: html/template drops
// them, and then it's not what Hash hashed.
//
//go:embed look.css
var CSS string

// Hash is what a Content-Security-Policy knows a stylesheet by.
func Hash(css string) string {
	sum := sha256.Sum256([]byte(css))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

// Contact is who to ask about this server. The zero value is nobody in particular.
type Contact struct{ Name, URL string }

func (c Contact) String() string {
	if c.Name == "" {
		return "whoever runs this server"
	}
	return c.Name
}

// Head starts a page, up to where its own tags for the head go.
func Head(css string) string {
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="dark">
<link rel="icon" href="/front/icon.svg">
<style>` + css + `</style>
`
}

// Bar ends the head and starts the body. nav goes before the link to GitHub.
func Bar(nav string) string {
	return `</head>
<body>
<header class="top">
  <a class="brand" href="/"><img src="/front/icon.svg" alt="" width="36" height="36">questwright</a>
  <nav>` + nav + `<a href="https://github.com/castwright/questwright">GitHub</a></nav>
</header>
`
}

// Foot ends a page.
const Foot = `<footer>
  <p>Part of <a href="https://github.com/castwright">Castwright</a>, open source tools for streamers:
    <a href="https://github.com/castwright/castwright">castwright</a>,
    <a href="https://github.com/castwright/spritewright">spritewright</a>,
    <a href="https://github.com/castwright/chatwright">chatwright</a>
    and this one.</p>
  <p><a href="https://github.com/castwright/questwright/blob/main/LICENSE">AGPL-3.0</a></p>
</footer>
</body>
</html>
`

// Who defines the template "who", which names a Contact.
const Who = `{{define "who"}}{{if and .Name .URL}}<a href="{{.URL}}">{{.Name}}</a>{{else}}{{.}}{{end}}{{end}}`

// Page is a whole page. title and body are both templates.
func Page(name, title, body string, funcs template.FuncMap) *template.Template {
	return template.Must(template.New(name).Funcs(funcs).Parse(Who + Head(CSS) + `<title>questwright — ` + title + `</title>
` + Bar("") + `<main class="page">
` + body + `
</main>
` + Foot))
}
