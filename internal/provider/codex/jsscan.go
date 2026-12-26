package codex

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Codex code mode gives the model one tool, exec, whose input is a
// JavaScript program that calls the other tools:
//
//	const r = await tools.exec_command({cmd: `rg -n "a|b" src`, workdir: w})
//
// scanScript reads which calls such a program makes and, where they are
// written down, with what arguments. It is a reader, not an engine: it
// knows literals, templates, constants, and a function applied to values
// it knows (cmds.map(cmd => ...), for..of, a stored helper). Everything
// else is jsUnknown, and an unknown argument is reported as unknown,
// never guessed.

type jsUnknown struct{}

// jsObject keeps the order its keys were written in, which is the order
// Object.entries(...) runs them in.
type jsObject struct {
	keys []string
	vals map[string]any
}

// jsFunc is a function literal; its body is read when it is applied.
type jsFunc struct {
	params []jsTok
	body   []jsTok
	block  bool // { ... } rather than one expression
	active bool // being read: a recursive helper is read once
}

// scannedCall is one tools.NAME(...) in a script. Args is plain data
// (map[string]any, string, nil for no argument) with jsUnknown wherever
// the script computes the value.
type scannedCall struct {
	Tool string
	Args any
	// Maybe: it stands in a branch, so it may not have run.
	Maybe bool
}

type scriptScan struct {
	Calls []scannedCall
	// Opaque: the script runs something this reader cannot see into, so
	// Calls may be missing some.
	Opaque bool
}

const (
	maxScriptCalls = 2000
	maxScriptDepth = 8
)

// scanScript reads one program. stored holds what the session's earlier
// programs kept with store(name, value); this one's are added to it.
func scanScript(src string, stored map[string]any) scriptScan {
	r := &jsReader{stored: stored}
	r.walk(lexJS(src), jsEnv{}, 0)
	return scriptScan{Calls: r.calls, Opaque: r.opaque}
}

// --- Tokens ---

type jsKind uint8

const (
	jsPunct jsKind = iota
	jsIdent
	jsString
	jsTemplate
	jsNumber
	jsRegex
)

type jsTok struct {
	kind  jsKind
	text  string // punctuation, identifier, number, or a string's value
	parts []jsPart
	nl    bool // first token on its line
}

// jsPart is a stretch of a template literal: text, or an expression.
type jsPart struct {
	cooked, raw string
	expr        []jsTok
}

func (t jsTok) is(s string) bool    { return t.kind == jsPunct && t.text == s }
func (t jsTok) ident(s string) bool { return t.kind == jsIdent && t.text == s }

func lexJS(src string) []jsTok {
	toks, _ := lexUntil(src, 0, false)
	return toks
}

// lexUntil reads tokens from src[i:]. With inTemplate it stops at the }
// that closes a ${ and returns the offset after it.
func lexUntil(src string, i int, inTemplate bool) ([]jsTok, int) {
	var toks []jsTok
	depth := 0
	nl := true
	add := func(t jsTok) {
		t.nl = nl
		nl = false
		toks = append(toks, t)
	}
	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			nl = true
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			if end := strings.IndexByte(src[i:], '\n'); end >= 0 {
				i += end
			} else {
				i = len(src)
			}
		case strings.HasPrefix(src[i:], "/*"):
			if end := strings.Index(src[i+2:], "*/"); end >= 0 {
				i += end + 4
			} else {
				i = len(src)
			}
		case c == '"' || c == '\'':
			var text string
			text, i = lexString(src, i)
			add(jsTok{kind: jsString, text: text})
		case c == '`':
			var parts []jsPart
			parts, i = lexTemplate(src, i+1)
			add(jsTok{kind: jsTemplate, parts: parts})
		case c == '/' && regexAllowed(toks):
			if end := regexEnd(src, i); end > 0 {
				add(jsTok{kind: jsRegex, text: src[i:end]})
				i = end
			} else {
				add(jsTok{text: "/"})
				i++
			}
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (isIdentByte(src[j]) || src[j] == '.') {
				j++
			}
			add(jsTok{kind: jsNumber, text: src[i:j]})
			i = j
		case isIdentByte(c):
			j := i
			for j < len(src) && isIdentByte(src[j]) {
				j++
			}
			add(jsTok{kind: jsIdent, text: src[i:j]})
			i = j
		default:
			op := string(c)
			for _, long := range []string{"...", "===", "!==", "=>", "==", "!=", ">=", "<=", "&&", "||", "??", "?.", "+=", "-=", "*=", "/=", "++", "--"} {
				if strings.HasPrefix(src[i:], long) {
					op = long
					break
				}
			}
			switch op {
			case "{":
				depth++
			case "}":
				if inTemplate && depth == 0 {
					return toks, i + 1
				}
				depth--
			}
			add(jsTok{text: op})
			i += len(op)
		}
	}
	return toks, i
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= utf8.RuneSelf || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// regexAllowed tells a regex from a division by what came before it.
func regexAllowed(toks []jsTok) bool {
	if len(toks) == 0 {
		return true
	}
	last := toks[len(toks)-1]
	switch last.kind {
	case jsPunct:
		return last.text != ")" && last.text != "]" && last.text != "}"
	case jsIdent:
		return last.text == "return" || last.text == "typeof" || last.text == "case"
	}
	return false
}

func regexEnd(src string, i int) int {
	class := false
	for j := i + 1; j < len(src); j++ {
		switch src[j] {
		case '\\':
			j++
		case '\n':
			return 0
		case '[':
			class = true
		case ']':
			class = false
		case '/':
			if class {
				continue
			}
			for j++; j < len(src) && isIdentByte(src[j]); j++ {
			}
			return j
		}
	}
	return 0
}

func lexString(src string, i int) (string, int) {
	quote := src[i]
	var b strings.Builder
	for i++; i < len(src); {
		switch src[i] {
		case quote:
			return b.String(), i + 1
		case '\\':
			i = lexEscape(src, i, &b)
		default:
			b.WriteByte(src[i])
			i++
		}
	}
	return b.String(), i
}

func lexTemplate(src string, i int) ([]jsPart, int) {
	var parts []jsPart
	var b strings.Builder
	start := i
	flush := func(end int) {
		if end > start {
			parts = append(parts, jsPart{cooked: b.String(), raw: src[start:end]})
		}
		b.Reset()
	}
	for i < len(src) {
		switch {
		case src[i] == '`':
			flush(i)
			return parts, i + 1
		case strings.HasPrefix(src[i:], "${"):
			flush(i)
			var expr []jsTok
			expr, i = lexUntil(src, i+2, true)
			parts = append(parts, jsPart{expr: expr})
			start = i
		case src[i] == '\\':
			i = lexEscape(src, i, &b)
		default:
			b.WriteByte(src[i])
			i++
		}
	}
	flush(i)
	return parts, i
}

// lexEscape writes what the escape at src[i] stands for and returns the
// offset after it.
func lexEscape(src string, i int, b *strings.Builder) int {
	if i+1 >= len(src) {
		return len(src)
	}
	hex := func(from, n int) (rune, bool) {
		if from+n > len(src) {
			return 0, false
		}
		v, err := strconv.ParseUint(src[from:from+n], 16, 32)
		return rune(v), err == nil
	}
	switch c := src[i+1]; c {
	case 'n':
		b.WriteByte('\n')
	case 't':
		b.WriteByte('\t')
	case 'r':
		b.WriteByte('\r')
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 'v':
		b.WriteByte('\v')
	case '0':
		b.WriteByte(0)
	case '\n': // a line continuation
	case 'x':
		if v, ok := hex(i+2, 2); ok {
			b.WriteRune(v)
			return i + 4
		}
	case 'u':
		if i+2 < len(src) && src[i+2] == '{' {
			if end := strings.IndexByte(src[i:], '}'); end > 0 {
				if v, ok := hex(i+3, end-3); ok {
					b.WriteRune(v)
				}
				return i + end + 1
			}
		}
		if v, ok := hex(i+2, 4); ok {
			b.WriteRune(v)
			return i + 6
		}
	default:
		_, size := utf8.DecodeRuneInString(src[i+1:])
		b.WriteString(src[i+1 : i+1+size])
		return i + 1 + size
	}
	return i + 2
}

// --- Reading ---

type jsEnv map[string]any

type jsReader struct {
	stored map[string]any
	calls  []scannedCall
	opaque bool
	branch bool // reading code that runs on a condition
}

func tokAt(toks []jsTok, i int) jsTok {
	if i >= 0 && i < len(toks) {
		return toks[i]
	}
	return jsTok{}
}

// closing returns the index of the bracket that closes the one at i, or
// len(toks).
func closing(toks []jsTok, i int) int {
	depth := 0
	for ; i < len(toks); i++ {
		if toks[i].kind != jsPunct {
			continue
		}
		switch toks[i].text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			if depth--; depth <= 0 {
				return i
			}
		}
	}
	return len(toks)
}

// ends reports whether an expression stops before toks[i].
func ends(toks []jsTok, i int) bool {
	if i >= len(toks) {
		return true
	}
	t := toks[i]
	if t.kind == jsPunct {
		switch t.text {
		case ",", ";", ")", "]", "}", ":":
			return true
		}
		return false
	}
	// No semicolon: a line that starts with a word after a complete value.
	prev := tokAt(toks, i-1)
	return t.nl && (prev.kind != jsPunct || prev.is(")") || prev.is("]") || prev.is("}"))
}

func skipExpr(toks []jsTok, i int) int {
	for !ends(toks, i) {
		if toks[i].is("(") || toks[i].is("[") || toks[i].is("{") {
			i = closing(toks, i)
		}
		i++
	}
	return min(i, len(toks))
}

// function reads the function literal that starts at toks[i]: an arrow
// or a function expression, with or without async.
func function(toks []jsTok, i int) (*jsFunc, int) {
	if tokAt(toks, i).ident("async") {
		i++
	}
	f := &jsFunc{}
	t := tokAt(toks, i)
	switch {
	case t.ident("function"):
		i++
		if tokAt(toks, i).kind == jsIdent {
			i++
		}
		if !tokAt(toks, i).is("(") {
			return nil, i
		}
		end := closing(toks, i)
		f.params = toks[i+1 : min(end, len(toks))]
		i = end + 1
	case t.kind == jsIdent && tokAt(toks, i+1).is("=>"):
		f.params = toks[i : i+1]
		i += 2
	case t.is("("):
		end := closing(toks, i)
		if !tokAt(toks, end+1).is("=>") {
			return nil, i
		}
		f.params = toks[i+1 : end]
		i = end + 2
	default:
		return nil, i
	}
	if tokAt(toks, i).is("{") {
		end := closing(toks, i)
		f.body, f.block = toks[i+1:min(end, len(toks))], true
		return f, min(end+1, len(toks))
	}
	end := skipExpr(toks, i)
	f.body = toks[min(i, len(toks)):end]
	return f, end
}

// walk goes through toks in source order, records the tool calls and
// keeps the constants they are written with.
func (r *jsReader) walk(toks []jsTok, env jsEnv, depth int) {
	if depth > maxScriptDepth || len(r.calls) > maxScriptCalls {
		r.opaque = true
		return
	}
	at := func(i int) jsTok { return tokAt(toks, i) }
	nested := 0 // open braces: an assignment in there may not run, or run twice

	// Everything before index branchEnd runs on a condition.
	outer, branchEnd := r.branch, 0
	defer func() { r.branch = outer }()

	for i := 0; i < len(toks); i++ {
		t := toks[i]
		branchEnd = max(branchEnd, conditional(toks, i))
		r.branch = outer || i < branchEnd
		switch {
		case t.kind == jsTemplate:
			for _, p := range t.parts {
				if p.expr != nil {
					r.walk(p.expr, env, depth+1)
				}
			}
			continue
		case t.is("{"):
			nested++
		case t.is("}"):
			nested--
		case t.is(".") && iterates[at(i+1).text] && at(i+2).is("("):
			f, _ := function(toks, i+3)
			if f == nil {
				f, _ = env[at(i+3).text].(*jsFunc)
			}
			if f == nil {
				continue
			}
			if items, ok := r.before(toks, i, env).([]any); ok {
				for n, item := range items {
					r.apply(f, []any{item, float64(n), items}, env, depth+1)
				}
			} else {
				r.apply(f, nil, env, depth+1)
			}
			i = closing(toks, i+2)
			continue
		}
		if t.is("(") {
			// (cmd => ...)("ls")
			end := closing(toks, i)
			if f, next := function(toks, i+1); f != nil && next == end && at(end+1).is("(") {
				r.apply(f, r.args(toks, end+1, env), env, depth+1)
				i = end
				continue
			}
		}
		if t.is("(") || t.kind == jsIdent && !at(i-1).is(".") {
			if f, next := function(toks, i); f != nil {
				if name := at(i + 1); t.ident("function") && name.kind == jsIdent {
					env[name.text] = f
				} else {
					r.apply(f, nil, env, depth+1) // handed on: called, with who knows what
				}
				i = next - 1
				continue
			}
		}
		if t.kind != jsIdent || at(i-1).is(".") || at(i-1).is("?.") {
			continue
		}

		switch t.text {
		case "const", "let", "var":
			name := at(i + 1)
			if name.kind != jsIdent {
				// const {a} = r takes a result apart: nothing known.
				end := closing(toks, i+1)
				bind(toks[min(i+1, len(toks)):min(end+1, len(toks))], nil, r, env)
				i = end
				continue
			}
			env[name.text] = jsUnknown{}
			if at(i + 2).is("=") {
				v, next := r.expr(toks, i+3, env)
				env[name.text] = v
				i += 2
				if _, ok := v.(*jsFunc); ok && !at(i+1).ident("eval") {
					i = next - 1 // its body is read where it is called
				}
			} else {
				i++
			}

		case "for":
			i = r.loop(toks, i, env, depth)

		case "tools":
			tool, open := "", 0
			switch {
			case (at(i+1).is(".") || at(i+1).is("?.")) && at(i+2).kind == jsIdent && at(i+3).is("("):
				tool, open = at(i+2).text, i+3
			case at(i + 1).is("["):
				open = closing(toks, i+1) + 1
				if at(open).is("(") {
					v, _ := r.expr(toks, i+2, env)
					tool, _ = v.(string)
				}
			}
			if tool == "" {
				r.opaque = true // passed on, listed, or taken apart
				continue
			}
			var args any
			if !at(open + 1).is(")") {
				args, _ = r.expr(toks, open+1, env)
			}
			r.calls = append(r.calls, scannedCall{Tool: tool, Args: plain(args), Maybe: r.branch})
			i = open

		case "store":
			if !at(i + 1).is("(") {
				continue
			}
			name, next := r.expr(toks, i+2, env)
			if key, ok := name.(string); ok && at(next).is(",") && r.stored != nil {
				r.stored[key], _ = r.expr(toks, next+1, env)
			}

		case "eval":
			f, next := r.evaluated(toks, i, env)
			switch {
			case f == nil:
				r.opaque = true
			case at(next).is("("):
				r.apply(f, r.args(toks, next, env), env, depth+1)
				i = next - 1
			}

		case "Function", "import", "require":
			r.opaque = true

		default:
			if at(i+1).is("=") || at(i+1).is("+=") {
				v, _ := r.expr(toks, i+2, env)
				if at(i + 1).is("+=") {
					v = concat(env[t.text], v)
				}
				if nested > 0 {
					v = jsUnknown{}
				}
				env[t.text] = v
				i++
				continue
			}
			if f, ok := env[t.text].(*jsFunc); ok && !at(i+1).is(":") {
				if at(i + 1).is("(") {
					r.apply(f, r.args(toks, i+1, env), env, depth+1)
				} else {
					r.apply(f, nil, env, depth+1)
				}
			}
		}
	}
}

// conditional returns the end of what runs only if the test at toks[i]
// lets it, or 0 when toks[i] opens no branch.
func conditional(toks []jsTok, i int) int {
	t := toks[i]
	switch {
	case t.is("&&"), t.is("||"), t.is("??"):
		return skipExpr(toks, i+1)
	case t.is("?"):
		end := skipExpr(toks, i+1)
		if tokAt(toks, end).is(":") {
			end = skipExpr(toks, end+1)
		}
		return end
	case t.kind != jsIdent || tokAt(toks, i-1).is("."):
		return 0
	}
	body := i + 1
	switch t.text {
	case "if", "while", "catch", "switch":
		if tokAt(toks, body).is("(") {
			body = closing(toks, body) + 1
		}
	case "else":
	default:
		return 0
	}
	if tokAt(toks, body).is("{") {
		return closing(toks, body)
	}
	return skipExpr(toks, body+1)
}

// evaluated is the function that eval(...) at toks[i] makes of a text
// this reader knows, and the index after the call. A session keeps its
// helpers this way: eval(load("run"))("ls").
func (r *jsReader) evaluated(toks []jsTok, i int, env jsEnv) (*jsFunc, int) {
	if !tokAt(toks, i+1).is("(") {
		return nil, i + 1
	}
	next := closing(toks, i+1) + 1
	src, _ := r.expr(toks, i+2, env)
	if s, ok := src.(string); ok {
		inner := lexJS(s)
		if tokAt(inner, 0).is("(") && closing(inner, 0) == len(inner)-1 {
			inner = inner[1 : len(inner)-1] // eval("(x => ...)")
		}
		if f, end := function(inner, 0); f != nil && end >= len(inner) {
			return f, next
		}
	}
	return nil, next
}

// iterates lists the methods that call their argument once per item.
var iterates = map[string]bool{"map": true, "forEach": true, "flatMap": true}

// before is the value of what stands in front of the dot at toks[i], for
// the two ways a list is written there: its name, or itself.
func (r *jsReader) before(toks []jsTok, i int, env jsEnv) any {
	prev := tokAt(toks, i-1)
	switch {
	case prev.kind == jsIdent && !tokAt(toks, i-2).is("."):
		return env[prev.text]
	case prev.is("]"), prev.is(")"):
		depth := 0
		for j := i - 1; j >= 0; j-- {
			switch {
			case toks[j].is(")"), toks[j].is("]"), toks[j].is("}"):
				depth++
			case toks[j].is("("), toks[j].is("["), toks[j].is("{"):
				depth--
			}
			if depth > 0 {
				continue
			}
			// Back over the name of a call: Object.entries(x)
			for j > 0 && toks[j].is("(") && (toks[j-1].kind == jsIdent || toks[j-1].is(".")) {
				for j--; j > 0 && (toks[j-1].is(".") || toks[j].is(".")); j-- {
				}
			}
			v, next := r.operand(toks[:i], j, env)
			if next == i {
				return v
			}
			return jsUnknown{}
		}
	}
	return jsUnknown{}
}

// loop reads a for statement and returns the index of its last token
// read. for..of over a known list is read once per item; any other loop
// once, its variables unknown.
func (r *jsReader) loop(toks []jsTok, i int, env jsEnv, depth int) int {
	open := i + 1
	if tokAt(toks, open).ident("await") {
		open++
	}
	if !tokAt(toks, open).is("(") {
		return i
	}
	end := closing(toks, open)
	head := toks[open+1 : min(end, len(toks))]
	body := i
	if len(head) > 0 && (head[0].ident("const") || head[0].ident("let") || head[0].ident("var")) {
		head = head[1:]
	}
	of := -1
	for j := range head {
		if head[j].ident("of") {
			of = j
			break
		}
	}
	if of < 0 {
		r.walk(head, env, depth+1)
		bind(head, nil, r, env)
		return end
	}
	if body = end + 1; tokAt(toks, body).is("{") {
		end = closing(toks, body)
	} else {
		end = skipExpr(toks, body)
	}
	f := &jsFunc{params: head[:of], body: toks[min(body, len(toks)):min(end, len(toks))]}
	list, _ := r.expr(head, of+1, env)
	if items, ok := list.([]any); ok {
		for _, item := range items {
			r.apply(f, []any{item}, env, depth+1)
		}
	} else {
		r.walk(head[of+1:], env, depth+1)
		r.apply(f, nil, env, depth+1)
	}
	return end
}

// apply reads a function's body with its parameters bound to args; nil
// args means nothing is known about them.
func (r *jsReader) apply(f *jsFunc, args []any, env jsEnv, depth int) {
	if f.active {
		return
	}
	f.active = true
	r.walk(f.body, f.scope(args, r, env), depth)
	f.active = false
}

func (f *jsFunc) scope(args []any, r *jsReader, env jsEnv) jsEnv {
	inner := make(jsEnv, len(env)+len(f.params))
	for k, v := range env {
		inner[k] = v
	}
	bind(f.params, args, r, inner)
	return inner
}

// bind gives the names in a parameter list or a destructuring pattern
// their values. With no args every name in it becomes unknown.
func bind(params []jsTok, args []any, r *jsReader, env jsEnv) {
	if args == nil {
		for _, p := range params {
			if p.kind == jsIdent {
				env[p.text] = jsUnknown{}
			}
		}
		return
	}
	for i, n := 0, 0; i < len(params); n++ {
		var arg any
		given := n < len(args)
		if given {
			arg = args[n]
		} else {
			arg = jsUnknown{}
		}
		t := params[i]
		next := i + 1
		if t.is("[") || t.is("{") {
			next = closing(params, i) + 1
		}
		switch {
		case t.kind == jsIdent:
			env[t.text] = arg
			if tokAt(params, next).is("=") && !given {
				env[t.text], _ = r.expr(params, next+1, env)
			}
		case t.is("["):
			items, ok := arg.([]any)
			if ok {
				bind(params[i+1:min(next-1, len(params))], append([]any{}, items...), r, env)
			} else {
				bind(params[i+1:min(next-1, len(params))], nil, r, env)
			}
		case t.is("{"):
			inner := params[i+1 : min(next-1, len(params))]
			bind(inner, nil, r, env)
			if obj, ok := arg.(*jsObject); ok {
				for j := 0; j < len(inner); j = skipExpr(inner, j) + 1 {
					key := inner[j]
					name := key
					if tokAt(inner, j+1).is(":") {
						name = tokAt(inner, j+2)
						j += 2
					}
					if v, ok := obj.vals[key.text]; ok && name.kind == jsIdent {
						env[name.text] = v
					}
				}
			}
		case t.is("..."):
			var rest any = []any{}
			if n < len(args) {
				rest = append([]any{}, args[n:]...)
			}
			env[tokAt(params, next).text] = rest
			return
		}
		for next < len(params) && !params[next].is(",") {
			if params[next].is("(") || params[next].is("[") || params[next].is("{") {
				next = closing(params, next)
			}
			next++
		}
		i = next + 1
	}
}

// args reads the argument list that opens at toks[i].
func (r *jsReader) args(toks []jsTok, i int, env jsEnv) []any {
	out := []any{}
	for i++; i < len(toks) && !toks[i].is(")"); {
		if toks[i].is("...") {
			v, next := r.expr(toks, i+1, env)
			items, ok := v.([]any)
			if !ok {
				return out // the rest is unknown: binding fills it in
			}
			out, i = append(out, items...), next+1
			continue
		}
		v, next := r.expr(toks, i, env)
		out = append(out, v)
		if !tokAt(toks, next).is(",") {
			break
		}
		i = next + 1
	}
	return out
}

// expr reads the value of the expression at toks[i] and returns the
// index where it ends.
func (r *jsReader) expr(toks []jsTok, i int, env jsEnv) (any, int) {
	if f, next := function(toks, i); f != nil {
		return f, next
	}
	v, next := r.operand(toks, i, env)
	for tokAt(toks, next).is("+") {
		var w any
		w, next = r.operand(toks, next+1, env)
		v = concat(v, w)
	}
	if ends(toks, next) {
		return v, next
	}
	return jsUnknown{}, skipExpr(toks, next)
}

func concat(a, b any) any {
	if s, ok := a.(string); ok {
		if t, ok := text(b); ok {
			return s + t
		}
	} else if t, ok := b.(string); ok {
		if s, ok := text(a); ok {
			return s + t
		}
	}
	return jsUnknown{}
}

// text is how JavaScript writes a value into a string.
func text(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

func (r *jsReader) template(t jsTok, raw bool, env jsEnv) any {
	var b strings.Builder
	for _, p := range t.parts {
		switch {
		case p.expr != nil:
			v, _ := r.expr(p.expr, 0, env)
			s, ok := text(v)
			if !ok {
				return jsUnknown{}
			}
			b.WriteString(s)
		case raw:
			b.WriteString(p.raw)
		default:
			b.WriteString(p.cooked)
		}
	}
	return b.String()
}

// operand reads one value and what is applied to it.
func (r *jsReader) operand(toks []jsTok, i int, env jsEnv) (any, int) {
	t := tokAt(toks, i)
	next := i + 1
	var v any = jsUnknown{}
	switch t.kind {
	case jsString:
		v = t.text
	case jsTemplate:
		v = r.template(t, false, env)
	case jsNumber:
		if n, err := strconv.ParseFloat(strings.ReplaceAll(t.text, "_", ""), 64); err == nil {
			v = n
		}
	case jsPunct:
		switch t.text {
		case "(":
			v, next = r.expr(toks, i+1, env)
			next = closing(toks, i) + 1
		case "[":
			v, next = r.array(toks, i, env)
		case "{":
			v, next = r.object(toks, i, env)
		}
	case jsIdent:
		arg := func() (any, int) { // the first argument of a call at next
			if !tokAt(toks, next).is("(") {
				return jsUnknown{}, next
			}
			a, _ := r.expr(toks, next+1, env)
			return a, closing(toks, next) + 1
		}
		switch t.text {
		case "await":
			return r.operand(toks, next, env)
		case "true", "false":
			v = t.text == "true"
		case "null", "undefined":
			v = nil
		case "load":
			var key any
			key, next = arg()
			if name, ok := key.(string); ok {
				if got, ok := r.stored[name]; ok {
					v = got
				}
			}
		case "eval":
			var f *jsFunc
			if f, next = r.evaluated(toks, i, env); f != nil {
				v = f
			}
		case "String":
			if tokAt(toks, i+1).is(".") && tokAt(toks, i+2).ident("raw") && tokAt(toks, i+3).kind == jsTemplate {
				v, next = r.template(toks[i+3], true, env), i+4
			}
		case "Object":
			if how := tokAt(toks, i+2).text; tokAt(toks, i+1).is(".") && (how == "entries" || how == "values") {
				var of any
				next = i + 3
				of, next = arg()
				if obj, ok := of.(*jsObject); ok {
					list := []any{}
					for _, k := range obj.keys {
						if how == "entries" {
							list = append(list, []any{k, obj.vals[k]})
						} else {
							list = append(list, obj.vals[k])
						}
					}
					v = list
				}
			}
		default:
			if got, ok := env[t.text]; ok {
				v = got
			}
		}
	}
	return r.applied(toks, next, v, env)
}

// applied reads the .name, [index] and (call) that follow a value.
func (r *jsReader) applied(toks []jsTok, i int, v any, env jsEnv) (any, int) {
	for {
		t := tokAt(toks, i)
		switch {
		case (t.is(".") || t.is("?.")) && tokAt(toks, i+1).kind == jsIdent:
			name := toks[i+1].text
			i += 2
			if tokAt(toks, i).is("(") {
				args := r.args(toks, i, env)
				i = closing(toks, i) + 1
				v = r.method(v, name, args, env)
				continue
			}
			if obj, ok := v.(*jsObject); ok {
				if v, ok = obj.vals[name]; ok {
					continue
				}
			}
			v = jsUnknown{}
		case t.is("["):
			key, _ := r.expr(toks, i+1, env)
			i = closing(toks, i) + 1
			list, isList := v.([]any)
			obj, isObj := v.(*jsObject)
			v = jsUnknown{}
			if n, ok := key.(float64); ok && isList && n >= 0 && int(n) < len(list) {
				v = list[int(n)]
			} else if k, ok := key.(string); ok && isObj {
				if got, ok := obj.vals[k]; ok {
					v = got
				}
			}
		case t.is("("):
			if f, ok := v.(*jsFunc); ok {
				v = r.result(f, r.args(toks, i, env), env)
			} else {
				v = jsUnknown{}
			}
			i = closing(toks, i) + 1
		case t.kind == jsTemplate && !t.nl:
			v = jsUnknown{} // a tag
			i++
		default:
			return v, i
		}
	}
}

// result is what a one-expression function returns.
func (r *jsReader) result(f *jsFunc, args []any, env jsEnv) any {
	if f.block || f.active {
		return jsUnknown{}
	}
	f.active = true
	defer func() { f.active = false }()
	v, _ := r.expr(f.body, 0, f.scope(args, r, env))
	return v
}

func (r *jsReader) method(v any, name string, args []any, env jsEnv) any {
	switch v := v.(type) {
	case []any:
		switch name {
		case "join":
			sep := ","
			if len(args) > 0 {
				s, ok := args[0].(string)
				if !ok {
					return jsUnknown{}
				}
				sep = s
			}
			parts := make([]string, len(v))
			for i, item := range v {
				s, ok := text(item)
				if !ok {
					return jsUnknown{}
				}
				parts[i] = s
			}
			return strings.Join(parts, sep)
		case "map":
			if len(args) == 1 {
				if f, ok := args[0].(*jsFunc); ok {
					out := make([]any, len(v))
					for i, item := range v {
						out[i] = r.result(f, []any{item, float64(i)}, env)
					}
					return out
				}
			}
		}
	case string:
		if name == "trim" {
			return strings.TrimFunc(v, unicode.IsSpace)
		}
	}
	return jsUnknown{}
}

func (r *jsReader) array(toks []jsTok, i int, env jsEnv) (any, int) {
	end := closing(toks, i)
	list := []any{}
	for i++; i < end; {
		spread := toks[i].is("...")
		if spread {
			i++
		}
		v, next := r.expr(toks, i, env)
		if more, ok := v.([]any); spread && ok {
			list = append(list, more...)
		} else if spread {
			return jsUnknown{}, end + 1 // its length is unknown
		} else {
			list = append(list, v)
		}
		i = max(next, i) + 1
	}
	return list, end + 1
}

func (r *jsReader) object(toks []jsTok, i int, env jsEnv) (any, int) {
	end := closing(toks, i)
	obj := &jsObject{vals: map[string]any{}}
	set := func(k string, v any) {
		if _, have := obj.vals[k]; !have {
			obj.keys = append(obj.keys, k)
		}
		obj.vals[k] = v
	}
	for i++; i < end; {
		t := toks[i]
		next := i + 1
		switch {
		case t.is("..."):
			var v any
			v, next = r.expr(toks, i+1, env)
			if from, ok := v.(*jsObject); ok {
				for _, k := range from.keys {
					set(k, from.vals[k])
				}
			}
		case t.is("["): // a computed key
			next = skipExpr(toks, closing(toks, i)+2)
		case tokAt(toks, next).is(":"):
			var v any
			v, next = r.expr(toks, i+2, env)
			set(t.text, v)
		case t.kind == jsIdent && (next == end || toks[next].is(",")):
			if v, ok := env[t.text]; ok {
				set(t.text, v)
			} else {
				set(t.text, jsUnknown{})
			}
		default: // a method
			for next < end && !toks[next].is(",") {
				if toks[next].is("(") || toks[next].is("{") {
					next = closing(toks, next)
				}
				next++
			}
		}
		i = max(next, i) + 1
	}
	return obj, end + 1
}

// plain turns a value into the data a tool call carries.
func plain(v any) any {
	switch v := v.(type) {
	case *jsObject:
		out := make(map[string]any, len(v.keys))
		for _, k := range v.keys {
			out[k] = plain(v.vals[k])
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = plain(v[i])
		}
		return out
	case *jsFunc:
		return jsUnknown{}
	}
	return v
}
