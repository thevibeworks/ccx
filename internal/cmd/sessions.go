package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/insight"
	"github.com/thevibeworks/ccx/internal/launches"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
	"github.com/thevibeworks/ccx/internal/redact"
)

var sessionsCmd = &cobra.Command{
	Use:     "sessions [project]",
	Aliases: []string{"session", "sess", "s"},
	Short:   "List sessions",
	Long: `List sessions from the selected provider.

If PROJECT is specified, show sessions for that project only.
Otherwise, show recent sessions for the current workspace.
Use --all to show recent sessions across all projects.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runSessions,
}

var (
	sessionsSort     string
	sessionsLimit    int
	sessionsJSON     bool
	sessionsProvider string
	sessionsSearch   string
	sessionsAfter    string
	sessionsBefore   string
	sessionsScope    string
	sessionsTZ       string
	sessionsModel    string
	sessionsAll      bool
	sessionsGoal     string
	sessionsReviews  bool
)

func init() {
	sessionsCmd.Flags().StringVar(&sessionsSort, "sort", "time", "sort by: time, messages, prompts, tokens, cost")
	sessionsCmd.Flags().IntVarP(&sessionsLimit, "limit", "n", 20, "limit number of sessions (0 = no limit)")
	sessionsCmd.Flags().BoolVar(&sessionsJSON, "json", false, "output as JSON")
	sessionsCmd.Flags().StringVarP(&sessionsProvider, "provider", "p", "", "filter by provider: cc, cx, gx, all")
	sessionsCmd.Flags().StringVarP(&sessionsSearch, "search", "s", "", "search in session summaries")
	sessionsCmd.Flags().StringVar(&sessionsAfter, "after", "", "sessions after date (YYYY-MM-DD)")
	sessionsCmd.Flags().StringVar(&sessionsBefore, "before", "", "sessions before date (YYYY-MM-DD)")
	sessionsCmd.Flags().StringVar(&sessionsScope, "scope", "", "calendar scope: today, yesterday, week, month, quarter, year")
	sessionsCmd.Flags().StringVar(&sessionsTZ, "tz", "local", "timezone for --scope/--after/--before: IANA name, UTC, local, or offset like +8")
	sessionsCmd.Flags().StringVar(&sessionsModel, "model", "", "filter by model name substring")
	sessionsCmd.Flags().BoolVar(&sessionsAll, "all", false, "list sessions across all projects")
	sessionsCmd.Flags().BoolVar(&sessionsReviews, "reviews", false, "list Codex's own review runs too, instead of counting them on the session they reviewed (--json always lists them)")
	sessionsCmd.Flags().StringVar(&sessionsGoal, "goal", "", "filter by launch-receipt goal slug (deva --goal)")
}

func runSessions(cmd *cobra.Command, args []string) error {
	backend := provider.Default()

	loc, err := insight.LoadLocation(sessionsTZ)
	if err != nil {
		return fmt.Errorf("invalid --tz %q: %w", sessionsTZ, err)
	}
	after, err := config.ParseDateInLocation(sessionsAfter, loc)
	if err != nil {
		return fmt.Errorf("invalid --after date: %w", err)
	}
	before, err := config.ParseBeforeDateInLocation(sessionsBefore, loc)
	if err != nil {
		return fmt.Errorf("invalid --before date: %w", err)
	}
	if sessionsScope != "" {
		if sessionsAfter != "" || sessionsBefore != "" {
			return fmt.Errorf("--scope cannot be combined with --after or --before")
		}
		scope, err := insight.ParseScope(sessionsScope)
		if err != nil {
			return err
		}
		after, before, _ = insight.ScopeWindow(scope, time.Now(), loc)
	}
	filter := config.SessionFilter{
		Provider: config.NormalizeProvider(sessionsProvider),
		After:    after,
		Before:   before,
		Query:    sessionsSearch,
		Model:    sessionsModel,
	}

	query := catalog.SessionQuery{
		Filter:      filter,
		Sort:        catalog.SessionSort(sessionsSort),
		Limit:       sessionsLimit,
		FoldReviews: !sessionsReviews && !sessionsJSON,
	}
	if err := catalog.ValidateSessionSort(query.Sort); err != nil {
		return err
	}
	var projectName string
	if len(args) > 0 {
		projectName = args[0]
		query.Scope = catalog.ScopeProject
		query.ProjectName = projectName
	} else if sessionsAll {
		query.Scope = catalog.ScopeAll
	} else {
		current, err := currentWorkspaceQuery()
		if err != nil {
			return err
		}
		query.Scope = current.Scope
		query.WorkspacePath = current.WorkspacePath
	}

	sessions, err := backend.ListSessions(query)
	if err != nil {
		return fmt.Errorf("failed to list sessions: %w", err)
	}

	receipts := launches.Load()
	if sessionsGoal != "" {
		matched := sessions[:0]
		for _, s := range sessions {
			if receipts.GoalFor(s.CWD, s.StartTime) == sessionsGoal {
				matched = append(matched, s)
			}
		}
		sessions = matched
	}
	if len(sessions) == 0 {
		// Sessions are keyed by exact session cwd, so a query one
		// level below the real workspace root would dead-end here.
		// Walk up parent directories before giving up.
		start := walkStartPath(query, projectName)
		if start != "" {
			if recovered, root := sessionsFromParents(backend, query, start); len(recovered) > 0 {
				fmt.Fprintf(os.Stderr, "note: no sessions keyed at %s; showing workspace %s\n", start, root)
				sessions = recovered
			}
		}
	}
	if len(sessions) == 0 {
		if projectName != "" {
			fmt.Printf("No sessions found for %q.\n", projectName)
			suggestClosestProjects(backend, projectName)
		} else {
			fmt.Println("No sessions found.")
		}
		fmt.Fprintln(os.Stderr, "hint: `ccx projects` lists project slugs and paths; `ccx sessions --all` spans all projects")
		return nil
	}

	counts := redact.Counts{}
	for _, s := range sessions {
		s.Title, s.Summary = redactor().Text(s.Title), redactor().Text(s.Summary)
		counts.Add(s.Title + "\n" + s.Summary)
	}
	defer noteRedacted(counts)
	if sessionsJSON {
		return printSessionsJSON(sessions, receipts)
	}

	return printSessionsTable(sessions, projectName == "" && sessionsAll, query.Sort)
}

// walkStartPath decides where a parent-directory walk starts after a
// zero-hit query: the workspace path for a bare invocation, or a
// path-like project argument (absolute, contains a separator, or an
// existing local directory). A plain project slug never walks.
func walkStartPath(query catalog.SessionQuery, projectName string) string {
	if projectName == "" {
		if query.Scope == catalog.ScopeWorkspace {
			return query.WorkspacePath
		}
		return ""
	}
	pathLike := filepath.IsAbs(projectName) || strings.ContainsRune(projectName, filepath.Separator)
	if !pathLike {
		info, err := os.Stat(projectName)
		if err != nil || !info.IsDir() {
			return ""
		}
	}
	abs, err := filepath.Abs(projectName)
	if err != nil {
		return ""
	}
	return abs
}

// sessionLister is the slice of provider.Backend the zero-hit
// recovery needs; narrowed so tests can stub it.
type sessionLister interface {
	ListSessions(query catalog.SessionQuery) ([]*parser.Session, error)
}

// projectDiscoverer is the slice of provider.Backend the slug
// suggestions need; narrowed so tests can stub it.
type projectDiscoverer interface {
	DiscoverProjects() ([]*parser.Project, error)
}

// sessionsFromParents retries the session query at each ancestor of
// start, nearest first, until the filesystem root. Returns the
// sessions plus the ancestor that matched.
func sessionsFromParents(backend sessionLister, base catalog.SessionQuery, start string) ([]*parser.Session, string) {
	for dir := filepath.Dir(filepath.Clean(start)); ; dir = filepath.Dir(dir) {
		q := base
		q.Scope = catalog.ScopeWorkspace
		q.ProjectName = ""
		q.WorkspacePath = dir
		sessions, err := backend.ListSessions(q)
		if err == nil && len(sessions) > 0 {
			return sessions, dir
		}
		if dir == filepath.Dir(dir) {
			return nil, ""
		}
	}
}

// suggestClosestProjects prints up to three project slugs sharing a
// token with the query, so a near-miss doesn't dead-end in a guessing
// game against `ccx projects`.
func suggestClosestProjects(backend projectDiscoverer, name string) {
	projects, err := backend.DiscoverProjects()
	if err != nil {
		return
	}
	base := catalog.SlugifyProjectQuery(filepath.Base(name))
	if base == "" {
		return
	}
	tokens := strings.Split(base, "-")
	type scored struct {
		name  string
		score int
	}
	var candidates []scored
	for _, p := range projects {
		if p == nil {
			continue
		}
		slug := catalog.SlugifyProjectQuery(p.Name)
		score := 0
		for _, tok := range tokens {
			if len(tok) >= 3 && strings.Contains(slug, tok) {
				score++
			}
		}
		if score > 0 {
			candidates = append(candidates, scored{name: p.Name, score: score})
		}
	}
	if len(candidates) == 0 {
		return
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	if len(candidates) > 3 {
		candidates = candidates[:3]
	}
	names := make([]string, len(candidates))
	for i, c := range candidates {
		names[i] = c.name
	}
	fmt.Fprintf(os.Stderr, "closest projects: %s\n", strings.Join(names, ", "))
}

func providerTag(p string) string {
	switch p {
	case "claude-code":
		return "[CC]"
	case "codex":
		return "[CX]"
	case "grok":
		return "[GX]"
	default:
		return ""
	}
}

// sortedBy names the figure a list is sorted by and reads it from a
// session, so the order can be seen. ACTIVE, the time of the last
// record, is what the default order goes by and is always a column.
func sortedBy(sort catalog.SessionSort) (header string, value func(*parser.Session) string) {
	count := func(n int, s *parser.Session) string {
		if n == 0 && s.Stats.Uncounted {
			return "-"
		}
		return strconv.Itoa(n)
	}
	switch sort {
	case catalog.SortMessages:
		return "MESSAGES", func(s *parser.Session) string { return strconv.Itoa(s.Stats.MessageCount) }
	case catalog.SortPrompts:
		return "PROMPTS", func(s *parser.Session) string { return count(s.Stats.UserPrompts, s) }
	case catalog.SortTokens:
		return "TOKENS", func(s *parser.Session) string { return count(s.Stats.InputTokens+s.Stats.OutputTokens, s) }
	case catalog.SortCost:
		return "COST", func(s *parser.Session) string {
			used := s.Stats.AllIn()
			switch used.CostStatus() {
			case "":
				return "-"
			case "unpriced":
				return "n/a"
			case "partial":
				return fmt.Sprintf("$%.2f+", used.CostUSD)
			}
			return fmt.Sprintf("$%.2f", used.CostUSD)
		}
	}
	return "", nil
}

func reviewCount(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return " (+1 review)"
	}
	return fmt.Sprintf(" (+%d reviews)", n)
}

func printSessionsTable(sessions []*parser.Session, showProject bool, sort catalog.SessionSort) error {
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)

	header, value := sortedBy(sort)
	row := func(tag, project, id, active, figure, summary string) {
		cells := []string{tag}
		if showProject {
			cells = append(cells, project)
		}
		cells = append(cells, id, active)
		if value != nil {
			cells = append(cells, figure)
		}
		fmt.Fprintln(w, strings.Join(append(cells, summary), "\t"))
	}
	row("SRC", "PROJECT", "SESSION", "ACTIVE", header, "SUMMARY")

	for _, s := range sessions {
		id := s.ID
		if len(id) > 8 {
			id = id[:8]
		}

		figure := ""
		if value != nil {
			figure = value(s)
		}
		row(providerTag(s.Provider), truncateDisplay(cleanDisplayText(s.ProjectName), 24), id,
			formatAge(s.EndTime), figure, sessionSummaryPreview(s.Label(), 64)+reviewCount(s.Stats.Reviews))
	}

	return w.Flush()
}

type sessionJSON struct {
	ID         string  `json:"id"`
	Provider   string  `json:"provider"`
	Project    string  `json:"project"`
	Workspace  string  `json:"workspace,omitempty"`
	Goal       string  `json:"goal,omitempty"`
	Title      string  `json:"title,omitempty"`
	Summary    string  `json:"summary"`
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	Model      string  `json:"model,omitempty"`
	Messages   int     `json:"messages"`
	ToolCalls  *int    `json:"tool_calls"` // null: not counted in this provider's list
	Sidechains int     `json:"sidechains"`
	ReviewOf   string  `json:"review_of,omitempty"` // the session a Codex review run looked at
	Tokens     *int    `json:"tokens"`              // null like tool_calls
	CostUSD    float64 `json:"cost_usd,omitempty"`  // subagents included
	// AgentsCostUSD is the subagents' part of cost_usd.
	AgentsCostUSD float64 `json:"agents_cost_usd,omitempty"`
	// CostStatus: priced | partial | unpriced (absent when no tokens).
	// A missing cost_usd with cost_status "unpriced" is "ccx could not
	// price this model", not "this session was free".
	CostStatus     string `json:"cost_status,omitempty"`
	UnpricedTokens int    `json:"unpriced_tokens,omitempty"`
	FilePath       string `json:"file_path,omitempty"`
}

func printSessionsJSON(sessions []*parser.Session, receipts *launches.Index) error {
	items := make([]sessionJSON, len(sessions))
	for i, s := range sessions {
		used := s.Stats.AllIn()
		items[i] = sessionJSON{
			ID:             s.ID,
			Provider:       s.Provider,
			Project:        s.ProjectName,
			Workspace:      s.CWD,
			Goal:           receipts.GoalFor(s.CWD, s.StartTime),
			Title:          s.Title,
			Summary:        s.Summary,
			StartTime:      s.StartTime.Format(time.RFC3339),
			EndTime:        s.EndTime.Format(time.RFC3339),
			Model:          s.Model,
			Messages:       s.Stats.MessageCount,
			Sidechains:     s.Stats.AgentSidechains,
			ReviewOf:       s.ReviewOf,
			CostUSD:        used.CostUSD,
			AgentsCostUSD:  s.Stats.Agents.CostUSD,
			CostStatus:     used.CostStatus(),
			UnpricedTokens: used.UnpricedTokens,
			FilePath:       s.FilePath,
		}
		if !s.Stats.Uncounted {
			calls, tokens := s.Stats.ToolCalls, used.TotalTokens()
			items[i].ToolCalls, items[i].Tokens = &calls, &tokens
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(items)
}
