package render

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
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
		colorDim, session.StartTime.Format("2006-01-02 15:04"),
		session.Stats.MessageCount, session.Stats.ToolCalls, colorReset)

	printSeparator()

	for _, msg := range session.RootMessages {
		printMessage(msg, 0, opts)
	}

	return nil
}

func printMessage(msg *parser.Message, depth int, opts TerminalOptions) {
	indent := strings.Repeat("  ", depth)

	whole := opts.Target != "" && msg.UUID == opts.Target
	if msg.IsCompacted {
		printCompacted(msg, indent, whole)
		return
	}

	if msg.IsSidechain && !opts.ShowAgents && !whole {
		return
	}

	ts := msg.Timestamp.Format("15:04:05")

	switch msg.Type {
	case "user":
		fmt.Printf("\n%s%s%s[USER] %s%s\n", indent, colorBold, colorUser, ts, colorReset)
	case "assistant":
		fmt.Printf("\n%s%s%s[ASSISTANT] %s%s\n", indent, colorBold, colorAssist, ts, colorReset)
	}

	for _, block := range msg.Shown() {
		printContentBlock(block, indent, opts, whole)
	}

	if !opts.FlatMode {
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
		fmt.Printf("\n%s%s[TOOL: %s]%s\n", indent, colorTool, block.ToolName, colorReset)
		if block.ToolInput != nil {
			printToolInput(block.ToolInput, indent+"  ", whole)
		}

	case "tool_result":
		label := "[RESULT]"
		color := colorDim
		if block.IsError {
			label = "[ERROR]"
			color = colorError
		}
		fmt.Printf("%s%s%s%s\n", indent, color, label, colorReset)
		if block.ToolResult != nil {
			printToolResult(block.ToolResult, indent+"  ", whole)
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

func printToolInput(input any, indent string, whole bool) {
	switch v := input.(type) {
	case map[string]any:
		for _, key := range sortedKeys(v) {
			val := v[key]
			if !whole && (key == "content" || key == "input") {
				continue
			}
			valStr := sanitizeContent(fmt.Sprintf("%v", val))
			if !whole && len(valStr) > 60 {
				valStr = valStr[:57] + "..."
			}
			fmt.Printf("%s%s: %s\n", indent, key, valStr)
		}
	case string:
		v = sanitizeContent(v)
		if !whole && len(v) > 100 {
			v = v[:97] + "..."
		}
		fmt.Printf("%s%s\n", indent, v)
	}
}

func printToolResult(result any, indent string, whole bool) {
	switch v := result.(type) {
	case string:
		lines := strings.Split(sanitizeContent(v), "\n")
		maxLines := 10
		if whole {
			for _, line := range lines {
				fmt.Printf("%s%s%s%s\n", indent, colorDim, line, colorReset)
			}
			return
		}
		if len(lines) > maxLines {
			for _, line := range lines[:maxLines] {
				if len(line) > 80 {
					line = line[:77] + "..."
				}
				fmt.Printf("%s%s%s%s\n", indent, colorDim, line, colorReset)
			}
			fmt.Printf("%s%s... (%d more lines)%s\n", indent, colorDim, len(lines)-maxLines, colorReset)
		} else {
			for _, line := range lines {
				if len(line) > 80 {
					line = line[:77] + "..."
				}
				fmt.Printf("%s%s%s%s\n", indent, colorDim, line, colorReset)
			}
		}
	default:
		fmt.Printf("%s%s%s%s\n", indent, colorDim, sanitizeContent(fmt.Sprintf("%v", v)), colorReset)
	}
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
