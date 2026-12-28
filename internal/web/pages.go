package web

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/insight"
	"github.com/thevibeworks/ccx/internal/parser"
)

// --- Memory: what the agents are told ---

type memoryGroup struct {
	Name, Parent, Key string
	Files             []memoryDoc
}

type memoryDoc struct {
	MemoryFile
	Href string
	On   bool
	From string // the directory, when two documents share a name
}

type memoryView struct {
	Groups []memoryGroup
	Total  int
	Doc    *memoryOpen
	Scope  string // workspace name when the list is narrowed to one
}

type memoryOpen struct {
	Name, Path, Group, Provider string
	Size, Modified              string
	Body, Source                string
}

func memoryURL(path string) string { return "/memory?file=" + url.QueryEscape(path) }

func (l loc) memoryGroups(data *MemoryData) []memoryGroup {
	var out []memoryGroup
	add := func(name, parent, key string, files []MemoryFile) {
		if len(files) == 0 {
			return
		}
		g := memoryGroup{Name: name, Parent: parent, Key: key}
		names := map[string]int{}
		for _, f := range files {
			names[f.Name]++
		}
		for _, f := range files {
			d := memoryDoc{MemoryFile: f, Href: memoryURL(f.FilePath)}
			if names[f.Name] > 1 {
				d.From = filepath.Base(filepath.Dir(f.FilePath))
			}
			g.Files = append(g.Files, d)
		}
		out = append(out, g)
	}
	add(l.T("memory.global"), "", "", data.Global)
	add(l.T("memory.rules"), "", "", data.Rules)
	add(l.T("memory.codex"), "", "", data.CodexMem)
	for _, p := range data.Projects {
		add(p.Name, "", filepath.Base(filepath.Dir(filepath.Dir(p.Files[0].FilePath))), p.Files)
	}
	return out
}

func handleMemory(w http.ResponseWriter, r *http.Request) {
	p := newPage(r, "memory", "")
	p.Title = p.T("title.memory")
	in := r.URL.Query().Get("in")
	want := r.URL.Query().Get("file")

	var v memoryView
	for _, g := range p.memoryGroups(loadMemories()) {
		if in != "" && g.Key != "" && g.Key != in {
			continue
		}
		if in != "" && g.Key == in {
			v.Scope = g.Name
		}
		v.Total += len(g.Files)
		v.Groups = append(v.Groups, g)
	}
	if v.Scope != "" { // the workspace's own documents first
		sort.SliceStable(v.Groups, func(i, j int) bool { return v.Groups[i].Key == in && v.Groups[j].Key != in })
	}
	if want == "" && len(v.Groups) > 0 {
		want = v.Groups[0].Files[0].FilePath
	}
	for gi := range v.Groups {
		for fi := range v.Groups[gi].Files {
			f := &v.Groups[gi].Files[fi]
			if in != "" {
				f.Href += "&in=" + url.QueryEscape(in)
			}
			if f.FilePath != want {
				continue
			}
			f.On = true
			v.Doc = readMemory(p.loc, v.Groups[gi].Name, f.MemoryFile)
			p.Title = f.Name + " - ccx"
		}
	}
	p.Data = v
	renderPage(w, "memory.html", p)
}

var frontMatter = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)

// readMemory opens a document from the list. The path comes from the
// list ccx built, never from the URL alone.
func readMemory(l loc, group string, f MemoryFile) *memoryOpen {
	d := &memoryOpen{Name: f.Name, Path: tildePath(f.FilePath), Group: group, Provider: providerDisplayName(f.Provider)}
	data, err := os.ReadFile(f.FilePath)
	if err != nil {
		d.Body = "<p>" + esc(l.T("js.failed_load")) + "</p>"
		return d
	}
	if info, err := os.Stat(f.FilePath); err == nil {
		d.Size, d.Modified = formatBytes(info.Size()), info.ModTime().Local().Format("2006-01-02 15:04")
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	d.Source = text
	head := ""
	if g := frontMatter.FindStringSubmatch(text); g != nil {
		head = `<pre class="front">` + esc(g[1]) + `</pre>`
		text = text[len(g[0]):]
	}
	d.Body = head + renderDocument(text)
	return d
}

// projectMemoryFiles lists what the agent has written down about one
// workspace.
func projectMemoryFiles(encodedProject string) []MemoryFile {
	var files []MemoryFile
	if encodedProject == "" || strings.ContainsAny(encodedProject, `/\`) {
		return nil
	}
	for _, home := range providerHomes {
		dir := filepath.Join(home, "projects", encodedProject, "memory")
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				abs, _ := filepath.Abs(filepath.Join(dir, e.Name()))
				files = append(files, MemoryFile{Name: e.Name(), FilePath: abs, Provider: providerIDForHome(home)})
			}
		}
	}
	return files
}

// --- Insights: digests written by `ccx insight` ---

type reportRow struct{ Name, Href, Scope, Size, Made, Stamp string }

func handleInsights(w http.ResponseWriter, r *http.Request) {
	reports, err := insight.ListReports()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	p := newPage(r, "insights", "")
	p.Title = p.T("title.insights") + " - ccx"
	rows := make([]reportRow, 0, len(reports))
	for _, rep := range reports {
		rows = append(rows, reportRow{
			Name: strings.TrimSuffix(rep.Name, ".html"), Href: "/insights/" + url.PathEscape(rep.Name), Scope: rep.Scope,
			Size: formatBytes(rep.Size), Made: p.age(rep.CreatedAt), Stamp: rep.CreatedAt.Local().Format("2006-01-02 15:04"),
		})
	}
	p.Data = rows
	renderPage(w, "insights.html", p)
}

func handleInsightView(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/insights/")
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(filepath.Join(insight.InsightsDir(), name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// The report is a page of its own: an agent may have written it from
	// transcripts nobody vetted. Its scripts run, but in an origin that
	// can ask this server for nothing.
	w.Header().Add("Content-Security-Policy", "sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

// --- Search ---

func handleSearchPage(w http.ResponseWriter, r *http.Request) {
	p := newPage(r, "search", "")
	p.Title = p.T("title.search")
	p.Class = "searching"
	p.Data = strings.TrimSpace(r.URL.Query().Get("q"))
	renderPage(w, "search.html", p)
}

// --- Settings: what ccx reads, and how it shows it ---

type sourceRow struct {
	Name, Home, State, Class string
	Sessions                 string
}

type kv struct{ Key, Value string }

type fileRow struct{ Name, Path, Full string }

type settingsView struct {
	Sources     []sourceRow
	CCX, Claude []kv
	Permissions []kv
	Env         []kv
	Plugins     []string
	Config      []fileRow
	Agents      []fileRow
	Skills      []fileRow
}

var secretKey = regexp.MustCompile(`(?i)token|secret|key|password|passwd|credential|auth`)

// maskSecret keeps a credential off a page that may be on a shared
// screen. The page says that a value is set, which is what it is for.
func maskSecret(key, value string) string {
	if value != "" && secretKey.MatchString(key) {
		return "••••••"
	}
	return value
}

func sortedKV(m map[string]string, mask bool) []kv {
	out := make([]kv, 0, len(m))
	for k, v := range m {
		if mask {
			v = maskSecret(k, v)
		}
		out = append(out, kv{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func handleSettings(w http.ResponseWriter, r *http.Request) {
	p := newPage(r, "settings", "")
	p.Title = p.T("title.settings")
	cfg := config.Load()
	var v settingsView

	counts := map[string]int{}
	if snap := lib.get(freshWait); snap != nil {
		for _, project := range snap.projects {
			for _, s := range project.Sessions {
				counts[s.Provider]++
			}
		}
	}
	for _, src := range []struct{ id, home string }{
		{"claude-code", cfg.ClaudeHome}, {"codex", cfg.CodexHome}, {"grok", cfg.GrokHome},
	} {
		row := sourceRow{Name: providerDisplayName(src.id), Home: src.home, State: p.T("settings.status_active"), Class: "good"}
		if _, err := os.Stat(src.home); err != nil {
			row.State, row.Class = p.T("settings.status_missing"), "faint"
		}
		if !cfg.ProviderEnabled(src.id) {
			row.State, row.Class = p.T("settings.status_disabled"), "faint"
		}
		if row.Class == "good" {
			row.Sessions = p.n("count.session", counts[src.id])
		}
		v.Sources = append(v.Sources, row)
	}
	v.CCX = []kv{
		{"theme", cfg.Theme}, {"locale", cfg.Locale}, {"address", r.Host},
		{"default_format", cfg.DefaultFormat}, {"show_thinking", cfg.ShowThinking},
		{"syntax_highlight", fmt.Sprint(cfg.SyntaxHighlight)}, {"code_theme", cfg.CodeTheme},
		{p.T("settings.prices"), p.priceSources()},
	}
	if c := loadGlobalConfig(); c != nil {
		v.Claude = []kv{
			{p.T("settings.theme"), c.Theme}, {p.T("settings.editor_mode"), c.EditorMode},
			{p.T("settings.verbose"), fmt.Sprint(c.Verbose)}, {p.T("settings.total_startups"), formatCount(c.NumStartups)},
		}
	}
	if s := loadSettings(); s != nil {
		v.Permissions = sortedKV(s.Permissions, false)
		v.Env = sortedKV(s.Env, true)
		for name, on := range s.EnabledPlugins {
			if on {
				v.Plugins = append(v.Plugins, name)
			}
		}
		sort.Strings(v.Plugins)
	}
	for _, f := range loadConfigFiles() {
		v.Config = append(v.Config, fileRow{f.Name, tildePath(f.FilePath), f.FilePath})
	}
	for _, a := range loadAgents() {
		v.Agents = append(v.Agents, fileRow{a.Name, tildePath(a.FilePath), a.FilePath})
	}
	for _, s := range loadSkills() {
		full := filepath.Join(s.Path, "SKILL.md")
		if _, err := os.Stat(full); err != nil {
			full = filepath.Join(s.Path, "skill.md")
		}
		v.Skills = append(v.Skills, fileRow{s.Name, tildePath(s.Path), full})
	}
	p.Data = v
	renderPage(w, "settings.html", p)
}

// priceSources says whose prices the costs are made of, and from when.
func (p page) priceSources() string {
	out := p.T("settings.prices_table", parser.PricesReadOn)
	if day := parser.OfficialPricesInUse().Day; day > parser.PricesReadOn {
		out += "; " + p.T("settings.prices_vendor", day)
	}
	return out
}
