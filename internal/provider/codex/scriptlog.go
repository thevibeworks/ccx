package codex

import (
	"encoding/json"
	"strings"
	"time"
)

// ScriptLog finds the calls code-mode scripts made for a consumer that
// reads a rollout line by line (sessionlog), by the parser's rules.
type ScriptLog struct {
	code  *codeMode
	calls map[string]bool // ids of the calls the model made itself
	lines map[string]int  // script call id -> its line
}

// ScriptCall is one call a script made. Tool is the name Codex gives it.
type ScriptCall struct {
	ID     string
	Tool   string
	Text   string   // what it ran, read or patched
	Paths  []string // the files a patch names
	Unread bool     // see parser.ContentBlock.Unread
}

func NewScriptLog() *ScriptLog {
	return &ScriptLog{code: newCodeMode(), calls: map[string]bool{}, lines: map[string]int{}}
}

// Line takes the next line of the rollout. Every line must be passed,
// in order: a call's record can come much later than the call.
func (l *ScriptLog) Line(n int, payload json.RawMessage, ts time.Time) {
	var header struct {
		Type   string `json:"type"`
		CallID string `json:"call_id"`
	}
	if json.Unmarshal(payload, &header) != nil {
		return
	}
	switch header.Type {
	case "custom_tool_call":
		var call customToolCallPayload
		if json.Unmarshal(payload, &call) == nil && l.code.call(call, ts, nil) {
			l.lines[call.CallID] = n
			return
		}
		l.calls[header.CallID] = true
	case "function_call":
		l.calls[header.CallID] = true
		var call functionCallPayload
		if json.Unmarshal(payload, &call) == nil {
			l.code.direct(call)
		}
	case "function_call_output":
		var out functionCallOutputPayload
		if json.Unmarshal(payload, &out) == nil {
			l.code.directReturned(out.CallID, out.Output, ts)
		}
	case "custom_tool_call_output":
		var out customToolCallOutputPayload
		if json.Unmarshal(payload, &out) == nil {
			l.code.returned(out.CallID, out.Output, ts, n, nil)
		}
	case "item_completed":
		if rec := decodeRecord(payload, ts); rec != nil {
			l.code.record(rec, n, nil)
		}
	}
}

// Calls returns the calls by the line of the script that made them, or
// of the record for one that is only on record.
func (l *ScriptLog) Calls() map[int][]ScriptCall {
	l.code.link(func(id string) bool { return l.calls[id] })
	out := make(map[int][]ScriptCall, len(l.code.scripts))
	for _, s := range l.code.scripts {
		line := l.lines[s.callID]
		for _, call := range l.code.made(s) {
			out[line] = append(out[line], call.logged())
		}
	}
	for _, rec := range l.code.alone {
		out[rec.line] = append(out[rec.line], rec.call().logged())
	}
	return out
}

func (c madeCall) logged() ScriptCall {
	call := ScriptCall{ID: c.use.ToolID, Tool: c.use.ToolName, Unread: c.use.Unread}
	input, _ := c.use.ToolInput.(map[string]any)
	text := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := input[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	switch call.Tool {
	case "Bash":
		call.Tool, call.Text = "exec_command", text("command", "note")
	case "WriteStdin":
		call.Tool, call.Text = "write_stdin", text("chars")
	case "ApplyPatch":
		call.Tool = "apply_patch"
		patch, ok := c.use.ToolInput.(string)
		if !ok {
			patch = text("patch", "input")
		}
		call.Paths = PatchPaths(patch)
		call.Text = strings.Join(call.Paths, ", ")
	case execTool:
		call.Text, _ = c.use.ToolInput.(string)
	default:
		call.Text = text("query", "path", "url", "prompt")
	}
	return call
}

// PatchPaths lists the files an apply_patch text names.
func PatchPaths(patch string) []string {
	var paths []string
	for _, line := range strings.Split(patch, "\n") {
		for _, op := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
			if p, ok := strings.CutPrefix(line, op); ok {
				paths = append(paths, strings.TrimSpace(p))
			}
		}
	}
	return paths
}
