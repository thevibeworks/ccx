package parser

import (
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thevibeworks/ccx/internal/testpack"
)

func readTranscript(path string) (string, error) {
	f, err := OpenTranscript(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	return string(b), err
}

func TestOpenTranscriptReadsBothForms(t *testing.T) {
	dir := t.TempDir()
	// Longer than a window, so that the stream is more than one block.
	text := strings.Repeat(`{"type":"x","n":"`+strings.Repeat("ab c", 50)+"\"}\n", 20000)
	plain, packed := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl.zst")
	testpack.WriteBytes(t, plain, []byte(text))
	testpack.Write(t, packed, text)
	for name, path := range map[string]string{
		"plain": plain, "packed": packed,
		"packed since it was listed": filepath.Join(dir, "b.jsonl"), "unpacked since it was listed": plain + ".zst",
	} {
		if got, err := readTranscript(path); err != nil || got != text {
			t.Errorf("%s: %d bytes, %v; want %d", name, len(got), err, len(text))
		}
	}
	f, err := OpenTranscript(filepath.Join(dir, "gone.jsonl"))
	if f != nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v, %v", f, err)
	}
}

// What is damaged says so. An early end without an error would list half
// a session as if it were all of it.
func TestOpenTranscriptReportsDamage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.jsonl.zst")
	var text strings.Builder
	for i := range 5000 {
		text.WriteString(strings.Repeat(string(rune('a'+i%26)), i%40) + "\n")
	}
	whole := testpack.Pack(t, text.String())
	damaged := map[string][]byte{
		"empty":         {},
		"not zstd":      []byte("{\"type\":\"session_meta\"}\n"),
		"a huge window": {0x28, 0xb5, 0x2f, 0xfd, 0x00, 0xa0, 0x01, 0x00, 0x00}, // asks for 1 GB
	}
	for _, n := range []int{3, 5, 9, len(whole) / 2, len(whole) - 1} {
		damaged["cut at "+string(rune('0'+n%10))+" of its bytes"] = whole[:n]
	}
	for name, data := range damaged {
		testpack.WriteBytes(t, path, data)
		if got, err := readTranscript(path); err == nil {
			t.Errorf("%s: read %d bytes and no error", name, len(got))
		}
	}
}
