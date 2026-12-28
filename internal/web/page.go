package web

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/i18n"
	"github.com/thevibeworks/ccx/internal/insight"
)

// Pages are html/template files under templates/, with one shell around
// all of them. CSS and JS are embedded and served from /static with a
// content hash in the name: nothing is ever fetched from another host.

func asset(name string) string {
	data, err := assets.ReadFile("static/" + name)
	if err != nil {
		panic(err) // embedded at build time; a miss is a broken build
	}
	return string(data)
}

func assetURL(name string) string {
	sum := sha256.Sum256([]byte(asset(name)))
	return "/static/" + name + "?v=" + hex.EncodeToString(sum[:5])
}

// assetURLs is computed once; the files cannot change under a binary.
var assetURLs = map[string]string{
	"fonts.css": assetURL("fonts.css"), "house.css": assetURL("house.css"), "app.css": assetURL("app.css"),
	"app.js": assetURL("app.js"),
}

// inlineCSS is every stylesheet in one, with the faces inside it: an
// exported page is a single file and still looks like itself.
var inlineCSS = sync.OnceValue(func() string {
	fonts := asset("fonts.css")
	for _, name := range []string{"fonts/sans.woff2", "fonts/mono.woff2"} {
		fonts = strings.Replace(fonts, name+"?v=1", "data:font/woff2;base64,"+base64.StdEncoding.EncodeToString([]byte(asset(name))), 1)
	}
	return fonts + asset("house.css") + asset("app.css")
})

func handleStatic(w http.ResponseWriter, r *http.Request) {
	sub, _ := fs.Sub(assets, "static")
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.StripPrefix("/static/", http.FileServerFS(sub)).ServeHTTP(w, r)
}

// page is what every template gets. Data is the page's own part.
type page struct {
	loc
	Title  string
	Active string // which destination is current
	Theme  string // light | dark | "" (follow the system)
	Class  string // body class
	Crumb  []crumb
	Export bool
	Data   any
}

type crumb struct{ Label, Href, Title string }

func (p page) CSS() []string {
	return []string{assetURLs["fonts.css"], assetURLs["house.css"], assetURLs["app.css"]}
}
func (p page) JS() string { return assetURLs["app.js"] }

// Reports says whether there is anything under Insights. A tab that opens
// an empty page is a promise not kept.
func (p page) Reports() bool {
	reports, err := insight.ListReports()
	return p.Active == "insights" || err == nil && len(reports) > 0
}

func (p page) InlineCSS() template.CSS { return template.CSS(inlineCSS()) }    //nolint:gosec // our own files
func (p page) InlineJS() template.JS   { return template.JS(asset("app.js")) } //nolint:gosec // our own file

// Strings carries the js.* messages to the page script.
func (p page) Strings() map[string]string {
	out := map[string]string{}
	for k, v := range i18n.Catalog(p.Code()) {
		if name, ok := strings.CutPrefix(k, "js."); ok {
			out[name] = v
		}
	}
	return out
}

// Small helpers for templates, which can only call exported methods.

func (p page) N(key string, count int) string { return p.n(key, count) }
func (p page) ID(s string) string             { return sanitizeID(s) }
func (p page) Clip(s string) string           { return clip(oneLine(s), 90) }
func (p page) Cost(usd float64) string        { return formatCost(usd) }

// grip is the edge between two panes: it can be dragged.
type grip struct{ Pane, Label, Hint string }

func (p page) Grip(pane string) grip { return grip{pane, p.T("pane." + pane), p.T("tip.resets")} }

// jump is a place a reader goes back to. Each is also a key, and the rail
// prints it: that is how the keys are learned.
type jump struct{ Act, Label, Key, Icon string }

func (p page) Jumps() []jump {
	return []jump{
		{"top", p.T("jump.top"), "g", "M3 2.5h10M8 14V6M4.5 9 8 5.5 11.5 9"},
		{"prev", p.T("jump.prev"), "K", "M8 13.5v-11M3.5 7 8 2.5 12.5 7"},
		{"next", p.T("jump.next"), "J", "M8 2.5v11M3.5 9 8 13.5 12.5 9"},
		{"answer", p.T("jump.answer"), "a", "M4 14V2.5h8.5L10.5 6l2 3.5H4"},
		{"failed", p.T("jump.failed"), "e", "m4 4 8 8m0-8-8 8"},
		{"end", p.T("jump.end"), "G", "M3 13.5h10M8 2v8M4.5 7 8 10.5 11.5 7"},
	}
}

func (p page) StatusHTML(st status) template.HTML {
	var b strings.Builder
	p.Data = st
	_ = templates.ExecuteTemplate(&b, "status", p)
	return template.HTML(b.String()) //nolint:gosec // html/template wrote it
}

func (p page) Bones() []struct{} { return make([]struct{}, 9) }

func (p page) Languages() []i18n.LocaleInfo { return i18n.Locales() }

// themeFor resolves the theme: ?theme= for one view, then the config
// file. Anything but light and dark follows the system.
func themeFor(r *http.Request) string {
	t := config.Theme()
	if r != nil && r.URL.Query().Get("theme") != "" {
		t = r.URL.Query().Get("theme")
	}
	if t == "light" || t == "dark" {
		return t
	}
	return ""
}

func newPage(r *http.Request, active, title string) page {
	return page{loc: locFrom(r), Active: active, Title: title, Theme: themeFor(r)}
}

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"count": formatCount,
	"tilde": tildePath,
	"shape": shapeSVG,
	"safe":  func(s string) template.HTML { return template.HTML(s) }, //nolint:gosec // only our renderers' output
}).ParseFS(assets, "templates/*.html"))

func renderPage(w http.ResponseWriter, name string, p page) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ExecuteTemplate(w, name, p); err != nil {
		// Headers are gone by now; leave the reason where a person can see it.
		fmt.Fprintf(w, "\n<!-- %s -->", template.HTMLEscapeString(err.Error()))
	}
}

// renderNotFoundPage says what could not be found, and offers a bug
// report with the facts a maintainer needs already filled in.
func renderNotFoundPage(w http.ResponseWriter, r *http.Request, kind, detail string) {
	failing := r.URL.String()
	body := "### What I tried to access\n\n```\n" + failing + "\n```\n\n" +
		"### What I expected\n\n_Replace this with what you expected to see._\n\n" +
		"### What actually happened\n\nccx web returned a 404 page.\n\n"
	title := "404: " + kind + " not found"
	if detail != "" {
		title = "404: " + detail
		body += "Detail from the 404 page: `" + detail + "`\n\n"
	}
	body += "### Environment\n\n- Timestamp: " + time.Now().Format(time.RFC3339) + "\n" +
		"- User-Agent: `" + r.UserAgent() + "`\n" +
		"- ccx version: _(paste output of `ccx --version` here)_\n"

	p := newPage(r, "", "")
	p.Title = p.T("title.not_found")
	label := p.T("notfound.kind_" + kind)
	if label == "notfound.kind_"+kind {
		label = kind
	}
	p.Data = map[string]string{
		"Heading": p.T("notfound.title", label),
		"Detail":  detail,
		"URL":     failing,
		"Report": "https://github.com/thevibeworks/ccx/issues/new?labels=bug&title=" +
			url.QueryEscape(title) + "&body=" + url.QueryEscape(body),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_ = templates.ExecuteTemplate(w, "notfound.html", p)
}
