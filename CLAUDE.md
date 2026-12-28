# ccx

Session viewer for Claude Code. Browse, inspect, search, and export conversations.

## Quick Start

```bash
ccx web                   # Start web UI at localhost:8080
ccx projects              # List all projects
ccx sessions              # List sessions for this workspace
ccx sessions --all        # List sessions across all projects
ccx view                  # The conversation of the latest session here
ccx export --format=html  # Export to HTML
```

## Core Principles

### Data Model: Trees, Not Logs

Sessions are **trees**, not flat message lists. This affects everything.

```
message {
  uuid: "abc-123"
  parentUuid: "xyz-789"      // tree structure
  isCompactSummary: true     // context compaction marker
  isSidechain: true          // agent branch
}
```

Key structures:
- `parentUuid` links child to parent (orphans become roots)
- `isCompactSummary` marks compaction boundaries
- `isSidechain` identifies agent task branches
- `agentId` links sidechain messages to agent session

### Read-Only by Design

ccx treats `CLAUDE_CODE_HOME` (~/.claude) as **read-only**. Never modify:
- Session JSONL files
- Claude Code config/settings
- Any Claude Code state

ccx writes only to its own directories:
- `$XDG_CONFIG_HOME/ccx/` - configuration
- `$XDG_DATA_HOME/ccx/` - SQLite (stars)

### Single Binary, Zero Dependencies

All CSS/JS embedded in Go templates. No CDN, no external files.
Pure Go (no CGO) enables true cross-platform compilation.

```bash
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./cmd/ccx
```

## Architecture

```
ccx/
  cmd/ccx/main.go        Entry point
  internal/
    cmd/                  Cobra commands
    parser/               JSONL parsing + tree building
    render/               Output formats (HTML, MD, Org, JSON)
    web/                  HTTP server + embedded templates
    i18n/                 Web UI catalogs (en, zh-CN)
    accounts/             Whose quota a session spent, and who that is
    db/                   SQLite persistence (stars)
    config/               CLAUDE_CODE_HOME logic
```

### Two-Level Parsing

**Quick parse** (session lists): O(lines), single pass
- Summary from first non-XML user message
- First/last timestamps
- Message/tool/sidechain counts
- Token usage stats

**Full parse** (session view): O(messages)
- Complete tree reconstruction via parentUuid
- All content blocks parsed
- Used only when viewing individual sessions

**Search parse** (search over all sessions): the full parse, with the
output of tools left out before the JSON is decoded unless the query may be
in it (`parser.Search`). Never cached. A parser change that shows more of an
output, or reads more from it, has to be checked against what is cut;
`TestSearch_FindsWhatTheWholeSessionHas` compares the two.

### Scanner Buffer

Tool results can exceed 64KB. Use 10MB max:

```go
scanner.Buffer(buf, 10*1024*1024)
```

## UI/UX Philosophy

### Clarity Over Cleverness

- Text labels > cryptic Unicode symbols
- Explicit behavior > implicit magic
- Users shouldn't guess what buttons do

```html
<!-- Bad -->
<button>↑</button>

<!-- Good -->
<button>↑ Prev</button>
```

### Terminal-Friendly

- ASCII-compatible where possible
- Keyboard navigation (j/k, /, o, Enter, ?)
- Works without mouse

### Progressive Disclosure

- One line per step says what the work was; opening it fetches the calls
  and their results (`/api/step`)
- The final answer of a turn is never folded
- HTML export carries everything inline and needs no server

### The design contract

`docs/design/house.md` is the language ccx shares with cctrace: what a
color, a cell and a typeface mean. `docs/design/0011-reader.md` holds the
rules of the web UI: the frame, the `turn.step` address, the turn grammar.
`docs/design/0012-filtering.md` says how a list is narrowed, what "live" means
and when an account is certain. Read them before changing a page. These rules
are checked by tests:

- Step addresses equal `ccx trace` addresses.
- An address opens the session it names, or none. Never the first that fits.
- The number on a filter is the number of rows it shows.
- No page loads anything from another host.
- Captured text never becomes markup.

All tokens are in `internal/web/static/house.css`; cctrace has the same file,
so change both. Every string a
person reads is a key in `internal/i18n`, in English and Chinese.

## Code Quality

### Verify Before Code

1. Inspect actual DOM before writing selectors
2. Read API docs before using unfamiliar functions
3. Trace code path mentally: "What will this actually do?"

### API Selection

| Need              | Wrong                | Right                     |
|-------------------|----------------------|---------------------------|
| Viewport position | offsetTop            | getBoundingClientRect()   |
| Scroll to element | Manual math          | scrollIntoView()          |
| Refresh content   | location.reload()    | fetch() + innerHTML       |

### State Lifecycle

`location.reload()` kills ALL JavaScript state. Prefer fetch + DOM update.

| State Type      | Survives reload? | Preservation            |
|-----------------|------------------|-------------------------|
| Scroll position | No               | sessionStorage          |
| UI toggles      | No               | URL params / localStorage|
| Active section  | No               | URL hash                |

### Accuracy Over Features

If you can't guarantee accuracy, don't display it.

Example: We removed cost estimation and lines-changed tracking because:
- Cost: Claude Code calculates at runtime, not stored in JSONL
- Lines: Agent sidechains in separate `agent-*.jsonl` files

Token counts are accurate (from API `message.usage`), so we kept those.

## Security

### URL Sanitization

Only allow `http://` and `https://`:

```go
func isSafeURL(u string) bool {
    return strings.HasPrefix(u, "http://") ||
           strings.HasPrefix(u, "https://")
}
```

### Link Hardening

All external links get tabnabbing prevention:

```html
<a href="..." target="_blank" rel="noopener noreferrer">
```

### Deterministic Output

Go maps iterate randomly. Sort keys for consistent tool previews:

```go
keys := make([]string, 0, len(m))
for k := range m { keys = append(keys, k) }
sort.Strings(keys)
```

## Development Workflow

### Commands

```bash
make build      # Build ./bin/ccx
make test       # Run tests
make fmt        # gofmt + goimports
make lint       # golangci-lint (run make tools first)
```

### Before Commit

1. `make fmt` - format code
2. `make test` - tests pass
3. `make build` - builds cleanly

### Release Process

```bash
# 1. Update CHANGELOG.md ([Unreleased] -> [x.y.z] - date)
# 2. Commit
git commit -m "docs: release vX.Y.Z"

# 3. Tag
git tag -a vX.Y.Z -m "vX.Y.Z: summary"

# 4. Push (triggers GitHub Actions)
git push origin main --tags
```

GitHub Actions cross-compiles darwin/linux arm64/amd64 on tag push.

### Devlog Convention

New entry for significant work in `docs/devlog/YYYY-MM-DD-topic.org`:

```org
* [YYYY-MM-DD] Dev Log: Topic                              :TAGS:

** Context
What situation prompted this work.

** Why
The problem being solved.

** What
- =FEAT= New features
- =FIX= Bug fixes
- =CHANGE= Modifications
- =REMOVED= Deletions

** How
Implementation details, code snippets.

** Decisions
| Decision | Alternatives | Rationale | DRI | Timestamp |

** Notes
Gotchas, key insights, open questions.
```

## Decision Principles

1. **Validate before building** - Core value first, fancy features later
2. **Start simple** - No auth until needed, no config until needed
3. **Remove wrong over display wrong** - Inaccurate data is worse than no data
4. **Preserve history** - Devlogs document what was true at each point in time
5. **Single binary wins** - Embedding beats external dependencies

## Non-Goals

- NOT an IDE plugin or LSP server
- NOT modifying Claude Code sessions (read-only)
- NOT real-time collaboration (Google Docs-style)
- NOT targeting non-technical users

## Data Locations

```
~/.claude/                    # CLAUDE_CODE_HOME (read-only)
├── projects/                 # Sessions by encoded project path
│   └── -Users-eric-foo/      # Project folder (path encoding)
│       └── <uuid>.jsonl      # Session files
├── settings.json             # User preferences
└── statsig/                  # Telemetry (ignored)

~/.config/ccx/                # ccx config
~/.local/share/ccx/ccx.db     # ccx SQLite (stars)
```

## Dev Notes

- Go 1.24+ (pure Go, no CGO needed)
- `make build` or `go build -o bin/ccx ./cmd/ccx`
- `make test` or `go test ./...`
- Deps: cobra, viper, modernc.org/sqlite, klauspost/compress/zstd (pure Go)

## References

- [Simon Willison's claude-code-transcripts](https://github.com/simonw/claude-code-transcripts)
- GitHub CLI patterns
- Atlas CLI patterns
