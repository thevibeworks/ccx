package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/insight"
)

func guarded(t *testing.T, allow ...string) http.Handler {
	t.Helper()
	names, err := newHostNames("reader.example.net", allow)
	if err != nil {
		t.Fatal(err)
	}
	return handler(names)
}

func ask(h http.Handler, method, target, host string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader("{}"))
	r.Host = host
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGuard_AnswersOnlyToNamesAStrangerCannotOwn(t *testing.T) {
	setupReader(t)
	h := guarded(t, "ccx.example.com", " https://Tunnel.Example.org:443/path ", "")
	for host, want := range map[string]int{
		"localhost":                200,
		"localhost:8080":           200,
		"LOCALHOST.:8080":          200,
		"127.0.0.1:8080":           200,
		"192.168.1.20":             200,
		"[::1]:8080":               200,
		"[fd00::1]":                200,
		"macbook:8080":             200,
		"macbook.local:8080":       200,
		"app.localhost:8080":       200,
		"host.docker.internal":     200,
		"reader.example.net:8080":  200, // --host
		"ccx.example.com":          200, // --allow-host
		"CCX.Example.Com.:8443":    200,
		"tunnel.example.org":       200,
		"evil.example":             403,
		"evil.example:8080":        403,
		"evil.example.":            403,
		"localhost.evil.example":   403,
		"127.0.0.1.evil.example":   403,
		"x.ccx.example.com":        403,
		"ccx.example.com.evil.com": 403,
		"notlocal":                 200,
		"evil-local":               200,
		"evil.notlocal":            403,
		"":                         403,
		":8080":                    403,
	} {
		if got := ask(h, "GET", "/api/sessions", host); got.Code != want {
			t.Errorf("Host %q: %d, want %d", host, got.Code, want)
		}
	}
}

func TestGuard_CoversEveryRoute(t *testing.T) {
	setupReader(t)
	h := guarded(t)
	for _, path := range []string{"/", "/sessions", "/session" + at, "/memory", "/settings", "/search?q=x", "/insights", "/static/app.js",
		"/api/projects", "/api/sessions", "/api/session" + at, "/api/export" + at + "?format=md", "/api/watch" + at, "/api/raw" + at + "/u1",
		"/api/file?path=x", "/api/settings", "/api/find" + at + "?q=x", "/api/details" + at, "/nowhere"} {
		w := ask(h, "GET", path, "evil.example")
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "login") {
			t.Errorf("GET %s = %d for a foreign name", path, w.Code)
		}
	}
	for _, path := range []string{"/", "/session" + at, "/api/sessions", "/static/app.css", "/nowhere", "/api/image" + at + "/u1?n=1"} {
		head := ask(h, "GET", path, "localhost").Header()
		for k, want := range map[string]string{
			"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer",
			"Cross-Origin-Resource-Policy": "same-origin", "Content-Security-Policy": "frame-ancestors 'none'",
		} {
			if head.Get(k) != want {
				t.Errorf("GET %s: %s = %q, want %q", path, k, head.Get(k), want)
			}
		}
	}
}

// The refusal is what the owner of a tunnel meets after an upgrade: it
// has to carry the fix. It is a command to paste as well, so it repeats
// the request's name only when that is a name.
func TestGuard_RefusalNamesTheFlag(t *testing.T) {
	setupReader(t)
	h := guarded(t)
	body := ask(h, "GET", "/", "ccx.example.com:443").Body.String()
	for _, want := range []string{"ccx web --allow-host ccx.example.com\n", "CCX_ALLOW_HOSTS=ccx.example.com\n", "allow_hosts: [ccx.example.com]", "close this page"} {
		if !strings.Contains(body, want) {
			t.Errorf("refusal lacks %q:\n%s", want, body)
		}
	}
	if body := ask(h, "GET", "/", "a$(id).evil.example").Body.String(); strings.Contains(body, "$(") || !strings.Contains(body, "--allow-host NAME") {
		t.Errorf("refusal repeats text that is not a host name:\n%s", body)
	}
}

func TestGuard_WritesComeFromOurOwnPages(t *testing.T) {
	setupReader(t)
	h := guarded(t, "ccx.example.com")
	star := func(host string, headers ...string) int { return ask(h, "POST", "/api/star", host, headers...).Code }
	passed := star("localhost:8080") // curl: no database in this test, but not refused
	if passed == http.StatusForbidden {
		t.Fatal("a request without an Origin was refused")
	}
	for _, c := range []struct {
		host    string
		headers []string
		ok      bool
	}{
		{"localhost:8080", []string{"Origin", "http://localhost:8080", "Sec-Fetch-Site", "same-origin"}, true},
		{"ccx.example.com", []string{"Origin", "https://ccx.example.com"}, true},
		{"ccx.example.com:443", []string{"Origin", "https://ccx.example.com"}, true},
		{"[::1]:8080", []string{"Origin", "http://[::1]:8080"}, true},
		{"localhost:8080", []string{"Origin", "http://localhost:3000"}, false},
		{"localhost:8080", []string{"Origin", "http://evil.example"}, false},
		{"localhost:8080", []string{"Origin", "null"}, false},
		{"localhost:8080", []string{"Sec-Fetch-Site", "cross-site"}, false},
		{"localhost:8080", []string{"Origin", "http://localhost:8080", "Sec-Fetch-Site", "same-site"}, false},
	} {
		if got := star(c.host, c.headers...); (got != http.StatusForbidden) != c.ok {
			t.Errorf("POST to %s with %v = %d, want allowed %v", c.host, c.headers, got, c.ok)
		}
	}
	if w := ask(h, "GET", "/api/library", "localhost", "Upgrade", "websocket", "Origin", "http://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("a cross-site websocket upgrade got %d", w.Code)
	}
	if w := ask(h, "GET", "/?lang=zh-CN", "localhost", "Sec-Fetch-Site", "cross-site"); w.Header().Get("Set-Cookie") != "" {
		t.Error("a link on another site changed the language for good")
	}
	if w := ask(h, "GET", "/?lang=zh-CN", "localhost", "Sec-Fetch-Site", "same-origin"); w.Header().Get("Set-Cookie") == "" {
		t.Error("the language switcher no longer sticks")
	}
}

func TestNewHostNames_RejectsPatterns(t *testing.T) {
	for _, bad := range []string{"*.example.com", "*", "ccx example", "a..b"} {
		if _, err := newHostNames("localhost", []string{bad}); err == nil {
			t.Errorf("--allow-host %q was accepted", bad)
		}
	}
}

// An agent wrote the report from transcripts nobody vetted, so it runs
// in an origin of its own.
func TestInsightReportIsSandboxed(t *testing.T) {
	setupReader(t)
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	if _, err := insight.SaveReport("2026-03-01-week.html", []byte("<script>fetch('/api/sessions')</script>")); err != nil {
		t.Fatal(err)
	}
	csp := strings.Join(ask(guarded(t), "GET", "/insights/2026-03-01-week.html", "localhost").Header().Values("Content-Security-Policy"), "; ")
	if !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("report served with policy %q", csp)
	}
}

// A transcript names its agents, so the name is text like any other.
func TestAgentIDIsNotMarkup(t *testing.T) {
	dir := setupReader(t)
	project := filepath.Join(dir, "projects", "-work-app")
	id := `a\"><img src=x onerror=alert(1)>`
	lines := `{"type":"user","uuid":"q1","timestamp":"2026-03-01T10:00:00Z","message":{"content":"go"}}
{"type":"assistant","uuid":"q2","timestamp":"2026-03-01T10:00:01Z","message":{"id":"x1","content":[{"type":"text","text":"Asking."},{"type":"tool_use","id":"t1","name":"Task","input":{"prompt":"look","description":"look"}}]}}
{"type":"user","uuid":"q3","timestamp":"2026-03-01T10:00:09Z","toolUseResult":{"agentId":"` + id + `"},"message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}
{"type":"user","uuid":"s1","isSidechain":true,"agentId":"` + id + `","timestamp":"2026-03-01T10:00:02Z","message":{"content":"look"}}
{"type":"assistant","uuid":"s2","isSidechain":true,"agentId":"` + id + `","timestamp":"2026-03-01T10:00:03Z","message":{"id":"x2","content":[{"type":"text","text":"Found it."}]}}
`
	if err := os.WriteFile(filepath.Join(project, "sess-agentid.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	body := must(t, "/api/export/-work-app/sess-agentid?format=html")
	if !strings.Contains(body, "Found it.") {
		t.Fatal("the export lost the agent's words")
	}
	if strings.Contains(body, "<img src=x") {
		t.Error("the agent id became markup")
	}
}

// "Not found" about a path ccx may not read would say what is on disk.
func TestHandleAPIFile_SaysNothingAboutOtherPaths(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)
	there := filepath.Join(t.TempDir(), "there.txt")
	if err := os.WriteFile(there, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		there:                                 403,
		filepath.Dir(there):                   403,
		there + ".gone":                       403,
		dir + "/projects/../../../etc/passwd": 403,
		filepath.Join(dir, "auth.json"):       403,
		filepath.Join(dir, "projects", "no"):  404,
		filepath.Join(dir, "projects"):        400,
	} {
		w := httptest.NewRecorder()
		handleAPIFile(w, httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(path), nil))
		if w.Code != want {
			t.Errorf("GET /api/file?path=%s = %d, want %d", path, w.Code, want)
		}
	}
}
