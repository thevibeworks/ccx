package web

import (
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/trace"
)

// A run is one session arranged the way it is read: turns, each opened
// by a human ask, made of steps, each opened by the agent saying what it
// is about to do. The numbering is trace.Analyze's, so "3.4" here is
// "3.4" in `ccx trace`, in a citation and in a URL.

type run struct {
	Session *parser.Session
	Project string // encoded project name, for links
	Trace   *trace.TraceResult
	Turns   []*turn
	Agents  map[string]*agentRun

	started []*agentRun       // the agents with a transcript, in the order they started
	place   map[string]string // message UUID -> step address ("3" or "3.4")
}

// turn is one human ask and the work it caused. A block without an Ask
// is work recorded before the first one (a resumed or forked session):
// trace has no number for it, so neither does its address.
type turn struct {
	Key      string // "3", or "c1" for an unnumbered block
	T        *trace.Turn
	Ask      *parser.Message
	Steps    []*step
	Compact  *parser.Message // the summary this ask started from
	Start    time.Time
	End      time.Time
	Active   time.Duration
	Preamble []*parser.Message // harness records before the first step
	Tail     *parser.Message   // a compaction nothing came after
}

type step struct {
	Key     string // "3.4"
	Index   int
	T       *trace.Step
	Compact *parser.Message   // the summary the agent resumed from here
	Say     []*parser.Message // the narration, in full
	Items   []item            // what it did after saying so
	Start   time.Time
	End     time.Time
	Final   bool // the turn's last words, with no work after them
}

type itemKind int

const (
	itemCall itemKind = iota
	itemThinking
	itemNote
	itemInterrupt
	itemInterjection // what the human typed while the agent worked
	itemImage
)

type item struct {
	Kind    itemKind
	Msg     *parser.Message
	Block   parser.ContentBlock
	Result  *parser.ContentBlock
	ResultM *parser.Message
	Agent   *agentRun
	At      time.Time
	Took    time.Duration
}

func (it item) denied() bool {
	if it.Result == nil {
		return false
	}
	text, _ := resultParts(it.Result.ToolResult)
	return parser.IsToolDenial(text)
}

func (it item) failed() bool {
	return it.Result != nil && it.Result.IsError && !it.denied()
}

// agentRun is a subagent's own transcript: the same steps, no asks.
type agentRun struct {
	ID       string
	Type     string
	Task     string
	Call     *item // the call that started it: its brief and its answer
	Steps    []*step
	Messages int
	Result   *parser.SubAgentResultData
	Cost     float64
	Tools    int
	Start    time.Time
	End      time.Time
	Attached bool // linked to the call that started it
	LeftOut  bool // it has steps, and the export was asked not to show them
}

// took is the agent's own working time. The call that started it can wait
// longer, for the other agents of the same step.
func (a *agentRun) took() time.Duration {
	if a.Result != nil && a.Result.TotalDurationMs > 0 {
		return time.Duration(a.Result.TotalDurationMs) * time.Millisecond
	}
	return a.End.Sub(a.Start)
}

// isAgentLine says that the call is shown as its agent's line, and so not
// again among the calls.
func (it item) isAgentLine() bool {
	return it.Agent != nil && it.Agent.Call != nil && it.Agent.Call.Block.ToolID == it.Block.ToolID
}

const gapCap = 5 * time.Minute // same cap trace uses for active time

func buildRun(s *parser.Session, project string) *run {
	r := &run{
		Session: s,
		Project: project,
		Trace:   trace.Analyze(s),
		Agents:  map[string]*agentRun{},
		place:   map[string]string{},
	}
	all := parser.FlattenSessionMessages(s)
	r.collectAgents(all)

	byIndex := make(map[int]*trace.Turn, len(r.Trace.Turns))
	for i := range r.Trace.Turns {
		byIndex[r.Trace.Turns[i].Index] = &r.Trace.Turns[i]
	}

	// Block boundaries follow trace.segmentTurns: a prompt or a command
	// opens a numbered block, and everything until the next one is in it.
	var cur *turn
	var body []*parser.Message
	numbered, blocks := 0, 0
	close := func() {
		if cur == nil {
			return
		}
		r.fill(cur, body)
		if cur.Ask != nil && cur.T == nil && len(cur.Steps) == 0 {
			cur, body = nil, nil // trace dropped it: an empty command
			return
		}
		if cur.Ask != nil || cur.Tail != nil || len(cur.Steps)+len(cur.Preamble) > 0 {
			r.Turns = append(r.Turns, cur)
		}
		cur, body = nil, nil
	}
	for _, m := range all {
		if m == nil || m.IsSidechain {
			continue
		}
		switch m.Kind {
		case parser.KindUserPrompt, parser.KindCommand:
			// A compaction directly followed by a prompt is how that prompt
			// starts, not how the last turn ended.
			var compact *parser.Message
			if i := lastCompaction(body); i >= 0 && !hasWork(body[i:]) {
				compact = body[i]
				body = append(body[:i:i], body[i+1:]...)
			}
			close()
			numbered++
			blocks++
			cur = &turn{Key: strconv.Itoa(numbered), T: byIndex[numbered], Ask: m, Compact: compact, Start: m.Timestamp, End: m.Timestamp}
		default:
			if cur == nil {
				blocks++
				cur = &turn{Key: "c" + strconv.Itoa(blocks), Start: m.Timestamp, End: m.Timestamp}
			}
			body = append(body, m)
		}
	}
	close()

	for _, t := range r.Turns {
		if t.Ask != nil {
			r.mark(t.Ask, t.Key)
		}
		r.mark(t.Compact, t.Key)
		r.mark(t.Tail, t.Key)
		for _, p := range t.Preamble {
			r.mark(p, t.Key)
		}
		for _, st := range t.Steps {
			r.markStep(st, st.Key)
		}
	}
	return r
}

func lastCompaction(msgs []*parser.Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Kind == parser.KindCompactSummary {
			return i
		}
	}
	return -1
}

func hasWork(msgs []*parser.Message) bool {
	for _, m := range msgs {
		if m.Kind == parser.KindAssistant {
			return true
		}
	}
	return false
}

func (r *run) mark(m *parser.Message, key string) {
	if m != nil && m.UUID != "" {
		if _, taken := r.place[m.UUID]; !taken {
			r.place[m.UUID] = key
		}
	}
}

func (r *run) markStep(st *step, key string) {
	r.mark(st.Compact, key)
	for _, m := range st.Say {
		r.mark(m, key)
	}
	for _, it := range st.Items {
		r.mark(it.Msg, key)
		r.mark(it.ResultM, key)
		if it.Agent != nil {
			for _, as := range it.Agent.Steps {
				r.markStep(as, key)
			}
		}
	}
}

func firstText(m *parser.Message) string {
	if m == nil {
		return ""
	}
	for _, b := range m.Content {
		if b.Type == "text" {
			if t := strings.TrimSpace(b.Text); t != "" {
				return t
			}
		}
	}
	return ""
}

// fill arranges a block's messages into steps.
func (r *run) fill(t *turn, msgs []*parser.Message) {
	t.Steps, t.Preamble, t.Tail = r.steps(msgs, t.Key)
	prev := t.Start
	for _, m := range msgs {
		if m.Timestamp.IsZero() || m.Kind == parser.KindInterjection { // typed before the record above it was written
			continue
		}
		if t.Start.IsZero() {
			t.Start, prev = m.Timestamp, m.Timestamp
		}
		if gap := m.Timestamp.Sub(prev); gap > 0 {
			t.Active += min(gap, gapCap)
		}
		prev = m.Timestamp
		if m.Timestamp.After(t.End) {
			t.End = m.Timestamp
		}
	}
	if t.T != nil {
		for i, st := range t.Steps {
			if i < len(t.T.Steps) {
				st.T = &t.T.Steps[i]
			}
		}
	}
	if n := len(t.Steps); n > 0 {
		last := t.Steps[n-1]
		last.Final = len(last.Say) > 0 && !last.worked()
	}
}

// worked reports whether the step did anything after speaking.
func (st *step) worked() bool {
	for _, it := range st.Items {
		if it.Kind == itemCall || it.Kind == itemInterrupt {
			return true
		}
	}
	return false
}

// parts divides what a step did where the human stepped in, because what
// came before their words was done without them. Every part but the first
// begins with the interjection.
func (st *step) parts() [][]item {
	parts, from := [][]item{}, 0
	for i, it := range st.Items {
		if it.Kind == itemInterjection {
			parts, from = append(parts, st.Items[from:i]), i
		}
	}
	return append(parts, st.Items[from:])
}

// said is what the human typed during the step.
func (st *step) said() (said []*parser.Message) {
	for _, part := range st.parts()[1:] {
		said = append(said, part[0].Msg)
	}
	return said
}

// saidFirst is what the human typed before the turn's first step.
func (t *turn) saidFirst() (said []*parser.Message) {
	for _, m := range t.Preamble {
		if m.Kind == parser.KindInterjection {
			said = append(said, m)
		}
	}
	return said
}

// steps splits messages into say-then-do units with trace.buildTurn's
// rule: an assistant text opens a step, a call with no step open makes
// an unspoken first one.
func (r *run) steps(msgs []*parser.Message, key string) (steps []*step, preamble []*parser.Message, tail *parser.Message) {
	owner := map[string]*step{}
	var pending []item // thinking that belongs to the words that follow it
	var pendingID string

	var compact *parser.Message // set from a compaction until work resumes

	open := func(at time.Time) *step {
		st := &step{Index: len(steps) + 1, Start: at, End: at, Compact: compact}
		compact = nil
		st.Key = key + "." + strconv.Itoa(st.Index)
		steps = append(steps, st)
		return st
	}
	last := func() *step {
		if len(steps) == 0 {
			return nil
		}
		return steps[len(steps)-1]
	}
	// Thinking never opens a step: trace does not count it, and the
	// numbers have to agree. With nothing to attach to it waits.
	flush := func() {
		if st := last(); st != nil {
			st.Items = append(st.Items, pending...)
			pending = nil
		}
	}

	for _, m := range msgs {
		switch m.Kind {
		case parser.KindAssistant:
			spoke := firstText(m) != ""
			if spoke {
				if pendingID != m.ResponseID || m.ResponseID == "" {
					flush()
				}
				st := open(m.Timestamp)
				st.Items = append(st.Items, pending...)
				pending = nil
				st.Say = append(st.Say, m)
			} else if m.Usage != nil && compact != nil {
				open(m.Timestamp)
			}
			for _, b := range m.Content {
				switch b.Type {
				case "thinking":
					if strings.TrimSpace(b.Text) == "" {
						continue
					}
					it := item{Kind: itemThinking, Msg: m, Block: b, At: m.Timestamp}
					if spoke {
						last().Items = append(last().Items, it)
					} else {
						pending = append(pending, it)
						pendingID = m.ResponseID
					}
				case "tool_use":
					if b.ToolName == "" {
						continue
					}
					st := last()
					if st == nil || compact != nil {
						st = open(m.Timestamp)
					}
					flush()
					st.Items = append(st.Items, item{Kind: itemCall, Msg: m, Block: b, At: m.Timestamp})
					if b.ToolID != "" {
						owner[b.ToolID] = st
					}
				case "image":
					flush()
					if st := last(); st != nil {
						st.Items = append(st.Items, item{Kind: itemImage, Msg: m, Block: b, At: m.Timestamp})
					}
				}
			}
			if st := last(); st != nil && m.Timestamp.After(st.End) {
				st.End = m.Timestamp
			}
		case parser.KindToolResult:
			for i := range m.Content {
				b := m.Content[i]
				if b.Type != "tool_result" {
					continue
				}
				st := owner[b.ToolID]
				if st == nil {
					if st = last(); st != nil {
						st.Items = append(st.Items, item{Kind: itemNote, Msg: m, Block: b, At: m.Timestamp})
					}
					continue
				}
				if m.Timestamp.After(st.End) {
					st.End = m.Timestamp
				}
				for j := range st.Items {
					it := &st.Items[j]
					if it.Kind == itemCall && it.Block.ToolID == b.ToolID && it.Result == nil {
						it.Result, it.ResultM = &b, m
						if !it.At.IsZero() && m.Timestamp.After(it.At) {
							it.Took = m.Timestamp.Sub(it.At)
						}
						if m.SubAgentResult != nil {
							it.Agent = r.attach(m.SubAgentResult)
						}
						break
					}
				}
			}
		case parser.KindCompactSummary:
			flush()
			compact = m
		case parser.KindInterrupt:
			flush()
			if st := last(); st != nil {
				st.Items = append(st.Items, item{Kind: itemInterrupt, Msg: m, At: m.Timestamp})
			} else {
				preamble = append(preamble, m)
			}
		case parser.KindInterjection:
			// Thinking that waits for its words goes on waiting: the
			// human's came between the two.
			if st := last(); st != nil {
				st.Items = append(st.Items, item{Kind: itemInterjection, Msg: m, At: m.Timestamp})
			} else {
				preamble = append(preamble, m)
			}
		default:
			if st := last(); st != nil {
				st.Items = append(st.Items, item{Kind: itemNote, Msg: m, At: m.Timestamp})
			} else {
				preamble = append(preamble, m)
			}
		}
	}
	if len(pending) > 0 && last() == nil {
		open(pending[0].At) // a turn that was stopped while still thinking
	}
	flush()
	r.attachByPrompt(steps)
	return steps, preamble, compact
}

// collectAgents groups subagent messages into their own transcripts.
func (r *run) collectAgents(all []*parser.Message) {
	byID := map[string][]*parser.Message{}
	var order []string
	for _, m := range all {
		if m == nil || !m.IsSidechain || m.AgentID == "" {
			continue
		}
		if _, seen := byID[m.AgentID]; !seen {
			order = append(order, m.AgentID)
		}
		byID[m.AgentID] = append(byID[m.AgentID], m)
	}
	for _, id := range order {
		msgs := byID[id]
		a := &agentRun{ID: id, Messages: len(msgs)}
		for _, m := range msgs {
			if a.Start.IsZero() || (!m.Timestamp.IsZero() && m.Timestamp.Before(a.Start)) {
				a.Start = m.Timestamp
			}
			if m.Timestamp.After(a.End) {
				a.End = m.Timestamp
			}
			if m.Usage != nil {
				a.Cost += m.Usage.CostUSD
			}
			for _, b := range m.Content {
				if b.Type == "tool_use" {
					a.Tools++
				}
			}
			if a.Task == "" && m.Type == "user" {
				a.Task = firstText(m)
			}
		}
		r.Agents[id] = a
		r.started = append(r.started, a)
	}
	sort.SliceStable(r.started, func(i, j int) bool { return r.started[i].Start.Before(r.started[j].Start) })
	// Second pass: an agent's steps can name agents it started itself.
	for _, id := range order {
		var work []*parser.Message
		for i, m := range byID[id] {
			if i == 0 && m.Type == "user" {
				continue // the brief: the call that started it already shows it
			}
			work = append(work, m)
		}
		r.Agents[id].Steps, _, _ = r.steps(work, id)
	}
}

// attach links a call to its agent by the id the result carries.
func (r *run) attach(res *parser.SubAgentResultData) *agentRun {
	if res.AgentID == "" {
		return nil
	}
	a := r.Agents[res.AgentID]
	if a == nil {
		a = &agentRun{ID: res.AgentID}
		r.Agents[res.AgentID] = a
	}
	a.Result, a.Attached = res, true
	if a.Type == "" {
		a.Type = res.AgentType
	}
	return a
}

// attachByPrompt links calls whose result has not landed (a running or
// interrupted agent) by the brief they were given, which is the agent's
// first message word for word. No match means no link: an agent is
// never pinned to a call by its position in a list. Of several with the
// same brief, the one that started first belongs to the first call.
func (r *run) attachByPrompt(steps []*step) {
	for _, st := range steps {
		for i := range st.Items {
			it := &st.Items[i]
			if it.Kind != itemCall || kindOfTool(it.Block.ToolName) != toolAgent {
				continue
			}
			m, _ := it.Block.ToolInput.(map[string]any)
			if it.Agent == nil {
				prompt := strings.TrimSpace(str(m, "prompt"))
				if prompt == "" {
					continue
				}
				for _, a := range r.started {
					if !a.Attached && strings.TrimSpace(a.Task) == prompt {
						a.Attached = true
						it.Agent = a
						break
					}
				}
			}
			if it.Agent != nil {
				if t := str(m, "subagent_type"); t != "" {
					it.Agent.Type = t
				}
				if d := str(m, "description"); d != "" {
					it.Agent.Task = d
				}
				if it.Agent.Call == nil {
					it.Agent.Call = it
				}
			}
		}
	}
}

// find returns the step at an address ("3.4", "c2.1").
func (r *run) find(key string) *step {
	turnKey, _, _ := strings.Cut(key, ".")
	for _, t := range r.Turns {
		if t.Key != turnKey {
			continue
		}
		for _, st := range t.Steps {
			if st.Key == key {
				return st
			}
		}
	}
	return nil
}

// resolveTurnTarget maps a ?turn= value ("54" or "54.10", the trace
// citation format) to the element to land on. An unknown step falls
// back to its turn; an unknown turn is "".
func (r *run) resolveTurnTarget(param string) string {
	turnPart, stepPart, hasStep := strings.Cut(param, ".")
	turnPart, stepPart = strings.TrimSpace(turnPart), strings.TrimSpace(stepPart)
	for _, t := range r.Turns {
		if t.Key != turnPart {
			continue
		}
		if hasStep {
			for _, st := range t.Steps {
				if strconv.Itoa(st.Index) == stepPart {
					return "step-" + st.Key
				}
			}
		}
		return "turn-" + t.Key
	}
	return ""
}

// --- Cache ---

// runCache keeps the last few arranged sessions, keyed by
// parser.SourceStamp: opening a step must not parse the session again.
type runCache struct {
	mu      sync.Mutex
	entries []*runEntry
}

type runEntry struct {
	path  string
	mtime time.Time
	size  int64
	once  sync.Once
	run   *run
	err   error
}

const runCacheSize = 6

var runs runCache

func (c *runCache) load(project string, s *parser.Session) (*run, error) {
	mtime, size, err := parser.SourceStamp(s.FilePath)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	var e *runEntry
	for i, have := range c.entries {
		if have.path == s.FilePath {
			c.entries = append(c.entries[:i], c.entries[i+1:]...)
			if have.mtime.Equal(mtime) && have.size == size {
				e = have
			}
			break
		}
	}
	if e == nil {
		e = &runEntry{path: s.FilePath, mtime: mtime, size: size}
	}
	c.entries = append([]*runEntry{e}, c.entries...)
	if len(c.entries) > runCacheSize {
		c.entries = c.entries[:runCacheSize]
	}
	c.mu.Unlock()

	e.once.Do(func() {
		full, err := sessionProvider.ParseSession(s.FilePath)
		if err != nil {
			e.err = err
			return
		}
		if full.Title == "" {
			full.Title = s.Title
		}
		if full.Summary == "" || full.Summary == "(no summary)" {
			full.Summary = s.Summary
		}
		e.run = buildRun(full, project)
	})
	return e.run, e.err
}
