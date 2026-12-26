package trace

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// What the human types while the agent works is shown where the agent read
// it, and no address, count or time changes because of it.
func TestInterjectionsMoveNoAddress(t *testing.T) {
	at := func(s int) time.Time { return time.Date(2026, 1, 1, 10, 0, s, 0, time.UTC) }
	text := func(s string) parser.ContentBlock { return parser.ContentBlock{Type: "text", Text: s} }
	call := func(id string) parser.ContentBlock {
		return parser.ContentBlock{Type: "tool_use", ToolID: id, ToolName: "Bash", ToolInput: map[string]any{"command": "run " + id}}
	}
	msg := func(uuid, role string, kind parser.MessageKind, s int, blocks ...parser.ContentBlock) *parser.Message {
		return &parser.Message{UUID: uuid, Type: role, Kind: kind, Timestamp: at(s), Content: blocks}
	}
	result := func(id string, s int) *parser.Message {
		return msg("r-"+id, "user", parser.KindToolResult, s, parser.ContentBlock{Type: "tool_result", ToolID: id, ToolResult: "ok"})
	}
	said := func(uuid string, s int, words string) *parser.Message {
		return msg(uuid, "user", parser.KindInterjection, s, text(words))
	}
	build := func(with bool) *TraceResult {
		var list []*parser.Message
		for _, m := range []*parser.Message{
			msg("u1", "user", parser.KindUserPrompt, 0, text("Fix it")),
			said("q0", 1, "gently"),
			msg("a1", "assistant", parser.KindAssistant, 2, text("Looking."), call("t1")),
			result("t1", 40),
			said("q1", 10, "no, the other one\nplease"), // typed while t1 ran
			msg("a2", "assistant", parser.KindAssistant, 50, call("t2")),
			result("t2", 55),
			msg("a3", "assistant", parser.KindAssistant, 60, text("Done.")),
			said("q2", 58, strings.Repeat("long ", 1000)),
			msg("u2", "user", parser.KindUserPrompt, 90, text("Thanks")),
			msg("a4", "assistant", parser.KindAssistant, 91, text("Any time.")),
		} {
			if with || m.Kind != parser.KindInterjection {
				list = append(list, m)
			}
		}
		return Analyze(&parser.Session{ID: "s", StartTime: at(0), EndTime: at(91), RootMessages: list})
	}
	with, without := build(true), build(false)

	got := with.Turns[0].Interjections
	if len(got) != 3 || got[0].Step != 0 || got[1].Step != 1 || got[1].AfterCalls != 1 || got[2].Step != 2 || got[2].AfterCalls != 0 ||
		got[1].MessageID != "q1" || !got[1].Timestamp.Equal(at(10)) || got[1].Text != "no, the other one\nplease" || got[1].TextTruncated || !got[2].TextTruncated {
		t.Errorf("interjections = %+v", got)
	}
	if with.Stats.Interjections != 3 || with.Stats.TurnCount != 2 {
		t.Errorf("stats = %+v", with.Stats)
	}

	with.Stats.Interjections, with.GeneratedAt = 0, without.GeneratedAt
	outline, turn := RenderOutlineText(BuildOutline(build(true), 0), Paint{}), with
	one, err := turn.Select(Address{Turn: 1, Step: 1})
	if err != nil || len(one.Interjections) != 1 || one.Interjections[0].MessageID != "q1" {
		t.Errorf("--turn 1.1 has %+v, %v", one, err)
	}
	drill, _ := RenderTurnText(with, Address{Turn: 1})
	with.Turns[0].Interjections = nil
	a, _ := json.Marshal(with)
	b, _ := json.Marshal(without)
	if string(a) != string(b) {
		t.Errorf("something else changed:\n%s\n%s", a, b)
	}

	for _, want := range []string{"you stepped in 3 times", "you stepped in: gently\n1.1 ", "you stepped in: no, the other one\n1.2 "} {
		if !strings.Contains(outline, want) {
			t.Errorf("outline without %q:\n%s", want, outline)
		}
	}
	first, second, words := strings.Index(drill, "run t1"), strings.Index(drill, "run t2"), strings.Index(drill, "    no, the other one\n    please\n")
	if first < 0 || words < first || second < words {
		t.Errorf("the words do not stand between the calls:\n%s", drill)
	}
}
