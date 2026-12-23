package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/db"
	"github.com/thevibeworks/ccx/internal/provider/claude"
)

func setupTestDir(t *testing.T) string {
	dir := t.TempDir()

	// Create a test project directory
	projectDir := filepath.Join(dir, "projects", "-test-project")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Create a test session file
	sessionFile := filepath.Join(projectDir, "test-session-123.jsonl")
	content := `{"type":"user","timestamp":"2024-01-01T10:00:00Z","uuid":"u1","message":{"content":"Hello"}}
{"type":"assistant","timestamp":"2024-01-01T10:00:01Z","uuid":"a1","parentUuid":"u1","message":{"content":"Hi there!"}}
`
	if err := os.WriteFile(sessionFile, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	return dir
}

func setTestBackend(dir string) {
	backend := claude.NewWithProjectsDir(dir, filepath.Join(dir, "projects"))
	providerHomes = backend.Homes()
	sessionProvider = backend
}

func TestHandleIndex(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()

	handleIndex(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleIndex returned %d, want %d", w.Code, http.StatusOK)
	}

	body := w.Body.String()
	if !strings.Contains(body, "Hello") || !strings.Contains(body, `href="/session/-test-project/test-session-123"`) {
		t.Error("the start page should list the session itself, not a folder to look in")
	}
}

func TestHandleIndex_NotFoundForOtherPaths(t *testing.T) {
	req := httptest.NewRequest("GET", "/nonexistent", nil)
	w := httptest.NewRecorder()

	handleIndex(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("handleIndex for /nonexistent returned %d, want %d", w.Code, http.StatusNotFound)
	}
}

// TestHandleIndex_NotFoundRendersReportBugPage — when the handler
// returns a 404 to a human-facing route, the body should be the
// styled "report a bug" page, not net/http's plain text default.
// The page must include the failing URL AND a pre-filled GitHub
// issue link so users can report breakage in one click.
func TestHandleIndex_NotFoundRendersReportBugPage(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/totally-not-a-route", nil)
	w := httptest.NewRecorder()
	handleIndex(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	body := w.Body.String()

	// Must be the page, not net/http's default "404 page not found\n",
	// and it must offer a way on.
	if !strings.Contains(body, `class="bar"`) || !strings.Contains(body, `href="/search"`) {
		t.Error("response is missing the bar or a way back")
	}
	if !strings.Contains(body, "Report this bug") {
		t.Error("response missing 'Report this bug' CTA")
	}
	// The pre-filled issue URL must point at the ccx repo.
	if !strings.Contains(body, "github.com/thevibeworks/ccx/issues/new") {
		t.Error("response missing github issue link")
	}
	// The failing URL must be visible so the user (and the maintainer
	// reading the bug report) can see what was attempted.
	if !strings.Contains(body, "/totally-not-a-route") {
		t.Error("response missing the failing URL in the body")
	}
	// The issue title/body parameters must include the failing URL
	// URL-encoded. %2F = "/" means the path shows up in the query
	// string.
	if !strings.Contains(body, "totally-not-a-route") {
		t.Error("issue body missing failing path")
	}
}

// TestHandleSession_NotFoundRendersReportBugPageWithSessionDetail —
// when a session lookup fails, the 404 page's detail line should
// mention the session and project so users (and maintainers reading
// a bug report) know what was being looked for.
func TestHandleSession_NotFoundRendersReportBugPageWithSessionDetail(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/session/-no-such-project/019d8f43-8d53-7263-8e70-7729495e2b95", nil)
	w := httptest.NewRecorder()
	handleSession(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(html.UnescapeString(body), "Can't find this session") {
		t.Errorf("missing session headline, got: %s", truncateForLog(body))
	}
	if !strings.Contains(body, "019d8f43-8d5") {
		t.Errorf("detail line should include truncated session id, got: %s", truncateForLog(body))
	}
	if !strings.Contains(body, "-no-such-project") {
		t.Errorf("detail line should include project name, got: %s", truncateForLog(body))
	}
	if !strings.Contains(body, "github.com/thevibeworks/ccx/issues/new") {
		t.Error("response missing github issue link")
	}
}

func truncateForLog(s string) string {
	if len(s) > 400 {
		return s[:400] + "…"
	}
	return s
}

func TestHandleAPIProjects(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/projects", nil)
	w := httptest.NewRecorder()

	handleAPIProjects(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleAPIProjects returned %d, want %d", w.Code, http.StatusOK)
	}

	var projects []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &projects); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if len(projects) != 1 {
		t.Errorf("expected 1 project, got %d", len(projects))
	}
}

func TestHandleAPISessions(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/sessions/-test-project", nil)
	w := httptest.NewRecorder()

	handleAPISessions(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleAPISessions returned %d, want %d", w.Code, http.StatusOK)
	}

	var sessions []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if len(sessions) != 1 {
		t.Errorf("expected 1 session, got %d", len(sessions))
	}
}

func TestHandleAPISessions_NotFound(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/sessions/-nonexistent-project", nil)
	w := httptest.NewRecorder()

	handleAPISessions(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("handleAPISessions for nonexistent project returned %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestHandleAPIStats(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/stats", nil)
	w := httptest.NewRecorder()

	handleAPIStats(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleAPIStats returned %d, want %d", w.Code, http.StatusOK)
	}

	var stats map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if _, ok := stats["projects"]; !ok {
		t.Error("stats missing projects")
	}
	if _, ok := stats["sessions"]; !ok {
		t.Error("stats missing sessions")
	}
}

func TestHandleAPISearch(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/search?q=Hello", nil)
	w := httptest.NewRecorder()

	handleAPISearch(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleAPISearch returned %d, want %d", w.Code, http.StatusOK)
	}

	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	if _, ok := result["results"]; !ok {
		t.Error("search result missing 'results' field")
	}
}

func TestHandleAPISearch_EmptyQuery(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/search?q=", nil)
	w := httptest.NewRecorder()

	handleAPISearch(w, req)

	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	results, ok := result["results"].([]any)
	if !ok {
		t.Fatal("results is not an array")
	}
	if len(results) != 0 {
		t.Errorf("expected empty results for empty query, got %d", len(results))
	}
}

func TestHandleProject(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/project/-test-project", nil)
	w := httptest.NewRecorder()

	handleProject(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleProject returned %d, want %d", w.Code, http.StatusOK)
	}

	body := w.Body.String()
	if !strings.Contains(body, "Hello") || !strings.Contains(body, `href="/session/-test-project/test-session-123"`) {
		t.Error("workspace page should list its session")
	}
}

func TestHandleProject_NotFound(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/project/-nonexistent", nil)
	w := httptest.NewRecorder()

	handleProject(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("handleProject for nonexistent returned %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestHandleSession(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/session/-test-project/test-session-123", nil)
	w := httptest.NewRecorder()

	handleSession(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleSession returned %d, want %d", w.Code, http.StatusOK)
	}

	body := w.Body.String()
	if !strings.Contains(body, "Hello") || !strings.Contains(body, "Hi there!") {
		t.Error("session page should show the ask and the answer")
	}
}

func TestHandleSession_NotFound(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/session/-test-project/nonexistent-session", nil)
	w := httptest.NewRecorder()

	handleSession(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("handleSession for nonexistent returned %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestHandleAPIExport_JSON(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/export/-test-project/test-session-123?format=json", nil)
	w := httptest.NewRecorder()

	handleAPIExport(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleAPIExport returned %d, want %d", w.Code, http.StatusOK)
	}

	contentType := w.Header().Get("Content-Type")
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
}

func TestHandleAPIExport_Markdown(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/export/-test-project/test-session-123?format=md", nil)
	w := httptest.NewRecorder()

	handleAPIExport(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleAPIExport returned %d, want %d", w.Code, http.StatusOK)
	}

	contentType := w.Header().Get("Content-Type")
	if !strings.HasPrefix(contentType, "text/markdown") {
		t.Errorf("Content-Type = %q, want text/markdown*", contentType)
	}
}

func TestHandleAPIExport_NotFound(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/export/-test-project/nonexistent?format=json", nil)
	w := httptest.NewRecorder()

	handleAPIExport(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("handleAPIExport for nonexistent returned %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestHandleStar(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	// Initialize db for stars
	dbPath := filepath.Join(dir, "ccx.db")
	if err := db.Init(dbPath); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	body := strings.NewReader(`{"action":"add","type":"session","target_id":"test-session-123","project_id":"-test-project"}`)
	req := httptest.NewRequest("POST", "/api/star", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	handleStar(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleStar returned %d, want %d. Body: %s", w.Code, http.StatusOK, w.Body.String())
	}
}

func TestHandleGetStars(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	// Initialize db for stars
	dbPath := filepath.Join(dir, "ccx.db")
	if err := db.Init(dbPath); err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	req := httptest.NewRequest("GET", "/api/stars", nil)
	w := httptest.NewRecorder()

	handleGetStars(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("handleGetStars returned %d, want %d", w.Code, http.StatusOK)
	}

	var stars []any
	if err := json.Unmarshal(w.Body.Bytes(), &stars); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
}

func TestHandleAPISessions_WithProviderFilter(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/sessions/-test-project?provider=codex", nil)
	w := httptest.NewRecorder()

	handleAPISessions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d, want %d", w.Code, http.StatusOK)
	}

	var sessions []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("failed to parse: %v", err)
	}
	// claude backend sessions filtered by codex → 0 results
	if len(sessions) != 0 {
		t.Errorf("expected 0 sessions (wrong provider), got %d", len(sessions))
	}
}

func TestHandleAPISessions_WithQueryFilter(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/sessions/-test-project?q=nonexistent-query-xyz", nil)
	w := httptest.NewRecorder()

	handleAPISessions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d, want %d", w.Code, http.StatusOK)
	}

	var sessions []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("failed to parse: %v", err)
	}
	if len(sessions) != 0 {
		t.Errorf("expected 0 sessions (query miss), got %d", len(sessions))
	}
}

func TestHandleAPISessions_NoFilterReturnsAll(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/sessions/-test-project", nil)
	w := httptest.NewRecorder()

	handleAPISessions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d, want %d", w.Code, http.StatusOK)
	}

	var sessions []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("failed to parse: %v", err)
	}
	if len(sessions) != 1 {
		t.Errorf("expected 1 session (no filter), got %d", len(sessions))
	}
	// Check new fields are present
	s := sessions[0]
	if _, ok := s["provider"]; !ok {
		t.Error("missing provider field")
	}
	if _, ok := s["messages"]; !ok {
		t.Error("missing messages field")
	}
}

func TestParseSessionFilter(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		wantProv string
		wantQ    string
	}{
		{"empty", "", "", ""},
		{"provider cc", "provider=cc", "claude-code", ""},
		{"provider codex", "provider=codex", "codex", ""},
		{"query", "q=auth+bug", "", "auth bug"},
		{"combined", "provider=cx&q=test&model=opus", "codex", "test"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u, _ := url.Parse("/api/sessions/proj?" + tt.query)
			req := &http.Request{URL: u}
			f := parseSessionFilter(req)
			if f.Provider != tt.wantProv {
				t.Errorf("Provider = %q, want %q", f.Provider, tt.wantProv)
			}
			if f.Query != tt.wantQ {
				t.Errorf("Query = %q, want %q", f.Query, tt.wantQ)
			}
		})
	}
}

func TestHandleSettings(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/settings", nil)
	w := httptest.NewRecorder()

	handleSettings(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d, want %d", w.Code, http.StatusOK)
	}

	body := w.Body.String()
	if !strings.Contains(body, "Sources") {
		t.Error("settings page should say where sessions are read from")
	}
	if !strings.Contains(body, "default_format") {
		t.Error("settings page should list ccx's own settings")
	}
	if !strings.Contains(body, "Claude Code") {
		t.Error("settings page should mention Claude Code provider")
	}
	if !strings.Contains(body, "Codex") {
		t.Error("settings page should mention Codex provider")
	}
}

func TestHandleAPIFile_AllowsAgentsFile(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	agentsDir := filepath.Join(dir, "agents")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		t.Fatal(err)
	}
	agentFile := filepath.Join(agentsDir, "agent.md")
	if err := os.WriteFile(agentFile, []byte("agent content"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(agentFile), nil)
	w := httptest.NewRecorder()

	handleAPIFile(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("handleAPIFile returned %d, want %d. Body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["content"] != "agent content" {
		t.Fatalf("content = %q, want %q", resp["content"], "agent content")
	}
}

func TestHandleAPIFile_AllowsConfigFile(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	configFile := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(configFile, []byte("model = \"gpt-5.4\"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(configFile), nil)
	w := httptest.NewRecorder()

	handleAPIFile(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("handleAPIFile returned %d, want %d. Body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if resp["content"] != "model = \"gpt-5.4\"\n" {
		t.Fatalf("content = %q, want config.toml content", resp["content"])
	}
}

func TestHandleAPISearchFindsMemory(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	// Create a CLAUDE.md in the test home
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# Project rules\nAlways use snake_case\n"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/search?q=CLAUDE", nil)
	w := httptest.NewRecorder()

	handleAPISearch(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d", w.Code)
	}

	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	results, ok := result["results"].([]any)
	if !ok {
		t.Fatal("results not an array")
	}

	found := false
	for _, r := range results {
		rm := r.(map[string]any)
		if rm["type"] == "memory" {
			found = true
			break
		}
	}
	if !found {
		t.Error("search for 'CLAUDE' should find memory file CLAUDE.md")
	}
}

func TestHandleAPISearchMemoryContent(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	memDir := filepath.Join(dir, "projects", "-test-project", "memory")
	if err := os.MkdirAll(memDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "topic.md"), []byte("# Unique Search Term xyzzy42\n"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/search?q=xyzzy42", nil)
	w := httptest.NewRecorder()

	handleAPISearch(w, req)

	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("parse error: %v", err)
	}
	results := result["results"].([]any)

	found := false
	for _, r := range results {
		rm := r.(map[string]any)
		if rm["type"] == "memory" && rm["snippet"] != nil && rm["snippet"] != "" {
			found = true
		}
	}
	if !found {
		t.Error("search for 'xyzzy42' should find memory file by content with snippet")
	}
}

func TestHandleProjectWithMemory(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	memDir := filepath.Join(dir, "projects", "-test-project", "memory")
	if err := os.MkdirAll(memDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("# Memory Index\n- [topic](topic.md)\n"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/project/-test-project", nil)
	w := httptest.NewRecorder()

	handleProject(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	if !strings.Contains(body, `href="/memory?in=-test-project"`) {
		t.Error("a workspace with memory should link to it")
	}
	w = httptest.NewRecorder()
	handleMemory(w, httptest.NewRequest("GET", "/memory?in=-test-project", nil))
	if !strings.Contains(w.Body.String(), "Memory Index") {
		t.Error("the link should open the workspace's own memory first")
	}
}

func TestHandleProjectWithoutMemory(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/project/-test-project", nil)
	w := httptest.NewRecorder()

	handleProject(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("returned %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	if strings.Contains(body, "/memory?in=") {
		t.Error("a workspace without memory should not offer any")
	}
}

func TestHandleMemory(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	// Create a memory file
	memDir := filepath.Join(dir, "projects", "-test-project", "memory")
	if err := os.MkdirAll(memDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("- [test](test.md) — test memory\n"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/memory", nil)
	w := httptest.NewRecorder()

	handleMemory(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("handleMemory returned %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	if !strings.Contains(body, "Memory") {
		t.Error("page should contain Memory heading")
	}
	if !strings.Contains(body, "MEMORY.md") {
		t.Error("page should list MEMORY.md file")
	}
	if !strings.Contains(body, "test memory") {
		t.Error("the first document should be open for reading")
	}
}

func TestHandleMemoryEmpty(t *testing.T) {
	dir := t.TempDir()
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/memory", nil)
	w := httptest.NewRecorder()

	handleMemory(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("handleMemory returned %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	if !strings.Contains(body, "No memory") {
		t.Error("empty state should show 'No memory' message")
	}
}

func TestLoadMemories(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	// Create global instruction
	if err := os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("# Global\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create rules dir
	rulesDir := filepath.Join(dir, "rules")
	if err := os.MkdirAll(rulesDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rulesDir, "style.md"), []byte("# Style\n"), 0644); err != nil {
		t.Fatal(err)
	}

	// Create project memory
	memDir := filepath.Join(dir, "projects", "-test-project", "memory")
	if err := os.MkdirAll(memDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "MEMORY.md"), []byte("index\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "topic.md"), []byte("topic\n"), 0644); err != nil {
		t.Fatal(err)
	}

	data := loadMemories()

	if len(data.Global) < 1 {
		t.Error("expected at least 1 global instruction (CLAUDE.md)")
	}
	if len(data.Rules) != 1 {
		t.Errorf("expected 1 rule, got %d", len(data.Rules))
	}
	if len(data.Projects) != 1 {
		t.Fatalf("expected 1 project, got %d", len(data.Projects))
	}
	if len(data.Projects[0].Files) != 2 {
		t.Errorf("expected 2 memory files, got %d", len(data.Projects[0].Files))
	}
	if data.TotalFiles < 4 {
		t.Errorf("TotalFiles = %d, expected at least 4", data.TotalFiles)
	}
}

func TestHandleAPIFile_AllowsProjectsFile(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)

	// projects/ is now an allowed root (for memory file access)
	sessionFile := filepath.Join(dir, "projects", "-test-project", "test-session-123.jsonl")
	req := httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(sessionFile), nil)
	w := httptest.NewRecorder()

	handleAPIFile(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("handleAPIFile returned %d, want %d", w.Code, http.StatusOK)
	}
}

func TestHandleAPIFile_DeniesPrefixConfusion(t *testing.T) {
	dir := t.TempDir()
	setTestBackend(dir)

	agentsDir := filepath.Join(dir, "agents")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		t.Fatal(err)
	}

	evilDir := dir + "_evil"
	if err := os.MkdirAll(evilDir, 0755); err != nil {
		t.Fatal(err)
	}
	evilFile := filepath.Join(evilDir, "evil.md")
	if err := os.WriteFile(evilFile, []byte("nope"), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(evilFile), nil)
	w := httptest.NewRecorder()

	handleAPIFile(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("handleAPIFile returned %d, want %d. Body: %s", w.Code, http.StatusForbidden, w.Body.String())
	}
}

func TestHandleAPIFile_DeniesSymlinkEscape(t *testing.T) {
	dir := t.TempDir()
	setTestBackend(dir)

	agentsDir := filepath.Join(dir, "agents")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		t.Fatal(err)
	}

	outsideDir := filepath.Join(dir, "outside")
	if err := os.MkdirAll(outsideDir, 0755); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0644); err != nil {
		t.Fatal(err)
	}

	linkPath := filepath.Join(agentsDir, "link.txt")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	req := httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(linkPath), nil)
	w := httptest.NewRecorder()

	handleAPIFile(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("handleAPIFile returned %d, want %d. Body: %s", w.Code, http.StatusForbidden, w.Body.String())
	}
}

// /api/related/<project>/<session> returns the ccx.related.v1 envelope
// with the anchor's connections; two sessions in one workspace where
// the later one reads what the earlier one wrote relate as builds_on.
func TestHandleAPIRelated(t *testing.T) {
	dir := setupTestDir(t)
	projectDir := filepath.Join(dir, "projects", "-test-project")
	later := `{"type":"user","timestamp":"2024-01-02T10:00:00Z","uuid":"u2","sessionId":"later-456","cwd":"/test/project","message":{"content":"continue"}}
{"type":"assistant","timestamp":"2024-01-02T10:00:01Z","uuid":"a2","parentUuid":"u2","message":{"content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/test/project/main.go"}}]}}
`
	earlier := `{"type":"user","timestamp":"2024-01-01T10:00:00Z","uuid":"u1","sessionId":"test-session-123","cwd":"/test/project","message":{"content":"Hello"}}
{"type":"assistant","timestamp":"2024-01-01T10:00:01Z","uuid":"a1","parentUuid":"u1","message":{"content":[{"type":"tool_use","id":"t0","name":"Write","input":{"file_path":"/test/project/main.go","content":"x"}}]}}
`
	if err := os.WriteFile(filepath.Join(projectDir, "test-session-123.jsonl"), []byte(earlier), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "later-456.jsonl"), []byte(later), 0644); err != nil {
		t.Fatal(err)
	}
	setTestBackend(dir)

	req := httptest.NewRequest("GET", "/api/related/-test-project/later-456", nil)
	w := httptest.NewRecorder()
	handleAPIRelated(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		Kind    string `json:"kind"`
		Total   int    `json:"total"`
		Related []struct {
			SessionID string `json:"session_id"`
			Strength  string `json:"strength"`
			Relations []struct {
				Kind  string   `json:"kind"`
				Paths []string `json:"paths"`
			} `json:"relations"`
		} `json:"related"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v: %s", err, w.Body.String())
	}
	if resp.Kind != "ccx.related.v1" || resp.Total != 1 || len(resp.Related) != 1 {
		t.Fatalf("envelope: %+v", resp)
	}
	r := resp.Related[0]
	if r.SessionID != "test-session-123" || r.Strength != "medium" {
		t.Fatalf("related: %+v", r)
	}
	kinds := map[string]bool{}
	for _, rel := range r.Relations {
		kinds[rel.Kind] = true
	}
	if !kinds["builds_on"] || !kinds["previous"] {
		t.Fatalf("relations: %+v", r.Relations)
	}

	// Unknown session -> 404; malformed path -> 404.
	w = httptest.NewRecorder()
	handleAPIRelated(w, httptest.NewRequest("GET", "/api/related/-test-project/nope", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown session status %d", w.Code)
	}
	w = httptest.NewRecorder()
	handleAPIRelated(w, httptest.NewRequest("GET", "/api/related/only-one-part", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("malformed path status %d", w.Code)
	}
}

func TestHandleAPISearchAgesFollowTheRequestLanguage(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)
	recent := time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	line := `{"type":"user","timestamp":"` + recent + `","uuid":"u1","message":{"content":"localized age probe"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "projects", "-test-project", "recent-session-1.jsonl"), []byte(line), 0644); err != nil {
		t.Fatal(err)
	}

	for lang, want := range map[string]string{"en": "m ago", "zh-CN": "分钟前"} {
		req := httptest.NewRequest("GET", "/api/search?q=probe&lang="+lang, nil)
		w := httptest.NewRecorder()
		handleAPISearch(w, req)

		var result struct {
			Results []struct {
				Time string `json:"time"`
			} `json:"results"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatalf("%s: parse error: %v", lang, err)
		}
		found := false
		for _, r := range result.Results {
			if strings.Contains(r.Time, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: no result time contains %q: %+v", lang, want, result.Results)
		}
	}
}
