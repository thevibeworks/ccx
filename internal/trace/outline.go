package trace

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/when"
)

// DefaultHeadlineWidth caps outline headlines, in runes. `ccx trace
// --width N` overrides it; 0 disables truncation entirely.
const DefaultHeadlineWidth = 160

// BuildOutline reduces a full trace to its always-fits skeleton:
// every turn and step headline plus rollup numbers. This is what
// consumers read FIRST; they drill into specific turns afterwards.
// width caps headline length in runes; <= 0 means untruncated. The
// cap applies to JSON output too — skill/script consumers see the
// same headlines humans do.
func BuildOutline(result *TraceResult, width int) *Outline {
	if result == nil {
		return &Outline{Kind: OutlineKind}
	}
	outline := &Outline{
		Kind:        OutlineKind,
		GeneratedAt: result.GeneratedAt,
		Session:     result.Session,
		Stats:       result.Stats,
		Warnings:    result.Warnings,
		Turns:       make([]OutlineTurn, 0, len(result.Turns)), // [] for a session nobody spoke in
	}
	for _, turn := range result.Turns {
		ot := OutlineTurn{
			Index:             turn.Index,
			Start:             turn.Start,
			UserText:          headline(turn.UserText, width),
			IsCommand:         turn.IsCommand,
			CommandName:       turn.CommandName,
			Superseded:        turn.Superseded,
			SupersededByTurn:  turn.SupersededByTurn,
			Edits:             len(turn.FilesEdited),
			Errors:            turn.Errors,
			UnreadCalls:       turn.UnreadCalls,
			NoStatusCalls:     turn.NoStatusCalls,
			Interrupts:        turn.Interrupts,
			Denials:           turn.Denials,
			InputTokens:       turn.InputTokens,
			OutputTokens:      turn.OutputTokens,
			CacheReadTokens:   turn.CacheReadTokens,
			CacheCreateTokens: turn.CacheCreateTokens,
			ReasoningTokens:   turn.ReasoningTokens,
			CostUSD:           turn.CostUSD,
			AgentsCostUSD:     turn.AgentsCostUSD,
			LinkedCommits:     shortSHAs(turn.LinkedCommits),
		}
		if d := turn.End.Sub(turn.Start).Seconds(); d > 0 {
			ot.DurationSecs = d
		}
		ot.ActiveSecs = turn.ActiveSecs
		for _, n := range turn.ToolCounts {
			ot.Tools += n
		}
		ot.Steps = make([]OutlineStep, 0, len(turn.Steps))
		for _, step := range turn.Steps {
			os := OutlineStep{
				Index:         step.Index,
				Headline:      headline(step.Narration, width),
				Edits:         len(step.FilesEdited),
				Errors:        step.Errors,
				UnreadCalls:   step.UnreadCalls,
				NoStatusCalls: step.NoStatusCalls,
				Interrupts:    step.Interrupts,
				Denials:       step.Denials,
				Agents:        len(step.Sidechains),
			}
			for _, n := range step.ToolCounts {
				os.Tools += n
			}
			if os.Headline == "" {
				// A step the agent never narrated (straight to tools)
				// still needs a readable line: say what it ran.
				os.Headline = toolsHeadline(step)
			}
			ot.Agents += len(step.Sidechains)
			ot.Steps = append(ot.Steps, os)
		}
		outline.Turns = append(outline.Turns, ot)
	}
	return outline
}

// toolsHeadline labels a narration-less step from its tool sequence:
// "(no narration) Bash x3, Read" — busiest tools first, capped at
// three names, so the outline never shows a bare badge row.
func toolsHeadline(step Step) string {
	if len(step.ToolCounts) == 0 {
		return "(no narration)"
	}
	type tc struct {
		name string
		n    int
	}
	var list []tc
	for name, n := range step.ToolCounts {
		list = append(list, tc{name, n})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].n != list[j].n {
			return list[i].n > list[j].n
		}
		return list[i].name < list[j].name
	})
	var parts []string
	for i, t := range list {
		if i == 3 {
			parts = append(parts, fmt.Sprintf("+%d more", len(list)-3))
			break
		}
		if t.n > 1 {
			parts = append(parts, fmt.Sprintf("%s x%d", t.name, t.n))
		} else {
			parts = append(parts, t.name)
		}
	}
	return "(no narration) " + strings.Join(parts, ", ")
}

// headline reduces evidence text to its first meaningful line, capped
// at width runes for outline display (<= 0 = uncapped).
func headline(text string, width int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if idx := strings.IndexByte(text, '\n'); idx > 0 {
		text = text[:idx]
	}
	text = strings.TrimSpace(text)
	if width <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) > width {
		return strings.TrimSpace(string(runes[:width])) + "..."
	}
	return text
}

func shortSHAs(shas []string) []string {
	if len(shas) == 0 {
		return nil
	}
	out := make([]string, len(shas))
	for i, sha := range shas {
		if len(sha) > 7 {
			out[i] = sha[:7]
		} else {
			out[i] = sha
		}
	}
	return out
}

// RenderOutlineText renders the outline for a terminal: one line per
// turn, indented step headlines, plain ASCII.
func RenderOutlineText(outline *Outline) string {
	if outline == nil {
		return ""
	}
	var b strings.Builder

	s := outline.Session
	project := s.ProjectName
	if project == "" && s.CWD != "" {
		project = filepath.Base(s.CWD)
	}
	fmt.Fprintf(&b, "session %s | %s | %s | %s\n", shortID(s.ID), s.Provider, project, s.Model)
	turnsSeg := fmt.Sprintf("%d turns", outline.Stats.TurnCount)
	if outline.Stats.SupersededTurns > 0 {
		turnsSeg = fmt.Sprintf("%d turns (+%d superseded)", outline.Stats.TurnCount, outline.Stats.SupersededTurns)
	}
	// Wall-span misleads on long sessions; print active time next to it
	// and say which timezone the rendered times are in (JSON carries
	// them in UTC — silent localization breaks cross-referencing).
	// Human interventions belong in the header: a session with 4
	// interrupts and 2 denials reads very differently from a clean run.
	humanSeg := ""
	if outline.Stats.Interrupts > 0 || outline.Stats.Denials > 0 {
		var parts []string
		if outline.Stats.Interrupts > 0 {
			parts = append(parts, plural(outline.Stats.Interrupts, "interrupt"))
		}
		if outline.Stats.Denials > 0 {
			parts = append(parts, fmt.Sprintf("%d denied", outline.Stats.Denials))
		}
		humanSeg = " | " + strings.Join(parts, ", ")
	}
	fmt.Fprintf(&b, "%s -> %s (times %s) | active %s | %s | %d steps | %s | %s%s%s\n",
		when.Minute(s.Start), when.Minute(s.End), when.Zone(s.Start),
		formatActive(outline.Stats.ActiveSecs),
		turnsSeg, outline.Stats.StepCount,
		countText(outline.Stats.FilesEdited, "files edited", outline.Stats.UnreadCalls, "call", "not read"),
		countText(outline.Stats.ToolErrors, "tool errors", outline.Stats.NoStatusCalls, "command", "without an exit status"),
		humanSeg,
		headerCost(outline.Stats.TotalCostUSD, outline.Stats.AgentsCostUSD, outline.Stats.UnpricedTokens, outline.Session.Model))
	if tok := tokenSplit(outline.Stats.InputTokens, outline.Stats.OutputTokens,
		outline.Stats.CacheReadTokens, outline.Stats.CacheCreateTokens,
		outline.Stats.ReasoningTokens); tok != "" {
		fmt.Fprintf(&b, "tokens: %s\n", tok)
	}
	for _, w := range outline.Warnings {
		if !aboutCommits(w) {
			fmt.Fprintf(&b, "warning: %s: %s\n", w.Kind, w.Message)
		}
	}
	b.WriteString("\n")

	for _, turn := range outline.Turns {
		b.WriteString(turnLine(turn))
		if turn.UserText != "" {
			fmt.Fprintf(&b, "  u: %s\n", turn.UserText)
		}
		for _, step := range turn.Steps {
			if step.Headline == "" && step.Tools == 0 {
				continue
			}
			fmt.Fprintf(&b, "  %2d. %s%s\n", step.Index, step.Headline, stepBadges(step))
		}
	}
	b.WriteString(noCommits(outline.Warnings))
	return b.String()
}

func turnLine(turn OutlineTurn) string {
	return fmt.Sprintf("#%d %s%s%s\n", turn.Index, when.Minute(turn.Start), turnBadges(turn), commitBadge(turn.LinkedCommits))
}

// aboutCommits: the warning explains why no turn shows a commit. In text
// it goes where the reader misses them, after the turns; at the top it
// reads as something wrong with the trace. JSON keeps it in warnings.
func aboutCommits(w TraceWarning) bool {
	switch w.Kind {
	case "session_git_root_missing", "git_root_missing", "git_correlation_failed", "git_time_window_missing", "git_no_commits":
		return true
	}
	return false
}

func noCommits(warnings []TraceWarning) string {
	for _, w := range warnings {
		if !aboutCommits(w) {
			continue
		}
		hint := ""
		if strings.HasSuffix(w.Kind, "git_root_missing") {
			hint = " (--repo DIR names the repository)"
		}
		return "\ncommits: none linked, " + w.Message + hint + "\n"
	}
	return ""
}

// RenderTurnText is the drill-down from the outline: one turn, or one
// step of it, with everything that was said and a line for every call.
// Inputs and outputs whole are CallsReport's.
func RenderTurnText(result *TraceResult, a Address) (string, error) {
	turn, err := result.Select(a)
	if err != nil {
		return "", err
	}
	one := *result
	one.Turns = []Turn{*turn}
	outline := BuildOutline(&one, 0)

	var b strings.Builder
	fmt.Fprintf(&b, "session %s | %s | times %s\n\n", shortID(result.Session.ID), result.Session.Model, when.Zone(turn.Start))
	b.WriteString(turnLine(outline.Turns[0]))
	if turn.UserText != "" {
		fmt.Fprintf(&b, "u: %s\n", turn.UserText)
	}
	for i, step := range turn.Steps {
		fmt.Fprintf(&b, "\n%d.%d %s%s\n", turn.Index, step.Index, clockOrBlank(step.Timestamp), stepBadges(outline.Turns[0].Steps[i]))
		if step.Narration == "" {
			b.WriteString("(no narration)\n")
		} else {
			b.WriteString(step.Narration + "\n")
		}
		for _, c := range step.Calls {
			b.WriteString(callLine(c))
		}
		for _, sc := range step.Sidechains {
			fmt.Fprintf(&b, "  agent %s %s: %d calls. %s\n", sc.AgentID, sc.AgentType, sc.ToolCalls, headline(sc.Summary, DefaultHeadlineWidth))
		}
	}
	if len(turn.FilesEdited) > 0 && a.Step == 0 {
		b.WriteString("\nfiles edited:\n")
		for _, f := range turn.FilesEdited {
			b.WriteString("  " + f + "\n")
		}
	}
	if turn.UnreadCalls > 0 {
		fmt.Fprintf(&b, "\n%s not read: there may be more edits than listed\n", plural(turn.UnreadCalls, "call"))
	}
	if len(turn.LinkedCommits) == 0 {
		b.WriteString(noCommits(result.Warnings))
	}
	return b.String(), nil
}

func clockOrBlank(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return when.Clock(t)
}

// callLine is a call on one line: what it is, what it ran or touched.
func callLine(c *Call) string {
	what := commandSummary(c.Use.ToolInput)
	if what == "" {
		what = strings.Join(extractPaths(c.Use.ToolInput), ", ")
	}
	if what == "" {
		what = firstArgument(c.Use.ToolInput)
	}
	mark := ""
	switch {
	case c.Denied:
		mark = "  [denied]"
	case c.Result != nil && c.Result.IsError:
		mark = "  [failed]"
	case c.Use.Unread:
		mark = "  [not read]"
	case c.Result == nil:
		mark = "  [no result]"
	}
	return strings.TrimRight(fmt.Sprintf("  %-10s %s", c.Use.ToolName, what), " ") + mark + "\n"
}

// firstArgument is the first text argument by name, for tools that are
// neither a command nor about a file.
func firstArgument(input any) string {
	m, _ := input.(map[string]any)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return k + "=" + headline(stripANSI(s), DefaultHeadlineWidth)
		}
	}
	return ""
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// countText renders a count with what is missing from it: "3 files
// edited", "files edited: unknown (2 calls not read)", "at least 3 files
// edited (2 calls not read)".
func countText(n int, what string, missing int, unit, why string) string {
	gap := fmt.Sprintf("(%s %s)", plural(missing, unit), why)
	switch countStatus(n, missing) {
	case CountUnknown:
		return fmt.Sprintf("%s: unknown %s", what, gap)
	case CountAtLeast:
		return fmt.Sprintf("at least %d %s %s", n, what, gap)
	}
	return fmt.Sprintf("%d %s", n, what)
}

func turnBadges(turn OutlineTurn) string {
	var parts []string
	if turn.Superseded {
		if turn.SupersededByTurn > 0 {
			parts = append(parts, fmt.Sprintf("superseded by #%d", turn.SupersededByTurn))
		} else {
			parts = append(parts, "superseded")
		}
	}
	// Active time, not wall gap: an autonomous turn bleeding into an
	// overnight gap would otherwise badge as an 18-hour turn.
	if turn.ActiveSecs >= 60 {
		parts = append(parts, formatActive(turn.ActiveSecs))
	}
	if turn.Tools > 0 {
		parts = append(parts, fmt.Sprintf("%d tools", turn.Tools))
	}
	if turn.Edits > 0 {
		parts = append(parts, fmt.Sprintf("%d edits", turn.Edits))
	}
	if turn.Errors > 0 {
		parts = append(parts, fmt.Sprintf("%d errors", turn.Errors))
	}
	if turn.UnreadCalls > 0 {
		parts = append(parts, plural(turn.UnreadCalls, "call")+" not read")
	}
	if turn.Interrupts > 0 {
		parts = append(parts, plural(turn.Interrupts, "interrupt"))
	}
	if turn.Denials > 0 {
		parts = append(parts, fmt.Sprintf("%d denied", turn.Denials))
	}
	if turn.Agents > 0 {
		parts = append(parts, fmt.Sprintf("%d agents", turn.Agents))
	}
	if tok := tokenSplit(turn.InputTokens, turn.OutputTokens,
		turn.CacheReadTokens, turn.CacheCreateTokens, turn.ReasoningTokens); tok != "" {
		parts = append(parts, tok)
	}
	if turn.CostUSD >= 0.005 {
		parts = append(parts, fmt.Sprintf("$%.2f", turn.CostUSD))
	}
	if turn.AgentsCostUSD >= 0.005 {
		parts = append(parts, fmt.Sprintf("$%.2f agents", turn.AgentsCostUSD))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// tokenSplit renders the token components that explain a cost figure.
// Cache tokens get their own segment: cache writes bill at 1.25x input
// rate and routinely dwarf everything else, so a turn that "looks
// cheap" (2 tools, one short reply) can only be audited when the cache
// traffic is visible.
func tokenSplit(input, output, cacheRead, cacheCreate, reasoning int) string {
	var parts []string
	if input > 0 || output > 0 {
		parts = append(parts, fmt.Sprintf("%s in/%s out", formatTokens(input), formatTokens(output)))
	}
	if reasoning > 0 {
		parts = append(parts, fmt.Sprintf("%s reason", formatTokens(reasoning)))
	}
	switch {
	case cacheCreate > 0:
		parts = append(parts, fmt.Sprintf("cache %s r/%s w", formatTokens(cacheRead), formatTokens(cacheCreate)))
	case cacheRead > 0:
		parts = append(parts, fmt.Sprintf("cache %s r", formatTokens(cacheRead)))
	}
	return strings.Join(parts, ", ")
}

// formatTokens renders a token count compactly: 512, 1.2k, 45k, 3.2m.
func formatTokens(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 10_000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	case n < 1_000_000:
		return fmt.Sprintf("%dk", n/1000)
	case n < 10_000_000:
		return fmt.Sprintf("%.1fm", float64(n)/1e6)
	default:
		return fmt.Sprintf("%dm", n/1_000_000)
	}
}

func stepBadges(step OutlineStep) string {
	var parts []string
	if step.Tools > 0 {
		parts = append(parts, fmt.Sprintf("%dt", step.Tools))
	}
	if step.Edits > 0 {
		parts = append(parts, fmt.Sprintf("%de", step.Edits))
	}
	if step.Errors > 0 {
		parts = append(parts, fmt.Sprintf("%dx", step.Errors))
	}
	if step.UnreadCalls > 0 {
		parts = append(parts, fmt.Sprintf("%d?", step.UnreadCalls))
	}
	if step.Interrupts > 0 {
		parts = append(parts, fmt.Sprintf("%d!", step.Interrupts))
	}
	if step.Denials > 0 {
		parts = append(parts, fmt.Sprintf("%dd", step.Denials))
	}
	if step.Agents > 0 {
		parts = append(parts, fmt.Sprintf("%da", step.Agents))
	}
	if len(parts) == 0 {
		return ""
	}
	return "  [" + strings.Join(parts, " ") + "]"
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func commitBadge(shas []string) string {
	if len(shas) == 0 {
		return ""
	}
	return " -> commit " + strings.Join(shas, ",")
}

// formatActive renders a duration in seconds compactly: 45s, 12m, 4h07m.
func formatActive(secs float64) string {
	d := time.Duration(secs) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		h := int(d.Hours())
		m := int(d.Minutes()) % 60
		return fmt.Sprintf("%dh%02dm", h, m)
	}
}

// headerCost renders the header's cost segment. $0.00 would read as
// "measured zero" when the truth is "unpriced" (Grok sessions by
// contract, unknown models on any provider), so unpriced tokens are
// named as such: "cost n/a (2.1M tokens unpriced: some-model)" when
// nothing was priced, "$12.30 (+1.2M tokens unpriced)" when part of
// the session was. Nothing is rendered only when there is nothing to
// say: no cost and no usage. The total is all-in; the agents share is
// broken out when nonzero so the sum of turn costs reconciles.
func headerCost(cost, agentsCost float64, unpricedTokens int, model string) string {
	switch {
	case cost <= 0 && unpricedTokens > 0:
		if model != "" {
			return fmt.Sprintf(" | cost n/a (%s tokens unpriced: %s)", formatTokenCount(unpricedTokens), model)
		}
		return fmt.Sprintf(" | cost n/a (%s tokens unpriced)", formatTokenCount(unpricedTokens))
	case cost <= 0:
		return ""
	}
	seg := fmt.Sprintf(" | $%.2f", cost)
	if agentsCost >= 0.005 {
		seg = fmt.Sprintf(" | $%.2f ($%.2f agents)", cost, agentsCost)
	}
	if unpricedTokens > 0 {
		seg += fmt.Sprintf(" (+%s tokens unpriced)", formatTokenCount(unpricedTokens))
	}
	return seg
}

// formatTokenCount renders a token count the way the header reads:
// 950, 12.3k, 2.1M.
func formatTokenCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}
