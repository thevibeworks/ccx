package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
