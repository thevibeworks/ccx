package render

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/when"
)

// Session content is untrusted terminal input: tool results can embed
// their own ANSI sequences and control bytes, which retitle windows,
// flip grep into binary mode even under --color=never, and corrupt
// piped output. Strip well-formed escapes first, then any stray
// control chars (keeping \n and \t).
var (
	contentAnsiPattern    = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[A-Za-z]|\][^\x07\x1b]*(?:\x07|\x1b\\))`)
	contentControlPattern = regexp.MustCompile("[\x00-\x08\x0b-\x1f\x7f]")
)

func sanitizeContent(s string) string {
	return contentControlPattern.ReplaceAllString(contentAnsiPattern.ReplaceAllString(s, ""), "")
}

type TerminalOptions struct {
	ShowThinking bool
	ShowAgents   bool
	FlatMode     bool
	Color        bool
	Theme        string
	// Target is the id of the message somebody came to see: nothing in it
	// is collapsed or cut.
	Target string
}

const (
	ansiReset   = "\033[0m"
	ansiBold    = "\033[1m"
	ansiDim     = "\033[2m"
	ansiUser    = "\033[34m" // Blue
	ansiAssist  = "\033[32m" // Green
	ansiTool    = "\033[35m" // Magenta
	ansiThink   = "\033[33m" // Yellow
	ansiError   = "\033[31m" // Red
	ansiCompact = "\033[36m" // Cyan
)

// Rendering reads colors through package vars so piped output can drop
// ANSI entirely (escapes make grep treat the output as binary). The CLI
// renders one session per process, so this never races.
var (
	colorReset   = ansiReset
	colorBold    = ansiBold
	colorDim     = ansiDim
	colorUser    = ansiUser
	colorAssist  = ansiAssist
	colorTool    = ansiTool
	colorThink   = ansiThink
	colorError   = ansiError
	colorCompact = ansiCompact
)

func setColors(enabled bool) {
	if enabled {
		colorReset, colorBold, colorDim = ansiReset, ansiBold, ansiDim
		colorUser, colorAssist, colorTool = ansiUser, ansiAssist, ansiTool
		colorThink, colorError, colorCompact = ansiThink, ansiError, ansiCompact
		return
	}
	colorReset, colorBold, colorDim = "", "", ""
	colorUser, colorAssist, colorTool = "", "", ""
	colorThink, colorError, colorCompact = "", "", ""
}

func Terminal(session *parser.Session, opts TerminalOptions) error {
	setColors(opts.Color)

	fmt.Printf("%s%sSession: %s%s\n", colorBold, colorUser, session.ID, colorReset)
	fmt.Printf("%sStarted: %s | Messages: %d | Tools: %d%s\n\n",
		colorDim, when.Stamp(session.StartTime),
		session.Stats.MessageCount, session.Stats.ToolCalls, colorReset)

	printSeparator()

	resultTools = map[string]string{}
	callsCut = false
	messages := session.RootMessages
	if opts.FlatMode { // no indentation, not no children
		messages = parser.FlattenSessionMessages(session)
	}
	for _, msg := range messages {
		printMessage(msg, 0, opts)
	}
	if callsCut {
		fmt.Printf("\n%sCalls are cut to a few lines. Whole: ccx trace %s --turn N.M --tools%s\n", colorDim, session.ID, colorReset)
	}

	return nil
}

// resultTools names the tool of each call id, for its result: Claude
// Code's results carry the id alone. callsCut is set when a call was
// shortened. Like the colors: one session per process.
var (
	resultTools = map[string]string{}
	callsCut    bool
)

func printMessage(msg *parser.Message, depth int, opts TerminalOptions) {
	indent := strings.Repeat("  ", depth)

	whole := opts.Target != "" && msg.UUID == opts.Target
	if msg.IsCompacted {
		printCompacted(msg, indent, whole)
		printChildren(msg, depth, opts)
		return
	}

	if msg.IsSidechain && !opts.ShowAgents && !whole {
		return
	}

	ts := when.Clock(msg.Timestamp)

	switch {
	case msg.Kind == parser.KindToolResult && !hasText(msg):
		// The user's role, not the user's words: each result is headed by
		// its tool.
	case msg.Kind == parser.KindInterjection:
		fmt.Printf("\n%s%s%s[USER, while the agent worked] %s%s\n", indent, colorBold, colorUser, ts, colorReset)
	case msg.Type == "user":
		fmt.Printf("\n%s%s%s[USER] %s%s\n", indent, colorBold, colorUser, ts, colorReset)
	case msg.Type == "assistant":
		fmt.Printf("\n%s%s%s[ASSISTANT] %s%s\n", indent, colorBold, colorAssist, ts, colorReset)
	}

	for _, block := range msg.Shown() {
		if block.Type == "tool_result" {
			printToolResult(block, indent, ts, whole)
			continue
		}
		printContentBlock(block, indent, opts, whole)
	}

	printChildren(msg, depth, opts)
}

func printChildren(msg *parser.Message, depth int, opts TerminalOptions) {
	if opts.FlatMode {
		return // each is printed by itself
	}
	for _, child := range msg.Children {
		// Sequential messages are siblings on the parentUuid chain,
		// not nesting; indent only when descending into a different
		// agent's branch (main -> sidechain, agent -> other agent).
		childDepth := depth
		if child.IsSidechain != msg.IsSidechain || child.AgentID != msg.AgentID {
			childDepth = depth + 1
		}
		printMessage(child, childDepth, opts)
	}
}

func printContentBlock(block parser.ContentBlock, indent string, opts TerminalOptions, whole bool) {
	switch block.Type {
	case "text":
		if block.Text != "" {
			text := wrapText(sanitizeContent(block.Text), 80-len(indent))
			for _, line := range strings.Split(text, "\n") {
				fmt.Printf("%s%s\n", indent, line)
			}
		}

	case "thinking":
		if (opts.ShowThinking || whole) && block.Text != "" {
			fmt.Printf("\n%s%s[THINKING]%s\n", indent, colorThink, colorReset)
			text := wrapText(sanitizeContent(block.Text), 80-len(indent))
			for _, line := range strings.Split(text, "\n") {
				fmt.Printf("%s%s%s%s\n", indent, colorDim, line, colorReset)
			}
		} else if block.Text != "" {
			fmt.Printf("%s%s[thinking collapsed...]%s\n", indent, colorDim, colorReset)
		}

	case "tool_use":
		resultTools[block.ToolID] = block.ToolName
		fmt.Printf("\n%s%s[TOOL: %s]%s\n", indent, colorTool, block.ToolName, colorReset)
		if block.ToolInput != nil {
			printToolInput(block.ToolInput, indent+"  ", whole)
		}

	case "image":
		fmt.Printf("%s%s[IMAGE: %s]%s\n", indent, colorDim, block.MediaType, colorReset)
	}
}

func printCompacted(msg *parser.Message, indent string, whole bool) {
	fmt.Printf("\n%s%s═══ [COMPACTED] ═══%s\n", indent, colorCompact, colorReset)
	for _, block := range msg.Content {
		if block.Type == "text" && block.Text != "" {
			summary := sanitizeContent(block.Text)
			if !whole && len(summary) > 200 {
				summary = summary[:197] + "..."
			}
			fmt.Printf("%s%s%s%s\n", indent, colorDim, summary, colorReset)
		}
	}
	fmt.Printf("%s%s═══════════════════%s\n", indent, colorCompact, colorReset)
}

// A call is worth more lines than its output: the command is short and
// says what was done. A failure is worth reading further than a success.
const (
	callLineWidth    = 160
	inputLines       = 12
	outputLines      = 4
	errorOutputLines = 10
)

func printToolInput(input any, indent string, whole bool) {
	fields, ok := input.(map[string]any)
	if !ok {
		if text, isText := input.(string); isText {
			printLines(text, indent, inputLines, "", whole)
		} else {
			printLines(compactJSON(input), indent, inputLines, "", whole)
		}
		return
	}
	for _, key := range inputKeys(fields) {
		text, isText := fields[key].(string)
		if !isText {
			text = compactJSON(fields[key])
		}
		if text = strings.TrimRight(text, "\n"); strings.Contains(text, "\n") {
			fmt.Printf("%s%s:\n", indent, key)
			printLines(text, indent+"  ", inputLines, "", whole)
		} else {
			printLines(key+": "+text, indent, inputLines, "", whole)
		}
	}
}

func printToolResult(block parser.ContentBlock, indent, ts string, whole bool) {
	tool := block.ToolName
	if tool == "" {
		tool = resultTools[block.ToolID]
	}
	label, color, lines := "RESULT", colorDim, outputLines
	if block.IsError {
		label, color, lines = "ERROR", colorError, errorOutputLines
	}
	if tool != "" {
		label += ": " + tool
	}
	fmt.Printf("\n%s%s[%s] %s%s\n", indent, color, label, ts, colorReset)
	if text := strings.Trim(ResultText(block.ToolResult), "\n"); text != "" {
		printLines(text, indent+"  ", lines, colorDim, whole)
	}
}

// printLines prints the first lines of a text, each cut to a width, and
// says how many it left out; whole prints all of it.
func printLines(text, indent string, limit int, color string, whole bool) {
	reset := ""
	if color != "" {
		reset = colorReset
	}
	lines := strings.Split(sanitizeContent(text), "\n")
	if color == "" {
		lines = breakLines(lines, callLineWidth) // input: a long command is read to its end
	}
	left := len(lines) - limit
	if left > 0 && !whole {
		lines = lines[:limit]
		callsCut = true
	}
	for _, line := range lines {
		if r := []rune(line); len(r) > callLineWidth && !whole {
			line = string(r[:callLineWidth-3]) + "..."
			callsCut = true
		}
		fmt.Printf("%s%s%s%s\n", indent, color, line, reset)
	}
	if left > 0 && !whole {
		fmt.Printf("%s%s... (%d more lines)%s\n", indent, colorDim, left, colorReset)
	}
}

func breakLines(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		r := []rune(line)
		for len(r) > width {
			out = append(out, string(r[:width]))
			r = r[width:]
		}
		out = append(out, string(r))
	}
	return out
}

func hasText(msg *parser.Message) bool {
	for _, block := range msg.Content {
		if block.Type != "tool_result" {
			return true
		}
	}
	return false
}

func printSeparator() {
	fmt.Println(strings.Repeat("─", 60))
}

func wrapText(text string, width int) string {
	if width <= 0 {
		width = 80
	}

	var result strings.Builder
	lines := strings.Split(text, "\n")

	for i, line := range lines {
		if i > 0 {
			result.WriteString("\n")
		}

		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}

		lineLen := 0
		for j, word := range words {
			if j > 0 && lineLen+len(word)+1 > width {
				result.WriteString("\n")
				lineLen = 0
			} else if j > 0 {
				result.WriteString(" ")
				lineLen++
			}
			result.WriteString(word)
			lineLen += len(word)
		}
	}

	return result.String()
}
