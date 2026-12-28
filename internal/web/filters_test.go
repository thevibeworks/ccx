package web

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/thevibeworks/ccx/internal/parser"
)

const (
	annKey = "aaaaaaaa-0000-4000-8000-00000000000a/a1a1a1a1-0000-4000-8000-00000000000a"
	benKey = "bbbbbbbb-0000-4000-8000-00000000000b/b1b1b1b1-0000-4000-8000-00000000000b"
)

// team is a store with two accounts in two workspaces: one agent at work, one
// waiting for an answer, one finished a moment ago, one long ago.
func team(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("CCTRACE_DATA_DIR", filepath.Join(home, "cctrace"))
	had := viper.Get("claude_code_home")
	viper.Set("claude_code_home", filepath.Join(home, ".claude"))
	t.Cleanup(func() { viper.Set("claude_code_home", had) })
	put := func(path, text string) {
		t.Helper()
		path = filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put("cctrace/accounts.json", `{"`+annKey+`":{"email":"ann@example.com","plan":"max 20x","at":1},"`+benKey+`":{"email":"ben@example.com","plan":"team","at":1}}`)
	session := func(where, id, account string, ago time.Duration, end string) {
		at := time.Now().Add(-ago).UTC().Format(time.RFC3339)
		org, user, _ := strings.Cut(account, "/")
		text := fmt.Sprintf(`{"type":"session-owner","organizationUuid":%q,"accountUuid":%q}`+"\n", org, user)
		text += fmt.Sprintf(`{"type":"user","timestamp":%q,"uuid":"u","cwd":%q,"message":{"content":"ask of %s"}}`+"\n", at, "/work/"+where, id)
		text += fmt.Sprintf(`{"type":"assistant","timestamp":%q,"uuid":"a","parentUuid":"u","message":{"id":"r","model":"claude-opus-5-6",%s,"usage":{"input_tokens":1000,"output_tokens":100000,"cache_creation_input_tokens":100000,"cache_creation":{"ephemeral_1h_input_tokens":100000}}}}`+"\n", at, end)
		put(".claude/projects/-work-"+where+"/"+id+".jsonl", text)
	}
	const (
		building = `"stop_reason":"tool_use","content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"make"}}]`
		asking   = `"stop_reason":"tool_use","content":[{"type":"tool_use","id":"t","name":"AskUserQuestion","input":{}}]`
		said     = `"stop_reason":"end_turn","content":[{"type":"text","text":"Done."}]`
	)
	session("app", "building", annKey, 5*time.Minute, building)
	session("app", "finished", annKey, 10*time.Second, said)
	session("lib", "asking", benKey, 3*time.Hour, asking)
	session("lib", "left", benKey, 90*24*time.Hour, asking)
	setTestBackend(filepath.Join(home, ".claude"))
	lib.get(-1)
}

var chipForm = regexp.MustCompile(`(?s)<a class="chip[^"]*" href="([^"]*)"([^>]*)>(.*?)</a>`)

// chipsOf reads the filters of a page: label, count or money, whether chosen.
func chipsOf(body string) map[string]struct {
	href, n string
	on      bool
} {
	out := map[string]struct {
		href, n string
		on      bool
	}{}
	for _, m := range chipForm.FindAllStringSubmatch(body, -1) {
		text := strings.Fields(anyTag.ReplaceAllString(m[3], " "))
		if len(text) > 1 {
			out[text[0]] = struct {
				href, n string
				on      bool
			}{strings.ReplaceAll(m[1], "&amp;", "&"), text[len(text)-1], strings.Contains(m[2], "aria-current")}
		}
	}
	return out
}

func rowsOf(body string) int { return strings.Count(body, `<article class="row"`) }

// The number on a chip is the number of rows a press on it shows, whatever
// else is chosen.
func TestFilters_ACountIsAPromise(t *testing.T) {
	team(t)
	for _, page := range []string{"/", "/sessions?live=1", "/sessions?acct=ben", "/project/-work-app", "/sessions?acct=ann&project=-work-lib", "/sessions?since=today&q=ask"} {
		for label, c := range chipsOf(must(t, page)) {
			if strings.HasPrefix(c.n, "$") || c.on {
				continue
			}
			if got := rowsOf(must(t, c.href)); fmt.Sprint(got) != c.n {
				t.Errorf("on %s, %q says %s and shows %d rows (%s)", page, label, c.n, got, c.href)
			}
		}
	}
}

func TestFilters_PressAndPressAgain(t *testing.T) {
	team(t)
	chips := chipsOf(must(t, "/"))
	if c := chips["app"]; c.href != "/project/-work-app" || c.n != "2" || c.on || !chips["All"].on {
		t.Errorf("nothing chosen: app = %+v, All = %+v", c, chips["All"])
	}
	body := must(t, "/project/-work-app")
	chips = chipsOf(body)
	if c := chips["app"]; !c.on || c.href != "/sessions" {
		t.Errorf("chosen, a second press shows all again: %+v", c)
	}
	if !strings.Contains(body, `data-add="/sessions?project=-work-app&amp;project=-work-lib"`) {
		t.Error("Shift adds a second workspace")
	}
	if got := rowsOf(must(t, "/sessions?project=-work-app&project=-work-lib")); got != 4 {
		t.Errorf("two workspaces show %d rows, want either's: 4", got)
	}
	// Chosen, and emptied by another kind: it stays where it can be pressed.
	if c, ok := chipsOf(must(t, "/sessions?acct=ben&project=-work-app"))["app"]; !ok || !c.on || c.n != "0" {
		t.Errorf("a chosen workspace without a session = %+v, %v", c, ok)
	}
}

func TestSessions_StateIsReadFromTheRecord(t *testing.T) {
	team(t)
	body := must(t, "/sessions?live=1")
	if rowsOf(body) != 2 || strings.Contains(body, `data-id="finished"`) || strings.Contains(body, `data-id="left"`) {
		t.Error("live is what works or asks: not a turn that ended ten seconds ago, nor a question from last season")
	}
	row := func(id string) string {
		_, after, _ := strings.Cut(body, `data-id="`+id+`"`)
		row, _, _ := strings.Cut(after, "</article>")
		return row
	}
	if r := row("asking"); !strings.Contains(r, "key on asking") || !strings.Contains(r, "state: asks you") {
		t.Error("a session that waits for the human has their color")
	}
	if strip, _, _ := strings.Cut(must(t, "/"), `id="rows"`); strings.Count(strip, "key on asking") != 1 {
		t.Error("the strip says in which workspace something waits")
	}
	if r := row("building"); !strings.Contains(r, "cursor-cell") || !strings.Contains(r, "state: Bash") {
		t.Error("five minutes into a command, an agent is at work")
	}
}

func TestSessions_SayWhoseAccount(t *testing.T) {
	team(t)
	body := must(t, "/")
	if !strings.Contains(body, `named by: Claude Code">ann<small>?</small>`) {
		t.Error("an account that only the client named is marked")
	}
	if c := chipsOf(body)["ann"]; c.href != "/sessions?acct=ann" || c.n != "$5.61" {
		t.Errorf("ann = %+v; want what her two sessions cost", c)
	}
	if !strings.Contains(body, "app: ") || !strings.Contains(body, "not confirmed: 2 of 2") {
		t.Error("the account's tip says on what, and how sure that is")
	}
	if b := must(t, "/sessions?group=account"); strings.Count(b, `class="group-head"`) != 2 || !strings.Contains(b, `<h2 class="group-head">ben`) {
		t.Error("the list can be read account by account")
	}
}

// A file is passed on. It names no account, whoever named it to ccx, and
// nothing of another session.
func TestExport_IsAboutItsSessionOnly(t *testing.T) {
	team(t)
	run := filepath.Join(os.Getenv("CCTRACE_DATA_DIR"), "instances", "r.json")
	if err := os.MkdirAll(filepath.Dir(run), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(run, []byte(`{"sessionId":"finished","account":"`+annKey+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Another data directory by name, so that the book is read again.
	t.Setenv("CCTRACE_DATA_DIR", os.Getenv("CCTRACE_DATA_DIR")+"/")
	if page := must(t, "/session/-work-app/finished"); !strings.Contains(page, "named by: the reply") {
		t.Fatal("the fixture's session has a certain account on its page")
	}
	for _, id := range []string{"building", "finished"} {
		for _, form := range []string{"html", "json", "md", "json&redact=0", "html&redact=0"} {
			_, export := fetch(t, "/api/export/-work-app/"+id+"?format="+form)
			if !strings.Contains(export, "ask of "+id) {
				t.Errorf("%s as %s: not the session", id, form)
			}
			for _, leak := range []string{">ann", "ann?", "max 20x", "named by: ", annKey[:8], annKey[37:45]} {
				if strings.Contains(export, leak) {
					t.Errorf("%s as %s names the account: %q", id, form, leak)
				}
			}
		}
	}

	parent := lib.get(0).lookup("", "asking")
	if len(parent) != 1 {
		t.Fatal("no parent in the fixture")
	}
	parent[0].Session.Title = "Use " + "ghp_" + strings.Repeat("a1B2", 9)
	child := &parser.Session{ID: "child", ParentID: "asking", Provider: "claude-code"}
	var file strings.Builder
	if err := exportHTML(&file, defaultLoc(), "-work-lib", child, ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(file.String(), "ghp_") {
		t.Error("a helper's file has the title of the session that started it")
	}
}

func TestFilters_AChosenAccountStays(t *testing.T) {
	team(t)
	for _, page := range []string{"/sessions?acct=ann&project=-work-lib", "/sessions?acct=ann&provider=codex", "/sessions?acct=ann&q=nothing+has+this"} {
		if c, ok := chipsOf(must(t, page))["ann"]; !ok || !c.on || c.n != "$0.00" || strings.Contains(c.href, "acct=") {
			t.Errorf("%s: ann = %+v, %v; want the chip, pressed, and a way out", page, c, ok)
		}
	}
}

// Under a day stands what the day cost, not what its sessions cost in all.
func TestDays_CostWhatWasSpentOnThem(t *testing.T) {
	team(t)
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	long, short := &parser.Session{ID: "long", EndTime: now}, &parser.Session{ID: "short", EndTime: today.Add(-time.Hour)}
	long.Spent.Add(today.Add(-2*time.Hour), 40)
	long.Spent.Add(today, 3)
	short.Spent.Add(today.Add(-time.Hour), 5)
	entries := []sessionEntry{{Session: long}, {Session: short}}
	by := spentByDay(entries, defaultLoc().group(entries, "day", 0))
	if a, b := by[today.Format(time.DateOnly)], by[today.AddDate(0, 0, -1).Format(time.DateOnly)]; a != 3 || b != 45 {
		t.Errorf("today $%v, yesterday $%v; want $3 and $45", a, b)
	}
}

// Beside the title: what goes on, and how long the prompt stays cached.
func TestStatus_SaysWhatGoesOnAndHowLongTheCacheHolds(t *testing.T) {
	team(t)
	body := must(t, "/session/-work-app/building")
	for _, want := range []string{
		`<i class="cursor-cell"></i>Bash <b class="num" data-since="`,
		`data-until="`, "prompt: 201.0k", "sent now: $0.04", "after: $1.61",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("a working session is missing %q", want)
		}
	}
	if s := must(t, "/api/status/-work-lib/asking"); !strings.Contains(s, "asks you") || strings.Contains(s, "data-until") {
		t.Errorf("three hours later the question stands and the cache is gone: %s", s)
	}
	if s := must(t, "/api/status/-work-app/finished"); strings.Contains(s, "live-word") || !strings.Contains(s, "data-until") {
		t.Errorf("a finished turn leaves a warm cache and no work: %s", s)
	}
}

func TestCacheOf_FollowsTheLastRequest(t *testing.T) {
	now := time.Now()
	turn := func(ago time.Duration, u parser.MessageUsage) []*parser.Message {
		return []*parser.Message{
			{Kind: parser.KindUserPrompt, Timestamp: now.Add(-ago - time.Minute)},
			{Kind: parser.KindAssistant, Model: "claude-opus-5-6", Timestamp: now.Add(-ago), Usage: &u},
		}
	}
	hour, five := parser.MessageUsage{CacheCreateTokens: 10, CacheCreate1hTokens: 10}, parser.MessageUsage{CacheCreateTokens: 10}
	read := parser.MessageUsage{CacheReadTokens: 10}
	left := func(provider string, messages ...[]*parser.Message) time.Duration {
		s := &parser.Session{Provider: provider}
		for _, m := range messages {
			s.RootMessages = append(s.RootMessages, m...)
		}
		c := defaultLoc().cacheOf(s, now)
		if c.Until == 0 {
			return 0
		}
		return time.Unix(c.Until, 0).Sub(now).Round(time.Minute)
	}
	for _, c := range []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"from when the request left", left("claude-code", turn(9*time.Minute, hour)), 50 * time.Minute},
		{"a read renews it", left("claude-code", turn(50*time.Minute, hour), turn(time.Minute, read)), 58 * time.Minute},
		{"the shorter lifetime", left("claude-code", turn(time.Minute, five)), 3 * time.Minute},
		{"gone", left("claude-code", turn(time.Hour, hour)), 0},
		{"no cache used", left("claude-code", turn(0, parser.MessageUsage{InputTokens: 5})), 0},
		{"a provider that does not say", left("codex", turn(0, read)), 0},
	} {
		if c.got != c.want {
			t.Errorf("%s: %v left, want %v", c.name, c.got, c.want)
		}
	}
}

// A tip is a name, a figure and a few rows. Prose belongs on a page.
func TestTips_AreNotStories(t *testing.T) {
	team(t)
	title := regexp.MustCompile(`title="([^"]*)"`)
	for _, page := range []string{"/", "/session/-work-app/building", "/api/details/-work-app/building", "/settings", "/memory"} {
		for _, m := range title.FindAllStringSubmatch(must(t, page), -1) {
			lines := strings.Split(m[1], "\n")
			rows := 0
			for _, line := range lines {
				if len([]rune(line)) > 110 {
					t.Errorf("%s: a line of %d characters: %q", page, len([]rune(line)), line)
				}
				if line != "---" && !strings.HasPrefix(line, "&gt; ") {
					rows++
				}
			}
			if rows > 7 { // the name and six
				t.Errorf("%s: %d rows: %q", page, rows, m[1])
			}
		}
	}
}
