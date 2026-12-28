package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/insight"
	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/testpack"
)

// slowBackend stands in for a first run: discovery that takes as long as
// the test says.
type slowBackend struct {
	release  chan struct{}
	projects []*parser.Project
	err      error
}

func (b *slowBackend) ID() string      { return "slow" }
func (b *slowBackend) Homes() []string { return nil }
func (b *slowBackend) DiscoverProjects() ([]*parser.Project, error) {
	<-b.release
	return b.projects, b.err
}
func (b *slowBackend) ListSessions(catalog.SessionQuery) ([]*parser.Session, error) { return nil, nil }
func (b *slowBackend) FindProject(string) (*parser.Project, error)                  { return nil, nil }
func (b *slowBackend) FindSession(string, string) (*parser.Session, error)          { return nil, nil }
func (b *slowBackend) ParseSession(string) (*parser.Session, error)                 { return nil, errors.New("no") }

func TestFirstScan_PageDoesNotWait(t *testing.T) {
	b := &slowBackend{release: make(chan struct{}), projects: []*parser.Project{{Name: "p", EncodedName: "p", Sessions: []*parser.Session{{ID: "s1", Summary: "the one session", EndTime: time.Now()}}}}}
	sessionProvider, providerHomes = b, nil

	start := time.Now()
	body := must(t, "/")
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the page waited %v for the scan", took)
	}
	if !strings.Contains(body, "data-pending") || !strings.Contains(body, "Reading your sessions") {
		t.Error("the page must say that it is still reading")
	}
	if state := must(t, "/api/library"); !strings.Contains(state, `"ready":false`) {
		t.Errorf("state = %s", state)
	}

	close(b.release)
	lib.get(-1)
	if body := must(t, "/"); !strings.Contains(body, "the one session") || strings.Contains(body, "data-pending") {
		t.Error("once the scan lands the page must show the sessions")
	}
	if state := must(t, "/api/library"); !strings.Contains(state, `"ready":true`) {
		t.Errorf("state = %s", state)
	}
}

func TestLibrary_ManyReadersOneScan(t *testing.T) {
	dir := setupMultiProjectDir(t)
	setTestBackend(dir)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, path := range []string{"/", "/sessions?sort=cost", "/project/-proj-alpha", "/api/sessions", "/settings"} {
				if code, _ := fetch(t, path); code != 200 {
					t.Errorf("GET %s = %d", path, code)
				}
			}
		}()
	}
	wg.Wait()
}

func TestLibrary_VersionChangesWhenASessionAppears(t *testing.T) {
	dir := setupMultiProjectDir(t)
	setTestBackend(dir)
	before := lib.get(-1).version
	line := `{"type":"user","timestamp":"2026-02-01T10:00:00Z","uuid":"n","message":{"content":"brand new"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "projects", "-proj-beta", "new.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	lib.mu.Lock()
	lib.taken = time.Time{} // older than freshFor
	lib.mu.Unlock()
	if after := lib.get(-1).version; after == before {
		t.Error("a new session must change the version the page polls")
	}
}

// A workspace's address means that workspace, not every workspace whose
// name contains it.
func TestProjectPage_IsExact(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"-work-app", "-work-app-two"} {
		if err := os.MkdirAll(filepath.Join(dir, "projects", p), 0o755); err != nil {
			t.Fatal(err)
		}
		line := `{"type":"user","timestamp":"2026-02-01T10:00:00Z","uuid":"n","message":{"content":"ask in ` + p + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(dir, "projects", p, "s"+p+".jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	setTestBackend(dir)
	if body := must(t, "/project/-work-app"); strings.Contains(body, "ask in -work-app-two") || !strings.Contains(body, "ask in -work-app<") {
		t.Error("/project/-work-app must list -work-app and nothing else")
	}
}

func TestSessionList_TitleLeadsAndPromptFollows(t *testing.T) {
	setupReader(t)
	body := must(t, "/")
	if !strings.Contains(body, "<b>Repair the login</b> <span>Fix the login") {
		t.Error("the row should lead with the session's title and follow with what was asked")
	}
	if !strings.Contains(body, `<a href="/project/-work-app" title="/work/app">app</a>`) {
		t.Error("the workspace should be named after its real directory")
	}
}

func TestNeedles_CoverHowJSONWritesTheQuery(t *testing.T) {
	has := func(q, want string) bool {
		for _, n := range needles(q) {
			if string(n) == want {
				return true
			}
		}
		return false
	}
	for _, c := range [][2]string{{"Plain", "plain"}, {`say "hi"`, `say \"hi\"`}, {"a\tb", `a\tb`}, {"a<b", `a\u003cb`}, {"é", `\u00e9`}, {"😀", `\ud83d\ude00`}, {"中", "中"}} {
		if !has(c[0], c[1]) {
			t.Errorf("needles(%q) = %q, missing %q", c[0], needles(c[0]), c[1])
		}
	}
}

func TestFileMentions_AcrossChunksAndCase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big")
	for _, pos := range []int{0, 1<<20 - 3, 1 << 20, 2<<20 - 1, 2<<20 + 500} {
		data := []byte(strings.Repeat("x", 2<<20+600))
		copy(data[pos:], "NeeDle")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if !fileMentions(context.Background(), path, needles("needle")) {
			t.Errorf("missed a match at %d", pos)
		}
	}
	packed := filepath.Join(t.TempDir(), "rollout.jsonl.zst")
	testpack.Write(t, packed, strings.Repeat("x", 1<<20-3)+"NeeDle"+strings.Repeat("y", 1<<20))
	if !fileMentions(context.Background(), packed, needles("needle")) || fileMentions(context.Background(), packed, needles("nowhere")) {
		t.Error("a packed transcript is searched like a plain one")
	}
	if fileMentions(context.Background(), path, needles("nowhere")) || fileMentions(context.Background(), path+"-gone", needles("x")) {
		t.Error("found what is not there")
	}
}

func TestSearch_RanksWhatWasSaidAboveWhatWasPrinted(t *testing.T) {
	setupReader(t)
	var r struct{ Results []searchResult }
	if err := json.Unmarshal([]byte(must(t, "/api/search?q=login")), &r); err != nil {
		t.Fatal(err)
	}
	var got *searchResult
	for i := range r.Results {
		if r.Results[i].Type == "session" {
			got = &r.Results[i]
		}
	}
	if got == nil || got.Summary != "Repair the login" || len(got.Hits) != hitsPerSession || got.Hits[0].Kind != "ask" || got.HitCount <= hitsPerSession {
		t.Fatalf("search = %+v", got)
	}
	if !strings.Contains(got.URL, "?turn=1&find=login#msg-u1") {
		t.Errorf("a result should open at its best match: %s", got.URL)
	}
	if body := must(t, "/api/search?q=needle_in_agent"); !strings.Contains(body, `"turn":"1.2"`) {
		t.Errorf("search should look inside agents: %s", body)
	}
}

func TestSearch_StreamsResultsAndProgress(t *testing.T) {
	setupReader(t)
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/search?stream=1&q=login", nil))
	results, last := 0, searchProgress{}
	for _, line := range strings.Split(strings.TrimSpace(w.Body.String()), "\n") {
		var m struct {
			Result   *searchResult
			Progress *searchProgress
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not a JSON line: %q", line)
		}
		if m.Result != nil {
			results++
		}
		if m.Progress != nil {
			last = *m.Progress
		}
	}
	if results == 0 || last.Total != 2 || last.Searched != 2 {
		t.Errorf("results = %d, progress = %+v, want all 2 sessions read", results, last)
	}
}

// The list of documents decides what can be read; a path in the URL that
// is not on it opens nothing.
func TestMemory_OpensOnlyListedDocuments(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)
	secret := filepath.Join(dir, "secret.md")
	for path, text := range map[string]string{filepath.Join(dir, "CLAUDE.md"): "# House rules\nwrapped\nline", secret: "TOP SECRET"} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if body := must(t, "/memory"); !strings.Contains(body, "House rules") || !strings.Contains(body, "<p>wrapped line</p>") {
		t.Error("the first document should be open, its wrapped lines joined")
	}
	if body := must(t, memoryURL(secret)); strings.Contains(body, "TOP SECRET") {
		t.Error("a file that is not on the list was opened")
	}
}

func TestSettings_MaskCredentials(t *testing.T) {
	dir := setupTestDir(t)
	setTestBackend(dir)
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"MY_API_KEY":"sk-visible-secret","GH_TOKEN":"ghp_visible","LOG_LEVEL":"debug"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	body := must(t, "/settings")
	if strings.Contains(body, "sk-visible-secret") || strings.Contains(body, "ghp_visible") {
		t.Error("a credential is on the page")
	}
	if !strings.Contains(body, "MY_API_KEY") || !strings.Contains(body, "debug") {
		t.Error("the page should still say what is set")
	}
}

func TestTabsLeadSomewhere(t *testing.T) {
	setTestBackend(setupTestDir(t))
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	bar := func() string { b, _, _ := strings.Cut(must(t, "/memory"), "</header>"); return b }
	if b := bar(); strings.Contains(b, `href="/insights"`) || !strings.Contains(b, `class="menu-item" href="/settings"`) {
		t.Errorf("no report, so no tab for them, and settings are in the menu:\n%s", b)
	}
	if err := os.MkdirAll(insight.InsightsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(insight.InsightsDir(), "week.html"), []byte("<p>x</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bar(), `href="/insights"`) {
		t.Error("a report has no way in")
	}
}
