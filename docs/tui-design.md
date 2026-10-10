# Interactive terminal interface

`suki` opens a full-screen terminal app: a home menu of tasks and repositories,
and a chat screen per task. Every CLI command is also available inside it as a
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
| Transcript | Rebuilt from the session's stored events, so it re-wraps on resize and survives switching tasks or reopening Suki |
| Look | Plain text, no background colors (the terminal's theme and transparency show through). Color marks meaning only: diff additions and removals, failures, waiting approvals, success |
| Commands | `/` runs any CLI command inside the TUI, from the same command tree, so no command is implemented twice and new commands appear automatically |
| Typing during a turn | Enter steers the running turn (`turn/steer`); Tab queues the message to start when the turn completes |
| Isolation | Unchanged: agents work in task worktrees, never the user's checkout |

## Screens

**Home** (opens first)

```
 suki b8dbf8a

 Tasks                                          
 ▸ #3  Fix login timeout      demo   running · 1 approval waiting
   #1  Add greeting           demo   idle · 2 queued
   #2  Update docs            suki   backlog
   +   New task

 Repositories   demo  D:\code\demo      suki  D:\NAR\Coding\suki

 Enter open · n new task · r add this repo · / command · ? help · q quit
```

Started inside a git repository, the cursor starts on that repository's most
recent task, or on "New task" with the repository selected. If the
repository is not registered, the home screen offers `r` to register it; Suki
never registers or creates anything without a key press. Opening a backlog
task asks before starting it (creating its worktree). Home refreshes every two
seconds while shown.

**Chat** (Enter on a task)

```
 #1 Add greeting · demo · suki/1-add-greeting · codex · running      Esc stop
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
 ────────────────────────────────────────────────────────────────────────────
 ? Codex asks to run: python -m pytest      because: run the new test
   y accept · n decline · c cancel turn · Tab back to typing
 queued: also update the README
 ────────────────────────────────────────────────────────────────────────────
 > _
 Enter steer · Tab queue · /diff · /check · PgUp/PgDn scroll · Esc stop/home
```

The transcript follows new output unless the user has scrolled up; it then
stays put and shows "↓ new output". Approvals for other tasks appear in the
header as "2 waiting elsewhere" (attention).

**Command output** appears in the transcript as a block, marked as Suki's and
not the agent's:

```
 ⌘ /diff stat
 │  greet.py      | +12 -1
 │  test_greet.py | +18 -0
 │ 2 files changed, +30 -1 on suki/1-add-greeting since 0b3da793fa59
```

Diff lines are green and red; everything else is plain.

## Commands inside the TUI

`/` followed by any CLI command line runs it: `/repo add D:\code\other`,
`/task new 2 "Fix tests"`, `/check add 1 test -- go test ./...`,
`/codex login`, `/approvals`, `/roadmap --query mcp`, `/status`, `/doctor`.
Typing `/` shows matching commands with their descriptions, taken from the
command tree.

In a chat, commands that take a task id as their first argument use the open
task when it is omitted: `/diff`, `/diff --stat`, `/stop`, `/check run`,
`/check results`, `/task show`, `/task note "…"`, `/task goal`, `/task done`,
`/workspace remove`. These commands are listed in one table in the TUI.

Handled by the TUI itself rather than the command tree:

| Command | In the TUI |
| --- | --- |
| `/chat <task>` | Opens that task's chat screen |
| `/home`, `/help`, `/quit` | Navigation |
| `/queue`, `/queue clear` | Show or drop the open task's queued messages |
| `ui`, `supervisor run` | Not available (they would take over the terminal) |

Commands run in the background; their output streams into the transcript
line by line (so `/codex login` shows its sign-in link at once). Esc cancels a
running command before it stops a turn. Commands get no standard input and
see a non-terminal output, except that diff output is colored.

## Keys

| Key | Home | Chat |
| --- | --- | --- |
| Enter | Open task / confirm | Send; while a turn runs, steer it |
| Tab | | Queue the message (while a turn runs); switch focus to/from an approval |
| Esc | | Cancel a running command; else stop the turn; else (idle, empty input) go home |
| y / n / c | | Answer the approval when it has focus |
| PgUp / PgDn, wheel | | Scroll the transcript |
| n / r | New task / register this repository | |
| / | Command line | Command line |
| Ctrl+P | Command palette | Command palette |
| q, Ctrl+C | Quit | Ctrl+C quits |

Text selection uses the terminal's own selection (Shift+drag in most
terminals while the wheel is enabled).

## Architecture

```
cmd/suki ─► cli.NewCommand ─► tui.Run(ctx, Options{Version, Cwd, Exec})
                                │            Exec runs a CLI command line with
                                │            given output; injected by cli, so
                                │            tui never imports cli
 internal/tui
 ├─ app.go        root model: screen stack, window size, global keys,
 │                attention polling, quitting
 ├─ home.go       task and repository menu, new task, register repository
 ├─ chat.go       transcript viewport, input, approval focus, queue line
 ├─ command.go    "/" parsing, completion from the command tree, task-id
 │                filling, running commands in the background
 ├─ supervisor.go supervisor calls and streams as tea.Cmd / tea.Msg
 └─ style.go      the few colors, light/dark aware, no backgrounds
                                │
 internal/transcript            │  events → lines; shared with `suki chat`
 ├─ Format(store.Event) []Line  │  Line{Text, Kind}: kind picks the color
 └─ Clean(string)               │  moved from cli: terminal-control removal
                                ▼
 ipc client ── one socket ──► supervisor
```

- A screen is `Update(tea.Msg) (screen, tea.Cmd)` and `View(width, height)
  string`. Home and chat are the first two; later views (diff viewer, files,
  checks, dashboard) are new screens pushed on the same stack.
- The model never blocks: every supervisor call is a `tea.Cmd`. A follow runs
  in a goroutine that sends events on a channel; a command reads one at a time
  and re-arms itself. A lagged follow resumes from its last sequence.
- `suki chat` and the TUI format events with the same `transcript.Format`.
  The CLI prints lines plainly; the TUI colors them by kind.
- Command output: `Exec` builds a fresh command tree per run, with standard
  input empty and output going to a writer that sends each line to the
  program. The diff command colors its output when the writer asks for color.

## Supervisor changes

| Change | Why |
| --- | --- |
| `project.find {path}` | Resolve a directory to its registered repository with the same root resolution as `project.add` |
| `TaskView.turn` (`running` or empty) and `queued` count | Home shows what each task is doing |
| `session.follow {all: true}` | The chat screen loads the whole session, not only the latest turn |
| `turn.steer {task, text}` | Adds input to the running turn (`turn/steer` with the expected turn id); `conflict` if no turn is running |
| `turn.start {queue: true}` | If a turn is running, store the message instead of failing |
| `queue.list`, `queue.clear {task}` | Inspect and drop queued messages |
| `attention.list`, `attention.seen {task}` | Each task's provider, latest turn outcome and when it ended, the latest ended turn the user has seen (table `task_views`), and its checks' latest results; polled with the task list for the home attention queue and dashboard rows |

**Queue rules.** Queued messages are stored (table `queued_messages`, so they
survive a supervisor restart) and shown in the transcript as `⧗ queued: …`.
When a turn ends `completed`, the oldest queued message starts the next turn.
After `interrupted`, `failed` or `lost` the queue stays, paused, so a stopped
or broken agent is not handed more work; sending a message, or `/queue send`,
resumes it, and `/queue clear` drops it. Nothing queued runs at supervisor
startup (as with turns, nothing is replayed automatically). A queued message
waits if the task is held (being finished or its worktree removed).

**Steering.** `turn.steer` sends the text to Codex with the running turn's id,
stores a `steer` event (`› ` with a mark) and returns. If the turn ended in
the meantime, the TUI sends the text as a new turn instead.

CLI additions so the TUI and CLI stay equal: `suki chat <task> "…" --queue`,
`suki steer <task> "…"`, `suki queue <task> [--clear | --send]`.

## Flows

**Opening Suki in a repository**

```
suki ─► project.find(cwd) ─► task.list + approval.list ─► home, cursor on the
        repository's latest task ─Enter─► chat: session.follow{all} renders
        history, then follows live if a turn is running
```

**Sending, steering, queuing**

```
idle     Enter "text" ─► turn.start ─► follow
running  Enter "text" ─► turn.steer ─► steer event in transcript
running  Tab   "text" ─► turn.start{queue} ─► queued event; starts after a
                        completed turn
```

**Approval**: an `approval` event shows the approval line and moves focus to
it; `y`/`n`/`c` call `approval.decide`; `approval.decided` (from here or
another terminal) hides it. Tab moves focus back to the input without
answering.

**Running a command**: `/diff` ─► completion fills the task id ─► `Exec(["diff",
"1"], lineWriter)` in a goroutine ─► each line arrives as a message and is
appended to the transcript as a command block ─► done.

## States (chat)

```
idle ──Enter──► running ──turn.completed──► idle (then the next queued message)
                 │  ▲ Enter: steer, Tab: queue
                 ├─ approval ─y/n/c──┘
                 └─ Esc ─► stopping ─turn.completed (interrupted)─► idle, queue paused
```

## What changes elsewhere

- `suki` opens this app instead of the foundation screen; `suki ui` is
  removed. The foundation information is in `suki status` and `suki doctor`;
  the roadmap browser is replaced by `/roadmap [--query]`.
- `design.md` describes this interface.
- README: the TUI and the new queue and steer commands.

## Testing

- `internal/transcript`: event → lines and kinds, sanitizing; `suki chat`
  output unchanged (its existing tests pass untouched).
- Supervisor: queue persistence and draining only after `completed`, pause
  after `interrupted`, steer forwarding with the expected turn id, steer with
  no running turn, `project.find`, `follow{all}`. The fake Codex gains
  `turn/steer`.
- `internal/tui`: a supervisor with the fake Codex, and a harness that feeds
  key presses and command results to the model as Bubble Tea would; tests
  assert on the view with escape sequences stripped: registering a
  repository and creating a task from home, a turn with an approval answered
  with `y`, Enter steering, Tab queuing, Esc stopping and returning home, and
  `/` commands with the task filled in. `/` commands run through a fake Exec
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
  after quitting; reopening Suki shows it, and `suki chat <task>` prints it.
- One chat screen follows at a time; other tasks are summarized on home and in
  the attention count.
- Very old consoles without virtual terminal support are unsupported.
