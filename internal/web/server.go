package web

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/redact"
)

var (
	providerHomes   []string
	sessionProvider provider.Backend
)

type Settings struct {
	Env              map[string]string      `json:"env"`
	Permissions      map[string]string      `json:"permissions"`
	Hooks            map[string]interface{} `json:"hooks"`
	StatusLine       map[string]interface{} `json:"statusLine"`
	EnabledPlugins   map[string]bool        `json:"enabledPlugins"`
	PromptSuggestion bool                   `json:"promptSuggestionEnabled"`
}

type AgentInfo struct {
	Name     string
	FilePath string
}

type SkillInfo struct {
	Name string
	Path string
}

type ConfigFileInfo struct {
	Name     string `json:"name"`
	FilePath string `json:"file_path"`
}

type MemoryFile struct {
	Name     string
	FilePath string
	Provider string
}

type MemoryGroup struct {
	Name     string
	Path     string
	Provider string
	Files    []MemoryFile
}

type MemoryData struct {
	Global     []MemoryFile
	Rules      []MemoryFile
	Projects   []MemoryGroup
	CodexMem   []MemoryFile
	TotalFiles int
}

type GlobalConfig struct {
	NumStartups int    `json:"numStartups"`
	Theme       string `json:"theme"`
	Verbose     bool   `json:"verbose"`
	EditorMode  string `json:"editorMode"`
}

// Serve runs the web UI on addr. allow lists the host names it answers to
// besides local ones and the one it was bound with (see guard.go).
func Serve(addr string, allow []string, backend provider.Backend) error {
	host, _, _ := net.SplitHostPort(addr)
	names, err := newHostNames(host, allow)
	if err != nil {
		return err
	}
	sessionProvider = backend
	providerHomes = backend.Homes()
	lib.refresh(backend) // start reading now; the first page may not be asked for yet

	server := &http.Server{
		Addr:         addr,
		Handler:      handler(names),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 0, // disabled for SSE and large exports
		IdleTimeout:  120 * time.Second,
	}

	log.Printf("ccx web server listening on http://%s", addr)
	return server.ListenAndServe()
}

// handler is everything between a request and its route.
func handler(names hostNames) http.Handler {
	return guard(names, localeMiddleware(logRequest(routes())))
}

func routes() *http.ServeMux {
	mux := http.NewServeMux()
	for path, h := range map[string]http.HandlerFunc{
		// Pages
		"/":          handleIndex,
		"/sessions":  handleSessionsPage,
		"/project/":  handleProject,
		"/session/":  handleSession,
		"/s/":        handleShort,
		"/settings":  handleSettings,
		"/memory":    handleMemory,
		"/search":    handleSearchPage,
		"/insights":  handleInsights,
		"/insights/": handleInsightView,
		"/static/":   handleStatic,

		// Data
		"/api/projects":  handleAPIProjects,
		"/api/sessions":  handleAPISessions,
		"/api/sessions/": handleAPISessions,
		"/api/session/":  handleAPISession,
		"/api/related/":  handleAPIRelated,
		"/api/stats":     handleAPIStats,
		"/api/about":     handleAbout,
		"/api/settings":  handleAPISettings,
		"/api/export/":   handleAPIExport,
		"/api/search":    handleAPISearch,
		"/api/library":   handleLibraryState,
		"/api/file":      handleAPIFile,
		"/api/star":      handleStar,
		"/api/stars":     handleGetStars,

		// Parts of one session
		"/api/watch/":   handleWatch, // SSE
		"/api/step/":    handleStep,
		"/api/agent/":   handleAgent,
		"/api/raw/":     handleRaw,
		"/api/image/":   handleImage,
		"/api/find/":    handleFind,
		"/api/locate/":  handleLocate,
		"/api/tail/":    handleTail,
		"/api/details/": handleDetails,
		"/api/status/":  handleStatus,
	} {
		mux.HandleFunc(path, h)
	}
	return mux
}

// logRequest logs HTTP requests with method, path, and duration
func logRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		// Skip logging for SSE (long-running)
		if !strings.HasPrefix(r.URL.Path, "/api/watch/") {
			log.Printf("%s %s %v", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
		}
	})
}

func loadAgents() []AgentInfo {
	var agents []AgentInfo
	seen := make(map[string]bool)
	for _, home := range providerHomes {
		agentsDir := filepath.Join(home, "agents")
		entries, err := os.ReadDir(agentsDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ".md")
			if seen[name] {
				continue
			}
			seen[name] = true
			agents = append(agents, AgentInfo{
				Name:     name,
				FilePath: filepath.Join(agentsDir, entry.Name()),
			})
		}
	}
	return agents
}

func loadSkills() []SkillInfo {
	var skills []SkillInfo
	seen := make(map[string]bool)
	for _, home := range providerHomes {
		skillsDir := filepath.Join(home, "skills")
		entries, err := os.ReadDir(skillsDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if seen[entry.Name()] {
				continue
			}
			seen[entry.Name()] = true
			skills = append(skills, SkillInfo{
				Name: entry.Name(),
				Path: filepath.Join(skillsDir, entry.Name()),
			})
		}
	}
	return skills
}

func loadMemories() *MemoryData {
	data := &MemoryData{}

	providerFor := func(home string) string {
		settings := config.Load()
		if home == settings.ClaudeHome {
			return "claude-code"
		}
		return "codex"
	}

	for _, home := range providerHomes {
		prov := providerFor(home)

		// Global instructions
		for _, name := range []string{"CLAUDE.md", "instructions.md", "AGENTS.md"} {
			path := filepath.Join(home, name)
			if _, err := os.Stat(path); err == nil {
				absPath, _ := filepath.Abs(path)
				data.Global = append(data.Global, MemoryFile{Name: name, FilePath: absPath, Provider: prov})
				data.TotalFiles++
			}
		}

		// User rules (rules/*.md)
		rulesDir := filepath.Join(home, "rules")
		if entries, err := os.ReadDir(rulesDir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
					continue
				}
				absPath, _ := filepath.Abs(filepath.Join(rulesDir, entry.Name()))
				data.Rules = append(data.Rules, MemoryFile{Name: entry.Name(), FilePath: absPath, Provider: prov})
				data.TotalFiles++
			}
		}

		// Per-project memory (projects/*/memory/)
		projectsDir := filepath.Join(home, "projects")
		if projEntries, err := os.ReadDir(projectsDir); err == nil {
			for _, projEntry := range projEntries {
				if !projEntry.IsDir() {
					continue
				}
				memDir := filepath.Join(projectsDir, projEntry.Name(), "memory")
				memEntries, err := os.ReadDir(memDir)
				if err != nil {
					continue
				}
				var files []MemoryFile
				for _, entry := range memEntries {
					if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
						continue
					}
					absPath, _ := filepath.Abs(filepath.Join(memDir, entry.Name()))
					files = append(files, MemoryFile{Name: entry.Name(), FilePath: absPath, Provider: prov})
				}
				if len(files) == 0 {
					continue
				}
				data.TotalFiles += len(files)
				data.Projects = append(data.Projects, MemoryGroup{
					Name:     parser.GetProjectDisplayName(projEntry.Name()),
					Path:     parser.DecodePath(projEntry.Name()),
					Provider: prov,
					Files:    files,
				})
			}
		}

		// Codex memories (memories/)
		memoriesDir := filepath.Join(home, "memories")
		_ = filepath.WalkDir(memoriesDir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(d.Name(), ".md") {
				return nil
			}
			absPath, _ := filepath.Abs(path)
			data.CodexMem = append(data.CodexMem, MemoryFile{Name: d.Name(), FilePath: absPath, Provider: prov})
			data.TotalFiles++
			return nil
		})
	}

	sort.Slice(data.Projects, func(i, j int) bool {
		return data.Projects[i].Name < data.Projects[j].Name
	})

	return data
}

func providerIDForHome(home string) string {
	settings := config.Load()
	if home == settings.ClaudeHome {
		return "claude-code"
	}
	return "codex"
}

func handleWatch(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/watch/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}

	projectName, sessionID := parts[0], parts[1]
	session, err := findSession(projectName, sessionID)
	if err != nil || session == nil {
		http.NotFound(w, r)
		return
	}

	// SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE not supported", http.StatusInternalServerError)
		return
	}

	// Get initial file size
	filePath := session.FilePath
	stat, err := os.Stat(filePath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	lastSize := stat.Size()
	_, lastTotal, _ := parser.SourceStamp(filePath)

	// Send initial connection message
	fmt.Fprintf(w, "event: connected\ndata: {\"status\":\"watching\"}\n\n")
	flusher.Flush()

	// ?quiet=1 asks only to be told that the file grew: the page fetches
	// its own rendering and has no use for the lines.
	quiet := r.URL.Query().Get("quiet") == "1"

	const maxChunkSize = 1 << 20 // 1MB cap to prevent DoS
	var partialLine string

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			// The page shows subagents too, so for it their growth counts.
			if quiet {
				if _, total, err := parser.SourceStamp(filePath); err == nil && total > lastTotal {
					lastTotal = total
					fmt.Fprintf(w, "event: grew\ndata: {\"size\":%d}\n\n", total)
					flusher.Flush()
				}
				continue
			}

			// Check if file has grown
			stat, err := os.Stat(filePath)
			if err != nil || parser.IsPacked(filePath) { // a packed one does not grow
				continue
			}
			newSize := stat.Size()
			if newSize <= lastSize {
				continue
			}

			// Cap chunk size to prevent huge allocations
			chunkSize := newSize - lastSize
			if chunkSize > maxChunkSize {
				chunkSize = maxChunkSize
			}

			// Read new content
			file, err := os.Open(filePath)
			if err != nil {
				continue
			}
			if _, err := file.Seek(lastSize, 0); err != nil {
				file.Close()
				continue
			}
			newBytes := make([]byte, chunkSize)
			n, err := file.Read(newBytes)
			file.Close()
			if err != nil || n == 0 {
				continue
			}
			lastSize += int64(n)

			// Combine with any partial line from previous read
			data := partialLine + string(newBytes[:n])
			partialLine = ""

			// Send each complete line
			lines := strings.Split(data, "\n")
			for i, line := range lines {
				// Last element may be partial if chunk didn't end with newline
				if i == len(lines)-1 && !strings.HasSuffix(data, "\n") {
					partialLine = line
					continue
				}
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				// Send the actual JSONL line
				fmt.Fprintf(w, "event: line\ndata: %s\n\n", line)
				flusher.Flush()
			}
		}
	}
}

func handleAPIProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := lib.projects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	type projectResp struct {
		Name         string `json:"name"`
		EncodedName  string `json:"encoded_name"`
		Sessions     int    `json:"sessions"`
		LastModified string `json:"last_modified"`
	}

	resp := make([]projectResp, len(projects))
	for i, p := range projects {
		resp[i] = projectResp{
			Name:         p.Name,
			EncodedName:  p.EncodedName,
			Sessions:     len(p.Sessions),
			LastModified: p.LastModified.Format(time.RFC3339),
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func handleAPISessions(w http.ResponseWriter, r *http.Request) {
	encodedName := strings.TrimPrefix(r.URL.Path, "/api/sessions")
	encodedName = strings.TrimPrefix(encodedName, "/")
	if encodedName == "" {
		handleAPISessionsGlobal(w, r)
		return
	}
	project, err := sessionProvider.FindProject(encodedName)
	if err != nil || project == nil {
		http.NotFound(w, r)
		return
	}

	filter := parseSessionFilter(r)

	type sessionResp struct {
		ID        string `json:"id"`
		Provider  string `json:"provider"`
		Summary   string `json:"summary"`
		StartTime string `json:"start_time"`
		EndTime   string `json:"end_time"`
		Messages  int    `json:"messages"`
		Model     string `json:"model,omitempty"`
	}

	var resp []sessionResp
	for _, s := range project.Sessions {
		if !filter.IsEmpty() && !filter.Match(s) {
			continue
		}
		resp = append(resp, sessionResp{
			ID:        s.ID,
			Provider:  s.Provider,
			Summary:   s.Summary,
			StartTime: s.StartTime.Format(time.RFC3339),
			EndTime:   s.EndTime.Format(time.RFC3339),
			Messages:  s.Stats.MessageCount,
			Model:     s.Model,
		})
	}
	if resp == nil {
		resp = []sessionResp{}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func handleAPISession(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/session/")
	parts := strings.SplitN(path, "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}

	projectName, sessionID := parts[0], parts[1]
	session, err := findSession(projectName, sessionID)
	if err != nil || session == nil {
		http.NotFound(w, r)
		return
	}

	fullSession, err := sessionProvider.ParseSession(session.FilePath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(fullSession)
}

func handleAPIStats(w http.ResponseWriter, r *http.Request) {
	projects, err := lib.projects()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	totalSessions := 0
	for _, p := range projects {
		totalSessions += len(p.Sessions)
	}

	resp := map[string]interface{}{
		"projects": len(projects),
		"sessions": totalSessions,
		"provider": sessionProvider.ID(),
		"homes":    providerHomes,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func handleAPISettings(w http.ResponseWriter, r *http.Request) {
	settings := loadSettings()
	if settings != nil {
		for k, v := range settings.Env {
			settings.Env[k] = maskSecret(k, v)
		}
	}
	globalConfig := loadGlobalConfig()
	configFiles := loadConfigFiles()

	resp := map[string]interface{}{
		"settings":      settings,
		"global_config": globalConfig,
		"config_files":  configFiles,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func loadSettings() *Settings {
	for _, home := range providerHomes {
		settingsPath := filepath.Join(home, "settings.json")
		data, err := os.ReadFile(settingsPath)
		if err != nil {
			continue
		}
		var settings Settings
		if err := json.Unmarshal(data, &settings); err != nil {
			continue
		}
		return &settings
	}
	return nil
}

func loadGlobalConfig() *GlobalConfig {
	home, _ := os.UserHomeDir()
	configPath := filepath.Join(home, ".claude.json")
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil
	}

	var config GlobalConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return nil
	}
	return &config
}

func loadConfigFiles() []ConfigFileInfo {
	type candidate struct {
		path string
		name string
	}

	var files []ConfigFileInfo
	seen := make(map[string]bool)
	var candidates []candidate

	for _, home := range providerHomes {
		candidates = append(candidates,
			candidate{path: filepath.Join(home, "settings.json"), name: "settings.json"},
			candidate{path: filepath.Join(home, "config.toml"), name: "config.toml"},
			candidate{path: filepath.Join(home, "config.json"), name: "config.json"},
		)
	}

	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, candidate{
			path: filepath.Join(home, ".claude.json"),
			name: ".claude.json",
		})
	}

	for _, candidate := range candidates {
		if seen[candidate.path] {
			continue
		}
		if info, err := os.Stat(candidate.path); err == nil && !info.IsDir() {
			seen[candidate.path] = true
			files = append(files, ConfigFileInfo{
				Name:     candidate.name,
				FilePath: candidate.path,
			})
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].FilePath < files[j].FilePath
	})

	return files
}

func handleAPIFile(w http.ResponseWriter, r *http.Request) {
	filePath := r.URL.Query().Get("path")
	if filePath == "" {
		http.Error(w, "missing path parameter", http.StatusBadRequest)
		return
	}

	absPath, err := filepath.Abs(filePath)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	resolvedPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		// "Not found" is itself an answer: give it only about the places
		// this route may look in.
		if readable(absPath, func(p string) string { return p }) {
			http.Error(w, "file not found", http.StatusNotFound)
		} else {
			http.Error(w, "access denied", http.StatusForbidden)
		}
		return
	}
	if !readable(resolvedPath, resolved) {
		http.Error(w, "access denied", http.StatusForbidden)
		return
	}
	if info, err := os.Stat(resolvedPath); err == nil && info.IsDir() {
		http.Error(w, "path is a directory", http.StatusBadRequest)
		return
	}

	content, err := os.ReadFile(resolvedPath)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}

	text := string(content)
	for _, file := range loadConfigFiles() {
		if resolvedPath == resolved(file.FilePath) {
			// Keys live here by design, and the page is about the setup:
			// it says that one is set, as the list above it does.
			text = redact.Text(text)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"path":    resolvedPath,
		"content": text,
	})
}

// resolved follows symlinks; "" when the path does not exist.
func resolved(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	return real
}

// readable reports whether /api/file may show a path: what the memory
// and settings pages list, and nothing else in or outside an agent's
// home. Roots pass through resolve, so that a link out of one is judged
// by where it leads.
func readable(path string, resolve func(string) string) bool {
	for _, home := range providerHomes {
		for _, dir := range []string{"agents", "skills", "projects", "memories", "rules"} {
			if root := resolve(filepath.Join(home, dir)); root != "" && isSubpath(path, root) {
				return true
			}
		}
		for _, name := range []string{"CLAUDE.md", "instructions.md", "AGENTS.md"} {
			if path == resolve(filepath.Join(home, name)) {
				return true
			}
		}
	}
	for _, file := range loadConfigFiles() {
		if path == resolve(file.FilePath) {
			return true
		}
	}
	return false
}

func isSubpath(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	if rel == "." || rel == "" {
		return true
	}
	if rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
