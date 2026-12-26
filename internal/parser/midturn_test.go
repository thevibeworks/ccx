package parser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Whose words a queued_command holds. The kinds of origin are those seen in
// real transcripts, and one nobody has seen.
func TestMidTurnPrompt_IsOnlyTheHuman(t *testing.T) {
	for _, c := range []struct{ name, attachment, want string }{
		{"typed", `{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":"use the other file"}`, "use the other file"},
		{"typed, before origins were recorded", `{"type":"queued_command","commandMode":"prompt","prompt":"use the other file"}`, "use the other file"},
		{"as blocks", `{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":[{"type":"text","text":"like this"},{"type":"image","source":{}}]}`, "like this"},
		{"a slash command", `{"type":"queued_command","commandMode":"prompt","prompt":"/review the diff"}`, "/review the diff"},
		{"a slash command with tags", `{"type":"queued_command","commandMode":"prompt","prompt":"<command-message>review</command-message>\n<command-name>/review</command-name>\n<command-args>the diff</command-args>"}`, "/review the diff"},
		{"a background task", `{"type":"queued_command","commandMode":"task-notification","prompt":"<task-notification>done</task-notification>"}`, ""},
		{"a background task in the wrong mode", `{"type":"queued_command","commandMode":"prompt","prompt":"<task-notification>done</task-notification>"}`, ""},
		{"its origin", `{"type":"queued_command","commandMode":"prompt","origin":{"kind":"task-notification"},"prompt":"done"}`, ""},
		{"the client going on by itself", `{"type":"queued_command","commandMode":"prompt","origin":{"kind":"auto-continuation"},"prompt":"go on"}`, ""},
		{"the agent that started this one", `{"type":"queued_command","isMeta":true,"origin":{"kind":"coordinator"},"prompt":"stop"}`, ""},
		{"another agent", `{"type":"queued_command","isMeta":true,"origin":{"kind":"peer"},"prompt":"<agent-message>hi</agent-message>"}`, ""},
		{"an origin that does not exist yet", `{"type":"queued_command","commandMode":"prompt","origin":{"kind":"robot"},"prompt":"hello"}`, ""},
		{"an origin without a kind", `{"type":"queued_command","commandMode":"prompt","origin":{},"prompt":"hello"}`, ""},
		{"an origin of another form", `{"type":"queued_command","commandMode":"prompt","origin":"human","prompt":"hello"}`, ""},
		{"instructions of the client", `{"type":"queued_command","commandMode":"prompt","isMeta":true,"prompt":"hello"}`, ""},
		{"another attachment", `{"type":"file","commandMode":"prompt","prompt":"about \"queued_command\""}`, ""},
		{"no attachment", ``, ""},
	} {
		content, ok := MidTurnPrompt(json.RawMessage(c.attachment))
		if got := extractTextFromContent(content); ok != (c.want != "") || got != c.want {
			t.Errorf("%s: %q, %v, want %q", c.name, got, ok, c.want)
		}
	}
}

const typedMidTurn = `"attachment":{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":`

// A run in which the human types while two calls run side by side, takes the
// answer back, and asks again. The line of the message stands in place of %s.
func midTurnLines(attachment string) []string {
	return []string{
		`{"type":"user","uuid":"u1","parentUuid":null,"timestamp":"2026-01-01T10:00:00Z","message":{"content":"Fix it"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","timestamp":"2026-01-01T10:00:01Z","message":{"id":"r1","content":[{"type":"text","text":"Looking."}]}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"a1","timestamp":"2026-01-01T10:00:02Z","message":{"id":"r1","content":[{"type":"tool_use","id":"t1","name":"Read","input":{}}]}}`,
		`{"type":"assistant","uuid":"a3","parentUuid":"a2","timestamp":"2026-01-01T10:00:03Z","message":{"id":"r1","content":[{"type":"tool_use","id":"t2","name":"Read","input":{}}]}}`,
		`{"type":"user","uuid":"r1","parentUuid":"a2","timestamp":"2026-01-01T10:00:20Z","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"x"}]}}`,
		`{"type":"user","uuid":"r2","parentUuid":"a3","timestamp":"2026-01-01T10:00:21Z","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"y"}]}}`,
		`{"type":"attachment","uuid":"n1","parentUuid":"r2","timestamp":"2026-01-01T10:00:21Z","attachment":{"type":"task_reminder"}}`,
		`{"type":"attachment","uuid":"q1","parentUuid":"n1","timestamp":"2026-01-01T10:00:10Z",` + attachment + `}`,
		`{"type":"assistant","uuid":"a4","parentUuid":"q1","timestamp":"2026-01-01T10:00:30Z","message":{"id":"r2","content":[{"type":"tool_use","id":"t3","name":"Edit","input":{}}]}}`,
		`{"type":"user","uuid":"r3","parentUuid":"a4","timestamp":"2026-01-01T10:00:31Z","message":{"content":[{"type":"tool_result","tool_use_id":"t3","content":"z"}]}}`,
		`{"type":"user","uuid":"u2","parentUuid":"r2","timestamp":"2026-01-01T10:01:00Z","message":{"content":"Again"}}`,
		`{"type":"assistant","uuid":"a5","parentUuid":"u2","timestamp":"2026-01-01T10:01:01Z","message":{"id":"r3","content":[{"type":"text","text":"Done."}]}}`,
		`{"type":"attachment","uuid":"q1","parentUuid":"n1","timestamp":"2026-01-01T10:00:10Z",` + attachment + `}`,
	}
}

func parseLines(t *testing.T, lines []string) (full *Session, stats SessionStats, end time.Time, shape string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	full, err := ParseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _, end, stats, meta := quickParseSession(path)
	return full, stats, end, meta.Shape
}

func TestInterjection_StandsWhereTheAgentReadItAndMovesNothing(t *testing.T) {
	order := func(s *Session) (all, others []string) {
		for _, m := range FlattenSessionMessages(s) {
			all = append(all, m.UUID)
			if m.Kind != KindInterjection {
				others = append(others, m.UUID)
			}
		}
		return all, others
	}
	with, quick, end, shape := parseLines(t, midTurnLines(typedMidTurn+`"no,\nthe other one"}`))
	without, quickWithout, endWithout, shapeWithout := parseLines(t, midTurnLines(`"attachment":{"type":"something_new"}`))

	all, others := order(with)
	if _, before := order(without); strings.Join(others, " ") != strings.Join(before, " ") {
		t.Errorf("the other messages moved: %v, were %v", others, before)
	}
	// Once, though its record is there twice; after the calls it waited for
	// and in the turn that ran, not in the one that replaced it.
	line := strings.Join(all, " ")
	if strings.Count(line, "q1") != 1 || !strings.Contains(line, "r2 q1 ") || strings.Index(line, "q1") > strings.Index(line, "u2") {
		t.Errorf("order = %v", all)
	}
	for _, m := range FlattenSessionMessages(with) {
		if m.UUID == "q1" && (m.Kind != KindInterjection || m.Type != "user" || m.Said() != "no,\nthe other one" || m.ParentUUID != "r2" || m.RawJSON == "" || !m.Timestamp.Equal(time.Date(2026, 1, 1, 10, 0, 10, 0, time.UTC))) {
			t.Errorf("message = %+v", m)
		}
	}
	// The asks are the turns, the end is that of the work.
	if with.Stats != without.Stats || quick != quickWithout || with.Stats.UserPrompts != 2 || quick.UserPrompts != 2 {
		t.Errorf("counts changed: %+v, %+v", with.Stats, quick)
	}
	if !with.EndTime.Equal(without.EndTime) || !end.Equal(endWithout) || with.Summary != "Fix it" {
		t.Errorf("end %v, was %v; summary %q", with.EndTime, without.EndTime, with.Summary)
	}
	if shapeWithout != "u0339u0" || shape != "u033u9u0" {
		t.Errorf("shape = %q, without it %q", shape, shapeWithout)
	}
	ex := ComputeExchanges(FlattenSessionMessages(with))
	if len(ex) != 2 || len(ex[0].Interjections) != 1 || len(ex[1].Interjections) != 0 || ex[0].MessageCount != ComputeExchanges(FlattenSessionMessages(without))[0].MessageCount {
		t.Errorf("exchanges = %+v", ex)
	}
}

// A picture is something said; blanks are not. In a transcript of a
// subagent "the human" would be another agent.
func TestInterjection_NeedsSomethingSaidByTheHuman(t *testing.T) {
	found := func(line string) *Message {
		s, _, _, _ := parseLines(t, []string{`{"type":"user","uuid":"u1","timestamp":"2026-01-01T10:00:00Z","message":{"content":"Fix it"}}`, line})
		for _, m := range FlattenSessionMessages(s) {
			if m.Kind == KindInterjection {
				return m
			}
		}
		return nil
	}
	record := `{"type":"attachment","uuid":"q","parentUuid":"u1","timestamp":"2026-01-01T10:00:10Z",`
	if m := found(record + typedMidTurn + `[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}}`); m == nil || m.Content[0].ImageData == "" {
		t.Errorf("a picture: %+v", m)
	}
	if m := found(record + typedMidTurn + `"  \n "}}`); m != nil {
		t.Errorf("blanks: %+v", m)
	}
	if m := found(strings.Replace(record, `{`, `{"isSidechain":true,`, 1) + typedMidTurn + `"stop"}}`); m != nil {
		t.Errorf("a subagent's transcript: %+v", m)
	}
}
