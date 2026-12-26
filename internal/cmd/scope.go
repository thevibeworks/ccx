package cmd

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
)

func currentWorkspaceQuery() (catalog.SessionQuery, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return catalog.SessionQuery{}, fmt.Errorf("failed to get current directory: %w", err)
	}
	return catalog.SessionQuery{
		Scope:         catalog.ScopeWorkspace,
		WorkspacePath: cwd,
	}, nil
}

func allSessionsQuery() catalog.SessionQuery {
	return catalog.SessionQuery{Scope: catalog.ScopeAll}
}

// uuidIn finds a session id in whatever was pasted: a file name, a
// codex:// or ccx web link, a line of text.
var uuidIn = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)

// parseSessionArg reads SESSION as a user gives it: an id or its start,
// @N, PROJECT:ID, or a text with a session's UUID in it. Ids are unique,
// so what surrounds a UUID is not needed.
func parseSessionArg(arg string) (project, session string) {
	arg = strings.TrimSpace(arg)
	link := strings.Contains(arg, "://") || strings.ContainsAny(arg, " \t\n")
	if id := uuidIn.FindString(arg); id != "" && (link || !strings.HasSuffix(arg, ":"+id)) {
		return "", strings.ToLower(id)
	}
	if name, id, ok := strings.Cut(arg, ":"); ok && !link {
		return name, id
	}
	return "", arg
}

// idStart is what can begin a session id, long enough to be worth a look
// at the file names.
var idStart = regexp.MustCompile(`^[0-9a-f]{4,8}(-[0-9a-f-]*)?$`)

// sessionByFileName finds the one transcript an id names. nil means the
// names do not settle it (none, or several) and the sessions have to be
// listed, which on a cold cache reads every transcript there is.
func sessionByFileName(backend provider.Backend, id string) (*parser.Session, error) {
	finder, ok := backend.(provider.FileFinder)
	if id = strings.ToLower(id); !ok || !idStart.MatchString(id) {
		return nil, nil
	}
	var readable, packed []parser.SessionFile
	for _, file := range finder.FindSessionFiles(id) {
		if file.Compressed {
			packed = append(packed, file)
		} else {
			readable = append(readable, file)
		}
	}
	switch {
	case len(readable) == 1:
		return backend.ParseSession(readable[0].Path)
	case len(readable) == 0 && len(packed) == 1:
		return nil, fmt.Errorf("session %s is there, but Codex has compressed it and ccx cannot read .zst yet: %s", packed[0].ID, packed[0].Path)
	}
	return nil, nil
}

// sessionFor is the session a command was asked about: the one in args, or
// the latest of the project, of this folder, or of all.
func sessionFor(backend provider.Backend, args []string, project string, all bool) (*parser.Session, error) {
	if len(args) == 0 && project == "" {
		return latestSession(backend, all)
	}
	id := "@1"
	if len(args) > 0 {
		var named string
		if named, id = parseSessionArg(args[0]); project == "" {
			project = named
		}
	}
	query, err := sessionLookupQuery(project, all)
	if err != nil {
		return nil, err
	}
	return resolveSessionInQuery(backend, query, id)
}

func resolveSessionInQuery(backend provider.Backend, query catalog.SessionQuery, sessionID string) (*parser.Session, error) {
	if session, err := sessionInRow(backend, query, sessionID); session != nil || err != nil {
		return session, err
	}
	if query.Scope != catalog.ScopeProject {
		if session, err := sessionByFileName(backend, sessionID); session != nil || err != nil {
			return session, err
		}
	}
	sessions, err := backend.ListSessions(query.WithoutLimit())
	if err != nil {
		return nil, err
	}
	session, err := findSessionByIDDescribed(sessions, sessionID)
	if err != nil {
		return nil, err
	}
	if session != nil {
		return session, nil
	}

	// Session IDs are globally unique, so a miss in the default
	// workspace scope widens to all projects before giving up. An
	// explicit -p scope is respected: report the miss instead.
	switch query.Scope {
	case catalog.ScopeWorkspace:
		allSessions, err := backend.ListSessions(allSessionsQuery().WithoutLimit())
		if err != nil {
			return nil, err
		}
		session, err = findSessionByIDDescribed(allSessions, sessionID)
		if err != nil {
			return nil, err
		}
		if session != nil {
			return session, nil
		}
		return nil, fmt.Errorf("session %q not found in any project", sessionID)
	case catalog.ScopeProject:
		// A named project is where to look, --all or not; say where the
		// session is instead of advising a flag that may be there already.
		all, err := backend.ListSessions(allSessionsQuery().WithoutLimit())
		if err == nil {
			if other, err := catalog.FindSessionByID(all, sessionID); err == nil && other != nil {
				return nil, fmt.Errorf("session %q is not in project %q but in %q; give the id alone", sessionID, query.ProjectName, other.ProjectName)
			}
		}
		return nil, fmt.Errorf("session %q not found in project %q, nor in any other", sessionID, query.ProjectName)
	default:
		return nil, fmt.Errorf("session %q not found in any project", sessionID)
	}
}

func findSessionByIDDescribed(sessions []*parser.Session, sessionID string) (*parser.Session, error) {
	session, err := catalog.FindSessionByID(sessions, sessionID)
	if err == nil {
		return session, nil
	}
	var ambiguous *catalog.AmbiguousSessionError
	if errors.As(err, &ambiguous) {
		return nil, describeAmbiguousSession(ambiguous)
	}
	return nil, err
}

func describeAmbiguousSession(err *catalog.AmbiguousSessionError) error {
	if err == nil {
		return nil
	}
	var details []string
	for _, session := range err.Matches {
		if session == nil {
			continue
		}
		if session.ProjectName != "" {
			details = append(details, fmt.Sprintf("%s:%s", session.ProjectName, session.ID))
			continue
		}
		details = append(details, session.ID)
	}
	if len(details) == 0 {
		return err
	}
	return fmt.Errorf("%w: %s", err, strings.Join(details, ", "))
}
