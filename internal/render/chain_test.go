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
		last = m
		return m
	}
	text := func(s string) parser.ContentBlock { return parser.ContentBlock{Type: "text", Text: s} }
	next("user", parser.KindUserPrompt, text("FIRST_ASK"))
	next("assistant", parser.KindAssistant, text("FIRST_WORDS"), parser.ContentBlock{Type: "tool_use", ToolID: "t1", ToolName: "Bash", ToolInput: map[string]any{"command": "ls"}})
	next("user", parser.KindToolResult, parser.ContentBlock{Type: "tool_result", ToolID: "t1", ToolResult: "OUTPUT"})
	next("user", parser.KindCompactSummary, text("SUMMARY")).IsCompacted = true
	next("assistant", parser.KindAssistant, text("LAST_WORDS"))
	next("user", parser.KindUserPrompt, text("SECOND_ASK"))
	return &parser.Session{ID: "deadbeef99", StartTime: at, RootMessages: []*parser.Message{first}}
}

// Leaving a message out must not leave out what follows it, in any shape
// and format.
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
			for _, want := range []string{"FIRST_ASK", "LAST_WORDS", "SECOND_ASK"} {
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
		for _, want := range []string{"FIRST_ASK", "LAST_WORDS", "SECOND_ASK"} {
			if n := strings.Count(string(out), want); n != 1 {
				t.Errorf("flat %v: %s is there %d times", opts.FlatMode, want, n)
			}
		}
	}
}
