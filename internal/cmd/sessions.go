package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/thevibeworks/ccx/internal/accounts"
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
Otherwise, show the sessions of this folder, or of the nearest folder above
that has any, or of all folders. --all shows all folders at once.

A row number is an address: ccx trace 2, ccx view 2.`,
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
	sessionsAccount  string
	sessionsLive     bool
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
	sessionsCmd.Flags().StringVar(&sessionsAccount, "account", "", "sessions that ran on this account: its name, email or the start of its id")
	sessionsCmd.Flags().BoolVar(&sessionsLive, "live", false, "only sessions where an agent is at work, or waits for your answer")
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
	// These look at more than the list knows, so they choose from all of it
	// and the limit is applied to what they leave.
	receipts, now := launches.Load(), time.Now()
	var book *accounts.Book
	if sessionsAccount != "" || sessionsJSON {
		_ = accounts.Remember() // a name that cannot be kept is no reason to fail a list
		book = accounts.Load()
	}
	narrowed := sessionsGoal != "" || sessionsAccount != "" || sessionsLive
	keep := func(s *parser.Session) bool {
		return (sessionsGoal == "" || receipts.GoalFor(s.CWD, s.StartTime) == sessionsGoal) &&
			(sessionsAccount == "" || slices.ContainsFunc(book.Of(s), func(a accounts.Account) bool { return a.Is(sessionsAccount) })) &&
			(!sessionsLive || s.Live(now))
	}
	if narrowed {
		query.Limit = 0
	}
	var projectName string
	if len(args) > 0 {
		projectName = args[0]
		query.Scope = catalog.ScopeProject
		query.ProjectName = projectName
	} else if sessionsAll {
		query.Scope = catalog.ScopeAll
	}

	var sessions []*parser.Session
	at := place{here: true}
	if query.Scope == "" {
		if sessions, at, err = sessionsHere(backend, query); sessionsJSON && at.path == "" {
			sessions = nil // a program asked about this folder
		}
	} else {
		sessions, err = backend.ListSessions(query)
	}
	if err != nil {
		return fmt.Errorf("failed to list sessions: %w", err)
	}

	if narrowed {
		sessions = slices.DeleteFunc(slices.Clone(sessions), func(s *parser.Session) bool { return !keep(s) })
		if sessionsLimit > 0 && len(sessions) > sessionsLimit {
			sessions = sessions[:sessionsLimit]
		}
	}
	if len(sessions) == 0 && projectName != "" && !narrowed {
		// Sessions are kept by the exact folder they ran in, so a path
		// below the workspace finds none.
		if start := projectFolder(projectName); start != "" {
			everywhere := query.WithoutLimit()
			everywhere.Scope, everywhere.ProjectName = catalog.ScopeAll, ""
			all, err := backend.ListSessions(everywhere)
			if err != nil {
				return fmt.Errorf("failed to list sessions: %w", err)
			}
			if sessions, at.path = sessionsAbove(all, start); at.path != "" {
				at.here = false
			}
			if sessionsLimit > 0 && len(sessions) > sessionsLimit {
				sessions = sessions[:sessionsLimit]
			}
		}
	}
	if len(sessions) == 0 {
		switch {
		case sessionsJSON:
			fmt.Println("[]")
		case projectName != "":
			fmt.Printf("No sessions found for %q.\n", projectName)
			suggestClosestProjects(backend, projectName)
			fmt.Fprintln(os.Stderr, "`ccx projects` lists the names")
		case !filter.IsEmpty() || narrowed:
			fmt.Println("No session matches.")
		default:
			fmt.Println(nothingYet(backend.Homes()))
		}
		return nil
	}
	switch {
	case at.here:
	case at.path != "":
		fmt.Fprintf(os.Stderr, "no sessions in this folder; these are of %s\n", tilde(at.path))
	default:
		fmt.Fprintln(os.Stderr, "no sessions in this folder; these are of every folder")
	}

	defer noteRedacted(redactLabels(sessions))
	if sessionsJSON {
		return printSessionsJSON(sessions, receipts, book, now)
	}

	printSessions(os.Stdout, stdoutScreen(), sessions, query.Sort)
	return nil
}

// redactLabels takes the credentials out of what a list shows of a session.
func redactLabels(sessions []*parser.Session) redact.Counts {
	counts := redact.Counts{}
	for _, s := range sessions {
		s.Title, s.Summary = redactor().Text(s.Title), redactor().Text(s.Summary)
		counts.Add(s.Title + "\n" + s.Summary)
	}
	return counts
}

// projectFolder is the folder a project argument names, when it is a path
// (absolute, with a separator, or a folder here) and not a project's name.
func projectFolder(name string) string {
	if !filepath.IsAbs(name) && !strings.ContainsRune(name, filepath.Separator) {
		if info, err := os.Stat(name); err != nil || !info.IsDir() {
			return ""
		}
	}
	abs, err := filepath.Abs(name)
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
	// Account is whose quota it spends. AccountSure: cctrace saw it on the
	// provider's reply; otherwise it is what Claude Code said of itself.
	Account     string `json:"account,omitempty"`
	AccountSure bool   `json:"account_sure,omitempty"`
	State       string `json:"state,omitempty"` // working | asking | done; absent when the record does not say
	Live        bool   `json:"live"`
	ParentID    string `json:"parent_id,omitempty"` // the session that started this one as a subagent (Codex)
	FilePath    string `json:"file_path,omitempty"`
}

func printSessionsJSON(sessions []*parser.Session, receipts *launches.Index, book *accounts.Book, now time.Time) error {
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
			State:          string(s.State),
			Live:           s.Live(now),
			ParentID:       s.ParentID,
			FilePath:       s.FilePath,
		}
		if a, ok := book.Last(s); ok {
			items[i].Account, items[i].AccountSure = a.Name, a.Sure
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
