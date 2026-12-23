package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTitleSession(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sess-1.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// The list (quick parse) and the page (full parse) must call a session
// by the same name, and the name must be the most recent one.
func TestSessionTitle_LastGeneratedWinsAndUserTitleBeatsIt(t *testing.T) {
	const prompt = `{"type":"user","timestamp":"2026-01-01T10:00:00Z","uuid":"u1","message":{"content":"dia"}}`
	cases := []struct {
		name  string
		extra []string
		want  string
	}{
		{"none", nil, ""},
		{"last generated", []string{`{"type":"ai-title","aiTitle":"First guess"}`, `{"type":"ai-title","aiTitle":"Fix the parser"}`}, "Fix the parser"},
		{"user title beats a later generated one", []string{`{"type":"custom-title","customTitle":"My name"}`, `{"type":"ai-title","aiTitle":"Later"}`}, "My name"},
	}
	for _, c := range cases {
		path := writeTitleSession(t, append([]string{prompt}, c.extra...)...)
		full, err := ParseSession(path)
		if err != nil {
			t.Fatal(err)
		}
		_, _, _, _, meta := quickParseSession(path)
		if full.Title != c.want || meta.Title != c.want {
			t.Errorf("%s: full %q, quick %q, want %q", c.name, full.Title, meta.Title, c.want)
		}
	}
}

func TestSummary_SkipsInjectedSkillsAndReadsPastedPrompts(t *testing.T) {
	path := writeTitleSession(t,
		`{"type":"user","isMeta":true,"timestamp":"2026-01-01T10:00:00Z","uuid":"m1","message":{"content":"Base directory for this skill: /home/someone/skills/x"}}`,
		`{"type":"user","timestamp":"2026-01-01T10:00:01Z","uuid":"u1","message":{"content":"\n\n<pasted_content id=\"b7e4\">\nReimagine the site\nsecond line\n</pasted_content>"}}`,
	)
	full, err := ParseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	quick, _, _, _, _ := quickParseSession(path)
	if full.Summary != "Reimagine the site" || quick != full.Summary {
		t.Errorf("full %q, quick %q, want the first pasted line in both", full.Summary, quick)
	}
}

func TestLabel_PrefersTitleAndNeverPrintsThePlaceholder(t *testing.T) {
	if got := (&Session{Title: "T", Summary: "s"}).Label(); got != "T" {
		t.Errorf("Label = %q, want the title", got)
	}
	if got := (&Session{Summary: "(no summary)"}).Label(); got != "" {
		t.Errorf("Label = %q, want empty for a session nobody named", got)
	}
}

// A cold discovery pass reads in parallel; the result must be the same
// list a warm pass returns, and the progress counters must return to 0.
func TestDiscoverProjects_ParallelColdScanMatchesWarm(t *testing.T) {
	InitMetaCache("")
	dir := t.TempDir()
	for _, p := range []string{"-a", "-b", "-c"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 7 {
			line := `{"type":"user","timestamp":"2026-01-01T10:00:0` + string(rune('0'+i)) + `Z","uuid":"u","message":{"content":"ask ` + p + `"}}`
			if err := os.WriteFile(filepath.Join(dir, p, "s"+string(rune('0'+i))+".jsonl"), []byte(line+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		// Subagent transcripts are part of a session, never a row.
		if err := os.WriteFile(filepath.Join(dir, p, "agent-1.jsonl"), []byte(`{"type":"user","message":{"content":"x"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	count := func() (n int) {
		projects, err := DiscoverProjects(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range projects {
			n += len(p.Sessions)
		}
		return n
	}
	cold, warm := count(), count()
	if cold != 21 || warm != 21 {
		t.Errorf("cold %d, warm %d, want 21 sessions both times", cold, warm)
	}
	if done, total := ScanProgress(); done != 0 || total != 0 {
		t.Errorf("progress after the scan = %d/%d, want 0/0", done, total)
	}
}
