package provider

import (
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// diskCache persists parsed sessions to the filesystem so cold-start
// `ccx web` loads don't re-pay the parse cost for sessions the user
// has already viewed in a previous process. Companion to sessionCache
// (in-memory LRU): memory wins for hot access, disk wins across
// process restarts.
//
// A copy is as large as its transcript and holds the same words, so it is
// kept only where it helps and not for long: sessions that took a while to
// parse, up to diskCacheLimit in all, and none that nobody opened for
// diskCacheAge. Claude Code deletes old transcripts; a copy must not be
// where they live on.
//
// Storage: one gob file per source session, named by sha256(abs path).
// Each file holds a diskCacheEntry with mtime+size metadata so reads
// can cheaply check freshness before deserializing the whole tree.
//
// Failure modes are always graceful: a corrupted file, a write error,
// or a missing cache directory all fall back to live parsing. The
// cache is an optimization, never a correctness layer.
type diskCache struct {
	dir   string
	limit int64

	pruning sync.Mutex
	mu      sync.Mutex // serializes writes to the same cache dir
}

const (
	diskCacheLimit = 1 << 30
	diskCacheAge   = 7 * 24 * time.Hour
	// Reading a copy back is no faster than parsing a small session.
	diskCacheWorth = 300 * time.Millisecond
)

// diskCacheEntry is the gob envelope around a persisted session.
// SourcePath/Mtime/Size are stored in-band so a reader can verify
// freshness without relying on the filename alone. Format carries
// parser.CacheFormatVersion: gob decodes across struct versions
// silently, so mtime+size alone would keep serving a stale parse
// written by an older binary until the source file itself changed.
type diskCacheEntry struct {
	Format     int
	SourcePath string
	Mtime      time.Time
	Size       int64
	Session    *parser.Session
}

func init() {
	// parser.ContentBlock.ToolInput is `any` and commonly holds
	// map[string]any / []any shapes from JSON decode. gob needs these
	// concrete types registered before it'll encode interface values.
	gob.Register(map[string]any{})
	gob.Register([]any{})
}

// newDiskCache opens or creates a persistent session cache rooted at
// dir. Returns an error if dir can't be created or probed — callers
// should treat that as "no disk cache, fall through to memory only".
func newDiskCache(dir string) (*diskCache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// Claude Code keeps transcripts readable by their owner alone, and
	// this is a copy of them. The directory closes what older versions
	// left open in it.
	_ = os.Chmod(dir, 0o700)
	return &diskCache{dir: dir, limit: diskCacheLimit}, nil
}

// prune removes what nobody opened for a while, then the least recently
// opened until the rest is within the limit. Older versions kept a copy of
// every session they read, tens of gigabytes, and to delete that can take a
// while: one prune at a time, and nobody waits for it. A command that ends
// first leaves the rest to the next one.
func (d *diskCache) prune() {
	if !d.pruning.TryLock() {
		return
	}
	defer d.pruning.Unlock()
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		return
	}
	type file struct {
		path string
		size int64
		used time.Time
	}
	var files []file
	var total int64
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		f := file{filepath.Join(d.dir, e.Name()), info.Size(), info.ModTime()}
		if ext := filepath.Ext(f.path); ext != ".gob" && ext != ".tmp" {
			continue // not ours
		}
		if time.Since(f.used) > diskCacheAge {
			_ = os.Remove(f.path)
			continue
		}
		files = append(files, f)
		total += f.size
	}
	sort.Slice(files, func(i, j int) bool { return files[i].used.Before(files[j].used) })
	for _, f := range files {
		if total <= d.limit {
			return
		}
		_ = os.Remove(f.path)
		total -= f.size
	}
}

// cachePathFor returns the gob file path where sourcePath's parsed
// session lives on disk. Uses sha256 of the absolute source path so
// filenames are stable, fixed-length, and collision-resistant.
func (d *diskCache) cachePathFor(sourcePath string) string {
	sum := sha256.Sum256([]byte(sourcePath))
	return filepath.Join(d.dir, hex.EncodeToString(sum[:])+".gob")
}

// get returns the cached session for sourcePath if the on-disk copy
// exists AND its stored mtime+size match the caller-supplied values
// (which should come from os.Stat on the live file). Stale entries
// are deleted on miss so the cache directory eventually sheds old
// content.
func (d *diskCache) get(sourcePath string, mtime time.Time, size int64) (*parser.Session, bool) {
	cp := d.cachePathFor(sourcePath)
	f, err := os.Open(cp)
	if err != nil {
		return nil, false
	}
	defer f.Close()

	var entry diskCacheEntry
	if err := gob.NewDecoder(f).Decode(&entry); err != nil {
		// Corrupt file or schema mismatch (e.g., parser struct changed).
		// Drop it so the next write replaces it with fresh content.
		f.Close()
		_ = os.Remove(cp)
		return nil, false
	}

	if entry.Format != parser.CacheFormatVersion || !entry.Mtime.Equal(mtime) || entry.Size != size {
		f.Close()
		_ = os.Remove(cp)
		return nil, false
	}
	if entry.Session != nil && !entry.Session.Models.Current() {
		return nil, false // its costs were worked out with other prices
	}
	now := time.Now()
	_ = os.Chtimes(cp, now, now) // for prune: this one is in use
	return entry.Session, true
}

// put persists a parsed session to disk. Uses a tmp-then-rename write
// so a crash mid-write can't leave a half-encoded file behind. Errors
// are swallowed — a failed write just means the next read will miss
// and re-parse (correct, if slower).
func (d *diskCache) put(sourcePath string, sess *parser.Session, mtime time.Time, size int64) {
	if sess == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	cp := d.cachePathFor(sourcePath)
	tmp := cp + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	entry := diskCacheEntry{
		Format:     parser.CacheFormatVersion,
		SourcePath: sourcePath,
		Mtime:      mtime,
		Size:       size,
		Session:    sess,
	}
	if err := gob.NewEncoder(f).Encode(&entry); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return
	}
	// Atomic replace — readers see either the old file or the new one,
	// never a partial write.
	_ = os.Rename(tmp, cp)
	d.prune()
}

// clear removes every entry in the cache directory. Used by tests and
// the (future) `ccx cache clear` command.
func (d *diskCache) clear() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	entries, err := os.ReadDir(d.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		_ = os.Remove(filepath.Join(d.dir, e.Name()))
	}
	return nil
}

// size reports the current entry count. Used by tests.
func (d *diskCache) countEntries() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	entries, err := os.ReadDir(d.dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".gob" {
			n++
		}
	}
	return n
}
