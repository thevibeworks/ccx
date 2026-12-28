package accounts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"

	"github.com/thevibeworks/ccx/internal/parser"
)

const (
	orgA, userA = "aaaaaaaa-0000-4000-8000-00000000000a", "a1a1a1a1-0000-4000-8000-00000000000a"
	orgB, userB = "bbbbbbbb-0000-4000-8000-00000000000b", "b1b1b1b1-0000-4000-8000-00000000000b"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// place gives the test a home and a data directory of its own.
func place(t *testing.T) (state, data string) {
	t.Helper()
	home := t.TempDir()
	data = filepath.Join(home, "data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", data)
	t.Setenv("CCTRACE_DATA_DIR", "")
	had := viper.Get("claude_code_home")
	viper.Set("claude_code_home", filepath.Join(home, ".claude"))
	t.Cleanup(func() { viper.Set("claude_code_home", had) })
	return filepath.Join(home, ".claude.json"), data
}

func fresh() *Book {
	shared.Lock()
	shared.book = nil
	shared.Unlock()
	return Load()
}

func loggedIn(org, user, email string) string {
	return fmt.Sprintf(`{"oauthAccount":{"accountUuid":%q,"organizationUuid":%q,"emailAddress":%q,"organizationType":"claude_max","organizationRateLimitTier":"default_claude_max_20x","profileFetchedAt":5}}`, user, org, email)
}

func TestNamesComeFromTheLoginsAndStay(t *testing.T) {
	state, _ := place(t)
	s := &parser.Session{ID: "s1", Accounts: []string{orgA + "/" + userA}}

	if a, ok := fresh().Last(s); !ok || a.Name != "aaaaaaaa" || a.Sure {
		t.Errorf("an account nobody knows = %+v; want the start of its id, not certain", a)
	}
	write(t, state, loggedIn(orgA, userA, "ann@example.com"))
	if a, _ := fresh().Last(s); a.Name != "ann" || a.Plan != "max 20x" {
		t.Errorf("the present login = %+v, want ann, max 20x", a)
	}
	if err := Remember(); err != nil {
		t.Fatal(err)
	}
	write(t, state, loggedIn(orgB, userB, "ben@example.com"))
	if a, _ := fresh().Last(s); a.Name != "ann" {
		t.Errorf("after the next login = %+v, want the name remembered", a)
	}
	if _, ok := fresh().Last(&parser.Session{ID: "old"}); ok {
		t.Error("a session that names no account has none")
	}
}

// Claude Code goes on naming the old account after its credentials are
// replaced. The reply says who paid.
func TestTheReplyBeatsWhatTheClientBelieved(t *testing.T) {
	state, data := place(t)
	write(t, state, loggedIn(orgA, userA, "ann@example.com"))
	write(t, filepath.Join(data, "cctrace", "accounts.json"), `{"`+orgB+"/"+userB+`":{"email":"ben@example.com","plan":"max 5x","at":9}}`)
	run := func(name, text string) {
		write(t, filepath.Join(data, "cctrace", "instances", name+".json"), text)
	}
	run("one", `{"sessionId":"s1","account":"`+orgB+"/"+userA+`"}`) // the user is stale, the organization is not
	run("two", `{"sessions":["s2"],"account":"`+orgB+`","spend":{"`+orgA+"/"+userA+`":{},"`+orgB+`":{}}}`)
	run("relay", `{"sessionId":"s3","account":"@relay.example"}`)
	run("before 0.58", `{"sessionId":"s3"}`)
	run("torn", `{"sessionId":`)
	run("masked", `{"sessionId":"s4","account":"`+orgB+`/b1b1****-0000"}`)
	run("codex", `{"sessionId":"s5","account":"c0dec0de-0000-4000-8000-00000000000c"}`)
	b := fresh()
	claimed := []string{orgA + "/" + userA}
	for id, want := range map[string]string{"s4": "ben", "s5": "c0dec0de"} {
		if a, _ := b.Last(&parser.Session{ID: id}); a.Name != want || !a.Sure {
			t.Errorf("%s = %+v, want %s, certain", id, a, want)
		}
	}

	if a, _ := b.Last(&parser.Session{ID: "s1", Accounts: claimed}); a.Name != "ben" || !a.Sure {
		t.Errorf("charged to ben = %+v", a)
	}
	var names []string
	for _, a := range b.Of(&parser.Session{ID: "s2", Accounts: claimed}) {
		names = append(names, a.Name)
	}
	if strings.Join(names, " ") != "ann ben" {
		t.Errorf("a run that changed accounts = %v, want both, the newest last", names)
	}
	if a, _ := b.Last(&parser.Session{ID: "s3", Accounts: claimed}); a.Name != "ann" || a.Sure {
		t.Errorf("a run that names no account = %+v, want the client's word, not certain", a)
	}
}

// Two people of one team: what one spent is not shown as the other's.
func TestAColleagueIsNotTheOneWeKnow(t *testing.T) {
	b := &Book{who: map[string]Identity{orgA + "/" + userA: {Email: "ann@example.com"}}}
	if a := b.card(orgA+"/"+userB, false); a.Name != "b1b1b1b1" || a.Email != "" {
		t.Errorf("the client named a user we never saw = %+v, want the start of their id", a)
	}
	if a := b.card(orgA+"/"+userB, true); a.Name != "ann" {
		t.Errorf("a reply charged the organization = %+v, want its one known member", a)
	}
}

func TestTwoAccountsNeverReadTheSame(t *testing.T) {
	b := &Book{who: map[string]Identity{
		orgA + "/" + userA: {Email: "ann@example.com", Plan: "max 20x"},
		orgB + "/" + userA: {Email: "ann@example.com", Plan: "team"},
	}}
	if x, y := b.card(orgA+"/"+userA, true).Name, b.card(orgB+"/"+userA, true).Name; x != "ann max 20x" || y != "ann team" {
		t.Errorf("one login in two organizations = %q, %q", x, y)
	}
	b.who[orgB+"/"+userA] = Identity{Email: "ann@example.com", Plan: "max 20x"}
	if x, y := b.card(orgA+"/"+userA, true).Name, b.card(orgB+"/"+userA, true).Name; x != "ann aaaaaaaa" || y != "ann bbbbbbbb" {
		t.Errorf("one login in two organizations on one plan = %q, %q", x, y)
	}
	b.who[orgB+"/"+userA] = Identity{Email: "ann@other.example"}
	if x, y := b.card(orgA+"/"+userA, true).Name, b.card(orgB+"/"+userA, true).Name; x != "ann@example.com" || y != "ann@other.example" {
		t.Errorf("two people called ann = %q, %q", x, y)
	}
	a := Account{ID: orgA, Name: "ann", Email: "ann@example.com"}
	if !a.Is("ANN") || !a.Is("aaaa") || !a.Is("ann@example.com") || a.Is("aaa") || a.Is("") || a.Is("an") {
		t.Error("an account goes by its name, its email and the start of its id")
	}
}

// "Certain" is a promise: it is made only where the record holds it.
func TestWhenTheChargeIsNotCertain(t *testing.T) {
	_, data := place(t)
	annKey, benKey := orgA+"/"+userA, orgB+"/"+userB
	write(t, filepath.Join(data, "cctrace", "accounts.json"), `{"`+annKey+`":{"email":"ann@example.com","at":1},"`+benKey+`":{"email":"ben@example.com","at":1}}`)
	run := func(file, start, end, rest string) {
		write(t, filepath.Join(data, "cctrace", "instances", file+".json"), `{"startedAt":"2026-12-28T`+start+`:00Z","endedAt":"2026-12-28T`+end+`:00Z",`+rest+`}`)
	}
	// Resumed on another account. The file names say nothing about the order.
	run("b-first", "08:00", "09:00", `"sessionId":"resumed","account":"`+annKey+`"`)
	run("a-second", "10:00", "11:00", `"sessionId":"resumed","account":"`+benKey+`"`)
	// One run, two sessions, two accounts: whose was which?
	run("c", "08:00", "12:00", `"sessions":["one","two"],"account":"`+benKey+`","spend":{"`+annKey+`":{},"`+benKey+`":{}}`)
	run("d", "08:00", "09:00", `"sessionId":"later","account":"`+annKey+`"`)
	b := fresh()
	at := func(clock string) time.Time {
		when, err := time.Parse(time.RFC3339, "2026-12-28T"+clock+":00Z")
		if err != nil {
			t.Fatal(err)
		}
		return when
	}
	for _, c := range []struct {
		name string
		s    parser.Session
		want string
		sure bool
	}{
		{"resumed on another account", parser.Session{ID: "resumed", EndTime: at("11:00")}, "ben", true},
		{"one of two in a run that changed", parser.Session{ID: "one", EndTime: at("09:00"), Accounts: []string{annKey}}, "ann", false},
		{"the same, and the client says nothing", parser.Session{ID: "two", EndTime: at("11:00")}, "ben", false},
		{"it went on without cctrace, as another", parser.Session{ID: "later", EndTime: at("20:00"), Accounts: []string{annKey, benKey}}, "ben", false},
		{"it went on without cctrace, as the same", parser.Session{ID: "later", EndTime: at("20:00"), Accounts: []string{annKey}}, "ann", true},
	} {
		if a, _ := b.Last(&c.s); a.Name != c.want || a.Sure != c.sure {
			t.Errorf("%s = %s, certain %v; want %s, %v", c.name, a.Name, a.Sure, c.want, c.sure)
		}
	}
	// What is no id is no account, and never a reason to fail.
	for _, odd := range []string{"", "/", "x/y", "@relay.example", "/" + userA} {
		if a, ok := b.Last(&parser.Session{ID: "odd", Accounts: []string{odd}}); ok {
			t.Errorf("%q = %+v, want none", odd, a)
		}
	}
}
