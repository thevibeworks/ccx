package parser

import (
	"slices"
	"strings"
	"time"
)

// Where a session stands is read from its last records, never from the age
// of its file: a file written a minute ago can hold a finished turn, and an
// agent waiting for a long build writes nothing for as long as it runs.

// askingTools hand the next move to the human.
var askingTools = map[string]bool{
	"AskUserQuestion": true, "ExitPlanMode": true, // Claude Code
	"request_user_input": true, // Codex
}

type openCall struct {
	id, tool string
	at       time.Time
}

// Standing follows a transcript record by record and says how it ends. Both
// parsers of a provider feed it, so a list and a page agree.
type Standing struct {
	state State
	open  []openCall

	before *Standing // as it stood before a command that the client may answer by itself
	local  bool      // the client's answer to one was the last record
}

// Worked: the agent has the next move. A new prompt drops the calls an
// earlier turn left open; their results are not coming.
func (st *Standing) Worked(prompt bool) {
	if prompt {
		st.open = nil
	}
	st.state = StateWorking
}

// Ended: the turn is over, or the human stopped it.
func (st *Standing) Ended() { st.state, st.open = StateDone, nil }

func (st *Standing) Called(id, tool string, at time.Time) {
	st.state = StateWorking
	if id != "" && !slices.ContainsFunc(st.open, func(c openCall) bool { return c.id == id }) {
		st.open = append(st.open, openCall{id, tool, at})
	}
}

func (st *Standing) Returned(id string) {
	st.open = slices.DeleteFunc(st.open, func(c openCall) bool { return c.id == id })
	st.state = StateWorking
}

// owners collects the accounts a transcript names, each once.
type owners []string

func (o *owners) see(org, user string) {
	id := org + "/" + user
	if org == "" || user == "" || len(*o) > 0 && (*o)[len(*o)-1] == id {
		return
	}
	// The last one is whose quota is spent now, so a return to an earlier
	// account moves it to the end.
	*o = append(slices.DeleteFunc(*o, func(have string) bool { return have == id }), id)
}

// Put writes the result into the session.
func (st *Standing) Put(s *Session) {
	s.State = st.state
	if st.state != StateWorking || len(st.open) == 0 {
		return
	}
	for _, c := range st.open {
		if askingTools[c.tool] {
			s.State, s.Doing, s.DoingSince = StateAsking, c.tool, c.at
			return
		}
	}
	s.Doing, s.DoingSince = st.open[0].tool, st.open[0].at
}

// back undoes a command the client answered by itself: /usage and /model do
// not wake an idle agent, nor stop a working one.
func (st *Standing) back() {
	if st.before != nil {
		*st = *st.before
	}
	if st.state == StateUnknown {
		st.state = StateDone // nothing but commands so far
	}
	st.local = true
}

// claude reads one record of a main thread.
func (st *Standing) claude(kind, subtype string, content any, stopReason string, meta, compact bool, at time.Time) {
	if kind != "user" && kind != "assistant" && kind != "system" {
		return
	}
	local := st.local
	st.local = false
	blocks, _ := content.([]any)
	switch kind {
	case "system":
		switch subtype {
		case "local_command":
			st.back()
		case "turn_duration": // written when a turn is over
			st.Ended()
		default:
			st.local = local
		}
	case "assistant":
		st.before = nil
		called := false
		for _, b := range blocks {
			if m, ok := b.(map[string]any); ok && m["type"] == "tool_use" {
				id, _ := m["id"].(string)
				tool, _ := m["name"].(string)
				st.Called(id, tool, at)
				called = true
			}
		}
		switch {
		case called:
		case stopReason == "" || stopReason == "tool_use" || stopReason == "pause_turn":
			st.Worked(false)
		default: // end_turn, stop_sequence, refusal, max_tokens
			st.Ended()
		}
	case "user":
		for _, b := range blocks {
			if m, ok := b.(map[string]any); ok && m["type"] == "tool_result" {
				id, _ := m["tool_use_id"].(string)
				st.before = nil
				st.Returned(id)
				return
			}
		}
		if compact {
			return // the summary replaces the past, it does not ask for anything
		}
		text := strings.TrimSpace(extractTextFromContent(content))
		switch said, harness := ClassifyUserText(text); {
		case strings.HasPrefix(text, "<local-command-caveat>"): // a command follows
		case said == KindCommandOutput:
			st.back()
		case said == KindInterrupt, strings.HasPrefix(text, "<bash-"), // the human's own shell
			strings.Contains(text, "<command-name>/exit<"), strings.Contains(text, "<command-name>/quit<"):
			st.before = nil
			st.Ended()
		case said == KindCommand:
			if st.before == nil {
				was := *st
				st.before = &was
			}
			st.Worked(true)
		case meta && local: // what the command printed, for the agent to read when it wakes
			st.local = true
		default: // a prompt, what a command says to the agent, a note of a finished task
			st.before = nil
			st.Worked(!meta && !harness)
		}
	}
}

const (
	// quietWork is how long an agent with the next move may write nothing and
	// still count as working: a command may run ten minutes in the foreground.
	quietWork = 10 * time.Minute
	// freshWrite is the same for a record that does not say how it ends.
	freshWrite = 2 * time.Minute
	// stillAsking: a question older than this was left, not forgotten.
	stillAsking = 24 * time.Hour
)

// AtWork reports whether an agent works in this session now: it, or a
// subagent of it, has the next move and wrote something lately. A process
// that was killed in mid-turn looks the same for ten minutes; the record
// cannot tell the two apart.
func (s *Session) AtWork(now time.Time) bool {
	if now.Sub(s.AgentsAt) < freshWrite {
		return true
	}
	switch s.State {
	case StateDone, StateAsking:
		return false
	case StateWorking:
		return now.Sub(s.EndTime) < quietWork
	}
	return now.Sub(s.EndTime) < freshWrite
}

// Asking reports whether the session waits for an answer from the human.
func (s *Session) Asking(now time.Time) bool {
	return s.State == StateAsking && now.Sub(s.EndTime) < stillAsking
}

// Live is either: something will happen here, or waits for the human to
// make it happen.
func (s *Session) Live(now time.Time) bool { return s.AtWork(now) || s.Asking(now) }
