package render

import (
	"fmt"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/when"
)

// exportHuman renders only the human's words: every KindUserPrompt
// message in wire order, numbered, and between them, without a number,
// what they typed while the agent worked. Nothing else. Compaction
// replays re-emit identical user turns at different lines with the
// same timestamp, so turns are deduplicated on (timestamp, text).
//
// Each turn carries a stable anchor (turn ordinal + message UUID
// prefix) so downstream notes can cite "<session>#<uuid8>" and
// resolve it back to the transcript.
func exportHuman(session *parser.Session, opts ExportOptions) (string, error) {
	if session == nil {
		return "", fmt.Errorf("session is nil")
	}
	switch strings.ToLower(opts.Format) {
	case "", "md", "markdown":
	default:
		return "", fmt.Errorf("unsupported format for shape=human: %s (use md)", opts.Format)
	}

	flat := parser.FlattenSessionMessages(session)

	type turn struct {
		msg  *parser.Message
		text string
	}
	type dedupKey struct {
		ts   int64
		text string
	}
	seen := make(map[dedupKey]bool)
	var turns []turn
	raw, dropped, midTurn := 0, 0, 0

	for _, m := range flat {
		if m == nil || m.IsSidechain || m.Kind != parser.KindUserPrompt && m.Kind != parser.KindInterjection {
			continue
		}
		text := humanTurnText(m)
		if text == "" {
			continue
		}
		raw++
		k := dedupKey{ts: m.Timestamp.UnixNano(), text: text}
		if seen[k] {
			dropped++
			continue
		}
		seen[k] = true
		if m.Kind == parser.KindInterjection {
			midTurn++
		}
		turns = append(turns, turn{msg: m, text: text})
	}

	var md strings.Builder
	md.WriteString("# Human turns: " + truncateID(session.ID, 8) + "\n\n")
	if session.ProjectName != "" {
		md.WriteString("Project: " + session.ProjectName + "\n")
	}
	if !session.StartTime.IsZero() {
		md.WriteString("Started: " + when.Stamp(session.StartTime) + "\n")
	}
	md.WriteString(fmt.Sprintf("Turns: %d", len(turns)-midTurn))
	if midTurn > 0 {
		md.WriteString(fmt.Sprintf(", and %d typed while the agent worked", midTurn))
	}
	if dropped > 0 {
		md.WriteString(fmt.Sprintf(" (%d raw, %d replay duplicates dropped)", raw, dropped))
	}
	md.WriteString("\n\n---\n\n")

	n := 0
	for _, t := range turns {
		if t.msg.Kind == parser.KindInterjection {
			md.WriteString("## While the agent worked")
		} else {
			n++
			md.WriteString(fmt.Sprintf("## %d", n))
		}
		if !t.msg.Timestamp.IsZero() {
			md.WriteString("  ·  " + when.Second(t.msg.Timestamp))
		}
		if t.msg.UUID != "" {
			md.WriteString("  ·  " + truncateID(t.msg.UUID, 8))
		}
		md.WriteString("\n\n")
		md.WriteString(t.text)
		md.WriteString("\n\n---\n\n")
	}

	return md.String(), nil
}

// humanTurnText is what the human said, in full. Images become a
// placeholder so image-only turns still show up as turns instead of
// vanishing.
func humanTurnText(m *parser.Message) string {
	if said := m.Said(); said != "" {
		return said
	}
	images := 0
	for _, block := range m.Content {
		if block.Type == "image" {
			images++
		}
	}
	if images > 0 {
		return fmt.Sprintf("[%d image(s)]", images)
	}
	return ""
}
