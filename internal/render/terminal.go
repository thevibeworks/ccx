package render

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/trace"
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
	// Paint is the house's: the human in one color, the rest in ink. None
	// is plain text, which grep can read.
	Paint trace.Paint
	// Failed paints what went wrong.
	Failed func(string) string
	// Address says where a message stands, "3" or "3.4", by its id.
	Address map[string]string
	// Target is the id of the message somebody came to see: nothing in it
	// is collapsed or cut.
	Target string
}

// Terminal prints the conversation the way `ccx trace` prints its outline:
// addresses in the margin, the human's words under theirs, and every call
// followed by what it returned.
func Terminal(session *parser.Session, opts TerminalOptions) error {
	p := &printer{out: os.Stdout, opts: opts, cwd: session.CWD, margin: 5, results: map[string]parser.ContentBlock{}, names: map[string]string{}, paired: map[string]bool{}}
	for _, address := range opts.Address {
		p.margin = max(p.margin, len(address)+1)
	}
	for _, m := range parser.FlattenSessionMessages(session) {
		for _, b := range m.Content {
			switch {
			case b.Type == "tool_use":
				p.names[b.ToolID] = b.ToolName
			case b.Type == "tool_result" && b.ToolID != "" && (opts.Target == "" || m.UUID != opts.Target):
				p.results[b.ToolID] = b
			}
		}
	}

	if label := session.Label(); label != "" {
		p.line(0, p.strong(sanitizeContent(strings.Join(strings.Fields(label), " "))))
	}
	p.line(0, p.quiet(fmt.Sprintf("%s  %s  %d messages, %d calls", session.ID, when.Stamp(session.StartTime), session.Stats.MessageCount, session.Stats.ToolCalls)))

	messages := session.RootMessages
	if opts.FlatMode { // no indentation, not no children
		messages = parser.FlattenSessionMessages(session)
	}
	for _, msg := range messages {
		p.message(msg, 0)
	}
	if p.cut {
		p.line(0, "\n"+p.quiet(fmt.Sprintf("Calls are cut to a few lines. Whole: ccx trace %s --turn N.M --tools", session.ID)))
	}
	if p.thought {
		p.line(0, p.quiet("The thinking is left out: --show-thinking"))
	}
	return p.err
}

type printer struct {
	out    io.Writer
	opts   TerminalOptions
	cwd    string
	margin int
	// A result belongs under its call. results has them by call id, paired
	// those already printed there, names the tool of each call: Claude
	// Code's results carry the id alone.
	results map[string]parser.ContentBlock
	names   map[string]string
	paired  map[string]bool
	cut     bool // something was shortened
	thought bool // thinking was left out
	err     error
}

func (p *printer) line(indent int, text string) {
	if _, err := fmt.Fprintln(p.out, strings.Repeat(" ", indent)+text); err != nil && p.err == nil {
		p.err = err
	}
}

func apply(paint func(string) string, text string) string {
	if paint == nil || text == "" {
		return text
	}
	return paint(text)
}

func (p *printer) you(text string) string    { return apply(p.opts.Paint.You, text) }
func (p *printer) strong(text string) string { return apply(p.opts.Paint.Strong, text) }
func (p *printer) quiet(text string) string  { return apply(p.opts.Paint.Quiet, text) }

func (p *printer) message(msg *parser.Message, depth int) {
	whole := p.opts.Target != "" && msg.UUID == p.opts.Target
	indent := depth * 2
	if msg.IsCompacted {
		p.compacted(msg, indent, whole)
		p.children(msg, depth)
		return
	}
	if msg.IsSidechain && !p.opts.ShowAgents && !whole {
		return
	}

	address := fmt.Sprintf("%-*s", p.margin, p.opts.Address[msg.UUID])
	at := when.Clock(msg.Timestamp)
	paint := func(line string) string { return line }
	switch {
	case msg.Kind == parser.KindToolResult && !hasText(msg):
		// The user's role, not the user's words: each result is headed by
		// its tool.
	case msg.Kind == parser.KindInterjection:
		p.line(0, "\n"+strings.Repeat(" ", indent+p.margin)+p.you("you stepped in")+p.quiet("  "+at))
		paint = p.strong
	case msg.IsSidechain && msg.Type == "user":
		// The agent that started this one wrote it.
		p.line(0, "\n"+strings.Repeat(" ", indent)+p.quiet(address+"brief  "+at))
	case msg.Kind == parser.KindUserPrompt || msg.Kind == parser.KindCommand:
		p.line(0, "\n"+strings.Repeat(" ", indent)+p.you(address+"you")+p.quiet("  "+at))
		paint = p.strong
	case msg.Type == "user":
		p.line(0, "\n"+strings.Repeat(" ", indent)+address+p.quiet("not typed by you  "+at))
	case msg.Type == "assistant" && saysText(msg):
		who := "agent"
		if msg.IsSidechain {
			who = "subagent"
		}
		p.line(0, "\n"+strings.Repeat(" ", indent)+p.quiet(address+who+"  "+at))
	}
	indent += p.margin
	for _, block := range msg.Shown() {
		switch block.Type {
		case "text":
			for _, line := range strings.Split(wrapText(strings.Trim(sanitizeContent(block.Text), "\n"), max(40, 84-indent)), "\n") {
				p.line(indent, paint(line))
			}
		case "thinking":
			p.thinking(block.Text, indent, whole)
		case "tool_use":
			p.call(block, indent, whole)
		case "tool_result":
			if !p.paired[block.ToolID] || whole {
				p.result(block, indent, whole, true)
			}
		case "image":
			p.line(indent, p.quiet("(image, "+block.MediaType+")"))
		}
	}
	p.children(msg, depth)
}

func saysText(msg *parser.Message) bool {
	for _, b := range msg.Content {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			return true
		}
	}
	return false
}

func (p *printer) children(msg *parser.Message, depth int) {
	if p.opts.FlatMode {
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
		p.message(child, childDepth)
	}
}

func (p *printer) thinking(text string, indent int, whole bool) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if !p.opts.ShowThinking && !whole {
		p.thought = true
		return
	}
	p.line(indent, p.quiet("thinking"))
	for _, line := range strings.Split(wrapText(sanitizeContent(text), max(40, 82-indent)), "\n") {
		p.line(indent+2, p.quiet(line))
	}
}

func (p *printer) compacted(msg *parser.Message, indent int, whole bool) {
	p.line(0, "\n"+strings.Repeat(" ", indent+p.margin)+p.strong("The context was compacted")+p.quiet("  "+when.Clock(msg.Timestamp)))
	for _, block := range msg.Content {
		if block.Type == "text" && block.Text != "" {
			summary := sanitizeContent(block.Text)
			if r := []rune(summary); !whole && len(r) > 200 {
				summary = string(r[:197]) + "..."
			}
			for _, line := range strings.Split(summary, "\n") {
				p.line(indent+p.margin, p.quiet(line))
			}
		}
	}
}

// A call is worth more lines than its output: the command is short and
// says what was done. A failure is worth reading further than a success.
const (
	callLineWidth    = 160
	inputLines       = 12
	outputLines      = 4
	errorOutputLines = 10
)

// leadKeys are the arguments that say what a call was, on its own line.
var leadKeys = []string{"command", "file_path", "notebook_path", "pattern", "query", "url", "skill", "description", "path"}

// call prints one call, then what it returned.
func (p *printer) call(block parser.ContentBlock, indent int, whole bool) {
	fields, _ := block.ToolInput.(map[string]any)
	lead, leadKey := "", ""
	for _, key := range leadKeys {
		text, _ := fields[key].(string)
		if text = strings.TrimRight(text, "\n"); text != "" && !strings.Contains(text, "\n") && len([]rune(text)) <= callLineWidth {
			lead, leadKey = sanitizeContent(text), key
			if p.cwd != "" {
				lead = strings.TrimPrefix(lead, strings.TrimRight(p.cwd, "/")+"/")
			}
			break
		}
	}
	line := p.strong(sanitizeContent(block.ToolName))
	if lead != "" {
		line += "  " + lead
	}
	p.line(indent, line)
	if fields == nil {
		if text, isText := block.ToolInput.(string); isText {
			p.lines(text, indent+2, inputLines, nil, whole)
		} else if block.ToolInput != nil {
			p.lines(compactJSON(block.ToolInput), indent+2, inputLines, nil, whole)
		}
	}
	for _, key := range inputKeys(fields) {
		if key == leadKey {
			continue
		}
		text, isText := fields[key].(string)
		if !isText {
			text = compactJSON(fields[key])
		}
		if text = strings.TrimRight(text, "\n"); strings.Contains(text, "\n") {
			p.line(indent+2, key+":")
			p.lines(text, indent+4, inputLines, nil, whole)
		} else {
			p.lines(key+": "+text, indent+2, inputLines, nil, whole)
		}
	}
	if result, ok := p.results[block.ToolID]; ok && block.ToolID != "" {
		p.paired[block.ToolID] = true
		p.result(result, indent, whole, false)
	}
}

// result prints what a call returned. Away from its call it is headed by
// the name of its tool.
func (p *printer) result(block parser.ContentBlock, indent int, whole, alone bool) {
	limit, paint := outputLines, p.opts.Paint.Quiet
	word := "result"
	if block.IsError {
		limit, word = errorOutputLines, "failed"
	}
	if alone {
		tool := block.ToolName
		if tool == "" {
			tool = p.names[block.ToolID]
		}
		word = strings.TrimSpace(word + " of " + tool)
		if tool == "" {
			word = "result of a call"
		}
	}
	if block.IsError {
		p.line(indent+2, apply(p.opts.Failed, word))
	} else if alone {
		p.line(indent, p.quiet(word))
	}
	if text := strings.Trim(ResultText(block.ToolResult), "\n"); text != "" {
		p.lines(text, indent+2, limit, func(s string) string { return apply(paint, s) }, whole)
	}
}

// lines prints the first lines of a text, each cut to a width, and says
// how many it left out; whole prints all of it. A nil paint is input: a
// long command is read to its end, so it is broken and not cut.
func (p *printer) lines(text string, indent, limit int, paint func(string) string, whole bool) {
	lines := strings.Split(sanitizeContent(text), "\n")
	if paint == nil {
		lines, paint = breakLines(lines, callLineWidth), func(s string) string { return s }
	}
	left := len(lines) - limit
	if left > 0 && !whole {
		lines = lines[:limit]
		p.cut = true
	}
	for _, line := range lines {
		if r := []rune(line); len(r) > callLineWidth && !whole {
			line = string(r[:callLineWidth-3]) + "..."
			p.cut = true
		}
		p.line(indent, paint(line))
	}
	if left > 0 && !whole {
		more := "lines"
		if left == 1 {
			more = "line"
		}
		p.line(indent, p.quiet(fmt.Sprintf("... %d more %s", left, more)))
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
