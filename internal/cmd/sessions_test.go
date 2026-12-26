package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
)

func TestPrintSessionsTableKeepsEachSessionOnOneLine(t *testing.T) {
	sessions := []*parser.Session{
		{
			ID:        "019e48cb-long-id",
			Provider:  "codex",
			Summary:   "initiatives & request: ```\n\n› we've built and released our ccx project\n```",
			StartTime: time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC),
		},
		{
			ID:        "019e48dc-long-id",
			Provider:  "codex",
			Summary:   "   Second review pass for the scoped-session refac...\n  with details",
			StartTime: time.Date(2026, 5, 21, 10, 1, 0, 0, time.UTC),
		},
	}

	out := captureStdout(t, func() {
		if err := printSessionsTable(sessions, false, catalog.SortTime); err != nil {
			t.Fatalf("printSessionsTable() error: %v", err)
		}
	})

	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("line count = %d, want header + 2 sessions; output:\n%s", len(lines), out)
	}
	if strings.Contains(out, "\n\n") {
		t.Fatalf("table contains blank line from raw summary: %q", out)
	}
	if !strings.Contains(lines[1], "initiatives & request: ``` › we've built") {
		t.Fatalf("first row summary not normalized: %q", lines[1])
	}
	if !strings.Contains(lines[2], "Second review pass for the scoped-session") {
		t.Fatalf("second row summary not normalized: %q", lines[2])
	}
}

func TestPrintSessionsJSONIncludesWorkspaceEndAndMetrics(t *testing.T) {
	start := time.Date(2026, 5, 21, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	sessions := []*parser.Session{
		{
			ID:          "session-1",
			Provider:    "codex",
			ProjectName: "repo",
			CWD:         "/tmp/repo",
			FilePath:    "/tmp/session.jsonl",
			Summary:     "worked on scoped sessions",
			StartTime:   start,
			EndTime:     end,
			Model:       "gpt-5.4",
			Stats: parser.SessionStats{
				MessageCount:      12,
				ToolCalls:         7,
				AgentSidechains:   2,
				InputTokens:       100,
				OutputTokens:      50,
				CacheReadTokens:   25,
				CacheCreateTokens: 5,
				CostUSD:           0.12,
			},
		},
	}

	out := captureStdout(t, func() {
		if err := printSessionsJSON(sessions, nil); err != nil {
			t.Fatalf("printSessionsJSON() error: %v", err)
		}
	})

	var items []sessionJSON
	if err := json.Unmarshal([]byte(out), &items); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(items) != 1 {
		t.Fatalf("len = %d, want 1", len(items))
	}
	item := items[0]
	if item.Workspace != "/tmp/repo" || item.EndTime == "" || item.FilePath == "" {
		t.Fatalf("missing rich session fields: %+v", item)
	}
	if item.Tokens == nil || *item.Tokens != 180 || item.Messages != 12 || item.ToolCalls == nil || *item.ToolCalls != 7 || item.Sidechains != 2 {
		t.Fatalf("metrics = %+v", item)
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = old })

	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// The list goes by last activity and printed the start, so it looked
// unsorted. Whatever it is sorted by is on the screen.
func TestSessionsTableShowsWhatItSortsBy(t *testing.T) {
	now := time.Now()
	sessions := []*parser.Session{
		{ID: "a", Provider: "codex", Summary: "first", StartTime: now.Add(-50 * time.Hour), EndTime: now.Add(-5 * time.Minute),
			Stats: parser.SessionStats{MessageCount: 4, UserPrompts: 2, InputTokens: 100, OutputTokens: 20, CostUSD: 1.5}},
		{ID: "b", Provider: "grok", Summary: "second", StartTime: now.Add(-3 * time.Hour), EndTime: now.Add(-3 * time.Hour),
			Stats: parser.SessionStats{MessageCount: 3, Uncounted: true}},
	}
	for sort, want := range map[catalog.SessionSort][2]string{
		catalog.SortTime:     {"ACTIVE", "5m ago"},
		catalog.SortMessages: {"MESSAGES", "4"},
		catalog.SortPrompts:  {"PROMPTS", "2"},
		catalog.SortTokens:   {"TOKENS", "120"},
		catalog.SortCost:     {"COST", "$1.50"},
	} {
		out := captureStdout(t, func() {
			if err := printSessionsTable(sessions, false, sort); err != nil {
				t.Fatal(err)
			}
		})
		lines := strings.Split(out, "\n")
		at := strings.Index(lines[0], want[0])
		if at < 0 || !strings.HasPrefix(lines[1][at:], want[1]) || !strings.Contains(lines[0], "ACTIVE") {
			t.Errorf("--sort %s:\n%s", sort, out)
		}
		if sort == catalog.SortTokens && !strings.HasPrefix(lines[2][at:], "-") {
			t.Errorf("a count that was not made is not 0:\n%s", out)
		}
	}
}
