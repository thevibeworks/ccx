package web

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The page shows a transcript to its owner. A file is for passing on: it
// goes without the credentials, and says how many are missing.
func TestExportsAreRedactedAndPagesAreNot(t *testing.T) {
	dir := setupReader(t)
	key := "gh" + "p_" + "q7Zt2LmX9vRb4KcWn8Hd3Js5TfYg6PuE1oAi" // made up
	lines := `{"type":"user","uuid":"u1","timestamp":"2026-03-01T10:00:00Z","message":{"content":"log in with ` + key + `"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-03-01T10:00:01Z","message":{"id":"r1","content":[{"type":"text","text":"Trying it."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"GH_TOKEN=` + key + ` gh api user"}}]}}
{"type":"user","uuid":"r1","timestamp":"2026-03-01T10:00:02Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"Authorization: token ` + key + `"}]}}
`
	if err := os.WriteFile(filepath.Join(dir, "projects", "-work-app", "sess-key.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	const at = "/-work-app/sess-key"
	for format, note := range map[string]string{
		"html": "credentials redacted", "md": "Redacted in this document: 3 (", "org": "Redacted in this document: 3 (",
		"txt": "Redacted in this document: 2 (", "json": "[redacted:github-token]", "html&brief=1": "1 credential redacted",
	} {
		body := must(t, "/api/export"+at+"?format="+format)
		if strings.Contains(body, key[4:14]) {
			t.Errorf("the %s export carries the key", format)
		}
		if !strings.Contains(body, note) {
			t.Errorf("the %s export does not say %q", format, note)
		}
		if body := must(t, "/api/export"+at+"?redact=0&format="+format); !strings.Contains(body, key) || strings.Contains(body, "redacted") {
			t.Errorf("the %s export with redact=0 is not the transcript as it is", format)
		}
	}
	if page := must(t, "/session"+at); !strings.Contains(page, key) {
		t.Error("the page no longer shows the transcript as it is")
	}
	if step := must(t, "/api/step"+at+"/1.1"); !strings.Contains(step, key) {
		t.Error("a step no longer shows its call as it is")
	}
}

// Configuration files hold keys by design. The settings page says that
// one is set and does not show it, in the list and in the file.
func TestSettingsFilesHideTheirKeys(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)
	value := "q7Zt2LmX9vRb4KcWn8Hd"
	file := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(file, []byte(`{"env":{"SOME_API_KEY":"`+value+`","EDITOR":"vim"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handleAPIFile(w, httptest.NewRequest("GET", "/api/file?path="+url.QueryEscape(file), nil))
	settings := must(t, "/api/settings")
	for name, body := range map[string]string{"/api/file": w.Body.String(), "/api/settings": settings} {
		if strings.Contains(body, value) || !strings.Contains(body, "SOME_API_KEY") || !strings.Contains(body, "vim") {
			t.Errorf("%s = %s", name, body)
		}
	}
}
