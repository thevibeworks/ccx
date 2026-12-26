package render

import (
	"html"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/trace"
)

// Embedded escapes in session content must never reach the terminal:
// they retitle windows and flip grep into binary mode even under
// --color=never.
func TestSanitizeContent(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"sgr", "\x1b[1mbold\x1b[0m plain", "bold plain"},
		{"osc title", "\x1b]0;evil\x07after", "after"},
		{"stray esc and nul", "a\x1bb\x00c", "abc"},
		{"keeps newline and tab", "line1\n\tline2", "line1\n\tline2"},
		{"clean passthrough", "just text", "just text"},
	}
	for _, tc := range cases {
		if got := sanitizeContent(tc.in); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSanitizeContentNoControlBytesSurvive(t *testing.T) {
	in := "x\x01\x02\x7f\x1b[31my\x1b]2;t\x1b\\z"
	got := sanitizeContent(in)
	for _, r := range got {
		if r < 0x20 && r != '\n' && r != '\t' {
			t.Fatalf("control byte %q survived in %q", r, got)
		}
	}
	if !strings.Contains(got, "x") || !strings.Contains(got, "y") || !strings.Contains(got, "z") {
		t.Fatalf("printable content lost: %q", got)
	}
}

// printed runs Terminal without colors, with local time at UTC-8.
func printed(t *testing.T, session *parser.Session) string {
	t.Helper()
	oldLocal, oldOut := time.Local, os.Stdout
	time.Local = time.FixedZone("x", -8*3600)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { time.Local, os.Stdout = oldLocal, oldOut }()
	out := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		out <- string(b)
	}()
	err = Terminal(session, TerminalOptions{})
	w.Close()
	if err != nil {
		t.Fatal(err)
	}
	return <-out
}

func TestTerminalHeadsAResultWithItsTool(t *testing.T) {
	at := time.Date(2026, 12, 26, 6, 26, 0, 0, time.UTC)
	long := "echo " + strings.Repeat("x", 300) + " END"
	msg := func(role string, kind parser.MessageKind, blocks ...parser.ContentBlock) *parser.Message {
		return &parser.Message{Type: role, Kind: kind, Timestamp: at, Content: blocks}
	}
	out := printed(t, &parser.Session{ID: "s", StartTime: at, RootMessages: []*parser.Message{
		msg("user", parser.KindUserPrompt, parser.ContentBlock{Type: "text", Text: "go"}),
		msg("assistant", parser.KindAssistant,
			parser.ContentBlock{Type: "tool_use", ToolID: "1", ToolName: "Bash", ToolInput: map[string]any{"cwd": "/w", "command": long}},
			parser.ContentBlock{Type: "tool_use", ToolID: "2", ToolName: "Read", ToolInput: map[string]any{"file_path": "/w/a"}}),
		msg("user", parser.KindToolResult,
			// Claude Code's results name no tool; Codex's are blocks.
			parser.ContentBlock{Type: "tool_result", ToolID: "1", ToolResult: strings.Repeat("line\n", 30)},
			parser.ContentBlock{Type: "tool_result", ToolID: "2", IsError: true, ToolResult: []any{map[string]any{"type": "text", "text": "no such file"}}}),
	}})
	for _, want := range []string{
		"s  2026-12-25 22:26 UTC-8",
		"     you  22:26:00\n     go\n",
		" END\n       cwd: /w\n       line\n       line\n       line\n       line\n       ... 26 more lines\n", // under its call
		"     Read  /w/a\n       failed\n       no such file\n",
		"Whole: ccx trace s --turn N.M --tools",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "map[") {
		t.Errorf("a Go value was printed:\n%s", out)
	}
	if strings.Count(out, "you  ") != 1 {
		t.Errorf("a tool's output is not the user speaking:\n%s", out)
	}
}

// Orange is the human: what an agent wrote to its subagent is not theirs,
// and neither is what the harness adds. A result whose call is not on
// screen says which tool it is from.
func TestTerminalKnowsWhoSpoke(t *testing.T) {
	at := time.Date(2026, 12, 26, 6, 26, 0, 0, time.UTC)
	text := func(s string) []parser.ContentBlock { return []parser.ContentBlock{{Type: "text", Text: s}} }
	var b strings.Builder
	p := &printer{out: &b, margin: 5, names: map[string]string{"9": "Bash"}, paired: map[string]bool{}, results: map[string]parser.ContentBlock{},
		opts: TerminalOptions{ShowAgents: true, Address: map[string]string{"u": "3", "a": "3.4"}, Paint: trace.Paint{You: func(s string) string { return "<" + s + ">" }}}}
	for _, m := range []*parser.Message{
		{UUID: "u", Type: "user", Kind: parser.KindUserPrompt, Content: text("ASK")},
		{UUID: "a", Type: "assistant", Kind: parser.KindAssistant, Content: text("ANSWER")},
		{UUID: "s", Type: "user", Kind: parser.KindUserPrompt, IsSidechain: true, Content: text("BRIEF")},
		{UUID: "h", Type: "user", Kind: parser.KindMeta, Content: text("REMINDER")},
		{UUID: "q", Type: "user", Kind: parser.KindInterjection, Content: text("WAIT")},
		{UUID: "r", Type: "user", Kind: parser.KindToolResult, Content: []parser.ContentBlock{{Type: "tool_result", ToolID: "9", ToolResult: "OUT"}}},
	} {
		m.Timestamp = at
		p.message(m, 0)
	}
	out := b.String()
	for _, want := range []string{"<3    you>", "3.4  agent", "<you stepped in>", "brief  ", "not typed by you", "result of Bash\n       OUT"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "<"); n != 2 {
		t.Errorf("%d things are the human's, want 2:\n%s", n, out)
	}
}

// The text exports go by the same clock as the terminal, and give a
// call's arguments in one order.
func TestExportsSayTheZoneAndKeepArgumentOrder(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("x", -8*3600)
	defer func() { time.Local = old }()
	at := time.Date(2026, 12, 26, 6, 26, 0, 0, time.UTC)
	input := map[string]any{"z": "1", "a": []any{"x"}, "command": "ls", "cwd": "/w"}
	session := &parser.Session{ID: "s", StartTime: at, RootMessages: []*parser.Message{
		{Type: "user", Kind: parser.KindUserPrompt, Timestamp: at, Content: []parser.ContentBlock{{Type: "text", Text: "go"}}},
		{Type: "assistant", Kind: parser.KindAssistant, Timestamp: at, Content: []parser.ContentBlock{{Type: "tool_use", ToolName: "Bash", ToolInput: input}}},
		{Type: "user", Kind: parser.KindToolResult, Timestamp: at, Content: []parser.ContentBlock{{Type: "tool_result", ToolResult: []any{map[string]any{"type": "text", "text": "a.go"}}}}},
	}}
	for _, format := range []string{"md", "org", "html"} {
		out, err := Export(session, ExportOptions{Format: format})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "2026-12-25 22:26 UTC-8") {
			t.Errorf("%s: no local start with its zone", format)
		}
		if strings.Contains(out, "map[") || !strings.Contains(out, "a.go") {
			t.Errorf("%s: a Go value was printed", format)
		}
		if !strings.Contains(html.UnescapeString(out), "command: ls\na: [\"x\"]\ncwd: /w\nz: 1") {
			t.Errorf("%s: arguments out of order:\n%s", format, out)
		}
	}
}
