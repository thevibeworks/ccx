package parser

import (
	"bytes"
	"context"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A search needs of a transcript its structure (which turn, which step)
// and the texts that match. Most of a transcript is neither: what the
// tools returned, written twice by Claude Code, and records no page
// shows. A Search is a parse that leaves those out before the JSON is
// decoded. It never cuts what a person or the agent said, thought or
// asked a tool to do, because the structure is read from those.
type Search struct {
	ctx  context.Context
	runs []Folded // each of them is in every output that holds the text
	odd  []string // characters that become a letter of the text when lowered

	keepAll bool // nothing can be ruled out by looking at the bytes
	cutAll  bool // outputs are not searched
}

// CutMark stands where a part of an output was cut. A match in a text
// that has it is a match in what a parser wrote around the output, and
// its surroundings are not all there: read the session again with Whole.
const CutMark = "\ufdd0"

// SearchFor prepares to look for text everywhere. The text is lowercase,
// and is compared with lowercased text.
func SearchFor(ctx context.Context, text string) *Search {
	s := &Search{ctx: ctx, runs: plainRuns(text)}
	s.keepAll = len(s.runs) == 0 || strings.Contains(text, CutMark) || strings.ContainsFunc(text, unicode.IsControl)
	if strings.Contains(text, "k") {
		s.odd = append(s.odd, "\u212a") // the Kelvin sign
	}
	if strings.Contains(text, "i") {
		s.odd = append(s.odd, "\u0130") // I with a dot
	}
	return s
}

// SearchWords prepares to look only at what was said and thought.
func SearchWords(ctx context.Context) *Search { return &Search{ctx: ctx, cutAll: true} }

// Whole is the same search with every output kept.
func (s *Search) Whole() *Search { return &Search{ctx: s.ctx, keepAll: true} }

// IsWhole reports whether this search keeps every output.
func (s *Search) IsWhole() bool { return s.keepAll }

// Err is why the search was called off, if it was.
func (s *Search) Err() error {
	if s == nil {
		return nil
	}
	return s.ctx.Err()
}

// plainRuns splits a text into the pieces that look the same in it and in
// any JSON that holds it, however often it was encoded. Quotes, slashes
// and the characters HTML minds may be escaped; at a space the text can go
// over from one piece of an output to the next; and a letter outside ASCII
// that has an upper case may be written in it.
func plainRuns(text string) []Folded {
	var runs []Folded
	for _, run := range strings.FieldsFunc(text, func(r rune) bool {
		if r < utf8.RuneSelf {
			return r <= ' ' || r == 0x7f || strings.ContainsRune("\"\\/<>&'`+=", r)
		}
		return r == utf8.RuneError || unicode.SimpleFold(r) != r || !unicode.IsPrint(r)
	}) {
		runs = append(runs, Fold(run))
	}
	return runs
}

// mayHold reports whether the text can be in an output, by its JSON.
func (s *Search) mayHold(raw []byte) bool {
	if s.keepAll || s.cutAll {
		return s.keepAll
	}
	missing := false
	for _, run := range s.runs {
		if run.Index(raw) < 0 {
			missing = true
			break
		}
	}
	if !missing || hidesLetters(raw) {
		return true
	}
	for _, c := range s.odd {
		if bytes.Contains(raw, []byte(c)) {
			return true
		}
	}
	return false
}

// hidesLetters reports whether JSON text escapes characters outside ASCII,
// or has terminal colors, which are taken out before anything is compared
// and can stand in the middle of a word.
func hidesLetters(raw []byte) bool {
	for i := 0; ; {
		next := bytes.IndexByte(raw[i:], '\\')
		if next < 0 || i+next+1 >= len(raw) {
			return false
		}
		i += next + 2
		if raw[i-1] != 'u' {
			continue
		}
		if i+4 > len(raw) {
			return true
		}
		code, err := strconv.ParseUint(string(raw[i:i+4]), 16, 16)
		if err != nil || code == 0x1b || code >= utf8.RuneSelf {
			return true
		}
		i += 4
	}
}

// claudeLine is what a search needs of a Claude Code record, nil for a
// record it does not need: the heavy kinds that hold nothing anybody said.
func (s *Search) claudeLine(line []byte) []byte {
	var kind, message, result span
	if !eachField(line, span{0, len(line)}, func(key []byte, value span) {
		switch string(key) {
		case "type":
			kind = value
		case "message":
			message = value
		case "toolUseResult":
			result = value
		}
	}) || kind.empty() {
		return line // the parser decides what this is
	}
	switch string(kind.of(line)) {
	case `"user"`, `"assistant"`:
	case `"api-request-blob"`, `"api-request"`, `"api-request-shape"`, `"file-history-snapshot"`, `"progress"`:
		return nil
	case `"attachment"`:
		// Lists and reminders the client adds, but also what a person
		// typed while the agent was at work.
		if bytes.Contains(line, []byte(`"queued_command"`)) {
			return line
		}
		return nil
	default:
		return line // small, and for the parser to judge: it may learn a new kind
	}

	var cuts []cut
	// The same output again, in the client's own form. Only the one of an
	// agent is read, for the agent's id.
	if !result.empty() && !bytes.Contains(result.of(line), []byte(`"agentId"`)) {
		cuts = append(cuts, cut{result, "null"})
	}
	eachItem(line, field(line, message, "content"), func(block span) {
		var kind, content, source span
		eachField(line, block, func(key []byte, value span) {
			switch string(key) {
			case "type":
				kind = value
			case "content":
				content = value
			case "source":
				source = value
			case "signature":
				cuts = append(cuts, cut{value, `""`})
			}
		})
		switch string(kind.of(line)) {
		case `"image"`:
			cuts = cutStrings(line, source, cuts)
		case `"tool_result"`:
			if !s.mayHold(content.of(line)) {
				cuts = cutStrings(line, content, cuts)
				return
			}
			eachItem(line, content, func(part span) {
				if string(field(line, part, "type").of(line)) == `"image"` {
					cuts = cutStrings(line, field(line, part, "source"), cuts)
				}
			})
		}
	})
	return apply(line, cuts)
}

// CutOutput returns the line without the long strings of the output at a
// path of keys, when the text cannot be in it. except names the outputs
// that are more than text to their parser.
func (s *Search) CutOutput(line []byte, except func(raw []byte) bool, path ...string) []byte {
	at := span{0, len(line)}
	for _, key := range path {
		at = field(line, at, key)
	}
	if at.to-at.from <= longString || s.mayHold(at.of(line)) || except(at.of(line)) {
		return line
	}
	return apply(line, cutStrings(line, at, nil))
}

// CutSealed returns the line without the string at a path of keys, which
// no parser reads: the provider's own ciphertext.
func (s *Search) CutSealed(line []byte, path ...string) []byte {
	at := span{0, len(line)}
	for _, key := range path {
		at = field(line, at, key)
	}
	return apply(line, cutStrings(line, at, nil))
}

const (
	longString = 256 // bytes of JSON; what is shorter stays
	headKept   = 160 // enough for the lines a harness puts above an output
)

// cutStrings adds a cut for every long string in a value.
func cutStrings(b []byte, value span, cuts []cut) []cut {
	if value.empty() {
		return cuts
	}
	switch b[value.from] {
	case '"':
		if value.to-value.from <= longString {
			return cuts
		}
		i := value.from + 1
		for i < value.from+headKept {
			switch {
			case b[i] != '\\':
				i++
			case b[i+1] == 'u':
				i += 6
			default:
				i += 2
			}
		}
		for !utf8.RuneStart(b[i]) {
			i++
		}
		cuts = append(cuts, cut{span{i, value.to - 1}, CutMark})
	case '[':
		eachItem(b, value, func(item span) { cuts = cutStrings(b, item, cuts) })
	case '{':
		eachField(b, value, func(_ []byte, v span) { cuts = cutStrings(b, v, cuts) })
	}
	return cuts
}

type cut struct {
	span
	with string
}

func apply(line []byte, cuts []cut) []byte {
	if len(cuts) == 0 {
		return line
	}
	sort.Slice(cuts, func(i, j int) bool { return cuts[i].from < cuts[j].from })
	out := make([]byte, 0, len(line)/2)
	done := 0
	for _, c := range cuts {
		out = append(append(out, line[done:c.from]...), c.with...)
		done = c.to
	}
	return append(out, line[done:]...)
}

// --- JSON without decoding it ---

// span is a value's place in a line; empty when there is none.
type span struct{ from, to int }

func (s span) empty() bool           { return s.to <= s.from }
func (s span) of(line []byte) []byte { return line[s.from:s.to] }

// Field is the JSON of the value at a path of keys, nil when there is none.
func Field(line []byte, path ...string) []byte {
	at := span{0, len(line)}
	for _, key := range path {
		at = field(line, at, key)
	}
	return at.of(line)
}

func field(b []byte, object span, name string) (found span) {
	eachField(b, object, func(key []byte, value span) {
		if string(key) == name {
			found = value
		}
	})
	return found
}

// eachField calls f with the fields of the object at the start of a span,
// and reports whether the object is one and is whole.
func eachField(b []byte, object span, f func(key []byte, value span)) bool {
	i := skipSpace(b, object.from)
	if object.empty() || i >= object.to || b[i] != '{' {
		return false
	}
	for i = skipSpace(b, i+1); i < object.to && b[i] == '"'; i = skipSpace(b, i+1) {
		key := i + 1
		if i = skipString(b, i); i < 0 {
			return false
		}
		name := b[key : i-1]
		if i = skipSpace(b, i); i >= object.to || b[i] != ':' {
			return false
		}
		from := skipSpace(b, i+1)
		if i = skipValue(b, from); i < 0 {
			return false
		}
		f(name, span{from, i})
		if i = skipSpace(b, i); i >= object.to || b[i] != ',' {
			break
		}
	}
	return i < object.to && b[i] == '}'
}

// eachItem is eachField for an array.
func eachItem(b []byte, array span, f func(value span)) {
	if array.empty() || b[array.from] != '[' {
		return
	}
	for i := skipSpace(b, array.from+1); i < array.to && b[i] != ']'; i = skipSpace(b, i+1) {
		from := i
		if i = skipValue(b, from); i < 0 {
			return
		}
		f(span{from, i})
		if i = skipSpace(b, i); i >= array.to || b[i] != ',' {
			return
		}
	}
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n') {
		i++
	}
	return i
}

// skipString returns where the string that opens at i ends, -1 when it
// does not.
func skipString(b []byte, i int) int {
	open := i
	for {
		next := bytes.IndexByte(b[i+1:], '"')
		if next < 0 {
			return -1
		}
		i += 1 + next
		slashes := i
		for slashes > open+1 && b[slashes-1] == '\\' {
			slashes--
		}
		if (i-slashes)%2 == 0 {
			return i + 1
		}
	}
}

func skipValue(b []byte, i int) int {
	depth := 0
	for i < len(b) {
		switch b[i] {
		case '"':
			if i = skipString(b, i); i < 0 {
				return -1
			}
			if depth == 0 {
				return i
			}
			continue
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				return i // the end of a number, true, false or null
			}
			if depth--; depth == 0 {
				return i + 1
			}
		case ',', ' ', '\t', '\r', '\n':
			if depth == 0 {
				return i
			}
		}
		i++
	}
	if depth > 0 {
		return -1
	}
	return i
}
