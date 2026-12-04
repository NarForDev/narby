# Interactive terminal interface

`narby` opens a full-screen terminal app straight into a chat, with a tab per
task across the top and a sessions overlay of tasks and repositories. Every CLI command is also available inside it as a
`/` command. It is a client of the supervisor, so agents keep working when it
closes and the CLI works alongside it. It implements the foundations of
features 64 (task status), 35 (attention: approvals, failed turns, failing
checks, finished turns; not yet agent questions), 24 (streaming chat)
and 28 (follow-up queue and live steering). All stay `planned` in the catalog
until their full descriptions are met.

## Decisions

| Question | Decision |
| --- | --- |
| Library | Bubble Tea v2, Bubbles v2, Lip Gloss v2 (already dependencies). No agent TUI is forked: Crush is FSL-licensed and competes; pi-tui and opencode are TypeScript |
| Screen | Full screen (alternate screen) with a screen stack. Inline output cannot host a menu, switch tasks, re-wrap on resize, or later hold a diff viewer, file tree or dashboard |
| First screen | Chat-first, as in pi, Claude Code and opencode: tabs of chats at the bottom of the stack; the task list is an overlay (Ctrl+O), not a menu to get through |
| Tabs | One per task, showing its current chat. Opened ones plus every task that is running or needs the user; closing hides a tab, never stops its agent. In memory for the run |
| Transcript | Rebuilt from the session's stored events, so it re-wraps on resize and survives switching tasks or reopening Narby |
| Look | Plain text, no background colors (the terminal's theme and transparency show through). Color marks meaning only: diff additions and removals, failures, waiting approvals, success, and the agent's replies by provider (Claude magenta, Codex cyan, Ollama blue; `turn.started` names the provider). The input, the slash popup, the sessions overlay and the palette sit in faint rounded frames; the transcript has none, so selecting text copies no border characters |
| Commands | `/` runs any CLI command inside the TUI, from the same command tree, so no command is implemented twice and new commands appear automatically |
| Typing during a turn | Enter steers a running Codex turn (`turn/steer`); Claude Code and Ollama cannot be steered, so for them Enter queues, like Tab. Tab queues the message to start when the turn completes |
| Isolation | Unchanged: agents work in task worktrees, never the user's checkout |

## Screens

**Tabs** (opens first)

```
 [● #3 Fix login timeout]  ? #1 Add greeting   ✓ #2 Update docs   +
 Fix login timeout · running                           1 waiting in other tasks
 ────────────────────────────────────────────────────────────────────────────
 › add a --name flag to greet.py
 · Planning the change
 $ python greet.py --name Ada
   exit 0 in 41ms
   │ Hello, Ada
   ✎ greet.py (update)
 Added --name; it defaults to "world".
 ✓ turn completed
 › now write a test
 I'll add test_greet.py using pytest…▌
 ? approval waiting: python -m pytest
   y accept · n decline · c cancel turn · Tab back to typing
 ⧗ 1 queued for after this turn
 ╭──────────────────────────────────────────────────────────────────────────╮
 │ > _                                                                      │
 ╰──────────────────────────────────────────────────────────────────────────╯
 codex, model gpt-5 · narby/3-fix-login-timeout   Enter steer · Tab queue · Esc stop
```

While a turn runs, a faint activity line above the input shows a spinner,
what the agent is doing (`working`, `thinking`, `running a command`,
`writing`, `stopping`) and how long the turn has run; it is hidden while an
approval waits. Live reasoning is one line marked `(Ctrl+R)` when it hides
more; a running command shows its last five lines (carriage returns rewrite
a line, lines are cut to the width, at most 4 KiB is kept), keyed by the
command's item id so commands running at once do not mix.

Started inside a registered repository, the focused tab is that repository's
most recent task that is not done or in the backlog (a backlog task has no
worktree to chat in yet); tasks running a turn or needing the user get their
own tabs beside it. The row of tabs shows only once there are two or more;
one tab shows just its header. With none, Narby opens one empty tab:

```
 New chat in demo
 ────────────────────────────────────────────────────────────────────────────
 Type a message to start a task in demo, / for commands, or Ctrl+O to open one.

 ╭──────────────────────────────────────────────────────────────────────────╮
 │ > _                                                                      │
 ╰──────────────────────────────────────────────────────────────────────────╯
                                   Ctrl+T new · Ctrl+O sessions · Ctrl+P palette
```

A message typed there starts a task, after asking once per run:

```
 ? Start a task in demo with this message? It creates a worktree and branch.
   Enter or y start · n or Esc edit the message
```

Enter registers the repository if it is not yet, creates a task titled from
the message's first line (cut near 60 characters), starts it and sends the
message as its first turn; the tab becomes the task's. `n` puts the message
back in the input. Once agreed, later first messages in the run start a task
without asking. Outside a git repository the hint says to start Narby in one.

**Slash popup** (typing `/` at the start of the input)

```
 ╭──────────────────────────────────────────────────────────────────────────╮
 │ Chat                                                                     │
 │ ▸ /new        Create a task in this repository and start it              │
 │   /model      List the provider's models, or choose one                  │
 │   /effort     Choose the next turns' reasoning effort                    │
 │   /plan       subcommands: approve, cancel, show, start                  │
 │   …                                                                      │
 │ Review & ship                                                            │
 │   /diff       Show what changed in a task's worktree                     │
 ╰──────────────────────────────────────────────────────────────────────────╯
 ╭──────────────────────────────────────────────────────────────────────────╮
 │ > /_                                                                     │
 ╰──────────────────────────────────────────────────────────────────────────╯
```

`/` alone lists every command under its group's name (Chat, Review & ship,
Setup, More for any command not placed in a group); a command with
subcommands but no action of its own is listed before them with their names.
Typing after `/` fuzzy-filters them, best match first, without group names.
It is at most twelve rows and sits above the input, never over the header. Up/Down move; Tab completes the highlighted command into the
input; Enter completes it as well, or, when the input already is exactly the
highlighted command, runs it (so `/quit` Enter quits and `/qu` Enter completes
first). Esc closes the popup and keeps the input. With no popup, Tab queues
a message as before (a `/` line is never queued).

**Sessions** (Ctrl+O or `/sessions`; `/home` is the same), over the tabs

```
 Sessions test

 Needs you
 ▸ ? #1   Add greeting  1 approval waiting

 Tasks
   #3  Fix login timeout      demo   running · codex · narby/3-fix · now
   #1  Add greeting           demo   idle · 1 waiting for you
   #2  Update docs            narby   backlog
   +   New task in demo

 ↑↓ move · Enter open · n new task · / command · Esc close · q quit
```

Enter opens the task in a tab (the focused tab if it is empty, else a new
one) or focuses its tab, and closes the overlay. Opening a backlog task asks
before starting it (creating its worktree). The overlay refreshes with the
two-second poll.

The transcript follows new output unless the user has scrolled up. Approvals
for other tasks appear in the header as "2 waiting in other tasks".

**Command output** appears in the transcript as a block, marked as Narby's and
not the agent's:

```
 ⌘ /diff stat
 │  greet.py      | +12 -1
 │  test_greet.py | +18 -0
 │ 2 files changed, +30 -1 on narby/1-add-greeting since 0b3da793fa59
```

Diff lines are green and red; everything else is plain.

## Commands inside the TUI

`/` followed by any CLI command line runs it: `/repo add D:\code\other`,
`/task new 2 "Fix tests"`, `/check add 1 test -- go test ./...`,
`/codex login`, `/approvals`, `/roadmap --query mcp`, `/status`, `/doctor`.
Typing `/` shows matching commands with their descriptions, taken from the
command tree, in the slash popup.

In a tab, commands that take a task id as their first argument use the open
task when it is omitted: `/diff`, `/diff --stat`, `/stop`, `/check run`,
`/check results`, `/task show`, `/task note "…"`, `/task goal`, `/task done`,
`/workspace remove`. These commands are listed in one table in the TUI. A
leading number is taken as the task id, except that `/plan approve <plan>`,
`/pr reply <comment> -`, `/steer <message>` and `/task note <text>` given
only those arguments use the open task (`/plan approve 3` approves plan 3).
`/comment send`, `/todo done` and `/todo rm` are not filled in: their next
argument is also a number, so both are given. After `/task archive`
succeeds the task's tab closes, since archived tasks are not listed.

Handled by the TUI itself rather than the command tree:

| Command | In the TUI |
| --- | --- |
| `/new "title" [flags]` | Creates a task in the repository Narby was started in and starts it, in the focused tab if it is empty or else a new one. Flags as `task new`: `--provider`, `--preset`, `--model`, `--effort`, `--personality`, `--objective`, `--criterion`, `--from-branch`, `--from-pr`, `--from-issue`, `--base` |
| `/review` | Opens the review screen for the tab's task: changed files with review marks beside (or above) the selected file's unified patch; `m` marks reviewed, `c` comments on a line, `s` sends comments to the agent after asking, `w` toggles uncommitted changes. `/review <subcommand>` runs the CLI's |
| `/switch <provider>` | Continues the tab's chat with another provider: `chat fork <task> --provider <name>` (or `chat new` before there is a conversation). The new chat gets the conversation replayed as text and the provider's default settings; the tab keeps the transcript with a `⇄ switched to <provider>` note |
| `/chat <task>` | Opens that task's tab, or focuses it |
| `/fork` | `/chat fork` for the tab's task |
| `/sessions`, `/home` | The sessions overlay |
| `/model [<id> [effort]]`, `/effort <level>` | `/model` lists the tab's provider's models (`models --provider`); with an id, or `/effort`, sets the task's next turns (`task set <task> --model/--effort`) |
| `/attention`, `/help`, `/quit` | Navigation |
| `supervisor run` | Not available (it would take over the terminal) |

Commands run in the background; their output streams into the transcript
line by line (so `/codex login` shows its sign-in link at once). Esc in the
tab a command was typed in cancels it before it stops a turn; Esc in another
tab leaves it running. Commands get no standard input and see a non-terminal
output, except that diff output is colored; a `-` argument (read standard
input, as `/pr reply <task> <comment> -` and `/comment add … -` take) is
refused with the command to run in a terminal instead.

## Keys

| Key | Tabs (chat) | Sessions overlay |
| --- | --- | --- |
| Enter | Send; while a Codex turn runs, steer it (other agents: queue it). In the popup: complete, or run an exact command | Open the task in a tab / confirm |
| Tab | Queue the message (while a turn runs); switch focus to/from an approval. In the popup: complete | |
| Esc | Close the popup; else cancel a running command typed in this tab; else stop the turn; else nothing | Close the overlay (or cancel typing) |
| Up / Down | Move in the popup | Move |
| y / n / c | Answer the approval when it has focus (it takes focus only if the input is empty; otherwise they are typed) | |
| PgUp / PgDn, wheel | Scroll the transcript | |
| Ctrl+R | Expand or collapse the agent's reasoning | |
| Alt+1 … Alt+9 | Focus tab 1 … 9 | |
| Ctrl+Tab, Alt+→, Ctrl+PgDn | Next tab | |
| Ctrl+Shift+Tab, Alt+←, Ctrl+PgUp | Previous tab | |
| Ctrl+T | New empty tab | |
| Ctrl+W | Close the tab (the agent keeps running) | |
| Ctrl+O | Open the sessions overlay | Close it |
| n / r | | New task / register this repository |
| / | Command line (and popup) | Command line |
| Ctrl+P | Command palette | Command palette |
| q, Ctrl+C | Ctrl+C quits | Quit |

The tab keys take precedence over the input's own: Ctrl+W no longer deletes
a word (Alt+Backspace still does) and Alt+←/→ no longer move by word
(Ctrl+←/→ and Alt+B/F still do). Many terminals do not send Ctrl+Tab or
Ctrl+Shift+Tab, hence the alternatives.

Text selection uses the terminal's own selection (Shift+drag in most
terminals while the wheel is enabled).

## Architecture

```
cmd/narby ─► cli.NewCommand ─► tui.Run(ctx, Options{Version, Cwd, Exec})
                                │            Exec runs a CLI command line with
                                │            given output; injected by cli, so
                                │            tui never imports cli
 internal/tui
 ├─ app.go        root model: screen stack, window size, global keys,
 │                attention polling, quitting
 ├─ tabs.go       the bottom screen: tab bar, which tabs exist, switching,
 │                routing messages to every tab's chat
 ├─ home.go       the sessions overlay: tasks, repositories, new task,
 │                register repository
 ├─ chat.go       transcript viewport, input, approval focus, queue line,
 │                activity and status lines, live output
 ├─ attention.go  the attention queue: who needs the user, most urgent first
 ├─ dashboard.go  a task's row details: provider, branch, age, checks
 ├─ diffview.go   the review screen: changed files and the selected patch
 ├─ patch.go      parsing a unified diff for the review screen
 ├─ palette.go    the Ctrl+P command palette
 ├─ slash.go      the "/" popup
 ├─ command.go    "/" parsing, completion from the command tree, task-id
 │                filling, running commands in the background
 ├─ supervisor.go supervisor calls and streams as tea.Cmd / tea.Msg
 └─ style.go      the few colors, light/dark aware, no backgrounds
                                │
 internal/transcript            │  events → lines; shared with `narby chat`
 ├─ Format(store.Event) []Line  │  Line{Text, Kind}: kind picks the color
 └─ Clean(string)               │  moved from cli: terminal-control removal
                                ▼
 ipc client ── one socket ──► supervisor
```

- A screen is `Update(tea.Msg) (screen, tea.Cmd)` and `View(width, height)
  string`. The tabs screen is always at the bottom; the sessions overlay and
  the palette are pushed on it, as is the review screen (`/review`). Later
  views (files, checks, dashboard) are new screens pushed on the same stack.
- Each tab is a chat with its own follow: the tabs screen passes every
  message except keys and the mouse to all its chats, and each keeps only its
  own (events and follow ends by a follow generation unique in the app,
  settings and sends by task). Keys go to the focused chat. A follow ends
  with its turn; the two-second refresh re-arms it when the task runs again,
  from the last sequence seen, so switching tabs fetches nothing. Closing a
  tab and quitting cancel its follows.
- Which tabs exist: opened ones, plus, on each refresh, every task that is
  running or has an attention entry. Closing a tab records the task's turn
  and attention entries at that moment; it returns only for a different
  running turn or an entry it did not have. Tabs that appeared on their own
  stay until closed, so the row does not shift under the user.
- The model never blocks: every supervisor call is a `tea.Cmd`. A follow runs
  in a goroutine that sends events on a channel; a command reads one at a time
  and re-arms itself. A lagged follow resumes from its last sequence and drops
  the partial text it was streaming. A follow that fails during a turn is
  retried by the next refresh that reaches the supervisor; replaying from the
  last sequence shows the turn's end. A follow that ends cleanly means no
  turn runs, so a turn shown running that was never seen to end is over.
- A `/` command prints into the tab (or overlay) it was typed in, even if the
  user switches tabs while it runs.
- `narby chat` and the TUI format events with the same `transcript.Format`.
  The CLI prints lines plainly; the TUI colors them by kind.
- Command output: `Exec` builds a fresh command tree per run, with standard
  input empty and output going to a writer that sends each line to the
  program. The diff command colors its output when the writer asks for color.

## Supervisor changes

| Change | Why |
| --- | --- |
| `project.find {path}` | Resolve a directory to its registered repository with the same root resolution as `project.add` |
| `TaskView.turn` (`running` or empty) and `queued` count | Home shows what each task is doing |
| `session.follow {all: true}` | A tab loads the whole session, not only the latest turn |
| `turn.steer {task, text}` | Adds input to the running turn (`turn/steer` with the expected turn id); `conflict` if no turn is running |
| `turn.start {queue: true}` | If a turn is running, store the message instead of failing |
| `queue.list`, `queue.clear {task}` | Inspect and drop queued messages |
| `attention.list`, `attention.seen {task}` | Each task's provider, latest turn outcome and when it ended, the latest ended turn the user has seen (table `task_views`), and its checks' latest results; polled with the task list for the home attention queue and dashboard rows |

**Queue rules.** Queued messages are stored (table `queued_messages`, so they
survive a supervisor restart) and shown in the transcript as `⧗ queued: …`.
When a turn ends `completed`, the oldest queued message starts the next turn.
After `interrupted`, `failed` or `lost` the queue stays, paused, so a stopped
or broken agent is not handed more work; sending a message, or `/queue --send`,
resumes it, and `/queue --clear` drops it. Nothing queued runs at supervisor
startup (as with turns, nothing is replayed automatically). A queued message
waits if the task is held (being finished or its worktree removed).

**Steering.** `turn.steer` sends the text to Codex with the running turn's id,
stores a `steer` event (`› ` with a mark) and returns. If the turn ended in
the meantime, the TUI sends the text as a new turn instead.

CLI additions so the TUI and CLI stay equal: `narby chat <task> "…" --queue`,
`narby steer <task> "…"`, `narby queue <task> [--clear | --send]`.

## Flows

**Opening Narby in a repository**

```
narby ─► project.find(cwd) ─► task.list + approval.list + attention.list ─►
        tabs: the repository's latest task focused, plus running and
        attention tasks; each tab: session.follow{all} renders history, then
        follows live while a turn runs
```

**Sending, steering, queuing**

```
idle     Enter "text" ─► turn.start ─► follow
running  Enter "text" ─► turn.steer ─► steer event in transcript (Codex;
                        other agents: turn.start{queue}, as Tab)
running  Tab   "text" ─► turn.start{queue} ─► queued event; starts after a
                        completed turn
```

**Approval**: an `approval` event shows the approval line and, if the input
is empty, moves focus to it; text being typed keeps the focus, so a `y` meant
as text cannot approve, and the hint says to empty the input and press Tab.
`y`/`n`/`c` call `approval.decide`; `approval.decided` (from here or another
terminal) hides it. Tab moves focus back to the input without answering.

**Running a command**: `/diff` ─► completion fills the task id ─► `Exec(["diff",
"1"], lineWriter)` in a goroutine ─► each line arrives as a message and is
appended to the transcript as a command block ─► done.

## States (chat)

```
idle ──Enter──► running ──turn.completed──► idle (then the next queued message)
                 │  ▲ Enter: steer (Codex) or queue, Tab: queue
                 ├─ approval ─y/n/c──┘
                 └─ Esc ─► stopping ─turn.completed (interrupted)─► idle, queue paused

empty tab ──/new "title"──► task.create + task.start ─► the tab follows the task
empty tab ──message, yes──► project.add (if needed) + task.create + task.start + turn.start ─► the same
```

## What changes elsewhere

- `narby` opens this app instead of the foundation screen; `narby ui` is
  removed. Since tabs were added, the old menu-first home is the sessions
  overlay, and `/home` its alias. The foundation information is in `narby status` and `narby doctor`;
  the roadmap browser is replaced by `/roadmap [--query]`.
- `design.md` describes this interface.
- README: the TUI and the new queue and steer commands.

## Testing

- `internal/transcript`: event → lines and kinds, sanitizing; `narby chat`
  output unchanged (its existing tests pass untouched).
- Supervisor: queue persistence and draining only after `completed`, pause
  after `interrupted`, steer forwarding with the expected turn id, steer with
  no running turn, `project.find`, `follow{all}`. The fake Codex gains
  `turn/steer`.
- `internal/tui`: a supervisor with the fake Codex, and a harness that feeds
  key presses and command results to the model as Bubble Tea would; tests
  assert on the view with escape sequences stripped: registering a
  repository and creating a task from the sessions overlay, a turn with an
  approval answered with `y`, Enter steering, Tab queuing, Esc stopping, and
  `/` commands with the task filled in. Tabs: the launch tab, `/new`, an
  empty tab's first message asking once then starting a task, automatic tabs with `●` and `?`,
  Alt+N and Alt+→ switching, Ctrl+W closing without stopping and the tab
  returning on new attention, Ctrl+O focusing a tab, a background tab's
  transcript, and the slash popup. `/` commands run through a fake Exec
  there; the commands themselves are tested in `internal/cli`.
- No live Codex, only temporary repositories.

## Delivery

Pull requests into `dev`:
(a) `internal/transcript` extracted (no output change) (done);
(b) queue and steer: store, supervisor, agent, CLI commands, fake Codex (done);
(c–e) the TUI: home, chat, `/` commands, `project.find`, task turn state,
colored diffs, `design.md` and README, in one change because none is usable
alone (done). The Codex sign-in indicator on home is left out: reading it
starts a Codex process, too costly to poll; `/codex status` shows it.

## Known limits

- Full screen means the conversation is not left in the terminal's scrollback
  after quitting; reopening Narby shows it, and `narby chat <task>` prints it.
- Tabs are not remembered between runs; reopening Narby rebuilds them from the
  launch repository and what is running or needs the user.
- Every open tab of a running task holds a follow stream to the supervisor.
- Very old consoles without virtual terminal support are unsupported.
