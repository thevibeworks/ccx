package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// The start screen: every session, newest first. A workspace, a
// provider, a period and a star are filters over this one list, never
// separate places.

type sessionRow struct {
	Href      string
	ID        string
	Title     string
	Note      string // the first prompt, when the title does not already say it
	Workspace string
	WsParent  string
	WsHref    string
	Provider  string
	Tag       string
	Model     string
	Asks      int
	Cost      string
	CostTip   string
	NoPrice   bool
	When      string
	Stamp     string
	Live      bool
	Starred   bool
	Shape     string
}

type groupView struct {
	Label, Parent, Href string
	Count               string
	Cost, CostTip       string
	Rows                []sessionRow
}

type option struct {
	Value, Label, Href string
	On                 bool
}

type workspaceView struct {
	Parent, Name, Path, Href string
	Count                    int
	On                       bool
	Memory                   int
	MemoryHref               string
}

type sessionsView struct {
	Query      sessionsQuery
	Groups     []groupView
	Shown      int
	Total      int
	Corpus     int
	Version    int64
	Workspaces []workspaceView
	Current    *workspaceView
	Providers  []option
	Periods    []option
	Sorts      []option
	Grouping   []option
	StarCount  int
	AllHref    string
	StarHref   string
	MoreHref   string
	EveryHref  string
	InsideHref string
	Tally      bool // the list is narrowed by more than its workspace
	Pending    bool // the first scan is still running
}

// liveWindow: a session written to this recently has an agent at work.
const liveWindow = 2 * time.Minute

func (l loc) row(e sessionEntry, stars map[string]bool, inWorkspace bool) sessionRow {
	s := e.Session
	title := oneLine(s.Label())
	row := sessionRow{
		ID:       s.ID,
		Title:    title,
		Provider: providerDisplayName(s.Provider),
		Tag:      providerTag(s.Provider),
		Model:    shortModel(s.Model),
		Asks:     s.Stats.UserPrompts,
		Stamp:    s.EndTime.Local().Format("2006-01-02 15:04:05"),
		Live:     time.Since(s.EndTime) < liveWindow,
		Starred:  stars[s.ID],
		Shape:    s.Shape,
	}
	if title == "" {
		row.Title = l.T("sessions.untitled")
	} else if note := oneLine(s.Summary); s.Title != "" && note != "" && note != "(no summary)" && !strings.EqualFold(note, title) {
		row.Note = clip(note, 200)
	}
	row.Cost, row.CostTip = l.costText(s.Stats)
	row.NoPrice = s.Stats.CostStatus() == "unpriced"
	row.When = clock(s.EndTime)
	if e.Project != nil {
		row.Href = "/session/" + url.PathEscape(e.Project.EncodedName) + "/" + url.PathEscape(s.ID)
		if !inWorkspace {
			row.WsParent, row.Workspace = workspaceName(e.Project)
			row.WsHref = "/project/" + url.PathEscape(e.Project.EncodedName)
		}
	}
	return row
}

func (l loc) sessionsView(snap *snapshot, sq sessionsQuery) sessionsView {
	v := sessionsView{Query: sq, AllHref: "/sessions", StarHref: "/sessions?starred=1"}
	if snap == nil {
		v.Pending = true
		return v
	}
	v.Version = snap.version
	stars := starSet()
	v.StarCount = len(stars)

	for _, p := range snap.projects {
		v.Corpus += len(p.Sessions)
		parent, name := workspaceName(p)
		w := workspaceView{
			Parent: parent, Name: name, Path: tildePath(workspacePath(p)),
			Href: "/project/" + url.PathEscape(p.EncodedName), Count: len(p.Sessions),
			On: sq.Project != "" && p.EncodedName == sq.Project,
		}
		v.Workspaces = append(v.Workspaces, w)
		if w.On {
			cur := w
			cur.Memory = len(projectMemoryFiles(p.EncodedName))
			cur.MemoryHref = "/memory?in=" + url.QueryEscape(p.EncodedName)
			v.Current = &cur
		}
	}

	entries := collect(snap.projects, sq, stars)
	v.Total = len(entries)
	mode := sq.grouping()
	for _, g := range l.group(entries, mode, sq.Limit) {
		if len(g.Shown) == 0 {
			continue
		}
		gv := groupView{Label: g.Label, Parent: g.Parent, Href: g.Href, Count: l.n("count.session", len(g.Entries))}
		if usd, whole := g.Cost(); usd > 0 {
			gv.Cost = formatCost(usd)
			if !whole {
				gv.Cost += "+"
				gv.CostTip = l.T("cost.some_unpriced")
			}
		}
		for _, e := range g.Shown {
			row := l.row(e, stars, v.Current != nil || mode == "project")
			if mode != "day" {
				row.When = l.age(e.Session.EndTime)
			}
			gv.Rows = append(gv.Rows, row)
			v.Shown++
		}
		v.Groups = append(v.Groups, gv)
	}

	opt := func(key, value, label, current string) option {
		return option{Value: value, Label: label, Href: sq.with(key, value), On: value == current}
	}
	have := map[string]bool{}
	for _, p := range snap.projects {
		for _, s := range p.Sessions {
			have[s.Provider] = true
		}
	}
	prov := sq.Filter.Filter.Provider
	v.Providers = []option{opt("provider", "", l.T("filter.all"), prov)}
	for _, id := range []string{"claude-code", "codex", "grok"} {
		if have[id] || prov == id {
			v.Providers = append(v.Providers, opt("provider", id, strings.TrimSuffix(providerDisplayName(id), " Code"), prov))
		}
	}
	if len(v.Providers) == 2 {
		v.Providers = nil // one provider: nothing to choose
	}
	since := sq.Since
	if sq.After != "" || sq.Before != "" {
		since = "custom"
	}
	for _, o := range [][2]string{{"", "filter.any_time"}, {"today", "filter.today"}, {"week", "filter.week"}, {"month", "filter.month"}} {
		v.Periods = append(v.Periods, option{Value: o[0], Label: l.T(o[1]), Href: sq.with("since", o[0]), On: o[0] == since})
	}
	if since == "custom" {
		v.Periods = append(v.Periods, option{Value: "custom", Label: strings.TrimSpace(sq.After + " … " + sq.Before), On: true})
	}
	for _, o := range [][2]string{{"time", "sort.recent"}, {"cost", "sort.cost"}, {"prompts", "sort.asks"}, {"tokens", "sort.tokens"}, {"messages", "sort.messages"}} {
		v.Sorts = append(v.Sorts, opt("sort", o[0], l.T(o[1]), sq.SortBy))
	}
	for _, o := range [][2]string{{"day", "group.day"}, {"project", "group.project"}, {"provider", "group.provider"}, {"model", "group.model"}, {"none", "group.none"}} {
		v.Grouping = append(v.Grouping, opt("group", o[0], l.T(o[1]), mode))
	}
	alone := sq
	alone.Project = ""
	v.Tally = alone.Filtered() || (sq.Project != "" && v.Current == nil)
	if v.Shown < v.Total {
		v.MoreHref = sq.with("limit", itoa(sq.Limit+200))
		v.EveryHref = sq.with("limit", "0")
	}
	if sq.Search != "" {
		v.InsideHref = "/search?q=" + url.QueryEscape(sq.Search)
	}
	return v
}

func (v sessionsView) Grouped() bool { return len(v.Groups) > 0 && v.Groups[0].Label != "" }

func (v sessionsView) CustomDates() bool { return v.Query.After != "" || v.Query.Before != "" }

func serveSessions(w http.ResponseWriter, r *http.Request, sq sessionsQuery) {
	snap := lib.get(freshWait)
	if snap != nil && snap.err != nil {
		http.Error(w, snap.err.Error(), http.StatusInternalServerError)
		return
	}
	p := newPage(r, "sessions", "")
	p.Title = p.T("title.sessions")
	v := p.sessionsView(snap, sq)
	if v.Current != nil {
		p.Title = v.Current.Name + " - ccx"
	}
	p.Data = v
	if r.URL.Query().Get("part") == "rows" {
		renderPage(w, "session-rows", p)
		return
	}
	renderPage(w, "sessions.html", p)
}

func handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		renderNotFoundPage(w, r, "page", "")
		return
	}
	serveSessions(w, r, parseSessionsQuery(r))
}

func handleSessionsPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/sessions" {
		renderNotFoundPage(w, r, "page", "")
		return
	}
	serveSessions(w, r, parseSessionsQuery(r))
}

// handleProject is the list filtered to one workspace, at the address
// workspaces have always had.
func handleProject(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/project/")
	if name == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	var project *parser.Project
	if snap := lib.get(freshWait); snap != nil {
		project = snap.project(name)
	}
	if project == nil {
		found, err := sessionProvider.FindProject(name)
		if err != nil || found == nil {
			renderNotFoundPage(w, r, "project", locFrom(r).T("notfound.no_workspace", name))
			return
		}
		project = found
	}
	sq := parseSessionsQuery(r)
	sq.Project = project.EncodedName
	sq.Filter.Scope, sq.Filter.ProjectName = "project", project.EncodedName
	serveSessions(w, r, sq)
}
