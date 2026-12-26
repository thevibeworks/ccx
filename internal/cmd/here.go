package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
)

// place is where the sessions of a list worked. An empty path is everywhere.
type place struct {
	path string
	here bool // the folder ccx runs in
}

// sessionsHere lists the sessions a person means who names none: those of
// this folder, or of the nearest folder above that has any, or all there
// are. Every command that can do without a SESSION goes through it.
func sessionsHere(backend sessionLister, query catalog.SessionQuery) ([]*parser.Session, place, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, place{}, fmt.Errorf("failed to get current directory: %w", err)
	}
	query.Scope, query.WorkspacePath = catalog.ScopeWorkspace, cwd
	sessions, err := backend.ListSessions(query)
	if err != nil || len(sessions) > 0 {
		return sessions, place{path: cwd, here: true}, err
	}
	limit := query.Limit
	query = query.WithoutLimit()
	query.Scope, query.WorkspacePath = catalog.ScopeAll, ""
	all, err := backend.ListSessions(query)
	if err != nil {
		return nil, place{}, err
	}
	found, root := sessionsAbove(all, cwd)
	if root == "" {
		found = all
	}
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	return found, place{path: root}, nil
}

// sessionsAbove picks, from all sessions, those of the nearest folder above
// start that has any.
func sessionsAbove(all []*parser.Session, start string) (found []*parser.Session, root string) {
	byFolder := map[string][]*parser.Session{}
	for _, s := range all {
		if s.CWD != "" {
			folder := parser.CanonicalizeWorkspacePath(s.CWD)
			byFolder[folder] = append(byFolder[folder], s)
		}
	}
	for dir := filepath.Clean(start); dir != filepath.Dir(dir); {
		dir = filepath.Dir(dir)
		if list := byFolder[parser.CanonicalizeWorkspacePath(dir)]; len(list) > 0 {
			return list, dir
		}
	}
	return nil, ""
}

// latestSession is the session a command works on when none is named. It
// says so when that session is not of this folder.
func latestSession(backend provider.Backend, all bool) (*parser.Session, error) {
	query := catalog.SessionQuery{Scope: catalog.ScopeAll, Sort: catalog.SortTime, Limit: 1,
		FoldReviews: true} // the latest work, not the reviewer's look at it
	var sessions []*parser.Session
	var err error
	at := place{here: true}
	if all {
		sessions, err = backend.ListSessions(query)
	} else {
		sessions, at, err = sessionsHere(backend, query)
	}
	if err != nil {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("%s", nothingYet(backend.Homes()))
	}
	switch {
	case at.here:
	case at.path != "":
		fmt.Fprintf(os.Stderr, "no sessions in this folder; the latest of %s\n", tilde(at.path))
	default:
		fmt.Fprintf(os.Stderr, "no sessions in this folder; the latest of all, from %s\n", projectOf(sessions[0]))
	}
	return sessions[0], nil
}

// nothingYet is what ccx says where no agent has left a session.
func nothingYet(homes []string) string {
	var b strings.Builder
	b.WriteString("no sessions yet. These are the folders ccx reads:\n")
	for _, home := range homes {
		state := "no sessions in it"
		if _, err := os.Stat(home); err != nil {
			state = "not there"
		}
		fmt.Fprintf(&b, "  %-24s %s\n", tilde(home), state)
	}
	b.WriteString("Kept somewhere else? --claude-home, --codex-home and --grok-home take a folder.")
	return b.String()
}

// rowArg is a row of the list: 1, or @1 as ccx has always taken it.
var rowArg = regexp.MustCompile(`^@?([0-9]{1,3})$`)

// sessionInRow finds the session a row number stands for, counting the rows
// as the list prints them. nil means the text can still be an id.
func sessionInRow(backend provider.Backend, query catalog.SessionQuery, arg string) (*parser.Session, error) {
	m := rowArg.FindStringSubmatch(arg)
	if m == nil {
		if strings.HasPrefix(arg, "@") {
			return nil, fmt.Errorf("%q is no row of the list: @1 is the first", arg)
		}
		return nil, nil
	}
	n, _ := strconv.Atoi(m[1])
	query = query.WithoutLimit()
	query.Sort, query.FoldReviews = catalog.SortTime, true
	var sessions []*parser.Session
	var err error
	if query.Scope == catalog.ScopeWorkspace {
		sessions, _, err = sessionsHere(backend, query)
	} else {
		sessions, err = backend.ListSessions(query)
	}
	if err != nil {
		return nil, err
	}
	if n >= 1 && n <= len(sessions) {
		return sessions[n-1], nil
	}
	if strings.HasPrefix(arg, "@") || n == 0 {
		return nil, fmt.Errorf("there is no row %d: the list has %d", n, len(sessions))
	}
	return nil, nil
}
