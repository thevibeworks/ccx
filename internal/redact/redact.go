// Package redact finds credentials in transcript text and replaces them
// with "[redacted:<kind>]". People paste keys into prompts and agents run
// commands that carry them; what ccx derives from a transcript is meant to
// be piped, saved and shared, and must not pass them on.
//
// It has to leave ordinary text alone: hashes, UUIDs, message and tool
// ids, the word "token" in a sentence. So a match needs either a shape
// only one issuer uses (ghp_..., AKIA...), or a name that says what the
// value is (API_KEY=...) together with a value that is not a word, a
// path, a variable or a placeholder.
//
// Text is read once by a small automaton that knows a handful of
// literals. Only where one of them ends does a rule look around.
//
// Redact before shortening: half a key matches no rule and is still half
// a key.
package redact

import (
	"fmt"
	"io"
	"maps"
	"sort"
	"strings"
	"sync"
)

// Counts says how many values of each kind were replaced.
type Counts map[string]int

func (c Counts) Total() int {
	n := 0
	for _, v := range c {
		n += v
	}
	return n
}

// String lists the kinds, most frequent first: "github-token 2, password 1".
func (c Counts) String() string {
	kinds := make([]string, 0, len(c))
	for k := range c {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool {
		if c[kinds[i]] != c[kinds[j]] {
			return c[kinds[i]] > c[kinds[j]]
		}
		return kinds[i] < kinds[j]
	})
	for i, k := range kinds {
		kinds[i] = fmt.Sprintf("%s %d", k, c[k])
	}
	return strings.Join(kinds, ", ")
}

// Text returns s with every credential replaced. When there is none, it
// is s itself.
func Text(s string) string { return Redactor{}.Text(s) }

// Redactor replaces credentials, unless it is Off: callers have one path
// for both settings of --no-redact, and the zero value is the safe one.
type Redactor struct{ Off bool }

func (r Redactor) Text(s string) string {
	if r.Off {
		return s
	}
	return r.window(s, 0, len(s), "", "")
}

// Window is Text(s) limited to s[from:to], for a quote around a match. A
// credential that the edge of the window cuts is replaced whole. before
// and after are put at an edge where text was left out.
func (r Redactor) Window(s string, from, to int, before, after string) string {
	if from <= 0 {
		from, before = 0, ""
	}
	if to >= len(s) {
		to, after = len(s), ""
	}
	if r.Off {
		return before + s[from:to] + after
	}
	return r.window(s, from, to, before, after)
}

func (Redactor) window(s string, from, to int, before, after string) string {
	var b strings.Builder
	at := from
	scan(s, to, func(start, end int, kind string) {
		if end <= at || start >= to {
			return
		}
		if start > at {
			b.WriteString(s[at:start])
		}
		b.WriteString(mark + kind + "]")
		at = end
	})
	if at < to {
		if b.Len() == 0 {
			return before + s[at:to] + after
		}
		b.WriteString(s[at:to])
	}
	return before + b.String() + after
}

// Value redacts the strings inside a decoded JSON value: a tool's input
// or its result. A value under a name that says it is a credential is
// judged with that name, which no longer stands beside it in the text.
// Nothing is changed in place; a value without credentials is returned as
// it came.
func (r Redactor) Value(v any) any {
	if r.Off {
		return v
	}
	out, _ := r.value(v)
	return out
}

func (r Redactor) value(v any) (out any, changed bool) {
	switch t := v.(type) {
	case string:
		now := r.Text(t)
		return now, now != t
	case []any:
		var list []any
		for i, item := range t {
			if now, changed := r.value(item); changed {
				if list == nil {
					list = append(list, t...)
				}
				list[i] = now
			}
		}
		if list != nil {
			return list, true
		}
	case map[string]any:
		var object map[string]any
		for k, item := range t {
			now, changed := r.value(item)
			if text, ok := item.(string); ok && !changed {
				if kind := named(k, text); kind != "" {
					now, changed = mark+kind+"]", true
				}
			}
			if changed {
				if object == nil {
					object = maps.Clone(t)
				}
				object[k] = now
			}
		}
		if object != nil {
			return object, true
		}
	}
	return v, false
}

// Marks counts the replacements that stand in a finished document.
func Marks(doc string) Counts {
	c := Counts{}
	c.Add(doc)
	return c
}

const mark = "[redacted:"

// Add counts the marks in one more text.
func (c Counts) Add(text string) {
	for {
		i := strings.Index(text, mark)
		if i < 0 {
			return
		}
		text = text[i+len(mark):]
		if end := strings.IndexByte(text[:min(len(text), 24)], ']'); end > 0 && kinds[text[:end]] {
			c[text[:end]]++
		}
	}
}

// Meter passes output on and counts the marks in it, for commands that
// write as they go.
type Meter struct {
	W      io.Writer
	Counts Counts
	rest   string // the end of the last write, where a mark may have begun
}

func NewMeter(w io.Writer) *Meter { return &Meter{W: w, Counts: Counts{}} }

func (m *Meter) Write(p []byte) (int, error) {
	text := m.rest + string(p)
	m.rest = ""
	if i := strings.LastIndex(text, "["); i >= 0 && len(text)-i < 32 && strings.IndexByte(text[i:], ']') < 0 {
		text, m.rest = text[:i], text[i:]
	}
	m.Counts.Add(text)
	return m.W.Write(p)
}

// --- The automaton ---

// literals are what the rules start from, in lower case; matching ignores
// ASCII case, and rules that need the case check it. The ones without a
// rule are the ends of names, and names the kind of what they are given.
var literals = []struct {
	text, kind string
	rule       func(s string, start, end int) (from, to int, kind string)
}{
	{text: "token", kind: "token"},
	{text: "secret", kind: "secret"},
	{text: "password", kind: "password"},
	{text: "passwd", kind: "password"},
	{text: "passphrase", kind: "password"},
	{text: "api_key", kind: "api-key"}, {text: "api-key", kind: "api-key"}, {text: "apikey", kind: "api-key"},
	{text: "access_key", kind: "api-key"}, {text: "access-key", kind: "api-key"}, {text: "accesskey", kind: "api-key"},
	{text: "auth_key", kind: "api-key"}, {text: "auth-key", kind: "api-key"}, {text: "authkey", kind: "api-key"},
	{text: "secret_key", kind: "secret"}, {text: "secret-key", kind: "secret"}, {text: "secretkey", kind: "secret"},
	{text: "private_key", kind: "secret"}, {text: "private-key", kind: "secret"}, {text: "privatekey", kind: "secret"},
	{text: "authorization", rule: authorization},
	{text: "bearer ", rule: bearer},
	{text: "-----begin ", rule: privateKey},
	{text: "://", rule: userinfo},
	{text: "sk-", rule: skKey},
	{text: "ghp_", rule: issued("ghp_", "github-token", alnum, 30, 255)},
	{text: "gho_", rule: issued("gho_", "github-token", alnum, 30, 255)},
	{text: "ghs_", rule: issued("ghs_", "github-token", alnum, 30, 255)},
	{text: "ghu_", rule: issued("ghu_", "github-token", alnum, 30, 255)},
	{text: "github_pat_", rule: issued("github_pat_", "github-token", alnumUnder, 40, 255)},
	{text: "npm_", rule: issued("npm_", "npm-token", alnum, 36, 36)},
	{text: "akia", rule: issued("AKIA", "aws-key", upperDigit, 16, 16)},
	{text: "asia", rule: issued("ASIA", "aws-key", upperDigit, 16, 16)},
	{text: "xox", rule: slack},
	{text: "aiza", rule: issued("AIza", "google-key", base64URL, 35, 35)},
	{text: "eyj", rule: jwt},
}

var kinds = map[string]bool{
	"token": true, "secret": true, "password": true, "api-key": true, "authorization": true, "private-key": true,
	"url-password": true, "anthropic-key": true, "openai-key": true, "github-token": true, "npm-token": true,
	"aws-key": true, "slack-token": true, "google-key": true, "jwt": true,
}

// automaton is Aho-Corasick over the literals as a dense table: one load
// and one comparison per byte of text.
type automaton struct {
	next  [256][256]uint8
	final uint8   // states from here on end a literal
	hits  [][]int // those literals, longest first; hits[0] is for final
}

var machine = sync.OnceValue(func() *automaton {
	m := &automaton{}
	fail := make([]uint8, 1, 256)
	ends := [][]int{nil} // the literals that end in each state
	for id, l := range literals {
		at := uint8(0)
		for i := 0; i < len(l.text); i++ {
			c := l.text[i]
			if m.next[at][c] == 0 {
				if len(fail) == 256 {
					panic("redact: more literals than the table holds")
				}
				m.next[at][c] = uint8(len(fail))
				fail = append(fail, 0)
				ends = append(ends, nil)
			}
			at = m.next[at][c]
		}
		ends[at] = append(ends[at], id)
	}
	// Breadth first, so that a state's fallback is complete before it is.
	queue := []uint8{0}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for c := 0; c < 256; c++ {
			to := m.next[at][c]
			switch {
			case to != 0:
				if at != 0 {
					fail[to] = m.next[fail[at]][c]
				}
				ends[to] = append(ends[to], ends[fail[to]]...)
				queue = append(queue, to)
			case at != 0:
				m.next[at][c] = m.next[fail[at]][c]
			}
		}
	}
	// Number the states that end a literal last.
	order := make([]uint8, len(fail))
	n := 0
	for _, ending := range []bool{false, true} {
		m.final = uint8(n)
		for at := range fail {
			if (len(ends[at]) > 0) == ending {
				order[at] = uint8(n)
				n++
				if ending {
					m.hits = append(m.hits, ends[at])
				}
			}
		}
	}
	old := m.next
	for at := range fail {
		row := &m.next[order[at]]
		for c := range row {
			row[c] = order[old[at][c]]
		}
		copy(row['A':'Z'+1], row['a':'z'+1])
	}
	return m
})

// scan calls found for each credential in s, in order, without overlaps.
// It stops at limit, but a credential that begins before it is found
// whole: the rules see all of s.
func scan(s string, limit int, found func(start, end int, kind string)) {
	if len(s) < 8 {
		return
	}
	m := machine()
	state := uint8(0)
	done := 0
	for i := 0; i < limit; i++ {
		state = m.next[state][s[i]]
		if state < m.final {
			continue
		}
		for _, id := range m.hits[state-m.final] {
			l := &literals[id]
			var from, to int
			var kind string
			if l.rule != nil {
				from, to, kind = l.rule(s, i+1-len(l.text), i+1)
			} else {
				from, to, kind = assigned(l.kind, s, i+1-len(l.text), i+1)
			}
			if kind == "" || from < done {
				continue
			}
			found(from, to, kind)
			// Go on after the value: what is inside it is gone.
			done, i, state = to, to-1, 0
			break
		}
	}
}
