package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/provider/codex"
)

// Search reads files, not an index. To stay quick it asks each file the
// cheap question first (do these bytes occur at all?) and parses only
// the ones that say yes, and of those only what a search needs
// (parser.Search). Titles are known without reading, so sessions named
// after the query are on the page at once; then hits are streamed as they
// are found, newest session first, with a running count.
//
// What is parsed at one time is bounded in bytes (searchRoom), whatever
// the number of searches, and a search ends with its request.

type hit struct {
	Kind    string `json:"kind"` // ask | words | work | output | thinking
	Turn    string `json:"turn,omitempty"`
	Message string `json:"message_id,omitempty"`
	Text    string `json:"text"`

	whole string // the text it is in, until Text is cut from it
}

// needles are the byte forms the query can take inside a JSONL record:
// as typed, and as JSON escapes it (quotes, newlines, \u00e9).
func needles(query string) [][]byte {
	q := strings.ToLower(query)
	forms := []string{q}
	add := func(s string) {
		for _, f := range forms {
			if f == s {
				return
			}
		}
		forms = append(forms, s)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(q) == nil {
		add(strings.Trim(strings.TrimSpace(buf.String()), `"`))
	}
	if std, err := json.Marshal(q); err == nil {
		add(string(std[1 : len(std)-1]))
	}
	var ascii strings.Builder
	for _, r := range q {
		if r < utf8.RuneSelf {
			ascii.WriteRune(r)
			continue
		}
		b, _ := json.Marshal(string(r))
		if len(b) > 2 && b[1] != '\\' {
			ascii.WriteString(escapeRune(r))
		} else {
			ascii.Write(b[1 : len(b)-1])
		}
	}
	add(ascii.String())
	out := make([][]byte, len(forms))
	for i, f := range forms {
		out[i] = []byte(f)
	}
	return out
}

func escapeRune(r rune) string {
	const hex = "0123456789abcdef"
	one := func(c rune) string {
		return `\u` + string([]byte{hex[c>>12&15], hex[c>>8&15], hex[c>>4&15], hex[c&15]})
	}
	if r > 0xffff {
		r -= 0x10000
		return one(0xd800+(r>>10)) + one(0xdc00+(r&0x3ff))
	}
	return one(r)
}

// fileMentions reports whether the file holds any of the needles,
// ignoring ASCII case.
func fileMentions(ctx context.Context, path string, want [][]byte) bool {
	texts := make([]parser.Folded, len(want))
	for i, n := range want {
		texts[i] = parser.Fold(string(n))
	}
	held, _ := parser.FileHolds(ctx, path, texts)
	return held
}

// sessionFiles is the transcript, the subagent transcripts that belong
// to it, and the files that a page of a Codex thread goes on from.
func sessionFiles(path string) []string {
	files := append([]string{path}, parser.SubagentFiles(path)...)
	return append(files, codex.EarlierFiles(path)...)
}

// searchRun finds the query in everything a reader can open in the
// session. limit 0 means all of it.
func searchRun(r *run, query string, limit int) (hits []hit, total int) {
	q := strings.ToLower(strings.TrimSpace(query))
	kept := 0
	hits, total = matchRun(r, q, func(string) bool { kept++; return limit == 0 || kept <= limit })
	quoteHits(hits, q)
	return hits, total
}

// quoteHits puts the words around the match in each hit. It costs more
// than finding the match, so it is for the hits that are shown.
func quoteHits(hits []hit, q string) {
	for i := range hits {
		hits[i].Text, hits[i].whole = extractSnippet(hits[i].whole, q, 140), ""
	}
}

// matchRun counts the matches of a lowercase query and lists those keep
// asks for by kind, unquoted.
func matchRun(r *run, q string, keep func(kind string) bool) (hits []hit, total int) {
	if q == "" {
		return nil, 0
	}
	holds := lowerContains(q)
	add := func(kind, turn string, m *parser.Message, text string) {
		if !holds(text) {
			return
		}
		total++
		if !keep(kind) {
			return
		}
		id := ""
		if m != nil {
			id = sanitizeID(m.UUID)
		}
		hits = append(hits, hit{Kind: kind, Turn: turn, Message: id, whole: text})
	}
	texts := func(m *parser.Message) string {
		var parts []string
		for _, b := range m.Content {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	var walk func(steps []*step, key string)
	walk = func(steps []*step, key string) {
		for _, st := range steps {
			at := key
			if at == "" {
				at = st.Key
			}
			if st.Compact != nil {
				add("output", at, st.Compact, texts(st.Compact))
			}
			for _, m := range st.Say {
				add("words", at, m, texts(m))
			}
			for _, it := range st.Items {
				switch it.Kind {
				case itemThinking:
					add("thinking", at, it.Msg, it.Block.Text)
				case itemCall:
					input := it.Block.ToolName + " "
					if s, ok := it.Block.ToolInput.(string); ok {
						input += s
					} else if it.Block.ToolInput != nil {
						input += flatText(it.Block.ToolInput)
					}
					add("work", at, it.Msg, input)
					if it.Result != nil {
						out, _ := resultParts(it.Result.ToolResult)
						add("output", at, it.ResultM, out)
					}
					if it.Agent != nil {
						walk(it.Agent.Steps, at)
					}
				case itemInterjection:
					add("ask", at, it.Msg, it.Msg.Said())
				case itemNote:
					add("output", at, it.Msg, texts(it.Msg))
				}
			}
		}
	}
	for _, t := range r.Turns {
		if t.Ask != nil {
			add("ask", t.Key, t.Ask, t.Ask.Said())
			for _, part := range parser.SplitPrompt(texts(t.Ask)) {
				if part.Kind == parser.PromptReminder {
					add("output", t.Key, t.Ask, part.Text)
				}
			}
		}
		for _, m := range []*parser.Message{t.Compact, t.Tail} {
			if m != nil {
				add("output", t.Key, m, texts(m))
			}
		}
		for _, m := range t.Preamble {
			if m.Kind == parser.KindInterjection {
				add("ask", t.Key, m, m.Said())
				continue
			}
			add("output", t.Key, m, texts(m))
		}
		walk(t.Steps, "")
	}
	return hits, total
}

// lowerContains is strings.Contains(strings.ToLower(text), q) without the
// lowered copy, where that gives the same answer.
func lowerContains(q string) func(text string) bool {
	fold := parser.Fold(q)
	lowered := func(text string) bool { return strings.Contains(strings.ToLower(text), q) }
	for _, r := range q {
		if r == utf8.RuneError || r >= utf8.RuneSelf && unicode.SimpleFold(r) != r {
			return lowered // letters with a case of their own
		}
	}
	return func(text string) bool {
		// The Kelvin sign and the dotted I are k and i when lowered.
		return fold.IndexString(text) >= 0 ||
			strings.ContainsAny(q, "ki") && (strings.Contains(text, "\u212a") || strings.Contains(text, "\u0130")) && lowered(text)
	}
}

// bestHits keeps the n most telling matches: what a person said, then
// what the agent said, then what it ran, then what came back.
func bestHits(hits []hit, n int) []hit {
	rank := map[string]int{"ask": 0, "words": 1, "work": 2, "thinking": 3, "output": 4}
	sort.SliceStable(hits, func(i, j int) bool { return rank[hits[i].Kind] < rank[hits[j].Kind] })
	return hits[:min(n, len(hits))]
}

// flatText lists the strings inside a tool input, so a snippet shows
// what was written, not JSON punctuation.
func flatText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		parts := make([]string, 0, len(t))
		for _, x := range t {
			parts = append(parts, flatText(x))
		}
		return strings.Join(parts, " ")
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(t))
		for _, k := range keys {
			parts = append(parts, flatText(t[k]))
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// extractSnippet returns the text around the first match, on one line.
func extractSnippet(text, query string, maxLen int) string {
	text = oneLine(stripANSI(text))
	r, q := []rune(text), []rune(strings.ToLower(query))
	low := []rune(strings.ToLower(text))
	if len(low) != len(r) { // case folding changed the length: match on the original
		low = r
	}
	at := -1
	for i := 0; i+len(q) <= len(low); i++ {
		if string(low[i:i+len(q)]) == string(q) {
			at = i
			break
		}
	}
	if at < 0 {
		return ""
	}
	start := max(0, at-maxLen/4)
	end := min(len(r), max(start+maxLen, at+len(q)))
	out := string(r[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

type searchResult struct {
	URL       string `json:"url"`
	Summary   string `json:"summary"`
	Project   string `json:"project"`
	Provider  string `json:"provider,omitempty"`
	Time      string `json:"time"`
	Type      string `json:"type"` // project | session | message | memory
	Snippet   string `json:"snippet"`
	MessageID string `json:"message_id,omitempty"`
	Priority  int    `json:"priority"`
	Hits      []hit  `json:"hits,omitempty"`
	HitCount  int    `json:"hit_count,omitempty"`
	Reading   bool   `json:"reading,omitempty"` // found by its name; the whole result follows
	Order     int    `json:"-"`
}

type searchProgress struct {
	Searched int `json:"searched"`
	Total    int `json:"total"`
}

const hitsPerSession = 3

// search calls found for each result as it turns up. Names answer
// first (workspaces, memory files, session titles), then contents.
//
// With early set, a session named after the query is reported twice under
// one Order: at once, without its contents, and again when it is read; and
// the sessions whose title or first prompt has the query are read first.
func (l loc) search(ctx context.Context, raw string, projects []*parser.Project, early bool, found func(searchResult), progress func(searchProgress)) {
	agent, query := parseProviderQuery(raw)
	low := strings.ToLower(query)

	if agent == "" && low != "" {
		for i, p := range projects {
			parent, name := workspaceName(p)
			dir := workspacePath(p)
			if strings.Contains(strings.ToLower(name), low) || strings.Contains(strings.ToLower(dir), low) || strings.EqualFold(p.EncodedName, query) {
				found(searchResult{
					URL: "/project/" + url.PathEscape(p.EncodedName), Summary: name, Project: parent,
					Snippet: tildePath(dir), Time: l.age(p.LastModified), Type: "project", Order: i,
				})
			}
		}
	}

	type job struct {
		i int
		p *parser.Project
		s *parser.Session
	}
	var jobs []job
	for _, p := range projects {
		for _, s := range p.Sessions {
			if agent == "" || s.Provider == agent {
				jobs = append(jobs, job{p: p, s: s})
			}
		}
	}
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].s.EndTime.After(jobs[j].s.EndTime) })
	for i := range jobs {
		jobs[i].i = i
	}
	progress(searchProgress{0, len(jobs)})
	if early && low != "" {
		place := make(map[*parser.Session]int, len(jobs))
		for _, j := range jobs {
			switch {
			case namedAfter(j.s, low):
				res := l.sessionResult(j.p, j.s)
				res.Reading, res.Order = true, j.i
				found(res)
			case strings.Contains(strings.ToLower(j.s.Summary), low):
				place[j.s] = 1
			default:
				place[j.s] = 2
			}
		}
		sort.SliceStable(jobs, func(i, j int) bool { return place[jobs[i].s] < place[jobs[j].s] })
	}
	if low != "" {
		l.searchMemory(ctx, agent, low, found)
	}

	var mu sync.Mutex
	done := 0
	queue := make(chan job)
	var wg sync.WaitGroup
	for range max(1, min(8, runtime.NumCPU()/2)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range queue {
				res, ok := l.searchSession(ctx, j.p, j.s, low)
				mu.Lock()
				if ctx.Err() == nil {
					if ok {
						res.Order = j.i
						found(res)
					}
					done++
					progress(searchProgress{done, len(jobs)})
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, j := range jobs {
		select {
		case queue <- j:
		case <-ctx.Done():
			break feed
		}
	}
	close(queue)
	wg.Wait()
}

func sessionURL(p *parser.Project, s *parser.Session) string {
	return "/session/" + url.PathEscape(p.EncodedName) + "/" + url.PathEscape(s.ID)
}

func namedAfter(s *parser.Session, low string) bool {
	return strings.Contains(strings.ToLower(s.Label()), low) || strings.HasPrefix(strings.ToLower(s.ID), low)
}

// sessionResult is a session as a result, before anything is read.
func (l loc) sessionResult(p *parser.Project, s *parser.Session) searchResult {
	_, name := workspaceName(p)
	return searchResult{
		URL: sessionURL(p, s), Summary: s.Label(), Project: name, Provider: s.Provider,
		Time: l.age(s.EndTime), Type: "session", Priority: 1,
	}
}

func (l loc) searchSession(ctx context.Context, p *parser.Project, s *parser.Session, low string) (searchResult, bool) {
	res := l.sessionResult(p, s)
	if low == "" {
		return res, true
	}
	named := namedAfter(s, low)
	res.Hits, res.HitCount = searchContent(ctx, s, low)
	if !named && len(res.Hits) == 0 {
		return res, false
	}
	if len(res.Hits) > 0 {
		h := res.Hits[0]
		res.Snippet, res.MessageID = h.Text, h.Message
		if !named {
			res.Type, res.Priority = "message", 3
		}
		res.URL += "?turn=" + url.QueryEscape(h.Turn) + "&find=" + url.QueryEscape(low)
		if h.Message != "" {
			res.URL += "#msg-" + h.Message
		}
	}
	return res, true
}

// searchContent finds a lowercase query in one session: the best hits, and
// how many there are. Nothing of the session is kept but those.
func searchContent(ctx context.Context, s *parser.Session, low string) (hits []hit, total int) {
	files := sessionFiles(s.FilePath)
	stamp := stampFiles(files)
	if had, ok := answers.get(low, s.FilePath, stamp); ok {
		return had.hits, had.total
	}
	want := needles(low)
	for _, f := range files {
		if fileMentions(ctx, f, want) {
			hits, total = searchParsed(ctx, s, low, stamp.size)
			break
		}
	}
	if ctx.Err() == nil {
		answers.put(low, s.FilePath, answer{stamp, hits, total})
	}
	return hits, total
}

func searchParsed(ctx context.Context, s *parser.Session, low string, size int64) (hits []hit, total int) {
	done, err := searchRoom.take(ctx, size)
	if err != nil {
		return nil, 0
	}
	defer done()
	for find := parser.SearchFor(ctx, low); ; find = find.Whole() {
		full, err := provider.ParseForSearch(sessionProvider, find, s.FilePath)
		if err != nil || full == nil {
			return nil, 0
		}
		kinds := map[string]int{} // of each kind, no more than can be among the best
		hits, total = matchRun(buildRun(full, ""), low, func(kind string) bool {
			kinds[kind]++
			return kinds[kind] <= hitsPerSession
		})
		hits = bestHits(hits, hitsPerSession)
		cut := slices.ContainsFunc(hits, func(h hit) bool { return strings.Contains(h.whole, parser.CutMark) })
		if !cut || find.IsWhole() {
			quoteHits(hits, low)
			return slices.Clone(hits), total // not the array with every other text in it
		}
	}
}

func (l loc) searchMemory(ctx context.Context, provider, low string, found func(searchResult)) {
	i := 0
	for _, g := range l.memoryGroups(loadMemories()) {
		for _, f := range g.Files {
			if ctx.Err() != nil {
				return
			}
			i++
			if provider != "" && f.Provider != provider {
				continue
			}
			named := strings.Contains(strings.ToLower(f.Name), low)
			snippet := ""
			if data, err := os.ReadFile(f.FilePath); err == nil && strings.Contains(strings.ToLower(string(data)), low) {
				snippet = extractSnippet(string(data), low, 140)
			}
			if !named && snippet == "" {
				continue
			}
			res := searchResult{
				URL: memoryURL(f.FilePath), Summary: f.Name, Project: g.Name, Provider: f.Provider,
				Type: "memory", Snippet: snippet, Priority: 1, Order: i,
			}
			if !named {
				res.Priority = 3
			}
			found(res)
		}
	}
}

// handleAPISearch serves GET /api/search?q=: the best results as one
// JSON document, or with stream=1 as NDJSON while they are found.
func handleAPISearch(w http.ResponseWriter, r *http.Request) {
	l := locFrom(r)
	raw := strings.TrimSpace(r.URL.Query().Get("q"))
	if raw == "" {
		writeJSON(w, map[string]any{"results": []any{}})
		return
	}
	projects, err := lib.projects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if r.URL.Query().Get("stream") == "1" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		flusher, _ := w.(http.Flusher)
		enc := json.NewEncoder(w)
		var mu sync.Mutex
		send := func(v any, flush bool) {
			mu.Lock()
			defer mu.Unlock()
			_ = enc.Encode(v)
			if flush && flusher != nil {
				flusher.Flush()
			}
		}
		l.search(r.Context(), raw, projects, true,
			func(res searchResult) {
				send(map[string]any{"result": res, "order": res.Order}, true)
			},
			func(p searchProgress) {
				if p.Searched%25 == 0 || p.Searched == p.Total {
					send(map[string]any{"progress": p}, true)
				}
			})
		return
	}

	// A single answer stops reading once it has more than it can show.
	const maxResults = 30
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	var mu sync.Mutex
	var results []searchResult
	l.search(ctx, raw, projects, false, func(res searchResult) {
		mu.Lock()
		defer mu.Unlock()
		results = append(results, res)
		if len(results) >= maxResults*2 {
			cancel()
		}
	}, func(searchProgress) {})
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Priority != results[j].Priority {
			return results[i].Priority < results[j].Priority
		}
		return results[i].Order < results[j].Order
	})
	if len(results) > maxResults {
		results = results[:maxResults]
	}
	if results == nil {
		results = []searchResult{}
	}
	writeJSON(w, map[string]any{"results": results})
}
