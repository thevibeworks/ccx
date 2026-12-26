package catalog

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/parser"
)

type SessionScope string

const (
	ScopeAll       SessionScope = "all"
	ScopeWorkspace SessionScope = "workspace"
	ScopeProject   SessionScope = "project"
)

type SessionSort string

const (
	SortTime     SessionSort = "time"
	SortMessages SessionSort = "messages"
	SortPrompts  SessionSort = "prompts"
	SortTokens   SessionSort = "tokens"
	SortCost     SessionSort = "cost"
)

type SessionQuery struct {
	Scope         SessionScope
	WorkspacePath string
	ProjectName   string
	Filter        config.SessionFilter
	Sort          SessionSort
	Limit         int
	// FoldReviews takes review runs out of the list and counts them on
	// the session they reviewed. For lists a person reads; looking up an
	// id must see every session.
	FoldReviews bool
}

// FoldReviews removes the sessions that reviewed another one in the list
// and counts them there (Stats.Reviews). A review whose session is not
// in the list keeps its row.
func FoldReviews(sessions []*parser.Session) []*parser.Session {
	byID := map[string]*parser.Session{}
	for _, s := range sessions {
		byID[s.ID] = s
	}
	kept := make([]*parser.Session, 0, len(sessions))
	for _, s := range sessions {
		if reviewed := byID[s.ReviewOf]; s.ReviewOf != "" && reviewed != nil && reviewed != s {
			reviewed.Stats.Reviews++
			continue
		}
		kept = append(kept, s)
	}
	return kept
}

func (q SessionQuery) WithoutLimit() SessionQuery {
	q.Limit = 0
	return q
}

func (q SessionQuery) WithoutProviderFilter() SessionQuery {
	q.Filter.Provider = ""
	return q
}

func ApplySessionQuery(projects []*parser.Project, q SessionQuery) []*parser.Session {
	var sessions []*parser.Session
	for _, project := range projects {
		if project == nil || !projectMatchesScope(project, q) {
			continue
		}
		for _, session := range project.Sessions {
			if session == nil {
				continue
			}
			if q.Scope == ScopeWorkspace && !sessionMatchesWorkspace(project, session, q.WorkspacePath) {
				continue
			}
			if session.ProjectName == "" {
				session.ProjectName = project.Name
			}
			if !q.Filter.IsEmpty() && !q.Filter.Match(session) {
				continue
			}
			sessions = append(sessions, session)
		}
	}
	if q.FoldReviews {
		sessions = FoldReviews(sessions)
	}
	SortSessions(sessions, q.Sort)
	if q.Limit > 0 && len(sessions) > q.Limit {
		sessions = sessions[:q.Limit]
	}
	return sessions
}

func SortSessions(sessions []*parser.Session, sortBy SessionSort) {
	switch sortBy {
	case SortMessages:
		sort.SliceStable(sessions, func(i, j int) bool {
			return sessions[i].Stats.MessageCount > sessions[j].Stats.MessageCount
		})
	case SortPrompts:
		// Human-turn count: raw message counts are inflated by tool
		// results and harness noise; user prompts are the real signal.
		sort.SliceStable(sessions, func(i, j int) bool {
			return sessions[i].Stats.UserPrompts > sessions[j].Stats.UserPrompts
		})
	case SortTokens:
		// Input+output only, matching what the UIs display; cache
		// tokens would double-count long sessions.
		sort.SliceStable(sessions, func(i, j int) bool {
			return sessions[i].Stats.InputTokens+sessions[i].Stats.OutputTokens >
				sessions[j].Stats.InputTokens+sessions[j].Stats.OutputTokens
		})
	case SortCost:
		sort.SliceStable(sessions, func(i, j int) bool {
			return sessions[i].Stats.AllIn().CostUSD > sessions[j].Stats.AllIn().CostUSD
		})
	default:
		sort.SliceStable(sessions, func(i, j int) bool {
			return sessions[i].EndTime.After(sessions[j].EndTime)
		})
	}
}

func ValidateSessionSort(sortBy SessionSort) error {
	switch sortBy {
	case "", SortTime, SortMessages, SortPrompts, SortTokens, SortCost:
		return nil
	default:
		return fmt.Errorf("invalid sort %q (want time, messages, prompts, tokens, or cost)", sortBy)
	}
}

func projectMatchesScope(project *parser.Project, q SessionQuery) bool {
	switch q.Scope {
	case ScopeProject:
		return ProjectMatchesName(project, q.ProjectName)
	case ScopeWorkspace:
		return ProjectMatchesWorkspace(project, q.WorkspacePath)
	default:
		return true
	}
}

func sessionMatchesWorkspace(project *parser.Project, session *parser.Session, workspacePath string) bool {
	canonical := parser.CanonicalizeWorkspacePath(workspacePath)
	if canonical == "" || session == nil {
		return false
	}
	if strings.TrimSpace(session.CWD) != "" {
		return parser.CanonicalizeWorkspacePath(session.CWD) == canonical
	}
	return ProjectMatchesWorkspace(project, workspacePath)
}

func ProjectMatchesName(project *parser.Project, name string) bool {
	if project == nil {
		return false
	}
	query := strings.ToLower(strings.TrimSpace(name))
	if query == "" {
		return false
	}
	nameLower := strings.ToLower(project.Name)
	encodedLower := strings.ToLower(project.EncodedName)
	pathLower := strings.ToLower(project.Path)
	if nameLower == query || encodedLower == query || pathLower == query {
		return true
	}
	canonicalQuery := parser.CanonicalizeWorkspacePath(name)
	if canonicalQuery != "" {
		if parser.CanonicalizeWorkspacePath(project.Path) == canonicalQuery {
			return true
		}
		for _, session := range project.Sessions {
			if session != nil && parser.CanonicalizeWorkspacePath(session.CWD) == canonicalQuery {
				return true
			}
		}
	}
	if strings.Contains(nameLower, query) || strings.Contains(pathLower, query) {
		return true
	}
	// Slug-normalized fallback: claude-code encodes every
	// non-alphanumeric as '-', so a directory named
	// "260715_ccx-session-watch" must find the project slug
	// "260715-ccx-session-watch" without the user guessing the
	// mapping.
	slugQuery := SlugifyProjectQuery(name)
	if slugQuery == "" {
		return false
	}
	return strings.Contains(SlugifyProjectQuery(project.Name), slugQuery) ||
		strings.Contains(SlugifyProjectQuery(project.Path), slugQuery)
}

// FindProjects returns the projects a name means: those that are called
// that, else the first that contains it.
func FindProjects(projects []*parser.Project, name string) []*parser.Project {
	if found := ProjectsNamed(projects, name); len(found) > 0 {
		return found
	}
	return ProjectsContaining(projects, name)
}

// ProjectsNamed returns the projects called name: the one whose encoded
// path it is, else every one with that display name or directory name,
// which several can share.
func ProjectsNamed(projects []*parser.Project, name string) []*parser.Project {
	query := strings.ToLower(strings.TrimSpace(name))
	if query == "" {
		return nil
	}
	var byName, byDir []*parser.Project
	for _, p := range projects {
		switch {
		case p == nil:
		case strings.ToLower(p.EncodedName) == query:
			return []*parser.Project{p}
		case strings.ToLower(p.Name) == query:
			byName = append(byName, p)
		case p.Path != "" && strings.ToLower(filepath.Base(p.Path)) == query:
			byDir = append(byDir, p)
		}
	}
	return append(byName, byDir...)
}

// ProjectsContaining returns the first project with name somewhere in its
// name or path: what a person types when they do not know the whole.
func ProjectsContaining(projects []*parser.Project, name string) []*parser.Project {
	query := strings.ToLower(strings.TrimSpace(name))
	if query == "" {
		return nil
	}
	for _, p := range projects {
		if p != nil && (strings.Contains(strings.ToLower(p.Name), query) || strings.Contains(strings.ToLower(p.Path), query)) {
			return []*parser.Project{p}
		}
	}
	return nil
}

// SlugifyProjectQuery folds a name or path onto claude-code's project
// slug alphabet (every non-alphanumeric run becomes '-'), lowercased,
// so lookups survive the _ vs - vs / differences between directory
// names and encoded project slugs. Returns "" when nothing
// alphanumeric remains.
func SlugifyProjectQuery(s string) string {
	slug := nonAlnumRun.ReplaceAllString(strings.ToLower(strings.TrimSpace(s)), "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		return ""
	}
	return slug
}

var nonAlnumRun = regexp.MustCompile(`[^a-z0-9]+`)

func ProjectMatchesWorkspace(project *parser.Project, workspacePath string) bool {
	if project == nil {
		return false
	}
	canonical := parser.CanonicalizeWorkspacePath(workspacePath)
	if canonical == "" {
		return false
	}
	if parser.CanonicalizeWorkspacePath(project.Path) == canonical {
		return true
	}
	if project.EncodedName != "" && parser.CanonicalizeWorkspacePath(parser.DecodePath(project.EncodedName)) == canonical {
		return true
	}
	for _, session := range project.Sessions {
		if session == nil {
			continue
		}
		if parser.CanonicalizeWorkspacePath(session.CWD) == canonical {
			return true
		}
	}
	return false
}

type AmbiguousSessionError struct {
	Query   string
	Matches []*parser.Session
}

func (e *AmbiguousSessionError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("ambiguous session %q matched %d sessions", e.Query, len(e.Matches))
}

func FindSessionByID(sessions []*parser.Session, query string) (*parser.Session, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}

	var exact []*parser.Session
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

	var prefixed []*parser.Session
	for _, session := range sessions {
		if session != nil && strings.HasPrefix(session.ID, query) {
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
