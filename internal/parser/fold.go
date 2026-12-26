package parser

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
)

// Folded is a text to look for, ignoring the case of ASCII letters. A
// search of all sessions looks through gigabytes that do not have it, so
// looking neither copies nor lowers them: it goes from one occurrence of
// the text's rarest byte to the next.
type Folded struct {
	text   string // lowercase
	at     int    // where its rarest byte is
	lo, up byte   // that byte in both cases
}

// commonBytes are the usual bytes of a transcript, the most frequent
// first. Another order would cost time and never a match.
const commonBytes = ` e"taosinrlc,:dpu\/m-_h.f0g1b2yw=3v`

// Fold prepares a lowercase text.
func Fold(lower string) Folded {
	f := Folded{text: lower}
	best := -1
	for i := 0; i < len(lower); i++ {
		rank := strings.IndexByte(commonBytes, lower[i])
		switch {
		case lower[i] >= 0xc0:
			rank = len(commonBytes) // opens a character: few of them open most of a script
		case rank < 0:
			rank = len(commonBytes) + 1
		}
		if rank > best {
			best, f.at = rank, i
		}
	}
	if lower != "" {
		f.lo = lower[f.at]
		f.up = f.lo
		if f.lo >= 'a' && f.lo <= 'z' {
			f.up -= 'a' - 'A'
		}
	}
	return f
}

// Index is the offset of the first match in b, -1 when there is none.
func (f Folded) Index(b []byte) int { return indexFolded(f, b, bytes.IndexByte) }

// IndexString is Index for a string.
func (f Folded) IndexString(s string) int { return indexFolded(f, s, strings.IndexByte) }

func indexFolded[T string | []byte](f Folded, b T, indexByte func(T, byte) int) int {
	if f.text == "" {
		return 0
	}
	end := len(b) - len(f.text) + f.at + 1 // the rarest byte of a match is before this
	next := func(from int, c byte) int {
		if from < end {
			if i := indexByte(b[from:end], c); i >= 0 {
				return from + i
			}
		}
		return end
	}
	if end <= f.at {
		return -1
	}
	lo, up := next(f.at, f.lo), end
	if f.up != f.lo {
		up = next(f.at, f.up)
	}
	for {
		i := min(lo, up)
		if i >= end {
			return -1
		}
		start, same := i-f.at, true
		for j := 0; j < len(f.text) && same; j++ {
			c := b[start+j]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			same = c == f.text[j]
		}
		if same {
			return start
		}
		if i == lo {
			lo = next(i+1, f.lo)
		} else {
			up = next(i+1, f.up)
		}
	}
}

const readChunk = 1 << 20

var chunks = sync.Pool{New: func() any { b := make([]byte, readChunk+256); return &b }}

// FileHolds reports whether a transcript, packed or not, has any of the
// texts in its bytes. What it says of a file it could not read to the end
// is true of the part before the error.
func FileHolds(ctx context.Context, path string, texts []Folded) (bool, error) {
	f, err := OpenTranscript(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	overlap := 0
	for _, t := range texts {
		overlap = max(overlap, len(t.text))
	}
	pooled := chunks.Get().(*[]byte)
	defer chunks.Put(pooled)
	if len(*pooled) < readChunk+overlap {
		*pooled = make([]byte, readChunk+overlap)
	}
	buf := *pooled
	kept := 0
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		// Not io.ReadFull: it gives the end of a file and a packed file
		// that is cut off the same error.
		n, err := 0, error(nil)
		for n < readChunk && err == nil {
			var more int
			more, err = f.Read(buf[kept+n : kept+readChunk])
			n += more
		}
		window := buf[:kept+n]
		for _, t := range texts {
			if t.Index(window) >= 0 {
				return true, nil
			}
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		kept = min(overlap, len(window))
		copy(buf, window[len(window)-kept:])
	}
}
