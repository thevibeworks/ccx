package codex

import (
	"bytes"

	"github.com/thevibeworks/ccx/internal/parser"
)

// searchLine is what a search needs of a rollout line (see parser.Search).
// What the tools returned is half of a store of rollouts. An output is cut
// only where it goes to the reader as text; the first lines, which say how
// the call went, are never cut. The keys are those of
// functionCallOutputPayload, customToolCallOutputPayload and completedItem.
func searchLine(find *parser.Search, line []byte) []byte {
	if len(line) < 1024 {
		return line
	}
	switch string(parser.Field(line, "payload", "type")) {
	case `"function_call_output"`, `"custom_tool_call_output"`:
		return find.CutOutput(line, isJSON, "payload", "output")
	case `"item_completed"`:
		switch string(parser.Field(line, "payload", "item", "type")) {
		case `"CommandExecution"`:
			return find.CutOutput(line, isJSON, "payload", "item", "aggregated_output")
		case `"Reasoning"`:
			return nil // the parser takes thinking from other records
		}
	case `"reasoning"`:
		return find.CutSealed(line, "payload", "encrypted_content")
	}
	return line
}

// isJSON reports whether an output is a string that parseEmbeddedJSON would
// open. The text in it is encoded twice, and a part of it is not JSON.
func isJSON(raw []byte) bool {
	text, isString := bytes.CutPrefix(raw, []byte(`"`))
	if !isString {
		return false
	}
	for _, start := range []string{"{", "[", " ", `\n`, `\t`, `\r`} {
		if bytes.HasPrefix(text, []byte(start)) {
			return true
		}
	}
	return false
}
