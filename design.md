# Terminal interface design

`suki` in a terminal opens a full-screen interface; see
[docs/tui-design.md](docs/tui-design.md) for its architecture. It shows only
real state from the supervisor: no fake accounts, simulated tasks, or invented
usage.

## Navigation

- `suki` opens the TUI only when input and output are terminals; otherwise help.
- Home lists tasks that are not done (newest first) with their state: running,
  idle, backlog, approvals waiting, messages queued; then provider, branch,
  last activity and the checks' latest results (`✓ 3/3 checks`, red
  `✗ 1/3 checks` when one fails). Rows are cut to the terminal width. Started in a repository,
  the cursor starts on its newest task. `r` registers an unregistered
  repository; `n` creates and starts a task; Enter opens a chat, asking before
  starting a backlog task. `q` quits.
- Above the tasks, "Needs you" is the attention queue, most urgent first:
  `?` approvals waiting (yellow), `✗` failed or lost turns and failing checks
  (red), `!` pull request changes GitHub polling recorded (yellow), `✓` turns
  completed since the task was last opened (green). Enter
  jumps to the task; opening it clears its turn and GitHub entries, and a failing check
  stays until a run passes. `/attention` lists the same entries.
- Chat: Enter sends a message, or adds it to a running turn; Tab queues it for
  after the turn; `y`/`n`/`c` answer an approval; Esc cancels a running
  command, else stops the turn, else (idle, empty input) returns home;
  PgUp/PgDn or the wheel scroll. The header shows the task's provider and the
  model and effort its next turn uses; `/model` lists the provider's models,
  `/model <id> [effort]` and `/effort <level>` choose them.
- `/` runs any CLI command (`/task list`, `/diff`, `/check run`); in a chat,
  commands that take a task id use the open task when none is given.
  `/home`, `/chat <id>`, `/attention` and `/quit` navigate. `/chat list`,
  `/chat new`, `/chat select <chat>` and `/chat fork` manage the open task's
  chats; after a switch the chat view reopens on the current chat, and the
  header shows `chat 2 of 3` when a task has several.
- Ctrl+P opens the command palette on any screen: a fuzzy-searched list of
  actions (home, attention, quit, open a task) and every CLI command with its
  description. Enter runs an action; a command fills the screen's input, for
  its arguments. Every entry is also a `/` command. The focused screen owns
  its keys: in the palette, Ctrl+P and Esc close it.
- Ctrl+C always exits. A small-terminal message replaces an unusable layout.
- No background colors: the terminal's theme shows through. Color marks
  meaning only (success, failure, attention, diff lines). Structured output
  contains no terminal styling.

## Rules

Read-only and mutating actions are distinguishable: creating a worktree or
registering a repository needs its own key press. Agent text, command output
and diffs are sanitized of terminal control sequences. The transcript keeps
its scroll position unless it is at the bottom. Supervisor calls never block
rendering.

## Future views

Files, a diff viewer, checks, logs, settings and a multi-task dashboard are
proposed screens on the same stack, added with working backend behavior. The
attention queue distinguishes approvals, failures and review-ready work;
agent questions to the user join it once the supervisor records them. Editor and media handoffs must show which
workspace/file they open, and none is required for core task operation.
