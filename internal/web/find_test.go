package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/provider/claude"
	"github.com/thevibeworks/ccx/internal/provider/codex"
	"github.com/thevibeworks/ccx/internal/provider/grok"
	"github.com/thevibeworks/ccx/internal/testpack"
)

type js = map[string]any

func jsonLines(records ...js) string {
	var b strings.Builder
	for i, r := range records {
		if r["timestamp"] == nil {
			r["timestamp"] = time.Date(2026, 3, 1, 10, 0, i, 0, time.UTC).Format(time.RFC3339)
		}
		line, _ := json.Marshal(r)
		b.Write(append(line, '\n'))
	}
	return b.String()
}

// outputs are what tools print, each long enough to be left out of a
// search that does not find its text in it.
var (
	filler  = strings.Repeat("plain line of a build log\n", 40)
	outputs = [][2]string{
		{"columns", strings.Repeat("name"+strings.Repeat(" ", 30), 40)}, // short once the blanks are folded
		{"plain", filler},
		{"match", filler + "at last the NeeDle, and more\n" + filler},
		{"colors", filler + "a nee\x1b[1mdle\x1b[0m in color\n" + filler},
		{"chinese", filler + "已修复 needle 登录\n" + filler},
		{"kelvin", filler + "300 \u212aelvin\n" + filler},
		{"json", `{"found":"needle","log":"` + strings.Repeat("x ", 400) + `"}`},
		{"halves", "ends with a sharp\n" + filler},
		{"slashes", filler + `C:\temp\needle and a/b "quoted"` + "\n" + filler},
		{"cut", filler + parser.CutMark + " needle\n" + filler},
		{"not found", filler + "ENOENT: not found\n" + filler},
	}
)

func claudeSession() string {
	records := []js{{"type": "user", "uuid": "u1", "message": js{"content": "Find the needle"}}}
	for _, o := range outputs {
		name, text := o[0], o[1]
		for form, content := range []any{
			text,
			[]any{js{"type": "text", "text": "sharp"}, js{"type": "text", "text": text}, js{"type": "text", "text": "needle " + name},
				js{"type": "image", "source": js{"type": "base64", "media_type": "image/png", "data": strings.Repeat("bmVlZGxl", 200)}}},
			[]any{js{"type": "document", "source": js{"data": text}}},
		} {
			id := name + itoa(form)
			records = append(records,
				js{"type": "assistant", "uuid": "a" + id, "message": js{"id": "r" + id, "content": []any{
					js{"type": "thinking", "thinking": "thinking of " + filler, "signature": strings.Repeat("needle", 100)},
					js{"type": "text", "text": "Trying " + id},
					js{"type": "tool_use", "id": "t" + id, "name": "Bash", "input": js{"command": "grep needle", "description": filler}}}}},
				js{"type": "user", "uuid": "r" + id, "toolUseResult": js{"stdout": text + "only in the client's copy"},
					"message": js{"content": []any{js{"type": "tool_result", "tool_use_id": "t" + id, "content": content}}}})
		}
	}
	return jsonLines(append(records,
		js{"type": "attachment", "attachment": js{"type": "skill_listing", "content": "only in the client's copy"}},
		js{"type": "attachment", "uuid": "q1", "attachment": js{"type": "queued_command", "prompt": "typed while it runs"}},
		js{"type": "queue-operation", "operation": "enqueue", "content": "typed while it runs"},
		js{"type": "ai-title", "aiTitle": "A title of its own"},
		js{"type": "user", "uuid": "u2", "message": js{"content": "Thanks"}})...)
}

func codexSession() string {
	item := func(typ string, payload js) js {
		payload["type"] = typ
		return js{"type": "response_item", "payload": payload}
	}
	records := []js{
		{"type": "session_meta", "payload": js{"id": "11111111-2222-7333-8444-555555555555", "cwd": "/w"}},
		{"type": "event_msg", "payload": js{"type": "item_completed", "item": js{"type": "UserMessage", "id": "u1", "content": []any{js{"type": "text", "text": "do it"}}}}},
		{"type": "event_msg", "payload": js{"type": "unknown", "text": "a record with exit code 2 and exit code 3 in it"}},
		{"type": "event_msg", "payload": js{"type": "item_completed", "item": js{"type": "Reasoning", "id": "rs", "summary_text": []any{"A needle " + filler}}}},
		{"type": "event_msg", "payload": js{"type": "agent_reasoning", "text": "A needle in thought"}},
		item("reasoning", js{"summary": []any{"A needle in a haystack"}, "encrypted_content": strings.Repeat("needle", 500)}),
	}
	for _, o := range outputs {
		name, text := o[0], o[1]
		for _, head := range []string{"Script completed", "Script failed", "Script running with cell ID 9"} {
			id, head := name+head, head+"\nWall time 0.1 seconds\nOutput:\n"
			for form, output := range []any{head + text + "SyntaxError: x", []any{js{"type": "input_text", "text": head}, js{"type": "input_text", "text": text}}} {
				id := id + itoa(form)
				records = append(records,
					item("custom_tool_call", js{"call_id": id, "name": "exec", "input": `text(await tools.exec_command({cmd:"make needles"}))`}),
					item("custom_tool_call_output", js{"call_id": id, "output": output}))
			}
		}
		records = append(records,
			item("function_call", js{"call_id": "f" + name, "name": "shell", "arguments": `{"command":["bash","-lc","ls"]}`}),
			item("function_call_output", js{"call_id": "f" + name, "output": "Exit code: 1\nOutput:\n" + text}),
			item("function_call", js{"call_id": "j" + name, "name": "shell", "arguments": `{"command":["bash","-lc","ls"]}`}),
			item("function_call_output", js{"call_id": "j" + name, "output": `{"output":"\u4fee\u590d ` + strconv.Quote(filler + name)[1:] + `,"metadata":{"exit_code":2}}`}),
			js{"type": "event_msg", "payload": js{"type": "item_completed", "item": js{"type": "CommandExecution", "id": "c" + name, "command": []string{"make"}, "exit_code": 3, "aggregated_output": text}}},
			js{"type": "event_msg", "payload": js{"type": "exec_command_end", "call_id": "e" + name, "command": []string{"make"}, "stdout": text, "exit_code": 1}})
	}
	return jsonLines(records...)
}

func searchStore(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	project := filepath.Join(home, "claude", "projects", "-work-app")
	testpack.WriteBytes(t, filepath.Join(project, "s1.jsonl"), []byte(claudeSession()))
	agent := strings.ReplaceAll(claudeSession(), `{`, `{"isSidechain":true,"agentId":"g1",`)
	testpack.WriteBytes(t, filepath.Join(project, "s1", "subagents", "agent-g1.jsonl"), []byte(agent))
	testpack.WriteBytes(t, filepath.Join(project, "reader.jsonl"), []byte(strings.Join(readerLines, "\n")+"\n"))
	sessions := filepath.Join(home, "codex", "sessions", "2026", "03", "01")
	testpack.WriteBytes(t, filepath.Join(sessions, "rollout-2026-03-01T10-00-00-11111111-2222-7333-8444-555555555555.jsonl"), []byte(codexSession()))
	testpack.Write(t, filepath.Join(sessions, "rollout-2026-03-01T10-00-00-21111111-2222-7333-8444-555555555555.jsonl.zst"),
		strings.ReplaceAll(codexSession(), "11111111-2222", "21111111-2222"))
	useBackend(t, provider.NewMultiWithDiskCache("",
		claude.New(filepath.Join(home, "claude")), codex.New(filepath.Join(home, "codex")),
		claude.New("../../testdata/test-session/claude"), codex.New("../../testdata/test-session/codex"), grok.New("../../testdata/fixtures/grok-home")))
}

func useBackend(t *testing.T, b provider.Backend) {
	t.Helper()
	was, homes := sessionProvider, providerHomes
	t.Cleanup(func() { sessionProvider, providerHomes = was, homes })
	sessionProvider, providerHomes = b, b.Homes()
}

// A search reads a part of each transcript. What it finds is what it would
// find in all of it: the same matches, addresses, quotes and totals.
func TestSearch_FindsWhatTheWholeSessionHas(t *testing.T) {
	searchStore(t)
	projects, err := sessionProvider.DiscoverProjects()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, q := range []string{
		"needle", "sharp needle", "plain line", "the", "e", "absent from all",
		"修复", "已修复 needle", "kelvin", "k", "i", `"`, `\`, `/`, `a/b "quoted"`, `c:\temp`, "a/b",
		"bash", "bash ls", "stdout", "exit code", "exit code 2", "exit code 3", "exit_code", "[image]", "script failed", "syntaxerror", "running with cell",
		"enoent: not found", "document", "typed while", "a title of", `"type"`, "only in the client", "login", "fail testlogin", "<", "&", "'", "é", parser.CutMark, "reminder",
	} {
		for _, p := range projects {
			for _, s := range p.Sessions {
				full, err := sessionProvider.ParseSession(s.FilePath)
				if err != nil {
					t.Fatal(err)
				}
				want, total := searchRun(buildRun(full, ""), q, 0)
				want = bestHits(want, hitsPerSession)
				if !slices.ContainsFunc(sessionFiles(s.FilePath), func(f string) bool {
					data, err := parser.OpenTranscript(f)
					if err != nil {
						t.Fatal(err)
					}
					defer data.Close()
					text, _ := io.ReadAll(data)
					return slices.ContainsFunc(needles(q), func(n []byte) bool { return bytes.Contains(lowerASCII(text), n) })
				}) {
					want, total = nil, 0 // it is only in what ccx makes of the transcript
				}
				got, n := searchContent(context.Background(), s, q)
				if n != total || len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
					t.Errorf("%q in %s %s:\n got %d %+v\nwant %d %+v", q, s.Provider, s.ID, n, got, total, want)
				}
				found += n
			}
		}
	}
	if found < 3000 {
		t.Errorf("%d matches in all: the store does not try much", found)
	}
}

func lowerASCII(b []byte) []byte {
	out := bytes.Clone(b)
	for i, c := range out {
		if c >= 'A' && c <= 'Z' {
			out[i] = c + 32
		}
	}
	return out
}

// meteredBackend serves made-up sessions and watches how they are read.
type meteredBackend struct {
	provider.Backend
	files map[string]int64

	mu           sync.Mutex
	bytes, most  int64
	parses, full int
	during       func()
}

func (b *meteredBackend) ParseSession(string) (*parser.Session, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.full++
	return &parser.Session{}, nil
}

func (b *meteredBackend) ParseForSearch(find *parser.Search, path string) (*parser.Session, error) {
	b.mu.Lock()
	b.parses++
	b.bytes += b.files[path]
	b.most = max(b.most, b.bytes)
	b.mu.Unlock()
	if b.during != nil {
		b.during()
	}
	time.Sleep(time.Millisecond)
	b.mu.Lock()
	b.bytes -= b.files[path]
	b.mu.Unlock()
	return b.Backend.(provider.Searcher).ParseForSearch(find, path)
}

func meteredStore(t *testing.T, sizes ...int) (*meteredBackend, []*parser.Project) {
	t.Helper()
	home := t.TempDir()
	b := &meteredBackend{Backend: claude.New(home), files: map[string]int64{}}
	for i, size := range sizes {
		text := jsonLines(
			js{"type": "user", "uuid": "u", "message": js{"content": fmt.Sprintf("Task %d", i)}},
			js{"type": "assistant", "uuid": "a", "message": js{"id": "r", "content": "needle " + strings.Repeat("x", size)}})
		path := filepath.Join(home, "projects", "-w", fmt.Sprintf("s%03d.jsonl", i))
		testpack.WriteBytes(t, path, []byte(text))
		b.files[path] = int64(len(text))
	}
	useBackend(t, b)
	projects, err := b.DiscoverProjects()
	if err != nil {
		t.Fatal(err)
	}
	return b, projects
}

func countResults(ctx context.Context, projects []*parser.Project, query string) (n int, last searchProgress) {
	var mu sync.Mutex
	loc{}.search(ctx, query, projects, true, func(searchResult) { mu.Lock(); n++; mu.Unlock() }, func(p searchProgress) { last = p })
	return n, last
}

// However many sessions match and however many searches run, the sessions
// being parsed fit the room together. One that is larger is parsed alone.
func TestSearch_BoundsWhatIsParsedAtOnce(t *testing.T) {
	const size = 100_000
	was := searchRoom
	searchRoom = newRoom(3 * size)
	defer func() { searchRoom = was }()

	sizes := make([]int, 60)
	for i := range sizes {
		sizes[i] = size / 2
	}
	sizes[30] = 5 * size
	b, projects := meteredStore(t, sizes...)
	var wg sync.WaitGroup
	for _, q := range []string{"needle", "needle x"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n, _ := countResults(context.Background(), projects, q); n != len(sizes) {
				t.Errorf("%q: %d results, want %d", q, n, len(sizes))
			}
		}()
	}
	wg.Wait()
	alone := b.files[filepath.Join(b.Homes()[0], "projects", "-w", "s030.jsonl")]
	if b.most != alone {
		t.Errorf("%d bytes were parsed at once, want %d (the largest session, alone) in a room of %d", b.most, alone, searchRoom.size)
	}
	if searchRoom.used != 0 {
		t.Errorf("%d bytes were not given back", searchRoom.used)
	}
	if b.full != 0 {
		t.Errorf("%d sessions went through ParseSession, which caches them", b.full)
	}
}

func TestSearch_StopsWithItsRequest(t *testing.T) {
	sizes := make([]int, 200)
	b, projects := meteredStore(t, sizes...)
	ctx, leave := context.WithCancel(context.Background())
	b.during = leave
	if n, _ := countResults(ctx, projects, "needle"); n != 0 {
		t.Errorf("%d results after the reader left", n)
	}
	if b.parses > 6 { // one for each worker that was at it
		t.Errorf("%d sessions were parsed after the reader left", b.parses)
	}
}

func TestSearch_ReadsAgainOnlyWhatChanged(t *testing.T) {
	b, projects := meteredStore(t, make([]int, 20)...)
	first, _ := countResults(context.Background(), projects, "needle")
	if again, _ := countResults(context.Background(), projects, "needle"); again != first || b.parses != 20 {
		t.Errorf("%d results and %d parses, want %d and 20", again, b.parses, first)
	}
	changed := projects[0].Sessions[0].FilePath
	if err := os.WriteFile(changed, []byte(jsonLines(js{"type": "user", "uuid": "u", "message": js{"content": "nothing of it"}})), 0o644); err != nil {
		t.Fatal(err)
	}
	if after, _ := countResults(context.Background(), projects, "needle"); after != first-1 {
		t.Errorf("%d results after one session lost the word, want %d", after, first-1)
	}
	for i := range answersKept + 3 {
		countResults(context.Background(), projects, fmt.Sprintf("other %d", i))
	}
	if len(answers.queries) != answersKept {
		t.Errorf("the answers to %d queries are kept, want %d", len(answers.queries), answersKept)
	}
}

// A title is known before anything is read, so it is on the page first,
// and comes again with what the session holds.
func TestSearch_NamesComeFirst(t *testing.T) {
	setupReader(t)
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/search?stream=1&q=repair", nil))
	type message struct {
		Result   *searchResult
		Order    int
		Progress *searchProgress
	}
	var results []message
	var progress []searchProgress
	for _, line := range strings.Split(strings.TrimSpace(w.Body.String()), "\n") {
		var m message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatal(err)
		}
		if m.Result != nil {
			if len(results) == 0 && (len(progress) != 1 || progress[0] != searchProgress{0, 2}) {
				t.Errorf("the first result came after %+v, want it before anything is read", progress)
			}
			results = append(results, m)
		} else {
			progress = append(progress, *m.Progress)
		}
	}
	if len(results) != 2 || !results[0].Result.Reading || results[1].Result.Reading || results[0].Order != results[1].Order {
		t.Fatalf("results = %+v, want the title at once and then the session", results)
	}
	if last := progress[len(progress)-1]; last.Searched != last.Total {
		t.Errorf("the stream ends at %+v", last)
	}
}

func TestSearchPage_HasOneField(t *testing.T) {
	setupReader(t)
	body := must(t, "/search?q=login+page")
	if n := strings.Count(body, `type="search"`); n != 1 {
		t.Errorf("%d search fields on the page, want 1", n)
	}
	bar, _, _ := strings.Cut(body, "</header>")
	if !strings.Contains(bar, `id="q" value="login page"`) || !strings.Contains(bar, "autofocus") {
		t.Error("the field in the bar should have the query and the focus")
	}
	if body := must(t, "/memory"); strings.Contains(body, "autofocus") || !strings.Contains(body, `id="global-search"`) {
		t.Error("other pages keep their field in the bar, without the focus")
	}
}

// Two agents with the same brief, neither of them back yet. Which call has
// which must not change from one reading to the next, and neither may what
// a search counts.
func TestRun_AgentsWithTheSameBrief(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "projects", "-w")
	call := func(id string) js {
		return js{"type": "assistant", "uuid": "a" + id, "message": js{"id": "r" + id, "content": []any{
			js{"type": "text", "text": "Starting " + id}, js{"type": "tool_use", "id": id, "name": "Agent", "input": js{"prompt": "Look around"}}}}}
	}
	testpack.WriteBytes(t, filepath.Join(project, "s.jsonl"), []byte(jsonLines(js{"type": "user", "uuid": "u", "message": js{"content": "Go"}}, call("one"), call("two"))))
	for id, at := range map[string]string{"zz": "2026-03-01T10:00:10Z", "aa": "2026-03-01T10:00:20Z"} {
		testpack.WriteBytes(t, filepath.Join(project, "s", "subagents", "agent-"+id+".jsonl"), []byte(jsonLines(
			js{"type": "user", "uuid": id, "isSidechain": true, "agentId": id, "timestamp": at, "message": js{"content": "Look around"}},
			js{"type": "assistant", "uuid": id + "2", "isSidechain": true, "agentId": id, "timestamp": at, "message": js{"id": id, "content": "words of " + id}})))
	}
	setTestBackend(home)
	for range 20 {
		s, err := sessionProvider.ParseSession(filepath.Join(project, "s.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		hits, _ := searchRun(buildRun(s, "-w"), "words of", 0)
		if len(hits) != 2 || hits[0].Text != "words of zz" || hits[0].Turn != "1.1" || hits[1].Turn != "1.2" {
			t.Fatalf("hits = %+v, want the agent that started first under the first call", hits)
		}
	}
}
