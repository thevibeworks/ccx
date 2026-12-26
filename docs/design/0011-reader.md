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
    | ccx  workspace / session        everything|answers  find  ... |
    +--------------------------------------------------------------+
    | tape: the run against time                                    |
    +------------------+--------------------------+----------------+
    | OUTLINE          | READING                  | DETAILS        |
    | turns and steps  | 46rem measure            | opens on ask   |
    +------------------+--------------------------+----------------+

1. One bar, 46 px. No navigation rail. Nothing floats over the text.
2. At most two bands above content. On a list the second band is the filter
   row, and the first group's name shares a line with the column names, so
   the first row starts at 112 px. On a session it is the tape, and reading
   starts at 98 px.
3. Outline left, reading centre, details right. Details are absent until
   asked for and give their width back.

## The address

`3.4` is turn 3, step 4. It is the same number in the outline, beside the
text, on the tape, in the URL (`?turn=3.4`), in a copied link and in `ccx
trace`. The page does not count for itself: `internal/web/run.go` follows the
segmentation of `internal/trace`, and a test compares the two step by step.
A citation in a recap opens the step it cites.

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
  started it, workspace, model, asks, cost.
- The title is what the run was about: the name the human gave it, else the
  one the agent gave it, else the first prompt.
- Cost includes subagents, here and everywhere else.
- What is cut or hidden is counted, next to the control that shows it.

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
| Rotating status words in the live bar | A dot and the word "live" |
| Settings as a tab | It is read, rarely, and changes nothing. It is in the menu. Insights is a tab once there is a report |
| Opening at the last ask | It was the middle of a page without a title. A session opens at its beginning, a running one at its end, and where one stopped it goes on |
| The second field on the search page, and the results beside a column | The bar has a field, and it holds the query. Results have the width of every other page |
| Per-session theme and layout toggles | The page has one layout; `d` switches the theme everywhere |

## Where it lives

| File | Holds |
| --- | --- |
| `run.go` | the run: turns, steps, calls, agents, addresses |
| `render.go` | a run as HTML: turns, outline, tape |
| `session.go` | the session page and the parts it fetches |
| `library.go`, `sessions.go` | the snapshot of all sessions, and the list |
| `find.go`, `find_state.go` | search, in one session and in all of them; what searches share |
| `static/house.css`, `static/fonts.css` | the material, shared with cctrace |
| `static/app.css`, `static/app.js`, `templates/` | the rest of the front end |
