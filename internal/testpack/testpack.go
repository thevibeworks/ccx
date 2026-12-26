// Package testpack makes packed transcripts for tests.
package testpack

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// Pack compresses text the way Codex does: one frame, with its size and
// without a checksum.
func Pack(t testing.TB, text string) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderCRC(false))
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	return encoder.EncodeAll([]byte(text), nil)
}

// Write writes a packed transcript.
func Write(t testing.TB, path, text string) {
	t.Helper()
	WriteBytes(t, path, Pack(t, text))
}

// WriteBytes writes a file and the directories above it.
func WriteBytes(t testing.TB, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
