package codex

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/testpack"
	"github.com/thevibeworks/ccx/internal/trace"
)

func packedID(n int) string { return fmt.Sprintf("01900000-0000-7000-8000-%012d", n) }

func rolloutPath(home, dir string, n int) string {
	return filepath.Join(home, dir, "2026", "12", "01", "rollout-2026-12-01T10-00-00-"+packedID(n)+".jsonl")
}

// asked is a whole session with one prompt, one command and an answer.
func asked(n int, prompt string) string {
	r := &rollout{}
	r.add("session_meta", map[string]any{"id": packedID(n), "cwd": "/w/app", "cli_version": "0.180.0"})
	r.item(map[string]any{"type": "UserMessage", "id": "u1", "content": []any{map[string]any{"type": "text", "text": prompt}}})
	r.exec("c1", "await tools.exec_command({cmd:'ls'})")
	r.command("exec-1", "ls", 2, 0, "a.go")
	r.printed("c1", "Script completed", "a.go")
	r.item(map[string]any{"type": "AgentMessage", "id": "a1", "content": []any{map[string]any{"type": "Text", "text": "one file"}}})
	return r.b.String()
}

// stderrOf returns what f prints on stderr.
func stderrOf(t *testing.T, f func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = old }()
	f()
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestPackedRolloutsAreListedOnceAndDamagedOnesNamed(t *testing.T) {
	home := t.TempDir()
	pack := func(dir string, n int, text string) { testpack.Write(t, rolloutPath(home, dir, n)+".zst", text) }
	plain := func(dir string, n int, text string) { testpack.WriteBytes(t, rolloutPath(home, dir, n), []byte(text)) }

	pack("sessions", 1, asked(1, "only packed"))
	pack("archived_sessions", 2, asked(2, "archived and packed"))
	pack("sessions", 3, asked(3, "the packed copy"))
	plain("sessions", 3, asked(3, "the plain copy"))
	pack("sessions", 4, asked(4, "the packed copy"))
	plain("archived_sessions", 4, asked(4, "the plain copy"))
	cut := testpack.Pack(t, asked(5, "cut off"))
	testpack.WriteBytes(t, rolloutPath(home, "sessions", 5)+".zst", cut[:len(cut)/2])
	testpack.WriteBytes(t, rolloutPath(home, "sessions", 6)+".zst", []byte("not zstd"))

	b := New(home)
	list := func() map[string]*parser.Session {
		projects, err := b.DiscoverProjects()
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]*parser.Session{}
		for _, p := range projects {
			for _, s := range p.Sessions {
				if found[s.ID] != nil {
					t.Errorf("%s is listed twice", s.ID)
				}
				found[s.ID] = s
			}
		}
		return found
	}
	var found map[string]*parser.Session
	warned := stderrOf(t, func() { found = list() })
	for n, summary := range map[int]string{1: "only packed", 2: "archived and packed", 3: "the plain copy", 4: "the plain copy"} {
		if s := found[packedID(n)]; s == nil || s.Summary != summary {
			t.Errorf("session %d = %+v, want %q", n, s, summary)
		}
	}
	if len(found) != 4 {
		t.Errorf("%d sessions, want the 4 that can be read", len(found))
	}
	for _, n := range []int{5, 6} {
		if strings.Count(warned, packedID(n)) != 1 {
			t.Errorf("session %d must be named once as unreadable:\n%s", n, warned)
		}
	}
	if again := stderrOf(t, func() { list() }); again != "" {
		t.Errorf("a list made again repeats itself:\n%s", again)
	}
	if _, err := b.ParseSession(rolloutPath(home, "sessions", 5) + ".zst"); err == nil {
		t.Error("asked for by name, a damaged rollout is an error")
	}
}

// Packing changes nothing about a session but where it is.
func TestPackedRolloutParsesLikeThePlainOne(t *testing.T) {
	home := t.TempDir()
	plain, packed := rolloutPath(home, "a", 1), rolloutPath(home, "b", 1)+".zst"
	testpack.WriteBytes(t, plain, []byte(asked(1, "do it")))
	testpack.Write(t, packed, asked(1, "do it"))
	b := New(home)
	for name, parse := range map[string]func(string) (*parser.Session, error){"quick": b.quickParseSession, "full": b.ParseSession} {
		want, err := parse(plain)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parse(packed)
		if err != nil {
			t.Fatal(err)
		}
		if got.FilePath != packed {
			t.Errorf("%s: path %q", name, got.FilePath)
		}
		got.FilePath = want.FilePath
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v\nwant %+v", name, got, want)
		}
	}
	// A picture in a tool result can make a line of many megabytes.
	long := filepath.Join(home, "d", "long.jsonl.zst")
	testpack.Write(t, long, asked(1, "do it")+`{"timestamp":"2026-12-01T10:05:00Z","type":"x","payload":{"image":"`+strings.Repeat("A", 11<<20)+"\"}}\n")
	if s, err := b.quickParseSession(long); err != nil || s.Stats.MessageCount != 2 {
		t.Errorf("a long line hides the session: %v", err)
	}
	// Without a session_meta the name is all there is.
	bare := filepath.Join(home, "c", "old.jsonl.zst")
	testpack.Write(t, bare, `{"timestamp":"2026-12-01T10:00:00Z","type":"event_msg","payload":{"type":"user_message","message":"hi"}}`+"\n")
	if s, err := b.quickParseSession(bare); err != nil || s.ID != "old" {
		t.Errorf("id from the name = %+v, %v; want old", s, err)
	}
}

// A thread whose earlier prompt was edited goes on in a new file. It is
// one session: what was kept of the files before, then the last page.
func TestThreadInPagesIsOneSession(t *testing.T) {
	home := t.TempDir()
	id, page := packedID(1), func(n int) string { return fmt.Sprintf("01900000-0000-7000-9000-%012d", n) }
	say := func(r *rollout, prompt string, total int) {
		r.item(map[string]any{"type": "UserMessage", "id": "u" + prompt, "content": []any{map[string]any{"type": "text", "text": prompt}}})
		r.item(map[string]any{"type": "AgentMessage", "id": "a" + prompt, "content": []any{map[string]any{"type": "Text", "text": "answer to " + prompt}}})
		r.add("event_msg", map[string]any{"type": "token_count", "info": map[string]any{
			"total_token_usage": map[string]any{"input_tokens": total}, "last_token_usage": map[string]any{"input_tokens": 100}}})
	}
	// start begins a file; base is the thread it goes on from, cut at end.
	start := func(at int, base string, end int) *rollout {
		r := &rollout{n: at}
		meta := map[string]any{"id": id, "cwd": "/w"}
		if base != "" {
			meta["history_base"] = map[string]any{"thread_id": base, "end_byte_offset": end, "end_ordinal_exclusive": 1}
		}
		return r.add("session_meta", meta)
	}
	name := func(minute int, page string) string {
		if page != "" {
			page = "_" + page
		}
		return filepath.Join(home, "sessions", "2026", "12", "01", fmt.Sprintf("rollout-2026-12-01T10-%02d-00-%s%s.jsonl", minute, id, page))
	}
	first := start(0, "", 0)
	say(first, "one", 100)
	cut := first.b.Len()
	say(first, "taken back", 200)
	second := start(100, id, cut)
	say(second, "two", 200)
	cut2 := second.b.Len()
	say(second, "taken back too", 300)
	third := start(200, page(1), cut2)
	say(third, "three", 300)

	testpack.Write(t, name(0, "")+".zst", first.b.String())
	testpack.WriteBytes(t, name(1, page(1)), []byte(second.b.String()))
	testpack.Write(t, name(3, page(2))+".zst", third.b.String())

	b := New(home)
	files := b.FindSessionFiles(id[:8])
	if len(files) != 1 || files[0].Path != name(3, page(2))+".zst" {
		t.Fatalf("found %+v, want the last page alone", files)
	}
	projects, err := b.DiscoverProjects()
	if err != nil || len(projects) != 1 || len(projects[0].Sessions) != 1 {
		t.Fatalf("projects = %+v, %v; want one session", projects, err)
	}
	listed := projects[0].Sessions[0]
	if listed.ID != id || listed.Summary != "one" || listed.Stats.UserPrompts != 3 || listed.Stats.InputTokens != 300 {
		t.Errorf("listed as %q, %d prompts, %d tokens; want one, 3, 300", listed.Summary, listed.Stats.UserPrompts, listed.Stats.InputTokens)
	}
	full, err := b.ParseSession(files[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	var asks []string
	for _, turn := range trace.Analyze(full).Turns {
		asks = append(asks, turn.UserText)
	}
	if !reflect.DeepEqual(asks, []string{"one", "two", "three"}) {
		t.Errorf("turns = %q", asks)
	}
	if earlier := EarlierFiles(files[0].Path); !reflect.DeepEqual(earlier, []string{name(0, "") + ".zst", name(1, page(1))}) {
		t.Errorf("a search must look in %q as well", earlier)
	}

	// Without the file it goes on from, the page is shown, and that said.
	if err := os.Remove(name(1, page(1))); err != nil {
		t.Fatal(err)
	}
	warned := stderrOf(t, func() {
		if s, err := b.ParseSession(files[0].Path); err != nil || s.Stats.UserPrompts != 1 {
			t.Errorf("the page alone: %+v, %v", s, err)
		}
	})
	if strings.Count(warned, page(1)) != 1 {
		t.Errorf("warned = %q, want the missing file named once", warned)
	}
}
