package web

import (
	"encoding/json"
	"hash/fnv"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thevibeworks/ccx/internal/accounts"
	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/db"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
)

// The library is every session ccx can read, held in memory. Listing
// the disk costs a stat per session file and, the first time, a read of
// every file, so no page waits for it: a request gets the current
// snapshot and a refresh runs behind it.

type snapshot struct {
	projects []*parser.Project // newest first
	version  int64
	err      error
}

type library struct {
	mu       sync.Mutex
	backend  provider.Backend
	snap     *snapshot
	taken    time.Time
	scanning chan struct{} // closed when the running scan lands
	version  int64
	priced   time.Time // when the price lists were last looked at
}

var lib library

const (
	freshFor  = 1500 * time.Millisecond // a snapshot this young is served as is
	freshWait = 600 * time.Millisecond  // how long a page waits for a newer one
	pricesFor = 10 * time.Minute        // how long a price list is good without looking
)

// refresh starts a scan unless one is running and returns the channel
// that closes when it lands.
func (l *library) refresh(b provider.Backend) <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.backend != b {
		l.backend, l.snap, l.taken, l.scanning = b, nil, time.Time{}, nil
	}
	if l.scanning != nil {
		return l.scanning
	}
	done := make(chan struct{})
	l.scanning = done
	reprice := time.Since(l.priced) > pricesFor
	if reprice {
		l.priced = time.Now()
	}
	go func() {
		if reprice {
			parser.ReloadPrices()
			if err := accounts.Remember(); err != nil {
				log.Printf("%v", err)
			}
		}
		projects, err := b.DiscoverProjects()
		projects = append([]*parser.Project(nil), projects...)
		// The snapshot is shared by every request from here on, so
		// anything a query would fill in lazily is filled in now.
		for _, p := range projects {
			for _, s := range p.Sessions {
				if s.ProjectName == "" {
					s.ProjectName = p.Name
				}
			}
		}
		sort.SliceStable(projects, func(i, j int) bool {
			return projects[i].LastModified.After(projects[j].LastModified)
		})
		l.mu.Lock()
		if l.backend == b {
			if err == nil || l.snap == nil {
				if l.snap == nil || err != nil || changed(l.snap.projects, projects) {
					l.version++
				}
				l.snap = &snapshot{projects: projects, version: l.version, err: err}
			}
			l.taken = time.Now()
			l.scanning = nil
		}
		l.mu.Unlock()
		close(done)
	}()
	return done
}

func changed(a, b []*parser.Project) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].EncodedName != b[i].EncodedName || len(a[i].Sessions) != len(b[i].Sessions) || !a[i].LastModified.Equal(b[i].LastModified) {
			return true
		}
	}
	return false
}

// get returns the newest snapshot available within wait. It is nil only
// when the first scan has not finished by then.
func (l *library) get(wait time.Duration) *snapshot {
	b := sessionProvider
	l.mu.Lock()
	if l.backend == b && l.snap != nil && time.Since(l.taken) < freshFor {
		defer l.mu.Unlock()
		return l.snap
	}
	l.mu.Unlock()

	done := l.refresh(b)
	if wait < 0 {
		<-done
	} else {
		timer := time.NewTimer(wait)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.backend != b {
		return nil
	}
	return l.snap
}

// known is the snapshot as it is, nil when there is none. It starts nothing:
// a session is also written to a file, where there is no library.
func (l *library) known() *snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.backend != sessionProvider {
		return nil
	}
	return l.snap
}

// projects waits for a complete scan: for the JSON API, where a partial
// answer would be a wrong one.
func (l *library) projects() ([]*parser.Project, error) {
	s := l.get(-1)
	if s == nil {
		return nil, nil
	}
	return s.projects, s.err
}

func (s *snapshot) project(encoded string) *parser.Project {
	for _, p := range s.projects {
		if p.EncodedName == encoded {
			return p
		}
	}
	return nil
}

// stamp changes whenever the list would look different: when a file did, and
// when a session stops being live, which no file says.
func (s *snapshot) stamp(now time.Time) string {
	live := fnv.New32a()
	for _, p := range s.projects {
		for _, have := range p.Sessions {
			if have.Live(now) {
				_, _ = live.Write([]byte(have.ID + string(have.State) + have.Doing))
			}
		}
	}
	return strconv.FormatInt(s.version, 10) + "." + strconv.FormatUint(uint64(live.Sum32()), 36)
}

// --- Workspaces ---

// workspaceName is what a person calls the place: the last segment of
// the directory, with its parent kept apart to tell namesakes apart.
func workspaceName(p *parser.Project) (parent, name string) {
	if p == nil {
		return "", ""
	}
	if dir := workspacePath(p); dir != "" {
		return splitName(dir)
	}
	return "", parser.GetProjectDisplayName(p.EncodedName)
}

// workspacePath is the real directory, taken from what the sessions
// recorded. The encoded folder name cannot be decoded reliably.
func workspacePath(p *parser.Project) string {
	for _, s := range p.Sessions {
		if strings.HasPrefix(s.CWD, "/") {
			return s.CWD
		}
	}
	return ""
}

// --- The query ---

const defaultSessionsLimit = 100

// sessionsQuery is the state of the list. Every field round-trips
// through the URL, so a view can be shared and Back restores it.
type sessionsQuery struct {
	Filter  catalog.SessionQuery
	GroupBy string // day | project | account | provider | model | none
	SortBy  string
	Limit   int
	Search  string
	Model   string
	After   string // YYYY-MM-DD as typed
	Before  string
	Since   string // today | week | month

	// The values pressed on the page. Within a kind any of them will do;
	// the kinds narrow each other.
	Projects []string // encoded names, or part of a name typed into the URL
	Accounts []string // names, or the start of an id
	Live     bool
	Starred  bool
}

// Filtered reports whether anything narrows the list. The limit is a
// window, not a filter.
func (sq sessionsQuery) Filtered() bool {
	return sq.Search != "" || len(sq.Projects) > 0 || len(sq.Accounts) > 0 || sq.Live || sq.Model != "" ||
		sq.After != "" || sq.Before != "" || sq.Since != "" || sq.Starred || sq.Filter.Filter.Provider != ""
}

func validGroupBy(g string) string {
	switch g {
	case "project", "account", "day", "provider", "model", "none":
		return g
	}
	return ""
}

func parseSessionsQuery(r *http.Request) sessionsQuery {
	q := r.URL.Query()

	sortBy := q.Get("sort")
	if sortBy == "" || catalog.ValidateSessionSort(catalog.SessionSort(sortBy)) != nil {
		sortBy = string(catalog.SortTime)
	}
	limit := defaultSessionsLimit
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n >= 0 {
		limit = n
	}

	query := catalog.SessionQuery{
		Scope:  catalog.ScopeAll,
		Filter: parseSessionFilter(r),
		Sort:   catalog.SessionSort(sortBy),
	}
	search := strings.TrimSpace(query.Filter.Query)
	query.Filter.Query = "" // matched by matchesSearch, which also knows titles and ids
	// "cx: text" narrows by provider wherever a query can be typed.
	if prov, rest := parseProviderQuery(search); prov != "" {
		query.Filter.Provider, search = prov, rest
	}

	after, before := q.Get("after"), q.Get("before")
	if query.Filter.After.IsZero() {
		after = ""
	}
	if query.Filter.Before.IsZero() {
		before = ""
	}
	since := q.Get("since")
	now := time.Now().Local()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	switch {
	case after != "" || before != "":
		since = ""
	case since == "today":
		query.Filter.After = today
	case since == "week":
		query.Filter.After = today.AddDate(0, 0, -6)
	case since == "month":
		query.Filter.After = today.AddDate(0, 0, -29)
	default:
		since = ""
	}

	return sessionsQuery{
		Filter:  query,
		GroupBy: validGroupBy(q.Get("group")),
		SortBy:  sortBy,
		Limit:   limit,
		Search:  search,
		Model:   strings.TrimSpace(q.Get("model")),
		After:   after,
		Before:  before,
		Since:   since,

		Projects: values(q["project"]),
		Accounts: values(q["acct"]),
		Live:     q.Get("live") == "1",
		Starred:  q.Get("starred") == "1",
	}
}

func values(in []string) (out []string) {
	for _, v := range in {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// grouping is the asked-for grouping, or days when the list is in time
// order: a list sorted by size has no days to speak of.
func (sq sessionsQuery) grouping() string {
	if sq.GroupBy != "" {
		return sq.GroupBy
	}
	if sq.SortBy == string(catalog.SortTime) {
		return "day"
	}
	return "none"
}

func parseSessionFilter(r *http.Request) config.SessionFilter {
	q := r.URL.Query()
	after, _ := config.ParseDate(q.Get("after"))
	before, _ := config.ParseBeforeDate(q.Get("before"))
	return config.SessionFilter{
		Provider: config.NormalizeProvider(q.Get("provider")),
		After:    after,
		Before:   before,
		Query:    q.Get("q"),
		Model:    q.Get("model"),
	}
}

// href is the address of the list as it is described. A list that is one
// workspace and nothing else has the workspace's own address.
func (sq sessionsQuery) href() string {
	params := url.Values{}
	set := func(k, v string) {
		if v != "" {
			params.Set(k, v)
		}
	}
	flag := func(k string, on bool) {
		if on {
			params.Set(k, "1")
		}
	}
	set("q", sq.Search)
	set("provider", sq.Filter.Filter.Provider)
	set("model", sq.Model)
	set("after", sq.After)
	set("before", sq.Before)
	set("since", sq.Since)
	set("group", sq.GroupBy)
	flag("live", sq.Live)
	flag("starred", sq.Starred)
	if sq.SortBy != string(catalog.SortTime) {
		set("sort", sq.SortBy)
	}
	if sq.Limit != defaultSessionsLimit {
		params.Set("limit", strconv.Itoa(sq.Limit))
	}
	for _, v := range sq.Accounts {
		params.Add("acct", v)
	}
	if len(sq.Projects) == 1 && len(params) == 0 {
		return "/project/" + url.PathEscape(sq.Projects[0])
	}
	for _, v := range sq.Projects {
		params.Add("project", v)
	}
	if enc := params.Encode(); enc != "" {
		return "/sessions?" + enc
	}
	return "/sessions"
}

// with is href with one parameter changed ("" removes it), so controls
// compose instead of resetting each other.
func (sq sessionsQuery) with(key, value string) string {
	switch key {
	case "q":
		sq.Search = value
	case "provider":
		sq.Filter.Filter.Provider = value
	case "model":
		sq.Model = value
	case "since":
		sq.Since, sq.After, sq.Before = value, "", ""
	case "group":
		sq.GroupBy = value
	case "sort":
		sq.SortBy = value
	case "limit":
		sq.Limit = atoi(value)
	case "live":
		sq.Live = value != ""
	case "starred":
		sq.Starred = value != ""
	}
	return sq.href()
}

// press is the chosen values after a press on v: only v, or, when it was the
// only one, none. add is the same press with Shift: v goes in or out and the
// rest stays.
func press(chosen []string, v string, add bool) []string {
	had := slices.Contains(chosen, v)
	switch {
	case add && had:
		return slices.DeleteFunc(slices.Clone(chosen), func(have string) bool { return have == v })
	case add:
		return append(slices.Clone(chosen), v)
	case had && len(chosen) == 1:
		return nil
	}
	return []string{v}
}

// With and WithoutDates are with() for templates.
func (sq sessionsQuery) With(key, value string) string { return sq.with(key, value) }

func (sq sessionsQuery) WithoutDates() string { return sq.with("since", "") }

// matchesSearch matches the words a reader can see on the row, or the
// start of an id they pasted.
func matchesSearch(s *parser.Session, q string) bool {
	if q == "" {
		return true
	}
	q = strings.ToLower(q)
	return strings.Contains(strings.ToLower(s.Title), q) ||
		strings.Contains(strings.ToLower(s.Summary), q) ||
		strings.HasPrefix(strings.ToLower(s.ID), q)
}

type sessionEntry struct {
	Session *parser.Session
	Project *parser.Project
}

// facet is a kind of value a person presses on the page.
type facet int

const (
	byPlace facet = iota
	byAccount
	byLive
	byStar
	facets
)

// candidate is a session that everything typed or picked from a menu lets
// through, with what each facet says of it. A chip counts the sessions that
// pass every facet but its own: that is how many rows a press on it shows.
type candidate struct {
	sessionEntry
	ran  []accounts.Account // the newest last
	pass [facets]bool
}

func (c candidate) under(but facet) bool {
	for f, ok := range c.pass {
		if !ok && facet(f) != but {
			return false
		}
	}
	return true
}

func candidates(projects []*parser.Project, sq sessionsQuery, stars map[string]bool, book *accounts.Book, now time.Time) []candidate {
	owner := make(map[*parser.Session]*parser.Project)
	inPlace := make(map[*parser.Project]bool)
	for _, p := range projects {
		inPlace[p] = len(sq.Projects) == 0 || slices.ContainsFunc(sq.Projects, func(want string) bool { return p.EncodedName == want })
		for _, s := range p.Sessions {
			owner[s] = p
		}
	}
	// A name that is no workspace's address was typed by hand: match it
	// loosely, as the commands do.
	for _, want := range sq.Projects {
		if !slices.ContainsFunc(projects, func(p *parser.Project) bool { return p.EncodedName == want }) {
			for _, p := range projects {
				inPlace[p] = inPlace[p] || catalog.ProjectMatchesName(p, want)
			}
		}
	}
	query := sq.Filter
	query.Scope, query.ProjectName = catalog.ScopeAll, ""
	var out []candidate
	for _, s := range catalog.ApplySessionQuery(projects, query) {
		p, ran := owner[s], book.Of(s)
		if !matchesSearch(s, sq.Search) {
			_, name := workspaceName(p)
			low := strings.ToLower(sq.Search)
			if !strings.Contains(strings.ToLower(name), low) && !slices.ContainsFunc(ran, func(a accounts.Account) bool { return strings.Contains(strings.ToLower(a.Name), low) }) {
				continue
			}
		}
		c := candidate{sessionEntry: sessionEntry{s, p}, ran: ran}
		c.pass[byPlace] = inPlace[p]
		c.pass[byAccount] = len(sq.Accounts) == 0 || slices.ContainsFunc(sq.Accounts, func(want string) bool {
			return slices.ContainsFunc(ran, func(a accounts.Account) bool { return a.Is(want) })
		})
		c.pass[byLive] = !sq.Live || s.Live(now)
		c.pass[byStar] = !sq.Starred || stars[s.ID]
		out = append(out, c)
	}
	return out
}

// chosen are the rows of the list. They come back whole; the window is cut
// later so that group totals describe the group, not the window.
func chosen(all []candidate) []sessionEntry {
	var out []sessionEntry
	for _, c := range all {
		if c.under(facets) {
			out = append(out, c.sessionEntry)
		}
	}
	return out
}

type sessionGroup struct {
	Key     string
	Label   string
	Parent  string
	Href    string
	Entries []sessionEntry // all of them
	Shown   []sessionEntry // the ones inside the window
	Latest  time.Time
}

// Cost sums what could be priced and says whether that is everything.
func (g *sessionGroup) Cost() (usd float64, whole bool) {
	whole = true
	for _, e := range g.Entries {
		used := e.Session.Stats.AllIn()
		usd += used.CostUSD
		if st := used.CostStatus(); st == "partial" || st == "unpriced" {
			whole = false
		}
	}
	return usd, whole
}

var providerOrder = map[string]int{"claude-code": 0, "codex": 1, "grok": 2}

// group splits entries by mode. Rows keep the active sort; groups go by
// their newest session, providers by their fixed order.
func (l loc) group(entries []sessionEntry, mode string, limit int) []*sessionGroup {
	var groups []*sessionGroup
	index := make(map[string]*sessionGroup)
	for i, e := range entries {
		key, parent, label, href := l.groupKey(e, mode)
		g := index[key]
		if g == nil {
			g = &sessionGroup{Key: key, Parent: parent, Label: label, Href: href}
			index[key] = g
			groups = append(groups, g)
		}
		g.Entries = append(g.Entries, e)
		if limit == 0 || i < limit {
			g.Shown = append(g.Shown, e)
		}
		if e.Session.EndTime.After(g.Latest) {
			g.Latest = e.Session.EndTime
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if mode == "provider" {
			ri, iOK := providerOrder[groups[i].Key]
			rj, jOK := providerOrder[groups[j].Key]
			if iOK && jOK {
				return ri < rj
			}
			if iOK != jOK {
				return iOK
			}
		}
		return groups[i].Latest.After(groups[j].Latest)
	})
	return groups
}

func (l loc) groupKey(e sessionEntry, mode string) (key, parent, label, href string) {
	s := e.Session
	switch mode {
	case "project":
		if e.Project == nil {
			return "", "", l.T("group.unknown"), ""
		}
		parent, name := workspaceName(e.Project)
		return e.Project.EncodedName, parent, name, "/project/" + url.PathEscape(e.Project.EncodedName)
	case "account":
		if a, ok := l.book.Last(s); ok {
			return a.ID, "", a.Name, ""
		}
		return "", "", l.T("group.no_account"), ""
	case "day":
		if s.EndTime.IsZero() {
			return "undated", "", l.T("day.undated"), ""
		}
		return s.EndTime.Local().Format("2006-01-02"), "", l.dayLabel(s.EndTime), ""
	case "provider":
		return s.Provider, "", providerDisplayName(s.Provider), ""
	case "model":
		if s.Model == "" {
			return "", "", l.T("group.no_model"), ""
		}
		return s.Model, "", shortModel(s.Model), ""
	}
	return "", "", "", ""
}

// starSet reads stars once per request. Without a database there are
// none, which is not an error worth a page.
func starSet() map[string]bool {
	out := map[string]bool{}
	if !db.Ready() {
		return out
	}
	stars, err := db.GetStars("session")
	if err != nil {
		return out
	}
	for _, s := range stars {
		out[s.TargetID] = true
	}
	return out
}

// --- JSON ---

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// handleAPISessionsGlobal serves GET /api/sessions: the list as data,
// with the same parameters as the page.
func handleAPISessionsGlobal(w http.ResponseWriter, r *http.Request) {
	projects, err := lib.projects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sq := parseSessionsQuery(r)
	book := accounts.Load()
	entries := chosen(candidates(projects, sq, starSet(), book, time.Now()))
	total := len(entries)
	if sq.Limit > 0 && total > sq.Limit {
		entries = entries[:sq.Limit]
	}

	type sessionResp struct {
		ID          string  `json:"id"`
		Provider    string  `json:"provider"`
		Project     string  `json:"project"`
		ProjectName string  `json:"project_name"`
		Title       string  `json:"title,omitempty"`
		Summary     string  `json:"summary"`
		StartTime   string  `json:"start_time"`
		EndTime     string  `json:"end_time"`
		Messages    int     `json:"messages"`
		Tokens      int     `json:"tokens"`
		CostUSD     float64 `json:"cost_usd,omitempty"`
		Model       string  `json:"model,omitempty"`
		Account     string  `json:"account,omitempty"`
		AccountSure bool    `json:"account_sure,omitempty"` // cctrace saw who was charged; else it is the client's word
		State       string  `json:"state,omitempty"`        // working | asking | done
		Live        bool    `json:"live"`
	}
	resp := make([]sessionResp, 0, len(entries))
	for _, e := range entries {
		s := e.Session
		item := sessionResp{
			ID:        s.ID,
			Provider:  s.Provider,
			Title:     s.Title,
			Summary:   s.Summary,
			StartTime: s.StartTime.Format(time.RFC3339),
			EndTime:   s.EndTime.Format(time.RFC3339),
			Messages:  s.Stats.MessageCount,
			Tokens:    s.Stats.InputTokens + s.Stats.OutputTokens,
			CostUSD:   s.Stats.AllIn().CostUSD,
			Model:     s.Model,
			State:     string(s.State),
			Live:      s.Live(time.Now()),
		}
		if a, ok := book.Last(s); ok {
			item.Account, item.AccountSure = a.Name, a.Sure
		}
		if e.Project != nil {
			item.Project = e.Project.EncodedName
			item.ProjectName = parser.GetProjectDisplayName(e.Project.EncodedName)
		}
		resp = append(resp, item)
	}
	writeJSON(w, map[string]any{"sessions": resp, "total": total, "shown": len(resp)})
}

// handleLibraryState answers "has the list changed" and, on a first
// run, "how far along is the scan".
func handleLibraryState(w http.ResponseWriter, r *http.Request) {
	s := lib.get(freshWait / 2) // long enough for a rescan, not for a first scan
	done, total := parser.ScanProgress()
	out := map[string]any{"ready": s != nil, "scanned": done, "to_scan": total}
	if s != nil {
		out["version"] = s.stamp(time.Now())
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}
