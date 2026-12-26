package parser

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/testpack"
)

func TestFolded_FindsWhatLoweringFinds(t *testing.T) {
	lower := func(s string) string { // ASCII only
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 32
			}
			return r
		}, s)
	}
	random := rand.New(rand.NewSource(1))
	letters := []rune("aAbBzZ \"\\/修复é")
	text := func(n int) string {
		out := make([]rune, n)
		for i := range out {
			out[i] = letters[random.Intn(len(letters))]
		}
		return string(out)
	}
	for range 20000 {
		hay, needle := text(random.Intn(40)), lower(text(random.Intn(5)))
		want := strings.Index(lower(hay), needle)
		if got := Fold(needle).Index([]byte(hay)); got != want {
			t.Fatalf("Fold(%q).Index(%q) = %d, want %d", needle, hay, got, want)
		}
		if got := Fold(needle).IndexString(hay); got != want {
			t.Fatalf("Fold(%q).IndexString(%q) = %d, want %d", needle, hay, got, want)
		}
	}
}

func TestFileHolds_SaysWhenAFileIsDamaged(t *testing.T) {
	dir := t.TempDir()
	packed := testpack.Pack(t, strings.Repeat("first part ", 40000)+strings.Repeat("0123456789", 300000)+"the end")
	cutOff := filepath.Join(dir, "rollout.jsonl.zst")
	testpack.WriteBytes(t, cutOff, packed[:len(packed)-20])
	ctx := context.Background()
	if held, err := FileHolds(ctx, cutOff, []Folded{Fold("the end")}); held || err == nil {
		t.Errorf("a packed file that is cut off: held %v, err %v, want an error", held, err)
	}
	stopped, stop := context.WithCancel(ctx)
	stop()
	whole := filepath.Join(dir, "plain.jsonl")
	testpack.WriteBytes(t, whole, []byte("the end"))
	if _, err := FileHolds(stopped, whole, []Folded{Fold("the end")}); err == nil {
		t.Error("a search that was called off went on reading")
	}
	if held, err := FileHolds(ctx, whole, []Folded{Fold("nowhere"), Fold("the end")}); !held || err != nil {
		t.Errorf("held %v, err %v, want the text found", held, err)
	}
}

// What a tool returned may be left out only when the query cannot be in it.
func TestSearch_MayHold(t *testing.T) {
	quoted := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	for _, c := range []struct {
		query, raw string
		want       bool
	}{
		{"needle", quoted("a NeeDle here"), true},
		{"needle", quoted("nothing"), false},
		{"two words", quoted("words, then two"), true}, // they may meet where pieces are joined
		{"two words", quoted("two of them"), false},
		{`say "hi"`, `"say \\\"hi\\\""`, true}, // JSON in JSON
		{`say "hi"`, quoted("say it"), false},
		{`"`, quoted("anything"), true},
		{"a/b", `"a\/b"`, true},
		{"needle", `"nee\u001b[0mdle"`, true},     // a color in the middle of the word
		{"needle", `"nee\\u001b[0mdle"`, false},   // that is text about a color
		{"修复", quoted("已修复"), true},               // as it is
		{"修复", `"\u4fee\u590d"`, true},            // escaped
		{"修复", quoted("repaired"), false},         //
		{"café", quoted("CAFÉ"), true},            // a case ASCII folding does not know
		{"kind", quoted("\u212aind"), true},       // the Kelvin sign is a k in lower case
		{"kind", quoted("K\u0130nd"), true},       // and the dotted I an i
		{"a" + CutMark, quoted("anything"), true}, // looks like a cut itself
	} {
		if got := SearchFor(context.Background(), c.query).mayHold([]byte(c.raw)); got != c.want {
			t.Errorf("may %s hold %q: %v, want %v", c.raw, c.query, got, c.want)
		}
	}
	for _, c := range []string{"\u212a", "\u0130"} {
		if got := strings.ToLower(c); got != "k" && got != "i" {
			t.Errorf("ToLower(%q) = %q: Search.odd is out of date", c, got)
		}
	}
}

// A parse for a search has the structure of the session and none of its
// weight.
func TestParseSessionFor_KeepsTheStructureAndNotTheOutputs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	big := strings.Repeat(`line of "output" with \ and 修复\n`, 30000) // about 1 MB
	record := func(v map[string]any) string { b, _ := json.Marshal(v); return string(b) }
	ask := record(map[string]any{"type": "user", "uuid": "u", "message": map[string]any{"content": "Do it. " + strings.Repeat("Said by a human. ", 50)}})
	lines := []string{ask}
	for range 12 {
		lines = append(lines,
			record(map[string]any{"type": "assistant", "uuid": "a", "parentUuid": "u", "message": map[string]any{"id": "r", "content": []any{
				map[string]any{"type": "thinking", "thinking": "Hm.", "signature": strings.Repeat("c2lnbmVk", 1000)},
				map[string]any{"type": "text", "text": "Running."},
				map[string]any{"type": "tool_use", "id": "t", "name": "Bash", "input": map[string]any{"command": "make"}},
			}}}),
			record(map[string]any{"type": "user", "uuid": "r", "parentUuid": "a", "toolUseResult": map[string]any{"stdout": big},
				"message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t", "content": []any{
					map[string]any{"type": "text", "text": big},
					map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": strings.Repeat("aGk", 100000)}},
				}}}}}),
			record(map[string]any{"type": "attachment", "uuid": "x", "attachment": big}),
		)
	}
	agent := filepath.Join(dir, "s", "subagents", "agent-1.jsonl")
	testpack.WriteBytes(t, agent, []byte(record(map[string]any{"type": "user", "isSidechain": true, "agentId": "1", "message": map[string]any{
		"content": []any{map[string]any{"type": "tool_result", "content": big}}}})+"\n"))
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	whole, err := ParseSession(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, find := range map[string]*Search{"a word that is not there": SearchFor(context.Background(), "absent"), "words only": SearchWords(context.Background())} {
		light, err := ParseSessionFor(find, path)
		if err != nil {
			t.Fatal(err)
		}
		a, b := FlattenSessionMessages(whole), FlattenSessionMessages(light)
		if len(a) != len(b) {
			t.Fatalf("%s: %d messages, want %d", name, len(b), len(a))
		}
		for i := range a {
			if a[i].Kind != b[i].Kind || a[i].UUID != b[i].UUID || a[i].Said() != b[i].Said() || len(a[i].Content) != len(b[i].Content) {
				t.Errorf("%s: message %d differs", name, i)
			}
		}
		if kept, all := weigh(b), weigh(a); kept > 100_000 || all < 20_000_000 {
			t.Errorf("%s: the parse keeps %d bytes of %d", name, kept, all)
		}
	}
	light, _ := ParseSessionFor(SearchFor(context.Background(), "修复"), path)
	if kept := weigh(FlattenSessionMessages(light)); kept < 10_000_000 {
		t.Errorf("outputs that hold the text are kept: %d bytes", kept)
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if _, err := ParseSessionFor(SearchFor(stopped, "absent"), path); err == nil {
		t.Error("a search that was called off went on parsing")
	}
}

// weigh sums the text a parse holds on to.
func weigh(msgs []*Message) (n int) {
	var value func(v any)
	value = func(v any) {
		switch v := v.(type) {
		case string:
			n += len(v)
		case []any:
			for _, x := range v {
				value(x)
			}
		case map[string]any:
			for _, x := range v {
				value(x)
			}
		}
	}
	for _, m := range msgs {
		n += len(m.RawJSON)
		for _, b := range m.Content {
			n += len(b.Text) + len(b.ImageData)
			value(b.ToolInput)
			value(b.ToolResult)
		}
	}
	return n
}
