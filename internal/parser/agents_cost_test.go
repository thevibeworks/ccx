package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeAgentSession(t *testing.T) (projects, main, agent string) {
	t.Helper()
	projects = t.TempDir()
	dir := filepath.Join(projects, "-work-app")
	agents := filepath.Join(dir, "sess-1", "subagents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	main, agent = filepath.Join(dir, "sess-1.jsonl"), filepath.Join(agents, "agent-a1.jsonl")
	put(t, main,
		`{"type":"user","uuid":"u1","timestamp":"2026-03-01T10:00:00Z","message":{"content":"do it"}}`,
		`{"type":"assistant","uuid":"a1","timestamp":"2026-03-01T10:00:01Z","message":{"id":"r1","model":"claude-opus-4-8","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1000,"output_tokens":100}}}`)
	put(t, agent,
		`{"type":"user","uuid":"s0","isSidechain":true,"agentId":"a1","timestamp":"2026-03-01T10:00:02Z","message":{"content":"the word \"usage\" in a brief is not usage"}}`,
		// One response, two records: the last one counts.
		`{"type":"assistant","uuid":"s1","isSidechain":true,"agentId":"a1","timestamp":"2026-03-01T10:00:03Z","message":{"id":"x1","model":"claude-opus-4-8","content":[{"type":"text","text":"a"}],"usage":{"input_tokens":500,"output_tokens":1}}}`,
		`{"type":"assistant","uuid":"s2","isSidechain":true,"agentId":"a1","timestamp":"2026-03-01T10:00:04Z","message":{"id":"x1","model":"claude-opus-4-8","content":[{"type":"text","text":"b"}],"usage":{"input_tokens":500,"output_tokens":900,"cache_read_input_tokens":7000}}}`,
		`{"type":"assistant","uuid":"s3","isSidechain":true,"agentId":"a1","timestamp":"2026-03-01T10:00:05Z","message":{"id":"x2","model":"nobody-knows-1","content":[{"type":"text","text":"c"}],"usage":{"input_tokens":30,"output_tokens":12}}}`)
	return projects, main, agent
}

func put(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func listed(t *testing.T, projects string) SessionStats {
	t.Helper()
	found, err := DiscoverProjects(projects)
	if err != nil || len(found) != 1 || len(found[0].Sessions) != 1 {
		t.Fatalf("discovered %+v, %v; want one session and no agent beside it", found, err)
	}
	return found[0].Sessions[0].Stats
}

// The list and the session's own page must name the same price.
func TestListCostIncludesSubagentsLikeTheFullParse(t *testing.T) {
	InitMetaCache("")
	projects, main, _ := writeAgentSession(t)
	full, err := ParseSession(main)
	if err != nil {
		t.Fatal(err)
	}
	quick := listed(t, projects)
	if quick.Agents != full.Stats.Agents {
		t.Errorf("quick parse: %+v\nfull parse:  %+v", quick.Agents, full.Stats.Agents)
	}
	want := AgentUsage{InputTokens: 530, OutputTokens: 912, CacheReadTokens: 7000, UnpricedTokens: 42, CostUSD: quick.Agents.CostUSD}
	if quick.Agents != want || quick.Agents.CostUSD <= 0 {
		t.Errorf("agents = %+v, want %+v with a cost", quick.Agents, want)
	}
	all := quick.AllIn()
	if all.CostUSD != quick.CostUSD+quick.Agents.CostUSD || all.CostStatus() != "partial" || quick.CostStatus() != "priced" {
		t.Errorf("all in = %+v (%s)", all, all.CostStatus())
	}
	if all.AllIn() != all {
		t.Error("folding twice must not count twice")
	}
}

// An agent goes on writing while the session that started it waits: the
// main transcript does not change, the cost does.
func TestSubagentGrowthIsSeenThoughTheMainFileIsUnchanged(t *testing.T) {
	InitMetaCache("")
	projects, main, agent := writeAgentSession(t)
	before := listed(t, projects)
	mtime, size, err := SourceStamp(main)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(agent, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(`{"type":"assistant","uuid":"s4","isSidechain":true,"agentId":"a1","timestamp":"2026-03-01T10:09:00Z","message":{"id":"x3","model":"claude-opus-4-8","content":[],"usage":{"input_tokens":10,"output_tokens":5000}}}` + "\n")
	if err != nil || f.Close() != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(agent, later, later); err != nil {
		t.Fatal(err)
	}
	if after := listed(t, projects); after.Agents.OutputTokens != before.Agents.OutputTokens+5000 || after.CostUSD != before.CostUSD {
		t.Errorf("before %+v, after %+v", before.Agents, after.Agents)
	}
	if m, s, _ := SourceStamp(main); s <= size || !m.After(mtime) {
		t.Error("the stamp caches use must change with the agent's transcript")
	}
	if _, _, err := SourceStamp(main + ".gone"); err == nil {
		t.Error("a missing transcript has no stamp")
	}
}
