package cmd

import (
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/trace"
)

// pipedWidth is the line length when nobody's screen sets one. What reads
// a pipe is a file, a filter or an agent, and none of them folds lines.
const pipedWidth = 160

// screen is what the terminal can show. The language is the web UI's
// (docs/design/house.md): orange is the human, everything else is ink.
type screen struct {
	width int
	color bool
	cells bool // block characters, for the shape of a session
}

func stdoutScreen() screen {
	fd := int(os.Stdout.Fd())
	if !term.IsTerminal(fd) {
		return screen{width: pipedWidth}
	}
	width, _, err := term.GetSize(fd)
	if err != nil || width < 40 {
		width = 80
	}
	dumb := os.Getenv("TERM") == "dumb"
	return screen{width: width, color: !dumb && os.Getenv("NO_COLOR") == "", cells: !dumb && utf8Locale()}
}

func utf8Locale() bool {
	for _, name := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := strings.ToLower(os.Getenv(name)); v != "" {
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return true // unset in most containers, whose terminals are UTF-8
}

func (s screen) paint(code, text string) string {
	if !s.color || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func (s screen) strong(text string) string { return s.paint("1", text) }
func (s screen) bad(text string) string    { return s.paint("31", text) }
func (s screen) quiet(text string) string  { return s.paint("2", text) }

// you is the one color of the house, for what the human did.
func (s screen) you(text string) string {
	if v := os.Getenv("COLORTERM"); v == "truecolor" || v == "24bit" {
		return s.paint("38;2;239;133;46", text)
	}
	return s.paint("38;5;208", text)
}

// mark is the wordmark of a page's bar.
func (s screen) mark() string {
	if !s.cells {
		return s.strong("ccx")
	}
	return s.strong("ccx") + s.you("▮")
}

// shape draws a session's strip in n characters: a full orange block where
// the human spoke, and the weight of the work as height.
func (s screen) shape(shape string, n int) string {
	if !s.cells || shape == "" {
		return ""
	}
	heights := []rune("▁▂▃▄▅▆▇█")
	var out strings.Builder
	per := max(1, (len(shape)+n-1)/n)
	for i := 0; i < len(shape); i += per {
		part := shape[i:min(i+per, len(shape))]
		if strings.ContainsRune(part, 'u') {
			out.WriteString(s.you("█"))
			continue
		}
		sum := 0
		for _, c := range part {
			sum += int(c - '0')
		}
		out.WriteRune(heights[min(len(heights)-1, sum*(len(heights)-1)/(9*len(part)))])
	}
	return out.String()
}

// shapeWidth is how many characters shape draws.
func shapeWidth(shape string, n int) int {
	per := max(1, (len(shape)+n-1)/n)
	return (len(shape) + per - 1) / per
}

// outlinePaint is how `ccx trace` looks: on a screen in color and one line
// per step, anywhere else plain and as wide as --width.
func outlinePaint() trace.Paint {
	scr := stdoutScreen()
	if traceOutput != "" || !scr.color && !scr.cells {
		return trace.Paint{}
	}
	return trace.Paint{You: scr.you, Strong: scr.strong, Quiet: scr.quiet, Fit: func(text string, used int) string {
		return truncateDisplay(text, max(20, scr.width-1-used))
	}}
}

// tilde writes a path the way its owner would.
func tilde(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		return path
	}
	if path == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(path, home+string(os.PathSeparator)); ok {
		return "~" + string(os.PathSeparator) + rest
	}
	return path
}

// projectOf is the name of the folder a session worked in: one name, in
// every list. A session that did not record its folder has the store's.
func projectOf(s *parser.Session) string {
	if name := lastElement(s.CWD); name != "" {
		return cleanDisplayText(name)
	}
	return cleanDisplayText(parser.GetProjectDisplayName(s.ProjectName))
}

func lastElement(path string) string {
	path = strings.TrimRight(path, `/\`)
	return path[strings.LastIndexAny(path, `/\`)+1:]
}
