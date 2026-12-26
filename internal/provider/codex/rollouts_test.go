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
