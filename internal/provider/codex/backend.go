package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/thevibeworks/ccx/internal/catalog"
	"github.com/thevibeworks/ccx/internal/parser"
)

const (
	ProviderID                  = "codex"
	sessionIndexFile            = "session_index.jsonl"
	sessionsSubdir              = "sessions"
	archivedSessionsSubdir      = "archived_sessions"
	userMessagePrefix           = "## My request for Codex:"
	imageOnlyMessagePlaceholder = "[Image]"
	unknownProjectName          = "(unknown cwd)"
	unknownProjectEncodedName   = "unknown"
	maxScannerBufferBytes       = 64 * 1024 * 1024 // a rollout with a longer line cannot be read; 11.6 MB has been seen
)

type Backend struct {
	home        string
	sessionsDir string
	archivedDir string
}

type rolloutLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type rolloutEventHeader struct {
	Type string `json:"type"`
}

type responseItemHeader struct {
	Type string `json:"type"`
}

type sessionMetaPayload struct {
	ID            string        `json:"id"`
	ForkedFromID  *string       `json:"forked_from_id"`
	Timestamp     string        `json:"timestamp"`
	CWD           string        `json:"cwd"`
	CLIKeyVersion string        `json:"cli_version"`
	ModelProvider *string       `json:"model_provider"`
	AgentNickname *string       `json:"agent_nickname"`
	AgentRole     *string       `json:"agent_role"`
	Git           *gitInfoValue `json:"git"`

	ParentThreadID string          `json:"parent_thread_id"`
	ThreadSource   string          `json:"thread_source"`
	Source         json.RawMessage `json:"source"` // "cli", or {"subagent":{"other":"guardian"}}
}

func (m sessionMetaPayload) child() bool { return m.ForkedFromID != nil || m.ParentThreadID != "" }

// reviewOf is the thread a Guardian run reviewed, "" for anything else.
// The link is in the record; a run without it stays on its own.
func (m sessionMetaPayload) reviewOf() string {
	if m.ThreadSource == "guardian_review" || strings.Contains(string(m.Source), `"guardian"`) {
		return m.ParentThreadID
	}
	return ""
}

type gitInfoValue struct {
	CommitHash    *string `json:"commit_hash"`
	Branch        *string `json:"branch"`
	RepositoryURL *string `json:"repository_url"`
}

type turnContextPayload struct {
	TurnID *string `json:"turn_id"`
	CWD    string  `json:"cwd"`
	Model  string  `json:"model"`
}

type userMessagePayload struct {
	Message     string   `json:"message"`
	Images      []string `json:"images"`
	LocalImages []string `json:"local_images"`
}

type agentMessagePayload struct {
	Message string `json:"message"`
}

type turnAbortedPayload struct {
	Type   string `json:"type"`
	TurnID string `json:"turn_id"`
	Reason string `json:"reason"`
}

type agentReasoningPayload struct {
	Text string `json:"text"`
}

type tokenCountPayload struct {
	Info *tokenUsageInfo `json:"info"`
}

type tokenUsageInfo struct {
	TotalTokenUsage tokenUsageTotals  `json:"total_token_usage"`
	LastTokenUsage  *tokenUsageTotals `json:"last_token_usage"`
}

// ownUsage takes from the running totals what a thread started with. A
// fork goes on counting from its parent's total, which its parent has
// already reported; the first count less its last request is that part.
type ownUsage struct {
	child     bool // started from another thread
	seen      bool
	inherited tokenUsageTotals
}

func (u *ownUsage) of(info *tokenUsageInfo) tokenUsageTotals {
	total := info.TotalTokenUsage
	if last := info.LastTokenUsage; u.child && !u.seen && last != nil {
		u.inherited = tokenUsageTotals{
			InputTokens:           clampNonNegative(total.InputTokens - last.InputTokens),
			CachedInputTokens:     clampNonNegative(total.CachedInputTokens - last.CachedInputTokens),
			OutputTokens:          clampNonNegative(total.OutputTokens - last.OutputTokens),
			ReasoningOutputTokens: clampNonNegative(total.ReasoningOutputTokens - last.ReasoningOutputTokens),
		}
	}
	u.seen = true
	total.InputTokens = clampNonNegative(total.InputTokens - u.inherited.InputTokens)
	total.CachedInputTokens = clampNonNegative(total.CachedInputTokens - u.inherited.CachedInputTokens)
	total.OutputTokens = clampNonNegative(total.OutputTokens - u.inherited.OutputTokens)
	total.ReasoningOutputTokens = clampNonNegative(total.ReasoningOutputTokens - u.inherited.ReasoningOutputTokens)
	return total
}

type tokenUsageTotals struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens"`
	TotalTokens           int `json:"total_tokens"`
}

type execCommandEndPayload struct {
	CallID           string   `json:"call_id"`
	TurnID           string   `json:"turn_id"`
	Command          []string `json:"command"`
	CWD              string   `json:"cwd"`
	Source           string   `json:"source"`
	InteractionInput *string  `json:"interaction_input"`
	Stdout           string   `json:"stdout"`
	Stderr           string   `json:"stderr"`
	AggregatedOutput string   `json:"aggregated_output"`
	ExitCode         int      `json:"exit_code"`
	Duration         string   `json:"duration"`
	FormattedOutput  string   `json:"formatted_output"`
	Status           string   `json:"status"`
}

type patchApplyEndPayload struct {
	CallID  string         `json:"call_id"`
	TurnID  string         `json:"turn_id"`
	Stdout  string         `json:"stdout"`
	Stderr  string         `json:"stderr"`
	Success bool           `json:"success"`
	Status  string         `json:"status"`
	Changes map[string]any `json:"changes"`
}

type webSearchEndPayload struct {
	CallID string `json:"call_id"`
	Query  string `json:"query"`
	Action any    `json:"action"`
}

type mcpInvocation struct {
	Server    string `json:"server"`
	Tool      string `json:"tool"`
	Arguments any    `json:"arguments"`
}

type mcpToolCallEndPayload struct {
	CallID     string        `json:"call_id"`
	Invocation mcpInvocation `json:"invocation"`
	Result     any           `json:"result"`
	Duration   string        `json:"duration"`
}

type dynamicToolCallResponsePayload struct {
	CallID       string `json:"call_id"`
	Tool         string `json:"tool"`
	Arguments    any    `json:"arguments"`
	ContentItems any    `json:"content_items"`
	Success      bool   `json:"success"`
	Error        string `json:"error"`
	Duration     string `json:"duration"`
}

type viewImageToolCallPayload struct {
	CallID string `json:"call_id"`
	Path   string `json:"path"`
}

type threadNameUpdatedPayload struct {
	ThreadName *string `json:"thread_name"`
}

type compactedPayload struct {
	Message string `json:"message"`
}

type functionCallPayload struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	CallID    string `json:"call_id"`
}

type functionCallOutputPayload struct {
	CallID string `json:"call_id"`
	Output any    `json:"output"`
}

type customToolCallPayload struct {
	Name   string `json:"name"`
	Input  any    `json:"input"`
	CallID string `json:"call_id"`
}

type customToolCallOutputPayload struct {
	CallID string `json:"call_id"`
	Output any    `json:"output"`
}

type webSearchCallPayload struct {
	CallID string           `json:"call_id"`
	Status string           `json:"status"`
	Action *webSearchAction `json:"action"`
}

type webSearchAction struct {
	Type    string   `json:"type"`
	Query   string   `json:"query"`
	Queries []string `json:"queries"`
}

type reasoningPayload struct {
	Summary []any `json:"summary"`
}

type pendingToolCall struct {
	Name  string
	Input any
}

func New(home string) *Backend {
	return NewWithDirs(
		home,
		filepath.Join(home, sessionsSubdir),
		filepath.Join(home, archivedSessionsSubdir),
	)
}

func NewWithDirs(home, sessionsDir, archivedDir string) *Backend {
	return &Backend{
		home:        filepath.Clean(home),
		sessionsDir: filepath.Clean(sessionsDir),
		archivedDir: filepath.Clean(archivedDir),
	}
}

func (b *Backend) ID() string { return ProviderID }

func (b *Backend) Homes() []string { return []string{b.home} }

func (b *Backend) DiscoverProjects() ([]*parser.Project, error) {
	threadNames, err := b.readThreadNames()
	if err != nil {
		return nil, err
	}

	sessions, err := b.discoverSessions(threadNames)
	if err != nil {
		return nil, err
	}

	projectsByKey := make(map[string]*parser.Project)
	for _, session := range sessions {
		encodedName, displayName, projectPath := projectInfoForCWD(session.CWD)
		session.ProjectName = projectName(session.CWD)

		project := projectsByKey[encodedName]
		if project == nil {
			project = &parser.Project{
				Name:        displayName,
				EncodedName: encodedName,
				Path:        projectPath,
			}
			projectsByKey[encodedName] = project
		}

		session.Provider = ProviderID
		project.Sessions = append(project.Sessions, session)
		if project.LastModified.IsZero() || session.EndTime.After(project.LastModified) {
			project.LastModified = session.EndTime
		}
	}

	projects := make([]*parser.Project, 0, len(projectsByKey))
	for _, project := range projectsByKey {
		project.Provider = ProviderID
		sort.Slice(project.Sessions, func(i, j int) bool {
			return project.Sessions[i].EndTime.After(project.Sessions[j].EndTime)
		})
		if project.LastModified.IsZero() && len(project.Sessions) > 0 {
			project.LastModified = project.Sessions[0].EndTime
		}
		projects = append(projects, project)
	}

	sort.Slice(projects, func(i, j int) bool {
		return projects[i].LastModified.After(projects[j].LastModified)
	})

	return projects, nil
}

func (b *Backend) ListSessions(query catalog.SessionQuery) ([]*parser.Session, error) {
	threadNames, err := b.readThreadNames()
	if err != nil {
		return nil, err
	}

	sessions, err := b.discoverSessions(threadNames)
	if err != nil {
		return nil, err
	}

	var projects []*parser.Project
	projectsByKey := make(map[string]*parser.Project)
	for _, session := range sessions {
		encodedName, displayName, projectPath := projectInfoForCWD(session.CWD)
		session.ProjectName = projectName(session.CWD)
		session.Provider = ProviderID

		project := projectsByKey[encodedName]
		if project == nil {
			project = &parser.Project{
				Name:        displayName,
				EncodedName: encodedName,
				Path:        projectPath,
				Provider:    ProviderID,
			}
			projectsByKey[encodedName] = project
			projects = append(projects, project)
		}
		project.Sessions = append(project.Sessions, session)
		if project.LastModified.IsZero() || session.EndTime.After(project.LastModified) {
			project.LastModified = session.EndTime
		}
	}

	return catalog.ApplySessionQuery(projects, query), nil
}

func (b *Backend) FindProject(name string) (*parser.Project, error) {
	projects, err := b.DiscoverProjects()
	if err != nil {
		return nil, err
	}

	if found := catalog.FindProjects(projects, name); len(found) > 0 {
		return found[0], nil
	}
	return nil, nil
}

func (b *Backend) FindSession(projectName, sessionID string) (*parser.Session, error) {
	projects, err := b.DiscoverProjects()
	if err != nil {
		return nil, err
	}
	if projectName != "" {
		projects = catalog.FindProjects(projects, projectName)
	}
	session, err := parser.FindSessionByID(parser.AllSessions(projects), sessionID)
	if session != nil {
		session.Provider = ProviderID
	}
	return session, err
}

// FindSessionFiles finds rollouts by the id in their name, one for each
// id: of a thread in several files the one that the list shows.
func (b *Backend) FindSessionFiles(prefix string) []parser.SessionFile {
	files, _ := b.rolloutFiles() // what cannot be listed is not found here
	var ids []string
	byID := map[string][]string{}
	for _, path := range files {
		m := rolloutName.FindStringSubmatch(filepath.Base(path))
		if m == nil || !strings.HasPrefix(m[1], prefix) {
			continue
		}
		if byID[m[1]] == nil {
			ids = append(ids, m[1])
		}
		byID[m[1]] = append(byID[m[1]], path)
	}
	found := make([]parser.SessionFile, 0, len(ids))
	for _, id := range ids {
		file := parser.SessionFile{ID: id, Path: byID[id][0]}
		if len(byID[id]) > 1 {
			var shown *parser.Session
			for _, path := range byID[id] {
				if s := b.cachedQuickParse(path); s != nil && shouldReplaceSession(shown, s) {
					shown, file.Path = s, path
				}
			}
		}
		found = append(found, file)
	}
	return found
}

func (b *Backend) ParseSession(filePath string) (*parser.Session, error) {
	threadNames, err := b.readThreadNames()
	if err != nil {
		return nil, err
	}
	return b.parseThread(nil, filePath, threadNames)
}

// ParseForSearch reads a thread for a search (see parser.Search).
func (b *Backend) ParseForSearch(find *parser.Search, filePath string) (*parser.Session, error) {
	return b.parseThread(find, filePath, nil)
}

func (b *Backend) parseThread(find *parser.Search, filePath string, threadNames map[string]string) (*parser.Session, error) {
	s, err := b.parseSession(find, filePath, threadNames)
	if err != nil || s == nil {
		return s, err
	}
	s.Provider = ProviderID
	return s, nil
}

func (b *Backend) discoverSessions(threadNames map[string]string) ([]*parser.Session, error) {
	files, err := b.rolloutFiles()
	if err != nil {
		return nil, err
	}

	parser.WarmMeta(files, func(file string) (*parser.Session, bool) {
		session := b.quickParseOrSkip(file)
		return session, session != nil
	})

	sessionsByID := make(map[string]*parser.Session)
	for _, filePath := range files {
		session := b.cachedQuickParse(filePath)
		if session == nil {
			continue
		}
		// Thread names live in a separate mutable store, so they are
		// applied after the (cacheable) file parse — a rename shows up
		// on the next discovery even when the rollout file is unchanged.
		session.Summary = chooseSummary(threadNames[session.ID], session.Summary)
		if session.Label() == "" {
			session.Title = session.AgentName // nobody typed a prompt into a helper
		}

		key := session.ID
		if key == "" {
			key = filePath
		}

		existing := sessionsByID[key]
		if shouldReplaceSession(existing, session) {
			sessionsByID[key] = session
		}
	}
	parser.FlushMetaCache()

	sessions := make([]*parser.Session, 0, len(sessionsByID))
	for _, session := range sessionsByID {
		sessions = append(sessions, session)
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].EndTime.After(sessions[j].EndTime)
	})

	return sessions, nil
}

func (b *Backend) rolloutFiles() ([]string, error) {
	return RolloutFiles(b.sessionsDir, b.archivedDir)
}

func (b *Backend) readThreadNames() (map[string]string, error) {
	path := filepath.Join(b.home, sessionIndexFile)
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	defer file.Close()

	type sessionIndexEntry struct {
		ID         string `json:"id"`
		ThreadName string `json:"thread_name"`
	}

	names := make(map[string]string)
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBufferBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var entry sessionIndexEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}

		if entry.ID == "" {
			continue
		}

		name := strings.TrimSpace(entry.ThreadName)
		if name != "" {
			names[entry.ID] = name
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	return names, nil
}

// cachedQuickParse returns discovery metadata for one rollout file,
// consulting the persistent metadata cache before paying a full-file
// scan. Cached sessions carry the raw first-user summary; thread-name
// resolution happens in discoverSessions on every pass.
func (b *Backend) cachedQuickParse(filePath string) *parser.Session {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil
	}
	if cached, hit := parser.MetaLookup(filePath, info.ModTime(), info.Size()); hit {
		return cached
	}
	session := b.quickParseOrSkip(filePath)
	if session == nil {
		return nil
	}
	parser.MetaStore(filePath, info.ModTime(), info.Size(), session)
	return session
}

// quickParseOrSkip is quickParseSession for a list: a rollout that cannot
// be read is named on stderr and left out.
func (b *Backend) quickParseOrSkip(filePath string) *parser.Session {
	info, err := os.Stat(filePath)
	if err != nil || knownUnreadable(filePath, info) {
		return nil
	}
	session, err := b.quickParseSession(filePath)
	if err != nil {
		skipUnreadable(filePath, info, err)
		return nil
	}
	return session
}

func (b *Backend) quickParseSession(filePath string) (*parser.Session, error) {
	file, err := openThread(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	sessionID := strings.TrimSuffix(parser.PlainName(filepath.Base(filePath)), ".jsonl")
	identified := false // by the first session_meta; a fork's file has its parent's behind it
	var own ownUsage
	reviewOf, parentID, agentName := "", "", ""
	var watch threadWatch
	threadName := "" // from in-file thread_name_updated events only (cacheable)
	summary := ""
	meta := parser.SessionMeta{}
	stats := parser.SessionStats{}
	var firstTime time.Time
	var lastTime time.Time
	seenToolCallIDs := make(map[string]bool)
	seenCompletedMessageIDs := make(map[string]bool)
	legacyMessageCount := 0
	legacyUserPrompts := 0
	completedMessageCount := 0
	completedUserPrompts := 0
	completedSummary := ""
	code := newCodeMode()
	currentModel := ""
	var meter usageMeter

	// Messages come as events, as completed items, or as both; the figures
	// below prefer the items, so the shape is kept for each and picked then.
	var shape, itemShape parser.ShapeBuilder
	countToolCall := func(callID, tool string, input any) {
		callID = strings.TrimSpace(callID)
		if callID != "" {
			if seenToolCallIDs[callID] {
				return
			}
			seenToolCallIDs[callID] = true
		}
		stats.ToolCalls++
		w := parser.ToolWeight(normalizeToolName(tool), input)
		shape.Did(w)
		itemShape.Did(w)
	}

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBufferBytes)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var rollout rolloutLine
		if err := json.Unmarshal([]byte(line), &rollout); err != nil {
			continue
		}

		ts := parseTimestamp(rollout.Timestamp)
		recordTimestampValue(ts, &firstTime, &lastTime)

		switch rollout.Type {
		case "session_meta":
			var payload sessionMetaPayload
			if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
				continue
			}
			if payload.ID != "" && !identified {
				identified = true
				sessionID, reviewOf, own.child = payload.ID, payload.reviewOf(), payload.child()
				parentID, agentName = payload.spawned()
			}
			if meta.CWD == "" && payload.CWD != "" {
				meta.CWD = payload.CWD
			}
			if meta.Version == "" && payload.CLIKeyVersion != "" {
				meta.Version = payload.CLIKeyVersion
			}
			if meta.GitBranch == "" && payload.Git != nil && payload.Git.Branch != nil {
				meta.GitBranch = strings.TrimSpace(*payload.Git.Branch)
			}

		case "turn_context":
			var payload turnContextPayload
			if err := json.Unmarshal(rollout.Payload, &payload); err == nil && payload.Model != "" {
				currentModel = payload.Model
				if meta.Model == "" {
					meta.Model = payload.Model
				}
			}

		case "event_msg":
			var header rolloutEventHeader
			if err := json.Unmarshal(rollout.Payload, &header); err != nil {
				continue
			}
			watch.event(header.Type, rollout.Payload)
			meter.speed = watch.speed

			switch header.Type {
			case "user_message":
				legacyMessageCount++
				legacyUserPrompts++
				shape.Ask()

				var payload userMessagePayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil && summary == "" {
					summary = userMessagePreview(payload)
				}

			case "agent_message":
				legacyMessageCount++
				shape.Did(parser.Said)

			case "item_completed":
				if rec := decodeRecord(rollout.Payload, ts); rec != nil {
					code.record(rec, lineNum, nil)
					continue
				}
				message, ok := DecodeCompletedTurnMessage(rollout.Payload)
				if !ok || (message.ID != "" && seenCompletedMessageIDs[message.ID]) {
					continue
				}
				if message.ID != "" {
					seenCompletedMessageIDs[message.ID] = true
				}
				completedMessageCount++
				if message.Role == "user" {
					completedUserPrompts++
					itemShape.Ask()
					if completedSummary == "" {
						completedSummary = stripUserMessagePrefix(message.Text)
					}
				}

			case "exec_command_end":
				var payload execCommandEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "exec_command", nil)
				} else {
					stats.ToolCalls++
				}

			case "patch_apply_end":
				var payload patchApplyEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "apply_patch", nil)
				} else {
					stats.ToolCalls++
				}

			case "web_search_end":
				var payload webSearchEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "WebSearch", nil)
				} else {
					stats.ToolCalls++
				}

			case "mcp_tool_call_end":
				var payload mcpToolCallEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "mcp", nil)
				} else {
					stats.ToolCalls++
				}

			case "dynamic_tool_call_response":
				var payload dynamicToolCallResponsePayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "tool", nil)
				} else {
					stats.ToolCalls++
				}

			case "view_image_tool_call":
				var payload viewImageToolCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "view_image", nil)
				} else {
					stats.ToolCalls++
				}

			case "token_count":
				var payload tokenCountPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil && payload.Info != nil {
					// Codex input_tokens INCLUDES cached_input_tokens
					// (upstream: non_cached_input = input - cached); ccx
					// carries input exclusive of cache reads, matching
					// Anthropic semantics.
					total := own.of(payload.Info)
					stats.InputTokens = clampNonNegative(total.InputTokens - total.CachedInputTokens)
					stats.CacheReadTokens = total.CachedInputTokens
					stats.OutputTokens = total.OutputTokens
					meter.read(total, payload.Info.LastTokenUsage, currentModel, ts)
				}

			case "thread_name_updated":
				var payload threadNameUpdatedPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil && payload.ThreadName != nil {
					threadName = strings.TrimSpace(*payload.ThreadName)
				}
			}

		case "response_item":
			var header responseItemHeader
			if err := json.Unmarshal(rollout.Payload, &header); err != nil {
				continue
			}
			switch header.Type {
			case "function_call":
				var payload functionCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, payload.Name, parseJSONString(payload.Arguments))
					code.direct(payload)
					watch.Called(payload.CallID, normalizeToolName(payload.Name), ts)
				} else {
					stats.ToolCalls++
				}

			case "function_call_output":
				var payload functionCallOutputPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					watch.Returned(payload.CallID)
					code.directReturned(payload.CallID, payload.Output, ts)
				}

			case "custom_tool_call":
				var payload customToolCallPayload
				err := json.Unmarshal(rollout.Payload, &payload)
				watch.Called(payload.CallID, normalizeToolName(payload.Name), ts)
				if err != nil {
					stats.ToolCalls++
				} else if !code.call(payload, ts, nil) {
					countToolCall(payload.CallID, payload.Name, payload.Input)
				} else {
					// Its calls are counted when they are known; in the shape a
					// script is one act, as heavy as the heaviest of them.
					w := parser.ToolWeight(payload.Name, payload.Input)
					shape.Did(w)
					itemShape.Did(w)
				}

			case "custom_tool_call_output":
				var payload customToolCallOutputPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					watch.Returned(payload.CallID)
					code.returned(payload.CallID, payload.Output, ts, lineNum, nil)
				}

			case "web_search_call":
				var payload webSearchCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil {
					countToolCall(payload.CallID, "WebSearch", nil)
				} else {
					stats.ToolCalls++
				}
			case "reasoning":
				// encrypted content, nothing useful to count
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	code.link(func(id string) bool { return seenToolCallIDs[id] })
	stats.ToolCalls += code.place()
	if completedMessageCount > 0 {
		stats.MessageCount = completedMessageCount
		stats.UserPrompts = completedUserPrompts
		summary = completedSummary
		shape = itemShape
	} else {
		stats.MessageCount = legacyMessageCount
		stats.UserPrompts = legacyUserPrompts
	}

	if firstTime.IsZero() || lastTime.IsZero() {
		if info, err := os.Stat(filePath); err == nil {
			if firstTime.IsZero() {
				firstTime = info.ModTime()
			}
			if lastTime.IsZero() {
				lastTime = info.ModTime()
			}
		}
	}
	stats.DurationSeconds = durationSeconds(firstTime, lastTime)

	// Priced request by request, as in the full parse: what a request costs
	// can depend on its length, so the totals alone do not say.
	stats.CostUSD, stats.UnpricedTokens = meter.cost, meter.unpriced

	session := &parser.Session{
		ID:          sessionID,
		FilePath:    filePath,
		ProjectName: projectName(meta.CWD),
		ReviewOf:    reviewOf,
		ParentID:    parentID,
		AgentName:   agentName,
		Summary:     chooseSummary(threadName, summary),
		StartTime:   firstTime,
		EndTime:     lastTime,
		Stats:       stats,
		Version:     meta.Version,
		GitBranch:   meta.GitBranch,
		CWD:         meta.CWD,
		Model:       meta.Model,
		Shape:       shape.Shape(),
		Models:      meter.models,
		Spent:       meter.spent,
	}
	watch.Put(session)
	return session, nil
}

func (b *Backend) parseSession(find *parser.Search, filePath string, threadNames map[string]string) (*parser.Session, error) {
	useCompletedTurnMessages, err := hasCompletedTurnMessages(filePath)
	if err != nil {
		return nil, err
	}
	file, err := openThread(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	sessionID := strings.TrimSuffix(parser.PlainName(filepath.Base(filePath)), ".jsonl")
	identified := false // by the first session_meta; a fork's file has its parent's behind it
	var own ownUsage
	reviewOf, parentID, agentName := "", "", ""
	var watch threadWatch
	threadName := strings.TrimSpace(threadNames[sessionID])
	sessionVersion := ""
	sessionBranch := ""
	sessionCWD := ""
	currentModel := ""
	firstUserSummary := ""
	stats := parser.SessionStats{}
	var firstTime time.Time
	var lastTime time.Time
	var messages []*parser.Message
	seenCompletedMessageIDs := make(map[string]bool)
	pendingTools := make(map[string]pendingToolCall)
	handledCallIDs := make(map[string]bool)
	completedCallIDs := make(map[string]bool)
	code := newCodeMode()
	// Tracks the running token totals seen in the most recent
	// token_count event AND the index into messages beyond which we
	// haven't yet attributed. On each token_count, we distribute the
	// delta-since-last-event across every untagged assistant in
	// messages[usageWatermark:], then advance the watermark. This
	// handles multi-assistant turns (reasoning + agent_message) and
	// turns that produce multiple agent_message events between
	// token_count events.
	var meter usageMeter
	var pendingUsageDelta parser.MessageUsage
	usageWatermark := 0

	// Codex 0.120.0+ rollouts occasionally emit the same user_message
	// event twice in a row (byte-identical payload, identical
	// timestamp) as part of resume/replay. Track the last seen one so
	// we can drop immediate duplicates — if we don't, the session
	// page shows the same prompt twice at the top before anything
	// else renders and users think the UI is broken.
	var lastUserMessageText string
	var lastUserMessageTS time.Time

	// Watermark into len(messages) at the moment the MOST RECENT
	// event_msg/web_search_end finished emitting a fresh tool pair.
	// Used by the response_item/web_search_call handler to detect
	// that the just-arriving response_item is a redundant echo of
	// a search we already represented, and skip its emission.
	// See the long comment on the web_search_end / web_search_call
	// cases below for the event-order explanation.
	lastWebSearchClosedAt := -1

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScannerBufferBytes)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := bytes.TrimSpace(scanner.Bytes())
		if find != nil {
			if err := find.Err(); err != nil {
				return nil, err
			}
			line = searchLine(find, line)
		}
		if len(line) == 0 {
			continue
		}

		var rollout rolloutLine
		if err := json.Unmarshal(line, &rollout); err != nil {
			continue
		}

		ts := parseTimestamp(rollout.Timestamp)
		recordTimestampValue(ts, &firstTime, &lastTime)
		msgCountBefore := len(messages)

		switch rollout.Type {
		case "session_meta":
			var payload sessionMetaPayload
			if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
				continue
			}
			if payload.ID != "" && !identified {
				identified = true
				sessionID, reviewOf, own.child = payload.ID, payload.reviewOf(), payload.child()
				parentID, agentName = payload.spawned()
				if threadName == "" {
					threadName = strings.TrimSpace(threadNames[payload.ID])
				}
			}
			if sessionVersion == "" && payload.CLIKeyVersion != "" {
				sessionVersion = payload.CLIKeyVersion
			}
			if sessionCWD == "" && payload.CWD != "" {
				sessionCWD = payload.CWD
			}
			if sessionBranch == "" && payload.Git != nil && payload.Git.Branch != nil {
				sessionBranch = strings.TrimSpace(*payload.Git.Branch)
			}

		case "turn_context":
			var payload turnContextPayload
			if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
				continue
			}
			if sessionCWD == "" && payload.CWD != "" {
				sessionCWD = payload.CWD
			}
			if payload.Model != "" {
				currentModel = payload.Model
			}

		case "event_msg":
			var header rolloutEventHeader
			if err := json.Unmarshal(rollout.Payload, &header); err != nil {
				continue
			}
			watch.event(header.Type, rollout.Payload)
			meter.speed = watch.speed

			switch header.Type {
			case "user_message":
				if useCompletedTurnMessages {
					continue
				}
				var payload userMessagePayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				text := userMessagePreview(payload)
				if text == "" {
					text = "(empty)"
				}
				// Drop immediate duplicates: Codex rollouts sometimes
				// replay the first user message. Matches same text AND
				// same-or-close timestamp (within 2s) so we only collapse
				// the replay case, never a user who legitimately pasted
				// the same thing twice minutes apart.
				if text == lastUserMessageText && !ts.IsZero() && !lastUserMessageTS.IsZero() &&
					absDuration(ts.Sub(lastUserMessageTS)) < 2*time.Second {
					continue
				}
				lastUserMessageText = text
				lastUserMessageTS = ts

				if firstUserSummary == "" {
					firstUserSummary = text
				}
				stats.MessageCount++
				stats.UserPrompts++
				messages = append(messages, newMessage(
					fmt.Sprintf("codex-user-%d", lineNum),
					"user",
					parser.KindUserPrompt,
					ts,
					currentModel,
					parser.ContentBlock{Type: "text", Text: text},
				))

			case "agent_message":
				if useCompletedTurnMessages {
					continue
				}
				var payload agentMessagePayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				stats.MessageCount++
				messages = append(messages, newMessage(
					fmt.Sprintf("codex-assistant-%d", lineNum),
					"assistant",
					parser.KindAssistant,
					ts,
					currentModel,
					agentBlocks(SplitThinking(payload.Message))...,
				))

			case "item_completed":
				if rec := decodeRecord(rollout.Payload, ts); rec != nil {
					// Holds the call's result if it came after its script
					// returned; dropped below if not.
					late := newMessage(fmt.Sprintf("codex-tool-result-%d", lineNum), "user", parser.KindToolResult, ts, currentModel)
					messages = append(messages, late)
					code.record(rec, lineNum, late)
					break
				}
				if !useCompletedTurnMessages {
					continue
				}
				message, ok := DecodeCompletedTurnMessage(rollout.Payload)
				if !ok || (message.ID != "" && seenCompletedMessageIDs[message.ID]) {
					continue
				}
				if message.ID != "" {
					seenCompletedMessageIDs[message.ID] = true
				}
				messageID := message.ID
				if messageID == "" {
					messageID = fmt.Sprintf("codex-%s-%d", message.Role, lineNum)
				}
				if message.Role == "user" {
					text := stripUserMessagePrefix(message.Text)
					if text == "" {
						text = "(empty)"
					}
					if firstUserSummary == "" {
						firstUserSummary = text
					}
					stats.MessageCount++
					stats.UserPrompts++
					messages = append(messages, newMessage(
						messageID,
						"user",
						parser.KindUserPrompt,
						ts,
						currentModel,
						parser.ContentBlock{Type: "text", Text: text},
					))
				} else {
					stats.MessageCount++
					messages = append(messages, newMessage(
						messageID,
						"assistant",
						parser.KindAssistant,
						ts,
						currentModel,
						agentBlocks(message.Thinking, message.Text)...,
					))
				}

			case "task_complete":
				code.turnOver(rollout.Payload)

			case "turn_aborted":
				code.turnOver(rollout.Payload)
				// The human stopped the turn (Esc / Ctrl-C). Codex's
				// counterpart of Claude Code's "[Request interrupted
				// by user]": a harness marker, never an exchange
				// anchor, counted by trace as an interrupt.
				var payload turnAbortedPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if payload.Reason == "" || payload.Reason == "interrupted" {
					messages = append(messages, newMessage(
						fmt.Sprintf("codex-interrupt-%d", lineNum),
						"user",
						parser.KindInterrupt,
						ts,
						currentModel,
						parser.ContentBlock{Type: "text", Text: "[Turn interrupted by user]"},
					))
				}

			case "agent_reasoning", "agent_reasoning_raw_content":
				var payload agentReasoningPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				messages = append(messages, newMessage(
					fmt.Sprintf("codex-thinking-%d", lineNum),
					"assistant",
					parser.KindAssistant,
					ts,
					currentModel,
					parser.ContentBlock{Type: "thinking", Text: payload.Text},
				))

			case "exec_command_end":
				var payload execCommandEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if handledCallIDs[payload.CallID] {
					if tool, ok := pendingTools[payload.CallID]; ok {
						messages = append(messages, newToolResultMessage(
							lineNum,
							ts,
							currentModel,
							fallbackToolName(tool.Name),
							payload.CallID,
							map[string]any{
								"stdout":    payload.Stdout,
								"stderr":    payload.Stderr,
								"output":    chooseToolOutput(payload.FormattedOutput, payload.AggregatedOutput, payload.Stdout, payload.Stderr),
								"exit_code": payload.ExitCode,
								"status":    payload.Status,
								"duration":  payload.Duration,
							},
							payload.ExitCode != 0,
						))
						delete(pendingTools, payload.CallID)
						completedCallIDs[payload.CallID] = true
					}
					continue
				}
				stats.ToolCalls++
				messages = append(messages, toolPairMessages(
					lineNum,
					ts,
					currentModel,
					"Bash",
					payload.CallID,
					map[string]any{
						"argv":    payload.Command,
						"command": strings.Join(payload.Command, " "),
						"cwd":     payload.CWD,
						"source":  payload.Source,
					},
					map[string]any{
						"stdout":    payload.Stdout,
						"stderr":    payload.Stderr,
						"output":    chooseToolOutput(payload.FormattedOutput, payload.AggregatedOutput, payload.Stdout, payload.Stderr),
						"exit_code": payload.ExitCode,
						"status":    payload.Status,
						"duration":  payload.Duration,
					},
					payload.ExitCode != 0,
				)...)
				completedCallIDs[payload.CallID] = true

			case "patch_apply_end":
				var payload patchApplyEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if handledCallIDs[payload.CallID] {
					if tool, ok := pendingTools[payload.CallID]; ok {
						messages = append(messages, newToolResultMessage(
							lineNum,
							ts,
							currentModel,
							fallbackToolName(tool.Name),
							payload.CallID,
							map[string]any{
								"stdout":  payload.Stdout,
								"stderr":  payload.Stderr,
								"success": payload.Success,
								"status":  payload.Status,
								"changes": payload.Changes,
							},
							!payload.Success,
						))
						delete(pendingTools, payload.CallID)
						completedCallIDs[payload.CallID] = true
					}
					continue
				}
				stats.ToolCalls++
				messages = append(messages, toolPairMessages(
					lineNum,
					ts,
					currentModel,
					"ApplyPatch",
					payload.CallID,
					map[string]any{"changes": payload.Changes},
					map[string]any{
						"stdout":  payload.Stdout,
						"stderr":  payload.Stderr,
						"success": payload.Success,
						"status":  payload.Status,
						"changes": payload.Changes,
					},
					!payload.Success,
				)...)
				completedCallIDs[payload.CallID] = true

			case "web_search_end":
				var payload webSearchEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if handledCallIDs[payload.CallID] {
					// Legacy format: a prior response_item/web_search_call
					// already registered this call_id. Emit the tool_result
					// to complete the pair.
					if tool, ok := pendingTools[payload.CallID]; ok {
						messages = append(messages, newToolResultMessage(
							lineNum,
							ts,
							currentModel,
							fallbackToolName(tool.Name),
							payload.CallID,
							map[string]any{
								"query":  payload.Query,
								"action": payload.Action,
							},
							false,
						))
						delete(pendingTools, payload.CallID)
						completedCallIDs[payload.CallID] = true
					}
					continue
				}
				// Codex 0.120.0+ event order: event_msg/web_search_end
				// arrives BEFORE the corresponding response_item/
				// web_search_call, and the latter carries an empty
				// call_id, so handledCallIDs never records it. We
				// become the authoritative source: emit a full
				// toolPair (tool_use + tool_result) here, and the
				// subsequent response_item handler will detect a
				// recent WebSearch completion via lastWebSearchClosedAt
				// and skip its own orphan emission.
				stats.ToolCalls++
				messages = append(messages, toolPairMessages(
					lineNum,
					ts,
					currentModel,
					"WebSearch",
					payload.CallID,
					map[string]any{"query": payload.Query},
					map[string]any{
						"query":  payload.Query,
						"action": payload.Action,
					},
					false,
				)...)
				completedCallIDs[payload.CallID] = true
				lastWebSearchClosedAt = len(messages)

			case "mcp_tool_call_end":
				var payload mcpToolCallEndPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if handledCallIDs[payload.CallID] {
					continue
				}
				stats.ToolCalls++
				toolName := strings.TrimSpace(payload.Invocation.Tool)
				if toolName == "" {
					toolName = "MCP"
				}
				messages = append(messages, toolPairMessages(
					lineNum,
					ts,
					currentModel,
					toolName,
					payload.CallID,
					map[string]any{
						"server":    payload.Invocation.Server,
						"tool":      payload.Invocation.Tool,
						"arguments": payload.Invocation.Arguments,
					},
					map[string]any{
						"server":   payload.Invocation.Server,
						"result":   payload.Result,
						"duration": payload.Duration,
					},
					false,
				)...)
				completedCallIDs[payload.CallID] = true

			case "dynamic_tool_call_response":
				var payload dynamicToolCallResponsePayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if handledCallIDs[payload.CallID] {
					continue
				}
				stats.ToolCalls++
				toolName := strings.TrimSpace(payload.Tool)
				if toolName == "" {
					toolName = "DynamicTool"
				}
				messages = append(messages, toolPairMessages(
					lineNum,
					ts,
					currentModel,
					toolName,
					payload.CallID,
					map[string]any{"arguments": payload.Arguments},
					map[string]any{
						"content_items": payload.ContentItems,
						"success":       payload.Success,
						"error":         payload.Error,
						"duration":      payload.Duration,
					},
					!payload.Success,
				)...)
				completedCallIDs[payload.CallID] = true

			case "view_image_tool_call":
				var payload viewImageToolCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if handledCallIDs[payload.CallID] {
					continue
				}
				stats.ToolCalls++
				messages = append(messages, toolPairMessages(
					lineNum,
					ts,
					currentModel,
					"ViewImage",
					payload.CallID,
					map[string]any{"path": payload.Path},
					map[string]any{"path": payload.Path},
					false,
				)...)
				completedCallIDs[payload.CallID] = true

			case "token_count":
				var payload tokenCountPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil && payload.Info != nil {
					total := own.of(payload.Info)
					if pendingUsageDelta.Total() > 0 && usageWatermark <= len(messages) {
						if hasUntaggedAssistant(messages[usageWatermark:]) {
							distributeCodexDelta(messages[usageWatermark:], pendingUsageDelta)
							usageWatermark = len(messages)
							pendingUsageDelta = parser.MessageUsage{}
						}
					}
					// Session-level aggregate (latest snapshot wins — Codex
					// always emits running totals, not deltas). Codex
					// input_tokens INCLUDES cached_input_tokens (upstream:
					// non_cached_input = input - cached); ccx carries input
					// exclusive of cache reads, matching Anthropic
					// semantics, so cost and display never bill a cached
					// token twice.
					stats.InputTokens = clampNonNegative(total.InputTokens - total.CachedInputTokens)
					stats.CacheReadTokens = total.CachedInputTokens
					stats.OutputTokens = total.OutputTokens

					// Per-message attribution: distribute what was used
					// since the last token_count event evenly across every
					// untagged assistant message since then.
					//
					// Even-split isn't perfectly accurate per-message for
					// multi-assistant turns (reasoning + agent_message +
					// another agent_message), but the per-TURN aggregation
					// the UI displays reassembles correctly because each
					// turn sums all its messages. Without this fix, only
					// the latest assistant got tokens and all earlier
					// ones in the burst showed $0.00.
					delta := meter.read(total, payload.Info.LastTokenUsage, currentModel, ts)
					if delta.Total() > 0 && usageWatermark <= len(messages) {
						if hasUntaggedAssistant(messages[usageWatermark:]) {
							distributeCodexDelta(messages[usageWatermark:], delta)
							usageWatermark = len(messages)
						} else {
							pendingUsageDelta = addUsage(pendingUsageDelta, delta)
						}
					}
				}

			case "thread_name_updated":
				var payload threadNameUpdatedPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err == nil && payload.ThreadName != nil {
					threadName = strings.TrimSpace(*payload.ThreadName)
				}
			}

		case "response_item":
			var header responseItemHeader
			if err := json.Unmarshal(rollout.Payload, &header); err != nil {
				continue
			}

			switch header.Type {
			case "function_call":
				var payload functionCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				stats.ToolCalls++
				code.direct(payload)
				toolName := normalizeToolName(payload.Name)
				watch.Called(payload.CallID, toolName, ts)
				toolInput := normalizeToolInput(toolName, parseJSONString(payload.Arguments))
				pendingTools[payload.CallID] = pendingToolCall{
					Name:  toolName,
					Input: toolInput,
				}
				handledCallIDs[payload.CallID] = true
				messages = append(messages, newToolUseMessage(
					lineNum,
					ts,
					currentModel,
					toolName,
					payload.CallID,
					toolInput,
				))

			case "function_call_output":
				var payload functionCallOutputPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				watch.Returned(payload.CallID)
				code.directReturned(payload.CallID, payload.Output, ts)
				if completedCallIDs[payload.CallID] {
					delete(pendingTools, payload.CallID)
					continue
				}
				tool := pendingTools[payload.CallID]
				output := toolOutput(payload.Output)
				messages = append(messages, newToolResultMessage(
					lineNum,
					ts,
					currentModel,
					fallbackToolName(tool.Name),
					payload.CallID,
					output,
					callFailed(tool.Name, parseEmbeddedJSON(payload.Output)),
				))
				delete(pendingTools, payload.CallID)
				completedCallIDs[payload.CallID] = true

			case "custom_tool_call":
				var payload customToolCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				toolName := normalizeToolName(payload.Name)
				watch.Called(payload.CallID, toolName, ts)
				toolInput := parseEmbeddedJSON(payload.Input)
				use := newToolUseMessage(lineNum, ts, currentModel, toolName, payload.CallID, toolInput)
				messages = append(messages, use)
				if code.call(payload, ts, use) {
					break
				}
				stats.ToolCalls++
				handledCallIDs[payload.CallID] = true
				pendingTools[payload.CallID] = pendingToolCall{
					Name:  toolName,
					Input: toolInput,
				}

			case "custom_tool_call_output":
				var payload customToolCallOutputPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				watch.Returned(payload.CallID)
				result := newMessage(fmt.Sprintf("codex-tool-result-%d", lineNum), "user", parser.KindToolResult, ts, currentModel)
				if code.returned(payload.CallID, payload.Output, ts, lineNum, result) {
					messages = append(messages, result)
					break
				}
				if completedCallIDs[payload.CallID] {
					delete(pendingTools, payload.CallID)
					continue
				}
				tool := pendingTools[payload.CallID]
				output := toolOutput(payload.Output)
				messages = append(messages, newToolResultMessage(
					lineNum,
					ts,
					currentModel,
					fallbackToolName(tool.Name),
					payload.CallID,
					output,
					callFailed(tool.Name, parseEmbeddedJSON(payload.Output)),
				))
				delete(pendingTools, payload.CallID)
				completedCallIDs[payload.CallID] = true

			case "web_search_call":
				var payload webSearchCallPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				// Codex 0.120.0+ emits this response_item AFTER the
				// corresponding event_msg/web_search_end and with an
				// empty call_id. If we just closed a WebSearch in
				// the immediately preceding messages, this
				// response_item is a redundant echo — skip the
				// emission to avoid the double-count. The
				// lastWebSearchClosedAt watermark is only bumped
				// when web_search_end emitted a fresh tool pair
				// (i.e., it wasn't merging into a prior handled
				// call_id).
				if payload.CallID == "" && lastWebSearchClosedAt == len(messages) {
					continue
				}
				stats.ToolCalls++
				query := ""
				if payload.Action != nil {
					query = payload.Action.Query
				}
				if payload.CallID != "" {
					handledCallIDs[payload.CallID] = true
					pendingTools[payload.CallID] = pendingToolCall{
						Name:  "WebSearch",
						Input: map[string]any{"query": query},
					}
				}
				messages = append(messages, newToolUseMessage(
					lineNum,
					ts,
					currentModel,
					"WebSearch",
					payload.CallID,
					map[string]any{"query": query},
				))

			case "reasoning":
				var payload reasoningPayload
				if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
					continue
				}
				if len(payload.Summary) > 0 {
					var summaryText string
					for _, item := range payload.Summary {
						if s, ok := item.(string); ok && s != "" {
							if summaryText != "" {
								summaryText += "\n"
							}
							summaryText += s
						}
					}
					if summaryText != "" {
						messages = append(messages, newMessage(
							fmt.Sprintf("codex-thinking-%d", lineNum),
							"assistant",
							parser.KindAssistant,
							ts,
							currentModel,
							parser.ContentBlock{Type: "thinking", Text: summaryText},
						))
					}
				}
			}

		case "compacted":
			var payload compactedPayload
			if err := json.Unmarshal(rollout.Payload, &payload); err != nil {
				continue
			}
			messages = append(messages, newCompactMessage(
				lineNum,
				ts,
				currentModel,
				payload.Message,
			))
		}

		if len(messages) > msgCountBefore && find == nil {
			record := string(line)
			for i := msgCountBefore; i < len(messages); i++ {
				messages[i].RawJSON = record
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if pendingUsageDelta.Total() > 0 && usageWatermark <= len(messages) {
		if hasUntaggedAssistant(messages[usageWatermark:]) {
			distributeCodexDelta(messages[usageWatermark:], pendingUsageDelta)
		}
	}
	stats.CostUSD, stats.UnpricedTokens = sumMessageCosts(messages)

	direct := code.link(func(id string) bool { return handledCallIDs[id] })
	stats.ToolCalls += code.place()
	messages = settleResults(messages, direct, code.alone)

	if firstTime.IsZero() || lastTime.IsZero() {
		if info, err := os.Stat(filePath); err == nil {
			if firstTime.IsZero() {
				firstTime = info.ModTime()
			}
			if lastTime.IsZero() {
				lastTime = info.ModTime()
			}
		}
	}
	stats.DurationSeconds = durationSeconds(firstTime, lastTime)

	session := &parser.Session{
		ID:           sessionID,
		FilePath:     filePath,
		ProjectName:  projectName(sessionCWD),
		ReviewOf:     reviewOf,
		ParentID:     parentID,
		AgentName:    agentName,
		Summary:      chooseSummary(threadName, firstUserSummary),
		StartTime:    firstTime,
		EndTime:      lastTime,
		RootMessages: buildMessageTree(messages),
		Stats:        stats,
		Version:      sessionVersion,
		GitBranch:    sessionBranch,
		CWD:          sessionCWD,
		Model:        currentModel,
		Models:       meter.models,
		Spent:        meter.spent,
	}
	if session.Label() == "" {
		session.Title = agentName
	}
	watch.Put(session)
	return session, nil
}

// agentBlocks is an agent message's content. Thinking alone leaves no
// text block, so it opens no step: a step is what the agent said and
// then did, for every provider.
func agentBlocks(thinking, said string) []parser.ContentBlock {
	if thinking == "" {
		return []parser.ContentBlock{{Type: "text", Text: said}}
	}
	blocks := []parser.ContentBlock{{Type: "thinking", Text: thinking}}
	if said != "" {
		blocks = append(blocks, parser.ContentBlock{Type: "text", Text: said})
	}
	return blocks
}

// settleResults drops the result messages nothing was put in, marks the
// calls whose record says they failed, and gives a record without a call
// one of its own.
func settleResults(messages []*parser.Message, records map[string]*record, alone []*record) []*parser.Message {
	calls := make(map[*parser.Message]*record, len(alone))
	for _, rec := range alone {
		calls[rec.message] = rec
	}
	kept := make([]*parser.Message, 0, len(messages)+len(alone))
	for _, m := range messages {
		if rec := calls[m]; rec != nil {
			call := rec.call()
			use := newMessage(fmt.Sprintf("codex-tool-use-%d", rec.line), "assistant", parser.KindAssistant, rec.start, m.Model, call.use)
			use.RawJSON = m.RawJSON
			m.Content = []parser.ContentBlock{*call.result}
			kept = append(kept, use, m)
			continue
		}
		if m.Kind == parser.KindToolResult {
			if len(m.Content) == 0 {
				continue
			}
			for i := range m.Content {
				if rec := records[m.Content[i].ToolID]; rec != nil && rec.failed {
					m.Content[i].IsError = true
				}
			}
		}
		kept = append(kept, m)
	}
	return kept
}

// The Codex app sends a prompt as the Markdown its editor makes of it: a
// backslash before every mark, one at the end of a line, and a bare address
// as a link to itself.
var (
	editorEscape = regexp.MustCompile("\\\\([`*_\\[\\]()#+.!~>{}|-]|\\s|$)")
	selfLink     = regexp.MustCompile(`\[(https?://[^\]\s]+)\]\((https?://[^)\s]+)\)`)
)

// typed is a prompt as the human saw it in that editor, for a title.
func typed(prompt string) string {
	prompt = editorEscape.ReplaceAllString(prompt, "$1")
	return strings.TrimSpace(selfLink.ReplaceAllString(prompt, "$1"))
}

func chooseSummary(threadName, firstUser string) string {
	if name := strings.TrimSpace(threadName); name != "" {
		// A name Codex cut from the prompt says less than the prompt.
		if stem, cut := strings.CutSuffix(name, "…"); cut && stem != "" && strings.HasPrefix(typed(firstUser), stem) {
			return typed(firstUser)
		}
		return name
	}
	if preview := typed(firstUser); preview != "" {
		return preview
	}
	return "(no summary)"
}

// projectName is what a person calls the place a session ran in: the
// directory. The encoded path stays the project's EncodedName, the key
// in links and one of the forms a project argument takes.
func projectName(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return unknownProjectEncodedName
	}
	return filepath.Base(filepath.Clean(cwd))
}

func projectInfoForCWD(cwd string) (encodedName, displayName, path string) {
	cleaned := strings.TrimSpace(cwd)
	if cleaned == "" {
		return unknownProjectEncodedName, unknownProjectName, ""
	}
	cleaned = filepath.Clean(cleaned)
	encoded := parser.EncodePath(cleaned)
	return encoded, parser.GetProjectDisplayName(encoded), cleaned
}

func shouldReplaceSession(existing, candidate *parser.Session) bool {
	if existing == nil {
		return true
	}

	existingArchived := isArchivedSession(existing.FilePath)
	candidateArchived := isArchivedSession(candidate.FilePath)
	if existingArchived != candidateArchived {
		return existingArchived && !candidateArchived
	}

	if candidate.EndTime.After(existing.EndTime) {
		return true
	}
	if existing.EndTime.Equal(candidate.EndTime) && candidate.StartTime.After(existing.StartTime) {
		return true
	}

	return false
}

func isArchivedSession(path string) bool {
	return strings.Contains(filepath.Clean(path), string(filepath.Separator)+archivedSessionsSubdir+string(filepath.Separator))
}

func recordTimestampValue(ts time.Time, first, last *time.Time) {
	if ts.IsZero() {
		return
	}
	if first.IsZero() || ts.Before(*first) {
		*first = ts
	}
	if last.IsZero() || ts.After(*last) {
		*last = ts
	}
}

func parseTimestamp(value string) time.Time {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if ts, err := time.Parse(layout, value); err == nil {
			return ts
		}
	}
	return time.Time{}
}

func durationSeconds(start, end time.Time) float64 {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return 0
	}
	return end.Sub(start).Seconds()
}

func stripUserMessagePrefix(text string) string {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, userMessagePrefix) {
		return strings.TrimSpace(strings.TrimPrefix(trimmed, userMessagePrefix))
	}
	return trimmed
}

func userMessagePreview(payload userMessagePayload) string {
	text := stripUserMessagePrefix(payload.Message)
	if text != "" {
		return text
	}
	if len(payload.Images) > 0 || len(payload.LocalImages) > 0 {
		return imageOnlyMessagePlaceholder
	}
	return ""
}

func newMessage(uuid, role string, kind parser.MessageKind, ts time.Time, model string, blocks ...parser.ContentBlock) *parser.Message {
	return &parser.Message{
		UUID:      uuid,
		Type:      role,
		Kind:      kind,
		Timestamp: ts,
		Content:   blocks,
		Model:     model,
	}
}

func newCompactMessage(lineNum int, ts time.Time, model, text string) *parser.Message {
	message := newMessage(
		fmt.Sprintf("codex-compact-%d", lineNum),
		"system",
		parser.KindCompactSummary,
		ts,
		model,
		parser.ContentBlock{Type: "text", Text: compactMessageText(text)},
	)
	message.IsCompacted = true
	return message
}

func compactMessageText(text string) string {
	if strings.TrimSpace(text) == "" {
		return "Context compacted"
	}
	return text
}

func newToolUseMessage(lineNum int, ts time.Time, model, toolName, toolID string, input any) *parser.Message {
	if toolID == "" {
		toolID = fmt.Sprintf("codex-tool-%d", lineNum)
	}
	return newMessage(
		fmt.Sprintf("codex-tool-use-%d", lineNum),
		"assistant",
		parser.KindAssistant,
		ts,
		model,
		parser.ContentBlock{
			Type:      "tool_use",
			ToolName:  toolName,
			ToolID:    toolID,
			ToolInput: input,
		},
	)
}

func newToolResultMessage(lineNum int, ts time.Time, model, toolName, toolID string, result any, isError bool) *parser.Message {
	if toolID == "" {
		toolID = fmt.Sprintf("codex-tool-%d", lineNum)
	}
	return newMessage(
		fmt.Sprintf("codex-tool-result-%d", lineNum),
		"user",
		parser.KindToolResult,
		ts,
		model,
		parser.ContentBlock{
			Type:       "tool_result",
			ToolName:   toolName,
			ToolID:     toolID,
			ToolResult: result,
			IsError:    isError,
		},
	)
}

func toolPairMessages(lineNum int, ts time.Time, model, toolName, toolID string, input, result any, isError bool) []*parser.Message {
	return []*parser.Message{
		newToolUseMessage(lineNum, ts, model, toolName, toolID, input),
		newToolResultMessage(lineNum, ts, model, toolName, toolID, result, isError),
	}
}

func chooseToolOutput(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func parseJSONString(value string) any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}

	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		return parsed
	}

	return value
}

func parseEmbeddedJSON(value any) any {
	text, ok := value.(string)
	if !ok {
		return value
	}

	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return text
	}
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return text
	}

	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		return parsed
	}

	return value
}

// toolOutput is a tool's output as text where it is text: content blocks
// joined, and {"output":...,"metadata":{"exit_code":N}} opened.
func toolOutput(value any) any {
	if blocks, ok := value.([]any); ok {
		return outputText(blocks)
	}
	parsed := parseEmbeddedJSON(value)
	if m, ok := parsed.(map[string]any); ok {
		out, isText := m["output"].(string)
		meta, isShell := m["metadata"].(map[string]any)
		if isText && isShell {
			if code, ok := meta["exit_code"].(float64); ok && code != 0 {
				return fmt.Sprintf("Exit code %d\n%s", int(code), out)
			}
			return out
		}
	}
	return parsed
}

func normalizeToolName(name string) string {
	switch strings.TrimSpace(name) {
	case "":
		return "Tool"
	case "exec_command", "shell_command", "shell":
		return "Bash"
	case "apply_patch":
		return "ApplyPatch"
	case "write_stdin":
		return "WriteStdin"
	case "update_plan":
		return "UpdatePlan"
	case "web__run":
		return "WebSearch"
	default:
		return name
	}
}

func fallbackToolName(name string) string {
	if strings.TrimSpace(name) == "" {
		return "Tool"
	}
	return name
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func buildMessageTree(messages []*parser.Message) []*parser.Message {
	var roots []*parser.Message
	var currentAnchor *parser.Message

	for _, message := range messages {
		if message.Kind == parser.KindUserPrompt || message.Kind == parser.KindCommand {
			roots = append(roots, message)
			currentAnchor = message
			continue
		}
		if message.Kind == parser.KindCompactSummary {
			roots = append(roots, message)
			continue
		}

		if currentAnchor == nil {
			roots = append(roots, message)
			continue
		}

		message.ParentUUID = currentAnchor.UUID
		currentAnchor.Children = append(currentAnchor.Children, message)
	}

	return roots
}

// latestAssistantWithoutUsage walks messages in reverse and returns
// the first assistant message without Usage. Kept for tests that
// already rely on it; new code should prefer distributeCodexDelta.
func latestAssistantWithoutUsage(messages []*parser.Message) *parser.Message {
	for i := len(messages) - 1; i >= 0; i-- {
		m := messages[i]
		if m == nil || m.Kind != parser.KindAssistant {
			continue
		}
		if m.Usage == nil {
			return m
		}
	}
	return nil
}

func hasUntaggedAssistant(messages []*parser.Message) bool {
	for _, m := range messages {
		if m == nil || m.Kind != parser.KindAssistant {
			continue
		}
		if m.Usage == nil {
			return true
		}
	}
	return false
}

func addUsage(a, b parser.MessageUsage) parser.MessageUsage {
	return parser.MessageUsage{
		InputTokens:       a.InputTokens + b.InputTokens,
		OutputTokens:      a.OutputTokens + b.OutputTokens,
		CacheReadTokens:   a.CacheReadTokens + b.CacheReadTokens,
		CacheCreateTokens: a.CacheCreateTokens + b.CacheCreateTokens,
		ReasoningTokens:   a.ReasoningTokens + b.ReasoningTokens,
		CostUSD:           a.CostUSD + b.CostUSD,
		Priced:            b.Priced && (a.Priced || a.Total() == 0),
	}
}

// sumMessageCosts returns the priced total and the token count that
// no pricing row covered, so a rollout on an unknown model reports
// "unpriced" instead of a zero that reads as free.
func sumMessageCosts(messages []*parser.Message) (float64, int) {
	var total float64
	var unpriced int
	for _, m := range messages {
		if m == nil || m.Usage == nil {
			continue
		}
		total += m.Usage.CostUSD
		if !m.Usage.Priced {
			unpriced += m.Usage.Total()
		}
	}
	return total, unpriced
}

// distributeCodexDelta evenly splits a token delta across every
// assistant message in `recent` that doesn't already carry Usage.
// The cost of the delta is split the same way.
//
// The distribution is even by count, not proportional to individual
// message output size, because Codex's wire format doesn't expose
// per-message counts — only running totals at checkpoints. The
// per-TURN aggregation the UI displays reassembles correctly since
// each turn sums all its messages, so the approximation is invisible
// at the turn level.
//
// If no untagged assistants exist in `recent`, the delta is silently
// dropped. This is correct: the delta is already reflected in the
// session-level stats, and there's no message to attach it to.
func distributeCodexDelta(recent []*parser.Message, delta parser.MessageUsage) {
	untagged := make([]*parser.Message, 0, len(recent))
	for _, m := range recent {
		if m == nil || m.Kind != parser.KindAssistant {
			continue
		}
		if m.Usage == nil {
			untagged = append(untagged, m)
		}
	}
	n := len(untagged)
	if n == 0 {
		return
	}

	share := parser.MessageUsage{
		InputTokens:       delta.InputTokens / n,
		OutputTokens:      delta.OutputTokens / n,
		CacheReadTokens:   delta.CacheReadTokens / n,
		CacheCreateTokens: delta.CacheCreateTokens / n,
		ReasoningTokens:   delta.ReasoningTokens / n,
		CostUSD:           delta.CostUSD / float64(n),
		Priced:            delta.Priced,
	}
	// First message absorbs any integer-division remainder so the sum
	// of per-message usage equals the delta exactly.
	remainder := parser.MessageUsage{
		InputTokens:       delta.InputTokens - share.InputTokens*n,
		OutputTokens:      delta.OutputTokens - share.OutputTokens*n,
		CacheReadTokens:   delta.CacheReadTokens - share.CacheReadTokens*n,
		CacheCreateTokens: delta.CacheCreateTokens - share.CacheCreateTokens*n,
		ReasoningTokens:   delta.ReasoningTokens - share.ReasoningTokens*n,
	}
	for i, m := range untagged {
		per := share
		if i == 0 {
			per.InputTokens += remainder.InputTokens
			per.OutputTokens += remainder.OutputTokens
			per.CacheReadTokens += remainder.CacheReadTokens
			per.CacheCreateTokens += remainder.CacheCreateTokens
			per.ReasoningTokens += remainder.ReasoningTokens
		}
		m.Usage = &per
	}
}

// clampNonNegative returns v if v >= 0, else 0. Used when diffing
// Codex token totals — a running-total event that reset or regressed
// would otherwise produce negative deltas.
func clampNonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// maxInt returns the larger of a and b. Go stdlib adds this in 1.21
// but the codebase targets a lower floor. Tiny helper, kept local.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
