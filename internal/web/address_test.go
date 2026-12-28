package web

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// twins is a store where the start of an id is not enough: two sessions of
// one minute in two workspaces, a third in one of them, and one on its own.
func twins(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, s := range [][2]string{
		{"-work-app", "01a2b8ae-1111-7000-8000-000000000001"},
		{"-work-app", "01a2b8ae-2222-7000-8000-000000000002"},
		{"-work-lib", "01a2b8ae-3333-7000-8000-000000000003"},
		{"-work-lib", "5e55aaaa-0000-4000-8000-000000000004"},
		{"-work-lib", "rollout-2025-08-01T10-00-00"}, // an old id, with a capital
	} {
		file := filepath.Join(dir, "projects", s[0], s[1]+".jsonl")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf(`{"type":"user","timestamp":"2026-02-01T10:00:00Z","uuid":"u","cwd":%q,"message":{"content":"ask of %s"}}`+"\n", strings.ReplaceAll(s[0], "-", "/"), s[1][:13])
		if err := os.WriteFile(file, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setTestBackend(dir)
}

// A link names one session. It opens that one, asks which, or says that there
// is none; it never opens another.
func TestAddress_OpensTheSessionItNames(t *testing.T) {
	twins(t)
	const app, lib, one, three, alone = "/session/-work-app/", "/session/-work-lib/", "01a2b8ae-1111-7000-8000-000000000001", "01a2b8ae-3333-7000-8000-000000000003", "5e55aaaa-0000-4000-8000-000000000004"
	for _, c := range []struct {
		name, path string
		code       int
		to         string // where it goes, or what the page says
	}{
		{"the whole address", app + one, 200, "ask of 01a2b8ae-1111"},
		{"the wrong workspace", app + alone + "?turn=1", 302, lib + alone + "?turn=1"},
		{"a workspace that is gone", "/session/-gone/" + three, 302, lib + three},
		{"a start that is enough there", lib + "01a2b8ae", 302, lib + three},
		{"a start that is not", app + "01a2b8ae", 300, "2 sessions start with 01a2b8ae"},
		{"the id alone", "/s/" + three, 302, lib + three},
		{"the start of it", "/s/5e55aaaa", 302, lib + alone},
		{"an id with a capital", "/s/rollout-2025-08-01T10-00-00", 302, lib + "rollout-2025-08-01T10-00-00"},
		{"with a step", "/s/5E55AAAA/1.2", 302, lib + alone + "?turn=1.2"},
		{"a start that several have", "/s/01a2b8ae", 300, "3 sessions start with 01a2b8ae"},
		{"too little to go by", "/s/01a", 404, "There is no session 01a"},
		{"nothing", "/s/", 404, "There is no session"},
		{"no such session", "/s/ffffffff", 404, "There is no session ffffffff"},
		{"no such session in a workspace", app + "ffffffff", 404, "There is no session ffffffff"},
	} {
		w := httptest.NewRecorder()
		routes().ServeHTTP(w, httptest.NewRequest("GET", c.path, nil))
		if w.Code != c.code {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.code)
		}
		if got := w.Header().Get("Location"); c.code == 302 && got != c.to {
			t.Errorf("%s: goes to %q, want %q", c.name, got, c.to)
		}
		if c.code != 302 && !strings.Contains(w.Body.String(), c.to) {
			t.Errorf("%s: the page does not say %q", c.name, c.to)
		}
	}
	// The page that asks tells the sessions apart by what differs.
	_, body := fetch(t, "/s/01a2b8ae/2.1")
	for _, want := range []string{`href="` + app + one + `?turn=2.1"`, "<b>" + three + "</b>", "work/lib"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page that asks which session is missing %q", want)
		}
	}
}

// The link is made the moment a session begins, before any scan saw it.
func TestAddress_FindsASessionThatJustBegan(t *testing.T) {
	twins(t)
	lib.get(-1)
	home := providerHomes[0]
	line := `{"type":"user","timestamp":"2026-02-01T11:00:00Z","uuid":"u","message":{"content":"brand new"}}` + "\n"
	if err := os.WriteFile(filepath.Join(home, "projects", "-work-app", "aaaa1111-new.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("GET", "/s/aaaa1111", nil))
	if w.Code != 302 || w.Header().Get("Location") != "/session/-work-app/aaaa1111-new" {
		t.Errorf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestAbout_SaysWhoAnswers(t *testing.T) {
	b := &slowBackend{release: make(chan struct{})}
	defer close(b.release)
	sessionProvider, providerHomes = b, []string{"/home/x/.claude"}
	var a About
	if err := json.Unmarshal([]byte(must(t, "/api/about")), &a); err != nil { // and does not wait for the scan
		t.Fatal(err)
	}
	if a.Name != "ccx" || a.Version != Version || a.PID != os.Getpid() || a.Started.IsZero() || len(a.Homes) != 1 {
		t.Errorf("about = %+v", a)
	}
}
