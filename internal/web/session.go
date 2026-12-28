package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/accounts"
	"github.com/thevibeworks/ccx/internal/db"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/redact"
	"github.com/thevibeworks/ccx/internal/render"
	"github.com/thevibeworks/ccx/internal/trace"
)

// The session page. The frame is written and flushed before the
// transcript is parsed, so a long session shows its title at once and
// says what it is waiting for.

type sessionPage struct {
	AnswersOnly bool // a digest: there is no work in the file to show
	Project     string
	ID          string
	Short       string
	Title       string
	Workspace   string
	WsParent    string
	WsHref      string
	Provider    string
	Status      status
	Starred     bool
	Size        string
	Target      string // element id to land on
	Find        string
	OpenWork    bool
	Resume      string
	Exports     []option
	Facts       []fact
	Outline     template.HTML
	Tape        template.HTML
	Body        template.HTML
	Last        string
	HasNav      bool
}

type fact struct{ Label, Value, Tip, Href string }

// status stands beside the title: what goes on in the session, and how long
// its prompt stays in the cache.
type status struct {
	standing
	Cache promptCache
}

func (l loc) status(s *parser.Session) status {
	now := time.Now()
	return status{l.standing(s, now), l.cacheOf(s, now)}
}

// lives reports whether the workspace in an address is the session's own.
// Before the first scan is done only the folder can say.
func lives(project string, s *parser.Session) bool {
	snap := lib.known()
	if snap == nil {
		return true
	}
	p := snap.project(project)
	return p != nil && slices.ContainsFunc(p.Sessions, func(have *parser.Session) bool { return have.ID == s.ID })
}

// splitSessionPath reads "/<prefix>/<project>/<session>[/<rest>]".
func splitSessionPath(r *http.Request, prefix string) (project, id, rest string, ok bool) {
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, prefix), "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", false
	}
	if len(parts) == 3 {
		rest = parts[2]
	}
	return parts[0], parts[1], rest, true
}

// runFor loads the run an API path names, or answers 404 itself.
func runFor(w http.ResponseWriter, r *http.Request, prefix string) (*run, string, bool) {
	project, id, rest, ok := splitSessionPath(r, prefix)
	if !ok {
		http.NotFound(w, r)
		return nil, "", false
	}
	s, err := findSession(project, id)
	if err != nil || s == nil {
		http.NotFound(w, r)
		return nil, "", false
	}
	run, err := runs.load(project, s)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil, "", false
	}
	return run, rest, true
}

func handleSession(w http.ResponseWriter, r *http.Request) {
	project, id, _, ok := splitSessionPath(r, "/session/")
	if !ok {
		renderNotFoundPage(w, r, "session", "")
		return
	}
	q := r.URL.Query()
	s, err := findSession(project, id)
	if err != nil || s == nil || s.ID != id || !lives(project, s) {
		// Not the whole address: the start of an id, or a workspace the
		// session is not in. It names a session or it does not; what it
		// must never do is open another one.
		openSession(w, r, project, id, q)
		return
	}
	p := newPage(r, "", "")
	p.Class = "reader"
	sp := p.sessionFrame(project, s)
	sp.Starred = starSet()[s.ID]
	sp.Find = q.Get("find")
	sp.OpenWork = q.Get("tools") == "1"
	p.Title = sp.Title + " - ccx"
	p.Data = sp

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ExecuteTemplate(w, "session-open", p); err != nil {
		return
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	run, err := runs.load(project, s)
	if err != nil {
		p.Data = err.Error()
		_ = templates.ExecuteTemplate(w, "session-failed", p)
		return
	}
	if tp := q.Get("turn"); tp != "" {
		sp.Target = run.resolveTurnTarget(tp)
	}
	p.fillSession(&sp, run, renderer{loc: p.loc, run: run, thinking: q.Get("thinking") == "1"})
	p.Data = sp
	_ = templates.ExecuteTemplate(w, "session-body", p)
}

// sessionFrame is what the page can say before reading the transcript.
func (l loc) sessionFrame(project string, s *parser.Session) sessionPage {
	sp := sessionPage{
		Project:  project,
		ID:       s.ID,
		Short:    s.ID,
		Title:    oneLine(s.Label()),
		Provider: providerDisplayName(s.Provider),
		Status:   status{standing: l.standing(s, time.Now())},
		WsHref:   "/project/" + url.PathEscape(project),
		Resume:   parser.ResumeCommand(s.Provider, s.CWD, s.ID),
	}
	if len(sp.Short) > 8 {
		sp.Short = sp.Short[:8]
	}
	if sp.Title == "" {
		sp.Title = l.T("sessions.untitled")
	}
	if dir := s.CWD; strings.HasPrefix(dir, "/") {
		sp.WsParent, sp.Workspace = splitName(dir)
	} else {
		sp.Workspace = parser.GetProjectDisplayName(project)
	}
	if info, err := os.Stat(s.FilePath); err == nil {
		sp.Size = formatBytes(info.Size())
	}
	base := "/api/export/" + url.PathEscape(project) + "/" + url.PathEscape(s.ID) + "?format="
	for _, e := range [][2]string{
		// The other formats and shapes are in ccx export.
		{"html", "export.html"}, {"md", "export.md"}, {"json", "export.json"},
	} {
		sp.Exports = append(sp.Exports, option{Value: e[0], Label: l.T(e[1]), Href: base + e[0]})
	}
	return sp
}

func (l loc) fillSession(sp *sessionPage, run *run, rd renderer) {
	s := run.Session
	var outline, tape, body strings.Builder
	rd.b = &body
	rd.turns(run.Turns)
	rd.b = &outline
	rd.outline()
	rd.b = &tape
	rd.tape()
	sp.Body, sp.Outline, sp.Tape = template.HTML(body.String()), template.HTML(outline.String()), template.HTML(tape.String()) //nolint:gosec // renderer output is escaped at the source
	sp.HasNav = len(run.Turns) > 0
	if n := len(run.Turns); n > 0 {
		sp.Last = run.Turns[n-1].Key
	}
	sp.Facts = l.facts(run, rd.inline)
	if !rd.inline {
		sp.Status = l.status(s) // a file does not know what goes on now
	}
	if title := oneLine(s.Label()); title != "" {
		sp.Title = title
	}
}

// facts is the line under the title: where, with what, how long, how
// much. A value nobody recorded is left out, and so is what is not in the
// session itself when the page goes into a file: whose account it was, and
// the title of another session, which nobody has redacted.
func (l loc) facts(run *run, file bool) []fact {
	s := run.Session
	var out []fact
	add := func(f fact) {
		if f.Value != "" {
			out = append(out, f)
		}
	}
	add(fact{Value: l.spanText(s.StartTime, s.EndTime)})
	if parent := parentOf(s); !file && parent.Session != nil {
		add(fact{Value: l.T("sessions.helper_of", clip(oneLine(parent.Session.Label()), 60)), Href: sessionURL(parent.Project, parent.Session)})
	}
	add(fact{Value: shortModel(s.Model), Tip: tip(l.T("col.model"), "", row{providerDisplayName(s.Provider), s.Model, ""})})
	if a, ok := l.book.Last(s); ok && !file {
		add(fact{Value: claimed(a), Tip: l.accountTip(a), Href: "/sessions?acct=" + url.QueryEscape(a.Name)})
	}
	if s.GitBranch != "" && s.GitBranch != "HEAD" {
		add(fact{Value: s.GitBranch, Tip: tip(l.T("details.branch"), s.GitBranch)})
	}
	asks, active := 0, time.Duration(0)
	for _, t := range run.Turns {
		if t.Ask != nil {
			asks++
		}
		active += t.Active
	}
	add(fact{Value: l.n("fact.ask", asks)})
	if active >= time.Second {
		add(fact{Value: formatDuration(active.Seconds()), Tip: l.activeTip(active)})
	}
	if n := len(run.edits()); n > 0 {
		add(fact{Value: l.n("fact.file_edited", n)})
	}
	cost, costTip := l.costText(run.Session.Stats, s.Model)
	add(fact{Value: cost, Tip: costTip})
	return out
}

func (l loc) activeTip(active time.Duration) string {
	return tip(l.T("details.active"), formatDuration(active.Seconds()), row{l.T("tip.pauses"), l.T("tip.at_most", formatDuration(gapCap.Seconds())), ""})
}

// claimed marks an account that only the client named with a question mark.
func claimed(a accounts.Account) string {
	if a.Sure {
		return a.Name
	}
	return a.Name + "?"
}

// parentOf is the session that started this one as a helper, when it is one
// ccx knows.
func parentOf(s *parser.Session) (parent sessionEntry) {
	if snap := lib.known(); s.ParentID != "" && snap != nil {
		if found := snap.lookup("", s.ParentID); len(found) == 1 {
			return found[0]
		}
	}
	return parent
}

// eachCall visits every call in the run, the agents' included, with the
// address a reader would open to see it.
func eachCall(run *run, visit func(key string, it *item)) {
	var walk func(steps []*step, key string)
	walk = func(steps []*step, key string) {
		for _, st := range steps {
			at := key
			if at == "" {
				at = st.Key
			}
			for i := range st.Items {
				it := &st.Items[i]
				if it.Kind != itemCall {
					continue
				}
				visit(at, it)
				if it.Agent != nil {
					walk(it.Agent.Steps, at)
				}
			}
		}
	}
	for _, t := range run.Turns {
		walk(t.Steps, "")
	}
}

// edits maps each changed file to the steps that changed it, on trace's
// evidence: edit calls, patches and shell writes, but not failed or
// denied ones. A subagent's edits count for the step that started it.
func (r *run) edits() map[string][]string {
	out := map[string][]string{}
	add := func(path, key string) {
		if at := out[path]; len(at) == 0 || at[len(at)-1] != key {
			out[path] = append(at, key)
		}
	}
	byAgent := map[string][]string{}
	for _, sc := range r.Trace.Sidechains {
		byAgent[sc.AgentID] = sc.FilesEdited
	}
	for _, t := range r.Turns {
		for _, st := range t.Steps {
			if st.T != nil {
				for _, m := range st.T.Mutations {
					if m.MutatesWorkspace && !m.IsError && !m.Denied {
						for _, p := range m.Paths {
							add(p, st.Key)
						}
					}
				}
			}
			for _, it := range st.Items {
				if it.Agent != nil {
					for _, p := range byAgent[it.Agent.ID] {
						add(p, st.Key)
					}
				}
			}
		}
	}
	return out
}

// --- Parts of a session, fetched when opened ---

func writeFragment(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

// GET /api/step/<project>/<session>/<3.4>?part=: one step's calls and
// results, or those of one part when the human stepped in during the step.
func handleStep(w http.ResponseWriter, r *http.Request) {
	run, key, ok := runFor(w, r, "/api/step/")
	if !ok {
		return
	}
	st := run.find(key)
	if st == nil {
		// An agent's own step: "<agent id>.<n>".
		id, _, _ := strings.Cut(key, ".")
		if a := run.Agents[id]; a != nil {
			for _, as := range a.Steps {
				if as.Key == key {
					st = as
				}
			}
		}
	}
	if st == nil {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	rd := renderer{loc: locFrom(r), b: &b, run: run}
	items := st.Items
	if part := r.URL.Query().Get("part"); part != "" {
		parts, n := st.parts(), atoi(part)
		if n < 0 || n >= len(parts) {
			http.NotFound(w, r)
			return
		}
		items = parts[n]
	}
	rd.items(items)
	writeFragment(w, b.String())
}

// GET /api/agent/<project>/<session>/<agent id>: a subagent's steps.
func handleAgent(w http.ResponseWriter, r *http.Request) {
	run, id, ok := runFor(w, r, "/api/agent/")
	if !ok {
		return
	}
	a := run.Agents[id]
	if a == nil {
		http.NotFound(w, r)
		return
	}
	var b strings.Builder
	rd := renderer{loc: locFrom(r), b: &b, run: run}
	rd.agentBody(a)
	writeFragment(w, b.String())
}

func (r *run) message(uuid string) *parser.Message {
	for _, m := range parser.FlattenSessionMessages(r.Session) {
		if m.UUID == uuid || sanitizeID(m.UUID) == uuid {
			return m
		}
	}
	return nil
}

// GET /api/raw/<project>/<session>/<message>: the record as the agent
// wrote it, for when the page's reading of it is in question.
func handleRaw(w http.ResponseWriter, r *http.Request) {
	run, uuid, ok := runFor(w, r, "/api/raw/")
	if !ok {
		return
	}
	m := run.message(uuid)
	if m == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	var out bytes.Buffer
	if m.RawJSON != "" && json.Indent(&out, []byte(m.RawJSON), "", "  ") == nil {
		_, _ = w.Write(out.Bytes())
		return
	}
	writeJSON(w, m.Content)
}

// GET /api/image/<project>/<session>/<message>?n=: one image.
func handleImage(w http.ResponseWriter, r *http.Request) {
	run, uuid, ok := runFor(w, r, "/api/image/")
	if !ok {
		return
	}
	m := run.message(uuid)
	if m == nil {
		http.NotFound(w, r)
		return
	}
	n := atoi(r.URL.Query().Get("n"))
	var images []parser.ContentBlock
	if r.URL.Query().Get("in") == "result" {
		for _, b := range m.Content {
			if b.Type == "tool_result" {
				_, found := resultParts(b.ToolResult)
				images = append(images, found...)
			}
		}
	} else {
		images = m.Content
	}
	if n < 0 || n >= len(images) || !safeImage.MatchString(images[n].MediaType) {
		http.NotFound(w, r)
		return
	}
	data, err := base64.StdEncoding.DecodeString(images[n].ImageData)
	if err != nil {
		http.Error(w, "unreadable image", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", images[n].MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}

// GET /api/find/<project>/<session>?q=: every match in the session, in
// reading order, folded or not.
func handleFind(w http.ResponseWriter, r *http.Request) {
	run, _, ok := runFor(w, r, "/api/find/")
	if !ok {
		return
	}
	const most = 500
	hits, total := searchRun(run, r.URL.Query().Get("q"), most)
	if hits == nil {
		hits = []hit{}
	}
	writeJSON(w, map[string]any{"hits": hits, "total": total})
}

// GET /api/locate/<project>/<session>/<message>: which step holds a
// message, so links into folded work can open it.
func handleLocate(w http.ResponseWriter, r *http.Request) {
	run, id, ok := runFor(w, r, "/api/locate/")
	if !ok {
		return
	}
	for uuid, key := range run.place {
		if uuid == id || sanitizeID(uuid) == id {
			writeJSON(w, map[string]string{"at": key})
			return
		}
	}
	at := ""
	eachCall(run, func(key string, it *item) {
		if at == "" && sanitizeID(it.Block.ToolID) == id {
			at = key
		}
	})
	if at == "" {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, map[string]string{"at": at})
}

// GET /api/tail/<project>/<session>?from=<turn>: the turns from one on,
// re-rendered, plus the outline and the tape. This is how a live
// session grows without a reload.
func handleTail(w http.ResponseWriter, r *http.Request) {
	run, _, ok := runFor(w, r, "/api/tail/")
	if !ok {
		return
	}
	l := locFrom(r)
	from := r.URL.Query().Get("from")
	start := 0
	for i, t := range run.Turns {
		if t.Key == from {
			start = i
		}
	}
	var body, outline, tape strings.Builder
	rd := renderer{loc: l, run: run, b: &body}
	rd.turns(run.Turns[start:])
	rd.b = &outline
	rd.outline()
	rd.b = &tape
	rd.tape()
	steps, last := 0, ""
	for _, t := range run.Turns {
		steps += len(t.Steps)
		last = t.Key
	}
	facts := []string{}
	for _, f := range l.facts(run, false) {
		facts = append(facts, f.Value)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"body": body.String(), "outline": outline.String(), "tape": tape.String(),
		"last": last, "steps": steps, "facts": facts, "title": oneLine(run.Session.Label()),
		"status": l.statusHTML(run.Session),
	})
}

// GET /api/status/<project>/<session>: the line beside the title. A session
// that stops being live writes nothing, so the page asks now and then.
func handleStatus(w http.ResponseWriter, r *http.Request) {
	if run, _, ok := runFor(w, r, "/api/status/"); ok {
		writeFragment(w, locFrom(r).statusHTML(run.Session))
	}
}

func (l loc) statusHTML(s *parser.Session) string {
	return string(page{loc: l}.StatusHTML(l.status(s)))
}

// --- The details panel ---

type fileUse struct {
	Path, Name, Dir string
	At              []string // the steps that changed it
}

type turnCost struct {
	Key, Title, Cost, Tokens string
	Share                    float64
}

type detailsView struct {
	Facts   []fact
	Tokens  []fact
	Files   []fileUse
	ReadN   int
	Costs   []turnCost
	NoPrice string
	Agents  []*agentRun
	Failed  []callRef
	Memory  []MemoryFile
	MemHref string
	Resume  string
	Related string
}

type callRef struct{ Key, Tool, Arg string }

func handleDetails(w http.ResponseWriter, r *http.Request) {
	run, _, ok := runFor(w, r, "/api/details/")
	if !ok {
		return
	}
	p := newPage(r, "", "")
	p.Data = p.details(run)
	renderPage(w, "details", p)
}

func (l loc) details(run *run) detailsView {
	s, st := run.Session, run.Trace.Stats
	v := detailsView{
		Resume:  parser.ResumeCommand(s.Provider, s.CWD, s.ID),
		Memory:  projectMemoryFiles(run.Project),
		MemHref: "/memory?in=" + url.QueryEscape(run.Project),
		Related: "/api/related/" + url.PathEscape(run.Project) + "/" + url.PathEscape(s.ID),
	}
	add := func(list *[]fact, key, value, tip string) {
		if value != "" && value != "0" {
			*list = append(*list, fact{Label: l.T(key), Value: value, Tip: tip})
		}
	}
	add(&v.Facts, "details.agent", strings.TrimSpace(providerDisplayName(s.Provider)+" "+s.Version), "")
	models := map[string]bool{}
	for _, m := range parser.FlattenSessionMessages(s) {
		if m.Kind == parser.KindAssistant && m.Model != "" && !strings.HasPrefix(m.Model, "<") {
			models[shortModel(m.Model)] = true
		}
	}
	names := make([]string, 0, len(models))
	for m := range models {
		names = append(names, m)
	}
	sort.Strings(names)
	add(&v.Facts, "details.model", strings.Join(names, ", "), "")
	for _, a := range l.book.Of(s) {
		add(&v.Facts, "col.account", claimed(a), l.accountTip(a))
	}
	add(&v.Facts, "details.directory", tildePath(s.CWD), s.CWD)
	add(&v.Facts, "details.branch", s.GitBranch, "")
	add(&v.Facts, "details.when", l.spanText(s.StartTime, s.EndTime), "")
	active := time.Duration(0)
	for _, t := range run.Turns {
		active += t.Active
	}
	if active > 0 {
		add(&v.Facts, "details.active", formatDuration(active.Seconds()), l.activeTip(active))
	}
	add(&v.Facts, "details.stops", itoa(st.Interrupts), "")
	add(&v.Facts, "details.denials", itoa(st.Denials), "")
	add(&v.Facts, "details.stepped_in", itoa(st.Interjections), "")
	add(&v.Facts, "details.session", s.ID, "")

	used := s.Stats.AllIn()
	cost, costTip := l.costText(run.Session.Stats, s.Model)
	add(&v.Tokens, "details.cost", cost, costTip)
	add(&v.Tokens, "details.input", tokenText(used.InputTokens), "")
	add(&v.Tokens, "details.cache_read", tokenText(used.CacheReadTokens), "")
	add(&v.Tokens, "details.cache_write", tokenText(used.CacheCreateTokens), "")
	add(&v.Tokens, "details.output", tokenText(used.OutputTokens), "")
	add(&v.Tokens, "details.next_prompt", tokenText(l.cacheOf(s, time.Now()).Tokens), "")
	if used.UnpricedTokens > 0 {
		v.NoPrice = l.T("details.no_price", formatTokens(used.UnpricedTokens), s.Model)
	}

	// Cost by turn, dearest first: the turn worth opening is on top.
	most := 0.0
	type tc struct {
		t      *turn
		usd    float64
		tokens int
	}
	var costs []tc
	for _, t := range run.Turns {
		if t.T == nil {
			continue
		}
		n := t.T.InputTokens + t.T.OutputTokens + t.T.CacheReadTokens + t.T.CacheCreateTokens
		if n == 0 {
			continue
		}
		c := tc{t, t.T.CostUSD + t.T.AgentsCostUSD, n}
		most = max(most, c.usd)
		costs = append(costs, c)
	}
	sort.SliceStable(costs, func(i, j int) bool {
		if costs[i].usd != costs[j].usd {
			return costs[i].usd > costs[j].usd
		}
		return costs[i].tokens > costs[j].tokens
	})
	rd := renderer{loc: l, run: run}
	for _, c := range costs {
		row := turnCost{Key: c.t.Key, Title: rd.askTitle(c.t.Ask), Tokens: formatTokens(c.tokens), Cost: l.T("cost.unknown")}
		if c.usd > 0 {
			row.Cost, row.Share = formatCost(c.usd), 100*c.usd/most
		}
		v.Costs = append(v.Costs, row)
	}

	edited, read := run.edits(), map[string]bool{}
	eachCall(run, func(key string, it *item) {
		if it.failed() {
			v.Failed = append(v.Failed, callRef{key, toolLabel(it.Block.ToolName), toolPreview(it.Block.ToolName, it.Block.ToolInput, s.CWD)})
		} else if kindOfTool(it.Block.ToolName) == toolRead {
			for _, path := range callFiles(it.Block) {
				read[path] = true
			}
		}
	})
	for path, at := range edited {
		delete(read, path)
		rel, name := relPath(path, s.CWD), filepath.Base(path)
		v.Files = append(v.Files, fileUse{Path: path, Name: name, Dir: strings.TrimSuffix(strings.TrimSuffix(rel, name), "/"), At: at})
	}
	v.ReadN = len(read)
	sort.Slice(v.Files, func(i, j int) bool {
		if len(v.Files[i].At) != len(v.Files[j].At) {
			return len(v.Files[i].At) > len(v.Files[j].At)
		}
		return v.Files[i].Path < v.Files[j].Path
	})
	for _, a := range run.Agents {
		v.Agents = append(v.Agents, a)
	}
	sort.Slice(v.Agents, func(i, j int) bool { return v.Agents[i].Start.Before(v.Agents[j].Start) })
	return v
}

func (f fileUse) Last() string { return f.At[len(f.At)-1] }

func tokenText(n int) string {
	if n == 0 {
		return ""
	}
	return formatTokens(n)
}

// handleAPIRelated serves the session's connections to the others in
// its workspace. It parses every one of them, so it runs when asked.
func handleAPIRelated(w http.ResponseWriter, r *http.Request) {
	project, id, _, ok := splitSessionPath(r, "/api/related/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	s, err := findSession(project, id)
	if err != nil || s == nil {
		http.NotFound(w, r)
		return
	}
	related, warnings, err := trace.RelateWorkspace(sessionProvider, s, 4, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n >= 0 {
		limit = n
	}
	total := len(related)
	if limit > 0 && total > limit {
		related = related[:limit]
	}
	if related == nil {
		related = []trace.RelatedSession{}
	}
	writeJSON(w, map[string]any{
		"kind":     "ccx.related.v1",
		"session":  map[string]any{"id": s.ID, "provider": s.Provider, "project": s.ProjectName, "path": s.FilePath},
		"related":  related,
		"total":    total,
		"shown":    len(related),
		"warnings": warnings,
	})
}

// --- Export ---

func handleAPIExport(w http.ResponseWriter, r *http.Request) {
	project, id, _, ok := splitSessionPath(r, "/api/export/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	s, err := findSession(project, id)
	if err != nil || s == nil {
		http.NotFound(w, r)
		return
	}
	full, err := sessionProvider.ParseSession(s.FilePath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.URL.Query().Get("brief") == "1" {
		full = render.BriefSession(full)
	}
	if full.Title == "" {
		full.Title = s.Title
	}

	// The page shows a transcript to the person it belongs to. A file is
	// for passing on, so it goes without the credentials; ?redact=0 keeps
	// them.
	format := r.URL.Query().Get("format")
	red := redact.Redactor{Off: r.URL.Query().Get("redact") == "0"}
	full = red.Session(full, redact.Parts{Results: true, Raw: format == "" || format == "json"})
	text := func(doc string) { fmt.Fprint(w, render.WithRedactionNote(doc, format, redact.Marks(doc))) }

	send := func(contentType, name string) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", "attachment; filename="+name)
	}
	stem := "session-" + truncate(id, 8)
	switch format {
	case "", "json":
		send("application/json", stem+".json")
		_ = json.NewEncoder(w).Encode(full)
	case "html":
		send("text/html; charset=utf-8", stem+".html")
		_ = exportHTML(w, locFrom(r), project, full, ExportOptions{Thinking: true, Agents: true})
	case "md", "markdown":
		send("text/markdown; charset=utf-8", stem+".md")
		text(exportMarkdown(full))
	case "org":
		send("text/plain; charset=utf-8", stem+".org")
		text(exportOrg(full))
	case "txt", "text":
		send("text/plain; charset=utf-8", generateExportFilename(full))
		text(exportTxt(full))
	default:
		http.Error(w, "Invalid format", http.StatusBadRequest)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- Stars ---

func handleStar(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Action    string `json:"action"` // "add" or "remove"
		Type      string `json:"type"`   // "project", "session", "message"
		TargetID  string `json:"target_id"`
		ProjectID string `json:"project_id"`
		Note      string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !db.Ready() {
		http.Error(w, "stars need ccx's database, which could not be opened", http.StatusServiceUnavailable)
		return
	}
	var err error
	switch req.Action {
	case "add":
		err = db.AddStar(req.Type, req.TargetID, req.ProjectID, req.Note)
	case "remove":
		err = db.RemoveStar(req.Type, req.TargetID)
	default:
		http.Error(w, "Invalid action", http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]bool{"success": true})
}

func handleGetStars(w http.ResponseWriter, r *http.Request) {
	if !db.Ready() {
		writeJSON(w, []db.Star{})
		return
	}
	var stars []db.Star
	var err error
	if kind := r.URL.Query().Get("type"); kind != "" {
		stars, err = db.GetStars(kind)
	} else {
		stars, err = db.GetAllStars()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, stars)
}
