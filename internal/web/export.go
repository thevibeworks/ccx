package web

import (
	"io"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/i18n"
	"github.com/thevibeworks/ccx/internal/parser"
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
	run := buildRun(s, project)
	run.leaveOut(!opts.Thinking, !opts.Agents)
	sp := l.sessionFrame(project, s)
	sp.Live = false
	l.fillSession(&sp, run, renderer{loc: l, run: run, inline: true, answers: opts.Answers})
	sp.AnswersOnly = opts.Answers
	p := page{loc: l, Title: sp.Title + " - ccx", Class: "reader export", Export: true, Data: sp}
	if opts.Theme == "light" || opts.Theme == "dark" {
		p.Theme = opts.Theme
	}
	return templates.ExecuteTemplate(w, "export.html", p)
}

// leaveOut drops the thinking, or what the subagents did, from the steps.
// A subagent keeps its line: that it ran is part of the session.
func (r *run) leaveOut(thinking, agents bool) {
	strip := func(steps []*step) {
		for _, st := range steps {
			kept := st.Items[:0:0]
			for _, it := range st.Items {
				if it.Kind != itemThinking {
					kept = append(kept, it)
				}
			}
			st.Items = kept
		}
	}
	for _, a := range r.Agents {
		if agents && len(a.Steps) > 0 {
			a.Steps, a.LeftOut = nil, true
		} else if thinking {
			strip(a.Steps)
		}
	}
	if thinking {
		for _, t := range r.Turns {
			strip(t.Steps)
		}
	}
}
