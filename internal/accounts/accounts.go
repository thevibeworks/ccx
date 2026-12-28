// Package accounts says whose quota a session spent and who that is. Nobody
// is asked and nothing is configured.
//
// Who was charged: cctrace reads it off the provider's own replies, and what
// it saw is certain. Without it there is what Claude Code recorded about
// itself (parser.Session.Accounts). That goes stale when credentials are
// changed under a running login: of 143 sessions that could be compared,
// 10 named an account that was not the one charged. So an account that only
// the client named is never shown as if it were certain.
//
// Who that is: Claude Code keeps the profile of its login in its state file,
// and cctrace keeps the ones it saw. ccx remembers each, so an account still
// has its name after the next login.
package accounts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/parser"
)

// Identity is who an account is, as its provider last said. The key it is
// kept under is "<organization>/<user>" for Claude; cctrace uses the same.
type Identity struct {
	Email string `json:"email"`
	Plan  string `json:"plan"`
	At    int64  `json:"at"` // milliseconds
}

// Account is one account as a person sees it.
type Account struct {
	ID    string // the same for every key of one account
	Name  string // the part of the email before the @, or the start of the id
	Email string
	Plan  string
	Sure  bool // the provider's reply named it, not only the client
}

// Book is everything known about accounts at one moment. It is not changed
// after Load, so requests can share it.
type Book struct {
	who     map[string]Identity
	charged map[string]charge // by session id
}

// charge is what cctrace saw of one session.
type charge struct {
	keys  []string  // the accounts on its replies, the newest last
	until time.Time // when cctrace stopped watching; zero while it does
	// A run can hold several sessions, after /clear or with a nested
	// `claude -p`, and can change accounts. Which session spent which is
	// then not recorded.
	mixed bool
}

func path() string { return filepath.Join(config.DataDir(), "accounts.json") }

func cctraceDir() string { return filepath.Dir(config.PriceCatalogPath()) }

// --- Loading ---

var shared struct {
	sync.Mutex
	book  *Book
	stamp string
	at    time.Time
	runs  map[string]runEntry // cctrace's registry, by file
}

type runEntry struct {
	mtime time.Time
	run   tracedRun
}

// tracedRun is what ccx reads of a run in cctrace's registry. Runs from
// before cctrace 0.58 name no account.
type tracedRun struct {
	StartedAt time.Time                  `json:"startedAt"`
	EndedAt   time.Time                  `json:"endedAt"`
	SessionID string                     `json:"sessionId"`
	Sessions  []string                   `json:"sessions"`
	Account   string                     `json:"account"`
	Spend     map[string]json.RawMessage `json:"spend"`
}

const goodFor = 5 * time.Second

// Load returns the book, reading only what changed since the last time.
func Load() *Book {
	shared.Lock()
	defer shared.Unlock()
	stamp := path() + cctraceDir()
	if shared.book != nil && shared.stamp == stamp && time.Since(shared.at) < goodFor {
		return shared.book
	}
	if shared.stamp != stamp {
		shared.runs = nil
	}
	b := &Book{who: map[string]Identity{}, charged: map[string]charge{}}
	for _, file := range []string{filepath.Join(cctraceDir(), "accounts.json"), path()} {
		for key, id := range read(file) {
			if had, ok := b.who[key]; !ok || id.At > had.At {
				b.who[key] = id
			}
		}
	}
	if key, id := login(); key != "" {
		b.who[key] = id
	}
	b.readRuns()
	shared.book, shared.stamp, shared.at = b, stamp, time.Now()
	return b
}

func (b *Book) readRuns() {
	files, _ := filepath.Glob(filepath.Join(cctraceDir(), "instances", "*.json"))
	now := make(map[string]runEntry, len(files))
	var runs []tracedRun
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			continue
		}
		e, had := shared.runs[file]
		if !had || !e.mtime.Equal(info.ModTime()) {
			e = runEntry{mtime: info.ModTime()}
			if data, err := os.ReadFile(file); err != nil || json.Unmarshal(data, &e.run) != nil {
				e.run = tracedRun{}
			}
		}
		now[file] = e
		if account(e.run.Account) != "" {
			runs = append(runs, e.run)
		}
	}
	shared.runs = now

	// A session can go on in a later run, on another account.
	slices.SortStableFunc(runs, func(x, y tracedRun) int { return x.StartedAt.Compare(y.StartedAt) })
	for _, run := range runs {
		var keys []string
		last := account(run.Account)
		for key := range run.Spend {
			if key = account(key); key != "" && key != last {
				keys = append(keys, key)
			}
		}
		slices.Sort(keys)
		keys = append(slices.Compact(keys), last)
		held := map[string]bool{}
		for _, id := range append([]string{run.SessionID}, run.Sessions...) {
			if id != "" {
				held[id] = true
			}
		}
		for id := range held {
			c := b.charged[id]
			for _, key := range keys {
				c.keys = append(slices.DeleteFunc(c.keys, func(k string) bool { return k == key }), key)
			}
			c.until = run.EndedAt
			c.mixed = c.mixed || len(held) > 1 && len(keys) > 1
			b.charged[id] = c
		}
	}
}

// sure reports whether what cctrace saw still answers for the whole session.
// It does not when the session went on without cctrace and the client named
// another organization there.
func (c charge) sure(s *parser.Session, claimed []string) bool {
	if len(c.keys) == 0 || c.mixed {
		return false
	}
	if c.until.IsZero() || len(claimed) == 0 || !s.EndTime.After(c.until.Add(time.Minute)) {
		return true
	}
	org := func(key string) string { o, _, _ := strings.Cut(key, "/"); return o }
	return org(claimed[len(claimed)-1]) == org(c.keys[len(c.keys)-1])
}

var (
	orgForm  = regexp.MustCompile(`^[0-9A-Za-z_-]{8,}$`)
	userForm = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f-]{27}$`)
)

// account reads a key as cctrace and Claude Code write it. What is charged is
// the organization, so a user that is missing or masked is left out. "" is
// what names no account: cctrace notes "@host" for a relay.
func account(key string) string {
	org, user, _ := strings.Cut(key, "/")
	switch {
	case !orgForm.MatchString(org):
		return ""
	case !userForm.MatchString(user):
		return org
	}
	return key
}

func read(file string) map[string]Identity {
	var all map[string]Identity
	if data, err := os.ReadFile(file); err != nil || json.Unmarshal(data, &all) != nil {
		return nil
	}
	for key, id := range all {
		if account(key) != key || !strings.Contains(id.Email, "@") {
			delete(all, key)
		}
	}
	return all
}

// login is the profile of the account Claude Code is logged in to.
func login() (key string, id Identity) {
	for _, file := range config.ClaudeStatePaths() {
		var state struct {
			Account struct {
				User  string `json:"accountUuid"`
				Org   string `json:"organizationUuid"`
				Email string `json:"emailAddress"`
				Kind  string `json:"organizationType"`
				Tier  string `json:"organizationRateLimitTier"`
				Mine  string `json:"userRateLimitTier"`
				At    int64  `json:"profileFetchedAt"`
			} `json:"oauthAccount"`
		}
		data, err := os.ReadFile(file)
		if err != nil || json.Unmarshal(data, &state) != nil {
			continue
		}
		a := state.Account
		if key = a.Org + "/" + a.User; !userForm.MatchString(a.User) || account(key) != key || !strings.Contains(a.Email, "@") {
			continue
		}
		plan := strings.TrimPrefix(a.Kind, "claude_")
		for _, tier := range []string{a.Mine, a.Tier} {
			if m := tierSize.FindStringSubmatch(tier); m != nil {
				plan += " " + m[1]
				break
			}
		}
		return key, Identity{Email: a.Email, Plan: strings.TrimSpace(plan), At: a.At}
	}
	return "", Identity{}
}

var tierSize = regexp.MustCompile(`_(\d+x)$`)

// Remember keeps the present login under ccx's own directory, when it is new
// or says something new. The next login replaces it in Claude Code's file,
// and the sessions that ran under it still want a name.
func Remember() error {
	key, id := login()
	if key == "" {
		return nil
	}
	all := read(path())
	if had, ok := all[key]; ok && had.Email == id.Email && had.Plan == id.Plan {
		return nil
	}
	if all == nil {
		all = map[string]Identity{}
	}
	all[key] = id
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path()), 0o700); err != nil {
		return fmt.Errorf("remembering the account: %w", err)
	}
	// Whole or not at all: another ccx may be reading it.
	tmp := fmt.Sprintf("%s.%d.tmp", path(), os.Getpid())
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("remembering the account: %w", err)
	}
	if err := os.Rename(tmp, path()); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("remembering the account: %w", err)
	}
	return nil
}

// --- Asking ---

// Of are the accounts a session ran on, the newest last. What the replies
// said replaces what the client believed.
func (b *Book) Of(s *parser.Session) []Account {
	if b == nil || s == nil {
		return nil
	}
	var claimed []string
	for _, key := range s.Accounts {
		if key = account(strings.ToLower(key)); key != "" {
			claimed = append(claimed, key)
		}
	}
	seen := b.charged[s.ID]
	keys, sure := seen.keys, seen.sure(s, claimed)
	if !sure && len(claimed) > 0 {
		keys = claimed
	}
	var out []Account
	for _, key := range keys {
		a := b.card(key, sure)
		a.Sure = sure
		out = append(slices.DeleteFunc(out, func(had Account) bool { return had.ID == a.ID }), a)
	}
	return out
}

// Last is the account a session spends now. ok is false when nothing says.
func (b *Book) Last(s *parser.Session) (a Account, ok bool) {
	all := b.Of(s)
	if len(all) == 0 {
		return a, false
	}
	return all[len(all)-1], true
}

// card is how an account is shown. On a reply the organization decides,
// because that is what is charged, and the user beside it can be stale. In
// the client's word (sure is false) another user is another person.
func (b *Book) card(key string, sure bool) Account { // key is from account(), so its ids are long enough to cut
	org, user, _ := strings.Cut(key, "/")
	id := key
	if _, known := b.who[key]; !known {
		var members []string
		for k := range b.who {
			if strings.HasPrefix(k, org) {
				members = append(members, k)
			}
		}
		switch {
		case len(members) > 0 && user != "" && !sure:
			return Account{ID: key, Name: user[:8]}
		case len(members) == 1:
			id = members[0]
		default:
			id = org
		}
	}
	who, known := b.who[id]
	if !known {
		return Account{ID: org, Name: org[:8]}
	}
	name, more := local(who.Email), ""
	for k, other := range b.who {
		switch {
		case k == id:
		case other.Email == who.Email: // one login, two organizations, two quotas
			if who.Plan == "" || other.Plan == who.Plan {
				more = " " + org[:8]
			} else if more == "" {
				more = " " + who.Plan
			}
		case local(other.Email) == local(who.Email):
			name = who.Email
		}
	}
	name += more
	return Account{ID: id, Name: name, Email: who.Email, Plan: who.Plan}
}

func local(email string) string { name, _, _ := strings.Cut(email, "@"); return name }

// Is reports whether an account goes by what was typed or linked: its name,
// its email, or the start of its id.
func (a Account) Is(said string) bool {
	if said == "" {
		return false
	}
	return strings.EqualFold(a.Name, said) || strings.EqualFold(a.Email, said) ||
		len(said) >= 4 && strings.HasPrefix(a.ID, strings.ToLower(said))
}
