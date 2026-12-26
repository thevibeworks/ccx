package web

import (
	"context"
	"os"
	"slices"
	"sync"

	"github.com/thevibeworks/ccx/internal/parser"
)

// What searches share: the room they parse in, and the answers to the last
// few of them.

// searchRoom bounds the transcripts that are parsed at one time, by their
// size on disk and over all searches. A session larger than all of it is
// read alone. What a parse keeps is a fraction of its transcript: on a store
// of 20 GB the server stayed under 400 MB for any one query, and under 900
// for three at once.
var searchRoom = newRoom(1 << 30)

type room struct {
	size  int64
	turn  chan struct{} // held by the one that waits for space, so nobody waits with half of what it needs
	freed chan struct{}
	mu    sync.Mutex
	used  int64
}

func newRoom(size int64) *room {
	return &room{size: size, turn: make(chan struct{}, 1), freed: make(chan struct{}, 1)}
}

// take waits until n bytes are free. done gives them back.
func (r *room) take(ctx context.Context, n int64) (done func(), err error) {
	n = min(n, r.size)
	select {
	case r.turn <- struct{}{}:
		defer func() { <-r.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	for {
		r.mu.Lock()
		if r.used+n <= r.size {
			r.used += n
			r.mu.Unlock()
			return func() {
				r.mu.Lock()
				r.used -= n
				r.mu.Unlock()
				select {
				case r.freed <- struct{}{}:
				default:
				}
			}, nil
		}
		r.mu.Unlock()
		select {
		case <-r.freed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// answers remembers what the last searches found in each session, so that
// going back to the results, or on after a pause, reads only the sessions
// that changed. Each answer carries the stamp of the files it is from.
var answers answerCache

const answersKept = 6 // queries

type answer struct {
	stamp fileStamp
	hits  []hit
	total int
}

type fileStamp struct {
	files  int
	size   int64
	newest int64
}

// packedRatio is how many times larger a packed transcript is taken to be
// when it is read. Over a store of 1,484 of them it was 2.
const packedRatio = 3

func stampFiles(files []string) fileStamp {
	stamp := fileStamp{files: len(files)}
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		size := info.Size()
		if parser.IsPacked(f) {
			size *= packedRatio
		}
		stamp.size += size
		stamp.newest = max(stamp.newest, info.ModTime().UnixNano())
	}
	return stamp
}

type answerCache struct {
	mu      sync.Mutex
	queries []*queryAnswers // the last used first
}

type queryAnswers struct {
	query    string
	sessions map[string]answer
}

func (c *answerCache) of(query string) *queryAnswers {
	i := slices.IndexFunc(c.queries, func(q *queryAnswers) bool { return q.query == query })
	if i < 0 {
		c.queries = append(c.queries, &queryAnswers{query, map[string]answer{}})
		i = len(c.queries) - 1
	}
	q := c.queries[i]
	copy(c.queries[1:i+1], c.queries[:i])
	c.queries[0] = q
	if len(c.queries) > answersKept {
		c.queries[answersKept] = nil
		c.queries = c.queries[:answersKept]
	}
	return q
}

func (c *answerCache) get(query, path string, stamp fileStamp) (answer, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.of(query).sessions[path]
	return a, ok && a.stamp == stamp
}

func (c *answerCache) put(query, path string, a answer) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.of(query).sessions[path] = a
}
