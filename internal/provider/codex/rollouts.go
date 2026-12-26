package codex

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/thevibeworks/ccx/internal/parser"
)

// rolloutName is rollout-<local time>-<session id>.jsonl, with .zst
// added when Codex has packed it, and _<page id> before that in a page
// (threadPart).
var rolloutName = regexp.MustCompile(`^rollout-\d{4}-\d\d-\d\dT\d\d-\d\d-\d\d-([0-9a-f-]{36})(_[0-9a-f-]{36})?\.jsonl(\.zst)?$`)

// RolloutDirs are the places under a Codex home that hold rollouts, the
// live one first.
func RolloutDirs(home string) []string {
	return []string{filepath.Join(home, sessionsSubdir), filepath.Join(home, archivedSessionsSubdir)}
}

// RolloutFiles lists the rollouts under the given directories, each one
// once: a plain file before its packed copy, then the first directory
// before the others.
func RolloutFiles(dirs ...string) ([]string, error) {
	byName := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil
				}
				return err
			}
			name := parser.PlainName(d.Name())
			if d.IsDir() || !strings.HasSuffix(name, ".jsonl") {
				return nil
			}
			if have, seen := byName[name]; !seen || parser.IsPacked(have) && !parser.IsPacked(path) {
				byName[name] = path
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	files := make([]string, 0, len(byName))
	for _, path := range byName {
		files = append(files, path)
	}
	sort.Strings(files)
	return files, nil
}

// RolloutID is the session id at the end of a rollout's file name, or
// the name itself when it does not have that form.
func RolloutID(path string) string {
	if m := rolloutName.FindStringSubmatch(filepath.Base(path)); m != nil {
		return m[1]
	}
	return strings.TrimSuffix(parser.PlainName(filepath.Base(path)), ".jsonl")
}

// When a person edits an earlier prompt, Codex goes on in a new file, a
// page of the thread: rollout-<time>-<session id>_<page id>.jsonl. Its
// session_meta says how much of which file still stands before it. The
// thread is those parts and then the page; what the old file has after
// the cut was taken back, and is in no session, only in `ccx log`.
type threadPart struct {
	path string
	end  int64 // bytes of the plain text that count; 0 for all
}

// incomplete remembers the pages told of as missing what is before them.
var incomplete sync.Map

// maxThreadParts ends a chain that a damaged file would make endless.
const maxThreadParts = 200

// threadParts lists what a rollout's thread is made of, oldest first. For
// all but pages that is the file itself.
func threadParts(path string) ([]threadPart, error) {
	parts := []threadPart{{path: path}}
	var siblings []string
	for len(parts) < maxThreadParts {
		m := rolloutName.FindStringSubmatch(filepath.Base(parts[0].path))
		if m == nil || m[2] == "" {
			return parts, nil
		}
		base, err := historyBase(parts[0].path)
		if err != nil {
			return nil, err
		}
		if base.ThreadID == "" || base.End <= 0 {
			return parts, nil // the first prompt was edited
		}
		if siblings == nil {
			if siblings, err = threadFiles(path, m[1]); err != nil {
				return nil, err
			}
		}
		i := slices.IndexFunc(siblings, func(p string) bool {
			return strings.HasSuffix(strings.TrimSuffix(parser.PlainName(p), ".jsonl"), base.ThreadID)
		})
		if i < 0 {
			if _, told := incomplete.LoadOrStore(parts[0].path, true); !told {
				fmt.Fprintf(os.Stderr, "warning: %s goes on from %s, which is not here: the session is shown without its beginning\n", filepath.Base(parts[0].path), base.ThreadID)
			}
			return parts, nil
		}
		parts = slices.Insert(parts, 0, threadPart{siblings[i], base.End})
	}
	return nil, fmt.Errorf("%s: more than %d parts", filepath.Base(path), maxThreadParts)
}

type historyBasePayload struct {
	ThreadID string `json:"thread_id"`
	End      int64  `json:"end_byte_offset"`
}

// historyBase reads where a page goes on from, in its first line.
func historyBase(path string) (base historyBasePayload, err error) {
	file, err := parser.OpenTranscript(path)
	if err != nil {
		return base, err
	}
	defer file.Close()
	line, err := bufio.NewReader(io.LimitReader(file, maxScannerBufferBytes)).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return base, err
	}
	var first struct {
		Payload struct {
			HistoryBase historyBasePayload `json:"history_base"`
		} `json:"payload"`
	}
	_ = json.Unmarshal(line, &first) // no session_meta, no base
	return first.Payload.HistoryBase, nil
}

// threadFiles lists the files of one session, wherever in the Codex home
// of path they are.
func threadFiles(path, sessionID string) ([]string, error) {
	home := filepath.Dir(path)
	for dir := home; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if name := filepath.Base(dir); name == sessionsSubdir || name == archivedSessionsSubdir {
			home = filepath.Dir(dir)
			break
		}
	}
	all, err := RolloutFiles(RolloutDirs(home)...)
	return slices.DeleteFunc(all, func(p string) bool { return RolloutID(p) != sessionID }), err
}

// EarlierFiles lists the files a page goes on from, for a search that
// wants to know whether to read the thread at all.
func EarlierFiles(path string) []string {
	parts, _ := threadParts(path) // reading the thread reports the error
	var files []string
	for _, part := range parts {
		if part.path != path {
			files = append(files, part.path)
		}
	}
	return files
}

// openThread opens the lines of a rollout's thread.
func openThread(path string) (io.ReadCloser, error) {
	parts, err := threadParts(path)
	if err != nil {
		return nil, err
	}
	thread := &threadReader{}
	readers := make([]io.Reader, 0, len(parts))
	for _, part := range parts {
		file, err := parser.OpenTranscript(part.path)
		if err != nil {
			thread.Close()
			return nil, err
		}
		thread.files = append(thread.files, file)
		if part.end > 0 {
			readers = append(readers, io.LimitReader(file, part.end))
		} else {
			readers = append(readers, file)
		}
	}
	thread.Reader = io.MultiReader(readers...)
	return thread, nil
}

type threadReader struct {
	io.Reader
	files []io.Closer
}

func (t *threadReader) Close() error {
	var err error
	for _, f := range t.files {
		err = errors.Join(err, f.Close())
	}
	return err
}

// unreadable remembers the rollouts that could not be read, by path, with
// the stamp they had: a list is made again and again, and one damaged
// file is to be read, and told of, once.
var unreadable sync.Map

type fileStamp struct {
	mtime int64
	size  int64
}

func stampOf(info fs.FileInfo) fileStamp { return fileStamp{info.ModTime().UnixNano(), info.Size()} }

func knownUnreadable(path string, info fs.FileInfo) bool {
	stamp, ok := unreadable.Load(path)
	return ok && stamp == stampOf(info)
}

func skipUnreadable(path string, info fs.FileInfo, err error) {
	if old, seen := unreadable.Swap(path, stampOf(info)); !seen || old != stampOf(info) {
		fmt.Fprintf(os.Stderr, "warning: skipping unreadable %s: %v\n", filepath.Base(path), err)
	}
}
