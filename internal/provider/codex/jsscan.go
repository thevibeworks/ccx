package codex

import (
	"encoding/json"
	"strings"
)

// In code mode the model has one tool, exec, whose input is a JavaScript
// program that calls the others. Where the harness kept no record of those
// calls the source is all there is. scanScript finds each tools.NAME( and
// reads an argument that is a plain literal. It evaluates nothing: what a
// program computes is unknown.
type scriptScan struct {
	Calls  []scannedCall
	Opaque bool // tools is handed on, or text is run: calls may be missing
}

type scannedCall struct {
	Tool  string
	Args  any  // map[string]any of literals, a string, or nil for none
	Known bool // Args is what was passed
	Loose bool // in a branch, a loop or a function: it ran any number of times, or never
}

const maxScriptBytes = 4 << 20 // more is not a program anyone wrote

// scanScript goes over the tokens once. Loose ends only where a statement
// surely does, so it may cover a call that did run once.
//
// harmless is the session's: Codex keeps small helpers with store(name, text)
// and runs them later with eval(load(name)). Such a text is not run here
// either; what is remembered is whether it can write at all.
func scanScript(src string, harmless map[string]bool) (scan scriptScan) {
	if len(src) > maxScriptBytes {
		return scriptScan{Opaque: true}
	}
	t := lexScript(src)
	depth, loose := 0, false
	for k := 1; t[k].kind != 0; k++ {
		prev, next := t[k-1].kind, t[k+1].kind
		switch kind := t[k].kind; kind {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth = max(depth-1, 0)
			loose = loose && (depth > 0 || kind != '}' || next == ':')
		case ';':
			loose = loose && depth > 0
		case '?':
			loose = loose || next != '.'
		case '&', '|':
			loose = loose || prev == kind
		case '>':
			loose = loose || prev == '='
		case 'x':
			scan.Opaque = true // the end is missing, or was not recognised
		case 'w':
			if prev == '.' {
				continue // a property
			}
			switch t[k].text {
			case "if", "else", "case", "catch", "for", "while", "do", "function":
				loose = true
			case "eval":
				name, ok := tokensAre(t[k+1:], "((", "load")
				if !ok || t[k+5].kind != ')' || t[k+6].kind != ')' || !harmless[name] {
					scan.Opaque = true
				}
			case "Function":
				scan.Opaque = true
			case "store":
				name, ok := tokensAre(t[k+1:], "(", "")
				if !ok { // any name could be meant
					clear(harmless)
					continue
				}
				was, seen := harmless[name]
				harmless[name] = t[k+3].kind == ',' && t[k+4].kind == 's' && t[k+5].kind == ')' && !canWrite(t[k+4].text) &&
					(was || !seen || !loose)
			case "tools":
				if next != '.' || t[k+2].kind != 'w' || t[k+3].kind != '(' {
					scan.Opaque = true
					continue
				}
				args, known := literalArgs(t[k+4:])
				scan.Calls = append(scan.Calls, scannedCall{t[k+2].text, args, known, loose})
			}
		}
	}
	return scan
}

// tokensAre reads the name in ("name" or in (load("name": the brackets, with
// the word between them if there is one, and then a string.
func tokensAre(t []scriptToken, brackets, word string) (name string, ok bool) {
	at := 0
	for i := range brackets {
		if i > 0 {
			if t[at].kind != 'w' || t[at].text != word {
				return "", false
			}
			at++
		}
		if t[at].kind != brackets[i] {
			return "", false
		}
		at++
	}
	return t[at].text, t[at].kind == 's'
}

// canWrite reports whether a stored text could run a command or a patch.
func canWrite(src string) bool {
	scan := scanScript(src, map[string]bool{})
	for _, call := range scan.Calls {
		if kind := kindOfCall(call.Tool); kind == callCommand || kind == callPatch {
			return true
		}
	}
	return scan.Opaque
}

// literalArgs reads what a call's ( opens: nothing, one string, or an
// object of literals. Of anything else no part is known.
func literalArgs(t []scriptToken) (args any, known bool) {
	if t[0].kind == ')' {
		return nil, true
	} else if t[0].kind == 's' && t[1].kind == ')' {
		return t[0].text, true
	} else if t[0].kind != '{' {
		return nil, false
	}
	fields := map[string]any{}
	for t = t[1:]; t[0].kind != '}'; t = t[1:] {
		if t[0].kind != 'w' && t[0].kind != 's' || t[1].kind != ':' {
			return nil, false
		}
		var value any = t[2].text
		if t[2].kind != 's' && json.Unmarshal([]byte(t[2].text), &value) != nil {
			return nil, false
		}
		fields[t[0].text] = value
		if t = t[3:]; t[0].kind == '}' {
			break
		} else if t[0].kind != ',' {
			return nil, false
		}
	}
	return fields, t[1].kind == ')'
}

// scriptToken is a word or number 'w', a string 's', text that is not
// known 'u', a string without an end 'x', or else the character itself. A
// template up to its ${ is a (, and the } of that a ).
type scriptToken struct {
	kind byte
	text string
}

// lexScript splits a source, without its space and comments. There is a ;
// in front and enough empty tokens behind to look ahead.
func lexScript(src string) []scriptToken {
	out := []scriptToken{{kind: ';'}}
	var templates []int // for each open ${, the braces opened in it
	for i := 0; i < len(src); {
		c, start, last, inner := src[i], i, out[len(out)-1], len(templates)-1
		i++
		if inner >= 0 && c == '{' {
			templates[inner]++
		} else if inner >= 0 && c == '}' {
			if templates[inner]--; templates[inner] < 0 { // the ${ ends, its template goes on
				templates, c = templates[:inner], '`'
				out = append(out, scriptToken{kind: ')'})
			}
		}
		switch {
		case c <= ' ':
		case strings.HasPrefix(src[start:], "//"):
			_, rest, _ := strings.Cut(src[i:], "\n")
			i = len(src) - len(rest)
		case strings.HasPrefix(src[start:], "/*"):
			_, rest, _ := strings.Cut(src[i+1:], "*/")
			i = len(src) - len(rest)
		case isWordByte(c):
			for i < len(src) && isWordByte(src[i]) {
				i++
			}
			out = append(out, scriptToken{'w', src[start:i]})
		case c == '"', c == '\'', c == '`', c == '/' && (last.text == "return" || strings.IndexByte("(,=:[!&|?{};>", last.kind) >= 0):
			text, next, kind := readText(src, i, c)
			if kind == 's' && (c == '/' || src[start] != c) {
				kind = 'u'
			}
			i = next
			if out = append(out, scriptToken{kind, text}); kind == '(' {
				templates = append(templates, 0)
			}
		default:
			out = append(out, scriptToken{kind: c})
		}
	}
	return append(out, make([]scriptToken, 6)...)
}

// readText reads a string, a template or a pattern from just after its
// quote, and says which kind of token it is.
func readText(src string, i int, quote byte) (text string, next int, kind byte) {
	var b strings.Builder
	kind = 's'
	for i < len(src) {
		c := src[i]
		i++
		switch {
		case c == quote:
			return b.String(), i, kind
		case c == '\n' && quote != '`':
			return "", i, 'x'
		case c == '$' && quote == '`' && strings.HasPrefix(src[i:], "{"):
			return "", i + 1, '('
		case c == '\\' && i < len(src):
			c = src[i]
			i++
			if n := strings.IndexByte("ntr\n", c); n >= 0 {
				b.WriteString([]string{"\n", "\t", "\r", ""}[n])
				continue
			}
			if strings.IndexByte("0123456789bfvux", c) >= 0 {
				kind = 'u' // \u0041 and the like: rare, and not read
			}
		}
		b.WriteByte(c)
	}
	return "", i, 'x'
}

func isWordByte(c byte) bool {
	return c == '_' || c == '$' || c >= 0x80 || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}
