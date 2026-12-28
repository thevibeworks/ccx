# ccx

**Session viewer for coding agents** — Browse, search, and export conversations from Claude Code, Codex, and Grok.

```
ccx        # your latest sessions, in the terminal
ccx web    # all of them, in the browser
```

Nothing to set up, and nothing leaves your machine.

## Screenshots

Every session, titled by what it was about:

![The session list](screenshots/ccx-sessions.png)

A session reads as a conversation. What you typed is orange, also what you said while the agent worked, and each step's work is one line:

![A session](screenshots/ccx-session.png)

<details>
<summary>More screenshots</summary>

A step opened, with Details beside it:

![An opened step](screenshots/ccx-step.png)

"Answers" leaves the asks and what came of them:

![Answers only](screenshots/ccx-answers.png)

</details>

The sessions shown are made up.

## What it does

ccx reads session files from `~/.claude/`, `~/.codex/`, and `~/.grok/` and gives you a fast, keyboard-driven interface to browse them.

- **Multi-provider** — Claude Code + Codex + Grok sessions merged by project, with provider badges
- **One list** — every session across workspaces, titled by what it was about; one press narrows it to a workspace, an account, an agent or what is live, and the number on each is what you will get
- **What needs you** — a session says when its agent is at work and when it waits for your answer, and how long its prompt cache still holds
- **Accounts** — which project spends which account, with nothing to configure
- **Reads as a conversation** — your asks, the agent's words, and one line per step for the work between them ("Read 4 files, ran 2 commands") that opens in place; "Answers" hides the work
- **Live** — an active session grows as you read, and waits if you scrolled away
- **Find and search** — in one session or in all of them: messages, calls, results, thinking and subagents, each match labelled
- **Memory inspector** — View CLAUDE.md, MEMORY.md, AGENTS.md per project
- **Export shapes** — HTML, Markdown, Org-mode; `--shape brief` strips tool noise, `--shape human` emits only the human's numbered, citable turns
- **Evidence** — cost by turn, failed calls, edited files and agents beside the text; steps are numbered as in `ccx trace`, and `?turn=3.4` opens turn 3, step 4
- **Runner bridge** — `ccx run <skill> --agent claude|codex|grok` executes a bundled skill through your installed agent CLI, with `--dry-run` disclosure and a session receipt
- **Context trace** — `ccx trace` emits evidence for Context Folding
- **Time-sliced logs** — `ccx log` cuts through long-running session JSONL by timestamp
- **Window digest** — `ccx insight` answers "what was worked on this week, everywhere": per session the human's prompts, the agent's final answer, edits, commits, interventions and cost (with coverage), rolled up by workspace, day, provider and model; JSON for skills, HTML cockpit for humans
- **The human's profile** — `ccx me` reads only what you typed (prompt history, which outlives session cleanup): working hours, streaks and breaks, rewinds and resends, workspaces held per day, any phrase trended by month with `--term`
- **Provider filter** — `--provider cc`, `cx`, or `gx` on any command
- **Date filter** — `--after 2026-03-01 --before 2026-04-01`
- **Keyboard** — `/` find, `j/k` next and previous step, `J/K` ask, `a` answer, `e` next failed call, `[` `]` workspace, `Enter` open, `Esc` close, `d` theme, `?` for the rest

Codex packs rollouts it has not touched for a while (`.jsonl.zst`); ccx reads those as well, in memory.

Single binary, zero dependencies, read-only. Never touches your session files.

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/thevibeworks/ccx/main/install.sh | bash
```

Or via Go:
```bash
go install github.com/thevibeworks/ccx/cmd/ccx@latest
```

Or build from source:
```bash
git clone https://github.com/thevibeworks/ccx
cd ccx && make build
./bin/ccx web
```

## Usage

```bash
ccx                              # Your latest sessions here, numbered
ccx trace 2                      # What the agent did in the second one
ccx web                          # The same in the browser, with everything else
ccx projects                     # List all projects
ccx sessions                     # List recent sessions for this workspace
ccx sessions --all               # List recent sessions across all projects
ccx sessions --provider=cx       # Codex sessions in this workspace
ccx sessions --after=2026-03-01  # Date filtered
ccx sessions --all --live        # Where an agent is at work, or waits for you
ccx sessions --all --account sam # What ran on one account
ccx sessions --reviews           # Also list Codex's own review runs
ccx sessions --scope yesterday --tz +8 --all --json # Session containers by end time
ccx view [session]               # The conversation, in the terminal
ccx view [session] --at MSG_ID   # Around one cited message (search --hits / trace message_id)
ccx export --shape brief         # Export conversation-only HTML
ccx export --shape human         # Only the human's turns, citable
ccx trace [session]              # What the agent did: turns, steps, edits, errors, cost
ccx trace codex://threads/<uuid>  # Any pasted link or text with a session's UUID
ccx trace [session] --turn 3.4 --tools # Exactly what step 3.4 ran: inputs and outputs, whole
ccx trace [session] --full -o trace.json # Extract evidence for context folding
ccx related [session]            # Which sessions connect to this one (fork, handoff, mentions, shared files)
ccx log --scope yesterday --tz +8 --all --json # Time-sliced log evidence
ccx log --scope today --all --kind user_prompt # Every human prompt today, across sessions
ccx insight --scope week --all --json          # Per-session digest of the week: prompts, answers, edits, cost
ccx insight --scope month --all                # Same digest as an HTML cockpit (ccx web -> /insights)
ccx me --tz +8                                 # How you work: hours, streaks, rewinds, workspaces, by month
ccx search "auth bug"            # Search across sessions + memory
ccx search --content -w --sort first goose # Whole-word content hits, earliest first
ccx search --content -w --hits goose      # Every mention, quoted + anchored (time, session, message id)
ccx run ccx-recap --agent claude # Run a bundled skill via an agent CLI
ccx fork abc123                  # Fork session to current project
ccx doctor                       # Check setup, retention, and models without a price
```

### Links to a session

While `ccx web` runs, `http://localhost:8080/s/<session-id>` opens a session
and `/s/<session-id>/3.4` turn 3, step 4 of it, so a status line needs only
the id. The start of an id will do while no other session has it. If several
do, the page asks which one; it never picks.

## Configuration

```yaml
# ~/.config/ccx/config.yaml
theme: system            # system | dark | light
locale: auto             # auto | en | zh-CN
show_thinking: collapsed
default_format: html
allow_hosts: []          # names a tunnel or proxy reaches "ccx web" by
providers:
  claude-code:
    enabled: true
  codex:
    enabled: true
  grok:
    enabled: true
```

### Costs

A cost is what the recorded tokens cost at the vendor's list price for
that model, request by request: cache reads and writes at their own rates,
long requests at the higher rate where there is one. A plan or a discount
does not show in it. A model ccx has no price for costs "unknown", never
$0, and a new version of a model is never billed as the one before it.

Requests in fast mode cost what the vendor asks for that.

The prices are in the binary (`internal/parser/pricing.go` cites the
pages), and ccx makes no network requests. For Claude it also reads the
price list that Claude Code gets from Anthropic and keeps in
`~/.claude.json`, and uses it when it is the newer one. A model that is in
neither has no price; `ccx doctor` names such models and their share of the
tokens. If you use [cctrace](https://github.com/thevibeworks/cctrace),
ccx takes the Claude and GPT models it does not know from the price list
cctrace keeps at `~/.local/share/cctrace/pricing.json`, and `doctor` says
which.

Grok sessions show token counts but never cost: pricing is
unverified, and a guessed dollar figure is worse than none.

### Accounts

ccx shows whose quota a session spent. If [cctrace](https://github.com/thevibeworks/cctrace)
0.58 or later recorded the session, that is what the provider's replies said. Otherwise it
is what Claude Code noted about its own login, shown with a `?`: that note
goes stale when credentials are replaced while it runs. The name is from the
login's email, which ccx reads in `~/.claude.json` and keeps in its own
directory, so that a session still has it after you switch accounts. Codex
and Grok sessions record no account.

Override provider homes:
```bash
ccx --claude-home /path web
ccx --codex-home /path web
ccx --grok-home /path web
```

## Data safety

ccx treats all agent data as **read-only**. Writes only to its own directories:
- `$XDG_CONFIG_HOME/ccx/` — config
- `$XDG_DATA_HOME/ccx/` — stars, insight reports, the names of the accounts
  you used (`accounts.json`) and a parse cache. The
  cache holds copies of transcripts and is readable by you alone, as the
  originals are.

### Credentials in transcripts

People paste keys into prompts, and agents run commands that carry them.
`trace`, `export`, `log`, `insight`, `search`, `sessions` and `related`
are made to be piped and shared, so they print `[redacted:<kind>]` in
place of tokens, keys, passwords in URLs and values named like one, and
say how many. `--no-redact` keeps them. Files exported from the web UI are
redacted too, with the count in the file (`&redact=0` keeps them; JSON has
only the marks). Its pages, and `ccx view`, show you your transcripts as
they are.

It is a safety net, not a proof: a password made of plain words looks like
plain words. Read what you publish.

### Who can read `ccx web`

There is no login. It listens on `localhost` unless `--host` says
otherwise, and it answers only to names that no web site can claim:
`localhost`, IP addresses, names without a dot, names under
`.localhost`, `.local` and `.internal`, and the `--host` name. Everything
else gets a 403. Otherwise a page you visit could point its own name at
your machine and read your sessions through your browser.

Behind a tunnel or a reverse proxy, name the host it is reached by, in
any one of these ways:

```bash
ccx web --allow-host ccx.example.com          # repeatable
CCX_ALLOW_HOSTS=ccx.example.com ccx web       # commas between names; docker-compose.yml passes it on
```
```yaml
allow_hosts: [ccx.example.com]                # ~/.config/ccx/config.yaml
```

That says which name is yours. It does not say who may use it: put a
login in front (Cloudflare Access, your proxy's auth) before you do.

## Claude Code skills

ccx ships with Claude Code skills, embedded in the binary:

- **ccx** — Session viewer. Browse, search, export sessions from inside Claude Code.
- **ccx-recap** — What did the agent actually do? Recaps a session or time window from trace evidence: story, decisions, verified-vs-claimed, cost. Ends by landing the distillation in your durable store with `[ccx:<session-id> #turn.step]` citations.
- **ccx-retro** — Where did it go wrong and what should change? Mines a session for mistakes, corrections, and saves, then proposes evidence-cited patches to CLAUDE.md/AGENTS.md/skills/memory — behind a human gate.

Install them from the binary so the skill text always matches the CLI
surface of the build you are running (skills version with the repo,
binaries with tags — copying from a checkout invites drift):

```bash
ccx skills install                   # -> ~/.claude/skills/
ccx skills install --scope project   # -> ./.claude/skills/
ccx skills list                      # show drift between installed copies and this binary
```

Usage:
```bash
/ccx-recap                           # Recap the latest session here
/ccx-recap <session-id>              # Recap a specific session
/ccx-retro                           # What went wrong -> proposed rule patches
```

The JSON contracts these skills consume (`ccx.outline.v1`,
`ccx.turn.v1`, `ccx.calls.v1`, `ccx.trace.v2`, `ccx.log.v1`) are documented in
[docs/schema.md](docs/schema.md).

## Credits

Inspired by [Simon Willison's claude-code-transcripts](https://github.com/simonw/claude-code-transcripts). Rebuilt in Go with live tailing, multi-provider support, and a web UI.

## License

Apache 2.0

---

Built by [thevibeworks](https://github.com/thevibeworks) · [@ericwang42](https://x.com/ericwang42)
