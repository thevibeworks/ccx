package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
)

// twoSessions is a store with sessions of two folders, and a third folder
// to stand in that has none.
func twoSessions(t *testing.T) (work, empty string) {
	t.Helper()
	project := testStore(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	work, empty = filepath.Join(root, "app"), filepath.Join(root, "elsewhere")
	for _, dir := range []string{filepath.Join(work, "sub"), empty} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(id, cwd, prompt string, age time.Duration) {
		at := time.Now().Add(-age).UTC()
		var lines []string
		for i, m := range []map[string]any{
			{"type": "user", "uuid": id + "u", "message": map[string]any{"role": "user", "content": prompt}},
			{"type": "assistant", "uuid": id + "a", "parentUuid": id + "u", "message": map[string]any{"role": "assistant", "id": id + "r",
				"model": "claude-opus-5-6", "content": []any{map[string]any{"type": "text", "text": "Done."}}}},
		} {
			m["sessionId"], m["cwd"], m["timestamp"] = id, cwd, at.Add(time.Duration(i)*time.Second).Format(time.RFC3339Nano)
			line, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(line))
		}
		store := filepath.Join(filepath.Dir(project), "-work-"+filepath.Base(cwd))
		if err := os.MkdirAll(store, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(store, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("aaaa1111-0000-4000-8000-000000000001", work, "Fix the login page", time.Hour)
	write("bbbb2222-0000-4000-8000-000000000002", work, "Write the release notes", 3*time.Hour)
	write("cccc3333-0000-4000-8000-000000000003", filepath.Join(root, "other"), "Tidy the shelves", 2*time.Hour)
	return work, empty
}

func TestNoFolderIsADeadEnd(t *testing.T) {
	work, empty := twoSessions(t)
	commands := [][]string{{}, {"sessions"}, {"trace"}, {"view"}}
	for dir, want := range map[string]string{work: "Fix the login page", filepath.Join(work, "sub"): "Fix the login page", empty: "Fix the login page"} {
		t.Chdir(dir)
		for _, args := range commands {
			if out := ccx(t, args...); !strings.Contains(out, want) {
				t.Errorf("ccx %s in %s does not show %q:\n%s", strings.Join(args, " "), filepath.Base(dir), want, out)
			}
		}
	}
	t.Chdir(work)
	if out := ccx(t); strings.Contains(out, "Tidy the shelves") {
		t.Errorf("a folder with sessions of its own shows another's:\n%s", out)
	}
	t.Chdir(empty)
	if out := ccx(t, "sessions", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("a program that asks about a folder without sessions gets %s, want []", out)
	}
}

// The number in front of a row opens that row.
func TestRowNumbersAreAddresses(t *testing.T) {
	work, empty := twoSessions(t)
	for dir, order := range map[string][]string{
		work:  {"Fix the login page", "Write the release notes"},
		empty: {"Fix the login page", "Tidy the shelves", "Write the release notes"},
	} {
		t.Chdir(dir)
		for i, want := range order {
			for _, arg := range []string{fmt.Sprint(i + 1), fmt.Sprintf("@%d", i+1)} {
				if out := ccx(t, "trace", arg); !strings.Contains(out, want) {
					t.Errorf("in %s, trace %s is not %q:\n%s", filepath.Base(dir), arg, want, out)
				}
			}
		}
	}
	t.Chdir(work)
	if out := ccx(t, "trace", "-p", "other"); !strings.Contains(out, "Tidy the shelves") {
		t.Errorf("trace -p other opens another project:\n%s", out)
	}
}

func TestAnEmptyMachineIsToldWhereCcxLooks(t *testing.T) {
	testStore(t)
	out := ccx(t)
	for _, want := range []string{"no sessions yet", "claude", "codex", "grok", "--claude-home"} {
		if !strings.Contains(out, want) {
			t.Errorf("does not say %q:\n%s", want, out)
		}
	}
}

func TestSessionListFitsTheLine(t *testing.T) {
	var sessions []*parser.Session
	for i, name := range []string{"orchard", "a-project-with-a-rather-long-name"} {
		sessions = append(sessions, &parser.Session{ID: fmt.Sprintf("%08d-aaaa", i), CWD: "/src/" + name, Model: "claude-opus-5-6",
			Title: strings.Repeat("词 and words ", 12), Shape: strings.Repeat("u13579", 6), EndTime: time.Now()})
	}
	sessions[0].Stats.CostUSD, sessions[0].Stats.InputTokens = 1234.5, 10
	for _, width := range []int{40, 60, 80, 100, 120, 200} {
		var out bytes.Buffer
		printSessions(&out, screen{width: width, cells: true}, sessions, catalog.SortTime)
		for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
			if displayLen(line) > width {
				t.Errorf("%d cells on a line of %d: %s", displayLen(line), width, line)
			}
			if !strings.Contains(line, "TITLE") && !strings.Contains(line, "词") {
				t.Errorf("no title on a line of %d: %s", width, line)
			}
		}
	}
}

func TestEveryCommandIsInTheHelp(t *testing.T) {
	arrangeHelp()
	for _, c := range rootCmd.Commands() {
		if c.IsAvailableCommand() && c.GroupID == "" && c.Name() != "help" {
			t.Errorf("%s has no place in the help", c.Name())
		}
	}
}
