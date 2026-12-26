package parser

import (
	"path"
	"regexp"
	"strings"
)

// A session's shape is its run at a glance: one byte per cell, in order.
// 'u' is words from the human, a prompt or what they typed while the agent
// worked; '0' to '9' is how much the agent's work there touched the world,
// from words only to nothing but edits. The web list draws it beside every
// session, and the same scale is the height of the tape on the session page.

// Weight is how much one act of the agent touched the world.
type Weight byte

const (
	Said    Weight = 1 + iota // words only
	Looked                    // read, searched, fetched
	Ran                       // ran a command, called a tool that may act
	Changed                   // edited a file
)

const shapeAsk = 'u'

// ShapeCells is the most cells a shape has. A short session has one per act.
const ShapeCells = 40

// ToolWeight ranks a call by the tool, a shell call by its command and a
// Codex script by its calls.
func ToolWeight(name string, input any) Weight {
	if name == "exec" {
		switch in := input.(type) {
		case string:
			return ScriptWeight(in)
		case map[string]any:
			if src, ok := in["input"].(string); ok {
				return ScriptWeight(src)
			}
		}
	}
	if name == "Bash" {
		m, _ := input.(map[string]any)
		for _, key := range []string{"command", "cmd"} {
			if cmd, ok := m[key].(string); ok {
				return ShellWeight(cmd)
			}
		}
	}
	switch name {
	case "Edit", "Write", "MultiEdit", "NotebookEdit", "ApplyPatch", "apply_patch", "Create":
		return Changed
	case "Read", "NotebookRead", "view_image", "ReadFile", "Grep", "Glob", "LS", "LSP", "ToolSearch",
		"WebSearch", "WebFetch", "TodoWrite", "UpdatePlan", "update_plan", "TaskUpdate", "TaskList",
		"AskUserQuestion", "ExitPlanMode", "EnterPlanMode":
		return Looked
	}
	return Ran
}

var (
	scriptPatch   = regexp.MustCompile(`\bapply_patch\s*\(`)
	scriptCommand = regexp.MustCompile("\\bexec_command\\(\\s*\\{[^{}\"'`]*?\"?cmd\"?\\s*:\\s*(\"(?:[^\"\\\\]|\\\\[\\s\\S])*\"|'(?:[^'\\\\]|\\\\[\\s\\S])*'|`(?:[^`\\\\]|\\\\[\\s\\S])*`)")
	scriptRun     = regexp.MustCompile(`\bexec_command\b`)
	scriptCall    = regexp.MustCompile(`\btools\s*[.\[]`)
	scriptEscape  = regexp.MustCompile(`\\([\s\S])`)
)

// ScriptWeight ranks a Codex script (its one tool, exec, takes a JavaScript
// program) by the heaviest call written in it. A command the script
// computes counts as run.
func ScriptWeight(src string) Weight {
	if scriptPatch.MatchString(src) {
		return Changed
	}
	weight := Looked
	commands := scriptCommand.FindAllStringSubmatch(src, -1)
	for _, m := range commands {
		cmd := strings.ReplaceAll(m[1][1:len(m[1])-1], `\n`, "\n")
		weight = max(weight, ShellWeight(scriptEscape.ReplaceAllString(cmd, "$1")))
	}
	if !scriptCall.MatchString(src) || len(scriptRun.FindAllString(src, -1)) > len(commands) {
		weight = max(weight, Ran)
	}
	return weight
}

var (
	shellQuoted = regexp.MustCompile(`'[^']*'|"(?:[^"\\]|\\.)*"`)
	shellSplit  = regexp.MustCompile(`&&|\|\||[;|\n]`)
	shellAssign = regexp.MustCompile(`^(?:[A-Za-z_]\w*=\S*\s+)+`)
	// A redirect into a file; a stream copy (2>&1) and /dev/null are not.
	shellWrite = regexp.MustCompile(`(?:^|[^0-9&<>=-])>>?\s*([^\s&|;<>()]+)`)
)

var shellReaders = wordSet(`ls cat head tail grep rg egrep fgrep zgrep sed awk find fd wc file stat du df tree pwd echo printf
	cd sort uniq cut tr diff cmp jq which type command date env test [ true sleep export set less xxd od strings nl column
	ps ss lsof basename dirname realpath readlink sha256sum md5sum man`)
var shellWriters = wordSet(`tee mv cp rm mkdir touch ln chmod chown patch apply_patch install rsync truncate dd unzip`)
var gitReaders = wordSet(`status log diff show branch blame ls-files ls-tree rev-parse remote grep fetch describe config cat-file shortlog reflog`)

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// ShellWeight ranks a shell command by the heaviest thing in it: it looked
// if every part only reads, changed if a part writes files, ran otherwise.
// It reads words, not shell grammar, and it says "ran" when in doubt.
func ShellWeight(cmd string) Weight {
	if len(cmd) > 4096 {
		cmd = cmd[:4096]
	}
	// The body of a heredoc is data; only the line that opens it is a command.
	doc := strings.Index(cmd, "<<")
	if doc >= 0 {
		if nl := strings.IndexByte(cmd[doc:], '\n'); nl >= 0 {
			cmd = cmd[:doc+nl]
		}
	}
	cmd = shellQuoted.ReplaceAllString(cmd, "Q")
	for _, m := range shellWrite.FindAllStringSubmatch(cmd, -1) {
		if !strings.HasPrefix(m[1], "/dev/") && !strings.HasPrefix(m[1], "/tmp/") {
			return Changed
		}
	}
	weight := Looked
	for _, part := range shellSplit.Split(cmd, -1) {
		part = shellAssign.ReplaceAllString(strings.TrimLeft(part, " \t({!"), "")
		words := strings.Fields(part)
		for len(words) > 1 && (words[0] == "sudo" || words[0] == "time" || words[0] == "do" || words[0] == "then") {
			words = words[1:]
		}
		if len(words) == 0 || strings.HasPrefix(words[0], "#") {
			continue
		}
		name := path.Base(words[0])
		switch {
		case shellWriters[name], (name == "sed" || name == "perl") && len(words) > 1 && strings.HasPrefix(words[1], "-i"):
			return Changed
		case name == "git":
			sub := ""
			for i := 1; i < len(words); i++ {
				if words[i] == "-C" || words[i] == "-c" {
					i++
				} else if !strings.HasPrefix(words[i], "-") {
					sub = words[i]
					break
				}
			}
			if !gitReaders[sub] {
				return Changed
			}
		case !shellReaders[name]:
			weight = Ran
		}
	}
	return weight
}

// ShapeBuilder collects the acts of a session as a scan meets them.
type ShapeBuilder struct{ acts []byte }

// Ask records words from the human: a prompt, or what they typed mid-turn.
func (b *ShapeBuilder) Ask() { b.acts = append(b.acts, shapeAsk) }

// Did records an act of the agent.
func (b *ShapeBuilder) Did(w Weight) { b.acts = append(b.acts, byte(w)) }

// did records the acts in one assistant record: its words, then its calls.
func (b *ShapeBuilder) did(content any) {
	blocks, ok := content.([]any)
	if text, isText := content.(string); isText && text != "" {
		b.Did(Said)
	}
	if !ok {
		return
	}
	for _, block := range blocks {
		m, _ := block.(map[string]any)
		switch m["type"] {
		case "text":
			b.Did(Said)
		case "tool_use":
			name, _ := m["name"].(string)
			b.Did(ToolWeight(name, m["input"]))
		}
	}
}

// Shape folds the acts into at most ShapeCells cells. Every prompt keeps a
// cell of its own as long as they fit in a third of the strip; the work
// between shares the rest evenly, and a shared cell is the mean of its
// acts, so a stretch of reading stays low beside a stretch of editing.
func (b *ShapeBuilder) Shape() string {
	asks := 0
	for _, a := range b.acts {
		if a == shapeAsk {
			asks++
		}
	}
	work := len(b.acts) - asks
	if work == 0 {
		return ""
	}
	every, room := 1, work
	if len(b.acts) > ShapeCells {
		every = (asks + ShapeCells/3 - 1) / (ShapeCells / 3)
		every = max(every, 1)
		// A prompt can cut a shared cell in two, so each costs two.
		room = ShapeCells - 2*((asks+every-1)/every)
	}
	out := make([]byte, 0, ShapeCells)
	sum, n, cell := 0, 0, -1
	flush := func() {
		if n > 0 {
			// The mean of 1..4, on ten steps.
			out = append(out, '0'+byte((3*(sum-n)*2+n)/(2*n)))
		}
		sum, n = 0, 0
	}
	ask, act := 0, 0
	for _, a := range b.acts {
		if a == shapeAsk {
			if ask%every == 0 {
				flush()
				out = append(out, shapeAsk)
			}
			ask++
			continue
		}
		if at := act * room / work; at != cell {
			flush()
			cell = at
		}
		sum += int(a)
		n++
		act++
	}
	flush()
	return string(out)
}
