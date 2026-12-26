package codex

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/trace"
)

// rollout builds a rollout one record per second.
type rollout struct {
	b strings.Builder
	n int
}

func (r *rollout) add(typ string, payload map[string]any) *rollout {
	line, _ := json.Marshal(map[string]any{"timestamp": r.at(r.n), "type": typ, "payload": payload})
	r.b.Write(line)
	r.b.WriteByte('\n')
	r.n++
	return r
}

func (r *rollout) at(sec int) string {
	return fmt.Sprintf("2026-12-01T10:%02d:%02d.000Z", sec/60, sec%60)
}
func (r *rollout) ms(sec int) int64 { return parseTimestamp(r.at(sec)).UnixMilli() }

func newRollout() *rollout {
	r := &rollout{}
	r.add("session_meta", map[string]any{"id": "11111111-2222-7333-8444-555555555555", "cwd": "/w", "cli_version": "0.180.0"})
	return r.item(map[string]any{"type": "UserMessage", "id": "u1", "content": []any{map[string]any{"type": "text", "text": "do it"}}})
}

func (r *rollout) item(item map[string]any) *rollout {
	return r.add("event_msg", map[string]any{"type": "item_completed", "item": item})
}

func (r *rollout) command(id, cmd string, startSec, exit int, output string) *rollout {
	return r.add("event_msg", map[string]any{"type": "item_completed", "started_at_ms": r.ms(startSec), "item": map[string]any{
		"type": "CommandExecution", "id": id, "command": []string{"/bin/zsh", "-lc", cmd}, "cwd": "file:///w/a%20b",
		"source": "unified_exec_startup", "exit_code": exit, "status": map[bool]string{true: "completed", false: "failed"}[exit == 0], "aggregated_output": output,
	}})
}

func (r *rollout) exec(id, js string) *rollout {
	return r.add("response_item", map[string]any{"type": "custom_tool_call", "call_id": id, "name": "exec", "input": js})
}

func (r *rollout) printed(id, state, text string) *rollout {
	return r.add("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": id, "output": []any{
		map[string]any{"type": "input_text", "text": state + "\nWall time 0.1 seconds\nOutput:\n"},
		map[string]any{"type": "input_text", "text": text},
	}})
}

// parse returns the full parse, after checking that the quick parse
// counts the same calls.
func (r *rollout) parse(t *testing.T) *parser.Session {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "sessions", "2026", "12", "01", "rollout-x.jsonl")
	writeRollout(t, path, r.b.String())
	b := New(home)
	full, err := b.ParseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	quick, err := b.quickParseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if quick.Stats.ToolCalls != full.Stats.ToolCalls {
		t.Errorf("tool calls: quick parse %d, full parse %d", quick.Stats.ToolCalls, full.Stats.ToolCalls)
	}
	return full
}

// lines writes a session's calls and results, one per line.
func lines(s *parser.Session) string {
	var b strings.Builder
	for _, m := range parser.FlattenSessionMessages(s) {
		for _, c := range m.Content {
			mark := ""
			if c.IsError {
				mark += " error"
			}
			if c.Unread {
				mark += " unread"
			}
			if c.NoStatus {
				mark += " nostatus"
			}
			switch c.Type {
			case "tool_use":
				what := fmt.Sprint(c.ToolInput)
				if input, ok := c.ToolInput.(map[string]any); ok {
					for _, k := range []string{"command", "patch", "path", "chars"} {
						if s, ok := input[k].(string); ok {
							what = s
						}
					}
				}
				fmt.Fprintf(&b, "> %s %s [%s]%s\n", c.ToolName, strings.ReplaceAll(what, "\n", "|"), c.ToolID, mark)
			case "tool_result":
				fmt.Fprintf(&b, "< %s [%s]%s\n", strings.ReplaceAll(fmt.Sprint(c.ToolResult), "\n", "|"), c.ToolID, mark)
			}
		}
	}
	return b.String()
}

func check(t *testing.T, got, want string) {
	t.Helper()
	if want = strings.TrimLeft(want, "\n"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestScriptCallsFromRecords(t *testing.T) {
	r := newRollout() // 0, 1
	r.exec("c1", "store('run', `...`); await eval(load('run'))('whatever')")
	r.command("exec-1", "go test ./...", 2, 1, "FAIL")
	r.add("event_msg", map[string]any{"type": "item_completed", "item": map[string]any{"type": "FileChange", "id": "exec-2", "status": "completed", "stdout": "Success.",
		"changes": map[string]any{
			"/w/b.go": map[string]any{"type": "update", "unified_diff": "@@ -1 +1 @@\n-a\n+b\n", "move_path": "/w/c.go"},
			"/w/a.go": map[string]any{"type": "add", "content": "x\ny\n"},
		}}})
	r.printed("c1", "Script completed", "FAIL")
	s := r.parse(t)
	check(t, lines(s), `
> Bash go test ./... [exec-1]
> ApplyPatch *** Add File: /w/a.go|+x|+y|*** Update File: /w/b.go|*** Move to: /w/c.go|@@ -1 +1 @@|-a|+b| [exec-2]
< Exit code 1|FAIL [exec-1] error
< Success. [exec-2]
`)
	if s.Stats.ToolCalls != 2 {
		t.Errorf("ToolCalls = %d, want the 2 calls the script made", s.Stats.ToolCalls)
	}
	for _, m := range parser.FlattenSessionMessages(s) {
		if m.UUID != "codex-tool-use-3" {
			continue
		}
		if m.Script == nil || !strings.HasPrefix(m.Script.Source, "store(") || m.Script.Output != "FAIL" {
			t.Errorf("Script = %+v, want the source and what it printed", m.Script)
		}
		if cwd := m.Content[0].ToolInput.(map[string]any)["cwd"]; cwd != "/w/a b" {
			t.Errorf("cwd = %v, want a path, not a URL", cwd)
		}
		return
	}
	t.Error("the script's message lost its id")
}

// A long command ends many calls after the script that started it.
func TestLateRecordGoesToTheScriptThatStartedIt(t *testing.T) {
	r := newRollout()
	r.exec("c1", "text(await tools.exec_command({cmd:'sleep 9', yield_time_ms: 1}))") // 2
	r.printed("c1", "Script completed", `{"session_id":7}`)                           // 3
	r.exec("c2", "text(await tools.write_stdin({session_id: 7, chars: ''}))")         // 4
	r.command("exec-1", "sleep 9", 2, 0, "slept")                                     // 5
	r.printed("c2", "Script completed", "slept")
	check(t, lines(r.parse(t)), `
> Bash sleep 9 [exec-1]
< {"session_id":7} [c1]
> WriteStdin  [c2#1]
< slept [exec-1]
< slept [c2#1]
`)
}

// A script parked in its cell does not take the commands of the ones
// that run meanwhile, but has its own until a wait sees it finish.
func TestRecordsWhileAScriptIsParked(t *testing.T) {
	r := newRollout()
	r.exec("c1", "for (const c of load('list')) await tools.exec_command({cmd:c})") // 2
	r.printed("c1", "Script running with cell ID 9", "")                            // 3
	r.exec("c2", "await tools.exec_command({cmd:'front'})")                         // 4
	r.command("e-front", "front", 4, 0, "")                                         // 5
	r.printed("c2", "Script completed", "")                                         // 6
	r.command("e-back", "back", 7, 0, "")                                           // 7
	r.add("response_item", map[string]any{"type": "function_call", "call_id": "w", "name": "wait", "arguments": `{"cell_id":"9"}`})
	r.add("response_item", map[string]any{"type": "function_call_output", "call_id": "w", "output": "Script completed\nWall time 1 seconds\nOutput:\n"}) // 9
	r.exec("c3", "x()")                                                                                                                                  // 10
	r.printed("c3", "Script completed", "")                                                                                                              // 11
	r.command("e-left", "left behind", 12, 0, "")
	for _, m := range parser.FlattenSessionMessages(r.parse(t)) {
		want := map[string]string{"codex-tool-use-3": "back", "codex-tool-use-5": "front", "codex-tool-use-11": "left behind"}[m.UUID]
		if want == "" {
			continue
		}
		if len(m.Content) != 1 || m.Content[0].ToolInput.(map[string]any)["command"] != want {
			t.Errorf("%s made %+v, want %q", m.UUID, m.Content, want)
		}
	}
}

// Before 0.147 there are no command records: the source is all there is.
func TestScriptCallsFromSource(t *testing.T) {
	r := newRollout()
	r.exec("c1", "const rs = await Promise.all([tools.exec_command({cmd:'ls', workdir:'/w'}), tools.exec_command({workdir:'/w', cmd:'pwd'})]); rs.forEach(r => text(r.output))")
	r.printed("c1", "Script completed", "a.go\n/w")
	r.exec("c2", "text(await tools.exec_command({cmd:'false'}))")
	r.printed("c2", "Script completed", `{"chunk_id":"1","exit_code":1,"output":""}`)
	check(t, lines(r.parse(t)), `
> Bash ls [c1#1] nostatus
> Bash pwd [c1#2] nostatus
< (the script printed one output for its calls; it is with the last one) [c1#1]
< a.go|/w [c1#2]
> Bash false [c2#1]
< {"chunk_id":"1","exit_code":1,"output":""} [c2#1] error
`)
}

func TestScriptsThatCannotBeRead(t *testing.T) {
	r := newRollout()
	r.exec("c1", "await eval(load('gone'))('x')")
	r.printed("c1", "Script completed", "ok")
	r.exec("c2", "const f = text(1); await tools.exec_command({cmd: `rm ${f}`})")
	r.printed("c2", "Script completed", "")
	r.exec("c3", "text(load('x'))")
	r.printed("c3", "Script completed", "kept text")
	check(t, lines(r.parse(t)), `
> exec await eval(load('gone'))('x') [c1] unread
< ok [c1]
> Bash map[note:the script computes this input] [c2#1] unread nostatus
<  [c2#1]
> exec text(load('x')) [c3]
< kept text [c3]
`)
}

// A helper, a loop and a branch say what may have run, not how often. A
// call that writes no file is listed too, but leaves the edits known.
func TestCallsThatMayHaveRunAnyNumberOfTimes(t *testing.T) {
	r := newRollout()
	r.exec("c1", "const run = async cmd => { await tools.exec_command({cmd}) };\nawait run('ls'); await run('rm x')")
	r.printed("c1", "Script completed", "ok")
	r.exec("c2", "if (bad) { await tools.apply_patch('*** Begin Patch\\n*** Delete File: a\\n*** End Patch') }")
	r.printed("c2", "Script completed", "ok")
	r.exec("c3", "while (r.session_id) { r = await tools.write_stdin({session_id: 7, chars: 'q'}) }")
	r.printed("c3", "Script completed", "ok")
	r.exec("c4", "for (const p of ps) await tools.apply_patch(p)")
	r.printed("c4", "Script failed", "Script error:\napply_patch verification failed: no such lines")
	s := r.parse(t)
	check(t, lines(s), `
> Bash map[note:the script computes this input] [c1#1] unread nostatus
< ok [c1#1]
> ApplyPatch *** Begin Patch|*** Delete File: a|*** End Patch [c2#1] unread
< ok [c2#1]
> WriteStdin q [c3#1]
< ok [c3#1]
> exec for (const p of ps) await tools.apply_patch(p) [c4] unread
< Script failed|Wall time 0.1 seconds|Script error:|apply_patch verification failed: no such lines [c4] error
`)
	stats := trace.Analyze(s).Stats
	if stats.FilesEdited != 0 || stats.FilesEditedStatus() != "unknown" || stats.UnreadCalls != 3 {
		t.Errorf("edits %d %q, unread %d; want an unknown count for 3 calls", stats.FilesEdited, stats.FilesEditedStatus(), stats.UnreadCalls)
	}
}

// Records settle what a script did, also one that runs a stored helper.
// Without one, that it wrote nothing is not known.
func TestEvalWithAndWithoutRecords(t *testing.T) {
	r := newRollout()
	r.exec("c1", "await eval(load('run'))('ls')") // 2
	r.command("exec-1", "ls", 2, 0, "a.go")
	r.printed("c1", "Script completed", "a.go")
	r.exec("c2", "await eval(load('look'))('it up')") // 5
	r.add("event_msg", map[string]any{"type": "item_completed", "started_at_ms": r.ms(5), "item": map[string]any{"type": "Extension", "id": "ws", "kind": "web.search", "query": "it up"}})
	r.printed("c2", "Script completed", "found")
	r.exec("c3", "await eval(load('poll'))()")
	r.printed("c3", "Script completed", "done")
	check(t, lines(r.parse(t)), `
> Bash ls [exec-1]
< a.go [exec-1]
> WebSearch map[query:it up] [ws]
<  [ws]
> exec await eval(load('poll'))() [c3] unread
< done [c3]
`)
}

func TestFailedScripts(t *testing.T) {
	r := newRollout()
	r.exec("c1", "await tools.exec_command({cmd:`ls`}")
	r.printed("c1", "Script failed", "Script error:\nSyntaxError: missing )")
	r.exec("c2", "await tools.apply_patch('*** Begin Patch\\n*** Update File: a\\n*** End Patch')")
	r.printed("c2", "Script failed", "Script error:\napply_patch verification failed: no such lines")
	r.exec("c3", "await tools.exec_command({cmd:'make'}); await tools.exec_command({cmd:'x'}); boom()")
	r.printed("c3", "Script failed", "Script error:\nReferenceError: boom is not defined")
	got := lines(r.parse(t))
	for _, want := range []string{"[c1]\n", "[c1] error\n", "[c2]\n", "[c2] error\n", "[c3] unread\n", "[c3] error\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Bash") || strings.Contains(got, "ApplyPatch") {
		t.Errorf("a failed script's calls are not known to have run:\n%s", got)
	}
}

// Review rollouts hold the records and not the calls.
func TestRecordWithoutCall(t *testing.T) {
	r := newRollout()
	r.command("call_x", "git diff", 2, 0, "diff")
	check(t, lines(r.parse(t)), `
> Bash git diff [call_x]
< diff [call_x]
`)
}

func TestDirectCallFailures(t *testing.T) {
	r := newRollout()
	call := func(id, name, args, output string) {
		r.add("response_item", map[string]any{"type": "function_call", "call_id": id, "name": name, "arguments": args})
		r.add("response_item", map[string]any{"type": "function_call_output", "call_id": id, "output": output})
	}
	call("a", "exec_command", `{"cmd":"false","workdir":"/w"}`, "Chunk ID: 1\nWall time: 0.1 seconds\nProcess exited with code 2\nOutput:\nno")
	call("b", "exec_command", `{"cmd":"cat log"}`, "Chunk ID: 1\nProcess exited with code 0\nOutput:\nProcess exited with code 9")
	call("c", "shell", `{"command":["bash","-lc","ls x"]}`, `{"output":"nope","metadata":{"exit_code":1,"duration_seconds":0.1}}`)
	call("d", "shell_command", `{"command":"ls"}`, "Exit code: 1\nWall time: 0.1 seconds\nOutput:\nx")
	call("e", "write_stdin", `{"session_id":1,"chars":"y"}`, "write_stdin failed: stdin is closed for this session")
	call("f", "read_mcp", `{}`, "Exit code: 1\nOutput:\nsome tool's own text")
	check(t, lines(r.parse(t)), `
> Bash false [a]
< Chunk ID: 1|Wall time: 0.1 seconds|Process exited with code 2|Output:|no [a] error
> Bash cat log [b]
< Chunk ID: 1|Process exited with code 0|Output:|Process exited with code 9 [b]
> Bash ls x [c]
< Exit code 1|nope [c] error
> Bash ls [d]
< Exit code: 1|Wall time: 0.1 seconds|Output:|x [d] error
> WriteStdin y [e]
< write_stdin failed: stdin is closed for this session [e] error
> read_mcp map[] [f]
< Exit code: 1|Output:|some tool's own text [f]
`)
}

// A session is listed under the name of its directory, and every form a
// project has been called by still finds it.
func TestProjectIsNamedAfterItsDirectory(t *testing.T) {
	home := t.TempDir()
	ids := map[string]string{"/home/dev/src/github.com/org/a_tool": "11111111-0000-7000-8000-000000000001", "/home/dev/other/a_tool": "11111111-0000-7000-8000-000000000002"}
	for cwd, id := range ids {
		writeRollout(t, filepath.Join(home, "sessions", "rollout-2026-12-01T10-00-00-"+id+".jsonl"),
			`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"`+id+`","cwd":"`+cwd+`"}}`+"\n")
	}
	b := New(home)
	projects, err := b.DiscoverProjects()
	if err != nil || len(projects) != 2 {
		t.Fatalf("projects = %d, %v", len(projects), err)
	}
	for _, p := range projects {
		if got := p.Sessions[0].ProjectName; got != "a_tool" {
			t.Errorf("the session is listed under %q, want a_tool", got)
		}
		if want := parser.EncodePath(p.Path); p.EncodedName != want {
			t.Errorf("EncodedName = %q, links are made of %q", p.EncodedName, want)
		}
	}
	full, err := b.ParseSession(projects[0].Sessions[0].FilePath)
	if err != nil || full.ProjectName != "a_tool" {
		t.Errorf("full parse: %q, %v", full.ProjectName, err)
	}
	for cwd, id := range ids {
		for _, name := range []string{"a_tool", parser.EncodePath(cwd), cwd[len("/home/dev/"):]} {
			if s, err := b.FindSession(name, id); err != nil || s == nil || s.CWD != cwd {
				t.Errorf("%s:%s = %v, %v", name, id, s, err)
			}
		}
	}
}

func TestSplitThinking(t *testing.T) {
	for _, tt := range []struct{ in, thinking, said string }{
		{"<thinking>**One****Two**</thinking>", "**One**\n\n**Two**", ""},
		{"<thinking>**One**</thinking>\nNow I build it.", "**One**", "Now I build it."},
		{"<thinking>**One****Never closed", "**One**\n\n**Never closed", ""},
		{"<thinking></thinking>", "", ""},
		{"Plain words.", "", "Plain words."},
		{"The `<thinking>` tag is stripped.", "", "The `<thinking>` tag is stripped."},
		{"<thinking> is a tag Claude writes.", "", "<thinking> is a tag Claude writes."},
	} {
		if thinking, said := SplitThinking(tt.in); thinking != tt.thinking || said != tt.said {
			t.Errorf("%q = %q, %q; want %q, %q", tt.in, thinking, said, tt.thinking, tt.said)
		}
	}
}

// A reasoning summary written as a message is thinking: it is not
// narration and opens no step.
func TestThinkingMessageOpensNoStep(t *testing.T) {
	r := newRollout()
	say := func(id, text string) {
		r.item(map[string]any{"type": "AgentMessage", "id": id, "content": []any{map[string]any{"type": "Text", "text": text}}})
	}
	say("a1", "I will look.")
	r.exec("c1", "await tools.exec_command({cmd:'ls'})")
	r.printed("c1", "Script completed", "x")
	say("a2", "<thinking>**Weighing it****Choosing**</thinking>")
	r.exec("c2", "await tools.exec_command({cmd:'pwd'})")
	r.printed("c2", "Script completed", "/w")
	turn := trace.Analyze(r.parse(t)).Turns[0]
	if len(turn.Steps) != 1 || turn.Steps[0].Narration != "I will look." || turn.Steps[0].ToolCounts["Bash"] != 2 {
		t.Errorf("want one step with both commands, got %+v", turn.Steps)
	}

	r = newRollout()
	say("a1", "<thinking>**Weighing it**</thinking>")
	r.exec("c1", "await tools.exec_command({cmd:'ls'})")
	outline := trace.BuildOutline(trace.Analyze(r.parse(t)), 0)
	if steps := outline.Turns[0].Steps; len(steps) != 1 || steps[0].Headline != "(no narration) Bash" {
		t.Errorf("a turn that starts without words: %+v", steps)
	}
}

func TestReviewRunKnowsWhatItReviewed(t *testing.T) {
	home := t.TempDir()
	for name, tt := range map[string]struct{ meta, want string }{
		"by thread source": {`"parent_thread_id":"p1","thread_source":"guardian_review"`, "p1"},
		"by source":        {`"parent_thread_id":"p1","source":{"subagent":{"other":"guardian"}}`, "p1"},
		"no link recorded": {`"source":{"subagent":{"other":"guardian"}}`, ""},
		"a spawned agent":  {`"parent_thread_id":"p1","thread_source":"subagent","source":{"subagent":{"thread_spawn":{"parent_thread_id":"p1"}}}`, ""},
		"a plain session":  {`"source":"cli"`, ""},
	} {
		path := filepath.Join(home, "sessions", "x.jsonl")
		writeRollout(t, path, `{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"s","cwd":"/w",`+tt.meta+`}}`+"\n")
		quick, err := New(home).quickParseSession(path)
		if err != nil || quick.ReviewOf != tt.want {
			t.Errorf("%s: quick parse says %q (%v), want %q", name, quick.ReviewOf, err, tt.want)
		}
		full, err := New(home).ParseSession(path)
		if err != nil || full.ReviewOf != tt.want {
			t.Errorf("%s: full parse says %q (%v), want %q", name, full.ReviewOf, err, tt.want)
		}
	}
}

// A fork goes on counting from its parent's total and copies its parent's
// session_meta behind its own. Neither is the fork's.
func TestForkHasItsOwnIDAndTokens(t *testing.T) {
	count := func(input, cached, output, lastInput, lastCached, lastOutput int) map[string]any {
		usage := func(i, c, o int) map[string]any {
			return map[string]any{"input_tokens": i, "cached_input_tokens": c, "output_tokens": o}
		}
		return map[string]any{"type": "token_count", "info": map[string]any{"total_token_usage": usage(input, cached, output), "last_token_usage": usage(lastInput, lastCached, lastOutput)}}
	}
	for name, tt := range map[string]struct {
		meta                  map[string]any
		input, cached, output int
	}{
		"fork":  {map[string]any{"id": "own", "cwd": "/w", "forked_from_id": "parent"}, 300, 1700, 30},
		"plain": {map[string]any{"id": "own", "cwd": "/w"}, 100300, 901700, 5030},
	} {
		r := &rollout{}
		r.add("session_meta", tt.meta)
		r.add("session_meta", map[string]any{"id": "parent", "cwd": "/w"})
		r.item(map[string]any{"type": "UserMessage", "id": "u1", "content": []any{map[string]any{"type": "text", "text": "do it"}}})
		r.item(map[string]any{"type": "AgentMessage", "id": "a1", "content": []any{map[string]any{"type": "Text", "text": "one"}}})
		r.add("event_msg", count(1001000, 900900, 5010, 1000, 900, 10))
		r.item(map[string]any{"type": "AgentMessage", "id": "a2", "content": []any{map[string]any{"type": "Text", "text": "two"}}})
		r.add("event_msg", count(1002000, 901700, 5030, 1000, 800, 20))
		s := r.parse(t)
		if s.ID != "own" {
			t.Errorf("%s: id %q, want its own", name, s.ID)
		}
		turn := trace.Analyze(s).Stats
		for what, got := range map[string][2]int{
			"list input": {s.Stats.InputTokens, tt.input}, "list cached": {s.Stats.CacheReadTokens, tt.cached}, "list output": {s.Stats.OutputTokens, tt.output},
			"trace input": {turn.InputTokens, tt.input}, "trace cached": {turn.CacheReadTokens, tt.cached}, "trace output": {turn.OutputTokens, tt.output},
		} {
			if got[0] != got[1] {
				t.Errorf("%s: %s = %d, want %d", name, what, got[0], got[1])
			}
		}
	}
}

// A server left running and killed long after the turn does not make the
// turn that long.
func TestRecordAfterItsTurnDoesNotStretchIt(t *testing.T) {
	r := newRollout()
	r.exec("c1", "await tools.exec_command({cmd:'serve'})") // 2
	r.printed("c1", "Script completed", `{"session_id":7}`) // 3
	r.item(map[string]any{"type": "AgentMessage", "id": "a1", "content": []any{map[string]any{"type": "Text", "text": "it runs"}}})
	r.add("event_msg", map[string]any{"type": "task_complete", "turn_id": "t1"}) // 5
	r.n = 3000
	r.add("event_msg", map[string]any{"type": "item_completed", "turn_id": "t1", "started_at_ms": r.ms(2), "item": map[string]any{
		"type": "CommandExecution", "id": "exec-1", "command": []string{"serve"}, "exit_code": -1, "status": "failed"}})
	s := r.parse(t)
	if got := trace.BuildOutline(trace.Analyze(s), 0).Turns[0].DurationSecs; got > 10 {
		t.Errorf("the turn lasted %v s, want its own few", got)
	}
	if got := lines(s); !strings.Contains(got, "> Bash serve [exec-1]\n< Exit code -1| [exec-1] error\n") {
		t.Errorf("the result is lost or misplaced:\n%s", got)
	}
}
