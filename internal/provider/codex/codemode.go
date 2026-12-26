package codex

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// Codex code mode: the model has one tool, exec, whose input is a
// JavaScript program that calls the others. Counted as it is written, a
// session of 200 commands and 20 patches is "exec x200, 0 files edited".
//
// Two sources say what a script did. From 0.147 on (patches earlier) the
// harness writes an item_completed record for every command, patch,
// image and MCP call it ran, with the exit code and the output: those are
// facts, and they win. For what has no record, the script's source is
// read (jsscan.go). What neither shows is marked Unread, so that a count
// built on it is reported as unknown and not as zero.
//
// Pairing waits for the end of the file: a long command's record arrives
// many calls after the script that started it.

const execTool = "exec"

// callKind groups the script tools by the record the harness keeps.
type callKind string

const (
	callCommand callKind = "command"
	callPatch   callKind = "patch"
	callImage   callKind = "image"
	callMCP     callKind = "mcp"
	callWeb     callKind = "web"
	callDraw    callKind = "draw"
	callSleep   callKind = "sleep"
	callOther   callKind = "" // never recorded: write_stdin, update_plan, ...
)

func kindOfCall(tool string) callKind {
	switch {
	case tool == "exec_command":
		return callCommand
	case tool == "apply_patch":
		return callPatch
	case tool == "view_image":
		return callImage
	case strings.HasPrefix(tool, "mcp__"):
		return callMCP
	case tool == "web__run":
		return callWeb
	case strings.HasPrefix(tool, "image_gen__"):
		return callDraw
	case tool == "clock__sleep":
		return callSleep
	}
	return callOther
}

// record is one call as the harness wrote it down.
type record struct {
	id     string
	kind   callKind
	start  time.Time
	name   string
	input  any
	result any
	failed bool

	turn    string // the turn it was started in
	late    bool   // it came after that turn was over
	line    int
	message *parser.Message // where its result goes when it came after the script returned
}

// script is one exec call.
type script struct {
	callID  string
	source  string
	start   time.Time
	end     time.Time // zero until it returns
	endLine int
	// A script that takes long returns "running with cell ID 9" and works
	// on; cellEnd is when a wait call saw it finish.
	cell    string
	cellEnd time.Time
	output  scriptOutput
	scan    scriptScan
	records []*record

	message *parser.Message // the call; nil in the quick parse
	result  *parser.Message
}

// madeCall is one call a script made, with its result when there is one.
type madeCall struct {
	use    parser.ContentBlock
	result *parser.ContentBlock
	record *record
}

type codeMode struct {
	scripts  []*script
	byCall   map[string]*script
	records  []*record
	recorded map[callKind]bool
	harmless map[string]bool   // stored texts that cannot write (see scanScript)
	waits    map[string]string // wait call id -> the cell it waits for
	over     map[string]bool   // turn ids that have ended
	alone    []*record         // calls that are only in the file as records
}

func newCodeMode() *codeMode {
	return &codeMode{
		byCall:   map[string]*script{},
		recorded: map[callKind]bool{},
		harmless: map[string]bool{},
		waits:    map[string]string{},
		over:     map[string]bool{},
	}
}

// call registers an exec call and reports whether it is one: other
// custom tools, and an exec whose input is not a program, are not.
func (c *codeMode) call(payload customToolCallPayload, ts time.Time, message *parser.Message) bool {
	source, ok := payload.Input.(string)
	if payload.Name != execTool || !ok {
		return false
	}
	s := &script{callID: payload.CallID, source: source, start: ts, message: message}
	s.scan = scanScript(source, c.harmless)
	c.scripts = append(c.scripts, s)
	c.byCall[payload.CallID] = s
	return true
}

// returned registers what a script printed.
func (c *codeMode) returned(callID string, output any, ts time.Time, line int, message *parser.Message) bool {
	s := c.byCall[callID]
	if s == nil || !s.end.IsZero() {
		return false
	}
	s.output = readScriptOutput(output)
	s.end, s.endLine, s.result = ts, line, message
	if m := cellID.FindStringSubmatch(s.output.head); m != nil {
		s.cell = m[1]
	}
	return true
}

var cellID = regexp.MustCompile(`^Script running with cell ID (\S+)`)

// direct notes a call the model made itself: a wait resumes a script.
func (c *codeMode) direct(payload functionCallPayload) {
	if payload.Name != "wait" {
		return
	}
	var args struct {
		Cell json.RawMessage `json:"cell_id"`
	}
	if json.Unmarshal([]byte(payload.Arguments), &args) == nil {
		c.waits[payload.CallID] = strings.Trim(string(args.Cell), `"`) // a string or a number
	}
}

// directReturned notes that a cell finished, when a wait says so.
func (c *codeMode) directReturned(callID string, output any, ts time.Time) {
	cell := c.waits[callID]
	if cell == "" || readScriptOutput(output).state == scriptRunning {
		return
	}
	for i := len(c.scripts) - 1; i >= 0; i-- {
		if c.scripts[i].cell == cell && c.scripts[i].cellEnd.IsZero() {
			c.scripts[i].cellEnd = ts
			return
		}
	}
}

func (c *codeMode) record(rec *record, line int, message *parser.Message) {
	rec.line, rec.message = line, message
	rec.late = c.over[rec.turn]
	c.records = append(c.records, rec)
	c.recorded[rec.kind] = true
}

// turnOver notes that a turn ended: its task_complete or turn_aborted.
func (c *codeMode) turnOver(payload json.RawMessage) {
	var turn struct {
		ID string `json:"turn_id"`
	}
	if json.Unmarshal(payload, &turn) == nil && turn.ID != "" {
		c.over[turn.ID] = true
	}
}

// link gives every record to the script that was at work when the call
// started. known reports ids that belong to a call the model made itself;
// those are returned by id instead. A review or a fork can hold records
// and not the calls: they stand alone.
func (c *codeMode) link(known func(id string) bool) (direct map[string]*record) {
	direct = map[string]*record{}
	const slack = 50 * time.Millisecond // the two clocks are read apart
	for _, rec := range c.records {
		if known(rec.id) {
			direct[rec.id] = rec
			continue
		}
		by := func(end time.Time) bool { return end.IsZero() || !rec.start.After(end.Add(slack)) }
		// The script at work then. Of several called at once, the first:
		// they run in turn. If all had returned, one that was still
		// running in its cell; else the last, which left a promise behind.
		var working, parked, last *script
		for i := len(c.scripts) - 1; i >= 0; i-- {
			s := c.scripts[i]
			if s.start.After(rec.start.Add(slack)) {
				continue
			}
			if last == nil {
				last = s
			}
			if by(s.end) {
				working = s
				continue
			}
			if working != nil {
				break
			}
			if s.cell != "" && by(s.cellEnd) {
				parked = s
				break
			}
		}
		owner := last
		if parked != nil {
			owner = parked
		}
		if working != nil {
			owner = working
		}
		if owner == nil {
			c.alone = append(c.alone, rec)
			continue
		}
		owner.records = append(owner.records, rec)
	}
	for _, s := range c.scripts {
		sort.SliceStable(s.records, func(i, j int) bool { return s.records[i].start.Before(s.records[j].start) })
	}
	return direct
}

// made lists the calls a script made, or the script itself when it made
// none or failed.
func (c *codeMode) made(s *script) []madeCall {
	var calls []madeCall
	have := map[callKind]bool{}
	for _, rec := range s.records {
		have[rec.kind] = true
		calls = append(calls, rec.call())
	}

	failed := s.output.state == scriptFailed
	unread := s.scan.Opaque
	atRisk := 0 // writes a failed script may or may not have got to
	loose := false
	first := len(calls)
	for _, call := range s.scan.Calls {
		kind := kindOfCall(call.Tool)
		writes := kind == callCommand || kind == callPatch
		if have[kind] {
			continue // the records say which of them ran
		}
		if failed {
			if writes && !c.recorded[kind] {
				atRisk++
				loose = loose || call.Loose
			}
			continue
		}
		calls = append(calls, c.read(s, call, len(calls)))
	}
	s.share(calls[first:])

	switch {
	case s.output.syntaxError, have[callCommand], have[callPatch], len(s.records) > 0 && c.recorded[callCommand]:
		unread = false // nothing of it ran, or the harness wrote down what did
	case atRisk == 1 && !loose && refused.MatchString(s.output.body):
		// Its one write is what failed.
	case atRisk > 0:
		unread = true
	}
	if len(calls) > 0 && !failed && !unread {
		return calls
	}
	own := madeCall{use: parser.ContentBlock{Type: "tool_use", ToolName: execTool, ToolID: s.callID, ToolInput: s.source, Unread: unread}}
	if !s.end.IsZero() {
		own.result = &parser.ContentBlock{Type: "tool_result", ToolName: execTool, ToolID: s.callID, ToolResult: s.output.shown(), IsError: failed}
	}
	return append(calls, own)
}

// refused is how a script reports the tool call that ended it.
var refused = regexp.MustCompile(`(?m)^(?:Error: )?(?:apply_patch verification failed|(?:exec_command|apply_patch) failed)`)

func (rec *record) call() madeCall {
	return madeCall{
		use:    parser.ContentBlock{Type: "tool_use", ToolName: rec.name, ToolID: rec.id, ToolInput: rec.input},
		result: &parser.ContentBlock{Type: "tool_result", ToolName: rec.name, ToolID: rec.id, ToolResult: rec.result, IsError: rec.failed},
		record: rec,
	}
}

// read turns a call read from a script's source into the block the same
// call would have been on its own.
func (c *codeMode) read(s *script, call scannedCall, n int) madeCall {
	use := parser.ContentBlock{
		Type:     "tool_use",
		ToolName: normalizeToolName(call.Tool),
		ToolID:   s.callID + "#" + strconv.Itoa(n+1), // the record has one id for all of them
	}
	args := call.Args
	fields, _ := args.(map[string]any)
	switch kindOfCall(call.Tool) {
	case callCommand:
		cmd, _ := fields["cmd"].(string)
		use.Unread = cmd == "" || !call.Known || call.Loose
		use.NoStatus = true
	case callPatch:
		patch, _ := args.(string)
		if fields != nil {
			patch, _ = fields["input"].(string)
		}
		use.Unread = !strings.Contains(patch, "*** ") || !call.Known || call.Loose
	}
	if !call.Known {
		args = map[string]any{"note": "the script computes this input"}
	} else if call.Loose && fields != nil {
		fields["note"] = "in a branch, a loop or a function: it ran any number of times, or never"
	}
	use.ToolInput = normalizeToolInput(use.ToolName, args)
	return madeCall{use: use}
}

// share gives the calls read from a script's source what the script
// printed. It is one text for all of them, so the last one carries it.
func (s *script) share(calls []madeCall) {
	if len(calls) == 0 || s.end.IsZero() {
		return
	}
	var commands []*madeCall
	for i := range calls {
		c := &calls[i]
		c.result = &parser.ContentBlock{Type: "tool_result", ToolName: c.use.ToolName, ToolID: c.use.ToolID}
		if i == len(calls)-1 {
			c.result.ToolResult = s.output.shown()
		} else {
			c.result.ToolResult = "(the script printed one output for its calls; it is with the last one)"
		}
		if c.use.ToolName == "Bash" {
			commands = append(commands, c)
		}
	}
	// text(r) prints the whole result object, exit code included.
	codes := printedExitCode.FindAllStringSubmatch(s.output.body, -1)
	if len(codes) != len(commands) {
		return
	}
	for i, c := range commands {
		c.use.NoStatus = false
		c.result.IsError = codes[i][1] != "0"
	}
}

var printedExitCode = regexp.MustCompile(`"exit_code":\s*(-?\d+)`)

// place writes the calls the scripts made into the messages that carried
// the scripts, and returns how many there are.
func (c *codeMode) place() int {
	total := len(c.alone)
	for _, s := range c.scripts {
		calls := c.made(s)
		total += len(calls)
		if s.message == nil {
			continue
		}
		s.message.Script = &parser.Script{Tool: execTool, ToolID: s.callID, Source: s.source, Output: s.output.shown()}
		s.message.Content = s.message.Content[:0]
		if s.result != nil {
			s.result.Content = s.result.Content[:0]
		}
		for _, call := range calls {
			s.message.Content = append(s.message.Content, call.use)
			if call.result == nil {
				continue
			}
			to := s.result
			// A server left running and killed hours after the turn: with a
			// result at that time the turn would be hours long.
			if rec := call.record; rec != nil && (to == nil || rec.line > s.endLine && !rec.late) {
				to = rec.message
			}
			if to != nil {
				to.Content = append(to.Content, *call.result)
			}
		}
		if s.result != nil && len(s.result.Content) == 0 {
			// Its calls were still at work: this is when it returned, and
			// what the model saw then ("running, session 7").
			s.result.Content = []parser.ContentBlock{{Type: "tool_result", ToolName: execTool, ToolID: s.callID, ToolResult: s.output.shown()}}
		}
	}
	return total
}

// --- What a script printed ---

type scriptState int

const (
	scriptCompleted scriptState = iota
	scriptRunning
	scriptFailed
)

type scriptOutput struct {
	state       scriptState
	syntaxError bool
	head        string // the harness's own lines: state and wall time
	body        string
}

// readScriptOutput splits a script's output into the harness's header
// ("Script completed\nWall time 0.1 seconds\nOutput:\n") and the text.
func readScriptOutput(output any) scriptOutput {
	text := outputText(output)
	out := scriptOutput{body: text}
	switch {
	case strings.HasPrefix(text, "Script running"):
		out.state = scriptRunning
	case strings.HasPrefix(text, "Script failed"):
		out.state = scriptFailed
	case !strings.HasPrefix(text, "Script completed"):
		return out
	}
	if head, body, ok := strings.Cut(text, "\nOutput:\n"); ok {
		out.head, out.body = head, strings.TrimPrefix(body, "\n")
	}
	out.syntaxError = out.state == scriptFailed && strings.Contains(out.body, "SyntaxError:")
	return out
}

// shown is the text a reader gets: the header only when it says more
// than "it worked".
func (o scriptOutput) shown() string {
	if o.state == scriptCompleted || o.head == "" {
		return o.body
	}
	return o.head + "\n" + o.body
}

// outputText joins the text of a tool output, which is a string or a
// list of content blocks. A picture is named, not dumped.
func outputText(output any) string {
	blocks, ok := output.([]any)
	if !ok {
		s, _ := output.(string)
		return s
	}
	parts := make([]string, 0, len(blocks))
	for _, item := range blocks {
		b, _ := item.(map[string]any)
		if text, ok := b["text"].(string); ok {
			parts = append(parts, strings.TrimSuffix(text, "\n"))
		} else if kind, _ := b["type"].(string); strings.Contains(kind, "image") {
			parts = append(parts, "[image]")
		} else if kind != "" {
			parts = append(parts, "["+kind+"]")
		}
	}
	return strings.Join(parts, "\n")
}

// --- Records ---

type completedItem struct {
	Type        string `json:"type"`
	TurnID      string `json:"turn_id"`
	StartedAtMS int64  `json:"started_at_ms"`
	Item        struct {
		Type string `json:"type"`
		ID   string `json:"id"`

		// CommandExecution
		Command          []string `json:"command"`
		CWD              string   `json:"cwd"`
		Source           string   `json:"source"`
		AggregatedOutput string   `json:"aggregated_output"`
		ExitCode         *int     `json:"exit_code"`
		Duration         struct {
			Secs  int64 `json:"secs"`
			Nanos int64 `json:"nanos"`
		} `json:"duration"`

		// FileChange
		Changes map[string]fileChange `json:"changes"`
		Stdout  string                `json:"stdout"`
		Stderr  string                `json:"stderr"`

		// McpToolCall
		Server    string          `json:"server"`
		Tool      string          `json:"tool"`
		Arguments any             `json:"arguments"`
		Result    json.RawMessage `json:"result"`

		// ImageView, Extension
		Path          string          `json:"path"`
		Kind          string          `json:"kind"`
		Query         string          `json:"query"`
		Results       []webResult     `json:"results"`
		SavedPath     string          `json:"savedPath"`
		RevisedPrompt string          `json:"revisedPrompt"`
		DurationMS    int64           `json:"durationMs"`
		Failure       json.RawMessage `json:"failure"`

		Status json.RawMessage `json:"status"`
	} `json:"item"`
}

type fileChange struct {
	Type        string `json:"type"`
	Content     string `json:"content"`
	UnifiedDiff string `json:"unified_diff"`
	MovePath    string `json:"move_path"`
}

type webResult struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// decodeRecord reads an item_completed event that describes a tool call.
func decodeRecord(raw json.RawMessage, ts time.Time) *record {
	var kind struct {
		Item struct {
			Type string `json:"type"`
		} `json:"item"`
	}
	if json.Unmarshal(raw, &kind) != nil {
		return nil
	}
	switch kind.Item.Type {
	case "CommandExecution", "FileChange", "ImageView", "McpToolCall", "Extension":
	default:
		return nil
	}
	var done completedItem
	if json.Unmarshal(raw, &done) != nil {
		return nil
	}
	item := done.Item
	rec := &record{id: item.ID, turn: done.TurnID, start: ts, failed: string(item.Status) == `"failed"`}
	if done.StartedAtMS > 0 {
		rec.start = time.UnixMilli(done.StartedAtMS).UTC()
	} else if d := time.Duration(item.Duration.Secs)*time.Second + time.Duration(item.Duration.Nanos); d > 0 {
		rec.start = ts.Add(-d)
	}

	switch item.Type {
	case "CommandExecution":
		if item.Source == "user_shell" {
			return nil // typed by the human
		}
		rec.kind, rec.name = callCommand, "Bash"
		rec.input = map[string]any{"command": shellCommand(item.Command), "cwd": localPath(item.CWD)}
		text := item.AggregatedOutput
		if item.ExitCode != nil && *item.ExitCode != 0 {
			rec.failed = true
			text = "Exit code " + strconv.Itoa(*item.ExitCode) + "\n" + text
		}
		rec.result = text

	case "FileChange":
		rec.kind, rec.name = callPatch, "ApplyPatch"
		rec.input = map[string]any{"patch": patchText(item.Changes)}
		rec.result = strings.TrimSpace(item.Stdout + "\n" + item.Stderr)

	case "ImageView":
		rec.kind, rec.name = callImage, "view_image"
		rec.input = map[string]any{"path": localPath(item.Path)}
		rec.result = "[image]"

	case "McpToolCall":
		rec.kind, rec.name = callMCP, "mcp__"+item.Server+"__"+item.Tool
		rec.input = item.Arguments
		var result struct {
			Content []any `json:"content"`
			IsError bool  `json:"isError"`
		}
		if json.Unmarshal(item.Result, &result) == nil {
			rec.result = outputText(result.Content)
			rec.failed = rec.failed || result.IsError
		}

	case "Extension":
		switch item.Kind {
		case "web.search":
			rec.kind, rec.name = callWeb, "WebSearch"
			rec.input = map[string]any{"query": item.Query}
			lines := make([]string, len(item.Results))
			for i, r := range item.Results {
				lines[i] = strings.TrimSpace(r.Title + " " + r.URL)
			}
			rec.result = strings.Join(lines, "\n")
		case "image_gen.generation":
			rec.kind, rec.name = callDraw, "image_gen"
			rec.input = map[string]any{"prompt": item.RevisedPrompt}
			rec.result = localPath(item.SavedPath)
			if f := string(item.Failure); f != "" && f != "null" {
				rec.failed, rec.result = true, f
			}
		case "clock.sleep":
			rec.kind, rec.name = callSleep, "sleep"
			rec.input = map[string]any{"ms": float64(item.DurationMS)}
			rec.result = ""
		default:
			return nil
		}
	}
	return rec
}

func localPath(p string) string {
	rest, ok := strings.CutPrefix(p, "file://")
	if !ok {
		return p
	}
	if u, err := url.PathUnescape(rest); err == nil {
		return u
	}
	return rest
}

// shellCommand is what a person typed: ["/bin/zsh","-lc",cmd] is cmd.
func shellCommand(argv []string) string {
	if len(argv) == 3 && (argv[1] == "-lc" || argv[1] == "-c") {
		return argv[2]
	}
	return strings.Join(argv, " ")
}

// patchText writes a recorded change the way apply_patch takes it, which
// is how every surface already shows a patch.
func patchText(changes map[string]fileChange) string {
	paths := make([]string, 0, len(changes))
	for p := range changes {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	for _, p := range paths {
		change := changes[p]
		switch change.Type {
		case "add":
			b.WriteString("*** Add File: " + p + "\n")
			for _, line := range strings.Split(strings.TrimSuffix(change.Content, "\n"), "\n") {
				b.WriteString("+" + line + "\n")
			}
		case "delete":
			b.WriteString("*** Delete File: " + p + "\n")
		default:
			b.WriteString("*** Update File: " + p + "\n")
			if change.MovePath != "" {
				b.WriteString("*** Move to: " + change.MovePath + "\n")
			}
			b.WriteString(strings.TrimSuffix(change.UnifiedDiff, "\n") + "\n")
		}
	}
	return b.String()
}

// --- Calls the model made itself ---

// normalizeToolInput puts a shell call's text under "command", the key
// every consumer reads: Codex has written it as cmd, and as an argv.
func normalizeToolInput(tool string, input any) any {
	m, ok := input.(map[string]any)
	if !ok || tool != "Bash" {
		return input
	}
	if cmd, ok := m["cmd"].(string); ok {
		m["command"] = cmd
		delete(m, "cmd")
	}
	if list, ok := m["command"].([]any); ok {
		argv := make([]string, 0, len(list))
		for _, item := range list {
			s, _ := item.(string)
			argv = append(argv, s)
		}
		m["command"] = shellCommand(argv)
	}
	return m
}

var exitHeader = regexp.MustCompile(`(?m)^(?:Process exited with code|Exit code:) (-?\d+)$`)

// refusals open the output of a call the harness could not run.
var refusals = regexp.MustCompile(`^(?:[a-z_]+ failed: |apply_patch verification failed|execution error: |error: )`)

// callFailed reports whether the output of a shell or patch call says it
// failed. Codex writes no error flag; the exit code is in the text, as
// {"metadata":{"exit_code":1}} or in a header above "Output:".
func callFailed(tool string, output any) bool {
	switch tool {
	case "Bash", "WriteStdin", "ApplyPatch":
	default:
		return false
	}
	switch v := output.(type) {
	case map[string]any:
		meta, _ := v["metadata"].(map[string]any)
		code, ok := meta["exit_code"].(float64)
		return ok && code != 0
	case string:
		head, _, _ := strings.Cut(v, "\nOutput:\n")
		if m := exitHeader.FindStringSubmatch(head); m != nil {
			return m[1] != "0"
		}
		return refusals.MatchString(v)
	}
	return false
}
