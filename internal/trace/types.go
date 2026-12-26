package trace

import (
	"encoding/json"
	"time"

	"github.com/thevibeworks/ccx/internal/parser"
)

const (
	TraceKind          = "ccx.trace.v2"
	TraceSchemaVersion = "2"
)

// TraceResult is the full evidence bundle for one session. It is a
// factual record — parsing, slicing, correlation — with zero
// interpretation. Judgment (what mattered, what went wrong, what to
// learn) belongs to the skills that consume this.
type TraceResult struct {
	Kind          string           `json:"kind"`
	SchemaVersion string           `json:"schema_version"`
	GeneratedAt   time.Time        `json:"generated_at"`
	Session       SessionMeta      `json:"session"`
	Turns         []Turn           `json:"turns"`
	Sidechains    []Sidechain      `json:"sidechains,omitempty"`
	Git           GitCorrelation   `json:"git"`
	Workspace     WorkspaceContext `json:"workspace_context"`
	// Related is the session's connections to the other sessions of
	// its workspace (docs/design/0006-session-connections.md); filled
	// only for the full bundle, since it costs a parse of every
	// session in the workspace.
	Related  []RelatedSession `json:"related,omitempty"`
	Stats    TraceStats       `json:"stats"`
	Warnings []TraceWarning   `json:"warnings,omitempty"`
}

type SessionMeta struct {
	ID          string    `json:"id"`
	FilePath    string    `json:"file_path,omitempty"`
	Provider    string    `json:"provider,omitempty"`
	ProjectName string    `json:"project_name,omitempty"`
	Summary     string    `json:"summary"`
	Model       string    `json:"model"`
	Start       time.Time `json:"start,omitzero"`
	End         time.Time `json:"end,omitzero"`
	CWD         string    `json:"cwd"`
	GitBranch   string    `json:"git_branch"`
}

// Turn is one unit of user intent: a user prompt (or command) and
// everything the agent did in response, broken into Steps.
type Turn struct {
	Index    int       `json:"index"`
	AnchorID string    `json:"anchor_id"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	// UserText is a bounded evidence excerpt: ANSI-stripped, command
	// XML condensed. AnchorID points at the full message.
	UserText          string `json:"user_text"`
	UserTextTruncated bool   `json:"user_text_truncated,omitempty"`
	IsCommand         bool   `json:"is_command,omitempty"`
	CommandName       string `json:"command_name,omitempty"`
	// Superseded marks a branch casualty: the user edited or resent
	// this prompt, and SupersededByTurn is the sibling turn that
	// replaced it (0 when the replacement produced no turn). The turn
	// stays in the trace as evidence of the course change but is
	// excluded from stats.turn_count.
	Superseded       bool `json:"superseded,omitempty"`
	SupersededByTurn int  `json:"superseded_by_turn,omitempty"`

	// Interjections is what the human typed while the agent worked on
	// this turn, in the order the agent read it. It opens no turn and no
	// step, so it moves no address.
	Interjections []Interjection `json:"interjections,omitempty"`

	// Steps and ToolCounts are always present ([] / {}) — the payload
	// is read by scripts, and a command-only turn without a steps key
	// is a KeyError, not a saving.
	Steps []Step `json:"steps"`

	// Turn-level rollups across all steps.
	FilesEdited []string       `json:"files_edited,omitempty"`
	FilesRead   []string       `json:"files_read,omitempty"`
	ToolCounts  map[string]int `json:"tool_counts"`
	Errors      int            `json:"errors,omitempty"`
	// UnreadCalls and NoStatusCalls say how far to trust the two fields
	// above them; see TraceStats.
	UnreadCalls   int `json:"unread_calls,omitempty"`
	NoStatusCalls int `json:"calls_without_status,omitempty"`
	// Human interventions inside the turn: Interrupts counts
	// "[Request interrupted by user]" markers (the human pressed
	// stop); Denials counts tool calls the human rejected at the
	// permission prompt. Both are the human in the loop, distinct
	// from a new prompt and from tool errors.
	Interrupts int `json:"interrupts,omitempty"`
	Denials    int `json:"denials,omitempty"`
	// Token split for the main loop. Cache tokens dominate real cost
	// (cache writes bill at 1.25x input, and one long turn can write
	// hundreds of thousands), so a cost without them is unauditable.
	InputTokens       int `json:"input_tokens,omitempty"`
	OutputTokens      int `json:"output_tokens,omitempty"`
	CacheReadTokens   int `json:"cache_read_tokens,omitempty"`
	CacheCreateTokens int `json:"cache_create_tokens,omitempty"`
	ReasoningTokens   int `json:"reasoning_tokens,omitempty"` // Codex only
	// CostUSD covers the main loop; AgentsCostUSD is subagent spend
	// whose results attached to this turn's steps, kept separate so
	// per-turn tokens reconcile to per-turn cost.
	CostUSD       float64 `json:"cost_usd"`
	AgentsCostUSD float64 `json:"agents_cost_usd,omitempty"`
	// ActiveSecs is gap-capped activity time: the sum of inter-message
	// intervals, each capped at 5 minutes. Wall time (End - Start) can
	// include overnight gaps; this cannot.
	ActiveSecs    float64  `json:"active_seconds,omitempty"`
	LinkedCommits []string `json:"linked_commits,omitempty"`
}

// Interjection is one message the human typed into a running turn.
type Interjection struct {
	MessageID string `json:"message_id"`
	// Timestamp is when it was typed. The agent read it once the calls it
	// was waiting for had returned, so it can be earlier than their times.
	Timestamp time.Time `json:"timestamp,omitzero"`
	// Step is the step it came in, 0 before the first, and AfterCalls how
	// many calls that step had made. What the agent did from there on is
	// what it did knowing these words.
	Step          int    `json:"step"`
	AfterCalls    int    `json:"after_calls,omitempty"`
	Text          string `json:"text"` // bounded like Turn.UserText
	TextTruncated bool   `json:"text_truncated,omitempty"`
}

// Step is the agent's say-then-do unit: one narration block (the
// agent explaining what it is doing and why, at the moment it decides)
// followed by the actions taken before the next narration. This is
// where the decision trail lives in autonomous sessions — a single
// turn can span hours and hundreds of tool calls, and the narration
// sequence is the only faithful account of how the work unfolded.
type Step struct {
	Index     int    `json:"index"`
	MessageID string `json:"message_id,omitempty"`
	// Timestamp is when the narration was written, or for a step without
	// one when its first call was made.
	Timestamp time.Time `json:"timestamp,omitzero"`

	// Narration is the bounded assistant text that opened this step.
	Narration          string `json:"narration"`
	NarrationTruncated bool   `json:"narration_truncated,omitempty"`

	ToolCounts  map[string]int `json:"tool_counts"`
	FilesEdited []string       `json:"files_edited,omitempty"`
	// Mutations itemizes workspace-changing and failed calls; reads
	// are summarized by ToolCounts and the turn-level file lists.
	Mutations     []ToolCallEvidence `json:"mutations,omitempty"`
	Errors        int                `json:"errors,omitempty"`
	UnreadCalls   int                `json:"unread_calls,omitempty"`
	NoStatusCalls int                `json:"calls_without_status,omitempty"`
	Interrupts    int                `json:"interrupts,omitempty"`
	Denials       int                `json:"denials,omitempty"`
	Sidechains    []Sidechain        `json:"sidechains,omitempty"`
	CostUSD       float64            `json:"cost_usd"`

	// Calls is every tool call of the step with its input and output as
	// the transcript has them. Not part of the bounded evidence: it is
	// what ccx trace --tools prints (CallsReport).
	Calls []*Call `json:"-"`
}

// Call is one tool call and, once it returned, its result.
type Call struct {
	Message *parser.Message
	Use     parser.ContentBlock
	Result  *parser.ContentBlock
	Ended   time.Time
	Denied  bool
}

type ToolCallEvidence struct {
	MessageID string    `json:"message_id,omitempty"`
	ToolID    string    `json:"tool_id,omitempty"`
	Name      string    `json:"name"`
	Timestamp time.Time `json:"timestamp,omitzero"`
	// Summary is a bounded one-line excerpt of what the call ran, for
	// command-carrying tools (Bash and provider dialects normalized to
	// it). Paths answer "did it touch the workspace"; Summary answers
	// "how" without opening the raw JSONL.
	Summary          string   `json:"summary,omitempty"`
	Paths            []string `json:"paths,omitempty"`
	MutationCapable  bool     `json:"mutation_capable"`
	MutatesWorkspace bool     `json:"mutates_workspace"`
	Reads            bool     `json:"reads"`
	IsError          bool     `json:"is_error,omitempty"`
	// Denied: the human rejected this call at the permission prompt.
	// Such a call is not an error and did not run.
	Denied bool `json:"denied,omitempty"`
	// Unread: what this call did to files is not in the record, so its
	// paths are not known (parser.ContentBlock.Unread).
	Unread bool `json:"unread,omitempty"`
	// NoStatus: whether this command failed is not in the record.
	NoStatus bool `json:"no_status,omitempty"`
}

type Sidechain struct {
	AgentID           string             `json:"agent_id"`
	AgentType         string             `json:"agent_type"`
	Summary           string             `json:"summary"`
	ToolCalls         int                `json:"tool_calls"`
	ToolCallEvidence  []ToolCallEvidence `json:"tool_call_evidence,omitempty"`
	FilesEdited       []string           `json:"files_edited,omitempty"`
	FilesRead         []string           `json:"files_read,omitempty"`
	Status            string             `json:"status,omitempty"`
	TranscriptOmitted bool               `json:"transcript_omitted"`
	MessageCount      int                `json:"message_count,omitempty"`
	InputTokens       int                `json:"input_tokens,omitempty"`
	OutputTokens      int                `json:"output_tokens,omitempty"`
	CostUSD           float64            `json:"cost_usd,omitempty"`
}

type GitCorrelation struct {
	RepoRoot string `json:"repo_root,omitempty"`
	// ResolvedFrom records how RepoRoot was found: "session_cwd" (the
	// session's recorded cwd) or "process_cwd" (fallback — normal when
	// the session was recorded under a path this host doesn't have).
	ResolvedFrom     string           `json:"resolved_from,omitempty"`
	Branch           string           `json:"branch,omitempty"`
	Head             string           `json:"head,omitempty"`
	Dirty            bool             `json:"dirty"`
	UncommittedFiles []GitFileStatus  `json:"uncommitted_files,omitempty"`
	UncommittedStat  string           `json:"uncommitted_stat,omitempty"`
	Commits          []GitCommit      `json:"commits"`
	TurnCommitLinks  []TurnCommitLink `json:"turn_commit_links"`
}

type GitCommit struct {
	SHA       string   `json:"sha"`
	Timestamp string   `json:"timestamp"`
	Subject   string   `json:"subject"`
	Files     []string `json:"files"`
}

type GitFileStatus struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

type TurnCommitLink struct {
	TurnIndex   int      `json:"turn_index"`
	CommitSHA   string   `json:"commit_sha"`
	FileOverlap []string `json:"file_overlap"`
	Confidence  string   `json:"confidence,omitempty"`
}

type WorkspaceContext struct {
	RepoRoot     string            `json:"repo_root,omitempty"`
	Documents    []ContextDocument `json:"documents,omitempty"`
	Knowledge    []ContextDocument `json:"knowledge,omitempty"`
	Missing      []string          `json:"missing,omitempty"`
	Truncated    bool              `json:"truncated"`
	MaxBytes     int               `json:"max_bytes_per_document,omitempty"`
	MaxDocuments int               `json:"max_documents,omitempty"`
}

type ContextDocument struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Title     string `json:"title,omitempty"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
	Excerpt   string `json:"excerpt,omitempty"`
	Truncated bool   `json:"truncated"`
}

type TraceWarning struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

type TraceStats struct {
	// TurnCount counts active turns only. SupersededTurns counts
	// branch casualties (user edit/resend); they stay in turns as
	// evidence, so len(turns) = TurnCount + SupersededTurns.
	TurnCount       int `json:"turn_count"`
	SupersededTurns int `json:"superseded_turns,omitempty"`
	StepCount       int `json:"step_count"`
	// FilesEdited counts the files named by an edit tool, a patch or a
	// shell redirect. UnreadCalls is how many calls may have written
	// files without the record saying which: with any of those the count
	// is a floor, and with none found it is unknown. The JSON says so in
	// files_edited_status and gives null, never 0, for unknown.
	FilesEdited int `json:"files_edited"`
	UnreadCalls int `json:"unread_calls,omitempty"`
	FilesRead   int `json:"files_read"`
	ToolsUsed   int `json:"tools_used"`
	// ToolErrors has the same relation to NoStatusCalls: commands whose
	// exit status the record does not carry.
	ToolErrors       int `json:"tool_errors"`
	NoStatusCalls    int `json:"calls_without_status,omitempty"`
	Interrupts       int `json:"interrupts,omitempty"`
	Denials          int `json:"denials,omitempty"`
	Interjections    int `json:"interjections,omitempty"`
	WorkspaceDocs    int `json:"workspace_docs"`
	KnowledgeEntries int `json:"knowledge_entries"`
	CommitsLinked    int `json:"commits_linked"`
	UncommittedFiles int `json:"uncommitted_files"`
	// Main-loop token totals across turns (superseded included: the
	// tokens were spent). Sidechain internals are not in these.
	InputTokens       int `json:"input_tokens,omitempty"`
	OutputTokens      int `json:"output_tokens,omitempty"`
	CacheReadTokens   int `json:"cache_read_tokens,omitempty"`
	CacheCreateTokens int `json:"cache_create_tokens,omitempty"`
	ReasoningTokens   int `json:"reasoning_tokens,omitempty"`
	// TotalCostUSD is all-in: main loop plus every sidechain with
	// usage in the log. AgentsCostUSD is the sidechain share, so
	// main-loop spend = TotalCostUSD - AgentsCostUSD.
	TotalCostUSD  float64 `json:"total_cost_usd"`
	AgentsCostUSD float64 `json:"agents_cost_usd,omitempty"`
	// UnpricedTokens is the session's token count that no pricing row
	// covered; CostStatus is priced | partial | unpriced ("" when the
	// session recorded no usage). total_cost_usd 0 with cost_status
	// "unpriced" means "could not price", never "free".
	UnpricedTokens int    `json:"unpriced_tokens,omitempty"`
	CostStatus     string `json:"cost_status,omitempty"`
	// DurationSecs is wall-span (session end - start), which can dwarf
	// the work in long-running sessions. ActiveSecs is the gap-capped
	// activity sum across turns — the honest "time worked" number.
	DurationSecs  float64 `json:"duration_seconds"`
	ActiveSecs    float64 `json:"active_seconds"`
	HasSidechains bool    `json:"has_sidechains"`
}

// The states a count can be in. A count without a status is a count.
const (
	CountUnknown = "unknown"  // nothing found, and calls that were not read
	CountAtLeast = "at_least" // some found, and calls that were not read
)

func countStatus(found, unread int) string {
	switch {
	case unread == 0:
		return ""
	case found == 0:
		return CountUnknown
	}
	return CountAtLeast
}

func (s TraceStats) FilesEditedStatus() string { return countStatus(s.FilesEdited, s.UnreadCalls) }
func (s TraceStats) ToolErrorsStatus() string  { return countStatus(s.ToolErrors, s.NoStatusCalls) }

// MarshalJSON writes an unknown count as null: a script that adds it up
// or prints it must not get a zero nobody measured.
func (s TraceStats) MarshalJSON() ([]byte, error) {
	type counted TraceStats
	out := struct {
		counted
		FilesEdited       *int   `json:"files_edited"`
		FilesEditedStatus string `json:"files_edited_status,omitempty"`
		ToolErrors        *int   `json:"tool_errors"`
		ToolErrorsStatus  string `json:"tool_errors_status,omitempty"`
	}{counted: counted(s), FilesEditedStatus: s.FilesEditedStatus(), ToolErrorsStatus: s.ToolErrorsStatus()}
	if out.FilesEditedStatus != CountUnknown {
		out.FilesEdited = &s.FilesEdited
	}
	if out.ToolErrorsStatus != CountUnknown {
		out.ToolErrors = &s.ToolErrors
	}
	return json.Marshal(out)
}

// Outline is the always-fits skeleton of a session: every turn and
// step headline with rollup numbers, small enough to hold whole even
// for monster sessions. Consumers read the outline first, then drill
// into specific turns with `ccx trace --turn N`.
type Outline struct {
	Kind        string         `json:"kind"`
	GeneratedAt time.Time      `json:"generated_at"`
	Session     SessionMeta    `json:"session"`
	Stats       TraceStats     `json:"stats"`
	Turns       []OutlineTurn  `json:"turns"`
	Warnings    []TraceWarning `json:"warnings,omitempty"`
}

const OutlineKind = "ccx.outline.v1"

type OutlineTurn struct {
	Index             int            `json:"index"`
	Start             time.Time      `json:"start"`
	DurationSecs      float64        `json:"duration_seconds,omitempty"`
	ActiveSecs        float64        `json:"active_seconds,omitempty"`
	UserText          string         `json:"user_text"`
	IsCommand         bool           `json:"is_command,omitempty"`
	CommandName       string         `json:"command_name,omitempty"`
	Superseded        bool           `json:"superseded,omitempty"`
	SupersededByTurn  int            `json:"superseded_by_turn,omitempty"`
	Interjections     []Interjection `json:"interjections,omitempty"` // text is a headline
	Steps             []OutlineStep  `json:"steps"`
	Edits             int            `json:"edits,omitempty"`
	Tools             int            `json:"tools,omitempty"`
	Errors            int            `json:"errors,omitempty"`
	UnreadCalls       int            `json:"unread_calls,omitempty"`
	NoStatusCalls     int            `json:"calls_without_status,omitempty"`
	Interrupts        int            `json:"interrupts,omitempty"`
	Denials           int            `json:"denials,omitempty"`
	Agents            int            `json:"agents,omitempty"`
	InputTokens       int            `json:"input_tokens,omitempty"`
	OutputTokens      int            `json:"output_tokens,omitempty"`
	CacheReadTokens   int            `json:"cache_read_tokens,omitempty"`
	CacheCreateTokens int            `json:"cache_create_tokens,omitempty"`
	ReasoningTokens   int            `json:"reasoning_tokens,omitempty"`
	CostUSD           float64        `json:"cost_usd"`
	AgentsCostUSD     float64        `json:"agents_cost_usd,omitempty"`
	LinkedCommits     []string       `json:"linked_commits,omitempty"`
}

type OutlineStep struct {
	Index    int    `json:"index"`
	Headline string `json:"headline"`
	Tools    int    `json:"tools"`
	Edits    int    `json:"edits,omitempty"`
	Errors   int    `json:"errors,omitempty"`
	// UnreadCalls: calls that may have written files the record does not name.
	UnreadCalls   int `json:"unread_calls,omitempty"`
	NoStatusCalls int `json:"calls_without_status,omitempty"`
	Interrupts    int `json:"interrupts,omitempty"`
	Denials       int `json:"denials,omitempty"`
	Agents        int `json:"agents,omitempty"`
}
