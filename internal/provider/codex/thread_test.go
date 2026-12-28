package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
)

func TestChooseSummary_AsTheHumanSawIt(t *testing.T) {
	long := "Keep pushing \\`next\\` forward on [https://x.example](https://x.example) today.\\\n\\\nRead C:\\dir first"
	for _, c := range []struct{ name, prompt, want string }{
		{"", long, "Keep pushing `next` forward on https://x.example today.\n\nRead C:\\dir first"},
		{"Keep pushing `next` forward on https…", long, "Keep pushing `next` forward on https://x.example today.\n\nRead C:\\dir first"},
		{"Next steps", long, "Next steps"},
		{"Another thing…", long, "Another thing…"},
		{"", " ", "(no summary)"},
	} {
		if got := chooseSummary(c.name, c.prompt); got != c.want {
			t.Errorf("chooseSummary(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// writeThread writes a thread and returns it from both parsers.
func writeThread(t *testing.T, source string, lines ...string) [2]*parser.Session {
	t.Helper()
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "28")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const id = "01a2b8ae-0000-7000-8000-000000000001"
	text := `{"timestamp":"2026-12-28T10:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w","source":` + source + `}}` + "\n" +
		`{"timestamp":"2026-12-28T10:00:01Z","type":"turn_context","payload":{"cwd":"/w","model":"gpt-6.3-astra"}}` + "\n"
	for i, line := range lines {
		text += fmt.Sprintf(`{"timestamp":"2026-12-28T10:01:%02dZ",%s}`, i, line) + "\n"
	}
	file := filepath.Join(dir, "rollout-2026-12-28T10-00-00-"+id+".jsonl")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	b := New(home)
	projects, err := b.DiscoverProjects()
	if err != nil || len(projects) != 1 || len(projects[0].Sessions) != 1 {
		t.Fatalf("projects = %v, %v", projects, err)
	}
	full, err := b.ParseSession(file)
	if err != nil {
		t.Fatal(err)
	}
	return [2]*parser.Session{projects[0].Sessions[0], full}
}

func TestThread_WhereItStands(t *testing.T) {
	const (
		started = `"type":"event_msg","payload":{"type":"task_started"}`
		ended   = `"type":"event_msg","payload":{"type":"task_complete"}`
		stopped = `"type":"event_msg","payload":{"type":"turn_aborted"}`
		prompt  = `"type":"event_msg","payload":{"type":"user_message","message":"go"}`
		build   = `"type":"response_item","payload":{"type":"function_call","call_id":"c1","name":"exec_command","arguments":"{}"}`
		built   = `"type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"ok"}`
		ask     = `"type":"response_item","payload":{"type":"function_call","call_id":"c2","name":"request_user_input","arguments":"{}"}`
	)
	for _, c := range []struct {
		name  string
		lines []string
		state parser.State
		doing string
	}{
		{"running a command", []string{started, prompt, build}, parser.StateWorking, "Bash"},
		{"between two calls", []string{started, prompt, build, built}, parser.StateWorking, ""},
		{"asking", []string{started, prompt, build, built, ask}, parser.StateAsking, "request_user_input"},
		{"finished", []string{started, prompt, build, built, ended}, parser.StateDone, ""},
		{"stopped in a call", []string{started, prompt, build, stopped}, parser.StateDone, ""},
		{"a rollout without turn events", []string{prompt}, parser.StateUnknown, ""},
	} {
		for i, s := range writeThread(t, `"cli"`, c.lines...) {
			if s.State != c.state || s.Doing != c.doing {
				t.Errorf("%s, parser %d: %q %q, want %q %q", c.name, i, s.State, s.Doing, c.state, c.doing)
			}
		}
	}
}

// Fast mode, "priority" in the record, costs twice as much.
func TestThread_FastRequestsCostWhatTheyCost(t *testing.T) {
	tier := func(name string) string {
		return `"type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"` + name + `"}}`
	}
	count := func(total int) string {
		return fmt.Sprintf(`"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":%d,"output_tokens":0},"last_token_usage":{"input_tokens":100000}}}`, total)
	}
	const said = `"type":"event_msg","payload":{"type":"agent_message","message":"done"}`
	// 100k input tokens of gpt-6.3-astra are $0.80, and $1.60 when fast.
	for i, s := range writeThread(t, `"cli"`, tier("default"), said, count(100_000), tier("priority"), said, count(200_000), tier("default"), said, count(300_000)) {
		if got := fmt.Sprintf("%.2f", s.Stats.CostUSD); got != "3.20" || s.Stats.UnpricedTokens != 0 {
			t.Errorf("parser %d: $%s, %d unpriced; want 0.80 + 1.60 + 0.80", i, got, s.Stats.UnpricedTokens)
		}
	}
	// A speed without a price is not the standard price.
	for i, s := range writeThread(t, `"cli"`, tier("flex"), said, count(100_000)) {
		if s.Stats.CostUSD != 0 || s.Stats.UnpricedTokens != 100_000 {
			t.Errorf("parser %d: $%.2f, %d unpriced; want the cost unknown", i, s.Stats.CostUSD, s.Stats.UnpricedTokens)
		}
	}
}

func TestThread_AHelperHasItsNameAndItsParent(t *testing.T) {
	spawn := `{"subagent":{"thread_spawn":{"parent_thread_id":"01a2b8ef-0000","depth":1,"agent_path":"/root/jump_reader","agent_nickname":"Averroes"}}}`
	for i, s := range writeThread(t, spawn, `"type":"event_msg","payload":{"type":"agent_message","message":"done"}`) {
		if s.Label() != "jump_reader" || s.ParentID != "01a2b8ef-0000" {
			t.Errorf("parser %d: %q of %q", i, s.Label(), s.ParentID)
		}
	}
	for i, s := range writeThread(t, strings.Replace(spawn, "/root/jump_reader", "/root", 1)) {
		if s.Label() != "Averroes" {
			t.Errorf("parser %d: a helper without a path = %q, want its nickname", i, s.Label())
		}
	}
}
