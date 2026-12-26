package redact

import (
	"math"
	"strings"
)

// A rule looks around the place where its literal stands and returns the
// credential's bounds, or an empty kind.

type charset [4]uint64

func chars(ranges string) (set charset) {
	for i := 0; i+1 < len(ranges); i += 2 {
		for c := int(ranges[i]); c <= int(ranges[i+1]); c++ {
			set[c>>6] |= 1 << (c & 63)
		}
	}
	return set
}

func (set *charset) has(c byte) bool { return set[c>>6]&(1<<(c&63)) != 0 }

var (
	alnum      = chars("09AZaz")
	alnumUnder = chars("09AZaz__")
	upperDigit = chars("09AZ")
	base64URL  = chars("09AZaz__--")
	bearerSet  = chars("09AZaz__--..~~++//==")
	// bareSet is an unquoted value in a shell line, a .env file, YAML or a
	// query string: everything up to a space or the syntax around it.
	bareSet = func() (set charset) {
		for c := 0x21; c < 0x7f; c++ {
			if !strings.ContainsRune("\"'`\\;,&|<>(){}[]", rune(c)) {
				set[c>>6] |= 1 << (c & 63)
			}
		}
		return set
	}()
)

// run returns the end of the run of set characters that starts at i.
func run(s string, i int, set *charset) int {
	for i < len(s) && set.has(s[i]) {
		i++
	}
	return i
}

// starts reports whether a new word begins at i.
func starts(s string, i int) bool {
	return i == 0 || !alnum.has(s[i-1]) || escaped(s, i)
}

// escaped is the "n" of a \n: raw JSON puts a letter before a word that
// begins a line.
func escaped(s string, i int) bool {
	return i >= 2 && s[i-2] == '\\' && (s[i-1] == 'n' || s[i-1] == 't' || s[i-1] == 'r')
}

// issued is the rule for tokens whose issuer gave them a prefix.
func issued(prefix, kind string, set charset, least, most int) func(string, int, int) (int, int, string) {
	return func(s string, start, end int) (int, int, string) {
		if s[start:end] != prefix || !starts(s, start) {
			return 0, 0, ""
		}
		to := run(s, end, &set)
		if n := to - end; n < least || n > most || (to < len(s) && alnumUnder.has(s[to])) {
			return 0, 0, ""
		}
		return start, to, kind
	}
}

// skKey covers sk-ant-... and the sk-... that OpenAI and many others use.
func skKey(s string, start, end int) (int, int, string) {
	if s[start:end] != "sk-" || !starts(s, start) {
		return 0, 0, ""
	}
	to := run(s, end, &base64URL)
	body := s[end:to]
	if strings.HasPrefix(body, "ant-") {
		if len(body) < 20 || placeholder(body) {
			return 0, 0, ""
		}
		return start, to, "anthropic-key"
	}
	// "sk-loading-spinner-container" is a CSS class. A key has a long run
	// without a hyphen, letters and digits mixed.
	if len(body) >= 20 {
		for _, part := range strings.Split(body, "-") {
			if len(part) >= 16 && random(part) && !placeholder(part) {
				return start, to, "openai-key"
			}
		}
	}
	return 0, 0, ""
}

func slack(s string, start, end int) (int, int, string) {
	if s[start:end] != "xox" || !starts(s, start) || end+1 >= len(s) || s[end] < 'a' || s[end] > 'z' || s[end+1] != '-' {
		return 0, 0, ""
	}
	to := run(s, end+2, &base64URL)
	if to-end < 14 || !strings.ContainsAny(s[end:to], "0123456789") {
		return 0, 0, ""
	}
	return start, to, "slack-token"
}

// jwt is three base64url parts, the first of them a JSON object.
func jwt(s string, start, end int) (int, int, string) {
	if s[start:end] != "eyJ" || !starts(s, start) {
		return 0, 0, ""
	}
	at := start
	for part := 0; part < 3; part++ {
		to := run(s, at, &base64URL)
		if to-at < 10 {
			return 0, 0, ""
		}
		if part == 2 {
			return start, to, "jwt"
		}
		if to >= len(s) || s[to] != '.' {
			return 0, 0, ""
		}
		at = to + 1
	}
	return 0, 0, ""
}

// privateKey takes the whole block. Without an end marker (a truncated
// paste) it takes what is base64 after the first line.
func privateKey(s string, start, end int) (int, int, string) {
	const dashes = "-----"
	line := s[end:min(len(s), end+48)]
	title, _, ok := strings.Cut(line, dashes)
	if !ok || !strings.Contains(title, "PRIVATE KEY") {
		return 0, 0, ""
	}
	body := end + len(title) + len(dashes)
	const longest = 16 << 10 // a 16384-bit RSA key is 12 KB
	if i := strings.Index(s[body:min(len(s), body+longest)], dashes+"END "); i >= 0 {
		if !holdsKey(s[body : body+i]) {
			return 0, 0, "" // the markers in a sentence, or around a variable
		}
		tail := body + i + len(dashes+"END ")
		if j := strings.Index(s[tail:min(len(s), tail+48)], dashes); j >= 0 {
			return start, tail + j + len(dashes), "private-key"
		}
		return start, tail, "private-key"
	}
	to := body
	for to < len(s) && (bearerSet.has(s[to]) || s[to] == '\n' || s[to] == '\r' || s[to] == '\\') {
		to++
	}
	if to-body < 64 {
		return 0, 0, ""
	}
	return start, to, "private-key"
}

// holdsKey reports whether text has a stretch of base64 as long as half a
// line of a PEM file.
func holdsKey(text string) bool {
	for i := 0; i < len(text); {
		to := run(text, i, &bearerSet)
		if to-i >= 32 {
			return true
		}
		i = to + 1
	}
	return false
}

// userinfo is the password in scheme://user:password@host, or a token
// that stands in the place of the user.
func userinfo(s string, start, end int) (int, int, string) {
	if start == 0 || !alnum.has(s[start-1]) {
		return 0, 0, ""
	}
	at := -1
	for i := end; i < len(s) && i-end < 512; i++ {
		c := s[i]
		if c == '@' {
			at = i // the last one: a password may hold an "@"
			continue
		}
		if c <= ' ' || strings.IndexByte("/?#\"'`<>\\", c) >= 0 {
			break
		}
	}
	if at < 0 {
		return 0, 0, ""
	}
	user, password, ok := strings.Cut(s[end:at], ":")
	if !ok {
		if len(user) >= 16 && random(user) && !placeholder(user) {
			return end, at, "url-password"
		}
		return 0, 0, ""
	}
	if variable(user+" ") || variable(password) || placeholder(password) {
		return 0, 0, ""
	}
	return end + len(user) + 1, at, "url-password"
}

// authorization is the header, in any of the ways a command, a config or
// a program writes it: the scheme stays, what follows it goes.
func authorization(s string, start, end int) (int, int, string) {
	at, ok := separator(s, end, false)
	if !ok {
		return 0, 0, ""
	}
	at = quote(s, at)
	for _, scheme := range []string{"bearer ", "basic ", "token "} {
		if len(s)-at > len(scheme) && strings.EqualFold(s[at:at+len(scheme)], scheme) {
			from := at + len(scheme)
			to := run(s, from, &bearerSet)
			if v := s[from:to]; len(v) >= 8 && !placeholder(v) && !wordy(v) {
				return from, to, "authorization"
			}
			return 0, 0, ""
		}
	}
	to := run(s, at, &bearerSet)
	if v := s[at:to]; len(v) >= 16 && random(v) && !placeholder(v) {
		return at, to, "authorization"
	}
	return 0, 0, ""
}

// bearer is the scheme without its header: "Bearer " + a long value.
func bearer(s string, start, end int) (int, int, string) {
	if start > 0 && alnumUnder.has(s[start-1]) && !escaped(s, start) {
		return 0, 0, ""
	}
	to := run(s, end, &bearerSet)
	if v := s[end:to]; len(v) >= 20 && random(v) && !placeholder(v) && !strings.HasPrefix(v, "/") {
		return end, to, "authorization"
	}
	return 0, 0, ""
}

// assigned is NAME=value, "name": "value", name: value and --name value,
// where the literal ends the name.
func assigned(kind, s string, start, end int) (int, int, string) {
	if end < len(s) && alnumUnder.has(s[end]) {
		return 0, 0, "" // tokens, tokenizer, secret_name
	}
	from := start
	for from > 0 && base64URL.has(s[from-1]) {
		from--
	}
	at, ok := separator(s, end, strings.HasPrefix(s[from:end], "--"))
	if !ok || public(s[from:start]) {
		return 0, 0, ""
	}
	open := quote(s, at)
	to := open
	if open > at { // to the matching quote, on the same line
		q := s[open-1]
		for to < len(s) && s[to] != q && s[to] != '\n' && s[to] != '\\' {
			to++
		}
		if to == len(s) || s[to] == '\n' {
			return 0, 0, ""
		}
	} else {
		to = run(s, open, &bareSet)
		if to < len(s) && (s[to] == '(' || s[to] == '[' || s[to] == '{') {
			return 0, 0, "" // a call or an index: code, not a value
		}
		for to > open && (s[to-1] == '.' || s[to-1] == ':') {
			to-- // the end of a sentence
		}
	}
	v := s[open:to]
	if !credential(kind, v) {
		return 0, 0, ""
	}
	// The value's own shape says more than the name it was given.
	scan(v, len(v), func(start, end int, shape string) {
		if start == 0 && end == len(v) {
			kind = shape
		}
	})
	return open, to, kind
}

// named is the same question about a decoded JSON object, where the name
// and the value are apart. It returns the value's kind, or "".
func named(name, value string) string {
	if len(value) < 6 {
		return ""
	}
	low := strings.ToLower(name)
	if public(low) {
		return ""
	}
	for i := range literals {
		if l := &literals[i]; l.kind != "" && strings.HasSuffix(low, l.text) && credential(l.kind, value) {
			return l.kind
		}
	}
	if strings.HasSuffix(low, "authorization") && len(value) >= 16 && random(value) && !placeholder(value) {
		return "authorization" // with a scheme in front, "Bearer " finds it
	}
	return ""
}

// separator skips from the end of a name to its value: a closing quote,
// "=" or ":" or ":=" or "=>", spaces. flag also accepts a single space.
func separator(s string, i int, flag bool) (int, bool) {
	name := i
	i = quote(s, i)
	quoted := i > name
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i >= len(s) {
		return 0, false
	}
	switch {
	case s[i] == '=' && i+1 < len(s) && (s[i+1] == '=' || s[i+1] == '~'):
		return 0, false // a comparison
	case strings.HasPrefix(s[i:], ":=") || strings.HasPrefix(s[i:], "=>"):
		i += 2
	case s[i] == '=' || s[i] == ':':
		i++
	case flag && !quoted && i > name:
		return i, true
	default:
		return 0, false
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i, i < len(s)
}

// quote skips a quotation mark, escaped or not.
func quote(s string, i int) int {
	j := i
	for j < len(s) && s[j] == '\\' {
		j++
	}
	if j < len(s) && (s[j] == '"' || s[j] == '\'' || s[j] == '`') {
		return j + 1
	}
	return i
}

// public names say the opposite: publicKeyToken, NEXT_PUBLIC_API_KEY.
func public(name string) bool { return strings.Contains(strings.ToLower(name), "public") }

// credential reports whether a value under a telling name is one.
func credential(kind, v string) bool {
	if variable(v) || placeholder(v) || path(v) || code(v) || slug(v) {
		return false
	}
	if kind == "password" {
		// People make these out of words. What sets one apart from a type
		// or a variable is a digit or a sign in it.
		return len(v) >= 6 && len(v) <= 128 && classes(v) >= 2 && !strings.ContainsAny(v, " \t") &&
			strings.ContainsAny(v, "0123456789!@#%^&*+=~?$") && !strings.Contains(strings.ToLower(v), "pass")
	}
	return len(v) >= 12 && len(v) <= 4096 && !strings.ContainsAny(v, " @") && random(v)
}

// variable is a value the shell or a template still has to fill in, or a
// numeric constant.
func variable(v string) bool {
	return v == "" || strings.HasPrefix(v, "0x") && len(v) <= 18 || v[0] == '$' || v[0] == '%' || v[0] == '<' || v[0] == '{' || v[0] == '[' ||
		strings.Contains(v, "${") || strings.Contains(v, "$(") || strings.Contains(v, "{{") || strings.Contains(v, "#{")
}

// placeholder is what documentation and tests write in a key's place.
func placeholder(v string) bool {
	low := strings.ToLower(v)
	for _, p := range []string{"xxx", "...", "…", "***", "•••", "your", "example", "placeholder", "changeme", "redacted", "dummy",
		"abcdef", "123456", "fake", "sample", "insert", "replace", "undefined"} {
		if strings.Contains(low, p) {
			return true
		}
	}
	return low == "pass" || low == "password" || low == "pwd"
}

func path(v string) bool {
	return v[0] == '/' || v[0] == '~' || strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../") || strings.Contains(v, "://") ||
		strings.Count(v, "/") >= 2 && wordy(strings.ReplaceAll(v, "/", "-"))
}

// code is a dotted chain of names: process.env.KEY1, cfg.auth.token2.
func code(v string) bool {
	if !strings.Contains(v, ".") {
		return false
	}
	for _, part := range strings.Split(v, ".") {
		if part == "" || len(part) > 24 || part[0] >= '0' && part[0] <= '9' {
			return false
		}
		if to := run(part, 0, &alnumUnder); to != len(part) {
			return false
		}
	}
	return true
}

// slug reports whether a value is words and small numbers with "-" or "_"
// between them: prod-db-7, my_token_v2.
func slug(v string) bool {
	parts := strings.FieldsFunc(v, func(c rune) bool { return c == '-' || c == '_' || c == '.' || c == ':' || c == '/' })
	if len(parts) < 2 {
		return false
	}
	for _, part := range parts {
		word := strings.TrimRight(part, "0123456789")
		if digits := len(part) - len(word); digits > 4 || word != "" && (digits > 2 || len(word) > 3 && !wordy(word)) {
			return false
		}
	}
	return true
}

// wordy reports whether most of a value is made of words: identifiers,
// slugs, sentences.
func wordy(v string) bool {
	letters, words := 0, 0
	for i := 0; i < len(v); {
		c := v[i]
		if !alnum.has(c) {
			i++
			continue
		}
		j := i + 1
		if c >= '0' && c <= '9' {
			letters++
			i++
			continue
		}
		upper := c < 'a' && j < len(v) && v[j] < 'a' // an ALL CAPS word
		for j < len(v) && (!upper && v[j] >= 'a' && v[j] <= 'z' || upper && v[j] >= 'A' && v[j] <= 'Z') {
			j++
		}
		letters += j - i
		if j-i >= 3 && speakable(v[i:j]) {
			words += j - i
		}
		i = j
	}
	return letters == 0 || words*10 >= letters*7
}

// speakable: a word has a vowel every few letters. Random letters do not.
func speakable(w string) bool {
	gap, vowels := 0, 0
	for i := 0; i < len(w); i++ {
		if strings.IndexByte("aeiouyAEIOUY", w[i]) >= 0 {
			gap = 0
			vowels++
			continue
		}
		if gap++; gap > 4 {
			return false
		}
	}
	return vowels > 0
}

// random reports whether a value could have come out of a generator:
// letters and digits mixed, and no few characters over and over.
func random(v string) bool {
	return classes(v) >= 2 && strings.ContainsAny(v, "0123456789") && entropy(v) >= 2.8 && !wordy(v)
}

func classes(v string) int {
	var lower, upper, digit, other int
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c >= 'a' && c <= 'z':
			lower = 1
		case c >= 'A' && c <= 'Z':
			upper = 1
		case c >= '0' && c <= '9':
			digit = 1
		default:
			other = 1
		}
	}
	return lower + upper + digit + other
}

// entropy is Shannon's, in bits per character.
func entropy(v string) float64 {
	var seen [256]int
	for i := 0; i < len(v); i++ {
		seen[v[i]]++
	}
	h := 0.0
	for _, n := range seen {
		if n > 0 {
			p := float64(n) / float64(len(v))
			h -= p * math.Log2(p)
		}
	}
	return h
}
