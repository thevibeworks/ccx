# 0011: The reader

Status: shipped with the web rewrite of 2026-12-22. Replaces 0002 and 0007
for everything the browser shows. When a page and this file disagree, one
of them is a bug.

## What a person comes for

ccx holds every run and reads its transcript. The question is always the
same: what did the agent do, and can I trust it?

The old pages answered it slowly. The start page was a directory of folder
names, one click away from any work. The session page was 10 MB for a
three-turn session, its outline read "Bash / Bash / response", and a toolbar
floated over the text. The first run was a blank tab for as long as the scan
took: 44 s on a 14 GB store.

## The frame

    +--------------------------------------------------------------+
    | ccx  workspace / session  state  everything|answers  find ... |
    +--------------------------------------------------------------+
    | tape: the run against time                                    |
    +------------------+----------------------+------+-------------+
    | OUTLINE          | READING              | JUMP | DETAILS     |
    | turns and steps  | 46rem measure        | rail | opens on ask|
    +------------------+----------------------+------+-------------+

1. One bar, 46 px. No navigation rail. Nothing floats over the text.
2. At most two bands above content. On a list the second band is the filter
   strip (0012), and the first group's name shares a line with the column
   names. On a session it is the tape, and reading starts at 98 px.
3. Outline left, reading centre, details right. Details are absent until
   asked for and give their width back.
4. The jump rail has a column of its own beside the text: top, previous and
   next ask, this turn's answer, next failed call, end. It has words and keys
   where there is room, icons where there is not, and is a bar at the bottom
   of a phone. A jump that leads nowhere is grey, never gone.
5. The side columns are as wide as the reader drags them; arrow keys do it
   too, a double-click gives the usual width back. The width is kept per
   browser and applied before the first paint.
6. One field per bar, and it is always the same field: on a list it filters,
   in a session it finds.

## The address

`3.4` is turn 3, step 4. It is the same number in the outline, beside the
text, on the tape, in the URL (`?turn=3.4`), in a copied link and in `ccx
trace`. The page does not count for itself: `internal/web/run.go` follows the
segmentation of `internal/trace`, and a test compares the two step by step.
A citation in a recap opens the step it cites.

`/s/<id>` is a session's short address, for a status line, a script or a
message; `/s/<id>/3.4` opens a step. The start of an id is enough while only
one session has it.

**An address opens the session it names, or none.** ccx used to take the
first session whose id began that way: on one machine 109 eight-character
starts were shared by 329 sessions, and a link could open another workspace's
session under the first one's name. Now an address that fits several asks
which one (300), one with the wrong workspace is sent to the right one (302),
and one that fits none says so (404). The CLI has the same rule, from the same
function (`internal/parser/find.go`).

## The turn

- The human's ask is the heading: an orange key in the margin, a hairline of
  ink above. A long ask is set as text, not as a heading.
- The agent's words sit on the page. No card, no role label.
- The work between words is one line per step, in a sentence: "Read 4 files,
  ran 2 commands", with what failed and how long it took. It opens in place.
- What the human types while the agent works is a line in the running turn:
  the orange cell in the margin, without a number, "You stepped in", and
  their words in full. It stands where the agent read it, so the work of a
  step before it and the work after it are two lines, each with its own
  calls. It is no turn: every address stays what it was. On the tape it
  shares the mark under the step with a stop and a refused call; in the
  shape of a list row it is an orange cell.
- The final answer of a turn is never folded.
- A subagent is a line on the call that started it. It is matched by agent
  id, or by its brief while it is still running, never by order.
- "Answers" hides the work and leaves what the human said and final answers.

## Lists

- One line per session: when, its shape, its title, then the prompt that
  started it, workspace, account, model, asks, cost.
- A thread that a Codex agent started is a row with its own cost, marked as a
  helper and named by its task. Codex records it as a session, and its parent
  is in Details. It is not added to the parent, or it would count twice.
- The title is what the run was about: the name the human gave it, else the
  one the agent gave it, else the first prompt.
- Cost includes subagents, here and everywhere else.
- What is cut or hidden is counted, next to the control that shows it.

## What a session is doing

Beside its title a session says what goes on: "Bash 42s", "asks you", or
nothing once the turn has ended. What counts as live is in 0012.

After that, how long the prompt cache still holds: `cache 59m 35s`, counted
from when the last request left, by the lifetime the transcript records for
it. Its tip has the price of the next prompt now and after. Only Claude Code
writes the lifetime down, so only its sessions have the countdown.

## Tips

A tip is a name with a figure, and up to six rows of `label  value`. It
answers "what is this number made of" at a glance and is never a sentence to
read. The grammar is the one cctrace uses (`tips.go`), and a test holds the
size. What needs explaining goes on a page.

## Material

The house's, shared with cctrace: `house.md` says what it means and
`internal/web/static/house.css` holds it, the same file in both. Orange is
the human, ink is the machine, hollow is not measured. The theme follows the
system until `theme` in the config or `d` says otherwise.

Every row of the list has the shape of its session: `Session.Shape`, folded
by the quick parse, on the scale that gives the tape its height
(`internal/parser/shape.go`).

## Behaviour

- The frame is sent before the transcript is parsed. A first scan shows how
  many files are read.
- Search has one field, the one in the bar. It reads files, there is no
  index: what is named after the query is there at once, then transcripts
  are read, newest first, and the page says how many are done. It ends when
  the reader types on or leaves.
- What a search finds is what the whole sessions hold, in the same steps and
  the same words. What it reads of them is less (`parser.Search`), it keeps
  none, and all searches together parse at most 1 GB of files at a time.
- What a call returned is fetched when its step is opened. An HTML export
  carries everything and needs no server.
- A live session follows new steps only while the reader is at the end.
  Otherwise it counts them and waits.
- Unknown is shown as unknown. A model without a price costs "unknown", not
  $0.
- Nothing is loaded from another host. A test holds this for every page.
- A small key is a small step: `j` and `k` steps, `J` and `K` asks, `Enter`
  opens the work. cctrace has the same keys.
- Old URLs keep working: every route, `?turn=N` and `#msg-...`.

## What was removed, and why

| Removed | Reason |
| --- | --- |
| Project index as the start page | It listed folders. Workspaces are now a column beside the sessions |
| Tailwind from a CDN | It told another host that a private transcript was open, and broke offline |
| "Load earlier" and `?all=1` | The whole conversation loads; results load when opened |
| Per-block fold, raw and copy buttons | One line per step opens it; raw is a link on each call |
| Filter chips inside a session | Find covers every kind and labels each match with it |
| Rotating status words in the live bar | The state beside the title |
| The column of workspaces beside the list | It took a fifth of the width to say what a strip says in a line, and could not choose two |
| A menu for the order of the list | The columns are the order. By tokens and by messages is in `ccx sessions --sort` |
| "Live" for a file written lately | It called a finished session live, and a ten-minute build dead |
| Settings as a tab | It is read, rarely, and changes nothing. It is in the menu. Insights is a tab once there is a report |
| Opening at the last ask | It was the middle of a page without a title. A session opens at its beginning, a running one at its end, and where one stopped it goes on |
| The second field on the search page, and the results beside a column | The bar has a field, and it holds the query. Results have the width of every other page |
| Per-session theme and layout toggles | The page has one layout; `d` switches the theme everywhere |

## What is not here, and why

Tokens per second and the time to the first token. A transcript has one time
per record, written when the record is complete; from that a rate can be
guessed and not measured. cctrace sits on the wire and measures both.

## Where it lives

| File | Holds |
| --- | --- |
| `run.go` | the run: turns, steps, calls, agents, addresses |
| `render.go` | a run as HTML: turns, outline, tape |
| `session.go` | the session page and the parts it fetches |
| `library.go`, `sessions.go` | the snapshot of all sessions, and the list |
| `address.go` | from what a link says to one session; `/s/`, `/api/about` |
| `tips.go` | what a tip says; the state and the cache beside the title |
| `find.go`, `find_state.go` | search, in one session and in all of them; what searches share |
| `static/house.css`, `static/fonts.css` | the material, shared with cctrace |
| `static/app.css`, `static/app.js`, `templates/` | the rest of the front end |
