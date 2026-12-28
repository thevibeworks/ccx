package web

import (
	"sort"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

// A tip answers one question in one look, so it is a name with the figure it
// is about, a few rows, and no sentences. The text is a small language that
// app.js draws, the one cctrace uses:
//
//	Cost<TAB>$2.33             the name, and the figure
//	subagents: $1.20<TAB>52%   a row: label, figure, second figure
//	---                        a rule
//	> Shift adds it            what the pointer or a key does
//
// Any other line is text. What needs more than six rows has a place on the
// page; without the script it is still a readable title.

type row struct{ label, value, more string }

func tip(name, figure string, rows ...row) string {
	var b strings.Builder
	b.WriteString(oneLine(name))
	if figure != "" {
		b.WriteString("\t" + figure)
	}
	for _, r := range rows {
		if r.value == "" {
			continue
		}
		b.WriteString("\n" + r.label + ": " + r.value)
		if r.more != "" {
			b.WriteString("\t" + r.more)
		}
	}
	return b.String()
}

func hint(text string) string { return "\n---\n> " + text }

// costTip says what a cost is made of and whose prices it uses.
func (l loc) costTip(text string, stats parser.SessionStats, model string) string {
	all := stats.AllIn()
	rows := []row{}
	if a := stats.Agents.CostUSD; a > 0 {
		rows = append(rows, row{l.T("tip.itself"), formatCost(stats.CostUSD), ""}, row{l.T("tip.agents"), formatCost(a), ""})
	}
	rows = append(rows,
		row{l.T("details.output"), tokenText(all.OutputTokens), ""},
		row{l.T("details.input"), tokenText(all.InputTokens), ""},
		row{l.T("details.cache_read"), tokenText(all.CacheReadTokens), ""},
		row{l.T("details.cache_write"), tokenText(all.CacheCreateTokens), ""})
	if all.UnpricedTokens > 0 {
		rows = append(rows, row{l.T("tip.no_price"), formatTokens(all.UnpricedTokens), ""})
	}
	out := tip(l.T("col.cost"), text, rows...)
	if day := parser.PriceDay(model); day != "" && all.CostUSD > 0 {
		out += hint(l.T("tip.list_price", day))
	}
	return out
}

// standing is a session's state in a word and since when, for the header and
// the list. Words are empty when nothing goes on.
type standing struct {
	Word   string
	Since  int64 // unix seconds; 0 when there is nothing to count from
	Asking bool
	Tip    string
}

func (l loc) standing(s *parser.Session, now time.Time) (st standing) {
	switch {
	case s.Asking(now):
		st = standing{Word: l.T("live.asks_you"), Asking: true}
	case s.AtWork(now) && s.State == parser.StateWorking && s.Doing != "":
		st = standing{Word: toolLabel(s.Doing)}
	case s.AtWork(now):
		st = standing{Word: l.T("live.working")}
	default:
		return st
	}
	from := s.DoingSince
	if from.IsZero() {
		from = s.EndTime
	}
	st.Since = from.Unix()
	name := l.T("live.at_work")
	if st.Asking {
		name = l.T("live.asks_you")
	}
	st.Tip = tip(name, "", row{l.T("tip.call"), toolLabelOr(s.Doing), clock(s.DoingSince)}, row{l.T("tip.last_write"), clockSeconds(s.EndTime), ""})
	return st
}

func toolLabelOr(tool string) string {
	if tool == "" {
		return ""
	}
	return toolLabel(tool)
}

func clockSeconds(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("15:04:05")
}

// promptCache is how long the prompt of the last request stays in the cache,
// and what the next one costs before and after that.
type promptCache struct {
	Until  int64 // unix seconds; 0 when there is nothing to count down
	Tokens int   // the prompt the next request starts with
	Tip    string
}

// cacheOf reads it from the last request of the main thread. Claude Code
// records which lifetime it asked for; for the others there is no figure to
// go by, and none is made up.
func (l loc) cacheOf(s *parser.Session, now time.Time) (c promptCache) {
	var asked, sent time.Time // the last thing the model was given, and so when the request left
	var used *parser.MessageUsage
	var ttl time.Duration
	model := ""
	messages := parser.FlattenSessionMessages(s)
	sort.SliceStable(messages, func(i, j int) bool { return messages[i].Timestamp.Before(messages[j].Timestamp) }) // a rewound branch comes last in the tree
	for _, m := range messages {
		if m.IsSidechain {
			continue
		}
		if m.Kind != parser.KindAssistant {
			asked = m.Timestamp
			continue
		}
		u := m.Usage
		if u == nil || u.Total() == 0 {
			continue
		}
		used, model, sent = u, m.Model, asked
		if fresh := u.CacheCreateTokens; fresh > 0 {
			ttl = 5 * time.Minute
			if u.CacheCreate1hTokens >= fresh {
				ttl = time.Hour
			}
		}
	}
	if used == nil {
		return c
	}
	// What the model said is part of the next prompt.
	c.Tokens = used.Total()
	if s.Provider != "claude-code" || ttl == 0 || sent.IsZero() || used.CacheReadTokens+used.CacheCreateTokens == 0 {
		return c
	}
	until := sent.Add(ttl)
	if !until.After(now) {
		return c
	}
	c.Until = until.Unix()
	rows := []row{{l.T("tip.prompt"), formatTokens(c.Tokens), ""}}
	if warm, cold, ok := parser.PromptCost(model, used.Speed, c.Tokens, ttl); ok {
		rows = append(rows, row{l.T("tip.ask_now"), formatCost(warm), ""}, row{l.T("tip.ask_later"), formatCost(cold), ""})
	}
	rows = append(rows, row{l.T("tip.until"), clock(until), ""})
	c.Tip = tip(l.T("tip.prompt_cache"), "", rows...)
	return c
}
