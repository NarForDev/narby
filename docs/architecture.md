# Architecture

## Current implementation

The repository contains one Go module and executable. Cobra handles commands;
Bubble Tea, Bubbles, and Lip Gloss handle the TUI. The runtime checker resolves
executable paths without running commands. An embedded JSON catalog holds all
74 product features, each `planned` or `implemented`, and drives both roadmap
views. A per-user supervisor owns the SQLite database and serves clients over a
local socket. It registers repositories, stores tasks and goals, and creates and
removes task worktrees by running git. Each agent turn runs in the task's
worktree through one of three providers: `codex app-server` (also used for the
Codex sign-in), `claude -p` with your own Claude Code sign-in, or Narby's own
tool loop against a local Ollama server; events are stored and streamed to
clients, and approval requests wait for the user. It shows a task's diff against
its base commit and runs each repository's checks in task worktrees. Line
comments record the revision and text they refer to and are sent to the
agent as one message; agent reviews run the task's provider read-only on a
diff snapshot (base commit plus worktree fingerprint) and go stale when the
worktree changes. See the [Phase 1](phase-1-design.md),
[Phase 2](phase-2-design.md) and [Phase 3](phase-3-design.md) designs.

## Target design

One executable will have CLI, TUI, local-supervisor, and MCP-server modes. Clients
reach the supervisor through a versioned user-restricted local transport. The
supervisor owns durable state, agent sessions, approvals, workspace coordination,
commands, and routines. It connects directly to user-selected services; there is
no Narby-hosted inference proxy or hosted task database.

Windows is the first target. Unix implementations must be tested before claiming
support for the full application. CI runs the full test suite and builds on
Windows, Linux and macOS (the race detector and coverage on Linux).

## Boundaries

| Boundary | Ownership |
| --- | --- |
| CLI/TUI | Parse user intent; render results; never own background operations |
| Local IPC | Handshake, requests, subscriptions, bounds, cancellation |
| Supervisor | Task/session lifecycle, shared permissions and execution coordination |
| Provider adapters | Native protocols, external IDs, capabilities, interruption |
| Workspaces | Git worktrees, branches, scoped roots, state inspection |
| Execution | Commands, terminals, owned process trees, checks, resource locks |
| Persistence | SQLite records, migrations, bounded artifacts, consistent backups |
| Integrations | User's GitHub, MCP servers, optional local companions |

`internal/github` wraps the `gh` CLI: `Client.Find` (installed) and
`Client.AuthStatus` (signed in) are separate; `Client.Run`/`RunJSON` run one
command against an explicit `Repo` with bounded time and output. Tests use
`internal/github/ghtest`, a scripted fake `gh` put first on PATH. Branch
actions (commit, push, update) live in `internal/git/branch.go` and run in the
supervisor under the same per-task hold as checks, so never during a turn.
Pull request actions (`pr.create`, `pr.comments`, `pr.reply`, `pr.fix`) live
in `internal/supervisor/pr.go`; `Client.API` runs `gh api` (which takes no
`--repo`) for GraphQL feedback and thread replies, and `pr.fix` starts its turn
through the normal `turn.start` path.
Merging (`supervisor/merge.go`), stacks (`supervisor/stack.go`, restacking
through the same merge-based update) and todos are supervisor requests. GitHub
polling (`supervisor/watch.go`) runs one loop per watched repository under the
supervisor's operations context, so shutdown cancels it and waits for it;
what it has seen is stored per task (`github_seen`) so restarts do not repeat
events, and changes are recorded as `github_events` in the attention queue.

Introduce packages when there is implemented ownership, not by generating the
entire proposed package tree now.

## Domain records

Project, workspace, task, goal, conversation, native agent session, turn, tool run,
approval, check, review, checkpoint, preset, routine, and routine run are distinct.
A provider change starts a distinct session with explicit context handoff. Multiple
chats may share a workspace, but initially only one managed mutating turn may run
there at once. External editors/processes remain outside this coordination.

### Sessions and chats

A session row is one chat: a conversation with one provider and its own
thread, settings and turns. A task has any number of chats (the `sessions`
table no longer has `UNIQUE (task_id)`; the migration keeps every id, so an
existing session became its task's first chat; migrations now run with
foreign keys off, as SQLite requires to rebuild a referenced table, and are
checked with `foreign_key_check` before each commits). One chat per task is current
(`selected`, else the first); APIs and commands that name only a task, such as
`turn.start`, `session.follow`, `task.settings` and the queue, address it, and
`chat` parameters address another. `agent.Manager` keeps sessions by chat id
and enforces the single-writer rule: a task's chats share its worktree, so a
turn starts only while no chat of the task runs one, and stop, steer, notes
and approvals act on that one running turn. Read-only turns that could run
alongside are not distinguished yet.

A fork is a new chat recording its parent chat and event. At the parent's
latest event, a provider implementing `agent.Forker` copies the thread itself
at the fork's first turn (`agent.ForkRun.BeginFork`): Codex `thread/fork`,
Claude Code `--resume --fork-session`, Ollama a copy of Narby's history file.
Otherwise the parent's user and agent messages up to the event are replayed
as text before the first prompt. The fork's label and first-turn notice say
which, and a native fork that fails ends the turn rather than starting over.

## Provider strategy

`internal/agent` owns sessions, turns, stored events, approvals and followers
for every provider. A provider (`agent.Provider`) only starts its agent for a
turn, begins, steers or interrupts it, answers approvals, and reports what
happens through `agent.Handler`. Codex (`internal/agent/codex.go`) and Claude
Code (`internal/agent/claude.go`, `internal/claude`) implement it; a task's
session records which one it uses. Claude Code's permission prompts arrive at a
per-turn loopback MCP server (`--permission-prompt-tool`) that requires a random
bearer token and turns them into ordinary Narby approvals. Ollama
(`internal/agent/ollama.go`, `internal/ollama`) has no agent of its own: the
provider runs the tool loop, confines its tools to the worktree, sends every
command through a Narby approval, and keeps each thread's bounded message
history in the state directory.

- Codex: documented app-server protocol; initialization, threads, turns, approvals,
  events, interruption and supported resume. Maintain versioned compatibility tests.
- Claude: supported structured CLI integration first. Investigate the documented
  MCP permission-prompt tool as a Go-native approval bridge. Validate restrictions
  and version requirements before adopting it. Subscription authorization is a
  separate release dependency. A direct API client is not the full Claude harness.
- Ollama: local HTTP inference plus Narby-owned context/tool loop, permissions,
  bounded outputs, loop limits, version-checked writes, and actual command results.
- API keys: supported native provider path where available; explicit separate
  harness path when needed. Preserve authentication identity and usage distinctions.

Capabilities are reported per runtime/model: resume, native fork, live steering,
planning, effort, personalities, image input, usage, MCP, and sandbox enforcement.
Unsupported settings are rejected or explained, never silently simulated.
Plan mode and personality profiles reach a provider as `agent.TurnOptions`
(`Manager.StartWith`); the supervisor resolves them from the task's plan and
personality setting, and a provider that cannot take them fails the turn.
The task brief (goal, progress notes and repository memory) and the memory
behind the `remember`/`recall` tools (`agent.Memory`) travel the same way, in
every turn's `startAgentTurn`. They only inform, so a provider without options
runs without them. Delegation lives in the supervisor (`delegate.go`): parts
come from the approved plan's text, not from a provider tool, so every
provider can lead or be delegated to. Child tasks are ordinary stacked tasks
started through the same `createTask`/`startTask`/`beginTurn` paths, and the
`turnEnded` callback drives their commits, the running limit and the report
to the lead.
Providers report the repository instruction files they use
(`agent.InstructionReporter`) by their own precedence rules.

## Concurrency and events

Each session coordinator owns turn transitions and pending approvals. Protocol
readers send bounded messages to it. Serialize protocol writes. Coordinate per
workspace, provider, local inference capacity, and shared external resources.

Events identify task/workspace/session/turn, sequence and type. Batch text deltas,
but persist approvals and final outcomes promptly. Clients reconnect using snapshots
and cursors; a gap requires refresh. This is not an event-sourced architecture.

## Data and recovery

Records live in SQLite through the CGO-free `modernc.org/sqlite` driver, with
explicit SQL and `PRAGMA user_version` migrations rather than an ORM; large
logs/media belong in bounded artifact storage. Credentials remain outside
transcripts/config exports.

On restart, reconcile records, owned processes, native sessions, and Git state.
Mark uncertainty interrupted, invalidate stale approvals, and offer supported
resume. Do not blindly replay commands: external side effects may already exist.
Routine deduplication is not a guarantee of exactly-once external mutations.

## Git, reviews and checks

Create task branches/worktrees with recoverable intent records and verification.
Never force existing branches or overwrite destinations silently. Coordinate shared
Git state separately from workspace state. Worktrees do not isolate ports/databases.

Reviews and checks identify the content/revision they validated. Later edits make
them stale. Checkpoint restoration is selected source-file recovery; it is not
restoration of external databases, installed dependencies, or running services.
Prototype temporary-index/private-reference snapshots before committing that design.

## Automation

Local schedules and GitHub polling require a running supervisor. Persist timezone,
missed-run behavior, allowed actions, concurrency and deduplication. Background
approval requests wait in the attention queue. Sleeping machines cannot execute jobs.
The local MCP server must use the same permission boundary as human-facing clients.

## Dependencies

Installed, beyond Cobra and the Charm TUI libraries (Bubble Tea, Bubbles, Lip
Gloss):

- [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite): SQLite without
  CGO, so release builds cross-compile as plain Go.
- `golang.org/x/sys`: Windows APIs the standard library lacks: Job Objects,
  the supervisor's file lock and detached launch, starting children without a
  console, process statistics for `doctor`, and the state directory's access
  control.
- `github.com/charmbracelet/x/term` (Narby does not use `golang.org/x/term`):
  terminal detection and reading an API key without echo, from the same family
  as the TUI libraries.
- `github.com/charmbracelet/x/ansi`: measuring, cutting and wrapping text that
  holds escape sequences and wide characters, as the TUI renders it.

The local transport is a Unix-domain socket from the standard library (Windows
10 1803+ supports them), so Windows named pipes (`go-winio`) are not needed.

## Sources and candidates

- [Codex app server](https://learn.chatgpt.com/docs/app-server)
- [Claude CLI](https://code.claude.com/docs/en/cli-reference)
- [Claude Agent SDK access guidance](https://code.claude.com/docs/en/agent-sdk/overview)
- [Ollama tools](https://docs.ollama.com/capabilities/tool-calling)
- [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk): a candidate for
  the MCP features, not installed or approved.

Provider documentation and authorization requirements can change.
