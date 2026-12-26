package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/provider/claude"
	"github.com/thevibeworks/ccx/internal/trace"
)

// tracedFixture is a Claude session of one turn and two steps; the
// second runs a command longer than any summary, whose output is longer
// than any preview, and one that fails.
func tracedFixture(t *testing.T) (result *trace.TraceResult, command, output string) {
	t.Helper()
	command = "cat <<'EOF'\n" + strings.Repeat("a line of the input\n", 60) + "EOF"
	output = strings.Repeat("a line of the output\n", 400) + "the last line"
	line := func(sec int, typ, uuid string, message map[string]any) string {
		raw, _ := json.Marshal(map[string]any{"type": typ, "uuid": uuid, "sessionId": "s", "cwd": "/nowhere",
			"timestamp": fmt.Sprintf("2026-12-01T10:00:%02dZ", sec), "message": message})
		return string(raw)
	}
	use := func(id, name string, input map[string]any) map[string]any {
		return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
	}
	result0 := func(id, text string, failed bool) map[string]any {
		return map[string]any{"type": "tool_result", "tool_use_id": id, "content": text, "is_error": failed}
	}
	text := func(s string) map[string]any { return map[string]any{"type": "text", "text": s} }
	home := t.TempDir()
	path := filepath.Join(home, "projects", "-w", "11111111-1111-4111-8111-111111111111.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		line(0, "user", "u1", map[string]any{"role": "user", "content": "do the thing"}),
		line(1, "assistant", "a1", map[string]any{"role": "assistant", "content": []any{text("First I look."), use("t1", "Read", map[string]any{"file_path": "/w/a.go"})}}),
		line(2, "user", "r1", map[string]any{"role": "user", "content": []any{result0("t1", "package a", false)}}),
		line(3, "assistant", "a2", map[string]any{"role": "assistant", "content": []any{text("Then I run it."), use("t2", "Bash", map[string]any{"command": command, "timeout": 5000}), use("t3", "Bash", map[string]any{"command": "false"})}}),
		line(4, "user", "r2", map[string]any{"role": "user", "content": []any{result0("t2", output, false), result0("t3", "Exit code 1", true)}}),
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	session, err := claude.New(home).ParseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	return trace.Analyze(session), command, output
}

func rendered(t *testing.T, result *trace.TraceResult, turn string, tools, asJSON bool) string {
	t.Helper()
	oldTools, oldJSON := traceTools, traceJSON
	defer func() { traceTools, traceJSON = oldTools, oldJSON }()
	traceTools, traceJSON = tools, asJSON
	at, err := trace.ParseAddress(turn)
	if err != nil {
		t.Fatal(err)
	}
	out, err := renderTrace(result, at)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestTurnIsTextUnlessJSONIsAsked(t *testing.T) {
	result, _, _ := tracedFixture(t)
	text := rendered(t, result, "1", false, false)
	for _, want := range []string{"\n1  ", "1  do the thing\n", "First I look.", "Read       /w/a.go", "Bash       false  [failed]"} {
		if !strings.Contains(text, want) {
			t.Errorf("turn text lacks %q:\n%s", want, text)
		}
	}
	var doc struct {
		Kind string `json:"kind"`
		Turn struct {
			Steps []struct {
				Index int `json:"index"`
			} `json:"steps"`
		} `json:"turn"`
	}
	if err := json.Unmarshal([]byte(rendered(t, result, "1", false, true)), &doc); err != nil || doc.Kind != "ccx.turn.v1" || len(doc.Turn.Steps) != 2 {
		t.Fatalf("turn JSON = %+v, %v", doc, err)
	}
	if err := json.Unmarshal([]byte(rendered(t, result, "1.2", false, true)), &doc); err != nil || len(doc.Turn.Steps) != 1 || doc.Turn.Steps[0].Index != 2 {
		t.Fatalf("1.2 must be step 2 alone: %+v, %v", doc, err)
	}
	if one := rendered(t, result, "1.2", false, false); strings.Contains(one, "First I look.") || !strings.Contains(one, "Then I run it.") {
		t.Errorf("1.2 must be step 2 alone:\n%s", one)
	}
}

func TestToolsPrintsInputsAndOutputsWhole(t *testing.T) {
	result, command, output := tracedFixture(t)
	text := rendered(t, result, "1.2", true, false)
	for _, want := range []string{command, output, "timeout: 5000", "=== 1.2 [1/2] Bash", "=== 1.2 [2/2] Bash", "(failed)"} {
		if !strings.Contains(text, want) {
			t.Errorf("--tools lacks %.60q", want)
		}
	}
	if strings.Contains(text, "a.go") {
		t.Error("--turn 1.2 --tools printed a call of step 1")
	}
	var doc trace.CallsReport
	if err := json.Unmarshal([]byte(rendered(t, result, "1", true, true)), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Kind != "ccx.calls.v1" || len(doc.Calls) != 3 || doc.Calls[1].Address != "1.2" || doc.Calls[1].Output != output || !doc.Calls[2].IsError {
		t.Errorf("calls JSON = %s, %d calls", doc.Kind, len(doc.Calls))
	}
}

func TestMissingRepositoryIsSaidWhereCommitsWouldBe(t *testing.T) {
	result, _, _ := tracedFixture(t)
	result.Warnings = []trace.TraceWarning{
		{Kind: "session_git_root_missing", Message: `session cwd "/nowhere" is missing`},
		{Kind: "related_failed", Message: "other trouble"},
	}
	text := trace.RenderOutlineText(trace.BuildOutline(result, 0), trace.Paint{})
	head, rest, _ := strings.Cut(text, "\n\n")
	if strings.Contains(head, "/nowhere") || !strings.Contains(head, "other trouble") {
		t.Errorf("header:\n%s", head)
	}
	if i, j := strings.Index(rest, "Then I run it."), strings.Index(rest, "commits: none linked"); i < 0 || j < i {
		t.Errorf("the note must follow the turns:\n%s", rest)
	}
	raw, _ := json.Marshal(trace.BuildOutline(result, 0))
	if !strings.Contains(string(raw), "session_git_root_missing") {
		t.Error("JSON keeps it in warnings")
	}
}
