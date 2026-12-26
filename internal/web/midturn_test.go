package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
)

// In the first step the human types twice: a line while the first call
// runs, with a paste, and a picture after the second.
var midTurnLines = []string{
	`{"type":"user","uuid":"u1","parentUuid":null,"timestamp":"2026-03-01T10:00:00Z","cwd":"/work/app","message":{"content":"Fix the login"}}`,
	`{"type":"assistant","uuid":"a1","parentUuid":"u1","timestamp":"2026-03-01T10:00:02Z","message":{"id":"r1","model":"claude-opus-4-8","content":[{"type":"text","text":"Reading first."}]}}`,
	`{"type":"assistant","uuid":"a1b","parentUuid":"a1","timestamp":"2026-03-01T10:00:03Z","message":{"id":"r1","model":"claude-opus-4-8","content":[{"type":"tool_use","id":"t_read","name":"Read","input":{"file_path":"/work/app/login.go"}}]}}`,
	`{"type":"user","uuid":"r_read","parentUuid":"a1b","timestamp":"2026-03-01T10:00:20Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_read","content":"READ_RESULT"}]}}`,
	`{"type":"attachment","uuid":"q1","parentUuid":"r_read","timestamp":"2026-03-01T10:00:09Z","attachment":{"type":"queued_command","commandMode":"prompt","origin":{"kind":"human"},"prompt":"not that file <b>\n<pasted_content id=\"p\">\nthe right path\n</pasted_content id=\"p\">"}}`,
	`{"type":"assistant","uuid":"a2","parentUuid":"q1","timestamp":"2026-03-01T10:00:30Z","message":{"id":"r2","model":"claude-opus-4-8","content":[{"type":"tool_use","id":"t_edit","name":"Bash","input":{"command":"echo x > /work/app/auth.go"}}]}}`,
	`{"type":"user","uuid":"r_edit","parentUuid":"a2","timestamp":"2026-03-01T10:00:33Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_edit","content":"EDIT_RESULT"}]}}`,
	`{"type":"attachment","uuid":"q2","parentUuid":"r_edit","timestamp":"2026-03-01T10:00:32Z","attachment":{"type":"queued_command","commandMode":"prompt","prompt":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}}`,
	`{"type":"attachment","uuid":"n1","parentUuid":"q2","timestamp":"2026-03-01T10:00:34Z","attachment":{"type":"queued_command","commandMode":"task-notification","prompt":"<task-notification>NOT_THE_HUMAN</task-notification>"}}`,
	`{"type":"assistant","uuid":"a3","parentUuid":"n1","timestamp":"2026-03-01T10:00:40Z","message":{"id":"r3","model":"claude-opus-4-8","content":[{"type":"text","text":"Fixed."}]}}`,
	`{"type":"user","uuid":"u2","parentUuid":"a3","timestamp":"2026-03-01T10:01:00Z","message":{"content":"Thanks"}}`,
	`{"type":"assistant","uuid":"a4","parentUuid":"u2","timestamp":"2026-03-01T10:01:02Z","message":{"id":"r4","model":"claude-opus-4-8","content":[{"type":"text","text":"Any time."}]}}`,
}

func setupMidTurn(t *testing.T) (page string) {
	t.Helper()
	dir := t.TempDir()
	project := filepath.Join(dir, "projects", "-work-app")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "sess-mid.jsonl"), []byte(strings.Join(midTurnLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setTestBackend(dir)
	return "/-work-app/sess-mid"
}

func inOrder(t *testing.T, body string, parts ...string) {
	t.Helper()
	from := 0
	for _, p := range parts {
		i := strings.Index(body[from:], p)
		if i < 0 {
			t.Fatalf("%q is not in the page after what should come before it", p)
		}
		from += i + len(p)
	}
}

// What the human types while the agent works stands in the running turn, in
// their color, between the calls made before it and those made after.
func TestMidTurn_IsALineInTheRunningTurn(t *testing.T) {
	at := setupMidTurn(t)
	body := must(t, "/session"+at)
	turns := body[strings.Index(body, `id="turns"`):]
	if n := strings.Count(turns, `<section class="turn`); n != 2 {
		t.Errorf("%d turns, want 2", n)
	}
	inOrder(t, turns, `id="step-1.1"`, "Reading first.", `/1.1?part=0"`, "login.go",
		`class="stepped" id="msg-q1"`, "You stepped in", `datetime="2026-03-01T10:00:09Z"`, "not that file &lt;b&gt;", "Pasted, 1 line", "the right path",
		`/1.1?part=1"`, "echo x", `id="msg-q2"`, "/api/image"+at+"/q2?n=0", `id="step-1.2"`, "Fixed.")
	if strings.Contains(turns, "NOT_THE_HUMAN") {
		t.Error("a notification reads as the human")
	}
	inOrder(t, turns, "you stepped in 2 times")
	outline := body[strings.Index(body, `class="toc"`):strings.Index(body, `id="turns"`)]
	inOrder(t, outline, `data-key="1.1"`, `<li class="you"><a href="#msg-q1"`, "not that file", `href="#msg-q2"`, "(image)", `data-key="1.2"`)
	if marks := regexp.MustCompile(`<i class="[a-z ]* s" [^>]*data-go="([^"]*)"`).FindAllStringSubmatch(body, -1); len(marks) != 1 || marks[0][1] != "step-1.1" {
		t.Errorf("marks on the tape: %v, want one on step 1.1", marks)
	}

	// Each part opens with the calls it names, and no others.
	first, second := must(t, "/api/step"+at+"/1.1?part=0"), must(t, "/api/step"+at+"/1.1?part=1")
	if !strings.Contains(first, "READ_RESULT") || strings.Contains(first, "EDIT_RESULT") || strings.Contains(second, "READ_RESULT") || !strings.Contains(second, "EDIT_RESULT") {
		t.Error("the parts of the step hold the wrong calls")
	}
	if code, _ := fetch(t, "/api/step"+at+"/1.1?part=7"); code != 404 {
		t.Errorf("a part that is not there: %d", code)
	}
	if whole := must(t, "/api/step"+at+"/1.1"); !strings.Contains(whole, "READ_RESULT") || !strings.Contains(whole, "EDIT_RESULT") {
		t.Error("the step's own address no longer opens all of it")
	}
}

func TestMidTurn_IsFoundAsTheHuman(t *testing.T) {
	at := setupMidTurn(t)
	var r struct{ Hits []hit }
	if err := json.Unmarshal([]byte(must(t, "/api/find"+at+"?q=not+that+file")), &r); err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 1 || r.Hits[0].Kind != "ask" || r.Hits[0].Turn != "1.1" || r.Hits[0].Message != "q1" {
		t.Errorf("hits = %+v", r.Hits)
	}
	if body := must(t, "/api/search?q=not+that+file"); !strings.Contains(body, `"kind":"ask"`) {
		t.Errorf("search: %s", body)
	}
	if body := must(t, "/api/locate"+at+"/q1"); !strings.Contains(body, `"1.1"`) {
		t.Errorf("locate: %s", body)
	}
	if body := must(t, "/api/details"+at); !strings.Contains(body, "Stepped in") {
		t.Error("the details do not count it")
	}
}

// Every file made from the session has the words, a digest too: it leaves
// out the agent's work, not the human.
func TestMidTurn_IsInEveryExport(t *testing.T) {
	at := setupMidTurn(t)
	for _, format := range []string{"html", "md", "org", "txt", "json", "html&brief=1", "md&brief=1", "org&brief=1"} {
		if body := must(t, "/api/export"+at+"?format="+format); !strings.Contains(body, "not that file") || !strings.Contains(body, "the right path") {
			t.Errorf("%s: the words are missing", format)
		}
	}
	s, err := findSession("-work-app", "sess-mid")
	if err != nil {
		t.Fatal(err)
	}
	full, err := sessionProvider.ParseSession(s.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := ExportPage(&b, full, "-work-app", ExportOptions{Answers: true}); err != nil {
		t.Fatal(err)
	}
	inOrder(t, b.String()[strings.Index(b.String(), `id="turns"`):], "Fix the login", `id="msg-q1"`, "not that file", `id="step-1.2"`, "Fixed.")
	if strings.Contains(b.String(), "READ_RESULT") {
		t.Error("the digest has the agent's work")
	}
}

// The page and the trace count alike with the human in between.
func TestMidTurn_AddressesAreTraceAddresses(t *testing.T) {
	setupMidTurn(t)
	s, err := findSession("-work-app", "sess-mid")
	if err != nil {
		t.Fatal(err)
	}
	full, err := sessionProvider.ParseSession(s.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	r := buildRun(full, "-work-app")
	if len(r.Turns) != 2 || len(r.Turns[0].Steps) != 2 || len(r.Trace.Turns) != 2 || len(r.Trace.Turns[0].Steps) != 2 {
		t.Fatalf("turns and steps differ")
	}
	st := r.Turns[0].Steps[0]
	if c := st.count(); c.calls != 2 || c.joined != 2 || c.wrote != 1 {
		t.Errorf("step = %+v", c)
	}
	parts := st.parts()
	if a, b := st.countPart(parts[0]), st.countPart(parts[1]); a.wrote != 0 || b.wrote != 1 {
		t.Errorf("the changed file counts in the wrong part: %d, %d", a.wrote, b.wrote)
	}
	if took := partTook(parts[1]).Seconds(); took != 3 {
		t.Errorf("the second part took %v s, want 3", took)
	}
	if s.Stats.UserPrompts != 2 || full.Stats.UserPrompts != 2 {
		t.Error("the list counts it as an ask")
	}
	for _, m := range parser.FlattenSessionMessages(full) {
		if r.place[m.UUID] == "" {
			t.Errorf("message %s has no place on the page", m.UUID)
		}
	}
}
