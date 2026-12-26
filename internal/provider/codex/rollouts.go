package codex

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/thevibeworks/ccx/internal/parser"
)

// rolloutName is rollout-<local time>-<session id>.jsonl, with .zst
// added when Codex has packed it.
var rolloutName = regexp.MustCompile(`^rollout-\d{4}-\d\d-\d\dT\d\d-\d\d-\d\d-([0-9a-f-]{36})\.jsonl(\.zst)?$`)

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
