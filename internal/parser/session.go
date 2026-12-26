package parser

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func ParseSession(filePath string) (*Session, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var messages []*Message
	var summaryFromFile string
	var titles sessionTitles
	var sessionSlug, sessionVersion, sessionBranch, sessionCWD string
	logicalParents := make(map[string]string) // compact_boundary UUID -> logical parent UUID
	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	lineNum := 0
	parseErrors := 0
	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}

		var raw rawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			parseErrors++
			continue
		}

		// Extract session metadata from first message that has it
		if sessionSlug == "" && raw.Slug != "" {
			sessionSlug = raw.Slug
		}
		if sessionVersion == "" && raw.Version != "" {
			sessionVersion = raw.Version
		}
		if sessionBranch == "" && raw.GitBranch != "" {
			sessionBranch = raw.GitBranch
		}
		if sessionCWD == "" && raw.CWD != "" {
			sessionCWD = raw.CWD
		}
		titles.see(raw.CustomTitle, raw.AITitle)

		if raw.Type == "system" && raw.Subtype == "compact_boundary" && raw.UUID != "" {
			if parent := strings.TrimSpace(raw.LogicalParentUUID); parent != "" {
				logicalParents[raw.UUID] = parent
			}
			continue
		}

		if raw.Type == "summary" && summaryFromFile == "" {
			if s := strings.TrimSpace(raw.Summary); s != "" {
				summaryFromFile = s
			}
			continue
		}

		if raw.Type != "user" && raw.Type != "assistant" {
			continue
		}

		msg := parseMessage(raw)
		if msg != nil {
			msg.RawJSON = line
			msg.SubAgentResult = parseToolUseResult(raw.ToolUseResult)
			messages = append(messages, msg)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	for _, msg := range messages {
		msg.ParentUUID = resolveLogicalParent(msg.ParentUUID, logicalParents)
	}
	collapseResponseUsage(messages)

	rootMessages := buildMessageTree(messages)
	stats := computeStats(messages)

	// Session totals are the sum of per-message usage, which after the
	// collapse is one figure per API response. Computed here so the
	// session total is guaranteed equal to the sum of per-turn costs
	// every surface renders (single source of truth).
	for _, msg := range messages {
		if msg.Usage != nil {
			stats.InputTokens += msg.Usage.InputTokens
			stats.OutputTokens += msg.Usage.OutputTokens
			stats.CacheReadTokens += msg.Usage.CacheReadTokens
			stats.CacheCreateTokens += msg.Usage.CacheCreateTokens
			stats.CostUSD += msg.Usage.CostUSD
			if !msg.Usage.Priced {
				stats.UnpricedTokens += msg.Usage.Total()
			}
		}
	}

	var startTime, endTime time.Time
	if len(messages) > 0 {
		startTime = messages[0].Timestamp
		endTime = messages[len(messages)-1].Timestamp
		stats.DurationSeconds = endTime.Sub(startTime).Seconds()
	}

	summary := summaryFromFile
	if summary == "" {
		summary = extractSummary(messages)
	}

	// Load sub-agent sidechain files. Claude Code stores sub-agent
	// transcripts in <uuid>/subagents/agent-*.jsonl alongside the
	// main session JSONL. Each sidechain file is a complete transcript
	// for one TaskCreate/Agent dispatch, with every message carrying
	// isSidechain:true and an agentId.
	//
	// We parse each file, mark all its messages as sidechain, and
	// append them as additional root messages. They're filtered from
	// the main view by the IsSidechain flag but count in Stats and
	// are available for sidechain-specific views (outline, timeline
	// sub-agent satellites, export --shape=trace).
	sidechainMsgs := loadSidechainFiles(filePath)
	if len(sidechainMsgs) > 0 {
		stats.AgentSidechains += len(sidechainMsgs)
		for _, msg := range sidechainMsgs {
			stats.Agents.add(msg.Usage)
		}
		rootMessages = append(rootMessages, buildMessageTree(sidechainMsgs)...)
	}

	session := &Session{
		ID:           extractSessionID(filePath),
		FilePath:     filePath,
		Summary:      summary,
		StartTime:    startTime,
		EndTime:      endTime,
		RootMessages: rootMessages,
		Stats:        stats,
		Slug:         sessionSlug,
		Title:        titles.best(),
		Version:      sessionVersion,
		GitBranch:    sessionBranch,
		CWD:          sessionCWD,
		Model:        extractModel(messages),
	}

	return session, nil
}

func resolveLogicalParent(parentUUID string, logicalParents map[string]string) string {
	const maxHops = 16

	cur := parentUUID
	for i := 0; i < maxHops; i++ {
		next, ok := logicalParents[cur]
		if !ok || next == "" || next == cur {
			return cur
		}
		cur = next
	}
	return cur
}

func parseMessage(raw rawMessage) *Message {
	ts, _ := time.Parse(time.RFC3339Nano, raw.Timestamp)

	msg := &Message{
		UUID:        raw.UUID,
		ParentUUID:  raw.ParentUUID,
		Type:        raw.Type,
		Timestamp:   ts,
		IsCompacted: raw.IsCompactSummary,
		IsSidechain: raw.IsSidechain,
		IsMeta:      raw.IsMeta,
		AgentID:     raw.AgentID,
		Model:       raw.Message.Model,
		Subtype:     raw.Subtype,
		raw:         raw,
	}

	// Populate per-message usage. Prefer message.usage (API response shape),
	// fall back to top-level usage. Cost is 0 when the model is unknown.
	usage := raw.Message.Usage
	if usage == nil {
		usage = raw.Usage
	}
	if usage != nil {
		msg.Usage = priceUsage(usage.toUsage(), msg.Model)
	}
	msg.ResponseID = raw.Message.ID

	msg.Content = parseContent(raw.Message.Content)
	msg.Kind = classifyMessage(msg, raw)

	return msg
}

// classifyMessage determines the semantic kind of a message
func classifyMessage(msg *Message, raw rawMessage) MessageKind {
	switch msg.Type {
	case "assistant":
		return KindAssistant

	case "system":
		return KindSystem

	case "user":
		// Check for compact summary
		if raw.IsCompactSummary {
			return KindCompactSummary
		}

		// Check for meta message (system instructions)
		if raw.IsMeta {
			return KindMeta
		}

		// Check for tool results
		if len(msg.Content) > 0 && msg.Content[0].Type == "tool_result" {
			return KindToolResult
		}

		// Check for harness-generated XML wrappers (commands, command
		// output, task notifications) that arrive as type:user but were
		// never typed by a human. Check the parsed text block first,
		// then fall back to raw string content.
		var text string
		if len(msg.Content) > 0 && msg.Content[0].Type == "text" {
			text = msg.Content[0].Text
		}
		kind, ok := ClassifyUserText(text)
		if !ok {
			if str, isStr := raw.Message.Content.(string); isStr {
				text = str
				kind, ok = ClassifyUserText(text)
			}
		}
		if ok {
			if kind == KindCommand {
				msg.IsCommand = true
				msg.CommandName = extractCommandName(text)
				msg.CommandArgs = extractCommandArgs(text)
			}
			return kind
		}

		// Actual user prompt
		return KindUserPrompt
	}

	return KindUnknown
}

// ClassifyUserText recognizes harness-generated XML wrappers in a
// user-role message. These all masquerade as human turns in the raw
// JSONL but carry no human input: slash-command markers, local command
// stdout/stderr/caveat echoes, and background-task notifications.
// Exported so line-streaming surfaces (sessionlog) classify a
// user-role line exactly as the full parser does.
func ClassifyUserText(text string) (MessageKind, bool) {
	t := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(t, "<command-"):
		return KindCommand, true
	case strings.HasPrefix(t, "<local-command-"):
		return KindCommandOutput, true
	case strings.HasPrefix(t, "<task-notification>"):
		return KindNotification, true
	case strings.HasPrefix(t, "[Request interrupted by user"):
		// The human pressed stop: a harness marker, not a prompt. It
		// belongs to the turn it interrupted (no new exchange).
		return KindInterrupt, true
	}
	return KindUnknown, false
}

// IsToolDenial reports whether a tool result is the harness telling
// the agent that the human rejected the call at the permission prompt
// (Claude Code) — a human intervention, distinct from a tool error.
func IsToolDenial(text string) bool {
	t := strings.TrimSpace(text)
	return strings.HasPrefix(t, "The user doesn't want to proceed with this tool use") ||
		strings.HasPrefix(t, "The user doesn't want to take this action right now")
}

// extractCommandName extracts command name from <command-name>/foo</command-name>
func extractCommandName(text string) string {
	start := strings.Index(text, "<command-name>")
	if start == -1 {
		return ""
	}
	start += len("<command-name>")
	end := strings.Index(text[start:], "</command-name>")
	if end == -1 {
		return ""
	}
	return strings.TrimSpace(text[start : start+end])
}

// extractCommandArgs extracts command args from <command-args>...</command-args>
func extractCommandArgs(text string) string {
	start := strings.Index(text, "<command-args>")
	if start == -1 {
		return ""
	}
	start += len("<command-args>")
	end := strings.Index(text[start:], "</command-args>")
	if end == -1 {
		return ""
	}
	return strings.TrimSpace(text[start : start+end])
}

func parseContent(content any) []ContentBlock {
	if content == nil {
		return nil
	}

	if str, ok := content.(string); ok {
		return []ContentBlock{{Type: "text", Text: str}}
	}

	arr, ok := content.([]any)
	if !ok {
		return nil
	}

	var blocks []ContentBlock
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}

		block := ContentBlock{}
		if t, ok := m["type"].(string); ok {
			block.Type = t
		}

		switch block.Type {
		case "text":
			if text, ok := m["text"].(string); ok {
				block.Text = text
			}
		case "thinking":
			if thinking, ok := m["thinking"].(string); ok {
				block.Text = thinking
			}
		case "tool_use":
			if name, ok := m["name"].(string); ok {
				block.ToolName = name
			}
			if id, ok := m["id"].(string); ok {
				block.ToolID = id
			}
			block.ToolInput = m["input"]
		case "tool_result":
			block.ToolResult = m["content"]
			if isErr, ok := m["is_error"].(bool); ok {
				block.IsError = isErr
			}
			if id, ok := m["tool_use_id"].(string); ok {
				block.ToolID = id
			}
		case "image":
			if source, ok := m["source"].(map[string]any); ok {
				if mt, ok := source["media_type"].(string); ok {
					block.MediaType = mt
				}
				if data, ok := source["data"].(string); ok {
					block.ImageData = data
				}
			}
		}

		blocks = append(blocks, block)
	}

	return blocks
}

func buildMessageTree(messages []*Message) []*Message {
	byUUID := make(map[string]*Message)
	for _, msg := range messages {
		if msg.UUID != "" {
			byUUID[msg.UUID] = msg
		}
	}

	var roots []*Message
	for _, msg := range messages {
		if msg.ParentUUID == "" {
			roots = append(roots, msg)
		} else if parent, ok := byUUID[msg.ParentUUID]; ok {
			parent.Children = append(parent.Children, msg)
		} else {
			roots = append(roots, msg)
		}
	}

	return roots
}

func computeStats(messages []*Message) SessionStats {
	var stats SessionStats

	for _, msg := range messages {
		// Count meaningful conversation turns:
		// - Actual user prompts (not commands, meta, tool results, compact summaries)
		// - Assistant responses
		switch msg.Kind {
		case KindUserPrompt:
			stats.MessageCount++
			stats.UserPrompts++
		case KindAssistant:
			stats.MessageCount++
		}
		if msg.IsCompacted {
			stats.Continuations++
		}
		if msg.IsSidechain {
			stats.AgentSidechains++
		}
		for _, block := range msg.Content {
			if block.Type == "tool_use" {
				stats.ToolCalls++
			}
		}
	}

	return stats
}

func extractSummary(messages []*Message) string {
	// Look for actual user prompts only. Skip XML-wrapped harness
	// content (<command-name>, <local-command-stdout>, ...) — the same
	// rule quickParseSession applies, so list and full-parse summaries
	// agree.
	for _, msg := range messages {
		if msg.Kind != KindUserPrompt {
			continue
		}
		for _, block := range msg.Content {
			if block.Type != "text" || block.Text == "" {
				continue
			}
			if line := promptHeadline(block.Text); line != "" {
				return line
			}
		}
	}
	command, worked := "", false
	for _, msg := range messages {
		worked = worked || msg.Kind == KindAssistant
		if command == "" && msg.Kind == KindCommand {
			command = strings.TrimSpace(msg.CommandName + " " + msg.CommandArgs)
		}
	}
	if worked && command != "" {
		return firstLine(command)
	}
	return "(no summary)"
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// commandHeadline reads "/name args" out of a slash command record.
func commandHeadline(text string) string {
	name := extractCommandName(text)
	if name == "" {
		return ""
	}
	return firstLine(name + " " + extractCommandArgs(text))
}

// pastedTag is the wrapper Claude Code puts around pasted text. The tag
// is markup; what it wraps is what the human sent.
var pastedTag = regexp.MustCompile(`</?pasted_content[^>]*>`)

// promptHeadline returns the first line a human wrote, or "" when the
// text is a harness wrapper and nobody wrote it.
func promptHeadline(text string) string {
	text = strings.TrimSpace(pastedTag.ReplaceAllString(text, ""))
	if text == "" || strings.HasPrefix(text, "<") {
		return ""
	}
	return firstLine(text)
}

func parseToolUseResult(raw json.RawMessage) *SubAgentResultData {
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var result SubAgentResultData
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil
	}
	if result.AgentID == "" {
		return nil
	}
	return &result
}

// isModel filters out "<synthetic>", which Claude Code records on
// replies it wrote itself (an API error, an interrupt).
func isModel(name string) bool {
	return name != "" && !strings.HasPrefix(name, "<")
}

func extractModel(messages []*Message) string {
	for _, msg := range messages {
		if msg.Type == "assistant" && isModel(msg.Model) {
			return msg.Model
		}
	}
	return ""
}

func extractSessionID(filePath string) string {
	base := strings.TrimSuffix(filePath, ".jsonl")
	parts := strings.Split(base, "/")
	if len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return base
}

// SessionMeta holds quick-parsed session metadata
type SessionMeta struct {
	Slug      string
	Version   string
	GitBranch string
	CWD       string
	Model     string
	Title     string
	Shape     string
}

// sessionTitles collects the titles a session records about itself.
// Claude Code rewrites the generated title as the work moves on, so the
// last one describes the session; a title the user set beats both.
type sessionTitles struct{ custom, generated string }

func (t *sessionTitles) see(custom, generated string) {
	if s := strings.TrimSpace(custom); s != "" {
		t.custom = s
	}
	if s := strings.TrimSpace(generated); s != "" {
		t.generated = s
	}
}

func (t *sessionTitles) best() string {
	if t.custom != "" {
		return t.custom
	}
	return t.generated
}

func quickParseSession(filePath string) (summary string, startTime, endTime time.Time, stats SessionStats, meta SessionMeta) {
	file, err := os.Open(filePath)
	if err != nil {
		return "(no summary)", time.Time{}, time.Time{}, SessionStats{}, SessionMeta{}
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	var firstTime, lastTime time.Time
	foundSummary := false
	var usageByResponse responseUsage
	var titles sessionTitles
	command, worked := "", false // a session opened by /command is named after it
	var shape ShapeBuilder

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}

		var raw struct {
			Type             string     `json:"type"`
			Timestamp        string     `json:"timestamp"`
			IsCompactSummary bool       `json:"isCompactSummary"`
			IsSidechain      bool       `json:"isSidechain"`
			IsMeta           bool       `json:"isMeta"`
			Summary          string     `json:"summary"`
			Slug             string     `json:"slug"`
			Version          string     `json:"version"`
			GitBranch        string     `json:"gitBranch"`
			CWD              string     `json:"cwd"`
			AITitle          string     `json:"aiTitle"`
			CustomTitle      string     `json:"customTitle"`
			Usage            *usageData `json:"usage"`
			Message          struct {
				ID      string     `json:"id"`
				Content any        `json:"content"`
				Model   string     `json:"model"`
				Usage   *usageData `json:"usage"`
			} `json:"message"`
		}

		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		titles.see(raw.CustomTitle, raw.AITitle)

		// Usage is one figure per API response, and the last record of
		// a response carries the final one (see collapseResponseUsage).
		// Same rule as the full parse, so list totals equal view totals.
		usage := raw.Usage
		if usage == nil && raw.Message.Usage != nil {
			usage = raw.Message.Usage
		}
		if usage != nil {
			usageByResponse.set(raw.Message.ID, usage.toUsage(), raw.Message.Model)
		}

		// Extract metadata from first message that has it
		if meta.Slug == "" && raw.Slug != "" {
			meta.Slug = raw.Slug
		}
		if meta.Version == "" && raw.Version != "" {
			meta.Version = raw.Version
		}
		if meta.GitBranch == "" && raw.GitBranch != "" {
			meta.GitBranch = raw.GitBranch
		}
		if meta.CWD == "" && raw.CWD != "" {
			meta.CWD = raw.CWD
		}

		if ts, err := time.Parse(time.RFC3339Nano, raw.Timestamp); err == nil {
			if firstTime.IsZero() {
				firstTime = ts
			}
			lastTime = ts
		}

		// Count only meaningful conversation turns (matching computeStats logic)
		// User: only actual prompts (not compact summaries, meta, or tool results)
		if raw.Type == "user" && !raw.IsCompactSummary && !raw.IsMeta {
			// Check if it's a tool result
			isToolResult := false
			if arr, ok := raw.Message.Content.([]any); ok && len(arr) > 0 {
				if m, ok := arr[0].(map[string]any); ok {
					if t, ok := m["type"].(string); ok && t == "tool_result" {
						isToolResult = true
					}
				}
			}
			if !isToolResult {
				// Skip harness wrappers (commands, command output,
				// notifications) so list counts match computeStats,
				// which only counts KindUserPrompt.
				if _, harness := ClassifyUserText(extractTextFromContent(raw.Message.Content)); !harness {
					stats.MessageCount++
					stats.UserPrompts++
					if !raw.IsSidechain {
						shape.Ask()
					}
				}
			}
		} else if raw.Type == "assistant" {
			stats.MessageCount++
			worked = true
			if !raw.IsSidechain {
				shape.did(raw.Message.Content)
			}
			if meta.Model == "" && isModel(raw.Message.Model) {
				meta.Model = raw.Message.Model
			}
		}
		if raw.IsCompactSummary {
			stats.Continuations++
		}
		if raw.IsSidechain {
			stats.AgentSidechains++
		}
		if raw.Type == "user" || raw.Type == "assistant" {
			stats.ToolCalls += countToolCalls(raw.Message.Content)
		}

		if raw.Type == "summary" && raw.Summary != "" {
			summary = raw.Summary
			foundSummary = true
			continue
		}

		if !foundSummary && raw.Type == "user" && !raw.IsCompactSummary && !raw.IsMeta {
			text := extractTextFromContent(raw.Message.Content)
			if line := promptHeadline(text); line != "" {
				summary = line
				foundSummary = true
			} else if command == "" {
				command = commandHeadline(text)
			}
		}
	}

	if summary == "" && worked {
		summary = command
	}
	if summary == "" {
		summary = "(no summary)"
	}
	usageByResponse.addTo(&stats)
	meta.Title = titles.best()
	meta.Shape = shape.Shape()

	return summary, firstTime, lastTime, stats, meta
}

func countToolCalls(content any) int {
	arr, ok := content.([]any)
	if !ok {
		return 0
	}
	count := 0
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			if t, ok := m["type"].(string); ok && t == "tool_use" {
				count++
			}
		}
	}
	return count
}

// loadSidechainFiles discovers and parses sub-agent sidechain JSONL
// files that live alongside the main session file. The Claude Code
// on-disk layout for a session <uuid>.jsonl that dispatched sub-agents
// is:
//
//	<uuid>.jsonl                           (main transcript)
//	<uuid>/subagents/agent-<agentId>.jsonl (one per sub-agent)
//	<uuid>/subagents/agent-<agentId>.meta.json
//
// Each sidechain message carries isSidechain:true and agentId in the
// JSONL itself, so we don't need to synthesize those flags — we just
// parse normally and the messages arrive correctly tagged.
//
// Returns a flat slice of all sidechain messages across all sub-agent
// files. Returns nil if the subagents directory doesn't exist or is
// empty.
func loadSidechainFiles(mainSessionPath string) []*Message {
	var allMsgs []*Message
	for _, filePath := range SubagentFiles(mainSessionPath) {
		allMsgs = append(allMsgs, parseSidechainFile(filePath)...)
	}
	return allMsgs
}

// SubagentFiles returns the sub-agent transcript files recorded
// alongside a main session file (layout above), in directory order.
// Nil when the session has none. This is the one place that knows the
// on-disk sidechain layout; consumers (session parsing, content
// search) go through it.
func SubagentFiles(mainSessionPath string) []string {
	sessionID := extractSessionID(mainSessionPath)
	if sessionID == "" {
		return nil
	}
	subagentsDir := filepath.Join(filepath.Dir(mainSessionPath), sessionID, "subagents")
	entries, err := os.ReadDir(subagentsDir)
	if err != nil {
		return nil // directory doesn't exist — no sidechains
	}

	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") || !strings.HasPrefix(name, "agent-") {
			continue
		}
		files = append(files, filepath.Join(subagentsDir, name))
	}
	return files
}

// SourceStamp is the freshness of everything a session is parsed from:
// the newest mtime and the total size of its main transcript and its
// subagents'. A cache keyed on the main file alone keeps serving the
// subagent output of the moment it was filled, because an agent goes on
// writing while the session that started it waits.
func SourceStamp(mainSessionPath string) (mtime time.Time, size int64, err error) {
	info, err := os.Stat(mainSessionPath)
	if err != nil {
		return time.Time{}, 0, err
	}
	mtime, size = info.ModTime(), info.Size()
	for _, file := range SubagentFiles(mainSessionPath) {
		if info, err := os.Stat(file); err == nil {
			size += info.Size()
			if info.ModTime().After(mtime) {
				mtime = info.ModTime()
			}
		}
	}
	return mtime, size, nil
}

// parseSidechainFile reads a single agent-*.jsonl and returns its
// messages. Each message already carries isSidechain:true from the
// JSONL, so we just parse normally. If parsing fails we silently
// return nil — a corrupt sidechain file shouldn't break the main
// session.
func parseSidechainFile(filePath string) []*Message {
	file, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer file.Close()

	var messages []*Message
	scanner := bufio.NewScanner(file)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		var raw rawMessage
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}
		if raw.Type != "user" && raw.Type != "assistant" {
			continue
		}
		msg := parseMessage(raw)
		if msg != nil {
			msg.RawJSON = line
			messages = append(messages, msg)
		}
	}
	collapseResponseUsage(messages)
	return messages
}

func extractTextFromContent(content any) string {
	if str, ok := content.(string); ok {
		return strings.TrimSpace(str)
	}

	arr, ok := content.([]any)
	if !ok {
		return ""
	}

	var texts []string
	for _, item := range arr {
		if m, ok := item.(map[string]any); ok {
			if t, ok := m["type"].(string); ok && t == "text" {
				if text, ok := m["text"].(string); ok {
					texts = append(texts, text)
				}
			}
		}
	}

	return strings.TrimSpace(strings.Join(texts, " "))
}
