package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const promptSession = "feedc0de-0000-4000-8000-000000000002"

func promptStore(t *testing.T) {
	t.Helper()
	day := time.Now().Add(-time.Hour).UTC().Format("2006-01-02T15:")
	lines := `{"type":"user","uuid":"c0000001-1","timestamp":"` + day + `00:00Z","cwd":"/work/app","message":{"content":"a question taken back"}}
{"type":"user","uuid":"c0000002-1","timestamp":"` + day + `00:10Z","cwd":"/work/app","message":{"content":"\n<pasted_content id=\"178d\">\nLet's tidy the parser\nand the tests\n</pasted_content id=\"178d\">\nsoon\n<system-reminder>\nToday is Monday\n</system-reminder>"}}
{"type":"assistant","uuid":"c0000003-1","parentUuid":"c0000002-1","timestamp":"` + day + `00:20Z","message":{"id":"r1","model":"claude-opus-5","content":[{"type":"thinking","thinking":"weigh the first thing"}]}}
{"type":"assistant","uuid":"c0000004-1","parentUuid":"c0000003-1","timestamp":"` + day + `00:30Z","message":{"id":"r2","model":"claude-opus-5","content":[{"type":"thinking","thinking":"weigh the second thing"}]}}
{"type":"assistant","uuid":"c0000005-1","parentUuid":"c0000004-1","timestamp":"` + day + `00:40Z","message":{"id":"r3","model":"claude-opus-5","content":[{"type":"text","text":"On it."},{"type":"tool_use","id":"t1","name":"Write","input":{"file_path":"/work/app/a.txt","content":"the whole content"}}]}}
{"type":"user","uuid":"c0000006-1","parentUuid":"c0000005-1","timestamp":"` + day + `00:50Z","message":{"content":"<command-message>model</command-message>\n<command-name>/model</command-name>\n<command-args>opus</command-args>"}}
{"type":"assistant","uuid":"c0000007-1","parentUuid":"c0000006-1","timestamp":"` + day + `00:55Z","message":{"id":"r4","model":"claude-opus-5","content":[{"type":"text","text":"Done."}]}}
`
	if err := os.WriteFile(filepath.Join(testStore(t), promptSession+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Every way of reading a session shows the same prompt: what the human
// said, without the tags around a paste and without the harness's lines.
func TestPromptReadsTheSameEverywhere(t *testing.T) {
	promptStore(t)
	id := promptSession
	for _, args := range [][]string{
		{"sessions", "--all"},
		{"trace", id, "--all"},
		{"trace", id, "--all", "--turn", "2"},
		{"log", "--all", "--since", sinceYesterday(), "--json", "--kind", "user_prompt,command"},
		{"insight", "--all", "--since", sinceYesterday(), "--json"},
		{"search", "--hits", "tidy"},
		{"view", id, "--all"},
		{"export", id, "--all", "-f", "md", "-o", "-"},
		{"export", id, "--all", "-f", "html", "-o", "-"},
		{"export", id, "--all", "-f", "org", "-o", "-"},
		{"export", id, "--all", "-f", "exec", "-o", "-"},
		{"export", id, "--all", "-o", "-", "--shape", "human"},
		{"export", id, "--all", "-f", "md", "-o", "-", "--shape", "exchange"},
	} {
		out := ccx(t, args...)
		if !strings.Contains(out, "s tidy the parser") {
			t.Errorf("ccx %s: the prompt is missing:\n%.400s", strings.Join(args, " "), out)
		}
		for _, tag := range []string{"pasted_content", "system-reminder", "Today is Monday", "command-name", "//model"} {
			if strings.Contains(out, tag) {
				t.Errorf("ccx %s: %q is in the output", strings.Join(args, " "), tag)
			}
		}
	}
	if out := ccx(t, "sessions", "--all"); strings.Contains(out, "taken back") {
		t.Errorf("the session is named after a prompt nobody went on with:\n%s", out)
	}
}

// A citation can land on thinking (#39). The message somebody came to see
// is open; the ones around it are not.
func TestViewAtOpensTheTarget(t *testing.T) {
	promptStore(t)
	out := ccx(t, "view", promptSession, "--all", "--at", "c0000003")
	if !strings.Contains(out, "weigh the first thing") || strings.Contains(out, "weigh the second thing") || !strings.Contains(out, "--show-thinking") {
		t.Errorf("want the first thinking open and the second collapsed:\n%s", out)
	}
	if out := ccx(t, "view", promptSession, "--all", "--at", "c0000003", "--brief"); !strings.Contains(out, "weigh the first thing") {
		t.Errorf("--brief lost the target:\n%s", out)
	}
	if out := ccx(t, "view", promptSession, "--all", "--at", "c0000005"); !strings.Contains(out, "the whole content") {
		t.Errorf("the target's call is cut:\n%s", out)
	}
}

// sinceYesterday reaches every fixture, which is an hour old. "This week"
// does not in the first hours of a Monday.
func sinceYesterday() string { return time.Now().AddDate(0, 0, -1).Format(time.DateOnly) }
