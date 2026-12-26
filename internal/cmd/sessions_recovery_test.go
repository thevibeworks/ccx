package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
)

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = old })

	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestSessionsAboveFindsTheNearestFolder(t *testing.T) {
	all := []*parser.Session{{ID: "top", CWD: "/wrk"}, {ID: "s1", CWD: "/wrk/proj"}, {ID: "s2", CWD: "/wrk/proj"}, {ID: "aside", CWD: "/wrk/other"}}
	found, root := sessionsAbove(all, "/wrk/proj/sub/deeper")
	if root != "/wrk/proj" || len(found) != 2 || found[0].ID != "s1" || found[1].ID != "s2" {
		t.Fatalf("got %v of %q, want s1 and s2 of /wrk/proj", found, root)
	}
	if found, root := sessionsAbove(all, "/nowhere/at/all"); found != nil || root != "" {
		t.Fatalf("got %v of %q, want nothing", found, root)
	}
}

func TestProjectFolder(t *testing.T) {
	if got := projectFolder("my-slug"); got != "" {
		t.Fatalf("a plain name is no folder: got %q", got)
	}
	if got := projectFolder("/abs/path/sub"); got != "/abs/path/sub" {
		t.Fatalf("absolute path: got %q", got)
	}
	dir := t.TempDir()
	t.Chdir(filepath.Dir(dir))
	if got := projectFolder(filepath.Base(dir)); !filepath.IsAbs(got) || filepath.Base(got) != filepath.Base(dir) {
		t.Fatalf("a folder here has an absolute path: got %q", got)
	}
}

type stubProjectDiscoverer struct {
	projects []*parser.Project
}

func (s *stubProjectDiscoverer) DiscoverProjects() ([]*parser.Project, error) {
	return s.projects, nil
}

func TestSuggestClosestProjectsRanksTokenOverlap(t *testing.T) {
	disc := &stubProjectDiscoverer{projects: []*parser.Project{
		{Name: "260715-ccx-session-watch"},
		{Name: "260324-ccx-codex"},
		{Name: "unrelated-thing"},
	}}

	out := captureStderr(t, func() {
		suggestClosestProjects(disc, "/wrk/WIP/260715_ccx-session-watch")
	})
	if !strings.Contains(out, "260715-ccx-session-watch") {
		t.Fatalf("suggestion missing best match: %q", out)
	}
	if strings.Contains(out, "unrelated-thing") {
		t.Fatalf("suggestion includes zero-overlap project: %q", out)
	}
	first := strings.Index(out, "260715-ccx-session-watch")
	second := strings.Index(out, "260324-ccx-codex")
	if second >= 0 && second < first {
		t.Fatalf("weaker match ranked first: %q", out)
	}
}
