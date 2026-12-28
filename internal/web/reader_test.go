package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// The fixture is one session with everything a reader has to get right:
// hostile text, a failed call, a denied one, two agents that finish in
// the opposite order they were started in, a compaction in the middle of
// a turn, thinking, an image, and a second ask.
const evil = `</script><img src=x onerror=alert(1)>`

var readerLines = []string{
	`{"type":"user","uuid":"m0","isMeta":true,"timestamp":"2026-03-01T09:59:59Z","message":{"content":"Caveat: note before the first ask"}}`,
	`{"type":"user","uuid":"u1","timestamp":"2026-03-01T10:00:00Z","cwd":"/work/app","message":{"content":[{"type":"text","text":"Fix the login ` + evil + `\n<pasted_content id=\"p\">\npasted log line\n</pasted_content id=\"p\">\n<system-reminder>\nREMINDER_WORDS\n</system-reminder>"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}]}}`,
	`{"type":"assistant","uuid":"th","timestamp":"2026-03-01T10:00:01Z","message":{"id":"r1","model":"claude-opus-4-8","content":[{"type":"thinking","thinking":"weighing the options"}]}}`,
	`{"type":"assistant","uuid":"a1","timestamp":"2026-03-01T10:00:02Z","message":{"id":"r1","model":"claude-opus-4-8","content":[{"type":"text","text":"Looking at **the code** first. ` + evil + `"}]}}`,
	`{"type":"assistant","uuid":"a1b","timestamp":"2026-03-01T10:00:03Z","message":{"id":"r1","model":"claude-opus-4-8","content":[{"type":"tool_use","id":"t_read","name":"Read","input":{"file_path":"/work/app/login.go"}}],"usage":{"input_tokens":1000,"output_tokens":500}}}`,
	`{"type":"user","uuid":"r_read","timestamp":"2026-03-01T10:00:04Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_read","content":"package login ` + evil + `"}]}}`,
	`{"type":"assistant","uuid":"a2","timestamp":"2026-03-01T10:00:05Z","message":{"id":"r2","model":"claude-opus-4-8","content":[{"type":"text","text":"Two helpers can check this."},{"type":"tool_use","id":"t_one","name":"Agent","input":{"subagent_type":"Explore","description":"find callers","prompt":"Find the callers"}},{"type":"tool_use","id":"t_two","name":"Agent","input":{"subagent_type":"Review","description":"review naming","prompt":"Review the names"}}]}}`,
	`{"type":"user","uuid":"r_two","timestamp":"2026-03-01T10:00:20Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_two","content":"names are fine"}]},"toolUseResult":{"agentId":"agentB","agentType":"Review","status":"completed","totalToolUseCount":1,"totalDurationMs":9000}}`,
	`{"type":"user","uuid":"r_one","timestamp":"2026-03-01T10:00:30Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_one","content":"three callers"}]},"toolUseResult":{"agentId":"agentA","agentType":"Explore","status":"completed","totalToolUseCount":1,"totalDurationMs":19000,"toolStats":{"linesAdded":484}}}`,
	`{"type":"user","uuid":"c1","isCompactSummary":true,"timestamp":"2026-03-01T10:01:00Z","message":{"content":"Summary of the work so far"}}`,
	`{"type":"assistant","uuid":"a3","timestamp":"2026-03-01T10:01:10Z","message":{"id":"r3","model":"claude-opus-4-8","content":[{"type":"tool_use","id":"t_edit","name":"Edit","input":{"file_path":"/work/app/login.go","old_string":"a\nb\nc","new_string":"a\nB\nc"}},{"type":"tool_use","id":"t_bash","name":"Bash","input":{"command":"cd /work/app && make test"}},{"type":"tool_use","id":"t_no","name":"Bash","input":{"command":"rm -rf build"}}],"usage":{"input_tokens":2000,"output_tokens":900}}}`,
	`{"type":"user","uuid":"r_edit","timestamp":"2026-03-01T10:01:11Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_edit","content":"ok"}]}}`,
	`{"type":"user","uuid":"r_bash","timestamp":"2026-03-01T10:01:21Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_bash","is_error":true,"content":"\u001b[31mFAIL\u001b[0m TestLogin"}]}}`,
	`{"type":"user","uuid":"r_no","timestamp":"2026-03-01T10:01:25Z","message":{"content":[{"type":"tool_result","tool_use_id":"t_no","is_error":true,"content":"The user doesn't want to proceed with this tool use. The tool use was rejected"}]}}`,
	`{"type":"assistant","uuid":"a4","timestamp":"2026-03-01T10:01:30Z","message":{"id":"r4","model":"claude-opus-4-8","content":[{"type":"text","text":"The login is fixed.\n\n- one\n- two"}]}}`,
	`{"type":"ai-title","aiTitle":"Repair the login"}`,
	`{"type":"user","uuid":"u2","timestamp":"2026-03-01T10:02:00Z","message":{"content":"now ship it"}}`,
	`{"type":"assistant","uuid":"a5","timestamp":"2026-03-01T10:02:05Z","message":{"id":"r5","model":"claude-opus-4-8","content":[{"type":"text","text":"Shipped."}]}}`,
}

func agentLines(id, prompt, words, tool string) string {
	return `{"type":"user","uuid":"` + id + `-u","isSidechain":true,"agentId":"` + id + `","timestamp":"2026-03-01T10:00:06Z","message":{"content":"` + prompt + `"}}
{"type":"assistant","uuid":"` + id + `-a","isSidechain":true,"agentId":"` + id + `","timestamp":"2026-03-01T10:00:07Z","message":{"id":"` + id + `-r","model":"claude-opus-4-8","content":[{"type":"text","text":"` + words + `"},{"type":"tool_use","id":"` + id + `-t","name":"Grep","input":{"pattern":"` + tool + `"}}]}}
`
}

func setupReader(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	project := filepath.Join(dir, "projects", "-work-app")
	agents := filepath.Join(project, "sess-reader", "subagents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		filepath.Join(project, "sess-reader.jsonl"):    strings.Join(readerLines, "\n") + "\n",
		filepath.Join(agents, "agent-agentA.jsonl"):    agentLines("agentA", "Find the callers", "AGENT_A_WORDS", "login("),
		filepath.Join(agents, "agent-agentB.jsonl"):    agentLines("agentB", "Review the names", "AGENT_B_WORDS", "needle_in_agent"),
		filepath.Join(project, "sess-unrelated.jsonl"): `{"type":"user","uuid":"x","timestamp":"2026-02-01T10:00:00Z","message":{"content":"something else"}}` + "\n",
	} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setTestBackend(dir)
	return dir
}

func fetch(t *testing.T, path string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	localeMiddleware(routes()).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func must(t *testing.T, path string) string {
	t.Helper()
	code, body := fetch(t, path)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d: %s", path, code, truncateForLog(body))
	}
	return body
}

func readerRun(t *testing.T) *run {
	t.Helper()
	dir := setupReader(t)
	s, err := sessionProvider.ParseSession(filepath.Join(dir, "projects", "-work-app", "sess-reader.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return buildRun(s, "-work-app")
}

const at = "/-work-app/sess-reader"

// A citation from `ccx trace` must open the same step here. This is the
// promise the whole page is built on, so it is checked step by step.
func TestRun_AddressesAreTraceAddresses(t *testing.T) {
	r := readerRun(t)
	seen := 0
	for _, tt := range r.Trace.Turns {
		var mine *turn
		for _, x := range r.Turns {
			if x.Key == itoa(tt.Index) {
				mine = x
			}
		}
		if mine == nil {
			t.Fatalf("trace turn %d has no turn on the page", tt.Index)
		}
		if len(mine.Steps) != len(tt.Steps) {
			t.Fatalf("turn %d: page has %d steps, trace has %d", tt.Index, len(mine.Steps), len(tt.Steps))
		}
		for i, ts := range tt.Steps {
			id := ""
			if len(mine.Steps[i].Say) > 0 {
				id = mine.Steps[i].Say[0].UUID
			}
			if id != ts.MessageID {
				t.Errorf("step %s opens with %q, trace says %q", mine.Steps[i].Key, id, ts.MessageID)
			}
			seen++
		}
	}
	if len(r.Trace.Turns) != 2 || seen != 5 {
		t.Errorf("turns = %d, steps = %d, want 2 and 5", len(r.Trace.Turns), seen)
	}
}

// Every record that holds something must be reachable on the page.
func TestRun_NoRecordIsLost(t *testing.T) {
	r := readerRun(t)
	for _, m := range parser.FlattenSessionMessages(r.Session) {
		// An agent's first message is its brief, shown on the call.
		if m.UUID != "" && r.place[m.UUID] == "" && !strings.HasSuffix(m.UUID, "-u") {
			t.Errorf("message %s (%s) is nowhere on the page", m.UUID, m.Kind)
		}
	}
	if got := r.place["agentB-a"]; got != "1.2" {
		t.Errorf("an agent's message is placed at %q, want the step that started it, 1.2", got)
	}
}

// Work after a compaction belongs to the ask that is still being worked
// on, in a step of its own.
func TestRun_CompactionDoesNotEndTheTurn(t *testing.T) {
	r := readerRun(t)
	st := r.find("1.3")
	if st == nil || st.Compact == nil || len(st.Say) != 0 {
		t.Fatalf("1.3 should be the unspoken step that resumes from the summary: %+v", st)
	}
	if len(st.Items) != 3 {
		t.Errorf("1.3 has %d calls, want 3", len(st.Items))
	}
	if last := r.find("1.4"); last == nil || !last.Final {
		t.Error("1.4 is the turn's final answer")
	}
}

func TestRun_ThinkingGoesWithTheWordsItLedTo(t *testing.T) {
	st := readerRun(t).find("1.1")
	if len(st.Items) != 2 || st.Items[0].Kind != itemThinking || st.Items[1].Kind != itemCall {
		t.Errorf("1.1 should hold the thinking, then the read: %+v", st.Items)
	}
}

// The helpers finished in the opposite order they were started in. Each
// must still be on the call that started it.
func TestRun_AgentsAttachByIDNotByOrder(t *testing.T) {
	r := readerRun(t)
	for _, it := range r.find("1.2").Items {
		want := map[string]string{"t_one": "agentA", "t_two": "agentB"}[it.Block.ToolID]
		if it.Agent == nil || it.Agent.ID != want {
			t.Errorf("%s has agent %+v, want %s", it.Block.ToolID, it.Agent, want)
		}
	}
	if a := r.Agents["agentA"]; a.Type != "Explore" || a.Task != "find callers" || a.Tools != 1 {
		t.Errorf("agentA = %+v", a)
	}
}

// An agent still running has no result yet; its brief identifies it. One
// that matches nothing stays unattached rather than being guessed at.
func TestRun_RunningAgentAttachesByItsBrief(t *testing.T) {
	now := time.Now()
	call := func(id, prompt string) parser.ContentBlock {
		return parser.ContentBlock{Type: "tool_use", ToolName: "Agent", ToolID: id, ToolInput: map[string]any{"prompt": prompt}}
	}
	side := func(agent, text string) *parser.Message {
		return &parser.Message{UUID: agent, Type: "user", Kind: parser.KindUserPrompt, IsSidechain: true, AgentID: agent, Timestamp: now, Content: []parser.ContentBlock{{Type: "text", Text: text}}}
	}
	r := buildRun(&parser.Session{RootMessages: []*parser.Message{
		{UUID: "u", Kind: parser.KindUserPrompt, Timestamp: now, Content: []parser.ContentBlock{{Type: "text", Text: "go"}}},
		{UUID: "a", Kind: parser.KindAssistant, Timestamp: now, Content: []parser.ContentBlock{call("t1", "first brief"), call("t2", "second brief")}},
		side("ag-2", "second brief"), side("ag-x", "nobody asked for this"),
	}}, "p")
	items := r.find("1.1").Items
	if items[0].Agent != nil {
		t.Error("t1's agent left no record; it must not borrow another one")
	}
	if items[1].Agent == nil || items[1].Agent.ID != "ag-2" {
		t.Errorf("t2 should have found ag-2, got %+v", items[1].Agent)
	}
	if r.Agents["ag-x"].Attached {
		t.Error("ag-x matches no call and must stay unattached")
	}
}

func TestSessionPage_ReadsAsAConversation(t *testing.T) {
	setupReader(t)
	body := must(t, "/session"+at)
	for _, want := range []string{
		"<title>Repair the login - ccx</title>",
		`id="turn-1"`, `id="step-1.3"`, `id="msg-u1"`, `id="msg-a4"`, // addresses and old anchors
		`href="?turn=1.2"`,
		"Looking at <strong>the code</strong> first.",
		"Pasted, 1 line", "pasted log line",
		`<span class="verb">Read</span> <span class="arg">login.go</span>`, // one call, named, relative to the workspace
		"Ran 2 commands, edited 1 file",
		"find callers", "review naming", "+484 -0",
		"Context compacted",
		`<span class="bad">1 failed call</span>`, `<span class="warn">1 denied call</span>`,
		"note before the first ask",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("session page missing %q", want)
		}
	}
	if !regexp.MustCompile(`(?s)class="step final" id="step-1\.4".*?<ul><li>one</li><li>two</li></ul>`).MatchString(body) {
		t.Error("the final answer should be marked and rendered in full")
	}
	if strings.Contains(body, "pasted_content") {
		t.Error("the tag around a paste is not something the human said")
	}
	if outline := regexp.MustCompile(`(?s)<ol class="toc">.*?</nav>`).FindString(body); !strings.Contains(outline, "Fix the login") || strings.Contains(outline, "REMINDER_WORDS") {
		t.Error("the outline repeats a line of the harness")
	}
	// What a call returned is fetched when the reader opens it.
	for _, lazy := range []string{"package login", "TestLogin", "AGENT_A_WORDS", "weighing the options"} {
		if strings.Contains(body, lazy) {
			t.Errorf("%q should load on demand, not with the page", lazy)
		}
	}
	if !strings.Contains(body, `data-body="/api/step/-work-app/sess-reader/1.1"`) || !strings.Contains(body, `data-body="/api/agent/-work-app/sess-reader/agentA"`) {
		t.Error("folded work must say where to fetch it")
	}
}

// An agent has one line: the call that started it opens there, with its
// brief and its answer, and not a second time among the calls.
func TestSessionPage_AnAgentIsThereOnce(t *testing.T) {
	r := readerRun(t)
	page := must(t, "/session"+at)
	if strings.Contains(regexp.MustCompile(`(?s)<main.*</main>`).FindString(page), "Started 2 agents") {
		t.Error("the agents' own lines already say that they were started")
	}
	seen := 0
	for _, turn := range r.Turns {
		for _, st := range turn.Steps {
			calls := must(t, "/api/step"+at+"/"+st.Key)
			for _, it := range st.Items {
				if it.Kind != itemCall || it.Agent == nil {
					continue
				}
				seen++
				anchor := `id="tool-` + it.Block.ToolID + `"`
				if strings.Contains(calls, anchor) {
					t.Errorf("%s is among the calls of %s too", it.Block.ToolID, st.Key)
				}
				if got := strings.Count(must(t, "/api/agent"+at+"/"+it.Agent.ID), anchor); got != 1 {
					t.Errorf("%s is %d times under its agent, want once", it.Block.ToolID, got)
				}
			}
		}
	}
	if seen < 2 {
		t.Fatalf("the fixture has %d agent calls, want 2", seen)
	}
}

func TestSessionPage_FrameArrivesBeforeTheTranscript(t *testing.T) {
	setupReader(t)
	body := must(t, "/session"+at)
	wait, text := strings.Index(body, `id="wait"`), strings.Index(body, `id="turn-1"`)
	if wait < 0 || text < wait || !strings.Contains(body[wait:text], "Reading the transcript") {
		t.Error("the frame must come first and say what it is waiting for")
	}
	if !strings.Contains(body[wait:text], "#wait{display:none}") {
		t.Error("the frame's placeholder must go away without a script")
	}
}

func TestSessionPage_DeepLinks(t *testing.T) {
	setupReader(t)
	for param, want := range map[string]string{"1": `"turn-1"`, "1.3": `"step-1.3"`, "1.99": `"turn-1"`, "77": `""`, "x": `""`} {
		body := must(t, "/session"+at+"?turn="+param)
		if !strings.Contains(body, `"target":`+want) {
			t.Errorf("?turn=%s should land on %s", param, want)
		}
	}
	for id, want := range map[string]string{"a4": "1.4", "r_bash": "1.3", "agentB-a": "1.2", "t_edit": "1.3", "u2": "2"} {
		if body := must(t, "/api/locate"+at+"/"+id); !strings.Contains(body, `"at":"`+want+`"`) {
			t.Errorf("message %s located at %s, want %s", id, body, want)
		}
	}
	if code, _ := fetch(t, "/api/locate"+at+"/nope"); code != http.StatusNotFound {
		t.Errorf("unknown message = %d, want 404", code)
	}
}

func TestStep_ShowsCallsAndResults(t *testing.T) {
	setupReader(t)
	body := must(t, "/api/step"+at+"/1.3")
	for _, want := range []string{
		`id="tool-t_edit"`, `<span class="del">- b` + "\n</span>", `<span class="add">+ B` + "\n</span>", `<span class="ctx">  a` + "\n</span>",
		`<span class="arg">make test</span>`, // where it ran is not what it did
		"FAIL TestLogin",                     // colour codes are gone, the words are not
		`<span class="warn">denied</span>`, `<span class="bad">failed</span>`, `<span class="num">11s</span>`,
		`href="/api/raw/-work-app/sess-reader/r_bash"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("step 1.3 missing %q", want)
		}
	}
	if n := strings.Count(body, `class="bad"`); n != 1 {
		t.Errorf("%d calls marked failed, want 1: a denial is the human's choice, not an error", n)
	}
	if body := must(t, "/api/agent"+at+"/agentA"); !strings.Contains(body, "AGENT_A_WORDS") || !strings.Contains(body, "/api/step/-work-app/sess-reader/agentA.1") {
		t.Error("an agent's transcript should open into the same steps")
	}
	if body := must(t, "/api/step"+at+"/agentB.1"); !strings.Contains(body, "needle_in_agent") {
		t.Error("an agent's own step should open too")
	}
	if body := must(t, "/api/raw"+at+"/r_bash"); !strings.Contains(body, `"tool_use_id": "t_bash"`) {
		t.Error("the raw record should be the producer's own JSON")
	}
	for _, path := range []string{"/api/step" + at + "/9.9", "/api/agent" + at + "/zz", "/api/raw" + at + "/zz", "/api/step/-work-app/none/1.1", "/api/step/x"} {
		if code, _ := fetch(t, path); code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, code)
		}
	}
}

// Transcripts carry whatever an agent read. None of it may become markup
// on any page that shows it.
func TestHostileTextNeverBecomesMarkup(t *testing.T) {
	setupReader(t)
	for _, path := range []string{
		"/session" + at, "/session" + at + "?turn=1&find=" + "%3C%2Fscript%3E%3Cimg%20src%3Dx%3E", "/api/step" + at + "/1.1", "/api/details" + at,
		"/api/export" + at + "?format=html", "/sessions?q=%3Cimg%20src%3Dx%20onerror%3Dalert(1)%3E", "/search?q=%3Cimg%20src%3Dx%3E", "/nope%3Cimg%20src=x%3E",
	} {
		_, body := fetch(t, path)
		if strings.Contains(body, "<img src=x") {
			t.Errorf("GET %s let captured text through as a tag", path)
		}
	}
	for in, want := range map[string]string{
		"[x](javascript:alert(1))":               "x",
		"[ok](https://a.example/b_(c))":          `<a href="https://a.example/b_(c)" target="_blank" rel="noopener noreferrer">ok</a>`,
		"`<b>` and **<i>**":                      "<code>&lt;b&gt;</code> and <strong>&lt;i&gt;</strong>",
		"see https://a.example/x?a=1&b=2.":       `href="https://a.example/x?a=1&amp;b=2"`,
		`[a](https://e.example/"onmouseover="x)`: `a`,
	} {
		out := renderMarkdown(in)
		if !strings.Contains(out, want) || strings.Contains(out, `"javascript:`) || strings.Contains(out, `" onmouseover`) || strings.Contains(out, `"onmouseover`) {
			t.Errorf("renderMarkdown(%q) = %s", in, out)
		}
	}
}

func TestImages_AreServedOnceAndOnlyAsImages(t *testing.T) {
	setupReader(t)
	if body := must(t, "/session"+at); strings.Contains(body, "iVBORw0KGgo=") || !strings.Contains(body, `src="/api/image/-work-app/sess-reader/u1?n=1"`) {
		t.Error("the page should link to an image, not carry it")
	}
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/image"+at+"/u1?n=1", nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("image: %d %v", w.Code, w.Header())
	}
	for _, q := range []string{"n=0", "n=9", "n=-1", "in=result&n=0"} {
		if code, _ := fetch(t, "/api/image"+at+"/u1?"+q); code != http.StatusNotFound {
			t.Errorf("?%s = %d, want 404", q, code)
		}
	}
}

func TestFind_SeesFoldedWorkAndAgents(t *testing.T) {
	setupReader(t)
	find := func(q string) (hits []hit, total int) {
		var r struct {
			Hits  []hit
			Total int
		}
		if err := json.Unmarshal([]byte(must(t, "/api/find"+at+"?q="+q)), &r); err != nil {
			t.Fatal(err)
		}
		return r.Hits, r.Total
	}
	for q, want := range map[string]hit{
		"TESTLOGIN":       {Kind: "output", Turn: "1.3", Message: "r_bash"},
		"needle_in_agent": {Kind: "work", Turn: "1.2", Message: "agentB-a"},
		"weighing":        {Kind: "thinking", Turn: "1.1", Message: "th"},
		"ship%20it":       {Kind: "ask", Turn: "2", Message: "u2"},
		"make%20test":     {Kind: "work", Turn: "1.3", Message: "a3"},
	} {
		hits, total := find(q)
		if total != 1 || len(hits) != 1 {
			t.Errorf("%s: %d hits, want 1", q, total)
			continue
		}
		if h := hits[0]; h.Kind != want.Kind || h.Turn != want.Turn || h.Message != want.Message || h.Text == "" {
			t.Errorf("%s = %+v, want %+v", q, h, want)
		}
	}
	if hits, total := find("zzz"); total != 0 || hits == nil {
		t.Error("no match is an empty list")
	}
}

func TestDetails_AccountsForTheSession(t *testing.T) {
	setupReader(t)
	body := must(t, "/api/details"+at)
	for _, want := range []string{"login.go", `href="#step-1.3"`, "Failed calls", "make test", "find callers", "Denials", `data-related="/api/related/-work-app/sess-reader"`} {
		if !strings.Contains(body, want) {
			t.Errorf("details missing %q", want)
		}
	}
	if strings.Contains(body, "rm -rf") {
		t.Error("a denied command did not fail; it did not run")
	}
}

// Unknown is not zero.
func TestCost_UnpricedIsNeverShownAsFree(t *testing.T) {
	l := defaultLoc()
	cases := []struct {
		s    parser.SessionStats
		want string
	}{
		{parser.SessionStats{}, ""},
		{parser.SessionStats{InputTokens: 10, UnpricedTokens: 10}, "unknown"},
		{parser.SessionStats{InputTokens: 10, UnpricedTokens: 4, CostUSD: 1.5}, "$1.50+"},
		{parser.SessionStats{InputTokens: 10, CostUSD: 1.5}, "$1.50"},
	}
	for _, c := range cases {
		text, tip := l.costText(c.s, "")
		if text != c.want || (strings.ContainsAny(c.want, "+u") && tip == "") {
			t.Errorf("costText(%+v) = %q (%q), want %q with a reason when it is not whole", c.s, text, tip, c.want)
		}
	}
}

// An export is one file: everything in it, nothing it needs a server for.
func TestExportHTML_IsWholeAndOffline(t *testing.T) {
	setupReader(t)
	body := must(t, "/api/export"+at+"?format=html")
	for _, want := range []string{"package login", "FAIL TestLogin", "AGENT_A_WORDS", "needle_in_agent", "weighing the options", "iVBORw0KGgo=", "Summary of the work so far", `href="#step-1.3"`, "<style>", "bind("} {
		if !strings.Contains(body, want) {
			t.Errorf("export missing %q", want)
		}
	}
	for _, bad := range []string{`href="/`, `src="/`, `data-body=`, `href="?turn=`} {
		if strings.Contains(body, bad) {
			t.Errorf("export depends on a server: %q", bad)
		}
	}
}

// What the command line leaves out is out of the file, and the session's
// figures do not change because of it.
func TestExportPage_LeavesOutWhatWasNotAskedFor(t *testing.T) {
	setupReader(t)
	project, id, _ := strings.Cut(strings.TrimPrefix(at, "/"), "/")
	found, err := findSession(project, id)
	if err != nil || found == nil {
		t.Fatal(err)
	}
	export := func(opts ExportOptions) string {
		s, err := sessionProvider.ParseSession(found.FilePath)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := ExportPage(&b, s, project, opts); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	whole, plain := export(ExportOptions{Thinking: true, Agents: true}), export(ExportOptions{Theme: "dark"})
	for _, secret := range []string{"weighing the options", "AGENT_A_WORDS", "needle_in_agent"} {
		if !strings.Contains(whole, secret) || strings.Contains(plain, secret) {
			t.Errorf("%q: in the whole file %v, in the plain one %v", secret, strings.Contains(whole, secret), strings.Contains(plain, secret))
		}
	}
	if strings.Contains(whole, "note before the first ask") {
		t.Error("what the harness told the agent is in a file for others")
	}
	for _, want := range []string{"package login", "left out of the file", `data-theme="dark"`} {
		if !strings.Contains(plain, want) {
			t.Errorf("plain export missing %q", want)
		}
	}
	if n := strings.Count(whole, "iVBORw0KGgo="); n != 1 {
		t.Errorf("a picture is in the file %d times", n)
	}
	digest := export(ExportOptions{Answers: true})
	if strings.Contains(digest, "package login") || !strings.Contains(digest, "Shipped.") {
		t.Error("the digest is the asks and the final answers, without the work")
	}
	steps := regexp.MustCompile(`id="step-[0-9.]+"`)
	facts := regexp.MustCompile(`(?s)<p class="facts" id="facts">.*?</p>`)
	if a, b := steps.FindAllString(whole, -1), steps.FindAllString(plain, -1); len(a) == 0 || strings.Join(a, " ") != strings.Join(b, " ") {
		t.Errorf("steps differ: %v, %v", a, b)
	}
	if f := facts.FindString(whole); f == "" || f != facts.FindString(plain) || f != facts.FindString(digest) {
		t.Error("the session's figures changed with what was left out")
	}
}

func TestTail_ReturnsOnlyWhatFollows(t *testing.T) {
	setupReader(t)
	var r struct {
		Body, Outline, Last string
		Steps               int
	}
	if err := json.Unmarshal([]byte(must(t, "/api/tail"+at+"?from=2")), &r); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.Body, `id="turn-1"`) || !strings.Contains(r.Body, "Shipped.") || !strings.Contains(r.Outline, `data-key="1.4"`) || r.Last != "2" || r.Steps != 5 {
		t.Errorf("tail = %+v", r)
	}
}

// A private transcript viewer must not tell anyone it was opened.
func TestPages_LoadNothingFromOtherHosts(t *testing.T) {
	setupReader(t)
	load := regexp.MustCompile(`(?i)<(?:script|link|img|iframe|source)[^>]+(?:src|href)="(?:https?:)?//|@import|url\(\s*["']?(?:https?:)?//|fetch\(['"]https?:`)
	for _, path := range []string{"/", "/sessions", "/project/-work-app", "/session" + at, "/memory", "/insights", "/settings", "/search?q=x", "/nope", "/static/app.css", "/static/app.js", "/api/export" + at + "?format=html"} {
		_, body := fetch(t, path)
		if m := load.FindString(body); m != "" {
			t.Errorf("GET %s loads from another host: %s", path, m)
		}
	}
}

func TestStatic_CachesOnlyVersionedURLs(t *testing.T) {
	for path, cached := range map[string]bool{assetURLs["app.js"]: true, "/static/app.js": false} {
		w := httptest.NewRecorder()
		routes().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || strings.Contains(w.Header().Get("Cache-Control"), "immutable") != cached {
			t.Errorf("GET %s: %d, Cache-Control %q", path, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

func TestTheme_FollowsTheSystemUnlessSet(t *testing.T) {
	setupReader(t)
	if body := must(t, "/"); regexp.MustCompile(`<html[^>]*data-theme`).MatchString(body) {
		t.Error("with nothing configured the page must follow the system")
	}
	if body := must(t, "/?theme=dark"); !strings.Contains(body, `data-theme="dark"`) {
		t.Error("?theme=dark should win for one view")
	}
	if body := must(t, "/?theme=%22%3E"); strings.Contains(body, `data-theme`+`=""`) {
		t.Error("an unknown theme is ignored")
	}
}
