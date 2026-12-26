package web

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/thevibeworks/ccx/internal/parser"
)

var idSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func sanitizeID(s string) string {
	return idSanitizer.ReplaceAllString(s, "")
}

// isSafeURL returns true if url has http or https scheme
func isSafeURL(url string) bool {
	lower := strings.ToLower(url)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func formatDuration(seconds float64) string {
	if seconds <= 0 {
		return "-"
	}
	d := time.Duration(seconds * float64(time.Second))
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		if s := int(d.Seconds()) % 60; s > 0 {
			return fmt.Sprintf("%dm %ds", int(d.Minutes()), s)
		}
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

func formatTokens(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	}
	if n >= 1000 {
		k := float64(n) / 1000
		if k >= 999.95 {
			return fmt.Sprintf("%.1fM", float64(n)/1000000)
		}
		return fmt.Sprintf("%.1fk", k)
	}
	return fmt.Sprintf("%d", n)
}

// formatCost prints dollars at the precision a person can use: cents
// for anything a person would notice, "<$0.01" below that.
func formatCost(usd float64) string {
	switch {
	case usd <= 0:
		return "$0.00"
	case usd < 0.01:
		return "<$0.01"
	case usd < 100:
		return fmt.Sprintf("$%.2f", usd)
	case usd < 10_000:
		return "$" + formatCount(int(usd+0.5))
	}
	return fmt.Sprintf("$%.1fk", usd/1000)
}

// costText is the one place a session cost becomes words. Unpriced is
// not free: tokens without a pricing row print as unknown, never as $0.
// A session's cost includes the subagents it started.
func (l loc) costText(stats parser.SessionStats) (text, tip string) {
	s := stats.AllIn()
	if a := stats.Agents.CostUSD; a > 0 {
		tip = l.T("cost.agents_share", formatCost(a))
	}
	switch s.CostStatus() {
	case "priced":
		return formatCost(s.CostUSD), tip
	case "partial":
		return formatCost(s.CostUSD) + "+", strings.TrimSpace(tip + " " + l.T("cost.partial", formatTokens(s.UnpricedTokens)))
	case "unpriced":
		return l.T("cost.unknown"), l.T("cost.unpriced")
	}
	return "", ""
}

// formatCount renders 2314 as "2,314".
func formatCount(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	b.WriteString(s[:lead])
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	}
	return fmt.Sprintf("%d B", n)
}

// n prints a counted noun: key_one for 1, key_other otherwise. The
// _other string carries one %s for the number.
func (l loc) n(key string, count int) string {
	if count == 1 {
		return l.T(key + "_one")
	}
	return l.T(key+"_other", formatCount(count))
}

func (l loc) age(t time.Time) string {
	if t.IsZero() {
		return l.T("time.na")
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return l.T("time.just_now")
	case d < time.Hour:
		return l.T("time.age_min", int(d.Minutes()))
	case d < 24*time.Hour:
		return l.T("time.age_hour", int(d.Hours()))
	case d < 7*24*time.Hour:
		return l.T("time.age_day", int(d.Hours()/24))
	}
	return t.Local().Format("2006-01-02")
}

// dayLabel names a calendar day the way a person refers to it.
func (l loc) dayLabel(t time.Time) string {
	if t.IsZero() {
		return l.T("day.undated")
	}
	now := time.Now().Local()
	t = t.Local()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
	switch {
	case day.Equal(today):
		return l.T("day.today")
	case day.Equal(today.AddDate(0, 0, -1)):
		return l.T("day.yesterday")
	case l.Code() != "en":
		return t.Format("2006-01-02")
	case day.Year() == today.Year():
		return t.Format("Monday, Jan 2")
	}
	return t.Format("Mon, Jan 2 2006")
}

// spanText prints a time range without repeating the date, and with the year
// when it is not this one.
func (l loc) spanText(start, end time.Time) string {
	if start.IsZero() {
		return ""
	}
	start, end = start.Local(), end.Local()
	minute := func(t time.Time) string {
		switch {
		case l.Code() != "en":
			return t.Format("2006-01-02 15:04")
		case t.Year() != time.Now().Year():
			return t.Format("Jan 2 2006 15:04")
		}
		return t.Format("Jan 2 15:04")
	}
	if end.IsZero() || end.Before(start) {
		return minute(start)
	}
	if start.YearDay() == end.YearDay() && start.Year() == end.Year() {
		return minute(start) + " - " + end.Format("15:04")
	}
	return minute(start) + " - " + minute(end)
}

func clock(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("15:04")
}

// shortModel drops the vendor prefix and the release date: the part a
// reader compares is "opus-5-6", not "claude-" or "-20260114".
var modelDate = regexp.MustCompile(`-20\d{6}$`)

func shortModel(m string) string {
	if strings.HasPrefix(m, "<") { // "<synthetic>": the harness speaking, not a model
		return ""
	}
	return modelDate.ReplaceAllString(strings.TrimPrefix(m, "claude-"), "")
}

func providerDisplayName(id string) string {
	switch id {
	case "claude-code":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "grok":
		return "Grok"
	case "":
		return "Unknown"
	}
	return id
}

func providerTag(id string) string {
	switch id {
	case "claude-code":
		return "cc"
	case "codex":
		return "cx"
	case "grok":
		return "gx"
	}
	return ""
}

// parseProviderQuery splits a "cx: text" query into its provider
// filter and the text.
func parseProviderQuery(q string) (provider, query string) {
	q = strings.TrimSpace(q)
	prefixes := []struct{ prefix, id string }{
		{"cc:", "claude-code"}, {"claude-code:", "claude-code"}, {"claude:", "claude-code"},
		{"gx:", "grok"}, {"grok:", "grok"},
		{"cx:", "codex"}, {"codex:", "codex"},
	}
	low := strings.ToLower(q)
	for _, p := range prefixes {
		if strings.HasPrefix(low, p.prefix) {
			return p.id, strings.TrimSpace(q[len(p.prefix):])
		}
	}
	return "", q
}

var homePrefix = regexp.MustCompile(`^/(?:Users|home)/[^/]+(/|$)`)

// tildePath shortens a home directory to "~". The session may have been
// recorded on another machine, so the pattern is used, not $HOME.
func tildePath(p string) string {
	return homePrefix.ReplaceAllString(p, "~$1")
}

// relPath shows a path the way the agent working in cwd would.
func relPath(p, cwd string) string {
	if cwd != "" && strings.HasPrefix(p, strings.TrimSuffix(cwd, "/")+"/") {
		return p[len(strings.TrimSuffix(cwd, "/"))+1:]
	}
	return tildePath(p)
}

// splitName divides a path into the segment people say out loud and the
// parent that tells two of the same name apart.
func splitName(p string) (parent, base string) {
	p = strings.TrimSuffix(p, "/")
	base = path.Base(p)
	parent = path.Base(path.Dir(p))
	if parent == "." || parent == "/" {
		parent = ""
	}
	return parent, base
}

func upperFirst(s string) string {
	for _, c := range s {
		return string(unicode.ToUpper(c)) + s[utf8.RuneLen(c):]
	}
	return s
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// clip bounds text to n runes on a word boundary where there is one.
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndexByte(cut, ' '); i > len(cut)*2/3 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]`)

func stripANSI(s string) string {
	if !strings.ContainsRune(s, 0x1b) {
		return s
	}
	return ansiSeq.ReplaceAllString(s, "")
}

func itoa(n int) string { return strconv.Itoa(n) }

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
