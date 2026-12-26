package trace

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

const CallsKind = "ccx.calls.v1"

// Address is a turn, or one step of it: "3" or "3.4", as the outline,
// the web UI and a citation write it.
type Address struct {
	Turn int
	Step int // 0 = the whole turn
}

func ParseAddress(s string) (Address, error) {
	turn, step, hasStep := strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "#"), ".")
	var a Address
	var err error
	if a.Turn, err = strconv.Atoi(turn); err == nil && hasStep {
		a.Step, err = strconv.Atoi(step)
	}
	if err != nil || a.Turn < 1 || hasStep && a.Step < 1 {
		return Address{}, fmt.Errorf("invalid turn %q (want a turn like 3, or a step like 3.4)", s)
	}
	return a, nil
}

func (a Address) String() string {
	if a.Step == 0 {
		return strconv.Itoa(a.Turn)
	}
	return fmt.Sprintf("%d.%d", a.Turn, a.Step)
}

// Select returns the turn at an address. With a step in the address the
// turn holds only that step and what the human typed in it; its own rollups
// stay the whole turn's.
func (r *TraceResult) Select(a Address) (*Turn, error) {
	for i := range r.Turns {
		if r.Turns[i].Index != a.Turn {
			continue
		}
		turn := r.Turns[i]
		if a.Step == 0 {
			return &turn, nil
		}
		if a.Step > len(turn.Steps) {
			return nil, fmt.Errorf("step %s not found (turn %d has %d steps)", a, a.Turn, len(turn.Steps))
		}
		step := turn.Steps[a.Step-1]
		turn.Steps = []Step{step}
		turn.Interjections = nil
		for _, said := range r.Turns[i].Interjections {
			if said.Step == a.Step {
				turn.Interjections = append(turn.Interjections, said)
			}
		}
		return &turn, nil
	}
	return nil, fmt.Errorf("turn %d not found (session has %d turns; run `ccx trace` for the outline)", a.Turn, len(r.Turns))
}

// CallsReport is every tool call of a turn or step with its input and
// output whole. Unlike the evidence bundle nothing in it is cut.
type CallsReport struct {
	Kind    string         `json:"kind"`
	Session SessionMeta    `json:"session"`
	Turn    int            `json:"turn"`
	Step    int            `json:"step,omitempty"`
	Calls   []CallDetail   `json:"calls"`
	Scripts []ScriptDetail `json:"scripts,omitempty"`
}

type CallDetail struct {
	Address   string    `json:"address"` // turn.step
	Index     int       `json:"index"`   // within the step, from 1
	MessageID string    `json:"message_id,omitempty"`
	ToolID    string    `json:"tool_id,omitempty"`
	Name      string    `json:"name"`
	Timestamp time.Time `json:"timestamp,omitzero"`
	Ended     time.Time `json:"ended,omitzero"`
	// Script is the tool_id of the program that made this call; its
	// source and what it printed are in scripts[].
	Script string `json:"script,omitempty"`
	Input  any    `json:"input"`
	// Output is null for a call that has no result in the transcript.
	Output   any  `json:"output"`
	NoResult bool `json:"no_result,omitempty"`
	IsError  bool `json:"is_error,omitempty"`
	Denied   bool `json:"denied,omitempty"`
	Unread   bool `json:"unread,omitempty"`
	NoStatus bool `json:"no_status,omitempty"`
}

type ScriptDetail struct {
	ToolID string `json:"tool_id"`
	Tool   string `json:"tool"`
	Source string `json:"source"`
	Output string `json:"output"`
}

func BuildCalls(result *TraceResult, a Address) (*CallsReport, error) {
	turn, err := result.Select(a)
	if err != nil {
		return nil, err
	}
	report := &CallsReport{Kind: CallsKind, Session: result.Session, Turn: a.Turn, Step: a.Step, Calls: []CallDetail{}}
	seen := map[*parser.Script]bool{}
	for _, step := range turn.Steps {
		for i, c := range step.Calls {
			d := CallDetail{
				Address:   Address{Turn: turn.Index, Step: step.Index}.String(),
				Index:     i + 1,
				MessageID: c.Message.UUID,
				ToolID:    c.Use.ToolID,
				Name:      c.Use.ToolName,
				Timestamp: c.Message.Timestamp,
				Ended:     c.Ended,
				Input:     c.Use.ToolInput,
				NoResult:  c.Result == nil,
				Denied:    c.Denied,
				Unread:    c.Use.Unread,
				NoStatus:  c.Use.NoStatus,
			}
			if c.Result != nil {
				d.Output = c.Result.ToolResult
				d.IsError = c.Result.IsError && !c.Denied
			}
			// A program that is listed as itself needs no second copy.
			if s := c.Message.Script; s != nil && c.Use.ToolID != s.ToolID {
				d.Script = s.ToolID
				if !seen[s] {
					seen[s] = true
					report.Scripts = append(report.Scripts, ScriptDetail{ToolID: s.ToolID, Tool: s.Tool, Source: s.Source, Output: s.Output})
				}
			}
			report.Calls = append(report.Calls, d)
		}
	}
	return report, nil
}
