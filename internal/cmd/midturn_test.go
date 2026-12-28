package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const midTurnSession = "feedc0de-0000-4000-8000-000000000003"

func midTurnStore(t *testing.T) {
	t.Helper()
	day := time.Now().Add(-time.Hour).UTC().Format("2006-01-02T15:")
	lines := `{"type":"user","uuid":"d0000001-1","sessionId":"` + midTurnSession + `","timestamp":"` + day + `00:00Z","cwd":"/work/app","message":{"content":"Tidy the parser"}}
{"type":"assistant","uuid":"d0000002-1","parentUuid":"d0000001-1","sessionId":"` + midTurnSession + `","timestamp":"` + day + `00:10Z","cwd":"/work/app","message":{"id":"r1","model":"claude-opus-5","content":[{"type":"text","text":"On it."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make test"}}]}}
{"type":"user","uuid":"d0000003-1","parentUuid":"d0000002-1","sessionId":"` + midTurnSession + `","timestamp":"` + day + `00:40Z","cwd":"/work/app","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"ok"}]}}
{"type":"attachment","uuid":"d0000004-1","parentUuid":"d0000003-1","sessionId":"` + midTurnSession + `","timestamp":"` + day + `00:20Z","cwd":"/work/app","attachment":{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":"<pasted_content id=\"9\">\nleave the lexer alone, API_KEY=sk-ant-api03-` + strings.Repeat("Zx9", 30) + `\n</pasted_content id=\"9\">"}}
{"type":"attachment","uuid":"d0000005-1","parentUuid":"d0000004-1","sessionId":"` + midTurnSession + `","timestamp":"` + day + `00:41Z","cwd":"/work/app","attachment":{"type":"queued_command","commandMode":"task-notification","origin":{"kind":"task-notification"},"prompt":"<task-notification>leave the lexer to the robot</task-notification>"}}
{"type":"assistant","uuid":"d0000006-1","parentUuid":"d0000005-1","sessionId":"` + midTurnSession + `","timestamp":"` + day + `00:50Z","cwd":"/work/app","message":{"id":"r2","model":"claude-opus-5","content":[{"type":"text","text":"Only the parser then."}]}}
`
	if err := os.WriteFile(filepath.Join(testStore(t), midTurnSession+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
}

// What the human typed while the agent worked is in every reading of the
// session, as their words, without credentials, and once.
func TestMidTurnIsEverywhere(t *testing.T) {
	midTurnStore(t)
	id := midTurnSession
	for _, args := range [][]string{
		{"trace", id, "--all"},
		{"trace", id, "--all", "--json"},
		{"trace", id, "--all", "--turn", "1"},
		{"trace", id, "--all", "--turn", "1.1", "--json"},
		{"trace", id, "--all", "--full"},
		{"log", "--all", "--since", sinceYesterday(), "--json", "--kind", "user_prompt"},
		{"insight", "--all", "--since", sinceYesterday(), "--json"},
		{"search", "--hits", "leave the lexer"},
		{"view", id, "--all"},
		{"view", id, "--all", "--brief"},
		{"view", id, "--all", "--flat"},
		{"export", id, "--all", "-f", "md", "-o", "-"},
		{"export", id, "--all", "-f", "html", "-o", "-"},
		{"export", id, "--all", "-f", "org", "-o", "-"},
		{"export", id, "--all", "-f", "exec", "-o", "-"},
		{"export", id, "--all", "-o", "-", "--shape", "human"},
		{"export", id, "--all", "-f", "md", "-o", "-", "--shape", "brief"},
		{"export", id, "--all", "-f", "md", "-o", "-", "--shape", "trace"},
		{"export", id, "--all", "-f", "md", "-o", "-", "--shape", "exchange"},
		{"export", id, "--all", "-f", "html", "-o", "-", "--shape", "exchange"},
	} {
		out, name := ccx(t, args...), "ccx "+strings.Join(args, " ")
		if n := strings.Count(out, "leave the lexer alone"); n == 0 || n > 1 && !strings.Contains(name, "html") { // a page has it in the outline too
			t.Errorf("%s: the words are there %d times:\n%.600s", name, n, out)
		}
		for _, bad := range []string{"pasted_content", "Zx9Zx9"} {
			if strings.Contains(out, bad) && args[0] != "view" {
				t.Errorf("%s: %q is in the output", name, bad)
			}
		}
		if strings.Contains(out, "robot") && args[0] != "search" {
			t.Errorf("%s: a notification is in the output", name)
		}
	}
	// The agent's answer to it comes after it.
	for _, args := range [][]string{{"view", id, "--all"}, {"view", id, "--all", "--brief"}, {"trace", id, "--all"}, {"export", id, "--all", "-f", "md", "-o", "-", "--shape", "brief"}} {
		out := ccx(t, args...)
		if i, j := strings.Index(out, "leave the lexer"), strings.Index(out, "Only the parser then."); i < 0 || j < i {
			t.Errorf("ccx %s: the words are not between the call and the answer:\n%s", strings.Join(args, " "), out)
		}
	}
}

// It is a prompt in what is counted by record, and no ask in what is
// counted by session.
func TestMidTurnCounts(t *testing.T) {
	midTurnStore(t)
	var log struct {
		Metrics struct {
			UserPrompts int `json:"user_prompts"`
		}
		Records []struct {
			Kind, Text string
			MidTurn    bool `json:"mid_turn"`
		}
	}
	if err := json.Unmarshal([]byte(ccx(t, "log", "--all", "--since", sinceYesterday(), "--json", "--kind", "user_prompt")), &log); err != nil {
		t.Fatal(err)
	}
	if len(log.Records) != 2 || log.Metrics.UserPrompts != 2 || log.Records[0].MidTurn || !log.Records[1].MidTurn {
		t.Errorf("log = %+v", log)
	}
	var insight struct {
		Sessions []struct {
			UserPrompts int `json:"user_prompts"`
			Prompts     []struct {
				Text    string
				MidTurn bool `json:"mid_turn"`
			}
		}
	}
	if err := json.Unmarshal([]byte(ccx(t, "insight", "--all", "--since", sinceYesterday(), "--json")), &insight); err != nil {
		t.Fatal(err)
	}
	if s := insight.Sessions; len(s) != 1 || s[0].UserPrompts != 2 || len(s[0].Prompts) != 2 || s[0].Prompts[0].MidTurn || !s[0].Prompts[1].MidTurn {
		t.Errorf("insight = %+v", insight)
	}
	var outline struct {
		Stats struct {
			TurnCount     int `json:"turn_count"`
			Interjections int
		}
		Turns []struct {
			Interjections []struct {
				Step, AfterCalls int
				Text             string
			}
		}
	}
	if err := json.Unmarshal([]byte(ccx(t, "trace", midTurnSession, "--all", "--json")), &outline); err != nil {
		t.Fatal(err)
	}
	if outline.Stats.TurnCount != 1 || outline.Stats.Interjections != 1 || len(outline.Turns[0].Interjections) != 1 || outline.Turns[0].Interjections[0].Step != 1 {
		t.Errorf("trace = %+v", outline)
	}
	var sessions []struct{ Messages int }
	if err := json.Unmarshal([]byte(ccx(t, "sessions", "--all", "--json")), &sessions); err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].Messages != 3 { // one ask, two answers
		t.Errorf("sessions = %+v", sessions)
	}
}
