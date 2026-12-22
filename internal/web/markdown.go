package web

import (
	"html"
	"regexp"
	"strings"
)

// renderMarkdown turns the markdown agents write into HTML. Text is
// escaped first and marked up after, so no input can produce a tag; what
// the subset does not know stays literal.
//
// A line break inside a paragraph is kept: in a conversation somebody
// meant it.
func renderMarkdown(text string) string { return markdown(text, "<br>") }

// renderDocument is for files, where a line break is where the editor
// wrapped the paragraph.
func renderDocument(text string) string { return markdown(text, " ") }

func markdown(text, lineBreak string) string {
	m := mdWriter{lines: strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), br: lineBreak}
	m.blocks(0)
	return m.b.String()
}

type mdWriter struct {
	b     strings.Builder
	lines []string
	i     int
	br    string
}

var (
	mdOrdered  = regexp.MustCompile(`^(\d{1,4})[.)]\s+(.*)$`)
	mdRule     = regexp.MustCompile(`^\s{0,3}(?:-\s*){3,}$|^\s{0,3}(?:\*\s*){3,}$|^\s{0,3}(?:_\s*){3,}$`)
	mdTableSep = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$`)
)

func indentOf(s string) int {
	n := 0
	for _, c := range s {
		switch c {
		case ' ':
			n++
		case '\t':
			n += 4
		default:
			return n
		}
	}
	return n
}

// listItem reports a list marker and the text after it.
func listItem(line string) (ordered bool, number, text string, ok bool) {
	t := strings.TrimLeft(line, " \t")
	if len(t) > 1 && (t[0] == '-' || t[0] == '*' || t[0] == '+') && (t[1] == ' ' || t[1] == '\t') {
		return false, "", strings.TrimSpace(t[2:]), true
	}
	if g := mdOrdered.FindStringSubmatch(t); g != nil {
		return true, g[1], g[2], true
	}
	return false, "", "", false
}

func fenceOf(line string) (string, string, bool) {
	t := strings.TrimLeft(line, " \t")
	for _, f := range []string{"```", "~~~"} {
		if strings.HasPrefix(t, f) {
			run := t[:len(t)-len(strings.TrimLeft(t, f[:1]))]
			return run, strings.TrimSpace(t[len(run):]), true
		}
	}
	return "", "", false
}

// blocks renders lines until the end, or until a line indented less than
// min (the end of the list item being rendered).
func (m *mdWriter) blocks(min int) {
	var para []string
	flush := func() {
		if len(para) > 0 {
			m.b.WriteString("<p>")
			for i, line := range para {
				if i > 0 {
					m.b.WriteString(m.br)
				}
				m.b.WriteString(inlineMarkdown(line))
			}
			m.b.WriteString("</p>")
			para = nil
		}
	}
	for m.i < len(m.lines) {
		line := m.lines[m.i]
		if strings.TrimSpace(line) == "" {
			flush()
			m.i++
			continue
		}
		if min > 0 && indentOf(line) < min {
			break
		}
		if fence, lang, ok := fenceOf(line); ok {
			flush()
			m.code(fence, lang, indentOf(line))
			continue
		}
		trimmed := strings.TrimSpace(line)
		if level, heading, ok := parseATXHeading(trimmed); ok {
			flush()
			tag := string(rune('0' + level))
			m.b.WriteString(`<div class="md-h md-h` + tag + `" role="heading" aria-level="` + tag + `">` + inlineMarkdown(heading) + `</div>`)
			m.i++
			continue
		}
		if mdRule.MatchString(line) {
			flush()
			m.b.WriteString("<hr>")
			m.i++
			continue
		}
		if strings.Contains(line, "|") && m.i+1 < len(m.lines) && mdTableSep.MatchString(m.lines[m.i+1]) {
			flush()
			m.table()
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			flush()
			m.quote()
			continue
		}
		if _, _, _, ok := listItem(line); ok {
			flush()
			m.list()
			continue
		}
		para = append(para, trimmed)
		m.i++
	}
	flush()
}

func (m *mdWriter) code(fence, lang string, indent int) {
	m.i++
	var body []string
	for m.i < len(m.lines) {
		line := m.lines[m.i]
		m.i++
		if t := strings.TrimSpace(line); strings.HasPrefix(t, fence) && strings.Trim(t, fence[:1]) == "" {
			break
		}
		for n := 0; n < indent && len(line) > 0 && line[0] == ' '; n++ {
			line = line[1:]
		}
		body = append(body, line)
	}
	m.b.WriteString(`<pre class="code"`)
	if lang != "" {
		m.b.WriteString(` data-lang="` + html.EscapeString(clip(lang, 24)) + `"`)
	}
	text := strings.Join(body, "\n")
	if lang == "diff" || lang == "patch" {
		m.b.WriteString("><code>" + patchLines(text) + "</code></pre>")
		return
	}
	m.b.WriteString("><code>" + html.EscapeString(text) + "</code></pre>")
}

func (m *mdWriter) quote() {
	var body []string
	for m.i < len(m.lines) {
		t := strings.TrimSpace(m.lines[m.i])
		if !strings.HasPrefix(t, ">") {
			break
		}
		body = append(body, strings.TrimPrefix(strings.TrimPrefix(t, ">"), " "))
		m.i++
	}
	m.b.WriteString("<blockquote>" + markdown(strings.Join(body, "\n"), m.br) + "</blockquote>")
}

func (m *mdWriter) list() {
	base := indentOf(m.lines[m.i])
	ordered, number, _, _ := listItem(m.lines[m.i])
	if ordered {
		m.b.WriteString(`<ol start="` + number + `">`)
	} else {
		m.b.WriteString("<ul>")
	}
	for m.i < len(m.lines) {
		line := m.lines[m.i]
		if strings.TrimSpace(line) == "" {
			// A blank line ends the list unless the next line continues it.
			if m.i+1 >= len(m.lines) {
				break
			}
			next := m.lines[m.i+1]
			o, _, _, ok := listItem(next)
			if !(ok && o == ordered && indentOf(next) == base) && indentOf(next) <= base {
				break
			}
			m.i++
			continue
		}
		o, _, text, ok := listItem(line)
		if !ok || indentOf(line) != base || o != ordered {
			break
		}
		m.i++
		m.b.WriteString("<li>")
		if strings.HasPrefix(text, "[ ] ") || strings.HasPrefix(text, "[x] ") || strings.HasPrefix(text, "[X] ") {
			mark := "todo"
			if text[1] != ' ' {
				mark = "done"
			}
			m.b.WriteString(`<span class="box ` + mark + `"></span>`)
			text = text[4:]
		}
		m.b.WriteString(inlineMarkdown(text))
		for m.i < len(m.lines) && m.continues(m.lines[m.i], base) {
			m.b.WriteString(m.br + inlineMarkdown(strings.TrimSpace(m.lines[m.i])))
			m.i++
		}
		m.blocks(base + 1)
		m.b.WriteString("</li>")
	}
	if ordered {
		m.b.WriteString("</ol>")
	} else {
		m.b.WriteString("</ul>")
	}
}

// continues reports whether a line is more of the list item's own text.
func (m *mdWriter) continues(line string, base int) bool {
	t := strings.TrimSpace(line)
	if t == "" || indentOf(line) <= base || t[0] == '>' || t[0] == '#' || t[0] == '|' {
		return false
	}
	_, _, _, item := listItem(line)
	_, _, fence := fenceOf(line)
	return !item && !fence
}

func (m *mdWriter) table() {
	head := parseTableRow(m.lines[m.i])
	m.i += 2
	m.b.WriteString(`<div class="table"><table><thead><tr>`)
	for _, c := range head {
		m.b.WriteString("<th>" + inlineMarkdown(strings.TrimSpace(c)) + "</th>")
	}
	m.b.WriteString("</tr></thead><tbody>")
	for m.i < len(m.lines) && strings.Contains(m.lines[m.i], "|") && strings.TrimSpace(m.lines[m.i]) != "" {
		m.b.WriteString("<tr>")
		for _, c := range parseTableRow(m.lines[m.i]) {
			m.b.WriteString("<td>" + inlineMarkdown(strings.TrimSpace(c)) + "</td>")
		}
		m.b.WriteString("</tr>")
		m.i++
	}
	m.b.WriteString("</tbody></table></div>")
}

// parseTableRow splits a row on "|", keeping escaped pipes and pipes
// inside code spans in their cell.
func parseTableRow(row string) []string {
	row = strings.TrimSpace(row)
	row = strings.TrimPrefix(row, "|")
	if strings.HasSuffix(row, "|") && !strings.HasSuffix(row, `\|`) {
		row = row[:len(row)-1]
	}
	var cells []string
	var cell strings.Builder
	inCode := false
	for i := 0; i < len(row); i++ {
		switch {
		case row[i] == '\\' && i+1 < len(row) && row[i+1] == '|':
			cell.WriteByte('|')
			i++
		case row[i] == '`':
			inCode = !inCode
			cell.WriteByte('`')
		case row[i] == '|' && !inCode:
			cells = append(cells, cell.String())
			cell.Reset()
		default:
			cell.WriteByte(row[i])
		}
	}
	return append(cells, cell.String())
}

// parseATXHeading recognizes "# title" through "###### title".
func parseATXHeading(line string) (int, string, bool) {
	i := 0
	for i < 6 && i < len(line) && line[i] == '#' {
		i++
	}
	if i == 0 || i >= len(line) || (line[i] != ' ' && line[i] != '\t') {
		return 0, "", false
	}
	text := strings.TrimSpace(line[i+1:])
	text = strings.TrimRight(text, " #")
	if text == "" {
		return 0, "", false
	}
	return i, text, true
}

var (
	mdLink   = regexp.MustCompile(`\[([^\[\]]+)\]\(([^()\s]+(?:\([^()\s]*\)[^()\s]*)*)\)`)
	mdURL    = regexp.MustCompile(`https?://[^\s<>"'` + "`" + `]+`)
	mdBold   = regexp.MustCompile(`\*\*([^*\s](?:[^*]*[^*\s])?)\*\*|__([^_\s](?:[^_]*[^_\s])?)__`)
	mdItalic = regexp.MustCompile(`(^|[^\w*])\*([^*\s](?:[^*]*[^*\s])?)\*($|[^\w*])`)
	mdStrike = regexp.MustCompile(`~~([^~\s](?:[^~]*[^~\s])?)~~`)
	mdHold   = regexp.MustCompile("\x00(\\d+)\x00")
)

// inlineMarkdown handles code spans, links, bold, italic and strike in
// one line. Finished pieces are parked behind placeholders so a later
// rule cannot reach inside them.
func inlineMarkdown(s string) string {
	s = strings.ReplaceAll(s, "\x00", "")
	var held []string
	hold := func(h string) string {
		held = append(held, h)
		return "\x00" + itoa(len(held)-1) + "\x00"
	}

	var b strings.Builder
	for {
		open := strings.IndexByte(s, '`')
		if open < 0 {
			break
		}
		run := len(s[open:]) - len(strings.TrimLeft(s[open:], "`"))
		tick := s[open : open+run]
		end := strings.Index(s[open+run:], tick)
		if end < 0 {
			break
		}
		b.WriteString(s[:open])
		b.WriteString(hold("<code>" + html.EscapeString(strings.TrimSpace(s[open+run:open+run+end])) + "</code>"))
		s = s[open+run+end+run:]
	}
	b.WriteString(s)
	s = b.String()

	anchor := func(url, label string) string {
		return `<a href="` + html.EscapeString(url) + `" target="_blank" rel="noopener noreferrer">` + label + `</a>`
	}
	s = mdLink.ReplaceAllStringFunc(s, func(match string) string {
		g := mdLink.FindStringSubmatch(match)
		if isSafeURL(g[2]) {
			return hold(anchor(g[2], html.EscapeString(g[1])))
		}
		// A link to a file is a name worth showing, not a place to go.
		return g[1]
	})
	s = mdURL.ReplaceAllStringFunc(s, func(u string) string {
		tail := ""
		for len(u) > 0 && strings.ContainsRune(".,;:!?)]*", rune(u[len(u)-1])) {
			if u[len(u)-1] == ')' && strings.Count(u, "(") >= strings.Count(u, ")") {
				break
			}
			tail = u[len(u)-1:] + tail
			u = u[:len(u)-1]
		}
		if strings.Contains(u, "\x00") {
			return u + tail
		}
		return hold(anchor(u, html.EscapeString(u))) + tail
	})

	s = html.EscapeString(s)
	s = mdBold.ReplaceAllString(s, "<strong>$1$2</strong>")
	s = mdItalic.ReplaceAllString(s, "$1<em>$2</em>$3")
	s = mdStrike.ReplaceAllString(s, "<del>$1</del>")
	for range 2 { // a link label can hold a code span
		s = mdHold.ReplaceAllStringFunc(s, func(match string) string {
			return held[atoi(match[1:len(match)-1])]
		})
	}
	return s
}
