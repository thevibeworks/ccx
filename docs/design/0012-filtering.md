# 0012: Filtering

How a reader narrows the list of sessions. cctrace has the same rules for its
runs (`docs/design/filtering.md` there), so what a hand learns in one works in
the other. A change to a rule here is a change to both.

## The question first

People open the list for "the one from this morning", then "the ones of this
project", then "what is that account being spent on". Hence:

1. **Newest first, by day.** Time is the one order nobody has to learn. Every
   other order is a press on the column that has it (When, Asks, Cost), and a
   second press gives the usual order back.
2. **Values stand on the surface.** Workspaces are a strip under the bar, in
   the order of their last activity; accounts are in the bar. A closed menu
   hides what can be chosen, and that something was.

## What a press does

3. **One press: only this. The same press again: all.** Shift, Ctrl or Cmd
   adds a second value.
4. **`All` is a value** and is pressed when no workspace is chosen. There is
   one place to look for "am I filtered?".
5. **Values of a kind are OR, kinds are AND.** Two workspaces and one account:
   either workspace, on that account.

## What the reader can trust

6. **A count is a promise.** The number on a chip is the number of rows a
   press on it shows, under every other filter that is on.
   `TestFilters_ACountIsAPromise` presses each one and counts.
7. **Values hold their place.** A chosen value whose rows are gone stays, with
   its 0. What moves when pressed cannot be pressed twice.
8. **What is hidden is counted**, with the way out beside it: "207 of 3,709
   sessions, Clear filters".
9. **The state is the URL.** Reload, Back, a second tab and a link show the
   same rows. Each press is one step back; typing is one step in all.

## Reaching it

10. `/` goes to the field, `[` and `]` step through the workspaces, `Esc`
    leaves the field and then clears.
11. A strip with more in it scrolls sideways, by wheel, finger or arrow keys,
    and fades on the side that has more.
12. The field in the bar filters by title, prompt, workspace and account while
    one types. `Enter` takes the same words inside the sessions.

## Live

"Live" is what the record says, not how old the file is
(`internal/parser/standing.go`):

| State | When | Shown |
| --- | --- | --- |
| at work | a prompt or a result without an answer yet, or a call without its result; last written under 10 minutes ago. Or a subagent wrote in the last 2 | the ink cell, blinking |
| asks you | a question or a plan is open, for up to a day | the orange cell: it waits for the human |
| neither | the turn ended, or was stopped | nothing |

A record that does not say (Grok, old Codex) counts as at work for 2 minutes
after its last write. A call that is silent for more than 10 minutes drops out
of the list although it may still run: ccx sees files, not processes.

A command the client answers by itself, `/usage` or `/model`, changes nothing:
an idle session stays idle and a working one goes on.

## Costs of a time

The figure beside a day is what was spent on that day, by every session that
is not filtered out, also by one that went on later and is listed there. A row
has the cost of its whole session, so the rows of a day add up to more; the
tip has that sum. Costs are kept per quarter of an hour (`parser.Spending`),
so a day begins at the reader's midnight.

## Accounts

The question is "which project uses up which account". An account's chip has
the cost of its sessions, and its tip has what was spent today and in the last
7 days, and the three workspaces it mostly went to in those days. A session
that ran on two accounts counts for the later one.

**Nobody names an account.** The login's email is in Claude Code's own state
file, and cctrace keeps the ones it saw; ccx remembers both. The name is the
part before the @, longer only where two would read the same. An account that
was never logged in here is the start of its id.

**Who paid is known or it is marked.** The provider's reply names the
organization it charged; cctrace records that since 0.58, and it is certain. Without
cctrace there is only what Claude Code wrote about itself, which goes stale
when credentials are replaced under a running login: of 143 sessions that
could be compared, it named the wrong account in 10. Such an account carries a
`?`, and the tip counts them. So does one from a cctrace run that held several
sessions and several accounts, and one of a session that went on without
cctrace under another name. Codex and Grok record no account.

An exported file never names an account.

## Where it applies

| List | Text | Values | In the URL |
| --- | --- | --- | --- |
| Sessions | title, prompt, workspace, account | live, starred, workspace, account, agent, time | `/sessions?q=&live=1&starred=1&project=&acct=&provider=&since=` |

`/project/<workspace>` is the list with one workspace chosen and nothing else.
The grouping is in the URL too, unlike in cctrace: "by account" and "by day"
are read as different pages, and are sent to people as such.

Not a filter: Find in a session. It lists places in one text and must not hide
the text around them.
