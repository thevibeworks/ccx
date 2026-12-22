package parser

import (
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// A cold discovery pass reads every session file on disk: 14 GB on the
// store this was measured against, 44 seconds one file at a time.
// WarmMeta does the same reads a few at a time and reports progress, so
// a caller that has a screen can say how far along it is.

var scanDone, scanTotal atomic.Int64

// ScanProgress reports the files read and the files to read in the
// discovery scan running now. Both are 0 when nothing is being scanned.
func ScanProgress() (done, total int) {
	return int(scanDone.Load()), int(scanTotal.Load())
}

// scanWorkers leaves half the machine to the agents whose sessions are
// being read, and stops at 8: past that the disk is the limit.
func scanWorkers() int {
	return max(1, min(8, runtime.NumCPU()/2))
}

// scanFlushEvery bounds the work lost when a cold scan is interrupted.
const scanFlushEvery = 5 * time.Second

// WarmMeta fills the metadata cache for the files it does not hold yet.
// parse returns the session and whether the result may be cached (a nil
// session with true records "nothing listable here"). Discovery then
// runs as before and finds every file cached.
func WarmMeta(files []string, parse func(file string) (*Session, bool)) {
	type job struct {
		path  string
		mtime time.Time
		size  int64
	}
	var jobs []job
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		if _, hit := MetaLookup(file, info.ModTime(), info.Size()); hit {
			continue
		}
		jobs = append(jobs, job{file, info.ModTime(), info.Size()})
	}
	if len(jobs) == 0 {
		return
	}
	// Largest first, so the pass does not end waiting on one big file.
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].size > jobs[j].size })

	scanTotal.Add(int64(len(jobs)))
	defer func() {
		scanTotal.Add(-int64(len(jobs)))
		scanDone.Add(-int64(len(jobs)))
	}()

	queue := make(chan job)
	var wg sync.WaitGroup
	for range min(scanWorkers(), len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range queue {
				if session, ok := parse(j.path); ok {
					MetaStore(j.path, j.mtime, j.size, session)
				}
				scanDone.Add(1)
			}
		}()
	}
	lastFlush := time.Now()
	for _, j := range jobs {
		queue <- j
		if time.Since(lastFlush) > scanFlushEvery {
			FlushMetaCache()
			lastFlush = time.Now()
		}
	}
	close(queue)
	wg.Wait()
	FlushMetaCache()
}
