package render

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/thevibeworks/ccx/internal/trace"
	"github.com/thevibeworks/ccx/internal/when"
)

// CallsText writes a trace.CallsReport for a person: every input and
// output whole, each under a line that says which call it is. Control
// bytes are dropped, as everywhere in the terminal; --json has them.
func CallsText(r *trace.CallsReport) string {
	var b strings.Builder
	scripts := map[string]trace.ScriptDetail{}
	for _, s := range r.Scripts {
		scripts[s.ToolID] = s
	}
	perStep := map[string]int{}
	for _, c := range r.Calls {
		perStep[c.Address]++
	}
	last := func(i int) bool { return i == len(r.Calls)-1 || r.Calls[i+1].Script != r.Calls[i].Script }

	for i, c := range r.Calls {
		fmt.Fprintf(&b, "=== %s [%d/%d] %s%s  %s%s\n", c.Address, c.Index, perStep[c.Address], c.Name, callTime(c), c.ToolID, callMarks(c))
		writeInput(&b, c.Input)
		switch {
		case c.NoResult:
			b.WriteString("--- no result in the transcript\n")
		default:
			b.WriteString("--- output\n")
			block(&b, ResultText(c.Output))
		}
		if c.Script != "" && last(i) {
			// After the calls: they are the answer, this is how they came
			// about, and it mostly repeats them.
			s := scripts[c.Script]
			fmt.Fprintf(&b, "=== %s the script that made the calls above (%s)  %s\n", c.Address, s.Tool, s.ToolID)
			block(&b, s.Source)
			if out := strings.TrimSpace(s.Output); out != "" && !shownBy(out, r.Calls[:i+1], c.Script) {
				b.WriteString("--- it printed\n")
				block(&b, out)
			}
		}
	}
	return b.String()
}

// shownBy reports whether what a script printed is just the output of
// one of its calls.
func shownBy(out string, calls []trace.CallDetail, script string) bool {
	for i := len(calls) - 1; i >= 0 && calls[i].Script == script; i-- {
		if strings.TrimSpace(ResultText(calls[i].Output)) == out {
			return true
		}
	}
	return false
}

func callTime(c trace.CallDetail) string {
	if c.Timestamp.IsZero() {
		return ""
	}
	return "  " + when.Clock(c.Timestamp)
}

func callMarks(c trace.CallDetail) string {
	var marks []string
	if c.Denied {
		marks = append(marks, "denied")
	}
	if c.IsError {
		marks = append(marks, "failed")
	}
	if c.NoStatus {
		marks = append(marks, "no exit status")
	}
	if c.Unread {
		marks = append(marks, "not read")
	}
	if len(marks) == 0 {
		return ""
	}
	return "  (" + strings.Join(marks, ", ") + ")"
}

// writeInput prints a call's arguments: the one that says what it does
// first, the others by name.
func writeInput(b *strings.Builder, input any) {
	fields, ok := input.(map[string]any)
	if !ok {
		if text, isText := input.(string); isText {
			block(b, text)
		} else if input != nil {
			block(b, compactJSON(input))
		}
		return
	}
	for _, k := range inputKeys(fields) {
		switch v := fields[k].(type) {
		case string:
			if v = strings.TrimSuffix(sanitizeContent(v), "\n"); strings.Contains(v, "\n") {
				fmt.Fprintf(b, "%s:\n%s\n", k, v)
			} else {
				fmt.Fprintf(b, "%s: %s\n", k, v)
			}
		default:
			fmt.Fprintf(b, "%s: %s\n", k, sanitizeContent(compactJSON(v)))
		}
	}
}

var leadingKeys = []string{"description", "file_path", "notebook_path", "path", "command", "patch", "old_string", "new_string", "content"}

func inputKeys(fields map[string]any) []string {
	rank := func(k string) int {
		for i, lead := range leadingKeys {
			if k == lead {
				return i
			}
		}
		return len(leadingKeys)
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := rank(keys[i]), rank(keys[j]); a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	return keys
}

func compactJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}

func block(b *strings.Builder, text string) {
	if text = strings.TrimRight(sanitizeContent(text), "\n"); text != "" {
		b.WriteString(text + "\n")
	}
}
