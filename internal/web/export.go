package web

import (
	"io"
	"slices"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/i18n"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/redact"
)

// ExportOptions says what goes into an exported page. What is left out is
// left out of the drawing only: costs, step numbers and the tape are the
// whole session's either way.
type ExportOptions struct {
	Theme    string // light | dark; anything else follows the reader's system
	Thinking bool
	Agents   bool // the subagents' own transcripts
	Answers  bool // only what was asked and the last words of each answer
}

// ExportPage writes a session as the page `ccx web` shows, in one file
// that needs no server.
func ExportPage(w io.Writer, s *parser.Session, project string, opts ExportOptions) error {
	return exportHTML(w, loc{tr: i18n.For(config.Locale())}, project, s, opts)
}

func exportHTML(w io.Writer, l loc, project string, s *parser.Session, opts ExportOptions) error {
	l.book = nil // a file never names an account
	run := buildRun(s, project)
	run.leaveOut(!opts.Thinking, !opts.Agents)
	sp := l.sessionFrame(project, s)
	l.fillSession(&sp, run, renderer{loc: l, run: run, inline: true, answers: opts.Answers})
	sp.AnswersOnly = opts.Answers
	if counts := redact.Marks(string(sp.Body)); len(counts) > 0 {
		sp.Facts = append(sp.Facts, fact{Value: l.n("fact.redacted", counts.Total()), Tip: counts.String()})
	}
	p := page{loc: l, Title: sp.Title + " - ccx", Class: "reader export", Export: true, Data: sp}
	if opts.Theme == "light" || opts.Theme == "dark" {
		p.Theme = opts.Theme
	}
	return templates.ExecuteTemplate(w, "export.html", p)
}

// leaveOut drops the thinking, or what the subagents did, from the steps.
// A subagent keeps its line: that it ran is part of the session. What the
// harness told the agent goes in any case.
func (r *run) leaveOut(thinking, agents bool) {
	strip := func(steps []*step) {
		for _, st := range steps {
			st.Items = slices.DeleteFunc(st.Items, func(it item) bool {
				return it.Kind == itemThinking && thinking || it.Kind == itemNote && harnessNote(it.Msg)
			})
		}
	}
	for _, a := range r.Agents {
		if agents && len(a.Steps) > 0 {
			a.Steps, a.LeftOut = nil, true
		}
		strip(a.Steps)
	}
	for _, t := range r.Turns {
		t.Preamble = slices.DeleteFunc(t.Preamble, harnessNote)
		strip(t.Steps)
	}
}

// harnessNote is text the client put into the conversation for the agent:
// instructions, reminders, account details. On the reader's own page it is
// folded away; a file is for passing on, and it says things about the
// person that they did not say.
func harnessNote(m *parser.Message) bool {
	return m.Kind == parser.KindMeta || m.Kind == parser.KindSystem
}
