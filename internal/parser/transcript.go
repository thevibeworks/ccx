package parser

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Codex packs a rollout it has not touched for a while: x.jsonl becomes
// x.jsonl.zst. Everything that reads a transcript opens it here and gets
// the same lines from both.

const packedExt = ".zst"

// maxWindow bounds what one open packed transcript keeps in memory. 8 MB
// is what the format asks every decoder to support; Codex uses 2.
const maxWindow = 8 << 20

// OpenTranscript opens a transcript, packed or not. Read reports a packed
// file that is damaged or cut off as an error, never as an early end.
func OpenTranscript(path string) (io.ReadCloser, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		// Codex may have packed it, or unpacked it, since it was listed.
		other := path + packedExt
		if IsPacked(path) {
			other = PlainName(path)
		}
		if moved, movedErr := os.Open(other); movedErr == nil {
			file, path, err = moved, other, nil
		}
	}
	if err != nil || !IsPacked(path) {
		if err != nil {
			return nil, err // not a nil *os.File in an interface
		}
		return file, nil
	}
	if info, err := file.Stat(); err == nil && info.Size() == 0 {
		file.Close()
		return nil, io.ErrUnexpectedEOF // no frame at all; the decoder calls that empty
	}
	// One goroutine, the caller's: lists read many files side by side.
	decoder, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(maxWindow))
	if err != nil {
		file.Close()
		return nil, err
	}
	return &packedTranscript{decoder, file}, nil
}

type packedTranscript struct {
	*zstd.Decoder
	file *os.File
}

func (p *packedTranscript) Close() error {
	p.Decoder.Close()
	return p.file.Close()
}

// IsPacked reports whether a transcript is compressed, by its name.
func IsPacked(path string) bool { return strings.HasSuffix(path, packedExt) }

// PlainName is a transcript's path as it is, or was, before packing.
func PlainName(path string) string { return strings.TrimSuffix(path, packedExt) }
