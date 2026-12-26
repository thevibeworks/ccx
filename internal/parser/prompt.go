package parser

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// The text of a user record is not only what the human said. Claude Code
// wraps what they pasted in <pasted_content id="..."> and puts lines of
// its own beside their words in <system-reminder>. This file is the one
// place that tells these apart; everything that shows, names or counts a
// prompt asks it.

type PromptPartKind int

const (
	PromptTyped    PromptPartKind = iota
	PromptPasted                  // the human sent it, somebody else may have written it
	PromptReminder                // the harness wrote it
)

type PromptPart struct {
	Kind PromptPartKind
	Text string
}

// promptTag opens a wrapper. It stands at the start of a line; a sentence
// about <pasted_content> does not open one.
var promptTag = regexp.MustCompile(`(?m)^<(pasted_content|system-reminder)((?:\s[^<>\n]*)?)>`)

// SplitPrompt divides the text of a user record into what was typed, what
// was pasted and what the harness added, in order. Parts that are only
// white space are left out.
func SplitPrompt(text string) []PromptPart {
	var parts []PromptPart
	add := func(kind PromptPartKind, s string) {
		if s = trimBlank(s); s != "" {
			parts = append(parts, PromptPart{kind, s})
		}
	}
	for strings.Contains(text, "<pasted_content") || strings.Contains(text, "<system-reminder") {
		g := promptTag.FindStringSubmatchIndex(text)
		if g == nil {
			break
		}
		add(PromptTyped, text[:g[0]])
		name, attrs := text[g[2]:g[3]], text[g[4]:g[5]]
		text = strings.TrimLeft(text[g[1]:], " ")
		kind := PromptPasted
		if name == "system-reminder" {
			kind = PromptReminder
		}
		body, rest, closed := cutClosingTag(text, name, attrs)
		if !closed && kind == PromptReminder {
			kind = PromptTyped // no end in sight: do not hide what may be the human's
		}
		add(kind, body)
		text = rest
	}
	add(PromptTyped, text)
	return parts
}

// cutClosingTag splits text at the end of a wrapper. Since late 2026 the
// closing tag repeats the id of the opening one, which tells it from a
// tag inside the pasted text; before that it is bare. Without an end the
// wrapper holds the rest.
func cutClosingTag(text, name, attrs string) (body, rest string, closed bool) {
	if attrs != "" {
		if body, rest, closed = strings.Cut(text, "</"+name+attrs+">"); closed {
			return body, rest, true
		}
	}
	if body, rest, closed = strings.Cut(text, "</"+name+">"); closed {
		return body, rest, true
	}
	if at := strings.Index(text, "</"+name+" "); at >= 0 { // an id that does not match
		if end := strings.IndexByte(text[at:], '>'); end >= 0 {
			return text[:at], text[at+end+1:], true
		}
	}
	return text, "", false
}

// HumanText is what the human said in the text of a user record: typed
// and pasted, without the tags and without the harness's lines.
func HumanText(text string) string {
	if !strings.Contains(text, "<pasted_content") && !strings.Contains(text, "<system-reminder") {
		return trimBlank(text)
	}
	var said []string
	for _, p := range SplitPrompt(text) {
		if p.Kind != PromptReminder {
			said = append(said, p.Text)
		}
	}
	return strings.Join(said, "\n")
}

// MidTurnPrompt returns what the human typed while the agent was at work,
// as message content (a string or blocks), from the attachment of a
// transcript line. Claude Code hands such a message to the agent between two
// calls and records it as a queued_command attachment, never as a user line.
//
// The same queue brings the agent the news of background tasks, words of
// other agents and the client's own "go on". Those name another origin, and
// so may others that do not exist yet: only "human" is the human. Versions
// up to 2.1.177 name no origin; there the mode of a typed prompt decides.
func MidTurnPrompt(attachment json.RawMessage) (content any, ok bool) {
	if !bytes.Contains(attachment, []byte(`"queued_command"`)) {
		return nil, false // most attachments are something else, and some are large
	}
	var queued struct {
		Type        string `json:"type"`
		Prompt      any    `json:"prompt"`
		CommandMode string `json:"commandMode"`
		IsMeta      bool   `json:"isMeta"`
		Origin      *struct {
			Kind string `json:"kind"`
		} `json:"origin"`
	}
	if json.Unmarshal(attachment, &queued) != nil ||
		queued.Type != "queued_command" || queued.CommandMode != "prompt" || queued.IsMeta ||
		queued.Origin != nil && queued.Origin.Kind != "human" {
		return nil, false
	}
	text := extractTextFromContent(queued.Prompt)
	switch kind, harness := ClassifyUserText(text); {
	case kind == KindCommand:
		return CommandLine(text), true // as it was typed; it opens no turn
	case harness:
		return nil, false
	}
	return queued.Prompt, true
}

// trimBlank drops blank lines at both ends. It keeps the indentation of the
// first line: a pasted table or a piece of code needs it.
func trimBlank(s string) string {
	s = strings.TrimRight(s, " \t\r\n")
	body := strings.TrimLeft(s, " \t\r\n")
	return s[strings.LastIndexByte(s[:len(s)-len(body)], '\n')+1:]
}

// Said is what the human said in this message, or "" when they said
// nothing: a slash command reads "/name args".
func (m *Message) Said() string {
	if m == nil {
		return ""
	}
	if m.Kind == KindCommand {
		return strings.TrimSpace(m.CommandName + " " + m.CommandArgs)
	}
	var said []string
	for _, b := range m.Content {
		if b.Type == "text" {
			if text := HumanText(b.Text); text != "" {
				said = append(said, text)
			}
		}
	}
	return strings.Join(said, "\n\n")
}

// Shown is the message's content the way a reader should meet it: a
// prompt without its wrappers, a slash command as it was typed, and
// everything else as it is.
func (m *Message) Shown() []ContentBlock {
	switch m.Kind {
	case KindCommand:
		if said := m.Said(); said != "" {
			return []ContentBlock{{Type: "text", Text: said}}
		}
	case KindUserPrompt, KindInterjection:
		blocks := make([]ContentBlock, 0, len(m.Content))
		for _, b := range m.Content {
			if b.Type == "text" {
				if b.Text = HumanText(b.Text); b.Text == "" {
					continue
				}
			}
			blocks = append(blocks, b)
		}
		return blocks
	}
	return m.Content
}

// promptHeadline returns the first line a human wrote, or "" when the
// text is the harness's own and nobody wrote it.
func promptHeadline(text string) string {
	if _, harness := ClassifyUserText(text); harness {
		return ""
	}
	text = HumanText(text)
	if strings.HasPrefix(text, "<") {
		return ""
	}
	return firstLine(text)
}

// lineage finds what a conversation is about in the conversation as it
// stands. Editing or resending a prompt leaves the old one in the file, on
// a branch nobody went on with; the first line of the file can be a
// question the human took back.
type lineage struct {
	links     map[string]link
	last      string       // the newest message: the end of the branch that lives
	unlinked  bool         // some reply names no parent: the file has no branches to follow
	asks      []lineageAsk // in file order
	summaries []lineageAsk // titles in the form Claude Code used before ai-title
	answered  bool
}

// link says what a record follows.
type link struct {
	parent string
	answer bool // the record is the agent's
}

type lineageAsk struct {
	uuid, line string
	command    bool
}

// see takes in every record of the main transcript, whatever its type: a
// prompt can follow an attachment or a compaction marker.
func (l *lineage) see(raw *rawMessage) {
	if raw.UUID != "" {
		if l.links == nil {
			l.links = make(map[string]link)
		}
		parent := raw.ParentUUID
		if raw.LogicalParentUUID != "" {
			parent = raw.LogicalParentUUID
		}
		l.links[raw.UUID] = link{parent, raw.Type == "assistant"}
	}
	if raw.Type == "summary" && strings.TrimSpace(raw.Summary) != "" {
		l.summaries = append(l.summaries, lineageAsk{uuid: raw.LeafUUID, line: strings.TrimSpace(raw.Summary)})
	}
	if raw.IsSidechain || raw.Type != "user" && raw.Type != "assistant" {
		return
	}
	l.last = raw.UUID
	if raw.Type == "assistant" {
		l.answered = true
		l.unlinked = l.unlinked || raw.ParentUUID == ""
	}
}

// above is the nearest message a record follows, past the attachments and
// markers between them. "" when the file does not say.
func (l *lineage) above(uuid string, message func(uuid string) bool) string {
	seen := map[string]bool{}
	for at := l.links[uuid].parent; at != "" && !seen[at]; at = l.links[at].parent {
		if message(at) {
			return at
		}
		seen[at] = true
	}
	return ""
}

// ask notes the text of a user record that is neither meta nor a
// compaction summary. /clear is left out: it ended the conversation
// before this one and is written at the top of the new file.
func (l *lineage) ask(uuid, text string) {
	if line := promptHeadline(text); line != "" {
		l.asks = append(l.asks, lineageAsk{uuid: uuid, line: line})
	} else if line := firstLine(CommandLine(text)); line != "" && line != "/clear" {
		l.asks = append(l.asks, lineageAsk{uuid: uuid, line: line, command: true})
	}
}

// first is the first prompt on the living branch, or of the whole file
// when that branch has none. A session opened by a slash command and never
// prompted is named after the command, if the agent did anything with it.
// "" when there is nothing to go by.
func (l *lineage) first() string {
	pick := func(answered bool, alive func(uuid string) bool) string {
		command := ""
		for _, a := range l.asks {
			switch {
			case !alive(a.uuid):
			case !a.command:
				return a.line
			case command == "" && answered:
				command = a.line
			}
		}
		return command
	}
	if on, answered, whole := l.branch(); whole {
		if line := pick(answered, func(uuid string) bool { return on[uuid] }); line != "" {
			return line
		}
	}
	return pick(l.answered, func(string) bool { return true })
}

// branch is the way from the newest message back to the start. It is not
// whole when a link is missing, or when the way runs in a circle: a
// compaction that keeps the latest messages can point at one of them. Then
// it says nothing about the records it did not reach.
func (l *lineage) branch() (on map[string]bool, answered, whole bool) {
	if l.unlinked || l.last == "" {
		return nil, false, false
	}
	on = make(map[string]bool)
	for at := l.last; at != ""; {
		next, known := l.links[at]
		if !known || on[at] {
			return nil, false, false
		}
		on[at] = true
		answered = answered || next.answer
		at = next.parent
	}
	return on, answered, true
}

// title is the newest summary record that is about this conversation.
// Claude Code used to write those of other conversations into the file
// too; the message a summary ends on says whose it is.
func (l *lineage) title() string {
	for i := len(l.summaries) - 1; i >= 0; i-- {
		if _, here := l.links[l.summaries[i].uuid]; here {
			return l.summaries[i].line
		}
	}
	return ""
}
