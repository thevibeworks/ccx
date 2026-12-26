package sessionlog

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/thevibeworks/ccx/internal/parser"
	"github.com/thevibeworks/ccx/internal/provider/codex"
	"github.com/thevibeworks/ccx/internal/redact"
)

const (
	Kind                  = "ccx.log.v1"
	maxScannerBufferBytes = 64 * 1024 * 1024 // as for the Codex parser
)

type Source struct {
	Provider string
	Home     string
}

type Options struct {
	Start         time.Time
	End           time.Time
	ScopeName     string
	ScopeLabel    string
	TimeZone      string
	Provider      string
	WorkspacePath string
	ProjectName   string
	Limit         int
	IncludeRaw    bool
	Now           time.Time
	// Kinds keeps only records of these kinds (empty = all). Match
	// keeps only records whose raw transcript line matches (nil =
	// all); it sees the raw line, not the bounded Text, so a term
	// past the text budget still matches — grep parity. Sessions,
	// their Kinds, and Metrics.Records stay scope-wide; only the
	// records list (and the aggregates built from it) narrow.
	Kinds []string
	Match func(rawLine string) bool
	// Context keeps up to N records on each side of every match, from
	// the same source file, flagged Record.Context — grep -C. A match
	// alone ("turn aborted: interrupted") does not say what the agent
	// was doing or what the human said next. Ignored without a filter.
	Context int
	// Redact replaces credentials in Text and RawJSON; its zero value does.
	// Match still sees the line as it is.
	Redact redact.Redactor
}

type Bundle struct {
	Kind        string       `json:"kind"`
	Scope       ScopeSummary `json:"scope"`
	GeneratedAt time.Time    `json:"generated_at"`
	Metrics     Metrics      `json:"metrics"`
	// Days/Providers/Workspaces pre-aggregate the in-scope records so
	// consumers (insight reports, the ccx-insight skill) can answer
	// "what happened when/where" without re-bucketing thousands of
	// records themselves. Computed before any record limit is applied.
	Days       []Aggregate    `json:"days,omitempty"`
	Providers  []Aggregate    `json:"providers,omitempty"`
	Workspaces []Aggregate    `json:"workspaces,omitempty"`
	Sessions   []SessionSlice `json:"sessions"`
	Records    []Record       `json:"records"`
	// Warnings name the transcripts that could not be read: what they
	// hold is in no number here.
	Warnings []string `json:"warnings,omitempty"`
}

// Aggregate is one bucket of activity: a calendar day (in the scope's
// timezone), a provider, or a workspace, identified by Key.
type Aggregate struct {
	Key               string `json:"key"`
	Sessions          int    `json:"sessions"`
	Records           int    `json:"records"`
	UserPrompts       int    `json:"user_prompts"`
	AssistantMessages int    `json:"assistant_messages"`
	ToolCalls         int    `json:"tool_calls"`
	Sidechains        int    `json:"sidechains"`
}

type ScopeSummary struct {
	Name      string    `json:"name"`
	Label     string    `json:"label"`
	TimeZone  string    `json:"time_zone"`
	Provider  string    `json:"provider,omitempty"`
	Project   string    `json:"project,omitempty"`
	Workspace string    `json:"workspace,omitempty"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Generated string    `json:"generated"`
}

type Metrics struct {
	Sessions            int  `json:"sessions"`
	LongRunningSessions int  `json:"long_running_sessions"`
	Workspaces          int  `json:"workspaces"`
	SourceFiles         int  `json:"source_files"`
	Records             int  `json:"records"`
	RecordsMatched      int  `json:"records_matched,omitempty"` // after --kind/--match, before limit
	RecordsReturned     int  `json:"records_returned"`
	Limit               int  `json:"limit,omitempty"`
	Truncated           bool `json:"truncated"`
	UserPrompts         int  `json:"user_prompts"`
	AssistantMessages   int  `json:"assistant_messages"`
	ToolCalls           int  `json:"tool_calls"`
	ToolResults         int  `json:"tool_results"`
	Reasoning           int  `json:"reasoning"`
	Sidechains          int  `json:"sidechains"`
}

type SessionSlice struct {
	ID          string         `json:"id"`
	Provider    string         `json:"provider"`
	Project     string         `json:"project,omitempty"`
	Workspace   string         `json:"workspace,omitempty"`
	SourceFile  string         `json:"source_file"`
	Start       time.Time      `json:"start"`
	End         time.Time      `json:"end"`
	FirstRecord time.Time      `json:"first_record"`
	LastRecord  time.Time      `json:"last_record"`
	Records     int            `json:"records"`
	Kinds       map[string]int `json:"kinds,omitempty"`
	Preview     string         `json:"preview,omitempty"`
	Relation    ScopeRelation  `json:"relation"`
}

type ScopeRelation struct {
	OverlapsScope      bool `json:"overlaps_scope"`
	StartedBeforeScope bool `json:"started_before_scope"`
	StartedInScope     bool `json:"started_in_scope"`
	EndedInScope       bool `json:"ended_in_scope"`
	EndedAfterScope    bool `json:"ended_after_scope"`
	SpansWholeScope    bool `json:"spans_whole_scope"`
}

type Record struct {
	matched bool // passed Options.Kinds/Match; unexported, filtered out in Collect

	Timestamp   time.Time `json:"timestamp"`
	Provider    string    `json:"provider"`
	SessionID   string    `json:"session_id"`
	Workspace   string    `json:"workspace,omitempty"`
	Project     string    `json:"project,omitempty"`
	SourceFile  string    `json:"source_file"`
	Line        int       `json:"line"`
	Type        string    `json:"type"`
	Kind        string    `json:"kind"`
	Role        string    `json:"role,omitempty"`
	TurnID      string    `json:"turn_id,omitempty"`
	CallID      string    `json:"call_id,omitempty"`
	UUID        string    `json:"uuid,omitempty"`
	ParentUUID  string    `json:"parent_uuid,omitempty"`
	IsSidechain bool      `json:"is_sidechain,omitempty"`
	IsSubagent  bool      `json:"is_subagent,omitempty"`
	// MidTurn marks a user_prompt the human typed while the agent worked:
	// theirs like any other, but it started no turn.
	MidTurn bool `json:"mid_turn,omitempty"`
	// Context marks a neighbor kept by Options.Context, not a match.
	Context bool `json:"context,omitempty"`
	// Tool and Path are set on tool_call records: the tool name (Bash,
	// Edit, exec_command, ...) and the workspace path it targeted when
	// the call named one. Text carries "Tool: argument" so a consumer
	// sees what ran without --raw.
	Tool string `json:"tool,omitempty"`
	Path string `json:"path,omitempty"`
	// Paths is set next to Path when one call names several files.
	Paths []string `json:"paths,omitempty"`
	// Unread: what this call did to files is not in the transcript.
	Unread  bool            `json:"unread,omitempty"`
	Text    string          `json:"text,omitempty"`
	RawJSON json.RawMessage `json:"raw_json,omitempty"`
}

type rawLine struct {
	Timestamp        string          `json:"timestamp"`
	Type             string          `json:"type"`
	SessionID        string          `json:"sessionId"`
	UUID             string          `json:"uuid"`
	ParentUUID       string          `json:"parentUuid"`
	IsSidechain      bool            `json:"isSidechain"`
	IsMeta           bool            `json:"isMeta"`
	IsCompactSummary bool            `json:"isCompactSummary"`
	CWD              string          `json:"cwd"`
	Summary          string          `json:"summary"`
	Message          json.RawMessage `json:"message"`
	Attachment       json.RawMessage `json:"attachment"`
	Payload          json.RawMessage `json:"payload"`
}

type fileScan struct {
	SessionID  string
	Provider   string
	Project    string
	Workspace  string
	SourceFile string
	Start      time.Time
	End        time.Time
	Records    []Record
	Kinds      map[string]int
	Preview    string
}

func Collect(sources []Source, opts Options) (*Bundle, error) {
	if opts.End.IsZero() {
		return nil, fmt.Errorf("end time is required")
	}
	if opts.Start.IsZero() {
		return nil, fmt.Errorf("start time is required")
	}
	if !opts.Start.Before(opts.End) {
		return nil, fmt.Errorf("start must be before end")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	var scans []fileScan
	var warnings []string
	for _, source := range sources {
		source.Provider = strings.TrimSpace(source.Provider)
		source.Home = strings.TrimSpace(source.Home)
		if source.Home == "" {
			continue
		}
		if opts.Provider != "" && source.Provider != opts.Provider {
			continue
		}
		files, err := discoverFiles(source)
		if err != nil {
			return nil, err
		}
		found, skipped, err := scanFiles(source, files, opts)
		if err != nil {
			return nil, err
		}
		warnings = append(warnings, skipped...)
		for _, scan := range found {
			if scan == nil || len(scan.Records) == 0 {
				continue
			}
			if !matchesWorkspace(*scan, opts.WorkspacePath) {
				continue
			}
			if !matchesProject(*scan, opts.ProjectName) {
				continue
			}
			scans = append(scans, *scan)
		}
	}

	bundle := &Bundle{
		Warnings:    warnings,
		Kind:        Kind,
		GeneratedAt: now,
		Scope: ScopeSummary{
			Name:      emptyDefault(opts.ScopeName, "custom"),
			Label:     emptyDefault(opts.ScopeLabel, "Custom range"),
			TimeZone:  opts.TimeZone,
			Provider:  opts.Provider,
			Project:   opts.ProjectName,
			Workspace: opts.WorkspacePath,
			Start:     opts.Start,
			End:       opts.End,
			Generated: now.Format(time.RFC3339),
		},
	}

	sort.SliceStable(scans, func(i, j int) bool {
		if scans[i].Records[0].Timestamp.Equal(scans[j].Records[0].Timestamp) {
			return scans[i].SourceFile < scans[j].SourceFile
		}
		return scans[i].Records[0].Timestamp.Before(scans[j].Records[0].Timestamp)
	})

	filtered := len(opts.Kinds) > 0 || opts.Match != nil
	keep := recordFilter(opts.Kinds)
	for _, scan := range scans {
		session := SessionSlice{
			ID:          scan.SessionID,
			Provider:    scan.Provider,
			Project:     scan.Project,
			Workspace:   scan.Workspace,
			SourceFile:  scan.SourceFile,
			Start:       scan.Start,
			End:         scan.End,
			FirstRecord: scan.Records[0].Timestamp,
			LastRecord:  scan.Records[len(scan.Records)-1].Timestamp,
			Records:     len(scan.Records),
			Kinds:       scan.Kinds,
			Preview:     scan.Preview,
			Relation:    relationFor(scan.Start, scan.End, opts.Start, opts.End),
		}
		bundle.Sessions = append(bundle.Sessions, session)
		records := scan.Records
		if filtered {
			// Per file, before the global sort: context is the
			// neighbors in this transcript, not whatever another
			// session logged in the same second.
			records = selectRecords(records, keep, opts.Context)
		}
		bundle.Records = append(bundle.Records, records...)
	}
	sort.SliceStable(bundle.Records, func(i, j int) bool {
		if bundle.Records[i].Timestamp.Equal(bundle.Records[j].Timestamp) {
			if bundle.Records[i].SourceFile == bundle.Records[j].SourceFile {
				return bundle.Records[i].Line < bundle.Records[j].Line
			}
			return bundle.Records[i].SourceFile < bundle.Records[j].SourceFile
		}
		return bundle.Records[i].Timestamp.Before(bundle.Records[j].Timestamp)
	})
	matches := bundle.Records
	if filtered && opts.Context > 0 {
		matches = make([]Record, 0, len(bundle.Records))
		for _, r := range bundle.Records {
			if !r.Context {
				matches = append(matches, r)
			}
		}
	}
	matched := len(matches)
	bundle.Days, bundle.Providers, bundle.Workspaces = aggregateRecords(matches, now.Location())
	if opts.Limit > 0 && len(bundle.Records) > opts.Limit {
		bundle.Records = bundle.Records[:opts.Limit]
	}
	bundle.Metrics = metricsFor(bundle.Sessions, len(bundle.Records), opts.Limit, opts.Start, opts.End)
	if filtered {
		// Truncation is measured against what the filter kept, not
		// the scope total: a --match that kept 897 of 288k records
		// and returned all 897 is complete, not truncated.
		bundle.Metrics.RecordsMatched = matched
		bundle.Metrics.Truncated = bundle.Metrics.RecordsReturned < matched
	}
	return bundle, nil
}

// recordFilter reports whether a record passed Match and is of one of
// the kinds (kind demotion has already run, so "user_prompt" means the
// visible conversation on every provider).
func recordFilter(kinds []string) func(Record) bool {
	want := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		if k = strings.TrimSpace(k); k != "" {
			want[k] = true
		}
	}
	return func(r Record) bool {
		return r.matched && (len(want) == 0 || want[r.Kind])
	}
}

// selectRecords keeps the records of one file that pass keep, plus up
// to context neighbors on each side marked Context. Records stay in
// file order and each appears once: the after-window stops at the next
// match, so overlapping windows merge and a match is never a neighbor.
func selectRecords(records []Record, keep func(Record) bool, context int) []Record {
	var out []Record
	next := 0 // first index not yet emitted
	for i, r := range records {
		if !keep(r) {
			continue
		}
		for j := max(i-context, next); j < i; j++ {
			c := records[j]
			c.Context = true
			out = append(out, c)
		}
		out = append(out, r)
		next = i + 1
		for j := next; j <= i+context && j < len(records); j++ {
			if keep(records[j]) {
				break // the loop reaches it as a match
			}
			c := records[j]
			c.Context = true
			out = append(out, c)
			next = j + 1
		}
	}
	return out
}

// aggregateRecords buckets records by calendar day (in loc), provider,
// and workspace. Days sort chronologically; providers and workspaces
// sort by record volume, busiest first.
func aggregateRecords(records []Record, loc *time.Location) (days, providers, workspaces []Aggregate) {
	type bucket struct {
		agg      Aggregate
		sessions map[string]struct{}
	}
	tally := func(m map[string]*bucket, key string, r Record) {
		b := m[key]
		if b == nil {
			b = &bucket{agg: Aggregate{Key: key}, sessions: make(map[string]struct{})}
			m[key] = b
		}
		b.sessions[r.SessionID] = struct{}{}
		b.agg.Records++
		switch r.Kind {
		case "user_prompt":
			b.agg.UserPrompts++
		case "assistant_message":
			b.agg.AssistantMessages++
		case "tool_call":
			b.agg.ToolCalls++
		}
		if r.IsSidechain || r.IsSubagent {
			b.agg.Sidechains++
		}
	}

	dayBuckets := make(map[string]*bucket)
	providerBuckets := make(map[string]*bucket)
	workspaceBuckets := make(map[string]*bucket)
	for _, r := range records {
		tally(dayBuckets, r.Timestamp.In(loc).Format("2006-01-02"), r)
		tally(providerBuckets, r.Provider, r)
		workspace := r.Workspace
		if workspace == "" {
			workspace = r.Project
		}
		if workspace == "" {
			workspace = "(unknown)"
		}
		tally(workspaceBuckets, workspace, r)
	}

	collect := func(m map[string]*bucket) []Aggregate {
		out := make([]Aggregate, 0, len(m))
		for _, b := range m {
			b.agg.Sessions = len(b.sessions)
			out = append(out, b.agg)
		}
		return out
	}

	days = collect(dayBuckets)
	sort.Slice(days, func(i, j int) bool { return days[i].Key < days[j].Key })
	providers = collect(providerBuckets)
	workspaces = collect(workspaceBuckets)
	byVolume := func(s []Aggregate) func(int, int) bool {
		return func(i, j int) bool {
			if s[i].Records != s[j].Records {
				return s[i].Records > s[j].Records
			}
			return s[i].Key < s[j].Key
		}
	}
	sort.Slice(providers, byVolume(providers))
	sort.Slice(workspaces, byVolume(workspaces))
	return days, providers, workspaces
}

func discoverFiles(source Source) ([]string, error) {
	var roots []string
	switch source.Provider {
	case "claude-code":
		roots = []string{filepath.Join(source.Home, "projects")}
	case "codex":
		return codex.RolloutFiles(codex.RolloutDirs(source.Home)...)
	default:
		return nil, fmt.Errorf("unknown provider %q", source.Provider)
	}

	var files []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		if info, err := os.Stat(root); err != nil || !info.IsDir() {
			continue
		}
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			if strings.HasSuffix(d.Name(), ".jsonl") {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Strings(files)
	return files, nil
}

// clockSlack is how much later than a file's last write a record in it may
// claim to be from: clocks of containers and copies disagree.
const clockSlack = 24 * time.Hour

// scanFiles reads the files that can hold a record of the window, several
// at once, and returns what they hold in the order of files. Transcripts
// are only added to, so one last written before the window has nothing in it.
// skipped names the packed files that are cut off or damaged: one of those
// must not hide the rest.
func scanFiles(source Source, files []string, opts Options) (scans []*fileScan, skipped []string, err error) {
	scans = make([]*fileScan, len(files))
	errs := make([]error, len(files))
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), 8, len(files)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(files) {
					return
				}
				if info, err := os.Stat(files[i]); err == nil && info.ModTime().Add(clockSlack).Before(opts.Start) {
					continue
				}
				scans[i], errs[i] = scanFile(source, files[i], opts)
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil && parser.IsPacked(files[i]) {
			skipped = append(skipped, fmt.Sprintf("skipped unreadable %s: %v", filepath.Base(files[i]), err))
		} else if err != nil {
			return nil, nil, err
		}
	}
	return scans, skipped, nil
}

func scanFile(source Source, filePath string, opts Options) (*fileScan, error) {
	file, err := parser.OpenTranscript(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scan := &fileScan{
		SessionID:  fallbackSessionID(filePath),
		Provider:   source.Provider,
		SourceFile: filePath,
		Kinds:      make(map[string]int),
	}
	if source.Provider == "claude-code" {
		scan.Workspace, scan.Project = claudeWorkspaceForFile(source.Home, filePath)
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBufferBytes)
	lineNo := 0
	scripts := codex.NewScriptLog()
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw rawLine
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		timestamp := recordTimestamp(raw)
		if timestamp.IsZero() {
			continue
		}
		recordSessionBounds(scan, timestamp)
		updateFileMetadata(scan, source.Provider, raw)
		if source.Provider == "codex" {
			scripts.Line(lineNo, raw.Payload, timestamp)
		}

		if timestamp.Before(opts.Start) || !timestamp.Before(opts.End) {
			continue
		}
		record := normalizeRecord(source.Provider, raw, opts.Redact)
		record.Timestamp = timestamp
		record.Provider = source.Provider
		record.SessionID = firstNonEmpty(record.SessionID, scan.SessionID)
		record.Workspace = firstNonEmpty(record.Workspace, scan.Workspace)
		record.Project = firstNonEmpty(record.Project, scan.Project)
		record.SourceFile = filePath
		record.Line = lineNo
		if strings.Contains(filePath, string(filepath.Separator)+"subagents"+string(filepath.Separator)) {
			record.IsSubagent = true
		}
		if record.Kind == "user_prompt" && (record.IsSidechain || record.IsSubagent) {
			// A subagent's brief is user-role, but the parent agent
			// wrote it. Counted as a prompt it inflated "the humans in
			// the loop" by a fifth to a half, month after month.
			record.Kind = "agent_prompt"
		}
		if opts.IncludeRaw {
			record.RawJSON = json.RawMessage(opts.Redact.Text(line))
		}
		record.matched = opts.Match == nil || opts.Match(line)
		scan.Records = append(scan.Records, record)
		scan.Kinds[record.Kind]++
		if scan.Preview == "" && record.Text != "" && (record.Kind == "user_prompt" || record.Kind == "assistant_message") {
			scan.Preview = record.Text
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(scan.Records) == 0 {
		return nil, nil
	}
	unwrapped := false
	if source.Provider == "codex" {
		scan.Records, unwrapped = unwrapScripts(scan.Records, scripts.Calls(), opts.Redact)
	}
	if source.Provider == "codex" && (demoteLegacyCodexMessages(scan.Records) || unwrapped) {
		// Kinds and preview were tallied while streaming; redo them
		// against the demoted kinds so metrics count the conversation
		// once and the preview is a visible prompt, not an envelope.
		scan.Kinds = make(map[string]int)
		scan.Preview = ""
		for _, record := range scan.Records {
			scan.Kinds[record.Kind]++
			if scan.Preview == "" && record.Text != "" && (record.Kind == "user_prompt" || record.Kind == "assistant_message") {
				scan.Preview = record.Text
			}
		}
	}
	for i := range scan.Records {
		if (scan.Records[i].SessionID == "" || scan.Records[i].SessionID == fallbackSessionID(filePath)) && scan.SessionID != "" {
			scan.Records[i].SessionID = scan.SessionID
		}
		if scan.Records[i].Workspace == "" {
			scan.Records[i].Workspace = scan.Workspace
		}
		if scan.Records[i].Project == "" {
			scan.Records[i].Project = scan.Project
		}
	}
	return scan, nil
}

// unwrapScripts puts the calls a code-mode script made in the place of
// the one exec call that carried it, each a tool_call record of its own.
func unwrapScripts(records []Record, calls map[int][]codex.ScriptCall, red redact.Redactor) ([]Record, bool) {
	if len(calls) == 0 {
		return records, false
	}
	out := make([]Record, 0, len(records))
	for _, r := range records {
		made := calls[r.Line]
		if len(made) == 0 {
			out = append(out, r)
			continue
		}
		for _, call := range made {
			one := r
			one.Kind = "tool_call"
			one.CallID = call.ID
			one.Tool = call.Tool
			one.Unread = call.Unread
			one.Path, one.Paths = "", nil
			if len(call.Paths) > 0 {
				one.Path = call.Paths[0]
			}
			if len(call.Paths) > 1 {
				one.Paths = call.Paths
			}
			one.Text = call.Tool
			if call.Text != "" {
				one.Text = excerpt(call.Tool+": "+call.Text, 1000, red)
			}
			out = append(out, one)
		}
	}
	return out, true
}

func recordTimestamp(raw rawLine) time.Time {
	if t := parseTimestamp(raw.Timestamp); !t.IsZero() {
		return t
	}
	if len(raw.Payload) > 0 {
		obj := decodeObject(raw.Payload)
		if t := parseTimestamp(stringField(obj, "timestamp")); !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func recordSessionBounds(scan *fileScan, timestamp time.Time) {
	if scan.Start.IsZero() || timestamp.Before(scan.Start) {
		scan.Start = timestamp
	}
	if scan.End.IsZero() || timestamp.After(scan.End) {
		scan.End = timestamp
	}
}

func updateFileMetadata(scan *fileScan, provider string, raw rawLine) {
	switch provider {
	case "claude-code":
		if raw.SessionID != "" {
			scan.SessionID = raw.SessionID
		}
		if raw.CWD != "" {
			scan.Workspace = raw.CWD
			scan.Project = projectNameForWorkspace(raw.CWD)
		}
	case "codex":
		obj := decodeObject(raw.Payload)
		switch raw.Type {
		case "session_meta":
			if id := stringField(obj, "id"); id != "" {
				scan.SessionID = id
			}
			if cwd := stringField(obj, "cwd"); cwd != "" {
				scan.Workspace = cwd
				scan.Project = projectNameForWorkspace(cwd)
			}
		case "turn_context":
			if scan.Workspace == "" {
				if cwd := stringField(obj, "cwd"); cwd != "" {
					scan.Workspace = cwd
					scan.Project = projectNameForWorkspace(cwd)
				}
			}
		}
	}
}

func normalizeRecord(provider string, raw rawLine, red redact.Redactor) Record {
	switch provider {
	case "claude-code":
		return normalizeClaudeRecord(raw, red)
	case "codex":
		return normalizeCodexRecord(raw, red)
	default:
		return Record{Type: raw.Type, Kind: emptyDefault(raw.Type, "unknown")}
	}
}

func normalizeClaudeRecord(raw rawLine, red redact.Redactor) Record {
	record := Record{
		SessionID:   raw.SessionID,
		Workspace:   raw.CWD,
		Project:     projectNameForWorkspace(raw.CWD),
		Type:        raw.Type,
		Kind:        emptyDefault(raw.Type, "unknown"),
		UUID:        raw.UUID,
		ParentUUID:  raw.ParentUUID,
		IsSidechain: raw.IsSidechain,
	}
	msg := decodeObject(raw.Message)
	record.Role = stringField(msg, "role")
	content := msg["content"]
	record.Text = excerpt(contentPreview(content), 1000, red)

	switch raw.Type {
	case "user":
		// Same rules as the full parser (parser.classifyMessage): a
		// user-role line is a human prompt only when it is not a
		// compaction carrier, an injected meta message (skill bodies,
		// system instructions), a tool result, or a harness XML
		// wrapper (slash-command markers, local command echoes,
		// task notifications). Otherwise "the humans in the loop"
		// shows things no human typed.
		switch {
		case raw.IsCompactSummary:
			record.Kind = "compact_summary"
		case raw.IsMeta:
			record.Kind = "meta"
		case contentHasType(content, "tool_result"):
			record.Kind = "tool_result"
			if parser.IsToolDenial(record.Text) {
				record.Kind = "tool_denied"
			}
		default:
			text := userTextForClassify(content)
			kind, ok := parser.ClassifyUserText(text)
			switch {
			case !ok:
				record.Kind = "user_prompt"
				record.Text = excerpt(parser.HumanText(contentPreview(content)), 1000, red)
			case kind == parser.KindCommand:
				record.Kind = string(kind)
				record.Text = excerpt(parser.CommandLine(text), 1000, red)
			default:
				record.Kind = string(kind)
			}
		}
	case "assistant":
		if contentHasType(content, "tool_use") {
			record.Kind = "tool_call"
			// contentPreview would stop at the block's "name" and the
			// record would read "Bash" — the one field a reviewer
			// needs (what ran) hidden behind --raw.
			name, path, preview := toolUsePreview(content, red)
			record.Tool = name
			record.Path = path
			if preview != "" {
				record.Text = excerpt(preview, 1000, red)
			}
		} else {
			record.Kind = "assistant_message"
		}
	case "attachment":
		if typed, ok := parser.MidTurnPrompt(raw.Attachment); ok {
			record.Kind, record.Role, record.MidTurn = "user_prompt", "user", true
			record.Text = excerpt(parser.HumanText(contentPreview(typed)), 1000, red)
		}
	case "summary":
		record.Kind = "summary"
		if record.Text == "" {
			record.Text = excerpt(raw.Summary, 1000, red)
		}
	case "system":
		record.Kind = "system"
	}
	return record
}

// userTextForClassify returns the leading text of a user-role content
// value the way the parser sees it: the first text block, or the raw
// string content.
func userTextForClassify(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		for _, item := range v {
			block, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if stringField(block, "type") == "text" {
				return stringField(block, "text")
			}
			return ""
		}
	}
	return ""
}

func normalizeCodexRecord(raw rawLine, red redact.Redactor) Record {
	payload := decodeObject(raw.Payload)
	payloadType := stringField(payload, "type")
	record := Record{
		Type: raw.Type,
		Kind: emptyDefault(raw.Type, "unknown"),
	}

	switch raw.Type {
	case "session_meta":
		record.Kind = "session_meta"
		record.SessionID = stringField(payload, "id")
		record.Workspace = stringField(payload, "cwd")
		record.Project = projectNameForWorkspace(record.Workspace)
		record.Text = joinNonEmpty(" ", "session", record.SessionID, record.Workspace)
	case "turn_context":
		record.Kind = "turn_context"
		record.Workspace = stringField(payload, "cwd")
		record.Project = projectNameForWorkspace(record.Workspace)
		record.TurnID = stringField(payload, "turn_id")
		record.Text = joinNonEmpty(" ", "turn", record.TurnID, stringField(payload, "model"), record.Workspace)
	case "event_msg":
		record.Type = joinNonEmpty(":", raw.Type, payloadType)
		if payloadType == "item_completed" {
			// Codex 0.147: the visible transcript is item_completed
			// UserMessage/AgentMessage TurnItems (docs/design/0004).
			if message, ok := codex.DecodeCompletedTurnMessage(raw.Payload); ok {
				record.UUID = message.ID
				record.Role = message.Role
				record.Kind = "assistant_message"
				if message.Role == "user" {
					record.Kind = "user_prompt"
				}
				record.Text = excerpt(message.Text, 1000, red)
				if message.Text == "" && message.Thinking != "" {
					record.Kind = "reasoning"
					record.Text = excerpt(message.Thinking, 1000, red)
				}
				break
			}
		}
		normalizeCodexEvent(&record, payload, payloadType, red)
	case "response_item":
		record.Type = joinNonEmpty(":", raw.Type, payloadType)
		normalizeCodexResponseItem(&record, payload, payloadType, red)
	default:
		if payloadType != "" {
			record.Type = joinNonEmpty(":", raw.Type, payloadType)
		}
		record.Text = excerpt(contentPreview(payload), 1000, red)
	}
	return record
}

func normalizeCodexEvent(record *Record, payload map[string]any, payloadType string, red redact.Redactor) {
	switch payloadType {
	case "user_message":
		record.Kind = "user_prompt"
		record.Role = "user"
		record.Text = excerpt(stringField(payload, "message"), 1000, red)
	case "agent_message":
		record.Kind = "assistant_message"
		record.Role = "assistant"
		thinking, said := codex.SplitThinking(stringField(payload, "message"))
		record.Text = excerpt(said, 1000, red)
		if said == "" && thinking != "" {
			record.Kind = "reasoning"
			record.Text = excerpt(thinking, 1000, red)
		}
	case "agent_reasoning":
		record.Kind = "reasoning"
		record.Text = excerpt(stringField(payload, "text"), 1000, red)
	case "exec_command_end":
		record.Kind = "tool_result"
		record.CallID = stringField(payload, "call_id")
		record.TurnID = stringField(payload, "turn_id")
		record.Workspace = stringField(payload, "cwd")
		record.Project = projectNameForWorkspace(record.Workspace)
		record.Text = excerpt(execCommandPreview(payload), 1000, red)
	case "patch_apply_end":
		record.Kind = "tool_result"
		record.CallID = stringField(payload, "call_id")
		record.TurnID = stringField(payload, "turn_id")
		record.Text = excerpt("apply_patch "+statusPreview(payload), 1000, red)
	case "web_search_end":
		record.Kind = "tool_result"
		record.CallID = stringField(payload, "call_id")
		record.Text = excerpt(joinNonEmpty(" ", "web_search", stringField(payload, "query")), 1000, red)
	case "mcp_tool_call_end":
		record.Kind = "tool_result"
		record.CallID = stringField(payload, "call_id")
		record.Text = excerpt("mcp_tool_call "+contentPreview(payload["invocation"]), 1000, red)
	case "dynamic_tool_call_response", "view_image_tool_call":
		record.Kind = "tool_result"
		record.CallID = stringField(payload, "call_id")
		record.Text = excerpt(joinNonEmpty(" ", payloadType, stringField(payload, "tool"), stringField(payload, "path"), statusPreview(payload)), 1000, red)
	case "token_count":
		record.Kind = "usage"
		record.Text = excerpt(contentPreview(payload["info"]), 1000, red)
	case "thread_name_updated":
		record.Kind = "session_update"
		if threadName, ok := payload["thread_name"].(string); ok {
			record.Text = excerpt(threadName, 1000, red)
		}
	case "compacted":
		record.Kind = "compaction"
		record.Text = excerpt(stringField(payload, "message"), 1000, red)
	case "turn_aborted":
		// The human stopped the turn: same kind as Claude's
		// "[Request interrupted by user]" so --kind interrupt
		// covers both providers.
		record.Kind = "interrupt"
		record.Role = "user"
		record.TurnID = stringField(payload, "turn_id")
		record.Text = excerpt(joinNonEmpty(" ", "turn aborted:", emptyDefault(stringField(payload, "reason"), "interrupted")), 1000, red)
	default:
		record.Kind = emptyDefault(payloadType, "event")
		record.Text = excerpt(contentPreview(payload), 1000, red)
	}
}

func normalizeCodexResponseItem(record *Record, payload map[string]any, payloadType string, red redact.Redactor) {
	switch payloadType {
	case "message":
		record.Role = stringField(payload, "role")
		switch record.Role {
		case "user":
			record.Kind = "user_prompt"
		case "assistant":
			record.Kind = "assistant_message"
		case "developer", "system":
			record.Kind = "instruction"
		default:
			record.Kind = "message"
		}
		record.Text = excerpt(contentPreview(payload["content"]), 1000, red)
	case "function_call", "custom_tool_call", "web_search_call":
		record.Kind = "tool_call"
		record.CallID = stringField(payload, "call_id")
		name, path, preview := codexToolCallPreview(payload, payloadType, red)
		record.Tool = name
		record.Path = path
		if name == "apply_patch" {
			if paths := codex.PatchPaths(stringField(payload, "input")); len(paths) > 0 {
				record.Path = paths[0]
				if len(paths) > 1 {
					record.Paths = paths
				}
			}
		}
		record.Text = excerpt(preview, 1000, red)
	case "function_call_output", "custom_tool_call_output":
		record.Kind = "tool_result"
		record.CallID = stringField(payload, "call_id")
		record.Text = excerpt(contentPreview(payload["output"]), 1000, red)
	case "reasoning":
		record.Kind = "reasoning"
		record.Text = excerpt(contentPreview(payload["summary"]), 1000, red)
	default:
		record.Kind = emptyDefault(payloadType, "response_item")
		record.Text = excerpt(contentPreview(payload), 1000, red)
	}
}

// demoteLegacyCodexMessages applies the parser's one-source-per-rollout
// rule (docs/design/0004) to a rollout's records: when the file carries
// completed TurnItem messages, the legacy event_msg user_message /
// agent_message events and the raw response_item messages are model
// I/O or duplicates, not the conversation. They stay in the log as
// records — nothing is dropped — but no longer count as prompts or
// replies, so a 0.147 rollout is not double-counted and an injected
// instruction envelope is not shown as something the human typed.
func demoteLegacyCodexMessages(records []Record) bool {
	hasCompleted := false
	for i := range records {
		if records[i].Type == "event_msg:item_completed" && (records[i].Kind == "user_prompt" || records[i].Kind == "assistant_message") {
			hasCompleted = true
			break
		}
	}
	if !hasCompleted {
		return false
	}
	for i := range records {
		r := &records[i]
		switch r.Type {
		case "event_msg:user_message", "event_msg:agent_message":
			r.Kind = "legacy_message"
		case "response_item:message":
			switch r.Kind {
			case "user_prompt":
				r.Kind = "model_input"
			case "assistant_message":
				r.Kind = "model_output"
			}
		}
	}
	return true
}

func relationFor(sessionStart, sessionEnd, scopeStart, scopeEnd time.Time) ScopeRelation {
	return ScopeRelation{
		OverlapsScope:      sessionStart.Before(scopeEnd) && !sessionEnd.Before(scopeStart),
		StartedBeforeScope: sessionStart.Before(scopeStart),
		StartedInScope:     !sessionStart.Before(scopeStart) && sessionStart.Before(scopeEnd),
		EndedInScope:       !sessionEnd.Before(scopeStart) && sessionEnd.Before(scopeEnd),
		EndedAfterScope:    sessionEnd.After(scopeEnd),
		SpansWholeScope:    !sessionStart.After(scopeStart) && !sessionEnd.Before(scopeEnd),
	}
}

func metricsFor(sessions []SessionSlice, recordsReturned, limit int, scopeStart, scopeEnd time.Time) Metrics {
	workspaces := make(map[string]struct{})
	sourceFiles := make(map[string]struct{})
	var m Metrics
	m.Sessions = len(sessions)
	m.RecordsReturned = recordsReturned
	m.Limit = limit
	for _, session := range sessions {
		if session.Workspace != "" {
			workspaces[parser.CanonicalizeWorkspacePath(session.Workspace)] = struct{}{}
		}
		sourceFiles[session.SourceFile] = struct{}{}
		m.Records += session.Records
		if session.Relation.StartedBeforeScope || session.Relation.EndedAfterScope || session.Relation.SpansWholeScope ||
			session.Start.Before(scopeStart) || session.End.After(scopeEnd) {
			m.LongRunningSessions++
		}
		m.UserPrompts += session.Kinds["user_prompt"]
		m.AssistantMessages += session.Kinds["assistant_message"]
		m.ToolCalls += session.Kinds["tool_call"]
		m.ToolResults += session.Kinds["tool_result"]
		m.Reasoning += session.Kinds["reasoning"]
		if strings.Contains(session.SourceFile, string(filepath.Separator)+"subagents"+string(filepath.Separator)) {
			m.Sidechains += session.Records
		}
	}
	m.Truncated = m.RecordsReturned < m.Records
	m.Workspaces = len(workspaces)
	m.SourceFiles = len(sourceFiles)
	return m
}

func matchesWorkspace(scan fileScan, workspacePath string) bool {
	workspacePath = strings.TrimSpace(workspacePath)
	if workspacePath == "" {
		return true
	}
	want := parser.CanonicalizeWorkspacePath(workspacePath)
	got := parser.CanonicalizeWorkspacePath(scan.Workspace)
	return want != "" && got == want
}

func matchesProject(scan fileScan, projectName string) bool {
	projectName = strings.TrimSpace(projectName)
	if projectName == "" {
		return true
	}
	queryCanonical := parser.CanonicalizeWorkspacePath(projectName)
	scanCanonical := parser.CanonicalizeWorkspacePath(scan.Workspace)
	if queryCanonical != "" && scanCanonical == queryCanonical {
		return true
	}
	query := strings.ToLower(projectName)
	return strings.Contains(strings.ToLower(scan.Project), query) ||
		strings.Contains(strings.ToLower(scan.Workspace), query) ||
		strings.Contains(strings.ToLower(scan.SourceFile), query)
}

func claudeWorkspaceForFile(home, filePath string) (string, string) {
	projectsDir := filepath.Join(home, "projects")
	rel, err := filepath.Rel(projectsDir, filePath)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) == 0 || parts[0] == "" {
		return "", ""
	}
	workspace := parser.DecodePath(parts[0])
	return workspace, parser.GetProjectDisplayName(parts[0])
}

func fallbackSessionID(filePath string) string {
	base := parser.PlainName(filepath.Base(filePath))
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func projectNameForWorkspace(workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ""
	}
	return filepath.Base(filepath.Clean(workspace))
}

func parseTimestamp(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		t, err := time.Parse(layout, value)
		if err == nil {
			return t
		}
	}
	return time.Time{}
}

func decodeObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	return obj
}

func stringField(obj map[string]any, key string) string {
	if obj == nil {
		return ""
	}
	switch value := obj[key].(type) {
	case string:
		return value
	case fmt.Stringer:
		return value.String()
	default:
		return ""
	}
}

func contentHasType(value any, kind string) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			obj, ok := item.(map[string]any)
			if ok && stringField(obj, "type") == kind {
				return true
			}
		}
	case map[string]any:
		return stringField(v, "type") == kind
	}
	return false
}

func contentPreview(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			part := contentPreview(item)
			if part != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, " ")
	case map[string]any:
		for _, key := range []string{"text", "message", "output_text", "input_text", "summary", "name", "query", "command", "path"} {
			if s := stringField(v, key); s != "" {
				return s
			}
		}
		// tool_result blocks carry their payload under "content" (a
		// string or nested blocks); without this a Claude tool result
		// previewed as the literal word "tool_result".
		if nested, ok := v["content"]; ok {
			if s := contentPreview(nested); s != "" {
				return s
			}
		}
		if t := stringField(v, "type"); t != "" {
			return t
		}
		encoded, err := json.Marshal(v)
		if err == nil {
			return string(encoded)
		}
	case []string:
		return strings.Join(v, " ")
	}
	return ""
}

func execCommandPreview(payload map[string]any) string {
	var command string
	if values, ok := payload["command"].([]any); ok {
		var parts []string
		for _, value := range values {
			if s, ok := value.(string); ok {
				parts = append(parts, s)
			}
		}
		command = strings.Join(parts, " ")
	}
	if command == "" {
		command = stringField(payload, "command")
	}
	status := statusPreview(payload)
	output := firstNonEmpty(stringField(payload, "aggregated_output"), stringField(payload, "formatted_output"), stringField(payload, "stdout"), stringField(payload, "stderr"))
	return joinNonEmpty(" ", command, status, output)
}

func statusPreview(payload map[string]any) string {
	status := stringField(payload, "status")
	if status != "" {
		return status
	}
	if success, ok := payload["success"].(bool); ok {
		if success {
			return "success"
		}
		return "failed"
	}
	if exitCode, ok := payload["exit_code"].(float64); ok {
		return fmt.Sprintf("exit=%d", int(exitCode))
	}
	return ""
}

// toolUsePreview reads Claude tool_use blocks: the first tool's name,
// the first workspace path any call targeted, and a "Tool: argument"
// preview per call (Bash: the command; Edit/Read/Write: the path;
// Agent: its description; Grep/Glob: the pattern) joined with " | ".
func toolUsePreview(content any, red redact.Redactor) (name, path, preview string) {
	blocks, ok := content.([]any)
	if !ok {
		return "", "", ""
	}
	var parts []string
	for _, item := range blocks {
		block, ok := item.(map[string]any)
		if !ok || stringField(block, "type") != "tool_use" {
			continue
		}
		toolName := stringField(block, "name")
		input, _ := block["input"].(map[string]any)
		target := firstNonEmpty(stringField(input, "file_path"), stringField(input, "notebook_path"), stringField(input, "path"))
		arg := firstNonEmpty(stringField(input, "command"), target, stringField(input, "pattern"),
			stringField(input, "query"), stringField(input, "url"), stringField(input, "skill"),
			stringField(input, "description"), stringField(input, "prompt"))
		if name == "" {
			name = toolName
		}
		if path == "" {
			path = target
		}
		switch {
		case toolName == "" && arg == "":
			continue
		case arg == "":
			parts = append(parts, toolName)
		default:
			parts = append(parts, toolName+": "+truncateText(red.Text(arg), 240))
		}
	}
	return name, path, strings.Join(parts, " | ")
}

// codexToolCallPreview reads a Codex function_call / custom_tool_call
// / web_search_call item the same way: tool name, target path when
// the arguments name one, and a "name: argument" preview.
func codexToolCallPreview(payload map[string]any, payloadType string, red redact.Redactor) (name, path, preview string) {
	name = firstNonEmpty(stringField(payload, "name"), stringField(payload, "tool"))
	if name == "" && payloadType == "web_search_call" {
		name = "web_search"
	}
	var arg string
	if args := decodeObject(json.RawMessage(stringField(payload, "arguments"))); args != nil {
		arg = firstNonEmpty(commandString(args["command"]), commandString(args["cmd"]),
			stringField(args, "path"), stringField(args, "file_path"), stringField(args, "pattern"), stringField(args, "query"))
		path = firstNonEmpty(stringField(args, "path"), stringField(args, "file_path"), stringField(args, "workdir"))
	}
	if arg == "" {
		arg = firstNonEmpty(stringField(payload, "input"), contentPreview(payload["action"]))
	}
	if name == "" {
		name = payloadType
	}
	if arg == "" {
		return name, path, name
	}
	return name, path, name + ": " + truncateText(red.Text(arg), 240)
}

// commandString flattens a command argument that is either a string
// or an argv array.
func commandString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []any:
		var parts []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// excerpt is the first max characters of s on one line, without its
// credentials. It reads no more of s than it needs: a tool result can be
// megabytes, of which a record shows one line.
func excerpt(s string, max int, red redact.Redactor) string {
	for n := max + max/4; n < len(s); n *= 2 {
		head := cleanText(red.Window(s, 0, n, "", ""))
		if utf8.RuneCountInString(head) > max {
			return truncateText(head, max)
		}
	}
	return truncateText(cleanText(red.Text(s)), max)
}

func cleanText(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	lastSpace := false
	for _, r := range s {
		if r == '\uFFFD' {
			continue
		}
		if r == '\t' || r == '\n' || r == '\r' || unicode.IsSpace(r) {
			if !lastSpace && out.Len() > 0 {
				out.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		out.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(out.String())
}

func truncateText(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	var out strings.Builder
	count := 0
	for _, r := range s {
		if count >= max-3 {
			break
		}
		out.WriteRune(r)
		count++
	}
	return strings.TrimSpace(out.String()) + "..."
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func emptyDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func joinNonEmpty(sep string, values ...string) string {
	var parts []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			parts = append(parts, value)
		}
	}
	return strings.Join(parts, sep)
}
