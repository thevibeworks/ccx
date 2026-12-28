package redact

import "github.com/thevibeworks/ccx/internal/parser"

// Parts of a session that not every caller shows, and that are most of
// its bytes.
type Parts struct {
	Results bool // what tools returned
	Raw     bool // the transcript lines themselves
}

// Session returns a copy of s without the credentials in its title, its
// prompts, the agent's words and thinking and the calls it made, and in
// the parts asked for. The accounts go in any case, also with redaction off:
// they are no part of what was said. s, which a cache may own, stays as it is.
func (r Redactor) Session(s *parser.Session, with Parts) *parser.Session {
	if s == nil {
		return s
	}
	if r.Off {
		if s.Accounts != nil {
			c := *s
			c.Accounts = nil
			return &c
		}
		return s
	}
	out := *s
	out.Title, out.Summary = r.Text(s.Title), r.Text(s.Summary)
	out.RootMessages = r.messages(s.RootMessages, with)
	out.Accounts = nil // whose account it ran on is nobody's business but theirs
	return &out
}

func (r Redactor) messages(list []*parser.Message, with Parts) []*parser.Message {
	if len(list) == 0 {
		return list
	}
	out := make([]*parser.Message, len(list))
	copies := make([]parser.Message, len(list))
	for i, m := range list {
		if m == nil {
			continue
		}
		c := &copies[i]
		*c = *m
		c.CommandName, c.CommandArgs = r.Text(m.CommandName), r.Text(m.CommandArgs)
		c.Content = make([]parser.ContentBlock, len(m.Content))
		for j, b := range m.Content {
			b.Text = r.Text(b.Text)
			b.ToolInput = r.Value(b.ToolInput)
			if with.Results {
				b.ToolResult = r.Value(b.ToolResult)
			}
			c.Content[j] = b
		}
		if m.Script != nil { // the calls it made, once more, as it wrote them
			script := *m.Script
			script.Source = r.Text(script.Source)
			if with.Results {
				script.Output = r.Text(script.Output)
			}
			c.Script = &script
		}
		if with.Raw {
			c.RawJSON = r.Text(m.RawJSON)
		}
		c.Children = r.messages(m.Children, with)
		out[i] = c
	}
	return out
}
