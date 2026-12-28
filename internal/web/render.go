package web

import (
	"fmt"
	"html"
	"html/template"
	"math/bits"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// renderer turns a run into HTML. In a page, a step's work and an
// agent's transcript are fetched when opened; in an export (inline) the
// document carries everything, because there is no server to ask.
type renderer struct {
	loc
	b        *strings.Builder
	run      *run
	inline   bool
	thinking bool // thinking blocks start open
	answers  bool // draw only the asks and the last words of each answer
}

const (
	maxInlineText = 400 << 10 // one tool output, before it is cut with a note
	clampLines    = 24        // longer blocks start folded
)

func (r *renderer) w(parts ...string) {
	for _, p := range parts {
		r.b.WriteString(p)
	}
}

func esc(s string) string { return html.EscapeString(s) }

func (r *renderer) api(kind, key string) string {
	return "/api/" + kind + "/" + url.PathEscape(r.run.Project) + "/" + url.PathEscape(r.run.Session.ID) + "/" + url.PathEscape(key)
}

// --- Work, in words ---

type workCount struct {
	kinds  map[toolKind]int
	files  map[toolKind]map[string]bool
	other  map[string]int
	calls  int
	failed int
	denied int
	stops  int
	joined int // times the human typed something meanwhile
	think  int
	notes  int
	agents []*agentRun
	single *item
	wrote  int // files changed by commands, as trace reads them
	weight parser.Weight
}

// count adds what only the trace evidence knows: an agent that writes
// files through the shell edits as surely as one that calls Edit.
func (st *step) count() workCount {
	c := countWork(st.Items)
	if st.T != nil {
		c.wrote = max(0, len(st.T.FilesEdited)-len(c.files[toolEdit]))
	}
	return c
}

// countPart is count for one of several parts of the step: a file counts
// where the call that changed it is.
func (st *step) countPart(part []item) workCount {
	c := countWork(part)
	if st.T == nil {
		return c
	}
	made := map[string]bool{}
	for _, it := range part {
		made[it.Block.ToolID] = it.Kind == itemCall && it.Block.ToolID != ""
	}
	files := map[string]bool{}
	for _, m := range st.T.Mutations {
		if m.MutatesWorkspace && made[m.ToolID] {
			for _, path := range m.Paths {
				files[path] = true
			}
		}
	}
	c.wrote = max(0, len(files)-len(c.files[toolEdit]))
	return c
}

func countWork(items []item) workCount {
	c := workCount{kinds: map[toolKind]int{}, files: map[toolKind]map[string]bool{}, other: map[string]int{}}
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case itemThinking:
			c.think++
		case itemNote:
			c.notes++
		case itemInterrupt:
			c.stops++
		case itemInterjection:
			c.joined++
		case itemCall:
			c.calls++
			c.single = it
			c.weight = max(c.weight, parser.ToolWeight(it.Block.ToolName, it.Block.ToolInput))
			k := kindOfTool(it.Block.ToolName)
			c.kinds[k]++
			if k == toolRead || k == toolEdit {
				if c.files[k] == nil {
					c.files[k] = map[string]bool{}
				}
				for _, f := range callFiles(it.Block) {
					c.files[k][f] = true
				}
			}
			if k == toolOther {
				label := toolLabel(it.Block.ToolName)
				if it.Block.ToolName == "Skill" {
					label = toolPreview("Skill", it.Block.ToolInput, "")
				}
				c.other[label]++
			}
			if it.failed() {
				c.failed++
			}
			if it.denied() {
				c.denied++
			}
			if it.Agent != nil {
				c.agents = append(c.agents, it.Agent)
			}
		}
	}
	if c.calls != 1 {
		c.single = nil
	}
	return c
}

// callFiles names the files a read or an edit touched.
func callFiles(b parser.ContentBlock) []string {
	switch in := b.ToolInput.(type) {
	case string:
		return patchFiles(in)
	case map[string]any:
		if p := str(in, "file_path", "notebook_path", "path"); p != "" {
			return []string{p}
		}
		if changes, ok := in["changes"].(map[string]any); ok {
			files := make([]string, 0, len(changes))
			for f := range changes {
				files = append(files, f)
			}
			return files
		}
		return patchFiles(str(in, "patch", "input"))
	}
	return nil
}

// workText says what a step did: the one call it made, by name, or the
// calls counted by what they were for.
func (r *renderer) workText(c workCount) string {
	if c.single != nil && c.wrote <= 1 {
		b := c.single.Block
		arg := toolPreview(b.ToolName, b.ToolInput, r.run.Session.CWD)
		verb := map[toolKind]string{
			toolRead: "work.did_read", toolSearch: "work.did_search", toolRun: "work.did_run",
			toolEdit: "work.did_edit", toolAgent: "work.did_agent", toolAsk: "work.did_ask", toolWeb: "work.did_web",
		}[kindOfTool(b.ToolName)]
		label := toolLabel(b.ToolName)
		if verb != "" {
			label = r.T(verb)
		}
		if arg == "" {
			return `<span class="verb">` + esc(label) + `</span>`
		}
		return `<span class="verb">` + esc(label) + `</span> <span class="arg">` + esc(arg) + `</span>`
	}
	var parts []string
	add := func(k toolKind, key string) {
		n := c.kinds[k]
		if f := len(c.files[k]); f > 0 {
			n = f
		}
		if n > 0 {
			parts = append(parts, r.n(key, n))
		}
	}
	add(toolRead, "work.read")
	add(toolSearch, "work.search")
	add(toolRun, "work.run")
	add(toolEdit, "work.edit")
	if c.wrote > 0 {
		parts = append(parts, r.n("work.wrote", c.wrote))
	}
	add(toolAgent, "work.agent")
	add(toolWeb, "work.web")
	add(toolAsk, "work.ask")
	add(toolPlan, "work.plan")
	switch len(c.other) {
	case 0:
	case 1:
		for name, n := range c.other {
			if n == 1 {
				parts = append(parts, r.T("work.used", name))
			} else {
				parts = append(parts, r.T("work.used_times", name, n))
			}
		}
	default:
		total := 0
		for _, n := range c.other {
			total += n
		}
		parts = append(parts, r.n("work.other", total))
	}
	if len(parts) == 0 {
		switch {
		case c.think > 0:
			return `<span class="verb">` + esc(r.T("work.thought")) + `</span>`
		case c.notes > 0:
			return `<span class="verb">` + esc(r.n("work.note", c.notes)) + `</span>`
		}
		return ""
	}
	s := strings.Join(parts, r.T("work.sep"))
	return `<span class="verb">` + esc(upperFirst(s)) + `</span>`
}

// facts prints only the numbers that are not zero. Of several calls it says
// how many failed: a step with a failed call in it did not itself fail.
func (r *renderer) facts(c workCount, took time.Duration) string {
	var b strings.Builder
	failed, denied := r.n("fact.failed", c.failed), r.n("fact.denied", c.denied)
	if c.calls == 1 {
		failed, denied = r.T("call.failed"), r.T("call.denied")
	}
	if c.failed > 0 {
		b.WriteString(`<span class="bad">` + esc(failed) + `</span>`)
	}
	if c.denied > 0 {
		b.WriteString(`<span class="warn">` + esc(denied) + `</span>`)
	}
	if took >= time.Second {
		b.WriteString(`<span class="num">` + formatDuration(took.Seconds()) + `</span>`)
	}
	return b.String()
}

// --- Turns ---

func (r *renderer) turns(turns []*turn) {
	for _, t := range turns {
		r.turn(t)
	}
}

func (r *renderer) addr(key string) string {
	href := "?turn=" + key
	if r.inline {
		href = "#step-" + key
		if !strings.Contains(key, ".") {
			href = "#turn-" + key
		}
	}
	class := "addr"
	if !strings.Contains(key, ".") {
		class += " key on"
	}
	return `<a class="` + class + `" href="` + href + `" title="` + esc(r.T("turn.copy_link")) + `">` + key + `</a>`
}

func (r *renderer) turn(t *turn) {
	class := "turn"
	if t.T != nil && t.T.Superseded {
		class += " superseded"
	}
	r.w(`<section class="`, class, `" id="turn-`, t.Key, `" data-key="`, t.Key, `">`)
	if t.Compact != nil {
		r.compact(t.Compact)
	}
	if t.Ask != nil {
		r.ask(t)
	}
	for _, m := range t.Preamble {
		switch {
		case m.Kind == parser.KindInterjection:
			r.steppedIn(m)
		case r.answers:
		case m.Kind == parser.KindInterrupt:
			r.stopped(m)
		default:
			r.note(m, false)
		}
	}
	shown := r.shown(t.Steps)
	for _, st := range t.Steps[:len(t.Steps)-len(shown)] {
		for _, m := range st.said() {
			r.steppedIn(m) // the step is left out, the human's words are not
		}
	}
	for _, st := range shown {
		r.step(st, t.Ask != nil)
	}
	if t.Tail != nil {
		r.compact(t.Tail)
	}
	r.w(`</section>`)
}

// shown is the steps that are drawn: all of them, or for a digest the one
// the page keeps under "Answers".
func (r *renderer) shown(steps []*step) []*step {
	if r.answers && len(steps) > 1 {
		return steps[len(steps)-1:]
	}
	return steps
}

func (r *renderer) ask(t *turn) {
	m := t.Ask
	class := "ask"
	if text := parser.HumanText(firstText(m)); len(text) > 220 || strings.Count(text, "\n") > 2 {
		class += " long" // a sentence is a heading; a page of instructions is text
	}
	r.w(`<header class="`, class, `" id="msg-`, sanitizeID(m.UUID), `"><div class="ask-head">`, r.addr(t.Key))
	r.w(`<time datetime="`, m.Timestamp.Format(time.RFC3339), `" title="`, m.Timestamp.Local().Format("2006-01-02 15:04:05"), `">`, clock(m.Timestamp), `</time>`)
	r.w(`<span class="facts">`, r.turnFacts(t), `</span></div>`)
	if m.Kind == parser.KindCommand {
		name := m.CommandName
		if name == "" {
			name = "/command"
		}
		r.w(`<p class="cmd">`, esc(name))
		if m.CommandArgs != "" {
			r.w(` <span>`, esc(m.CommandArgs), `</span>`)
		}
		r.w(`</p>`)
	} else {
		r.said(m)
	}
	r.w(`</header>`)
}

// turnFacts totals the turn. The words "answers only" readers see stand
// in for the steps they hid, so the count always comes first.
func (r *renderer) turnFacts(t *turn) string {
	var parts []string
	add := func(class, text string) {
		parts = append(parts, `<span class="`+class+`">`+esc(text)+`</span>`)
	}
	if t.T != nil && t.T.Superseded {
		if t.T.SupersededByTurn > 0 {
			add("warn", r.T("turn.replaced_by", t.T.SupersededByTurn))
		} else {
			add("warn", r.T("turn.replaced"))
		}
	}
	if n := len(t.Steps); n > 0 {
		add("num", r.n("fact.step", n))
	}
	failed, denied, stops, joined := 0, 0, 0, len(t.saidFirst())
	for _, st := range t.Steps {
		c := st.count()
		failed, denied, stops, joined = failed+c.failed, denied+c.denied, stops+c.stops, joined+c.joined
	}
	if failed > 0 {
		add("bad", r.n("fact.failed", failed))
	}
	if denied > 0 {
		add("warn", r.n("fact.denied", denied))
	}
	if stops > 0 {
		add("warn", r.T("fact.stopped"))
	}
	if joined > 0 {
		add("warn", r.n("fact.stepped_in", joined))
	}
	if t.Active >= time.Second {
		add("num", formatDuration(t.Active.Seconds()))
	}
	if t.T != nil {
		if cost := t.T.CostUSD + t.T.AgentsCostUSD; cost > 0 {
			add("num", formatCost(cost))
		}
	}
	return strings.Join(parts, "")
}

// askText sets what the human typed apart from what they pasted and from
// what the harness added to the same message.
func (r *renderer) askText(text string) {
	for _, part := range parser.SplitPrompt(stripANSI(text)) {
		lines := strings.Count(part.Text, "\n") + 1
		switch part.Kind {
		case parser.PromptReminder:
			if r.inline {
				continue // a file for others: see harnessNote
			}
			r.fold("note", r.T("note.reminder"), oneLine(clip(part.Text, 120)), len(part.Text), `<pre>`+esc(part.Text)+`</pre>`, false)
		case parser.PromptPasted:
			r.w(`<div class="pasted"><span class="pasted-label">`, esc(r.n("ask.pasted", lines)), `</span>`)
			r.clamped("md", renderMarkdown(part.Text), lines, len(part.Text))
			r.w(`</div>`)
		default:
			r.clamped("md", renderMarkdown(part.Text), lines-1, len(part.Text))
		}
	}
}

// clamped folds long blocks behind "Show all" without removing a byte.
func (r *renderer) clamped(class, body string, lines, size int) {
	if lines <= clampLines && size < 4000 {
		r.w(`<div class="`, class, `">`, body, `</div>`)
		return
	}
	r.w(`<div class="clamp"><div class="`, class, `">`, body, `</div><button type="button" class="more">`,
		esc(r.T("common.show_all_lines", formatCount(lines+1))), `</button></div>`)
}

func (r *renderer) fold(class, label, preview string, size int, body string, open bool) {
	r.w(`<details class="`, class, `"`)
	if open {
		r.w(` open`)
	}
	r.w(`><summary><span class="verb">`, esc(label), `</span>`)
	if preview != "" {
		r.w(` <span class="arg">`, esc(preview), `</span>`)
	}
	r.w(`<span class="facts">`)
	if size > 0 {
		r.w(`<span class="num">`, formatBytes(int64(size)), `</span>`)
	}
	r.w(`</span></summary>`, body, `</details>`)
}

func (r *renderer) compact(m *parser.Message) {
	text := firstText(m)
	r.w(`<div class="compact" id="msg-`, sanitizeID(m.UUID), `">`)
	r.fold("note", r.T("turn.compacted"), clock(m.Timestamp), len(text), `<div class="md">`+renderMarkdown(text)+`</div>`, false)
	r.w(`</div>`)
}

// --- Steps ---

func (r *renderer) step(st *step, addressed bool) {
	class := "step"
	if st.Final {
		class += " final"
	}
	key := esc(st.Key) // an agent's step carries the agent's id, which a transcript can set
	r.w(`<div class="`, class, `" id="step-`, key, `" data-key="`, key, `">`)
	if st.Compact != nil {
		r.compact(st.Compact)
	}
	if addressed {
		r.w(r.addr(st.Key))
	}
	for _, m := range st.Say {
		r.w(`<div class="say" id="msg-`, sanitizeID(m.UUID), `">`)
		for _, b := range m.Content {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				r.w(`<div class="md">`, renderMarkdown(stripANSI(strings.TrimSpace(b.Text))), `</div>`)
			}
		}
		r.w(`</div>`)
	}
	r.work(st)
	r.w(`</div>`)
}

func (r *renderer) work(st *step) {
	parts := st.parts()
	for i, part := range parts {
		if i > 0 {
			r.steppedIn(part[0].Msg)
		}
		if r.answers {
			continue
		}
		c, body, took := st.count(), r.api("step", st.Key), st.End.Sub(st.Start)
		if len(parts) > 1 {
			c, body, took = st.countPart(part), body+"?part="+itoa(i), partTook(part)
		}
		r.workLine(part, c, body, took)
	}
}

// partTook is the time from the first call of a part to its last result.
func partTook(part []item) time.Duration {
	var start, end time.Time
	for _, it := range part {
		if it.Kind != itemCall {
			continue
		}
		if start.IsZero() {
			start = it.At
		}
		if at := it.At.Add(it.Took); at.After(end) {
			end = at
		}
	}
	return end.Sub(start)
}

func (r *renderer) workLine(items []item, c workCount, body string, took time.Duration) {
	agents := c.agents
	if own := slices.DeleteFunc(slices.Clone(items), item.isAgentLine); len(own) < len(items) {
		wrote := c.wrote
		c, took = countWork(own), partTook(own)
		c.wrote = wrote
	}
	if text := r.workText(c); text != "" {
		r.w(`<details class="work"`)
		if r.inline {
			r.w(`>`)
		} else {
			r.w(` data-body="`, esc(body), `">`)
		}
		if c.calls == 0 {
			took = 0
		}
		r.w(`<summary>`, text, `<span class="facts">`, r.facts(c, took), `</span></summary>`)
		if r.inline {
			r.w(`<div class="body">`)
			r.items(items)
			r.w(`</div>`)
		}
		r.w(`</details>`)
	}
	for _, a := range agents {
		r.agentLine(a)
	}
	for _, it := range items {
		if it.Kind == itemInterrupt {
			r.stopped(it.Msg)
		}
	}
}

// steppedIn is what the human typed while the agent worked. It is their
// words, so it is orange and nothing folds it away, and it has no number,
// because it did not start a turn.
func (r *renderer) steppedIn(m *parser.Message) {
	r.w(`<div class="stepped" id="msg-`, sanitizeID(m.UUID), `"><p class="stepped-head"><i class="key on"></i>`, esc(r.T("turn.you_stepped_in")),
		` <time datetime="`, m.Timestamp.Format(time.RFC3339), `" title="`, m.Timestamp.Local().Format("2006-01-02 15:04:05"), `">`, clock(m.Timestamp), `</time></p>`)
	r.said(m)
	r.w(`</div>`)
}

// said is the human's words and pictures.
func (r *renderer) said(m *parser.Message) {
	for i, b := range m.Content {
		switch b.Type {
		case "text":
			r.askText(b.Text)
		case "image":
			r.image(m, b, i)
		}
	}
}

func (r *renderer) stopped(m *parser.Message) {
	r.w(`<p class="stopped" id="msg-`, sanitizeID(m.UUID), `">`, esc(r.T("turn.you_stopped")), ` <time>`, clock(m.Timestamp), `</time></p>`)
}

func (r *renderer) agentLine(a *agentRun) {
	name := a.Type
	if name == "" {
		name = r.T("agent.name")
	}
	calls, took := a.Tools, a.took()
	if a.Result != nil {
		calls = max(calls, a.Result.TotalToolUseCount)
	}
	r.w(`<details class="agent" id="agent-`, sanitizeID(a.ID), `"`)
	if !r.inline {
		r.w(` data-body="`, esc(r.api("agent", a.ID)), `"`)
	}
	r.w(`><summary><span class="verb">`, esc(name), `</span> <span class="arg">`, esc(clip(oneLine(a.Task), 160)), `</span><span class="facts">`)
	if a.Call != nil {
		r.callState(*a.Call)
	}
	if calls > 0 {
		r.w(`<span class="num">`, esc(r.n("fact.call", calls)), `</span>`)
	}
	if res := a.Result; res != nil && res.ToolStats != nil && res.ToolStats.LinesAdded+res.ToolStats.LinesRemoved > 0 {
		r.w(`<span class="num">`, fmt.Sprintf("+%d -%d", res.ToolStats.LinesAdded, res.ToolStats.LinesRemoved), `</span>`)
	}
	if took >= time.Second {
		r.w(`<span class="num">`, formatDuration(took.Seconds()), `</span>`)
	}
	if a.Cost > 0 {
		r.w(`<span class="num">`, formatCost(a.Cost), `</span>`)
	}
	r.w(`</span></summary>`)
	if r.inline {
		r.w(`<div class="body">`)
		r.agentBody(a)
		r.w(`</div>`)
	}
	r.w(`</details>`)
}

func (r *renderer) agentBody(a *agentRun) {
	if a.Call != nil {
		r.callFold(*a.Call, r.T("agent.brief"), "", len(a.Steps) == 0)
	}
	if len(a.Steps) == 0 {
		why := "agent.no_transcript"
		if a.LeftOut {
			why = "agent.left_out"
		}
		r.w(`<p class="none">`, esc(r.T(why)), `</p>`)
	}
	for _, st := range a.Steps {
		r.step(st, false)
	}
}

// --- A step's calls ---

func (r *renderer) items(items []item) {
	calls := 0
	for _, it := range items {
		if it.Kind == itemCall && !it.isAgentLine() {
			calls++
		}
	}
	for i, it := range items {
		if it.isAgentLine() {
			continue
		}
		switch it.Kind {
		case itemCall:
			r.call(it, calls == 1)
		case itemThinking:
			text := strings.TrimSpace(it.Block.Text)
			r.fold("think", r.T("turn.thinking"), clip(oneLine(text), 140), len(text), `<div class="md">`+renderMarkdown(text)+`</div>`, r.thinking)
		case itemImage:
			r.image(it.Msg, it.Block, i)
		case itemNote:
			r.note(it.Msg, false)
		}
	}
}

func (r *renderer) call(it item, only bool) {
	name := it.Block.ToolName
	r.callFold(it, toolLabel(name), toolPreview(name, it.Block.ToolInput, r.run.Session.CWD), only || it.failed() || kindOfTool(name) == toolEdit || r.inline)
}

// callState says how a call ended when it did not end well.
func (r *renderer) callState(it item) {
	switch {
	case it.denied():
		r.w(`<span class="warn">`, esc(r.T("call.denied")), `</span>`)
	case it.failed():
		r.w(`<span class="bad">`, esc(r.T("call.failed")), `</span>`)
	case it.Result == nil:
		r.w(`<span class="faint">`, esc(r.T("call.no_result")), `</span>`)
	}
}

// callFold is one call as a line that opens on its input and its result.
func (r *renderer) callFold(it item, label, arg string, open bool) {
	name, failed := it.Block.ToolName, it.failed()
	class := "call"
	if failed {
		class += " bad-call"
	}
	r.w(`<details class="`, class, `" id="tool-`, sanitizeID(it.Block.ToolID), `" data-tool="`, esc(name), `"`)
	if open {
		r.w(` open`)
	}
	r.w(`><summary><span class="tool">`, esc(label), `</span> <span class="arg">`, esc(arg), `</span><span class="facts">`)
	if !it.isAgentLine() { // the agent's line has them
		r.callState(it)
		if it.Took >= time.Second {
			r.w(`<span class="num">`, formatDuration(it.Took.Seconds()), `</span>`)
		}
	}
	r.w(`</span></summary><div class="io">`)
	renderToolInput(r.b, name, it.Block.ToolInput)
	if it.Result != nil {
		r.result(it, failed)
	}
	if !r.inline && it.Msg.UUID != "" {
		r.w(`<p class="records"><a href="`, esc(r.api("raw", it.Msg.UUID)), `" target="_blank">`, esc(r.T("call.record")), `</a>`)
		if it.ResultM != nil && it.ResultM.UUID != "" {
			r.w(` <a href="`, esc(r.api("raw", it.ResultM.UUID)), `" target="_blank">`, esc(r.T("call.result_record")), `</a>`)
		}
		r.w(`</p>`)
	}
	r.w(`</div></details>`)
}

func (r *renderer) result(it item, failed bool) {
	text, images := resultParts(it.Result.ToolResult)
	text = strings.Trim(text, "\n")
	class := "out"
	if failed {
		class += " err"
	}
	if text != "" {
		full := len(text)
		if full > maxInlineText {
			text = strings.ToValidUTF8(text[:maxInlineText], "")
		}
		if kindOfTool(it.Block.ToolName) == toolAgent {
			r.clamped(class+" md", renderMarkdown(text), strings.Count(text, "\n"), len(text))
		} else {
			r.clamped(class, `<pre>`+esc(text)+`</pre>`, strings.Count(text, "\n"), len(text))
		}
		if full > maxInlineText {
			r.w(`<p class="none">`, esc(r.T("call.cut", formatBytes(maxInlineText), formatBytes(int64(full)))), `</p>`)
		}
	} else if len(images) == 0 {
		r.w(`<p class="none">`, esc(r.T("call.empty")), `</p>`)
	}
	for i, img := range images {
		r.image(it.ResultM, img, i)
	}
}

// note is a record the harness wrote: one faint line that opens.
func (r *renderer) note(m *parser.Message, open bool) {
	label := map[parser.MessageKind]string{
		parser.KindMeta:          "note.injected",
		parser.KindCommandOutput: "note.output",
		parser.KindNotification:  "note.notification",
		parser.KindSystem:        "note.system",
		parser.KindToolResult:    "note.orphan",
	}[m.Kind]
	if label == "" {
		label = "note.record"
	}
	var text string
	for _, b := range m.Content {
		switch b.Type {
		case "text":
			text += b.Text + "\n"
		case "tool_result":
			t, _ := resultParts(b.ToolResult)
			text += t + "\n"
		}
	}
	text = strings.TrimSpace(stripANSI(text))
	if text == "" {
		return
	}
	r.fold("note", r.T(label), clip(oneLine(stripTags(text)), 140), len(text), `<pre>`+esc(text)+`</pre>`, open)
}

var anyTag = regexp.MustCompile(`</?[a-zA-Z][\w-]*(?:\s[^>]*)?>`)

// stripTags drops harness markup from a one-line preview.
func stripTags(s string) string { return anyTag.ReplaceAllString(s, " ") }

var safeImage = regexp.MustCompile(`^image/(?:png|jpeg|gif|webp)$`)

func (r *renderer) image(m *parser.Message, b parser.ContentBlock, n int) {
	if b.ImageData == "" || !safeImage.MatchString(b.MediaType) {
		return
	}
	src := "data:" + b.MediaType + ";base64," + b.ImageData
	if !r.inline && m != nil && m.UUID != "" {
		src = r.api("image", m.UUID) + "?n=" + itoa(n)
		if m.Kind == parser.KindToolResult {
			src += "&in=result"
		}
	}
	if r.inline {
		// Once in the file, and it grows in place: browsers do not open a
		// link to a data: address.
		r.w(`<span class="shot" tabindex="0"><img loading="lazy" alt="`, esc(r.T("common.image")), `" src="`, esc(src), `"></span>`)
		return
	}
	r.w(`<a class="shot" href="`, esc(src), `" target="_blank"><img loading="lazy" alt="`, esc(r.T("common.image")), `" src="`, esc(src), `"></a>`)
}

// --- Outline ---

func (r *renderer) outline() {
	r.w(`<ol class="toc">`)
	for _, t := range r.run.Turns {
		if t.Ask == nil && len(t.Steps) == 0 {
			continue
		}
		r.w(`<li data-key="`, t.Key, `"`)
		if t.T != nil && t.T.Superseded {
			r.w(` class="superseded"`)
		}
		r.w(`><a class="toc-turn" href="#turn-`, t.Key, `">`)
		switch {
		case t.Ask != nil:
			r.w(`<span class="key">`, t.Key, `</span><span class="t">`, esc(r.askTitle(t.Ask)), `</span>`)
		default:
			r.w(`<span class="n"></span><span class="t faint">`, esc(r.T("turn.before_first")), `</span>`)
		}
		first, joined := t.saidFirst(), 0
		for _, st := range t.Steps {
			joined += len(st.said())
		}
		r.w(r.marks(t.Steps, len(first)+joined), `</a>`)
		if len(t.Steps)+len(first) > 0 {
			r.w(`<ol>`)
			r.tocSaid(first)
			hidden := len(t.Steps) - len(r.shown(t.Steps))
			for i, st := range t.Steps {
				if i >= hidden {
					r.tocStep(st, t.Ask != nil)
				}
				r.tocSaid(st.said())
			}
			r.w(`</ol>`)
		}
		r.w(`</li>`)
	}
	r.w(`</ol>`)
}

func (r *renderer) askTitle(m *parser.Message) string {
	if text := clip(oneLine(stripANSI(m.Said())), 160); text != "" {
		return text
	}
	for _, b := range m.Content {
		if b.Type == "image" {
			return r.T("ask.image_only")
		}
	}
	return clip(oneLine(stripTags(firstText(m))), 160)
}

// marks flags what failed in the steps and how often the human stepped in:
// stopped the agent, refused a call, or said something (joined).
func (r *renderer) marks(steps []*step, joined int) string {
	failed, stops := 0, joined
	for _, st := range steps {
		c := st.count()
		failed += c.failed
		stops += c.stops + c.denied
	}
	out := ""
	if stops > 0 {
		out += `<span class="warn flag" title="` + esc(tip(r.T("mark.stopped"), itoa(stops))) + `">` + itoa(stops) + `</span>`
	}
	if failed > 0 {
		out += `<span class="bad flag" title="` + esc(tip(r.T("details.failed"), itoa(failed))) + `">` + itoa(failed) + `</span>`
	}
	return out
}

func (r *renderer) tocStep(st *step, addressed bool) {
	r.w(`<li data-key="`, st.Key, `"><a href="#step-`, st.Key, `"><span class="n">`)
	if addressed {
		r.w(st.Key)
	}
	r.w(`</span><span class="t">`, esc(r.stepTitle(st)), `</span>`, r.marks([]*step{st}, 0), `</a></li>`)
}

// tocSaid is a line for each message the human typed while the agent worked.
func (r *renderer) tocSaid(said []*parser.Message) {
	for _, m := range said {
		r.w(`<li class="you"><a href="#msg-`, sanitizeID(m.UUID), `" title="`, esc(r.T("turn.you_stepped_in")), `"><span class="n"><i class="key on"></i></span><span class="t">`, esc(r.askTitle(m)), `</span></a></li>`)
	}
}

var mdNoise = strings.NewReplacer("**", "", "`", "", "__", "")

// stepTitle is the agent's own first sentence, or what it did when it
// said nothing.
func (r *renderer) stepTitle(st *step) string {
	for _, m := range st.Say {
		for _, line := range strings.Split(firstText(m), "\n") {
			line = strings.TrimSpace(strings.TrimLeft(line, "#>-* "))
			if line != "" {
				return clip(mdNoise.Replace(stripANSI(line)), 140)
			}
		}
	}
	return html.UnescapeString(strings.TrimSpace(anyTag.ReplaceAllString(r.workText(st.count()), "")))
}

// --- Tape ---

// tape draws the run against working time: one block per turn, one cell
// per step, as wide as the step took. Idle stretches are left out (a
// gap counts for at most five minutes), so an overnight pause does not
// flatten the work on either side of it.
func (r *renderer) tape() {
	steps := 0
	for _, t := range r.run.Turns {
		steps += len(t.Steps)
	}
	if steps < 3 {
		return
	}
	r.w(`<div class="tape" id="tape" aria-hidden="true"><div class="tape-track">`)
	for _, t := range r.run.Turns {
		if t.Ask == nil && len(t.Steps) == 0 {
			continue
		}
		var cells strings.Builder
		total := 0.0
		if t.Ask != nil {
			fmt.Fprintf(&cells, `<i class="u" data-go="turn-%s" title="%s"></i>`, t.Key, esc(tip(clip(r.askTitle(t.Ask), 100), t.Key, r.turnRows(t)...)))
		}
		for i, st := range t.Steps {
			end := st.End
			if i+1 < len(t.Steps) {
				end = t.Steps[i+1].Start
			}
			took := min(max(end.Sub(st.Start), 2*time.Second), gapCap).Seconds()
			total += took
			c := st.count()
			class := cellClass(c)
			if c.failed > 0 {
				class += " x"
			}
			if c.stops+c.denied+c.joined > 0 {
				class += " s"
			}
			fmt.Fprintf(&cells, `<i class="%s" style="flex-grow:%.0f;height:%d%%" data-go="step-%s" title="%s"></i>`,
				class, took, cellHeight(c), st.Key, esc(tip(clip(r.stepTitle(st), 100), st.Key, r.stepRows(st, c)...)))
		}
		label := ""
		if t.Ask != nil {
			label = t.Key
		}
		fmt.Fprintf(r.b, `<div class="tape-turn" style="flex-grow:%.0f" data-key="%s"><span class="tape-n d%d" data-go="turn-%s">%s</span><span class="tape-cells">%s</span></div>`,
			max(total, 2), t.Key, min(len(label), 4), t.Key, label, cells.String())
	}
	r.w(`</div><div class="tape-now" id="tape-now"></div></div>`)
}

func (r *renderer) turnRows(t *turn) []row {
	rows := []row{{r.T("tip.steps"), itoa(len(t.Steps)), ""}}
	if t.Active >= time.Second {
		rows = append(rows, row{r.T("tip.took"), formatDuration(t.Active.Seconds()), ""})
	}
	if t.T != nil {
		rows = append(rows, row{r.T("col.cost"), money(t.T.CostUSD + t.T.AgentsCostUSD), ""})
	}
	return rows
}

func (r *renderer) stepRows(st *step, c workCount) []row {
	var rows []row
	if took := st.End.Sub(st.Start); took >= time.Second {
		rows = append(rows, row{r.T("tip.took"), formatDuration(took.Seconds()), ""})
	}
	if c.calls > 0 {
		rows = append(rows, row{r.T("tip.calls"), itoa(c.calls), ""})
	}
	if c.failed > 0 {
		rows = append(rows, row{r.T("tip.failed"), itoa(c.failed), ""})
	}
	return rows
}

// cellClass colors a step by the most consequential thing it did.
func cellClass(c workCount) string {
	switch {
	case c.weight == parser.Changed || c.wrote > 0:
		return "edit"
	case c.kinds[toolAgent] > 0:
		return "agents"
	case c.weight == parser.Ran:
		return "ran"
	case c.calls > 0:
		return "look"
	}
	return "said"
}

// cellHeight is how much a step touched the world, in percent of the tape:
// words, reading, running, and then changing files, which grows with how
// many it changed. Without that growth a long session is one black wall.
func cellHeight(c workCount) int {
	switch {
	case c.weight == parser.Changed || c.wrote > 0:
		files := max(len(c.files[toolEdit])+c.wrote, 1)
		return min(60+10*bits.Len(uint(files)), 100) //nolint:gosec // at least 1
	case c.weight == parser.Ran:
		return 48
	case c.calls > 0:
		return 28
	}
	return 12
}

// shapeSVG draws a session's shape (parser.ShapeBuilder) for a list row:
// a prompt is a full cell in the human's color, work is as tall as it
// touched the world. A session whose shape was not measured gets a hollow
// cell, never an empty space that would read as "nothing happened".
func shapeSVG(shape string) template.HTML {
	if shape == "" {
		return `<svg class="shape" viewBox="0 0 120 18" aria-hidden="true"><path class="none" d="M.5 7.5h7v10h-7z"/></svg>`
	}
	var work, asks strings.Builder
	for i, c := range []byte(shape) {
		if c == 'u' {
			fmt.Fprintf(&asks, "M%d 0h2v18h-2z", i*3)
			continue
		}
		h := 3 + min(max(int(c-'0'), 0), 9)*15/9
		fmt.Fprintf(&work, "M%d %dh2v%dh-2z", i*3, 18-h, h)
	}
	return template.HTML(`<svg class="shape" viewBox="0 0 120 18" aria-hidden="true"><path class="w" d="` + work.String() + `"/><path class="u" d="` + asks.String() + `"/></svg>`) //nolint:gosec // digits only
}
