package parser

import (
	"encoding/json"
	"strings"
	"time"
)

// MessageKind classifies the purpose/nature of a message
type MessageKind string

const (
	KindUserPrompt     MessageKind = "user_prompt"     // Actual user input
	KindToolResult     MessageKind = "tool_result"     // Tool execution result
	KindCommand        MessageKind = "command"         // Slash command (/init, /compact, etc)
	KindCommandOutput  MessageKind = "command_output"  // <local-command-stdout/stderr/caveat> harness echo
	KindNotification   MessageKind = "notification"    // <task-notification> background-task event
	KindInterrupt      MessageKind = "interrupt"       // [Request interrupted by user...] — the human stopped the agent
	KindInterjection   MessageKind = "interjection"    // What the human typed while the agent worked: part of the running turn, never a turn of its own
	KindMeta           MessageKind = "meta"            // Meta/system instruction
	KindCompactSummary MessageKind = "compact_summary" // Compacted context carrier
	KindAssistant      MessageKind = "assistant"       // Assistant response
	KindSystem         MessageKind = "system"          // System event
	KindUnknown        MessageKind = "unknown"         // Fallback
)

type Project struct {
	Name         string
	EncodedName  string
	Path         string
	Provider     string // "claude-code", "codex", or "" for merged
	Sessions     []*Session
	LastModified time.Time
}

// CacheFormatVersion stamps every persisted parse cache (the session
// disk cache and the discovery metadata cache) and invalidates them
// all when it changes. Bump it on ANY change to parsing,
// classification, or the Session/Message structs: gob decodes across
// struct versions silently, so without this stamp an upgraded binary
// keeps serving parses produced by the old code until the source
// session file itself happens to change.
const CacheFormatVersion = 16 // 5: pricing rows for Claude 5 / GPT-5.6, SessionStats.UnpricedTokens; 6: Codex quick parse prices token_count totals; 7-9: skipped, stamped by unreleased development builds with other shapes; 10: usage counted once per API response (Message.ResponseID), 5m/1h cache-write split; 11: skipped, reserved by a development branch; 12: Session.Title in the quick parse, summaries skip meta records and read inside pasted_content, SessionStats.Agents; 13: Codex scripts unwrapped into their calls (Message.Script, ContentBlock.Unread/NoStatus), Codex tool errors, Session.ReviewOf, Session.Shape, the first prompt is the one on the living branch, tags of pasted text and harness lines are read in one place, Session.Models, what the human typed while the agent worked (KindInterjection); 14-15: skipped, stamped by development builds; 16: Session.Accounts, Spent, State, Doing, ParentID, AgentName, requests in fast mode at their own price (MessageUsage.Speed)

type Session struct {
	ID           string
	FilePath     string
	ProjectName  string
	Provider     string // "claude-code" or "codex"
	Summary      string
	StartTime    time.Time
	EndTime      time.Time
	RootMessages []*Message
	Stats        SessionStats
	Branches     []Branch // For resume view tree structure

	// ReviewOf is the session this one was started to review: Codex runs
	// its own reviewer ("Guardian review") as a session, and records whose.
	ReviewOf string

	Slug      string
	Title     string // What the session calls itself: the user's title, else the last generated one
	Version   string
	GitBranch string
	CWD       string
	Model     string    // Primary model used (from first assistant message)
	Models    ModelUses // Every model used, subagents included, with the price it was given
	Spent     Spending  `json:"-"` // When the cost arose, subagents included. Only the list's parse has it
	Shape     string    // The run at a glance (see ShapeBuilder); empty when not measured

	// Accounts are the accounts the client says it ran under, each as
	// "<organization>/<user>", the last one last. Claude Code records them
	// since 2.1.322. It is the client's belief, which goes stale when its
	// credentials are replaced: see internal/accounts, which decides.
	Accounts []string

	State      State
	Doing      string    // the tool of the oldest call without a result, when the agent has the next move
	DoingSince time.Time // when that call was made
	AgentsAt   time.Time // the last sign of a subagent, whose transcript is a file of its own

	// ParentID is the session that started this one as a subagent, for a
	// provider that lists subagents as sessions (Codex); AgentName is what
	// it was called there.
	ParentID  string
	AgentName string
}

// SessionFile is a transcript found by its name alone, unread.
type SessionFile struct {
	ID   string
	Path string
}

// Label is what a person should read as the session's name: its title
// when it has one, else the first line of the first human prompt.
func (s *Session) Label() string {
	if s.Title != "" {
		return s.Title
	}
	if s.Summary == "(no summary)" {
		return ""
	}
	return s.Summary
}

// GetSummary is the text --search and ?q= match: the title and the first
// prompt, because a reader may remember either.
func (s *Session) GetSummary() string { return strings.TrimSpace(s.Title + " " + s.Summary) }

func (s *Session) GetProvider() string     { return s.Provider }
func (s *Session) GetStartTime() time.Time { return s.StartTime }
func (s *Session) GetEndTime() time.Time   { return s.EndTime }
func (s *Session) GetModel() string        { return s.Model }
func (s *Session) GetMessageCount() int    { return s.Stats.MessageCount }

// Branch represents a conversation branch (for resume tree view)
type Branch struct {
	LeafUUID string
	Summary  string
	Messages int
}

// State is where a session stands, as its last records say it.
type State string

const (
	StateUnknown State = ""        // the record does not say (Grok, old Codex)
	StateWorking State = "working" // the agent has the next move
	StateAsking  State = "asking"  // it asked the human, and no answer is recorded
	StateDone    State = "done"    // its turn ended, or was stopped
)

type SessionStats struct {
	MessageCount    int
	UserPrompts     int
	ToolCalls       int
	Continuations   int
	AgentSidechains int
	Reviews         int // review runs folded under this session (catalog.FoldReviews)

	// Token usage (from API responses)
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheCreateTokens int

	// Cost (USD) summed over messages whose model has a pricing row.
	// UnpricedTokens counts the tokens of messages that carried usage
	// but no pricing (unknown model, or Grok by contract): the honest
	// reading of CostUSD is "at least this much", and CostStatus says
	// how much of the session it covers. Zero cost with zero unpriced
	// tokens means nothing was spent; zero cost with unpriced tokens
	// means ccx could not price it — never render the first as the
	// second.
	CostUSD        float64
	UnpricedTokens int

	// Agents is what the session's subagents used, from their own
	// transcripts. The figures above never include it; AllIn does.
	Agents AgentUsage

	// Duration
	DurationSeconds float64

	// Uncounted: this came from an index that has no tool calls and no
	// tokens (the Grok session list), so their zeros mean nothing.
	Uncounted bool
}

// AgentUsage is the tokens and cost of a session's subagents.
type AgentUsage struct {
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheCreateTokens int
	CostUSD           float64
	UnpricedTokens    int
}

// AllIn folds the subagents into the session's own tokens and cost. It
// is what a person means by "what did this session cost", and the figure
// ccx trace reports; every surface that shows one number shows this one.
func (s SessionStats) AllIn() SessionStats {
	s.InputTokens += s.Agents.InputTokens
	s.OutputTokens += s.Agents.OutputTokens
	s.CacheReadTokens += s.Agents.CacheReadTokens
	s.CacheCreateTokens += s.Agents.CacheCreateTokens
	s.CostUSD += s.Agents.CostUSD
	s.UnpricedTokens += s.Agents.UnpricedTokens
	s.Agents = AgentUsage{}
	return s
}

// TotalTokens is every token category the session recorded.
func (s SessionStats) TotalTokens() int {
	return s.InputTokens + s.OutputTokens + s.CacheReadTokens + s.CacheCreateTokens
}

// CostStatus classifies the cost figure: "priced" (every token was
// priced), "partial" (some models were), "unpriced" (none were), or
// "" when the session recorded no tokens at all.
func (s SessionStats) CostStatus() string {
	total := s.TotalTokens()
	switch {
	case total == 0:
		return ""
	case s.UnpricedTokens == 0:
		return "priced"
	case s.UnpricedTokens >= total:
		return "unpriced"
	default:
		return "partial"
	}
}

// MessageUsage holds per-assistant-message API token counts plus the
// computed cost (USD, using the embedded pricing table). Populated on
// full parse; nil when the message has no usage field.
//
// Covers both Claude Code shape (input/output/cache_read/cache_create)
// and Codex shape (input/output/cached_input/reasoning_output). For
// Codex sessions, CacheReadTokens carries cached_input_tokens and
// ReasoningTokens carries reasoning_output_tokens. CacheCreateTokens
// stays zero for Codex (OpenAI doesn't expose 5m/1h cache creation
// the way Anthropic does).
//
// CONTRACT (Anthropic-style exclusive semantics, both providers):
// InputTokens excludes cache reads — the Codex backend subtracts
// cached_input_tokens, which upstream includes in input_tokens.
// OutputTokens includes reasoning; ReasoningTokens is the informational
// subset and is never billed separately (see ComputeCost).
type MessageUsage struct {
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheCreateTokens int // every cache-write token, both TTLs
	// CacheCreate1hTokens is the part of CacheCreateTokens written with
	// the 1-hour TTL, which Anthropic bills at twice the 5-minute rate.
	// Zero when the producer did not split the figure; the whole write
	// is then priced at the 5-minute rate, the cheaper reading.
	CacheCreate1hTokens int
	Speed               string  `json:",omitempty"` // "fast" or "priority" when the request was served, and billed, as such
	ReasoningTokens     int     // Codex-only (GPT-5 reasoning); 0 for Claude
	CostUSD             float64 // 0 if model is unknown to the pricing table
	Priced              bool    // false when the model had no pricing row (CostUSD is then "unknown", not 0)
}

// Total returns the sum of all token categories. Reasoning is part of the
// output and not counted again.
func (u *MessageUsage) Total() int {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.OutputTokens + u.CacheReadTokens + u.CacheCreateTokens
}

type Message struct {
	UUID       string
	ParentUUID string
	Type       string      // "user" | "assistant" | "system"
	Kind       MessageKind // Semantic classification
	Timestamp  time.Time
	Content    []ContentBlock
	Children   []*Message

	IsCompacted bool   // isCompactSummary - carries compacted context
	IsSidechain bool   // Agent sidechain
	IsMeta      bool   // Meta message (system instructions)
	IsCommand   bool   // Slash command message
	CommandName string // /init, /compact, /resume, etc.
	CommandArgs string // Command arguments (extra instructions)
	AgentID     string
	Model       string // Model ID (e.g., claude-sonnet-4-5-20250929)
	Subtype     string // For system messages: compact_boundary, local_command

	// ResponseID is the producer's id for the API response this record
	// was cut from. Claude Code writes one response as several records
	// (one per content block) that share it; usage is counted once per
	// ResponseID, on the last record, and the earlier records carry
	// Usage == nil. Empty for producers that write one record per
	// response or report no id.
	ResponseID string `json:",omitempty"`

	Usage          *MessageUsage       // Token usage + cost, once per API response. nil on the other records of the same response, and when absent.
	SubAgentResult *SubAgentResultData // Sub-agent summary from toolUseResult. nil for non-agent tool results.

	// Script is set when the tool the model called was a program that
	// calls other tools (Codex code mode). Content then holds the calls
	// it made, each as if it had been made on its own.
	Script *Script

	RawJSON string // Original JSONL line verbatim; empty in a parse for a Search
}

type ContentBlock struct {
	Type       string // text | tool_use | tool_result | thinking | image
	Text       string
	ToolName   string
	ToolID     string
	ToolInput  any
	ToolResult any
	IsError    bool
	ImageData  string
	MediaType  string

	// Unread marks a tool_use whose effect on files the record does not
	// show: a script that reaches its tools through code ccx cannot
	// follow, or a command whose text it computes. A count of edits that
	// includes one is a floor, not a total.
	Unread bool `json:",omitempty"`
	// NoStatus marks a tool_use that ran a command whose exit status is
	// not in the record, so whether it failed is unknown.
	NoStatus bool `json:",omitempty"`
}

// Script is a program that called tools, and what it printed.
type Script struct {
	Tool   string
	ToolID string
	Source string
	Output string
}

type rawMessage struct {
	Type              string          `json:"type"`
	Subtype           string          `json:"subtype"` // compact_boundary, local_command
	Timestamp         string          `json:"timestamp"`
	UUID              string          `json:"uuid"`
	ParentUUID        string          `json:"parentUuid"`
	LogicalParentUUID string          `json:"logicalParentUuid"` // True parent for compact_boundary
	SessionID         string          `json:"sessionId"`
	IsCompactSummary  bool            `json:"isCompactSummary"`
	IsSidechain       bool            `json:"isSidechain"`
	IsMeta            bool            `json:"isMeta"`
	AgentID           string          `json:"agentId"`
	Message           messagePayload  `json:"message"`
	Content           string          `json:"content"`    // For system messages
	Summary           string          `json:"summary"`    // For summary type
	LeafUUID          string          `json:"leafUuid"`   // For summary type
	Attachment        json.RawMessage `json:"attachment"` // For attachment type; see MidTurnPrompt
	Usage             *usageData      `json:"usage"`      // Token usage from API

	// Session metadata (extracted from first messages)
	Slug      string `json:"slug"`      // Human-readable name like "melodic-cooking-piglet"
	Version   string `json:"version"`   // Claude Code version
	GitBranch string `json:"gitBranch"` // Git branch at session start
	CWD       string `json:"cwd"`       // Working directory

	// Fields added in Claude Code 2.1.137+
	AITitle       string          `json:"aiTitle"`     // AI-generated session title
	CustomTitle   string          `json:"customTitle"` // Title the user set with /rename
	Entrypoint    string          `json:"entrypoint"`  // "cli" or "web"
	UserType      string          `json:"userType"`    // "external"
	StopReason    string          `json:"stopReason"`  // Why the turn ended
	AccountUUID   string          `json:"accountUuid"` // session-owner records: the login of the client
	OrgUUID       string          `json:"organizationUuid"`
	DurationMs    int             `json:"durationMs"`    // Turn duration in milliseconds
	URL           string          `json:"url"`           // Bridge/remote URL
	ToolUseResult json.RawMessage `json:"toolUseResult"` // Sub-agent result metadata (string or object)
}

type SubAgentResultData struct {
	AgentID           string     `json:"agentId"`
	AgentType         string     `json:"agentType"`
	Status            string     `json:"status"`
	TotalTokens       int        `json:"totalTokens"`
	TotalToolUseCount int        `json:"totalToolUseCount"`
	TotalDurationMs   int        `json:"totalDurationMs"`
	Usage             *usageData `json:"usage"`
	ToolStats         *ToolStats `json:"toolStats"`
}

type ToolStats struct {
	ReadCount     int `json:"readCount"`
	SearchCount   int `json:"searchCount"`
	BashCount     int `json:"bashCount"`
	EditFileCount int `json:"editFileCount"`
	LinesAdded    int `json:"linesAdded"`
	LinesRemoved  int `json:"linesRemoved"`
}

// at is the time of the record, zero when it has none.
func (raw *rawMessage) at() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, raw.Timestamp)
	return t
}

type usageData struct {
	InputTokens              int    `json:"input_tokens"`
	OutputTokens             int    `json:"output_tokens"`
	CacheReadInputTokens     int    `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int    `json:"cache_creation_input_tokens"`
	Speed                    string `json:"speed"` // standard | fast
	// CacheCreation splits the write by TTL. Absent on older records;
	// then the whole write is priced at the 5-minute rate.
	CacheCreation *struct {
		Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

type messagePayload struct {
	// ID is the API's message id. Claude Code writes one API response
	// as several records (one per content block) sharing it; that is
	// how ccx knows to count the usage once.
	ID      string `json:"id"`
	Role    string `json:"role"`
	Content any    `json:"content"` // string or []contentBlock
	Model   string `json:"model"`   // Model ID for assistant messages
	// StopReason is "end_turn" on the last record of a finished turn.
	StopReason string     `json:"stop_reason"`
	Usage      *usageData `json:"usage"` // Token usage (inside message for API responses)
}
