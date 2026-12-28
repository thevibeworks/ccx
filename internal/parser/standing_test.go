package parser

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// both reads a transcript with both parsers: a list and a page must agree.
func both(t *testing.T, lines ...string) [2]*Session {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "s.jsonl")
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	quick := quickParseListableSession(file, "s.jsonl", dir)
	full, err := ParseSession(file)
	if err != nil || quick == nil {
		t.Fatalf("quick = %v, full: %v", quick, err)
	}
	return [2]*Session{quick, full}
}

func TestStanding_IsWhatTheLastRecordsSay(t *testing.T) {
	user := func(content string) string {
		return `{"type":"user","uuid":"u","timestamp":"2026-12-28T10:00:00Z","message":{"content":` + content + `}}`
	}
	agent := func(stop, content string) string {
		return `{"type":"assistant","uuid":"a","timestamp":"2026-12-28T10:00:05Z","message":{"id":"r","stop_reason":` + stop + `,"content":[` + content + `]}}`
	}
	system := func(subtype string) string {
		return `{"type":"system","subtype":"` + subtype + `","uuid":"y","timestamp":"2026-12-28T10:00:07Z","content":"x"}`
	}
	note := func(text string) string {
		return `{"type":"user","isMeta":true,"uuid":"n","timestamp":"2026-12-28T10:00:08Z","message":{"content":"` + text + `"}}`
	}
	command := func(name string) string { return user(`"<command-name>` + name + `</command-name>"`) }
	const (
		text  = `{"type":"text","text":"Well."}`
		build = `{"type":"tool_use","id":"t1","name":"Bash","input":{}}`
		read  = `{"type":"tool_use","id":"t2","name":"Read","input":{}}`
		ask   = `{"type":"tool_use","id":"t3","name":"AskUserQuestion","input":{}}`
	)
	result := func(id string) string {
		return user(`[{"type":"tool_result","tool_use_id":"` + id + `","content":"ok"}]`)
	}
	side := `{"type":"assistant","uuid":"s","isSidechain":true,"timestamp":"2026-12-28T10:00:09Z","message":{"stop_reason":"end_turn","content":[` + text + `]}}`
	prompt := user(`"do it"`)
	for _, c := range []struct {
		name  string
		lines []string
		state State
		doing string
	}{
		{"a prompt", []string{prompt}, StateWorking, ""},
		{"a call", []string{prompt, agent(`"tool_use"`, build)}, StateWorking, "Bash"},
		{"two calls, one back", []string{prompt, agent(`"tool_use"`, build+","+read), result("t1")}, StateWorking, "Read"},
		{"the result", []string{prompt, agent(`"tool_use"`, build), result("t1")}, StateWorking, ""},
		{"a question", []string{prompt, agent(`"tool_use"`, ask)}, StateAsking, "AskUserQuestion"},
		{"the answer", []string{prompt, agent(`"tool_use"`, ask), result("t3")}, StateWorking, ""},
		{"words, still writing", []string{prompt, agent(`null`, text)}, StateWorking, ""},
		{"the last words", []string{prompt, agent(`"end_turn"`, text)}, StateDone, ""},
		{"out of tokens", []string{prompt, agent(`"max_tokens"`, text)}, StateDone, ""},
		{"stopped in a call", []string{prompt, agent(`"tool_use"`, build), user(`"[Request interrupted by user for tool use]"`)}, StateDone, ""},
		{"the next prompt drops a call that never came back", []string{prompt, agent(`"tool_use"`, build), prompt}, StateWorking, ""},
		{"leaving", []string{prompt, agent(`"end_turn"`, text), user(`"<command-name>/exit</command-name>"`), user(`"<local-command-stdout>Bye!</local-command-stdout>"`)}, StateDone, ""},
		{"a command of the human's own", []string{prompt, agent(`"end_turn"`, text), user(`"<bash-input>ls</bash-input>"`), user(`"<bash-stdout>x</bash-stdout>"`)}, StateDone, ""},
		{"/usage at rest", []string{prompt, agent(`"end_turn"`, text), command("/usage"), system("local_command")}, StateDone, ""},
		{"/model at rest", []string{prompt, agent(`"end_turn"`, text), note("<local-command-caveat>c</local-command-caveat>"), command("/model"), user(`"<local-command-stdout>set</local-command-stdout>"`)}, StateDone, ""},
		{"/context, which leaves the agent a note", []string{prompt, agent(`"end_turn"`, text), command("/context"), system("local_command"), note("Context usage")}, StateDone, ""},
		{"/usage in the middle of a call", []string{prompt, agent(`"tool_use"`, build), command("/usage"), system("local_command")}, StateWorking, "Bash"},
		{"/usage while it asks", []string{prompt, agent(`"tool_use"`, ask), system("local_command"), system("local_command")}, StateAsking, "AskUserQuestion"},
		{"a command that is work", []string{prompt, agent(`"end_turn"`, text), command("/review"), note("Review the change")}, StateWorking, ""},
		{"a hook sends it on", []string{prompt, agent(`"end_turn"`, text), note("Stop hook feedback")}, StateWorking, ""},
		{"the end of a turn", []string{prompt, agent(`null`, text), system("turn_duration")}, StateDone, ""},
		{"a background task came back", []string{prompt, agent(`"end_turn"`, text), user(`"<task-notification>done</task-notification>"`)}, StateWorking, ""},
		{"a subagent's end is not the session's", []string{prompt, agent(`"tool_use"`, build), side}, StateWorking, "Bash"},
	} {
		for i, s := range both(t, c.lines...) {
			if s.State != c.state || s.Doing != c.doing {
				t.Errorf("%s, parser %d: %q %q, want %q %q", c.name, i, s.State, s.Doing, c.state, c.doing)
			}
		}
	}
}

func TestLive_IsNotTheAgeOfTheFile(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name         string
		s            Session
		work, asking bool
	}{
		{"nine minutes into a build", Session{State: StateWorking, EndTime: now.Add(-9 * time.Minute)}, true, false},
		{"silent since", Session{State: StateWorking, EndTime: now.Add(-11 * time.Minute)}, false, false},
		{"finished a second ago", Session{State: StateDone, EndTime: now}, false, false},
		{"finished, and a subagent goes on", Session{State: StateDone, EndTime: now.Add(-time.Hour), AgentsAt: now}, true, false},
		{"asked last night", Session{State: StateAsking, EndTime: now.Add(-9 * time.Hour)}, false, true},
		{"asked last month", Session{State: StateAsking, EndTime: now.AddDate(0, -1, 0)}, false, false},
		{"a record that does not say", Session{EndTime: now.Add(-time.Minute)}, true, false},
		{"and is older", Session{EndTime: now.Add(-3 * time.Minute)}, false, false},
	} {
		if c.s.AtWork(now) != c.work || c.s.Asking(now) != c.asking || c.s.Live(now) != (c.work || c.asking) {
			t.Errorf("%s: at work %v, asking %v", c.name, c.s.AtWork(now), c.s.Asking(now))
		}
	}
}

func TestAccounts_AreTheOnesRecorded(t *testing.T) {
	owner := func(org, user string) string {
		return `{"type":"session-owner","organizationUuid":"` + org + `","accountUuid":"` + user + `"}`
	}
	const prompt = `{"type":"user","uuid":"u","timestamp":"2026-12-28T10:00:00Z","message":{"content":"x"}}`
	for i, s := range both(t, owner("o1", "u1"), prompt, owner("o1", "u1"), owner("o2", "u2"), owner("o1", "u1"), owner("", "u3")) {
		if got := strings.Join(s.Accounts, " "); got != "o2/u2 o1/u1" {
			t.Errorf("parser %d: %q, want each once and the present one last", i, got)
		}
	}
}

func TestPrices_FastModeAndTheVendorsOwnList(t *testing.T) {
	t.Cleanup(func() { SetPriceCatalog("") })
	cost := func(model, speed string) (float64, bool) {
		u := priceUsage(&MessageUsage{InputTokens: 1e6, Speed: speed}, model)
		return u.CostUSD, u.Priced
	}
	for _, c := range []struct {
		model, speed string
		want         float64
		priced       bool
	}{
		{"claude-opus-5-6", "", 4, true},
		{"claude-opus-5-6", "standard", 4, true},
		{"claude-opus-5-6", "fast", 8, true},
		{"gpt-6.3-astra", "priority", 8 * 2 * 2, true}, // a long request, and fast
		{"gpt-5.5", "priority", 0, false},              // which this model has no price for
		{"claude-sonnet-5-6", "fast", 0, false},        // the vendor has no such price
		{"claude-opus-5-6", "warp", 0, false},
	} {
		if got, priced := cost(c.model, c.speed); got != c.want || priced != c.priced {
			t.Errorf("%s %q = $%v, %v; want $%v, %v", c.model, c.speed, got, priced, c.want, c.priced)
		}
	}

	if warm, _, _ := PromptCost("claude-opus-5-6", "", 1e6, time.Hour); warm != 0.2 {
		t.Errorf("the next prompt = $%v, want $0.20", warm)
	}
	if warm, _, _ := PromptCost("claude-opus-5-6", "fast", 1e6, time.Hour); warm != 0.4 {
		t.Errorf("the next prompt in fast mode = $%v, want twice that", warm)
	}

	file := filepath.Join(t.TempDir(), ".claude.json")
	list := func(day string) {
		at, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		row := func(in, out, more string) string {
			return `{"inputTokens":` + in + `,"outputTokens":` + out + `,"promptCacheWriteTokens":1,"promptCacheWrite1hTokens":2,"promptCacheReadTokens":0.1` + more + `}`
		}
		text := `{"additionalModelOptionsAnsweredAt":` + itoa(at.UnixMilli()) + `,"additionalModelCostsCache":{` +
			`"claude-opus-5-6":` + row("3", "15", "") + `,` +
			`"claude-opus-9-20270101":` + row("6", "30", `,"fast":{"inputTokens":12,"outputTokens":60}`) + `,` +
			`"claude-haiku-9":` + row("0.1", "0.5", `,"longPrompt":{"abovePromptTokens":1000,"inputTokens":0.5,"outputTokens":2.5}`) + `,` +
			`"claude-half-9":{"inputTokens":1},"gpt-9":` + row("1", "1", "") + `}}`
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list("2020-01-01") // older than the table: it knows only what the table does not
	SetPriceCatalog("", file)
	if got, _ := cost("claude-opus-5-6", ""); got != 4 {
		t.Errorf("an old list replaced a newer row: $%v", got)
	}
	if got, _ := cost("claude-opus-9", "fast"); got != 12 || PriceDay("claude-opus-9") != "2020-01-01" {
		t.Errorf("a new model = $%v of %q", got, PriceDay("claude-opus-9"))
	}
	if got, _ := cost("claude-haiku-9", ""); got != 0.5 {
		t.Errorf("a long prompt = $%v, want the price for long ones", got)
	}
	for _, name := range []string{"claude-half-9", "gpt-9"} {
		if _, priced := cost(name, ""); priced {
			t.Errorf("%s has a price; want none from half a row or another vendor's", name)
		}
	}
	list("2099-01-01")
	ReloadPrices()
	if got, _ := cost("claude-opus-5-6", ""); got != 3 || PriceSource("claude-opus-5-6") != PriceFromVendor || PriceDay("claude-opus-5-6") != "2099-01-01" {
		t.Errorf("a newer list = $%v, %v of %q; want the vendor's $3", got, PriceSource("claude-opus-5-6"), PriceDay("claude-opus-5-6"))
	}
	if got, _ := cost("claude-opus-5-5", ""); got != 4 {
		t.Errorf("a model the list leaves out = $%v, want the table's", got)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Two days of work are not what the second day cost.
func TestSpending_IsKnownByDay(t *testing.T) {
	say := func(id, at string, out int) string {
		return `{"type":"assistant","uuid":"` + id + `","timestamp":"` + at + `","message":{"id":"` + id + `","model":"claude-opus-5-6","stop_reason":"end_turn","content":[],"usage":{"output_tokens":` + itoa(int64(out)) + `}}}`
	}
	dir := t.TempDir()
	put := func(name string, lines ...string) string {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	// $20 per million: 1, 2 and 4 dollars, the last by a subagent.
	put("s.jsonl", `{"type":"user","uuid":"u","timestamp":"2026-02-01T10:00:00Z","message":{"content":"go"}}`,
		say("a", "2026-02-01T22:59:59Z", 50_000), say("b", "2026-02-01T23:00:00Z", 100_000))
	put("s/subagents/agent-x.jsonl", say("c", "2026-02-02T09:00:00Z", 200_000))
	sessions, err := DiscoverProjectSessions(dir)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v, %v", sessions, err)
	}
	s := sessions[0]
	zone := time.FixedZone("UTC+1", 3600) // its midnight is 23:00 UTC
	first := time.Date(2026, 2, 1, 0, 0, 0, 0, zone)
	next := first.AddDate(0, 0, 1)
	if a, b := s.Spent.Between(first, next), s.Spent.Between(next, next.AddDate(0, 0, 1)); a != 1 || b != 6 {
		t.Errorf("by day = $%v and $%v, want $1 and $6", a, b)
	}
	days := map[string]float64{}
	s.Spent.ByDay(next, days)
	if len(days) != 1 || days["2026-02-02"] != 6 {
		t.Errorf("since the second midnight = %v", days)
	}
	if all := s.Stats.AllIn().CostUSD; all != 7 {
		t.Errorf("in all = $%v, want $7", all)
	}
}
