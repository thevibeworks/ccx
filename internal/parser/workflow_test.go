package parser

import (
	"os"
	"path/filepath"
	"testing"
)

// The agents a workflow started lie one directory deeper than the ones the
// session started itself. The list and the full parse count both.
func TestWorkflowAgentsBelongToTheSession(t *testing.T) {
	InitMetaCache(filepath.Join(t.TempDir(), "meta"))
	t.Cleanup(func() { InitMetaCache("") })
	root := t.TempDir()
	dir := filepath.Join(root, "-work-app")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	agent := func(id string) string {
		return `{"type":"user","uuid":"` + id + `u","isSidechain":true,"agentId":"` + id + `","timestamp":"2026-03-01T10:00:01Z","message":{"content":"look"}}
{"type":"assistant","uuid":"` + id + `a","isSidechain":true,"agentId":"` + id + `","timestamp":"2026-03-01T10:00:02Z","message":{"id":"` + id + `r","model":"claude-opus-5-6","content":[{"type":"text","text":"seen"}],"usage":{"input_tokens":1000000,"output_tokens":0}}}
`
	}
	main := filepath.Join(dir, "s1.jsonl")
	write(main, `{"type":"user","uuid":"u1","timestamp":"2026-03-01T10:00:00Z","message":{"content":"run the workflow"}}
{"type":"assistant","uuid":"a1","parentUuid":"u1","timestamp":"2026-03-01T10:00:03Z","message":{"id":"r1","model":"claude-opus-5-6","content":[{"type":"text","text":"done"}]}}
`)
	write(filepath.Join(dir, "s1", "subagents", "agent-one.jsonl"), agent("one"))
	write(filepath.Join(dir, "s1", "subagents", "workflows", "wf_1", "agent-two.jsonl"), agent("two"))

	if got := len(SubagentFiles(main)); got != 2 {
		t.Fatalf("%d agent files, want 2", got)
	}
	projects, err := DiscoverProjects(root) // the way the lists read a store: it fills the cache first
	if err != nil || len(projects) != 1 || len(projects[0].Sessions) != 1 {
		t.Fatalf("%d projects, %v", len(projects), err)
	}
	if got := projects[0].Sessions[0].Stats.Agents.CostUSD; got != 8 { // two million tokens at $4
		t.Errorf("the list says the agents cost $%v, want $8", got)
	}
}
