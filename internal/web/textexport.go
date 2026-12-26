package web

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/render"
	"github.com/thevibeworks/ccx/internal/when"
)

// Plain-text exports of a parsed session: Markdown, Org and the CLI's
// own /export layout.

func flattenMessages(messages []*parser.Message) []*parser.Message {
	var result []*parser.Message
	var flatten func(msgs []*parser.Message)
	flatten = func(msgs []*parser.Message) {
		for _, msg := range msgs {
			result = append(result, msg)
			if len(msg.Children) > 0 {
				flatten(msg.Children)
			}
		}
	}
	flatten(messages)
	return result
}

func exportMarkdown(s *parser.Session) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Session %s\n\n", s.ID))
	b.WriteString(fmt.Sprintf("**Started:** %s\n\n", when.Second(s.StartTime)+" "+when.Zone(s.StartTime)))
	b.WriteString(fmt.Sprintf("**Messages:** %d | **Tools:** %d\n\n---\n\n", s.Stats.MessageCount, s.Stats.ToolCalls))

	// Flatten and export with proper hierarchy based on Kind
	allMsgs := flattenMessages(s.RootMessages)
	for _, msg := range allMsgs {
		exportMessageMd(&b, msg)
	}
	return b.String()
}

func exportMessageMd(b *strings.Builder, msg *parser.Message) {
	// Use Kind for proper formatting, not depth-based indentation
	switch msg.Kind {
	case parser.KindCompactSummary:
		b.WriteString("---\n## ◇ CONTEXT COMPACTED\n\n")
	case parser.KindUserPrompt:
		b.WriteString(fmt.Sprintf("## ▶ USER (%s)\n\n", when.Clock(msg.Timestamp)))
	case parser.KindInterjection:
		b.WriteString(fmt.Sprintf("### ▶ USER, while the agent worked (%s)\n\n", when.Clock(msg.Timestamp)))
	case parser.KindCommand:
		b.WriteString(fmt.Sprintf("## ⌘ %s (%s)\n\n", msg.CommandName, when.Clock(msg.Timestamp)))
		if msg.CommandArgs != "" {
			b.WriteString(msg.CommandArgs + "\n\n")
		}
		return
	case parser.KindMeta:
		b.WriteString(fmt.Sprintf("> *System Instructions* (%s)\n\n", when.Clock(msg.Timestamp)))
	case parser.KindAssistant:
		b.WriteString(fmt.Sprintf("### ● ASSISTANT (%s)\n\n", when.Clock(msg.Timestamp)))
	case parser.KindToolResult:
		// Tool results are inline, no header
	default:
		b.WriteString(fmt.Sprintf("### %s (%s)\n\n", msg.Type, when.Clock(msg.Timestamp)))
	}

	for _, block := range msg.Shown() {
		switch block.Type {
		case "text":
			b.WriteString(block.Text + "\n\n")
		case "thinking":
			b.WriteString("> *∴ Thinking...*\n\n")
		case "tool_use":
			b.WriteString(fmt.Sprintf("#### ● %s\n\n", block.ToolName))
			if block.ToolInput != nil {
				if inputJSON, err := json.MarshalIndent(block.ToolInput, "", "  "); err == nil {
					b.WriteString("```json\n" + string(inputJSON) + "\n```\n\n")
				}
			}
		case "tool_result":
			result := render.ResultText(block.ToolResult)
			b.WriteString("```\n" + result + "\n```\n\n")
		}
	}
}

func exportOrg(s *parser.Session) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("#+TITLE: Session %s\n", s.ID))
	b.WriteString(fmt.Sprintf("#+DATE: %s\n\n", when.Stamp(s.StartTime)))

	// Flatten and export with proper hierarchy based on Kind
	allMsgs := flattenMessages(s.RootMessages)
	for _, msg := range allMsgs {
		exportMessageOrg(&b, msg)
	}
	return b.String()
}

func exportMessageOrg(b *strings.Builder, msg *parser.Message) {
	// Use Kind for proper formatting, max 3 levels
	switch msg.Kind {
	case parser.KindCompactSummary:
		b.WriteString("* ◇ CONTEXT COMPACTED\n")
	case parser.KindUserPrompt:
		b.WriteString(fmt.Sprintf("* ▶ USER [%s]\n", when.Clock(msg.Timestamp)))
	case parser.KindInterjection:
		b.WriteString(fmt.Sprintf("** ▶ USER, while the agent worked [%s]\n", when.Clock(msg.Timestamp)))
	case parser.KindCommand:
		b.WriteString(fmt.Sprintf("* ⌘ %s [%s]\n", msg.CommandName, when.Clock(msg.Timestamp)))
		if msg.CommandArgs != "" {
			b.WriteString(msg.CommandArgs + "\n")
		}
		return
	case parser.KindMeta:
		b.WriteString(fmt.Sprintf("** System Instructions [%s]\n", when.Clock(msg.Timestamp)))
	case parser.KindAssistant:
		b.WriteString(fmt.Sprintf("** ● ASSISTANT [%s]\n", when.Clock(msg.Timestamp)))
	case parser.KindToolResult:
		// Tool results inline
	default:
		b.WriteString(fmt.Sprintf("** %s [%s]\n", msg.Type, when.Clock(msg.Timestamp)))
	}

	for _, block := range msg.Shown() {
		switch block.Type {
		case "text":
			b.WriteString(block.Text + "\n")
		case "thinking":
			b.WriteString("/∴ Thinking.../\n")
		case "tool_use":
			b.WriteString(fmt.Sprintf("*** ● %s\n", block.ToolName))
			if block.ToolInput != nil {
				if inputJSON, err := json.MarshalIndent(block.ToolInput, "", "  "); err == nil {
					b.WriteString("#+BEGIN_SRC json\n" + string(inputJSON) + "\n#+END_SRC\n")
				}
			}
		case "tool_result":
			result := render.ResultText(block.ToolResult)
			b.WriteString("#+BEGIN_EXAMPLE\n" + result + "\n#+END_EXAMPLE\n")
		}
	}
}

// generateExportFilename creates a filename matching /export CLI style
// Format: YYYY-MM-DD-first-words-of-summary.txt
func generateExportFilename(s *parser.Session) string {
	date := when.Day(s.StartTime)
	summary := strings.ToLower(s.Label())
	// Remove special characters, keep only alphanumeric and spaces
	var clean strings.Builder
	for _, r := range summary {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == ' ' {
			clean.WriteRune(r)
		}
	}
	words := strings.Fields(clean.String())
	if len(words) > 6 {
		words = words[:6]
	}
	slug := strings.Join(words, "-")
	if len(slug) > 50 {
		slug = slug[:50]
	}
	if slug == "" {
		slug = "session"
	}
	return fmt.Sprintf("%s-%s.txt", date, slug)
}

// exportTxt exports session in CLI-style text format
func exportTxt(s *parser.Session) string {
	var b strings.Builder

	// Header like CLI export
	b.WriteString("\n")
	b.WriteString(" * ▐▛███▜▌ *   ccx sessions\n")
	b.WriteString("* ▝▜█████▛▘ *\n")
	b.WriteString(" *  ▘▘ ▝▝  *\n")
	b.WriteString("\n")

	allMsgs := flattenMessages(s.RootMessages)
	for _, msg := range allMsgs {
		exportMessageTxt(&b, msg)
	}
	return b.String()
}

func exportMessageTxt(b *strings.Builder, msg *parser.Message) {
	switch msg.Kind {
	case parser.KindCompactSummary:
		b.WriteString("══════════════════ Conversation compacted ═════════════════\n\n")
	case parser.KindUserPrompt, parser.KindInterjection:
		b.WriteString(fmt.Sprintf("> %s\n\n", msg.Said()))
	case parser.KindCommand:
		b.WriteString(fmt.Sprintf("> %s %s\n\n", msg.CommandName, msg.CommandArgs))
	case parser.KindMeta:
		// Skip meta in text export
	case parser.KindAssistant:
		b.WriteString("● " + getFirstTextContent(msg) + "\n\n")
		for _, block := range msg.Content {
			if block.Type == "tool_use" {
				preview := ""
				if m, ok := block.ToolInput.(map[string]any); ok {
					if p, ok := m["pattern"].(string); ok {
						preview = p
					} else if p, ok := m["command"].(string); ok {
						preview = p
					} else if p, ok := m["file_path"].(string); ok {
						preview = p
					}
				}
				b.WriteString(fmt.Sprintf("● %s(%s)\n", block.ToolName, preview))
			}
		}
	case parser.KindToolResult:
		// Skip standalone tool results
	}
}

func getFirstTextContent(msg *parser.Message) string {
	for _, block := range msg.Content {
		if block.Type == "text" && block.Text != "" {
			return block.Text
		}
	}
	return ""
}
