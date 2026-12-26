package cmd

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider"
)

const (
	frontRows  = 10 // sessions `ccx` alone shows
	shapeCells = 14 // characters a session's shape gets
	titleMin   = 34 // below this, columns go to make room for the title
	titleMax   = 72
)

// column is one column of the session list. Titles are what people read,
// so theirs takes what the others leave.
type column struct {
	head  string
	right bool
	cells []string
	paint func(string) string
}

func (c column) width() int {
	w := displayLen(c.head)
	for _, cell := range c.cells {
		w = max(w, displayLen(cell))
	}
	return w
}

// printSessions prints the numbered list. The number is an address: `ccx
// trace 2` opens the second row.
func printSessions(out io.Writer, scr screen, sessions []*parser.Session, sort catalog.SessionSort) {
	col := func(head string, right bool, paint func(string) string, value func(int, *parser.Session) string) column {
		c := column{head: head, right: right, paint: paint, cells: make([]string, len(sessions))}
		for i, s := range sessions {
			c.cells[i] = value(i, s)
		}
		return c
	}
	plain := func(s string) string { return s }

	number := col("", true, scr.quiet, func(i int, _ *parser.Session) string { return strconv.Itoa(i + 1) })
	active := col("ACTIVE", false, plain, func(_ int, s *parser.Session) string { return formatAge(s.EndTime) })
	title := col("TITLE", false, scr.strong, func(_ int, s *parser.Session) string {
		return sessionSummaryPreview(s.Label(), titleMax) + reviewCount(s.Stats.Reviews)
	})
	project := col("PROJECT", false, plain, func(_ int, s *parser.Session) string { return truncateDisplay(projectOf(s), 24) })
	model := col("MODEL", false, scr.quiet, func(_ int, s *parser.Session) string { return truncateDisplay(modelOf(s), 18) })
	cost := col("COST", true, plain, func(_ int, s *parser.Session) string { return costOf(s) })
	id := col("ID", false, scr.quiet, func(_ int, s *parser.Session) string { return truncateID(s.ID, 8) })

	// In the order they go when the line is too narrow.
	optional := []string{"shape", "model", "cost", "project"}
	shown := map[string]bool{"shape": scr.cells, "model": true, "cost": true, "project": severalProjects(sessions)}
	cols := func() []column {
		list := []column{number, active, title}
		if shown["project"] {
			list = append(list, project)
		}
		if shown["model"] {
			list = append(list, model)
		}
		if head, value := sortedBy(sort); value != nil && sort != catalog.SortCost {
			list = append(list, col(head, true, plain, func(_ int, s *parser.Session) string { return value(s) }))
		}
		if shown["cost"] {
			list = append(list, cost)
		}
		return append(list, id)
	}
	room := func() int {
		left := scr.width - 1
		for _, c := range cols() {
			if c.head != title.head {
				left -= c.width() + 2
			}
		}
		if shown["shape"] {
			left -= shapeCells + 2
		}
		return left
	}
	for _, name := range optional {
		if room() >= min(title.width(), titleMin) {
			break
		}
		shown[name] = false
	}
	titleWidth := max(12, min(room(), title.width()))

	line := func(cell func(column) string, shape string) {
		var b strings.Builder
		list := cols()
		for i, c := range list {
			text, width := cell(c), c.width()
			if c.head == title.head {
				width = titleWidth
				text = truncateDisplay(text, width)
			}
			pad := strings.Repeat(" ", max(0, width-displayLen(text)))
			if text != c.head {
				text = c.paint(text)
			} else {
				text = scr.quiet(text)
			}
			switch {
			case c.right:
				b.WriteString(pad + text)
			case i == len(list)-1:
				b.WriteString(text)
			default:
				b.WriteString(text + pad)
			}
			if i < len(list)-1 {
				b.WriteString("  ")
			}
			if c.head == active.head && shown["shape"] {
				b.WriteString(scr.shape(shape, shapeCells) + strings.Repeat(" ", shapeCells-shapeWidth(shape, shapeCells)+2))
			}
		}
		fmt.Fprintln(out, b.String())
	}
	line(func(c column) string { return c.head }, "")
	for i, s := range sessions {
		line(func(c column) string { return c.cells[i] }, s.Shape)
	}
}

func severalProjects(sessions []*parser.Session) bool {
	for _, s := range sessions {
		if projectOf(s) != projectOf(sessions[0]) {
			return true
		}
	}
	return false
}

// modelOf names the model, which also says whose agent it was.
func modelOf(s *parser.Session) string {
	if s.Model == "" {
		return s.Provider
	}
	return cleanDisplayText(strings.TrimPrefix(s.Model, "claude-"))
}

func costOf(s *parser.Session) string {
	if used := s.Stats.AllIn(); used.CostUSD > 0 && used.CostUSD < 0.01 {
		return "<$0.01"
	}
	_, value := sortedBy(catalog.SortCost)
	return value(s)
}

func plural(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return thousands(n) + " " + one + "s"
}

func thousands(n int) string {
	digits := strconv.Itoa(n)
	for i := len(digits) - 3; i > 0; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
}

// runFront is `ccx` alone: the latest sessions, and what to do with one.
func runFront(cmd *cobra.Command, args []string) error {
	backend := provider.Default()
	out, scr := cmd.OutOrStdout(), stdoutScreen()
	sessions, at, err := sessionsHere(backend, catalog.SessionQuery{Sort: catalog.SortTime, FoldReviews: true})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s  ", scr.mark())
	if len(sessions) == 0 {
		fmt.Fprintln(out, nothingYet(backend.Homes()))
		return nil
	}
	rows := sessions[:min(frontRows, len(sessions))]
	count := plural(len(sessions), "session")
	if len(rows) < len(sessions) {
		count = fmt.Sprintf("the latest %d of %s", len(rows), count)
	}
	switch {
	case at.here:
		fmt.Fprintf(out, "%s in %s\n\n", count, tilde(at.path))
	case at.path != "":
		fmt.Fprintf(out, "%s in %s, above this folder\n\n", count, tilde(at.path))
	default:
		projects := map[string]bool{}
		for _, s := range sessions {
			projects[projectOf(s)] = true
		}
		fmt.Fprintf(out, "%s in %s, none of them in this folder\n\n", count, plural(len(projects), "project"))
	}
	redactLabels(rows)
	printSessions(out, scr, rows, catalog.SortTime)

	fmt.Fprintln(out)
	next := [][2]string{
		{"ccx trace 1", "what the agent did, step by step"},
		{"ccx view 1", "the conversation"},
		{"ccx search WORDS", "find a session by what was said"},
		{"ccx web", "all of it in the browser"},
	}
	if at.path != "" {
		next = append(next, [2]string{"ccx sessions --all", "from every folder"})
	}
	next = append(next, [2]string{"ccx help", "every command"})
	for _, n := range next {
		fmt.Fprintf(out, "  %-20s%s\n", n[0], scr.quiet(n[1]))
	}
	return nil
}
