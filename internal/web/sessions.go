package web

import (
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/accounts"
	"github.com/thevibeworks/ccx/internal/parser"
)

// The start screen: every session, newest first. A workspace, an account, a
// provider, a period and a star are filters over this one list, never
// separate places. How they behave is in docs/design/0012-filtering.md.

type sessionRow struct {
	Href      string
	ID        string
	Title     string
	Note      string // the first prompt, when the title does not already say it
	Workspace string
	WsPath    string
	WsHref    string
	Provider  string
	Model     string
	ModelTip  string
	Account   string
	AcctTip   string
	Claimed   bool // only the client named the account
	Asks      int
	Cost      string
	CostTip   string
	NoPrice   bool
	When      string
	WhenTip   string
	Live      bool // an agent is at work here
	Asking    bool // and here it waits for an answer
	Starred   bool
	Star      string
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
	Tip                string
	On                 bool
}

// chip is a value on the surface. Count is a promise: a press shows that
// many rows.
type chip struct {
	Key          string // for the script, when the count can change under it
	Label, Small string // Small tells two of one name apart
	Href, Add    string // a press; a press with Shift
	Count        int
	Money        string // instead of the count, for an account
	Tip          string
	On           bool
	Live, Asking bool // an agent works behind it; one waits for the human
}

type placeView struct {
	Name, Path string
	Memory     int
	MemoryHref string
}

type sessionsView struct {
	Query      sessionsQuery
	Groups     []groupView
	Shown      int
	Total      int
	Corpus     int
	Version    string
	Live       chip
	Starred    chip
	AllPlaces  chip
	Places     []chip
	MorePlaces chip // the ones that did not fit; it groups the list by workspace
	Accounts   []chip
	Place      *placeView // set when the list is one workspace
	ByAccount  bool       // sessions ran under more than one account, so rows say which
	Providers  []option
	Periods    []option
	Sort       map[string]option // the columns that can be sorted by
	Grouping   []option
	MoreHref   string
	EveryHref  string
	InsideHref string
	Tally      bool // the list is narrowed: say by how much, and how to get out
	Pending    bool // the first scan is still running
}

// placesShown bounds the strip. Hundreds of workspaces are one scroll too
// many, and typing part of a name brings any of them into it.
const placesShown = 60

func (l loc) row(e sessionEntry, stars map[string]bool, inWorkspace bool) sessionRow {
	s, now := e.Session, time.Now()
	title := oneLine(s.Label())
	r := sessionRow{
		ID:       s.ID,
		Title:    title,
		Provider: providerDisplayName(s.Provider),
		Model:    shortModel(s.Model),
		ModelTip: tip(providerDisplayName(s.Provider), s.Version, row{l.T("col.model"), s.Model, ""}),
		Asks:     s.Stats.UserPrompts,
		Live:     s.AtWork(now),
		Asking:   s.Asking(now),
		Starred:  stars[s.ID],
		Star:     l.T("sessions.star"),
		Shape:    s.Shape,
	}
	if a, ok := l.book.Last(s); ok {
		r.Account, r.AcctTip, r.Claimed = a.Name, l.accountTip(a), !a.Sure
	}
	if title == "" {
		r.Title = l.T("sessions.untitled")
	} else if note := oneLine(s.Summary); s.Title != "" && note != "" && note != "(no summary)" && !strings.EqualFold(note, title) {
		r.Note = clip(note, 200)
	}
	if s.ParentID != "" && s.AgentName != "" {
		r.Note = strings.TrimSpace(l.T("sessions.helper") + "  " + r.Note)
	}
	r.Cost, r.CostTip = l.costText(s.Stats, s.Model)
	r.NoPrice = s.Stats.CostStatus() == "unpriced"
	r.When = clock(s.EndTime)
	r.WhenTip = l.whenTip(s, now)
	if e.Project != nil {
		r.Href = "/session/" + url.PathEscape(e.Project.EncodedName) + "/" + url.PathEscape(s.ID)
		if !inWorkspace {
			_, r.Workspace = workspaceName(e.Project)
			r.WsPath = tildePath(workspacePath(e.Project))
			r.WsHref = "/project/" + url.PathEscape(e.Project.EncodedName)
		}
	}
	return r
}

func (l loc) accountTip(a accounts.Account) string {
	from := l.T("tip.from_client")
	if a.Sure {
		from = l.T("tip.from_wire")
	}
	return tip(a.Name, a.Plan, row{l.T("tip.named_by"), from, ""})
}

func (l loc) whenTip(s *parser.Session, now time.Time) string {
	if s.EndTime.IsZero() {
		return ""
	}
	state := map[parser.State]string{parser.StateDone: l.T("live.done"), parser.StateAsking: l.T("live.asks_you")}[s.State]
	if s.AtWork(now) {
		state = l.standing(s, now).Word
	}
	span := ""
	if !s.StartTime.IsZero() && s.EndTime.Sub(s.StartTime) >= time.Minute {
		span = l.spanText(s.StartTime, s.EndTime)
	}
	return tip(s.EndTime.Local().Format("2006-01-02 15:04"), "", row{l.T("tip.state"), state, ""}, row{l.T("tip.ran"), span, ""})
}

func (l loc) sessionsView(snap *snapshot, sq sessionsQuery) sessionsView {
	v := sessionsView{Query: sq}
	if snap == nil {
		v.Pending = true
		return v
	}
	now := time.Now()
	v.Version = snap.stamp(now)
	stars := starSet()

	seen := map[string]bool{}
	for _, p := range snap.projects {
		v.Corpus += len(p.Sessions)
		for _, s := range p.Sessions {
			if a, ok := l.book.Last(s); ok {
				seen[a.ID] = true
			}
		}
	}
	v.ByAccount = len(seen) > 1

	all := candidates(snap.projects, sq, stars, l.book, now)
	v.chips(l, snap, all, now)
	entries := chosen(all)
	v.Total = len(entries)

	mode := sq.grouping()
	groups := l.group(entries, mode, sq.Limit)
	groups = slices.DeleteFunc(groups, func(g *sessionGroup) bool { return len(g.Shown) == 0 })
	var spent map[string]float64
	if mode == "day" {
		spent = spentByDay(entries, groups)
	}
	for _, g := range groups {
		gv := groupView{Label: g.Label, Parent: g.Parent, Href: g.Href, Count: l.n("count.session", len(g.Entries))}
		if usd, whole := g.Cost(); usd > 0 {
			gv.Cost = formatCost(usd)
			if !whole {
				gv.Cost += "+"
				gv.CostTip = l.T("cost.some_unpriced")
			}
			if mode == "day" && g.Key != "undated" {
				// Under a day stands what that day cost. Its sessions may
				// have begun earlier, and one listed later cost here too.
				all := gv.Cost
				gv.Cost = formatCost(spent[g.Key])
				if !whole {
					gv.Cost += "+"
				}
				gv.CostTip = tip(l.T("tip.spent_that_day"), gv.Cost, row{l.T("tip.sessions_in_all"), all, ""})
			}
		}
		for _, e := range g.Shown {
			r := l.row(e, stars, v.Place != nil || mode == "project")
			if mode != "day" {
				r.When = l.age(e.Session.EndTime)
			}
			gv.Rows = append(gv.Rows, r)
			v.Shown++
		}
		v.Groups = append(v.Groups, gv)
	}
	v.menus(l, snap, mode)

	v.Tally = sq.Filtered()
	if v.Shown < v.Total {
		v.MoreHref = sq.with("limit", itoa(sq.Limit+200))
		v.EveryHref = sq.with("limit", "0")
	}
	if sq.Search != "" {
		v.InsideHref = "/search?q=" + url.QueryEscape(sq.Search)
	}
	return v
}

// chips fills in what can be pressed, with how many sessions a press shows.
func (v *sessionsView) chips(l loc, snap *snapshot, all []candidate, now time.Time) {
	sq := v.Query
	at := map[*parser.Project]*chip{}
	stars := starSet()
	everywhere, live, starred := 0, 0, 0
	for _, c := range all {
		if c.under(byLive) && c.Session.Live(now) {
			live++
		}
		if c.under(byStar) && stars[c.Session.ID] {
			starred++
		}
		if c.under(byPlace) {
			everywhere++
			if at[c.Project] == nil {
				at[c.Project] = &chip{}
			}
			at[c.Project].Count++
			at[c.Project].Live = at[c.Project].Live || c.Session.AtWork(now)
			at[c.Project].Asking = at[c.Project].Asking || c.Session.Asking(now)
		}
	}
	flip := func(on bool) string {
		if on {
			return ""
		}
		return "1"
	}
	v.Live = chip{Label: l.T("sessions.live"), Count: live, On: sq.Live, Live: true, Href: sq.with("live", flip(sq.Live)), Tip: tip(l.T("live.at_work_or_asks"), "")}
	v.Starred = chip{Key: "starred", Label: l.T("side.starred"), Count: starred, On: sq.Starred, Href: sq.with("starred", flip(sq.Starred))}

	place := func(chosen []string) string { q := sq; q.Projects = chosen; return q.href() }
	v.AllPlaces = chip{Label: l.T("filter.all"), Count: everywhere, On: len(sq.Projects) == 0, Href: place(nil)}
	names := map[string]int{}
	for p := range at {
		_, name := workspaceName(p)
		names[name]++
	}
	left := 0
	for _, p := range snap.projects { // newest first, whatever is pressed: a value that moves cannot be pressed twice
		on := slices.Contains(sq.Projects, p.EncodedName)
		c := at[p]
		if c == nil {
			if !on {
				continue
			}
			c = &chip{} // chosen, and emptied by another filter: it stays, with its 0
		}
		parent, name := workspaceName(p)
		if on && len(sq.Projects) == 1 {
			v.Place = &placeView{Name: name, Path: tildePath(workspacePath(p)), Memory: len(projectMemoryFiles(p.EncodedName)), MemoryHref: "/memory?in=" + url.QueryEscape(p.EncodedName)}
		}
		if len(v.Places) >= placesShown && !on {
			left++
			continue
		}
		c.Label, c.On = name, on
		if names[name] > 1 {
			c.Small = parent
		}
		c.Href, c.Add = place(press(sq.Projects, p.EncodedName, false)), place(press(sq.Projects, p.EncodedName, true))
		c.Tip = tip(tildePath(workspacePath(p)), "") + hint(l.T("tip.shift_adds"))
		v.Places = append(v.Places, *c)
	}
	if left > 0 {
		v.MorePlaces = chip{Label: l.n("side.more", left), Href: sq.with("group", "project")}
	}
	v.accounts(l, all, now)
}

// accounts are the chips that say whose quota was spent, and the answer to
// the question behind them: on what.
func (v *sessionsView) accounts(l loc, all []candidate, now time.Time) {
	type spent struct {
		accounts.Account
		all, today, week float64
		n, claimed       int
		where            map[string]float64
		last             time.Time
	}
	by := map[string]*spent{}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	week, end := today.AddDate(0, 0, -6), today.AddDate(0, 0, 1)
	for _, c := range all {
		if len(c.ran) == 0 {
			continue
		}
		who := c.ran[len(c.ran)-1]
		a := by[who.ID]
		if a == nil {
			a = &spent{Account: who, where: map[string]float64{}}
			by[who.ID] = a
		}
		if c.Session.EndTime.After(a.last) {
			a.last = c.Session.EndTime // under any filter, so that the chips keep their places
		}
		if !c.under(byAccount) {
			continue
		}
		a.n++
		a.all += c.Session.Stats.AllIn().CostUSD
		if !who.Sure {
			a.claimed++
		}
		a.today += c.Session.Spent.Between(today, end)
		if usd := c.Session.Spent.Between(week, end); usd > 0 {
			a.week += usd
			_, name := workspaceName(c.Project)
			a.where[name] += usd
		}
	}
	list := make([]*spent, 0, len(by))
	for _, a := range by {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].last.After(list[j].last) })
	to := func(chosen []string) string { q := v.Query; q.Accounts = chosen; return q.href() }
	found := map[string]bool{}
	for _, a := range list {
		// The link may say the id, or a name from before another account had
		// the same one: whatever it says, this is the chip it means.
		pressed, on := []string{}, false
		for _, want := range v.Query.Accounts {
			if a.Is(want) {
				found[want] = true
				want, on = a.Name, true
			}
			pressed = append(pressed, want)
		}
		if a.n == 0 && !on {
			continue
		}
		rows := []row{{l.T("filter.today"), money(a.today), ""}, {l.T("filter.week"), money(a.week), ""}}
		places := make([]string, 0, len(a.where))
		for p := range a.where {
			places = append(places, p)
		}
		sort.Slice(places, func(i, j int) bool {
			if a.where[places[i]] != a.where[places[j]] {
				return a.where[places[i]] > a.where[places[j]]
			}
			return places[i] < places[j]
		})
		for _, p := range places[:min(len(places), 3)] {
			rows = append(rows, row{clip(p, 24), money(a.where[p]), ""})
		}
		if a.claimed > 0 {
			rows = append(rows, row{l.T("tip.not_checked"), l.T("tip.n_of_n", formatCount(a.claimed), formatCount(a.n)), ""})
		}
		v.Accounts = append(v.Accounts, chip{Label: a.Name, Money: formatCost(a.all), On: on, Tip: tip(a.Name, a.Plan, rows...),
			Href: to(press(pressed, a.Name, false)), Add: to(press(pressed, a.Name, true))})
	}
	// Chosen, and no session of it is left by the words typed: it stays, or
	// nothing on the page would say why the list is empty.
	for _, want := range v.Query.Accounts {
		if !found[want] {
			v.Accounts = append(v.Accounts, chip{Label: want, Money: formatCost(0), On: true,
				Href: to(press(v.Query.Accounts, want, false)), Add: to(press(v.Query.Accounts, want, true))})
		}
	}
}

// spentByDay is what the sessions cost on each day that is on the page.
func spentByDay(entries []sessionEntry, days []*sessionGroup) map[string]float64 {
	var since time.Time
	for _, g := range days {
		if day, err := time.ParseInLocation(time.DateOnly, g.Key, time.Local); err == nil && (since.IsZero() || day.Before(since)) {
			since = day
		}
	}
	by := map[string]float64{}
	for _, e := range entries {
		if !since.IsZero() && !e.Session.EndTime.Before(since) {
			e.Session.Spent.ByDay(since, by)
		}
	}
	return by
}

func money(usd float64) string {
	if usd <= 0 {
		return ""
	}
	return formatCost(usd)
}

// menus fills in the choices that have one value at a time.
func (v *sessionsView) menus(l loc, snap *snapshot, mode string) {
	sq := v.Query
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
	v.Sort = map[string]option{}
	for _, o := range [][4]string{{"when", "time", "col.when", "sort.recent"}, {"cost", "cost", "col.cost", "sort.cost"}, {"asks", "prompts", "col.asks", "sort.asks"}} {
		by := opt("sort", o[1], l.T(o[2]), sq.SortBy)
		by.Tip = l.T(o[3])
		if by.On && o[1] != "time" { // pressed again: back to the usual order
			by.Href = sq.with("sort", "time")
		}
		v.Sort[o[0]] = by
	}
	groups := [][2]string{{"day", "group.day"}, {"project", "group.project"}}
	if v.ByAccount {
		groups = append(groups, [2]string{"account", "group.account"})
	}
	for _, o := range append(groups, [][2]string{{"provider", "group.provider"}, {"model", "group.model"}, {"none", "group.none"}}...) {
		v.Grouping = append(v.Grouping, opt("group", o[0], l.T(o[1]), mode))
	}
}

func (v sessionsView) Grouped() bool { return len(v.Groups) > 0 && v.Groups[0].Label != "" }

func (v sessionsView) CustomDates() bool { return v.Query.After != "" || v.Query.Before != "" }

func serveSessions(w http.ResponseWriter, r *http.Request, sq sessionsQuery) {
	part, wait := r.URL.Query().Get("part"), freshWait
	if part != "" {
		wait = 0 // a press on a filter: what is known answers at once, and the page hears of news by itself
	}
	snap := lib.get(wait)
	if snap != nil && snap.err != nil {
		http.Error(w, snap.err.Error(), http.StatusInternalServerError)
		return
	}
	p := newPage(r, "sessions", "")
	p.Title, p.Class = p.T("title.sessions"), "home"
	v := p.sessionsView(snap, sq)
	if v.Place != nil {
		p.Title = v.Place.Name + " - ccx"
	}
	p.Data = v
	if part == "list" {
		w.Header().Set("Cache-Control", "no-store")
		renderPage(w, "session-list", p)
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
	sq.Projects = []string{project.EncodedName}
	serveSessions(w, r, sq)
}
