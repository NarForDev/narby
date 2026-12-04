# Phase 3: Codex end to end

Implements the foundations of features 2 (own account, Codex only), 24
(streaming chat), 25 (tool activity), 26 (approve/deny), 27 (stop/resume),
51 (diff viewer) and 48 (tests/builds/lint), CLI only. This is the first
milestone: a task's agent runs in its worktree, streams its work, asks before
acting outside the sandbox, and survives disconnects and crashes. Features 24,
26, 27, 48 and 51 have since been marked `implemented`, with Claude Code and
Ollama covered too; 2 (own accounts) and 25 (tool activity views) stay
`planned`.

## Decisions

| Question | Decision |
| --- | --- |
| Interface | Streaming CLI commands; no TUI chat view yet |
| Protocol | `codex app-server` over stdio: JSON-RPC, one message per line, no `jsonrpc` field |
| Processes | One app-server per turn, inside the supervisor's Job Object; the next turn resumes the thread |
| Authentication | Owned by Codex (`account/read`, `account/login/start`); Narby never sees a token |
| Safety default | `approvalPolicy: on-request`, sandbox `workspace-write` rooted at the worktree, network off |
| Refused | `danger-full-access` and approval policy `never` |
| Chats | One session per task (superseded: feature 11 allows several chats per task; see [architecture](architecture.md#sessions-and-chats)) |
| Turns | At most one running turn per workspace |
| Checks | Named argv commands stored per repository in Narby's database, run without a shell |
| Diff source | Git, against the task's base commit, including untracked files |

Checks live in the database rather than a committed file because a file format
is a contract with every repository that adopts it. Shared repository
configuration (feature 49) has since defined `.narby/config.json`, but it does
not import checks: they are still added with `narby check add`.

The protocol facts here were taken from `codex app-server generate-json-schema`
of codex-cli 0.159.2. The app server is marked experimental; see
[Compatibility](#compatibility).

## Commands

```
narby codex status | login [--device-code] | logout
narby chat <task-id> [message] [--detach]
narby stop <task-id>
narby approvals
narby approve <approval-id>
narby deny <approval-id> [--cancel-turn]
narby diff <task-id> [--stat]
narby check add <repo-id> <name> -- <argv...> | list <repo-id> | remove <check-id>
narby check run <task-id> [name...] | results <task-id>
```

Every command accepts `--json`; `chat --json` streams NDJSON events. `chat`
without a message attaches to the session: it prints saved events, then follows
live ones. In a terminal it prompts `[y]es/[n]o/[c]ancel turn` for approvals;
otherwise approvals wait for `narby approve` or `narby deny`.

## Ownership

| Package | Owns |
| --- | --- |
| `internal/codex` | JSON-RPC over pipes: one reader, serialized writes, pending calls, 16 MiB line limit, typed messages for the methods Narby uses |
| `internal/agent` | Session coordinators, turn and approval state, live event fan-out |
| `internal/checks` | Running a check in a worktree with time and output limits |
| `internal/git` | Adds diff against a base and worktree fingerprints |
| `internal/store` | Sessions, turns, events, approvals, checks, check runs (migration 3) |
| `internal/supervisor` | Request validation, task rules, busy tracking, wiring |
| `internal/ipc` | Adds event streaming on a connection (additive, so protocol 1 still) |
| `internal/cli` | Commands, streaming output, approval prompts |

Each session has one lock guarding its state. A change is stored, then
published to followers, under that lock, so stored sequence and delivery order
agree. The lock is never held while waiting on Codex, whose replies arrive on
the same goroutine that delivers its notifications.

## Records

| Table | Fields |
| --- | --- |
| `sessions` | task (unique when written; a later migration dropped that, so a task has several chats), provider, Codex thread id |
| `turns` | session, Codex turn id, prompt, state, error, start and end times |
| `events` | sequence, session, turn, type, JSON payload (at most 64 KiB) |
| `approvals` | turn, kind (command or file change), JSON-RPC request id, command, cwd, reason, state |
| `checks` | repository, name, argv, timeout |
| `check_runs` | task, check, exit code, duration, last 64 KiB of output, fingerprint |

Completed items (messages, commands with output, file changes, reasoning
summaries) and outcomes are stored. Text and output deltas are only kept in a
bounded in-memory buffer for live clients.

## States

A session is running while one of its turns is; this is not stored. Each
turn starts its own app-server and stops it when the turn ends; the next turn
resumes the thread, or starts a new one if Codex cannot find it. Turn: `running -> completed | interrupted | failed`, or `lost` when the
supervisor stopped during it. Approval: `pending -> accepted | declined |
cancelled`, or `expired` when its turn ends or its app-server exits first.

## Signing in

`codex login` starts a short-lived app-server, sends `initialize` and
`initialized`, and reads `account/read`. If no account is signed in, it calls
`account/login/start` with type `chatgpt` (prints and opens `authUrl`) or
`chatgptDeviceCode` (prints `verificationUrl` and `userCode`), then waits up to
ten minutes for `account/login/completed`. Codex stores the credentials. `narby
doctor` continues to report only whether `codex` is installed.

## A turn

1. Validate: the task is active, its workspace is ready, and no turn is running.
2. Start the session's app-server if needed and `initialize`.
3. `thread/start` with the worktree as `cwd` (first chat) or `thread/resume`.
4. `turn/start` with the text and a `workspaceWrite` sandbox policy without
   network access. Record the turn as running and count it as busy.
5. Store completed items as events; publish deltas live.
6. On `turn/completed`, record its status and error.

If Codex's Windows sandbox is not ready (`windowsSandbox/readiness`), the turn
runs `read-only` with approval policy `untrusted`, and the chat says so.

## Approvals

Codex asks with a request: `item/commandExecution/requestApproval` or
`item/fileChange/requestApproval`. The coordinator stores it as pending,
publishes it, and answers the request with the user's decision: `accept`,
`decline` (the agent continues) or `cancel` (the turn ends). A decision is
applied only if the approval is still pending in the same app-server process.
`serverRequest/resolved` and the end of the turn expire anything left.

Every other request from Codex (user input, permission profiles, MCP
elicitation, dynamic tools, token refresh, attestation) is answered with an
error at once, so no turn waits on a request Narby does not handle.

## Stopping

`stop` sends `turn/interrupt` and waits up to ten seconds for the turn to
complete as interrupted. Otherwise it kills the app-server process tree and
marks the turn interrupted with the reason. A stop that arrives while Codex is
still starting waits, within the same ten seconds, for Codex to accept the
turn. The next message resumes the thread.

## Recovery

If the supervisor dies, closing its Job Object kills every app-server and the
commands they started. At startup, reconciliation marks running turns `lost`,
pending approvals `expired`, and sessions idle. Narby never replays a turn: its
commands may already have had effects. The next message resumes the Codex
thread, which Codex reloads from its own session files.

## Streaming

A client subscribes with the last sequence it has seen. The supervisor sends
stored events after it, then live ones. Each subscriber has a bounded queue;
a subscriber that falls behind is disconnected as lagged and resubscribes from
its last sequence. The coordinator never waits on a client. Closing the client
does not stop the turn.

## Diff and checks

`diff` runs `git diff <base commit>` in the worktree and shows untracked,
non-ignored files as new files, by marking them intent-to-add in a temporary
copy of the index; the worktree's own index is never changed. Git attributes
are read from the base commit, so a `.gitattributes` the agent writes cannot
hide a file's content or name a filter to run; external diff tools, textconv
and fsmonitor are disabled. This needs git 2.40. A patch over 4 MiB is cut
and says so; `--stat` lists every file.

`check run` starts each check's argv in the worktree, without a shell, inside
a process tree with a timeout (default 10 minutes, at most 2 hours). It stores
the exit code, duration, the last 64 KiB of output, and a fingerprint of the
worktree taken before the check starts: `HEAD` and a SHA-256 of `git diff
--binary HEAD` with untracked files included, computed as `diff` is. A result
is stale when the fingerprint changes; ignored files do not count. The task is
held while checks run, so no agent turn starts and the worktree is not removed.
Running a check is the user's command, as in Phase 2; the agent's commands
always go through Codex's sandbox and approvals.

## Compatibility

Narby requires a minimum Codex version and checks it at `initialize`. The
methods and fields it uses are checked against a committed copy of the
generated schema; updating Codex means regenerating it and reviewing the
difference. Unknown notifications and item types are stored as raw events.
A line over 16 MiB or malformed JSON ends that session only.

## Tests

Tests use a fake app-server (the test binary re-executed) that plays scripts:
streaming items, approval round trips, interrupts, crashes mid-turn, oversized
lines and unhandled requests. A live test against the installed Codex runs
only with `NARBY_LIVE_CODEX=1` and never in CI.

## Acceptance

1. `codex status` reports the account from `account/read`, separately from installation.
2. A chat streams text and tool activity; an approval shows the command, cwd and
   reason; `y` runs it and `n` declines it while the agent continues.
3. Closing the client mid-turn and running `chat` again shows history and the live turn.
4. `stop` ends a turn within ten seconds.
5. After the supervisor is killed, no `codex` process remains (Windows), and the
   next message resumes the thread with its context.
6. `diff` matches git, including untracked files.
7. A check result becomes stale after the worktree changes.

## Delivery

Pull requests into `dev`: (a) Codex client, fake server, `codex` commands
(done); (b+c) sessions, events, streaming, `chat` and approvals, together
because a chat without approvals cannot answer Codex's requests (done); (d)
stop and interrupt (done); (e) diff (done); (f) checks (done). Startup recovery (running turns
become `lost`, pending approvals `expired`) shipped with (b+c).

## Known limits

- The user's `~/.codex/config.toml` applies, including its MCP servers, which
  are outside Narby's permission boundary until feature 22.
- Transcripts and command output are stored locally and may contain secrets
  that commands printed.
- On Unix, app-servers are not killed if the supervisor crashes (Phase 1 limit).
- The app-server protocol is experimental and may change between Codex releases.
- If `narby check run` is interrupted, the check already running finishes (or
  times out); the ones after it are skipped.
