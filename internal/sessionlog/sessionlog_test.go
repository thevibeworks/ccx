package sessionlog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/testpack"
)

func TestCollectSlicesRecordsInsideScopeAcrossLongRunningClaudeSession(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projectDir := filepath.Join(home, "projects", "-tmp-workspace")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(projectDir, "session-1.jsonl")
	writeLines(t, file,
		`{"type":"user","sessionId":"session-1","cwd":"/tmp/workspace","timestamp":"2026-05-20T23:00:00+08:00","message":{"role":"user","content":"start yesterday prep"}}`,
		`{"type":"assistant","sessionId":"session-1","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:00:00+08:00","message":{"role":"assistant","content":[{"type":"text","text":"worked on the actual target day"}]}}`,
		`{"type":"user","sessionId":"session-1","cwd":"/tmp/workspace","timestamp":"2026-05-22T01:00:00+08:00","message":{"role":"user","content":"after the window"}}`,
	)

	start := mustParseTime(t, "2026-05-21T00:00:00+08:00")
	end := mustParseTime(t, "2026-05-22T00:00:00+08:00")
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, Options{
		Start:     start,
		End:       end,
		ScopeName: "yesterday",
		TimeZone:  "+08:00",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(bundle.Sessions))
	}
	session := bundle.Sessions[0]
	if session.ID != "session-1" || session.Records != 1 {
		t.Fatalf("session slice = %+v", session)
	}
	if !session.Relation.StartedBeforeScope || !session.Relation.EndedAfterScope {
		t.Fatalf("expected long-running relation flags, got %+v", session.Relation)
	}
	if len(bundle.Records) != 1 {
		t.Fatalf("records = %d, want 1", len(bundle.Records))
	}
	record := bundle.Records[0]
	if record.Kind != "assistant_message" || record.Text != "worked on the actual target day" {
		t.Fatalf("record = %+v", record)
	}
}

func TestCollectNormalizesCodexRecordsAndWorkspaceFilter(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".codex")
	sessionDir := filepath.Join(home, "sessions", "2026", "05")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sessionDir, "rollout.jsonl")
	writeLines(t, file,
		`{"timestamp":"2026-05-21T00:01:00+08:00","type":"session_meta","payload":{"id":"codex-1","cwd":"/tmp/repo","timestamp":"2026-05-21T00:01:00+08:00"}}`,
		`{"timestamp":"2026-05-21T00:02:00+08:00","type":"event_msg","payload":{"type":"user_message","message":"what did I do yesterday?"}}`,
		`{"timestamp":"2026-05-21T00:03:00+08:00","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"call-1"}}`,
		`{"timestamp":"2026-05-21T00:04:00+08:00","type":"event_msg","payload":{"type":"exec_command_end","call_id":"call-1","command":["git","status"],"cwd":"/tmp/repo","status":"completed","stdout":"clean"}}`,
	)

	start := mustParseTime(t, "2026-05-21T00:00:00+08:00")
	end := mustParseTime(t, "2026-05-22T00:00:00+08:00")
	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{
		Start:         start,
		End:           end,
		WorkspacePath: "/tmp/repo",
		IncludeRaw:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Metrics.Sessions != 1 || bundle.Metrics.UserPrompts != 1 || bundle.Metrics.ToolCalls != 1 || bundle.Metrics.ToolResults != 1 {
		t.Fatalf("metrics = %+v", bundle.Metrics)
	}
	if len(bundle.Records) != 4 {
		t.Fatalf("records = %d, want 4", len(bundle.Records))
	}
	if bundle.Records[0].SessionID != "codex-1" || bundle.Records[0].Workspace != "/tmp/repo" {
		t.Fatalf("metadata not propagated: %+v", bundle.Records[0])
	}
	if len(bundle.Records[0].RawJSON) == 0 {
		t.Fatalf("raw json missing for --raw")
	}
}

func TestCollectBoundaryRelationUsesHalfOpenScope(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projectDir := filepath.Join(home, "projects", "-tmp-boundary")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(projectDir, "boundary.jsonl")
	writeLines(t, file,
		`{"type":"user","sessionId":"boundary","cwd":"/tmp/boundary","timestamp":"2026-05-21T00:00:00+08:00","message":{"role":"user","content":"at start"}}`,
	)

	start := mustParseTime(t, "2026-05-21T00:00:00+08:00")
	end := mustParseTime(t, "2026-05-22T00:00:00+08:00")
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, Options{Start: start, End: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Sessions) != 1 || len(bundle.Records) != 1 {
		t.Fatalf("bundle = %+v", bundle)
	}
	relation := bundle.Sessions[0].Relation
	if !relation.OverlapsScope || !relation.StartedInScope || !relation.EndedInScope {
		t.Fatalf("unexpected relation at scope start: %+v", relation)
	}
	if relation.EndedAfterScope {
		t.Fatalf("EndedAfterScope should be false at start boundary: %+v", relation)
	}
}

func TestCollectClassifiesCodexDeveloperMessageAsInstruction(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".codex")
	sessionDir := filepath.Join(home, "sessions", "2026", "05")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sessionDir, "developer.jsonl")
	writeLines(t, file,
		`{"timestamp":"2026-05-21T00:01:00+08:00","type":"session_meta","payload":{"id":"codex-dev","cwd":"/tmp/repo"}}`,
		`{"timestamp":"2026-05-21T00:02:00+08:00","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"developer instruction"}]}}`,
	)

	start := mustParseTime(t, "2026-05-21T00:00:00+08:00")
	end := mustParseTime(t, "2026-05-22T00:00:00+08:00")
	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{Start: start, End: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(bundle.Records))
	}
	if bundle.Records[1].Kind != "instruction" || bundle.Records[1].Role != "developer" {
		t.Fatalf("developer message classified incorrectly: %+v", bundle.Records[1])
	}
	if bundle.Metrics.AssistantMessages != 0 {
		t.Fatalf("developer message counted as assistant: %+v", bundle.Metrics)
	}
}

// Codex 0.147 rollouts carry the visible conversation as
// event_msg.item_completed UserMessage/AgentMessage TurnItems; the raw
// response_item messages are model I/O (with injected envelopes) and
// legacy user_message/agent_message events are duplicates in hybrid
// files. The log surface must apply the parser's one-source rule:
// item_completed rows become the prompts/replies with text, and the
// duplicates stay as records but stop counting (docs/design/0004).
func TestCollectCodex0147ItemCompletedIsTheConversation(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".codex")
	sessionDir := filepath.Join(home, "sessions", "2026", "08")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sessionDir, "rollout-0147.jsonl")
	writeLines(t, file,
		`{"timestamp":"2026-08-18T04:45:00Z","type":"session_meta","payload":{"id":"codex-0147","cwd":"/tmp/repo"}}`,
		`{"timestamp":"2026-08-18T04:45:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md instructions for /tmp/repo (injected envelope)"}]}}`,
		`{"timestamp":"2026-08-18T04:45:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"id":"item-u1","type":"UserMessage","content":[{"type":"text","text":"hello from 0.147"}]}}}`,
		`{"timestamp":"2026-08-18T04:45:03Z","type":"event_msg","payload":{"type":"user_message","message":"hello from 0.147"}}`,
		`{"timestamp":"2026-08-18T04:45:04Z","type":"event_msg","payload":{"type":"item_completed","item":{"id":"item-a1","type":"AgentMessage","content":[{"type":"Text","text":"Received."}]}}}`,
		`{"timestamp":"2026-08-18T04:45:05Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Received."}]}}`,
		`{"timestamp":"2026-08-18T04:45:06Z","type":"event_msg","payload":{"type":"item_completed","item":{"id":"item-c1","type":"CommandExecution","command":"ls"}}}`,
	)

	start := mustParseTime(t, "2026-08-18T00:00:00Z")
	end := mustParseTime(t, "2026-08-19T00:00:00Z")
	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{Start: start, End: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Records) != 7 {
		t.Fatalf("records = %d, want 7 (nothing dropped)", len(bundle.Records))
	}
	byLine := map[int]Record{}
	for _, r := range bundle.Records {
		byLine[r.Line] = r
	}
	if r := byLine[3]; r.Kind != "user_prompt" || r.Role != "user" || r.Text != "hello from 0.147" || r.UUID != "item-u1" {
		t.Fatalf("item_completed UserMessage: %+v", r)
	}
	if r := byLine[5]; r.Kind != "assistant_message" || r.Text != "Received." || r.UUID != "item-a1" {
		t.Fatalf("item_completed AgentMessage: %+v", r)
	}
	if r := byLine[2]; r.Kind != "model_input" {
		t.Fatalf("raw response_item user message must be model_input, got %+v", r)
	}
	if r := byLine[4]; r.Kind != "legacy_message" {
		t.Fatalf("legacy user_message event must be demoted in a hybrid file, got %+v", r)
	}
	if r := byLine[6]; r.Kind != "model_output" {
		t.Fatalf("raw response_item assistant message must be model_output, got %+v", r)
	}
	if r := byLine[7]; r.Kind != "item_completed" {
		t.Fatalf("non-message TurnItem keeps its own kind, got %+v", r)
	}
	if bundle.Metrics.UserPrompts != 1 || bundle.Metrics.AssistantMessages != 1 {
		t.Fatalf("metrics must count the conversation once: %+v", bundle.Metrics)
	}
	if bundle.Sessions[0].Preview != "hello from 0.147" {
		t.Fatalf("preview must come from the visible prompt, got %q", bundle.Sessions[0].Preview)
	}
}

// A legacy (pre-0.147) rollout has no item_completed messages, so its
// user_message / agent_message events remain the conversation.
func TestCollectCodexLegacyRolloutUnchanged(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".codex")
	sessionDir := filepath.Join(home, "sessions", "2026", "05")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(sessionDir, "legacy.jsonl"),
		`{"timestamp":"2026-05-21T00:01:00Z","type":"session_meta","payload":{"id":"codex-legacy","cwd":"/tmp/repo"}}`,
		`{"timestamp":"2026-05-21T00:02:00Z","type":"event_msg","payload":{"type":"user_message","message":"legacy prompt"}}`,
		`{"timestamp":"2026-05-21T00:03:00Z","type":"event_msg","payload":{"type":"agent_message","message":"legacy reply"}}`,
		`{"timestamp":"2026-05-21T00:04:00Z","type":"event_msg","payload":{"type":"turn_aborted","turn_id":"t1","reason":"interrupted"}}`,
	)
	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{Start: mustParseTime(t, "2026-05-21T00:00:00Z"), End: mustParseTime(t, "2026-05-22T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Metrics.UserPrompts != 1 || bundle.Metrics.AssistantMessages != 1 {
		t.Fatalf("legacy rollout must keep counting: %+v", bundle.Metrics)
	}
	last := bundle.Records[len(bundle.Records)-1]
	if last.Kind != "interrupt" || last.Role != "user" || last.TurnID != "t1" {
		t.Fatalf("turn_aborted must be an interrupt record: %+v", last)
	}
}

// user-role lines that no human typed — command markers, local command
// echoes, task notifications, injected meta (skill bodies), compaction
// carriers — must not be user_prompt in the log, exactly as in the
// parser; --kind user_prompt is "the humans in the loop".
func TestCollectClaudeUserRoleNoiseIsNotAPrompt(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projDir := filepath.Join(home, "projects", "-tmp-repo")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(projDir, "s1.jsonl"),
		`{"type":"user","uuid":"u1","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:00Z","message":{"role":"user","content":[{"type":"text","text":"real prompt"}]}}`,
		`{"type":"user","uuid":"u2","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:01Z","message":{"role":"user","content":"<command-name>/model</command-name><command-message>model</command-message>"}}`,
		`{"type":"user","uuid":"u3","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:02Z","message":{"role":"user","content":[{"type":"text","text":"<local-command-stdout>Set model</local-command-stdout>"}]}}`,
		`{"type":"user","uuid":"u4","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:03Z","message":{"role":"user","content":[{"type":"text","text":"<task-notification>done</task-notification>"}]}}`,
		`{"type":"user","uuid":"u5","sessionId":"s1","cwd":"/tmp/repo","isMeta":true,"timestamp":"2026-08-18T10:00:04Z","message":{"role":"user","content":[{"type":"text","text":"Base directory for this skill: /x"}]}}`,
		`{"type":"user","uuid":"u6","sessionId":"s1","cwd":"/tmp/repo","isCompactSummary":true,"timestamp":"2026-08-18T10:00:05Z","message":{"role":"user","content":[{"type":"text","text":"summary of earlier context"}]}}`,
		`{"type":"user","uuid":"u7","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:06Z","message":{"role":"user","content":[{"type":"tool_result","content":"ok"}]}}`,
		`{"type":"user","uuid":"u8","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:07Z","message":{"role":"user","content":[{"type":"text","text":"[Request interrupted by user]"}]}}`,
		`{"type":"user","uuid":"u9","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:08Z","message":{"role":"user","content":[{"type":"tool_result","content":"The user doesn't want to proceed with this tool use. The tool use was rejected.","is_error":true}]}}`,
	)
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, Options{Start: mustParseTime(t, "2026-08-18T00:00:00Z"), End: mustParseTime(t, "2026-08-19T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"u1": "user_prompt", "u2": "command", "u3": "command_output", "u4": "notification", "u5": "meta", "u6": "compact_summary", "u7": "tool_result", "u8": "interrupt", "u9": "tool_denied"}
	for _, r := range bundle.Records {
		if want[r.UUID] != r.Kind {
			t.Errorf("%s: kind %q, want %q", r.UUID, r.Kind, want[r.UUID])
		}
	}
	if bundle.Metrics.UserPrompts != 1 {
		t.Fatalf("user prompts: %+v", bundle.Metrics)
	}

	// --kind and --match narrow the records list, keep scope-wide
	// metrics, and report the matched count; Match sees the raw line.
	bundle, err = Collect([]Source{{Provider: "claude-code", Home: home}}, Options{
		Start: mustParseTime(t, "2026-08-18T00:00:00Z"), End: mustParseTime(t, "2026-08-19T00:00:00Z"),
		Kinds: []string{"user_prompt", "meta"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Records) != 2 || bundle.Metrics.Records != 9 || bundle.Metrics.RecordsMatched != 2 || bundle.Metrics.RecordsReturned != 2 {
		t.Fatalf("kind filter: %d records, metrics %+v", len(bundle.Records), bundle.Metrics)
	}
	bundle, err = Collect([]Source{{Provider: "claude-code", Home: home}}, Options{
		Start: mustParseTime(t, "2026-08-18T00:00:00Z"), End: mustParseTime(t, "2026-08-19T00:00:00Z"),
		Match: func(line string) bool { return strings.Contains(line, "isMeta") },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Records) != 1 || bundle.Records[0].UUID != "u5" {
		t.Fatalf("match filter on raw line: %+v", bundle.Records)
	}
}

// A subagent's brief is user-role text the parent agent wrote. Inline
// (isSidechain, older Claude Code) or in a subagents/ file (newer), it
// is an agent_prompt, never a user_prompt — including when the parent
// transcript is gone and only the subagent file survives.
func TestCollectSubagentBriefIsNotAHumanPrompt(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projDir := filepath.Join(home, "projects", "-tmp-repo")
	orphanDir := filepath.Join(projDir, "gone-parent", "subagents")
	if err := os.MkdirAll(orphanDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(projDir, "s1.jsonl"),
		`{"type":"user","uuid":"h1","sessionId":"s1","cwd":"/tmp/repo","timestamp":"2026-08-18T10:00:00Z","message":{"role":"user","content":"the human asks"}}`,
		`{"type":"user","uuid":"a1","sessionId":"s1","cwd":"/tmp/repo","isSidechain":true,"timestamp":"2026-08-18T10:00:01Z","message":{"role":"user","content":"Search the repo for X and report"}}`,
		`{"type":"assistant","uuid":"a2","sessionId":"s1","cwd":"/tmp/repo","isSidechain":true,"timestamp":"2026-08-18T10:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"found it"}]}}`,
	)
	writeLines(t, filepath.Join(orphanDir, "agent-abc123.jsonl"),
		`{"type":"user","uuid":"o1","sessionId":"gone-parent","cwd":"/tmp/repo","timestamp":"2026-08-18T11:00:00Z","message":{"role":"user","content":"Warmup"}}`,
	)
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, Options{Start: mustParseTime(t, "2026-08-18T00:00:00Z"), End: mustParseTime(t, "2026-08-19T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"h1": "user_prompt", "a1": "agent_prompt", "a2": "assistant_message", "o1": "agent_prompt"}
	for _, r := range bundle.Records {
		if want[r.UUID] != r.Kind {
			t.Errorf("%s: kind %q, want %q", r.UUID, r.Kind, want[r.UUID])
		}
	}
	if len(bundle.Records) != 4 || bundle.Metrics.UserPrompts != 1 {
		t.Fatalf("records %d, user prompts %d, want 4 and 1", len(bundle.Records), bundle.Metrics.UserPrompts)
	}
	for _, day := range bundle.Days {
		if day.UserPrompts != 1 {
			t.Fatalf("day rollup counts agent briefs as prompts: %+v", day)
		}
	}
}

func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	content := ""
	for _, line := range lines {
		content += line + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func mustParseTime(t *testing.T, raw string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestAggregateRecordsBucketsByDayProviderWorkspace(t *testing.T) {
	loc := time.FixedZone("+08:00", 8*3600)
	records := []Record{
		// 2026-01-01 23:30 UTC = 2026-01-02 07:30 +08 — must land on Jan 2 in scope TZ.
		{Timestamp: mustParseTime(t, "2026-01-01T23:30:00Z"), Provider: "claude-code", SessionID: "s1", Workspace: "/w/a", Kind: "user_prompt"},
		{Timestamp: mustParseTime(t, "2026-01-02T01:00:00Z"), Provider: "claude-code", SessionID: "s1", Workspace: "/w/a", Kind: "tool_call"},
		{Timestamp: mustParseTime(t, "2026-01-02T02:00:00Z"), Provider: "codex", SessionID: "s2", Workspace: "/w/b", Kind: "assistant_message", IsSidechain: true},
		{Timestamp: mustParseTime(t, "2026-01-03T02:00:00Z"), Provider: "codex", SessionID: "s3", Project: "proj-c", Kind: "user_prompt"},
	}

	days, providers, workspaces := aggregateRecords(records, loc)

	if len(days) != 2 || days[0].Key != "2026-01-02" || days[1].Key != "2026-01-03" {
		t.Fatalf("days: %+v", days)
	}
	if days[0].Records != 3 || days[0].Sessions != 2 || days[0].UserPrompts != 1 || days[0].ToolCalls != 1 || days[0].Sidechains != 1 {
		t.Fatalf("day[0]: %+v", days[0])
	}

	if len(providers) != 2 || providers[0].Key != "claude-code" || providers[0].Records != 2 {
		t.Fatalf("providers: %+v", providers)
	}
	if providers[1].Key != "codex" || providers[1].Sessions != 2 {
		t.Fatalf("providers[1]: %+v", providers[1])
	}

	if len(workspaces) != 3 {
		t.Fatalf("workspaces: %+v", workspaces)
	}
	if workspaces[0].Key != "/w/a" || workspaces[0].Records != 2 {
		t.Fatalf("workspaces[0]: %+v", workspaces[0])
	}
	// Project name is the fallback key when workspace is absent.
	found := false
	for _, w := range workspaces {
		if w.Key == "proj-c" && w.Records == 1 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing project-fallback workspace: %+v", workspaces)
	}
}

func TestToolCallRecordsCarryToolPathAndCommandPreview(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projectDir := filepath.Join(home, "projects", "-tmp-workspace")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(projectDir, "s.jsonl"),
		`{"type":"assistant","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:00:00+08:00","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test ./... && git commit -m digest"}}]}}`,
		`{"type":"assistant","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:01:00+08:00","message":{"role":"assistant","content":[{"type":"text","text":"editing"},{"type":"tool_use","name":"Edit","input":{"file_path":"/tmp/workspace/a.go","old_string":"x","new_string":"y"}},{"type":"tool_use","name":"Read","input":{"file_path":"/tmp/workspace/b.go"}}]}}`,
	)
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, Options{
		Start: mustParseTime(t, "2026-05-21T00:00:00+08:00"), End: mustParseTime(t, "2026-05-22T00:00:00+08:00"), TimeZone: "+08:00",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Records) != 2 {
		t.Fatalf("records = %d", len(bundle.Records))
	}
	bash := bundle.Records[0]
	if bash.Kind != "tool_call" || bash.Tool != "Bash" || bash.Path != "" || bash.Text != "Bash: go test ./... && git commit -m digest" {
		t.Fatalf("bash record = %+v (text used to be just the tool name)", bash)
	}
	edit := bundle.Records[1]
	if edit.Tool != "Edit" || edit.Path != "/tmp/workspace/a.go" || edit.Text != "Edit: /tmp/workspace/a.go | Read: /tmp/workspace/b.go" {
		t.Fatalf("edit record = %+v", edit)
	}
}

func TestCodexToolCallRecordsDecodeArguments(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".codex")
	sessionDir := filepath.Join(home, "sessions", "2026", "05")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(sessionDir, "rollout.jsonl"),
		`{"timestamp":"2026-05-21T00:01:00+08:00","type":"session_meta","payload":{"id":"codex-1","cwd":"/tmp/repo","timestamp":"2026-05-21T00:01:00+08:00"}}`,
		`{"timestamp":"2026-05-21T00:03:00+08:00","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c1","arguments":"{\"cmd\":\"git status\",\"workdir\":\"/tmp/repo\"}"}}`,
		`{"timestamp":"2026-05-21T00:04:00+08:00","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"c2","input":"*** Begin Patch\n*** Update File: a.go"}}`,
	)
	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{
		Start: mustParseTime(t, "2026-05-21T00:00:00+08:00"), End: mustParseTime(t, "2026-05-22T00:00:00+08:00"), TimeZone: "+08:00", Kinds: []string{"tool_call"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Records) != 2 {
		t.Fatalf("tool_call records = %d", len(bundle.Records))
	}
	if r := bundle.Records[0]; r.Tool != "exec_command" || r.Path != "/tmp/repo" || r.Text != "exec_command: git status" {
		t.Fatalf("exec record = %+v", r)
	}
	if r := bundle.Records[1]; r.Tool != "apply_patch" || !strings.HasPrefix(r.Text, "apply_patch: *** Begin Patch") {
		t.Fatalf("patch record = %+v", r)
	}
}

func TestCollectTruncatedIsMeasuredAgainstMatchedNotTotal(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projectDir := filepath.Join(home, "projects", "-tmp-workspace")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(projectDir, "s.jsonl"),
		`{"type":"user","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:00:00+08:00","message":{"role":"user","content":"find the semantica clone"}}`,
		`{"type":"assistant","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:01:00+08:00","message":{"role":"assistant","content":[{"type":"text","text":"looking"}]}}`,
		`{"type":"assistant","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:02:00+08:00","message":{"role":"assistant","content":[{"type":"text","text":"still looking"}]}}`,
	)
	opts := Options{
		Start: mustParseTime(t, "2026-05-21T00:00:00+08:00"), End: mustParseTime(t, "2026-05-22T00:00:00+08:00"), TimeZone: "+08:00",
		Match: func(line string) bool { return strings.Contains(line, "semantica") },
	}
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	m := bundle.Metrics
	if m.Records != 3 || m.RecordsMatched != 1 || m.RecordsReturned != 1 {
		t.Fatalf("metrics = %+v", m)
	}
	if m.Truncated {
		t.Fatalf("one match returned in full must not report truncated: %+v", m)
	}
	opts.Kinds = []string{"assistant_message"}
	opts.Match = nil
	opts.Limit = 1
	bundle, err = Collect([]Source{{Provider: "claude-code", Home: home}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if m := bundle.Metrics; !m.Truncated || m.RecordsMatched != 2 || m.RecordsReturned != 1 {
		t.Fatalf("limit below matched must report truncated: %+v", m)
	}
}

func TestCollectContextKeepsNeighborsFromTheSameTranscript(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, ".claude")
	projectDir := filepath.Join(home, "projects", "-tmp-workspace")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(projectDir, "s.jsonl"),
		`{"type":"user","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:00:00+08:00","message":{"role":"user","content":"fix the build"}}`,
		`{"type":"assistant","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:01:00+08:00","message":{"role":"assistant","content":[{"type":"text","text":"rewriting the Makefile"}]}}`,
		`{"type":"assistant","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:02:00+08:00","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"rm -rf build"}}]}}`,
		`{"type":"user","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:03:00+08:00","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"The user doesn't want to proceed with this tool use. The tool use was rejected"}]}}`,
		`{"type":"user","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:04:00+08:00","message":{"role":"user","content":"no, only the target"}}`,
		`{"type":"user","sessionId":"s","cwd":"/tmp/workspace","timestamp":"2026-05-21T09:05:00+08:00","message":{"role":"user","content":"and run make"}}`,
	)
	opts := Options{
		Start: mustParseTime(t, "2026-05-21T00:00:00+08:00"), End: mustParseTime(t, "2026-05-22T00:00:00+08:00"), TimeZone: "+08:00",
		Kinds: []string{"tool_denied"}, Context: 1,
	}
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range bundle.Records {
		got = append(got, fmt.Sprintf("%s:%v", r.Kind, r.Context))
	}
	if want := "tool_call:true tool_denied:false user_prompt:true"; strings.Join(got, " ") != want {
		t.Fatalf("records = %v, want %s", got, want)
	}
	if m := bundle.Metrics; m.RecordsMatched != 1 || m.RecordsReturned != 3 || m.Truncated {
		t.Fatalf("context neighbors must not count as matches: %+v", m)
	}
	if len(bundle.Providers) != 1 || bundle.Providers[0].Records != 1 {
		t.Fatalf("aggregates must count matches only: %+v", bundle.Providers)
	}

	// Adjacent matches share one window; nothing is emitted twice and
	// a match is never demoted to a neighbor.
	opts.Kinds = []string{"user_prompt"}
	opts.Context = 2
	bundle, err = Collect([]Source{{Provider: "claude-code", Home: home}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, r := range bundle.Records {
		got = append(got, fmt.Sprintf("%d:%v", r.Line, r.Context))
	}
	if want := "1:false 2:true 3:true 4:true 5:false 6:false"; strings.Join(got, " ") != want {
		t.Fatalf("records = %v, want %s", got, want)
	}
}

// A code-mode script is not one tool call named exec: the log lists the
// calls it made, from the harness's records, on the script's line.
func TestCollectCodexScriptsListTheCallsTheyMade(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".codex")
	dir := filepath.Join(home, "sessions", "2026", "12")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	writeLines(t, filepath.Join(dir, "rollout-script.jsonl"),
		`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"cx","cwd":"/w"}}`,
		`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c1","name":"exec","input":"await eval(load('all'))()"}}`,
		`{"timestamp":"2026-12-01T10:00:02Z","type":"event_msg","payload":{"type":"item_completed","item":{"id":"exec-1","type":"FileChange","status":"completed","changes":{"/w/a.go":{"type":"add","content":"x"},"/w/b.go":{"type":"delete","content":"y"}}}}}`,
		`{"timestamp":"2026-12-01T10:00:03Z","type":"event_msg","payload":{"type":"item_completed","started_at_ms":1796119202000,"item":{"id":"exec-2","type":"CommandExecution","command":["/bin/zsh","-lc","git commit -m x"],"cwd":"file:///w","exit_code":0,"status":"completed"}}}`,
		`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c1","output":"Script completed\nWall time 1 seconds\nOutput:\n"}}`,
		`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"custom_tool_call","call_id":"c2","name":"exec","input":"await eval(load('gone'))()"}}`,
	)
	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{Start: mustParseTime(t, "2026-12-01T00:00:00Z"), End: mustParseTime(t, "2026-12-02T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	var calls []Record
	for _, r := range bundle.Records {
		if r.Kind == "tool_call" {
			calls = append(calls, r)
		}
	}
	if len(calls) != 3 || bundle.Metrics.ToolCalls != 3 {
		t.Fatalf("tool calls = %d (metrics %d), want 3: %+v", len(calls), bundle.Metrics.ToolCalls, calls)
	}
	if c := calls[0]; c.Line != 2 || c.Tool != "apply_patch" || c.Path != "/w/a.go" || len(c.Paths) != 2 {
		t.Errorf("patch = %+v", c)
	}
	if c := calls[1]; c.Line != 2 || c.Tool != "exec_command" || c.Text != "exec_command: git commit -m x" {
		t.Errorf("command = %+v", c)
	}
	if c := calls[2]; c.Tool != "exec" || !c.Unread {
		t.Errorf("a script nobody can read must say so: %+v", c)
	}
}

// A file last written long before the window is not read; one written since
// is, whatever its records say, and the order of files is kept.
func TestCollectSkipsFilesLastWrittenBeforeTheWindow(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "projects", "-work-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	write := func(name string, written time.Time) {
		path := filepath.Join(dir, name+".jsonl")
		line := `{"type":"user","uuid":"` + name + `","sessionId":"` + name + `","timestamp":"2026-05-02T09:00:00Z","message":{"content":"said in ` + name + `"}}` + "\n"
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, written, written); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 20 {
		write(fmt.Sprintf("s%02d", i), start.Add(time.Duration(i)*time.Hour))
	}
	write("slack", start.Add(-23*time.Hour))
	write("old", start.Add(-25*time.Hour))
	bundle, err := Collect([]Source{{Provider: "claude-code", Home: home}}, Options{Start: start, End: start.Add(24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range bundle.Records {
		got = append(got, r.SessionID)
	}
	if len(got) != 21 || got[0] != "s00" || got[19] != "s19" || got[20] != "slack" {
		t.Errorf("records of %v", got)
	}
}

func TestCollectReadsPackedRolloutsOnceAndNamesDamagedOnes(t *testing.T) {
	home := t.TempDir()
	path := func(dir, name string) string { return filepath.Join(home, dir, "2026", "05", name+".jsonl") }
	text := func(id string) string {
		return `{"timestamp":"2026-05-21T10:00:00Z","type":"session_meta","payload":{"id":"` + id + `","cwd":"/w"}}
{"timestamp":"2026-05-21T10:01:00Z","type":"event_msg","payload":{"type":"user_message","message":"ask ` + id + `"}}
`
	}
	testpack.Write(t, path("sessions", "packed")+".zst", text("packed"))
	testpack.Write(t, path("sessions", "both")+".zst", text("both"))
	testpack.WriteBytes(t, path("archived_sessions", "both"), []byte(text("both")))
	cut := testpack.Pack(t, text("cut"))
	testpack.WriteBytes(t, path("sessions", "cut")+".zst", cut[:len(cut)-9])

	bundle, err := Collect([]Source{{Provider: "codex", Home: home}}, Options{Start: mustParseTime(t, "2026-05-21T00:00:00Z"), End: mustParseTime(t, "2026-05-22T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Metrics.Sessions != 2 || bundle.Metrics.UserPrompts != 2 {
		t.Errorf("metrics = %+v, want 2 sessions with a prompt each", bundle.Metrics)
	}
	if len(bundle.Warnings) != 1 || !strings.Contains(bundle.Warnings[0], "cut.jsonl.zst") {
		t.Errorf("warnings = %v, want the damaged file by name", bundle.Warnings)
	}
}
