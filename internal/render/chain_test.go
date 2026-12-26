package render

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// A session as Claude Code links it: everything hangs under what came
// before it, the answers under the calls, the work under a compaction.
func chained(t *testing.T) *parser.Session {
	t.Helper()
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	var first, last *parser.Message
	next := func(role string, kind parser.MessageKind, blocks ...parser.ContentBlock) *parser.Message {
		at = at.Add(time.Second)
		m := &parser.Message{UUID: "m" + at.Format("05"), Type: role, Kind: kind, Timestamp: at, Content: blocks}
		if first == nil {
			first = m
		} else {
			last.Children = append(last.Children, m)
		}
		if kind != parser.KindInterjection { // a leaf: nothing hangs on it
			last = m
		}
		return m
	}
	text := func(s string) parser.ContentBlock { return parser.ContentBlock{Type: "text", Text: s} }
	next("user", parser.KindUserPrompt, text("FIRST_ASK"))
	next("assistant", parser.KindAssistant, text("FIRST_WORDS"), parser.ContentBlock{Type: "tool_use", ToolID: "t1", ToolName: "Bash", ToolInput: map[string]any{"command": "ls"}})
	next("user", parser.KindToolResult, parser.ContentBlock{Type: "tool_result", ToolID: "t1", ToolResult: "OUTPUT"})
	next("user", parser.KindInterjection, text("STEPPED_IN\nsecond line"))
	next("user", parser.KindCompactSummary, text("SUMMARY")).IsCompacted = true
	next("user", parser.KindInterjection, text("AFTER_SUMMARY"))
	next("assistant", parser.KindAssistant, text("LAST_WORDS"))
	next("user", parser.KindUserPrompt, text("SECOND_ASK"))
	return &parser.Session{ID: "deadbeef99", StartTime: at, RootMessages: []*parser.Message{first}}
}

// Leaving a message out must not leave out what follows it, in any shape
// and format: the human's words, those typed while the agent worked too.
func TestExport_LosesNobodysWords(t *testing.T) {
	for _, format := range []string{"md", "org", "html", "exec"} {
		for _, shape := range []Shape{ShapeFull, ShapeBrief, ShapeTrace, ShapeExchange, ShapeHuman} {
			if shape == ShapeHuman && format != "md" {
				continue
			}
			out, err := Export(chained(t), ExportOptions{Format: format, Shape: shape})
			if err != nil {
				t.Fatal(err)
			}
			from := 0
			for _, want := range []string{"FIRST_ASK", "STEPPED_IN", "AFTER_SUMMARY", "LAST_WORDS", "SECOND_ASK"} {
				if want == "LAST_WORDS" && (shape == ShapeHuman || format == "exec") { // exec ends a turn at a compaction
					continue
				}
				i := strings.Index(out[from:], want)
				if i < 0 {
					t.Errorf("%s %s: %s is missing or out of place", format, shape, want)
					break
				}
				from += i
			}
			if !strings.Contains(strings.ToLower(out), "while the agent worked") {
				t.Errorf("%s %s: nothing tells it from an ask", format, shape)
			}
			if shape == ShapeBrief && format != "exec" && strings.Contains(out, "OUTPUT") {
				t.Errorf("%s brief: the output of a call is in it", format)
			}
		}
	}
}

func TestTerminal_LosesNobodysWords(t *testing.T) {
	for _, opts := range []TerminalOptions{{}, {FlatMode: true}} {
		old := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		err = Terminal(chained(t), opts)
		os.Stdout = old
		w.Close()
		out, _ := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"FIRST_ASK", "[USER, while the agent worked]", "STEPPED_IN", "AFTER_SUMMARY", "LAST_WORDS", "SECOND_ASK"} {
			if n := strings.Count(string(out), want); n != 1 && want[0] != '[' || n == 0 {
				t.Errorf("flat %v: %s is there %d times", opts.FlatMode, want, n)
			}
		}
	}
}

// The numbers of shape=human are those of the asks, as before.
func TestExport_ShapeHumanNumbersOnlyAsks(t *testing.T) {
	out, err := Export(chained(t), ExportOptions{Format: "md", Shape: ShapeHuman})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Turns: 2, and 2 typed while the agent worked\n", "## While the agent worked  ·  ", "STEPPED_IN\nsecond line"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "## 2 "), strings.Index(out, "SECOND_ASK"); i < 0 || j < i || strings.Contains(out, "## 3") {
		t.Errorf("the second ask is not number 2:\n%s", out)
	}
}
