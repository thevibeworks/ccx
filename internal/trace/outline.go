package trace

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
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
		for _, said := range turn.Interjections {
			said.Text = headline(said.Text, width)
			ot.Interjections = append(ot.Interjections, said)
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

// Paint is how the text of an outline looks on the screen it goes to. The
// zero value is plain text, for files, pipes and agents.
type Paint struct {
	You    func(string) string // the human
	Strong func(string) string
	Quiet  func(string) string
	// Fit cuts a headline that shares its line with used cells.
	Fit func(text string, used int) string
}

func (p Paint) with(paint func(string) string, text string) string {
	if paint == nil || text == "" {
		return text
	}
	return paint(text)
}

func (p Paint) fit(text string, used int) string {
	if p.Fit == nil {
		return text
	}
	return p.Fit(text, used)
}

// RenderOutlineText renders the outline for people and agents: a line for
// every prompt and every step, each behind the address --turn takes.
func RenderOutlineText(outline *Outline, paint Paint) string {
	if outline == nil {
		return ""
	}
	var b strings.Builder
	s, stats := outline.Session, outline.Stats

	if title := headline(s.Summary, DefaultHeadlineWidth); title != "" {
		b.WriteString(paint.with(paint.Strong, title) + "\n")
	}
	end := when.Minute(s.End)
	if when.Day(s.End) == when.Day(s.Start) {
		end = when.HourMinute(s.End)
	}
	// One zone for the whole page, said once; JSON has the times in UTC.
	fmt.Fprintf(&b, "%s  %s to %s (times %s)\n", sessionLine(s), when.Minute(s.Start), end, when.Zone(s.Start))

	turns := plural(stats.TurnCount, "turn")
	if stats.SupersededTurns > 0 {
		turns += fmt.Sprintf(" (+%d superseded)", stats.SupersededTurns)
	}
	// The span misleads on a session left open overnight, so it is the
	// time of the work that is counted.
	parts := []string{
		fmt.Sprintf("%s, %s in %s of work", turns, plural(stats.StepCount, "step"), formatActive(stats.ActiveSecs)),
		countText(stats.FilesEdited, "file", "edited", stats.UnreadCalls, "call", "not read"),
		countText(stats.ToolErrors, "tool call", "failed", stats.NoStatusCalls, "command", "without an exit status"),
	}
	// A session its human stopped four times reads differently.
	if you := interventions(stats.Interrupts, stats.Denials); you != "" {
		parts = append(parts, you)
	}
	switch n := stats.Interjections; n {
	case 0:
	case 1:
		parts = append(parts, "you stepped in once")
	default:
		parts = append(parts, fmt.Sprintf("you stepped in %d times", n))
	}
	if cost := costText(stats.TotalCostUSD, stats.AgentsCostUSD, stats.UnpricedTokens, s.Model); cost != "" {
		parts = append(parts, cost)
	}
	b.WriteString(strings.Join(parts, " | ") + "\n")
	if tok := tokenSplit(stats.InputTokens, stats.OutputTokens, stats.CacheReadTokens, stats.CacheCreateTokens, stats.ReasoningTokens); tok != "" {
		b.WriteString(paint.with(paint.Quiet, "tokens: "+tok) + "\n")
	}
	for _, w := range outline.Warnings {
		if !aboutCommits(w) {
			fmt.Fprintf(&b, "warning: %s: %s\n", w.Kind, w.Message)
		}
	}

	margin := 0
	for _, turn := range outline.Turns {
		margin = max(margin, len(Address{Turn: turn.Index, Step: len(turn.Steps)}.String())+2)
	}
	day := when.Day(s.Start)
	step := ""
	for _, turn := range outline.Turns {
		b.WriteString("\n")
		b.WriteString(paint.with(paint.You, fmt.Sprintf("%-*d", margin, turn.Index)) + paint.with(paint.Strong, paint.fit(orNoWords(turn.UserText), margin)) + "\n")
		at := when.HourMinute(turn.Start)
		if today := when.Day(turn.Start); today != day {
			at, day = when.Minute(turn.Start), today
		}
		b.WriteString(strings.Repeat(" ", margin) + paint.with(paint.Quiet, at+turnFacts(turn)) + "\n")
		// The human's words in a running turn have no address. They stand
		// after the step they came in.
		you := func(step int) {
			for _, said := range turn.Interjections {
				if said.Step == step {
					const lead = "you stepped in: "
					b.WriteString(strings.Repeat(" ", margin) + paint.with(paint.You, lead) +
						paint.with(paint.Strong, paint.fit(orNoWords(said.Text), margin+len(lead))) + "\n")
				}
			}
		}
		you(0)
		for _, st := range turn.Steps {
			if st.Headline == "" && st.Tools == 0 {
				you(st.Index)
				continue
			}
			address := Address{Turn: turn.Index, Step: st.Index}.String()
			if step == "" {
				step = address
			}
			facts := stepFacts(st)
			b.WriteString(paint.with(paint.Quiet, fmt.Sprintf("%-*s", margin, address)) +
				paint.fit(st.Headline, margin+len(facts)) + paint.with(paint.Quiet, facts) + "\n")
			you(st.Index)
		}
	}
	b.WriteString(noCommits(outline.Warnings))
	if step != "" {
		fmt.Fprintf(&b, "\none step: ccx trace %s --turn %s\n", shortID(s.ID), step)
	}
	if resume := parser.ResumeCommand(s.Provider, s.CWD, s.ID); resume != "" {
		fmt.Fprintf(&b, "resume:   %s\n", resume)
	}
	return b.String()
}

// orNoWords: a prompt can be a picture.
func orNoWords(text string) string {
	if text == "" {
		return "(no words)"
	}
	return text
}

// sessionLine says which session: id, folder, model.
func sessionLine(s SessionMeta) string {
	project := filepath.Base(s.CWD)
	if s.CWD == "" {
		project = s.ProjectName
	}
	parts := []string{shortID(s.ID)}
	for _, part := range []string{project, s.Model} {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "  ")
}

func interventions(interrupts, denials int) string {
	var parts []string
	if interrupts > 0 {
		parts = append(parts, plural(interrupts, "interrupt"))
	}
	if denials > 0 {
		parts = append(parts, fmt.Sprintf("%d denied", denials))
	}
	return strings.Join(parts, ", ")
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
	fmt.Fprintf(&b, "%s  (times %s)\n\n", sessionLine(result.Session), when.Zone(turn.Start))
	ot := outline.Turns[0]
	fmt.Fprintf(&b, "%d  %s\n%s%s\n", turn.Index, turn.UserText, when.Minute(turn.Start), turnFacts(ot))
	if tok := tokenSplit(ot.InputTokens, ot.OutputTokens, ot.CacheReadTokens, ot.CacheCreateTokens, ot.ReasoningTokens); tok != "" {
		b.WriteString("tokens: " + tok + "\n")
	}
	// What the human typed goes where the agent read it: between two calls.
	you := func(step, call int) {
		for _, said := range turn.Interjections {
			if said.Step == step && said.AfterCalls == call {
				fmt.Fprintf(&b, "  you stepped in, %s:\n    %s\n", when.Clock(said.Timestamp), strings.ReplaceAll(orNoWords(said.Text), "\n", "\n    "))
			}
		}
	}
	you(0, 0)
	for i, step := range turn.Steps {
		fmt.Fprintf(&b, "\n%d.%d %s%s\n", turn.Index, step.Index, clockOrBlank(step.Timestamp), stepFacts(ot.Steps[i]))
		if step.Narration == "" {
			b.WriteString("(no narration)\n")
		} else {
			b.WriteString(step.Narration + "\n")
		}
		you(step.Index, 0)
		for n, c := range step.Calls {
			b.WriteString(callLine(c))
			you(step.Index, n+1)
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
func countText(n int, one, done string, missing int, unit, why string) string {
	gap := fmt.Sprintf("(%s %s)", plural(missing, unit), why)
	switch countStatus(n, missing) {
	case CountUnknown:
		return fmt.Sprintf("%ss %s: unknown %s", one, done, gap)
	case CountAtLeast:
		return fmt.Sprintf("at least %s %s %s", plural(n, one), done, gap)
	}
	return plural(n, one) + " " + done
}

// facts says in words what a turn or a step did.
func facts(calls, edits, failed, unread, interrupts, denials, agents int) string {
	var parts []string
	add := func(n int, text string) {
		if n > 0 {
			parts = append(parts, text)
		}
	}
	add(calls, plural(calls, "call"))
	add(edits, plural(edits, "edit"))
	add(failed, fmt.Sprintf("%d failed", failed))
	add(unread, fmt.Sprintf("%d not read", unread))
	add(interrupts+denials, interventions(interrupts, denials))
	add(agents, plural(agents, "agent"))
	return strings.Join(parts, ", ")
}

// turnFacts follows the time of a turn on its line. The tokens are not
// here: they are in --turn N, where one checks a cost, and in the JSON.
func turnFacts(turn OutlineTurn) string {
	var b strings.Builder
	// The time of the work, not until the next prompt: that can be a night.
	if turn.ActiveSecs >= 60 {
		b.WriteString(", " + formatActive(turn.ActiveSecs))
	}
	if did := facts(turn.Tools, turn.Edits, turn.Errors, turn.UnreadCalls, turn.Interrupts, turn.Denials, turn.Agents); did != "" {
		b.WriteString(" | " + did)
	}
	if cost := costText(turn.CostUSD+turn.AgentsCostUSD, turn.AgentsCostUSD, 0, ""); cost != "" {
		b.WriteString(" | " + cost)
	}
	switch {
	case turn.Superseded && turn.SupersededByTurn > 0:
		fmt.Fprintf(&b, " | superseded by %d", turn.SupersededByTurn)
	case turn.Superseded:
		b.WriteString(" | superseded")
	}
	if len(turn.LinkedCommits) > 0 {
		b.WriteString(" | commit " + strings.Join(turn.LinkedCommits, ", "))
	}
	return b.String()
}

// tokenSplit names the parts of a token count. The cache has its own two:
// a write costs more than input and is often most of a bill.
func tokenSplit(input, output, cacheRead, cacheCreate, reasoning int) string {
	var parts []string
	if input > 0 || output > 0 {
		parts = append(parts, formatTokens(input)+" in", formatTokens(output)+" out")
	}
	if reasoning > 0 {
		parts = append(parts, formatTokens(reasoning)+" reasoning")
	}
	if cacheRead > 0 || cacheCreate > 0 {
		parts = append(parts, fmt.Sprintf("cache %s read, %s written", formatTokens(cacheRead), formatTokens(cacheCreate)))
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

func stepFacts(step OutlineStep) string {
	if did := facts(step.Tools, step.Edits, step.Errors, step.UnreadCalls, step.Interrupts, step.Denials, step.Agents); did != "" {
		return "  (" + did + ")"
	}
	return ""
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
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

// costText is a cost with what it leaves out. "$0.00" would read as free
// when the truth is that ccx has no price for the model, so that is said.
func costText(cost, agentsCost float64, unpricedTokens int, model string) string {
	if cost <= 0 {
		if unpricedTokens == 0 {
			return ""
		}
		if model != "" {
			model = ": " + model
		}
		return fmt.Sprintf("cost n/a (%s tokens unpriced%s)", formatTokenCount(unpricedTokens), model)
	}
	text := "<$0.01"
	if cost >= 0.01 {
		text = fmt.Sprintf("$%.2f", cost)
	}
	if agentsCost >= 0.005 {
		text += fmt.Sprintf(" ($%.2f by agents)", agentsCost)
	}
	if unpricedTokens > 0 {
		text += fmt.Sprintf(" (+%s tokens unpriced)", formatTokenCount(unpricedTokens))
	}
	return text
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
