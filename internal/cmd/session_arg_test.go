package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/provider/claude"
	"github.com/thevibeworks/ccx/internal/provider/codex"
	"github.com/thevibeworks/ccx/internal/provider/grok"
	"github.com/thevibeworks/ccx/internal/testpack"
)

const aUUID = "01900000-0000-7000-8000-00000000000a"

func TestParseSessionArg(t *testing.T) {
	for arg, want := range map[string][2]string{
		"e38536":                   {"", "e38536"},
		"@2":                       {"", "@2"},
		"proj:e38536":              {"proj", "e38536"},
		"proj:" + aUUID:            {"proj", aUUID},
		aUUID:                      {"", aUUID},
		"codex://threads/" + aUUID: {"", aUUID},
		strings.ToUpper(aUUID):     {"", aUUID},
		"rollout-2026-12-01T10-00-00-" + aUUID + ".jsonl":            {"", aUUID},
		"/home/x/.codex/sessions/rollout-x-" + aUUID + ".jsonl:12":   {"", aUUID},
		"http://localhost:8080/session/a-b/" + aUUID + "?turn=3.4#x": {"", aUUID},
		"see thread: " + aUUID + " (it broke)":                       {"", aUUID},
		"codex resume " + aUUID:                                      {"", aUUID},
	} {
		if project, id := parseSessionArg(arg); project != want[0] || id != want[1] {
			t.Errorf("%q = %q, %q; want %q, %q", arg, project, id, want[0], want[1])
		}
	}
}

// noScan fails the test when the sessions are listed: an id in a file
// name must not cost a read of every transcript.
type noScan struct {
	*provider.Multi
	t *testing.T
}

func (b noScan) ListSessions(catalog.SessionQuery) ([]*parser.Session, error) {
	b.t.Helper()
	b.t.Error("listed every session to find an id that a file is named after")
	return nil, nil
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIDIsFoundByFileName(t *testing.T) {
	home := t.TempDir()
	id := func(last string) string { return "01900000-0000-7000-8000-00000000000" + last }
	cl, cx, gx := filepath.Join(home, "cl"), filepath.Join(home, "cx"), filepath.Join(home, "gx")
	write(t, filepath.Join(cl, "projects", "-w", id("a")+".jsonl"),
		`{"type":"user","uuid":"u","sessionId":"`+id("a")+`","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"hi"}}`+"\n")
	rollout := func(dir, id, ext, text string) {
		write(t, filepath.Join(cx, dir, "2026", "12", "01", "rollout-2026-12-01T10-00-00-"+id+".jsonl"+ext), text)
	}
	meta := func(id string) string {
		return `{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w"}}` + "\n"
	}
	rollout("sessions", id("b"), "", meta(id("b")))
	rollout("archived_sessions", id("b"), "", meta(id("b")))
	rollout("sessions", id("c"), ".zst", string(testpack.Pack(t, meta(id("c")))))
	rollout("sessions", id("e"), ".zst", "damaged")
	write(t, filepath.Join(gx, "sessions", "%2Fw", id("d"), "chat_history.jsonl"), `{"type":"user","content":"hi"}`+"\n")
	write(t, filepath.Join(gx, "sessions", "%2Fw", id("d"), "summary.json"), `{"info":{"id":"`+id("d")+`","cwd":"/w"},"chat_format_version":1}`)

	b := noScan{provider.NewMultiWithDiskCache("", claude.New(cl), codex.New(cx), grok.New(gx)), t}
	for _, last := range []string{"a", "b", "c", "d"} {
		s, err := resolveSessionInQuery(b, allSessionsQuery(), id(last))
		if err != nil || s == nil || s.ID != id(last) {
			t.Errorf("%s: %v, %v", id(last), s, err)
		} else if strings.Contains(s.FilePath, "archived") {
			t.Errorf("the archived copy was taken: %s", s.FilePath)
		}
	}
	if _, err := resolveSessionInQuery(b, allSessionsQuery(), id("e")); err == nil || strings.Contains(err.Error(), "not found") {
		t.Errorf("a damaged rollout is there and cannot be read; got %v", err)
	}
	// A path given as Codex wrote it finds the session after it was packed.
	for _, ext := range []string{"", ".zst"} {
		_, arg := parseSessionArg(filepath.Join(cx, "sessions", "2026", "12", "01", "rollout-2026-12-01T10-00-00-"+id("c")+".jsonl"+ext))
		if s, err := resolveSessionInQuery(b, allSessionsQuery(), arg); err != nil || s == nil || s.ID != id("c") {
			t.Errorf("by path%s: %v, %v", ext, s, err)
		}
	}
}

func TestMissInANamedProjectDoesNotAdviseAll(t *testing.T) {
	b := &scopeBackend{sessions: []*parser.Session{{ID: "abcdef", ProjectName: "repo"}}}
	for name, id := range map[string]string{"elsewhere": "abcdef", "nowhere": "123456"} {
		_, err := resolveSessionInQuery(b, catalog.SessionQuery{Scope: catalog.ScopeProject, ProjectName: "other"}, id)
		if err == nil || strings.Contains(err.Error(), "--all") {
			t.Errorf("%s: %v", name, err)
		}
		if name == "elsewhere" && !strings.Contains(err.Error(), `in "repo"`) {
			t.Errorf("it must say where the session is: %v", err)
		}
	}
}

func TestIndexingIsSaidOnceAndOnlyWhenItTakesLong(t *testing.T) {
	run := func(total int, wait time.Duration) string {
		var out strings.Builder
		var n atomic.Int64
		n.Store(int64(total))
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			sayIndexing(&out, func() (int, int) { return 0, int(n.Load()) }, time.Millisecond, 20*time.Millisecond, stop)
			close(done)
		}()
		time.Sleep(wait)
		close(stop)
		<-done
		return out.String()
	}
	if got := run(7, 200*time.Millisecond); strings.Count(got, "indexing 7 session files") != 1 {
		t.Errorf("a long scan prints %q", got)
	}
	if got := run(7, 2*time.Millisecond) + run(0, 60*time.Millisecond); got != "" {
		t.Errorf("a short scan, or none, prints %q", got)
	}
}
