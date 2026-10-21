# Terminal interface design

`suki` in a terminal opens a full-screen interface; see
[docs/tui-design.md](docs/tui-design.md) for its architecture. It shows only
real state from the supervisor: no fake accounts, simulated tasks, or invented
usage.

## Navigation

- `suki` opens the TUI only when input and output are terminals; otherwise help.
- It opens straight into a chat, headed by its title and state (`Fix login
  · running`; `New chat in demo` when empty). Once there are two or more
  tabs, a row of tabs above it holds one tab per task: the tabs opened during this run, plus every task that is running a
  turn or needs the user, which appear on their own. Started in a registered
  repository, its most recent task that is not done or in the backlog is the
  focused tab; with none, one empty tab.
- A tab reads: status mark, task id, short title. Marks reuse the attention
  colors: `●` running, `?` approval waiting (yellow), `✗` failed or lost turn
  or failing check (red), `!` GitHub change (yellow), `✓` turn completed since
  last viewed (green), nothing when idle. The focused tab is bold and in
  brackets; tabs that do not fit collapse into `‹ 2 more` / `3 more ›`. A
  trailing `+` stands for Ctrl+T.
- Alt+1..Alt+9 jump to a tab; Ctrl+Tab / Ctrl+Shift+Tab, Alt+→ / Alt+← and
  Ctrl+PgDn / Ctrl+PgUp move to the next or previous one (many terminals do
  not send Ctrl+Tab). Ctrl+T opens an empty tab. Ctrl+W closes a tab: it
  never stops the agent, and the task's tab comes back only when it newly
  needs the user (a new attention entry, or a new turn starting). Tabs live
  for this run only.
- Every tab follows its task's session, so a background tab's transcript is
  current and its mark live. The focused tab's finished turn counts as seen.
- An empty tab says how to start: type a message. In a git repository the
  first such message of a run asks `Start a task in demo with this message?`;
  Enter or `y` registers the repository if needed, creates a task titled
  from the message, starts it (creating its worktree) and sends the message;
  `n` or Esc puts the message back to edit. Later first messages in the run
  start a task without asking. `/new "title"` still creates one with flags,
  and Ctrl+O opens one. Outside a git repository the hint says so.
- Chat: Enter sends a message, or adds it to a running turn; Tab queues it for
  after the turn; `y`/`n`/`c` answer an approval; Esc closes the command
  popup, else cancels a running command, else stops the turn, else does
  nothing; PgUp/PgDn or the wheel scroll. The line under the input shows the
  provider, model and effort the next turn uses, the branch, `plan mode`
  while the task is planning, and `chat 2 of 3` when a task has several
  chats; on the right, key hints. `/model` lists the provider's models,
  `/model <id> [effort]` and `/effort <level>` choose them. `/switch
  <provider>` continues the chat with another agent: it forks the chat to
  that provider, which gets the conversation replayed as text (not the
  first agent's hidden reasoning or tool output) and its own default
  settings; before there is a conversation it is a new chat. The tab keeps
  the transcript shown, with a `⇄ switched to claude` note; earlier replies
  keep their provider's color, and the first chat is left as it was.
- Typing `/` at the start of the input opens a popup above it listing every
  command with its description, under group names: Chat (`/new`, `/model`,
  `/effort`, `/plan`, `/fork`, …), Review & ship (`/diff`, `/review`, `/pr`,
  …), Setup (`/repo`, `/task`, `/preset`, …), and More for any other. A
  command with subcommands, such as `/pr`, is listed before them with their
  names. Typing after `/` fuzzy-filters them, best match first.
  Up/Down move; Tab completes the highlighted command into the input; Enter
  completes it too, or runs the input when it already is exactly the
  highlighted command; Esc closes the popup and keeps the input.
- `/` runs any CLI command (`/task list`, `/diff`, `/check run`); in a tab,
  commands that take a task id use its task when none is given. `/new`,
  `/sessions` (or `/home`), `/chat <id>`, `/attention` and `/quit` are the
  TUI's own. `/chat list`, `/chat new`, `/chat select <chat>` and `/chat fork`
  (or `/fork`) manage the tab's chats; after a switch the tab reopens on the
  current chat.
- Ctrl+O (or `/sessions`) opens the sessions overlay over the tabs: "Needs
  you", the attention queue, most urgent first (`?` approvals, `✗` failed or
  lost turns and failing checks, `!` GitHub changes, `✓` finished turns), then
  tasks that are not done (newest first) with their state, provider, branch,
  last activity and checks (`✓ 3/3 checks`, red `✗ 1/3 checks`), then the
  repository. Enter opens or focuses the task's tab (asking before starting a
  backlog task); `n` creates and starts a task; `r` registers an unregistered
  repository; Esc or Ctrl+O closes it; `q` quits. Opening a task clears its
  turn and GitHub entries; a failing check stays until a run passes.
  `/attention` lists the same entries.
- Ctrl+P opens the command palette on any screen: a fuzzy-searched list of
  actions (sessions, attention, quit, open a task) and every CLI command with
  its description. Enter runs an action; a command fills the screen's input,
  for its arguments. Every entry is also a `/` command. The focused screen
  owns its keys: in the palette, Ctrl+P and Esc close it.
- Ctrl+C always exits. A small-terminal message replaces an unusable layout.
- No background colors: the terminal's theme shows through, including its
  transparency or blur where the terminal has them. Color marks meaning only
  (success, failure, attention, diff lines, and which agent replied: Claude
  magenta, Codex cyan, Ollama blue, also on the provider's name in the
  status line). The input, slash popup,
  sessions overlay and palette sit in faint rounded frames, drawn in
  foreground only; the transcript is unframed so selected text copies
  cleanly. Structured output
  contains no terminal styling.

## Rules

Read-only and mutating actions are distinguishable: creating a worktree or
registering a repository needs its own key press or an explicit command
(`/new`, `/repo add`), or, for an empty tab's first message, a confirmation
asked once per run. Agent text, command output and diffs are sanitized of
terminal control sequences. The transcript keeps its scroll position unless
it is at the bottom. Supervisor calls never block rendering.

## Review screen

`/review` (or "Review changes" in the palette) in a task's tab opens its
changes full screen: the changed files with their review mark (`✓`
reviewed, green; `~` changed since review, yellow; `•` unreviewed) and line
counts, and the selected file's unified patch with old and new line
numbers, additions green and removals red. On terminals 100 columns or wider
the list sits beside the patch; narrower, above it. ↑↓ move among files,
Tab moves into the patch, where ↑↓ move by line and `n`/`p` by hunk; `]`/`[`
change file from either. `m` marks the file reviewed; `c` comments on the
selected line (an added or unchanged line in the worktree, a removed line
in the commit the diff is from) for the agent; `s` sends the unsent
comments after a `[y/N]`, starting a turn or waiting for the running one.
`w` switches between the changes since the task started and the uncommitted
ones; `r` reloads, and the screen reloads itself when the task's turn ends.
Esc closes it. `/review <subcommand>` still runs the CLI's review commands,
and `/diff` still prints a diff into the transcript. Binary files are named
but not shown, and a patch cut at git's output limit says so.

## Future views

Files, checks, logs, settings and a multi-task dashboard are
proposed screens on the same stack, added with working backend behavior. The
attention queue distinguishes approvals, failures and review-ready work;
agent questions to the user join it once the supervisor records them. Editor and media handoffs must show which
workspace/file they open, and none is required for core task operation.
