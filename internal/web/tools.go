package web

import (
	"encoding/json"
	"fmt"
	"html"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/thevibeworks/ccx/internal/parser"
)

// toolKind groups tools by what a reader wants to know: did it look,
// did it run something, did it change something.
type toolKind int

const (
	toolOther toolKind = iota
	toolRead
	toolSearch
	toolRun
	toolEdit
	toolAgent
	toolWeb
	toolAsk
	toolPlan
)

func kindOfTool(name string) toolKind {
	switch name {
	case "Read", "NotebookRead", "view_image", "ReadFile":
		return toolRead
	case "Grep", "Glob", "LS", "LSP", "ToolSearch":
		return toolSearch
	case "Bash", "BashOutput", "KillShell", "WriteStdin", "write_stdin", "Monitor", "TaskOutput":
		return toolRun
	case "Edit", "Write", "MultiEdit", "NotebookEdit", "ApplyPatch", "apply_patch", "Create":
		return toolEdit
	case "Task", "Agent", "TaskCreate", "Workflow":
		return toolAgent
	case "WebSearch", "WebFetch":
		return toolWeb
	case "AskUserQuestion", "ExitPlanMode", "EnterPlanMode":
		return toolAsk
	case "TodoWrite", "UpdatePlan", "update_plan", "TaskUpdate", "TaskList":
		return toolPlan
	}
	return toolOther
}

func str(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// toolLabel is the tool's name as a person would say it: MCP names lose
// their plumbing ("mcp__chrome__navigate" reads "chrome navigate").
func toolLabel(name string) string {
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		server, tool, _ := strings.Cut(rest, "__")
		return strings.TrimSpace(server + " " + tool)
	}
	switch name {
	case "ApplyPatch", "apply_patch":
		return "Patch"
	case "UpdatePlan", "update_plan":
		return "Plan"
	case "WriteStdin", "write_stdin":
		return "Stdin"
	}
	return name
}

func bashCommand(m map[string]any) string {
	if s := str(m, "command", "cmd"); s != "" {
		return s
	}
	for _, key := range []string{"argv", "command"} {
		if argv, ok := m[key].([]any); ok {
			parts := make([]string, 0, len(argv))
			for _, a := range argv {
				if s, ok := a.(string); ok {
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, " ")
		}
	}
	return ""
}

// leadingCD is where a command runs, not what it does.
var leadingCD = regexp.MustCompile(`^\s*cd\s+(?:"[^"]*"|'[^']*'|\S+)\s*(?:&&|;|\n)\s*`)

// toolPreview is the one fact that identifies a call in a list.
func toolPreview(name string, input any, cwd string) string {
	if s, ok := input.(string); ok {
		if kindOfTool(name) == toolEdit {
			if files := patchFiles(s); len(files) > 0 {
				for i := range files {
					files[i] = relPath(files[i], cwd)
				}
				return strings.Join(files, ", ")
			}
		}
		return clip(oneLine(s), 160)
	}
	m, ok := input.(map[string]any)
	if !ok {
		return ""
	}
	switch name {
	case "Read", "Write", "Edit", "MultiEdit", "NotebookEdit":
		return relPath(str(m, "file_path", "notebook_path", "path"), cwd)
	case "ApplyPatch", "apply_patch":
		if changes, ok := m["changes"].(map[string]any); ok {
			files := make([]string, 0, len(changes))
			for f := range changes {
				files = append(files, relPath(f, cwd))
			}
			sort.Strings(files)
			return strings.Join(files, ", ")
		}
		return toolPreview(name, str(m, "patch", "input"), cwd)
	case "Grep":
		p := "/" + str(m, "pattern") + "/"
		if where := str(m, "path", "glob"); where != "" {
			p += " " + relPath(where, cwd)
		}
		return p
	case "Glob":
		return str(m, "pattern")
	case "Bash":
		return clip(oneLine(leadingCD.ReplaceAllString(bashCommand(m), "")), 160)
	case "Task", "Agent", "TaskCreate":
		what := str(m, "description", "subject")
		if agent := str(m, "subagent_type"); agent != "" {
			return strings.TrimSpace(agent + ": " + what)
		}
		return what
	case "Skill":
		return "/" + strings.TrimPrefix(str(m, "skill", "command"), "/")
	case "WebSearch", "ToolSearch":
		return clip(str(m, "query"), 120)
	case "WebFetch":
		return str(m, "url")
	case "AskUserQuestion":
		if qs, ok := m["questions"].([]any); ok && len(qs) > 0 {
			if q, ok := qs[0].(map[string]any); ok {
				return str(q, "question", "header")
			}
		}
	case "LSP":
		return strings.TrimSpace(str(m, "operation") + " " + path.Base(str(m, "filePath")))
	case "TaskOutput", "KillShell", "BashOutput":
		return str(m, "task_id", "shell_id", "bash_id")
	case "TodoWrite":
		if todos, ok := m["todos"].([]any); ok {
			done := 0
			for _, t := range todos {
				if tm, ok := t.(map[string]any); ok && str(tm, "status") == "completed" {
					done++
				}
			}
			return fmt.Sprintf("%d/%d", done, len(todos))
		}
	}
	// Anything else: the first value that reads as text, by sorted key.
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return k + "=" + clip(oneLine(s), 100)
		}
	}
	if len(keys) > 0 {
		return clip(fmt.Sprintf("%s=%v", keys[0], m[keys[0]]), 100)
	}
	return ""
}

func pre(b *strings.Builder, class, text string) {
	b.WriteString(`<pre class="` + class + `">` + html.EscapeString(text) + `</pre>`)
}

func jsonText(v any) string {
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(out)
}

// renderToolInput shows a call the way its author would write it: a
// command as a shell line, an edit as a diff, a plan as a checklist.
func renderToolInput(b *strings.Builder, name string, input any) {
	if input == nil {
		return
	}
	if name == "ApplyPatch" || name == "apply_patch" {
		if s, ok := input.(string); ok && s != "" {
			b.WriteString(`<pre class="diff apply-patch">` + patchLines(s) + `</pre>`)
			return
		}
		if m, ok := input.(map[string]any); ok {
			if s := str(m, "patch", "input"); s != "" {
				b.WriteString(`<pre class="diff apply-patch">` + patchLines(s) + `</pre>`)
				return
			}
			if changes, ok := m["changes"]; ok {
				pre(b, "json apply-patch", jsonText(changes))
				return
			}
		}
	}
	m, ok := input.(map[string]any)
	if !ok {
		if s, isText := input.(string); isText {
			pre(b, "json", s)
			return
		}
		pre(b, "json", jsonText(input))
		return
	}

	field := func(class, text string) {
		if text != "" {
			b.WriteString(`<div class="` + class + `">` + html.EscapeString(text) + `</div>`)
		}
	}
	switch name {
	case "Bash":
		field("bash-desc", str(m, "description"))
		if cmd := bashCommand(m); cmd != "" {
			pre(b, "bash-cmd", "$ "+cmd)
		}
		if wd := str(m, "workdir", "cwd"); wd != "" {
			field("bash-meta", "in "+wd)
		}
		return

	case "Edit", "MultiEdit":
		field("file", str(m, "file_path"))
		edits := []any{m}
		if list, ok := m["edits"].([]any); ok {
			edits = list
		}
		for _, e := range edits {
			if em, ok := e.(map[string]any); ok {
				before, _ := em["old_string"].(string)
				after, _ := em["new_string"].(string)
				b.WriteString(`<pre class="diff">` + diffLines(before, after) + `</pre>`)
			}
		}
		return

	case "Write", "Create":
		field("file", str(m, "file_path", "path"))
		if content, ok := m["content"].(string); ok {
			pre(b, "written", content)
		}
		return

	case "TodoWrite":
		if todos, ok := m["todos"].([]any); ok {
			checklist(b, "", todos, "content")
			return
		}

	case "UpdatePlan", "update_plan":
		if plan, ok := m["plan"].([]any); ok {
			checklist(b, str(m, "explanation"), plan, "step")
			return
		}

	case "WriteStdin", "write_stdin":
		if sid, ok := m["session_id"]; ok {
			field("bash-meta", fmt.Sprintf("session %v", sid))
		}
		if chars, _ := m["chars"].(string); chars != "" {
			pre(b, "bash-cmd", chars)
		} else {
			field("bash-meta", "(empty, a poll)")
		}
		return

	case "Task", "Agent":
		b.WriteString(`<div class="brief">` + renderMarkdown(str(m, "prompt")) + `</div>`)
		if model := str(m, "model"); model != "" {
			field("bash-meta", "model "+model)
		}
		return

	case "WebFetch":
		if u := str(m, "url"); isSafeURL(u) {
			e := html.EscapeString(u)
			b.WriteString(`<div class="file"><a href="` + e + `" target="_blank" rel="noopener noreferrer">` + e + `</a></div>`)
		} else {
			field("file", u)
		}
		field("brief", str(m, "prompt"))
		return

	case "AskUserQuestion":
		if qs, ok := m["questions"].([]any); ok {
			for _, item := range qs {
				q, ok := item.(map[string]any)
				if !ok {
					continue
				}
				field("question", str(q, "question"))
				options, _ := q["options"].([]any)
				b.WriteString(`<ul class="options">`)
				for _, opt := range options {
					if o, ok := opt.(map[string]any); ok {
						b.WriteString("<li><strong>" + html.EscapeString(str(o, "label")) + "</strong>")
						if d := str(o, "description"); d != "" {
							b.WriteString(" " + html.EscapeString(d))
						}
						b.WriteString("</li>")
					}
				}
				b.WriteString("</ul>")
			}
			return
		}

	case "ExitPlanMode":
		if plan := str(m, "plan"); plan != "" {
			b.WriteString(`<div class="brief">` + renderMarkdown(plan) + `</div>`)
			return
		}
	}

	// Short scalar arguments read as a list; anything nested as JSON.
	keys := make([]string, 0, len(m))
	flat := true
	for k, v := range m {
		keys = append(keys, k)
		switch v.(type) {
		case string, bool, float64, int, nil:
		default:
			flat = false
		}
	}
	if !flat {
		pre(b, "json", jsonText(m))
		return
	}
	sort.Strings(keys)
	b.WriteString(`<dl class="args">`)
	for _, k := range keys {
		b.WriteString("<dt>" + html.EscapeString(k) + "</dt><dd>" + html.EscapeString(fmt.Sprint(m[k])) + "</dd>")
	}
	b.WriteString("</dl>")
}

func checklist(b *strings.Builder, lead string, items []any, textKey string) {
	if lead != "" {
		b.WriteString(`<div class="bash-desc">` + html.EscapeString(lead) + `</div>`)
	}
	b.WriteString(`<ul class="checklist">`)
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		class := "todo"
		switch str(m, "status") {
		case "completed":
			class = "done"
		case "in_progress":
			class = "doing"
		}
		b.WriteString(`<li class="` + class + `"><span class="box ` + class + `"></span>` + html.EscapeString(str(m, textKey, "content", "step")) + `</li>`)
	}
	b.WriteString("</ul>")
}

// resultParts splits a tool result into the text and the images in it.
// Results arrive as a string, a content block or a list of them.
func resultParts(v any) (text string, images []parser.ContentBlock) {
	switch r := v.(type) {
	case nil:
		return "", nil
	case string:
		return stripANSI(r), nil
	case []any:
		var parts []string
		for _, item := range r {
			t, imgs := resultParts(item)
			if t != "" {
				parts = append(parts, t)
			}
			images = append(images, imgs...)
		}
		return strings.Join(parts, "\n"), images
	case map[string]any:
		if s, ok := r["text"].(string); ok {
			return stripANSI(s), nil
		}
		if str(r, "type") == "image" {
			if src, ok := r["source"].(map[string]any); ok {
				return "", []parser.ContentBlock{{Type: "image", ImageData: str(src, "data"), MediaType: str(src, "media_type")}}
			}
		}
		if str(r, "type") == "tool_reference" {
			return str(r, "tool_name"), nil
		}
		return jsonText(r), nil
	}
	return fmt.Sprint(v), nil
}

// --- Diffs ---

func diffRow(b *strings.Builder, class, sign, text string) {
	b.WriteString(`<span class="` + class + `">` + sign + html.EscapeString(text) + "\n</span>")
}

// maxDiffCells bounds the LCS table; a bigger edit falls back to
// "these lines out, those lines in", which is still true.
const maxDiffCells = 400_000

// diffLines renders before/after as one unified diff.
func diffLines(before, after string) string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	x, y := split(before), split(after)
	var b strings.Builder
	head := 0
	for head < len(x) && head < len(y) && x[head] == y[head] {
		diffRow(&b, "ctx", "  ", x[head])
		head++
	}
	tail := 0
	for tail < len(x)-head && tail < len(y)-head && x[len(x)-1-tail] == y[len(y)-1-tail] {
		tail++
	}
	mx, my := x[head:len(x)-tail], y[head:len(y)-tail]
	if len(mx)*len(my) > maxDiffCells {
		for _, l := range mx {
			diffRow(&b, "del", "- ", l)
		}
		for _, l := range my {
			diffRow(&b, "add", "+ ", l)
		}
	} else {
		lcs := make([][]int32, len(mx)+1)
		for i := range lcs {
			lcs[i] = make([]int32, len(my)+1)
		}
		for i := len(mx) - 1; i >= 0; i-- {
			for j := len(my) - 1; j >= 0; j-- {
				if mx[i] == my[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(mx) || j < len(my) {
			switch {
			case i < len(mx) && j < len(my) && mx[i] == my[j]:
				diffRow(&b, "ctx", "  ", mx[i])
				i++
				j++
			case i < len(mx) && (j == len(my) || lcs[i+1][j] >= lcs[i][j+1]):
				diffRow(&b, "del", "- ", mx[i])
				i++
			default:
				diffRow(&b, "add", "+ ", my[j])
				j++
			}
		}
	}
	for _, l := range x[len(x)-tail:] {
		diffRow(&b, "ctx", "  ", l)
	}
	return b.String()
}

// patchLines colors a patch that is already in diff form.
func patchLines(patch string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		class := "ctx"
		switch {
		case strings.HasPrefix(line, "*** ") || strings.HasPrefix(line, "@@") ||
			strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "diff "):
			class = "hunk"
		case strings.HasPrefix(line, "+"):
			class = "add"
		case strings.HasPrefix(line, "-"):
			class = "del"
		}
		diffRow(&b, class, "", line)
	}
	return b.String()
}

func patchFiles(patch string) []string {
	var files []string
	for _, line := range strings.Split(patch, "\n") {
		for _, p := range []string{"*** Update File: ", "*** Add File: ", "*** Delete File: "} {
			if f, ok := strings.CutPrefix(line, p); ok {
				files = append(files, strings.TrimSpace(f))
			}
		}
	}
	return files
}
