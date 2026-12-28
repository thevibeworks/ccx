package parser

import (
	"fmt"
	"strings"
)

// AmbiguousSessionError says that the start of an id fits several sessions.
// Codex ids begin with the time, so sessions started in the same minute share
// their first eight characters. Picking one of them opens the wrong session.
type AmbiguousSessionError struct {
	Query   string
	Matches []*Session
}

func (e *AmbiguousSessionError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("ambiguous session %q matched %d sessions", e.Query, len(e.Matches))
}

// FindSessionByID finds the session an id names: the exact id, or a start that
// only one session has, in capitals or not. It never picks among several. nil
// means none.
func FindSessionByID(sessions []*Session, query string) (*Session, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	var exact []*Session
	for _, session := range sessions {
		if session != nil && session.ID == query {
			exact = append(exact, session)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return nil, &AmbiguousSessionError{Query: query, Matches: exact}
	}

	var prefixed []*Session
	for _, session := range sessions {
		if session != nil && IDStarts(session.ID, query) {
			prefixed = append(prefixed, session)
		}
	}
	if len(prefixed) == 1 {
		return prefixed[0], nil
	}
	if len(prefixed) > 1 {
		return nil, &AmbiguousSessionError{Query: query, Matches: prefixed}
	}
	return nil, nil
}

// IDStarts reports whether an id begins like that, in capitals or not.
func IDStarts(id, start string) bool {
	return len(id) >= len(start) && strings.EqualFold(id[:len(start)], start)
}
