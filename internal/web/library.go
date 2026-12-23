package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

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
}

var lib library

const (
	freshFor  = 1500 * time.Millisecond // a snapshot this young is served as is
	freshWait = 600 * time.Millisecond  // how long a page waits for a newer one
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
	go func() {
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

// findSession resolves a page address. The snapshot answers for sessions
// it knows; anything else goes to the provider, which also understands
// short ids and moved projects.
func findSession(project, id string) (*parser.Session, error) {
	if s := lib.get(freshWait); s != nil {
		if p := s.project(project); p != nil {
			for _, have := range p.Sessions {
				if have.ID == id {
					return have, nil
				}
			}
		}
	}
	return sessionProvider.FindSession(project, id)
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
	GroupBy string // day | project | provider | model | none
	SortBy  string
	Limit   int
	Search  string
	Project string
	Model   string
	After   string // YYYY-MM-DD as typed
	Before  string
	Since   string // today | week | month
	Starred bool
}

// Filtered reports whether anything narrows the list. The limit is a
// window, not a filter.
func (sq sessionsQuery) Filtered() bool {
	return sq.Search != "" || sq.Project != "" || sq.Model != "" || sq.After != "" ||
		sq.Before != "" || sq.Since != "" || sq.Starred || sq.Filter.Filter.Provider != ""
}

func validGroupBy(g string) string {
	switch g {
	case "project", "day", "provider", "model", "none":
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

	project := strings.TrimSpace(q.Get("project"))
	if project != "" {
		query.Scope = catalog.ScopeProject
		query.ProjectName = project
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
		Project: project,
		Model:   strings.TrimSpace(q.Get("model")),
		After:   after,
		Before:  before,
		Since:   since,
		Starred: q.Get("starred") == "1",
	}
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

// with rebuilds the list URL with one parameter changed ("" removes
// it), so controls compose instead of resetting each other.
func (sq sessionsQuery) with(key, value string) string {
	params := url.Values{}
	set := func(k, v string) {
		if v != "" {
			params.Set(k, v)
		}
	}
	set("q", sq.Search)
	set("project", sq.Project)
	set("provider", sq.Filter.Filter.Provider)
	set("model", sq.Model)
	set("after", sq.After)
	set("before", sq.Before)
	set("since", sq.Since)
	set("group", sq.GroupBy)
	if sq.Starred {
		params.Set("starred", "1")
	}
	if sq.SortBy != string(catalog.SortTime) {
		set("sort", sq.SortBy)
	}
	if sq.Limit != defaultSessionsLimit {
		params.Set("limit", strconv.Itoa(sq.Limit))
	}
	params.Del(key)
	set(key, value)
	if enc := params.Encode(); enc != "" {
		return "/sessions?" + enc
	}
	return "/sessions"
}

// With and WithoutDates are with() for templates.
func (sq sessionsQuery) With(key, value string) string { return sq.with(key, value) }

func (sq sessionsQuery) WithoutDates() string {
	sq.After, sq.Before = "", ""
	return sq.with("since", "")
}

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

// collect applies the query. Matches come back whole; the window is cut
// later so that group totals describe the group, not the window.
func collect(projects []*parser.Project, sq sessionsQuery, stars map[string]bool) []sessionEntry {
	owner := make(map[*parser.Session]*parser.Project)
	for _, p := range projects {
		for _, s := range p.Sessions {
			owner[s] = p
		}
	}
	// An exact workspace address means that workspace. The shared name
	// match is a substring match, which would also bring its namesakes.
	for _, p := range projects {
		if sq.Project != "" && p.EncodedName == sq.Project {
			projects = []*parser.Project{p}
			sq.Filter.Scope, sq.Filter.ProjectName = catalog.ScopeAll, ""
			break
		}
	}
	var out []sessionEntry
	for _, s := range catalog.ApplySessionQuery(projects, sq.Filter) {
		p := owner[s]
		if sq.Starred && !stars[s.ID] {
			continue
		}
		if !matchesSearch(s, sq.Search) {
			_, name := workspaceName(p)
			if !strings.Contains(strings.ToLower(name), strings.ToLower(sq.Search)) {
				continue
			}
		}
		out = append(out, sessionEntry{s, p})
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
	entries := collect(projects, sq, starSet())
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
		out["version"] = s.version
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}
