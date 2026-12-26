package trace

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

func call(id, tool string, input any) parser.ContentBlock {
	return parser.ContentBlock{Type: "tool_use", ToolID: id, ToolName: tool, ToolInput: input}
}

// oneTurn is a session with one prompt and one message of calls the
// agent made without saying anything.
func oneTurn(blocks ...parser.ContentBlock) *parser.Session {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	prompt := &parser.Message{UUID: "u", Kind: parser.KindUserPrompt, Timestamp: at, Content: []parser.ContentBlock{{Type: "text", Text: "go"}}}
	prompt.Children = []*parser.Message{{UUID: "a", Kind: parser.KindAssistant, Timestamp: at.Add(time.Minute), Content: blocks}}
	return &parser.Session{ID: "s", StartTime: at, EndTime: at.Add(time.Hour), RootMessages: []*parser.Message{prompt}}
}

func statsJSON(t *testing.T, r *TraceResult) map[string]any {
	t.Helper()
	raw, err := json.Marshal(r.Stats)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// A count nobody could make is null and "unknown", never 0.
func TestUnreadCallsMakeEditsUnknown(t *testing.T) {
	unread := call("1", "exec", "await eval(load('x'))()")
	unread.Unread = true
	silent := call("2", "Bash", map[string]any{"command": "make"})
	silent.NoStatus = true
	edit := call("3", "Write", map[string]any{"file_path": "/w/a"})

	r := Analyze(oneTurn(unread, silent))
	stats := statsJSON(t, r)
	if v, there := stats["files_edited"]; !there || v != nil || stats["files_edited_status"] != "unknown" || stats["unread_calls"] != 1.0 {
		t.Errorf("files_edited = %v (%v), unread %v; want null, unknown, 1", v, stats["files_edited_status"], stats["unread_calls"])
	}
	if v, there := stats["tool_errors"]; !there || v != nil || stats["tool_errors_status"] != "unknown" || stats["calls_without_status"] != 1.0 {
		t.Errorf("tool_errors = %v (%v); want null, unknown", v, stats["tool_errors_status"])
	}
	step := r.Turns[0].Steps[0]
	if step.UnreadCalls != 1 || len(step.Mutations) != 2 || !step.Mutations[0].Unread || step.Mutations[0].Summary == "" {
		t.Errorf("the step does not name the call that was not read: %+v", step)
	}
	text := RenderOutlineText(BuildOutline(r, 0), Paint{})
	for _, want := range []string{"files edited: unknown (1 call not read)", "tool calls failed: unknown (1 command without an exit status)", "(2 calls, 1 not read)"} {
		if !strings.Contains(text, want) {
			t.Errorf("outline lacks %q:\n%s", want, text)
		}
	}

	stats = statsJSON(t, Analyze(oneTurn(unread, edit)))
	if stats["files_edited"] != 1.0 || stats["files_edited_status"] != "at_least" {
		t.Errorf("files_edited = %v (%v), want 1, at_least", stats["files_edited"], stats["files_edited_status"])
	}
	stats = statsJSON(t, Analyze(oneTurn(call("4", "Read", nil))))
	if stats["files_edited"] != 0.0 || stats["tool_errors"] != 0.0 {
		t.Errorf("a measured zero stays 0: %v", stats)
	}
	if _, there := stats["files_edited_status"]; there {
		t.Error("a plain count carries no status")
	}
}

func TestStepWithoutNarrationHasTheTimeOfItsFirstCall(t *testing.T) {
	r := Analyze(oneTurn(call("1", "Read", nil)))
	raw, _ := json.Marshal(r)
	if want := "2026-12-01T10:01:00Z"; !strings.Contains(string(raw), `"index":1,"timestamp":"`+want) {
		t.Errorf("step time is not %s: %s", want, raw)
	}
	blank := oneTurn(call("1", "Bash", map[string]any{"command": "ls"}))
	blank.StartTime, blank.EndTime = time.Time{}, time.Time{}
	blank.RootMessages[0].Children[0].Timestamp = time.Time{}
	raw, _ = json.Marshal(BuildOutline(Analyze(blank), 0))
	if strings.Contains(string(raw), "0001-01-01") {
		t.Errorf("a missing time is written as a date: %s", raw)
	}
}

func TestPathsOfAPatch(t *testing.T) {
	patch := "*** Begin Patch\n*** Update File: a.go\n*** Move to: b.go\n@@\n-x\n+y\n*** End Patch"
	for name, input := range map[string]any{
		"text":          patch,
		"in an object":  map[string]any{"patch": patch},
		"through shell": map[string]any{"command": "apply_patch <<'EOF'\n" + patch + "\nEOF"},
		"as changes":    map[string]any{"changes": map[string]any{"a.go": nil, "b.go": nil}},
	} {
		if got, want := extractPaths(input), []string{"a.go", "b.go"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
	if got := extractPaths(map[string]any{"command": "grep -n '*** Begin Patch\n*** Update File: x' docs"}); len(got) != 0 {
		t.Errorf("a search for the marker is not a patch: %v", got)
	}
}

// A thread another agent started has no human prompt. Its work is in no
// turn, and used to be in no number either.
func TestWorkWithoutAPromptIsCountedAndSaid(t *testing.T) {
	failed := &parser.Message{UUID: "r", Kind: parser.KindToolResult, Timestamp: time.Date(2026, 12, 1, 10, 2, 0, 0, time.UTC),
		Content: []parser.ContentBlock{{Type: "tool_result", ToolID: "2", IsError: true, ToolResult: "Exit code 1"}}}
	session := oneTurn(call("1", "Write", map[string]any{"file_path": "/w/a"}), call("2", "Bash", map[string]any{"command": "false"}))
	session.RootMessages = append(session.RootMessages[0].Children, failed)

	r := Analyze(session)
	if len(r.Turns) != 0 || r.Stats.TurnCount != 0 || r.Stats.StepCount != 0 {
		t.Errorf("no prompt, no turn: %+v", r.Stats)
	}
	if r.Stats.FilesEdited != 1 || r.Stats.ToolErrors != 1 {
		t.Errorf("edited %d, errors %d; want 1 and 1", r.Stats.FilesEdited, r.Stats.ToolErrors)
	}
	if len(r.Warnings) != 1 || r.Warnings[0].Kind != "work_outside_turns" || !strings.Contains(r.Warnings[0].Message, "2 tool calls") {
		t.Errorf("warnings = %+v", r.Warnings)
	}
	if w := Analyze(oneTurn(call("1", "Read", nil))).Warnings; len(w) != 0 {
		t.Errorf("all work in turns: %+v", w)
	}
}
