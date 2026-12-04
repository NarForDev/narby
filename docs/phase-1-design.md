# Phase 1: core runtime

Implements the local supervisor, its transport and storage, and process-tree
control. Covers the foundations for feature 69 (diagnostics) and 73 (CLI/JSON);
both stay `planned` in the catalog until their full acceptance checks pass.

## Decisions

| Question | Decision |
| --- | --- |
| Supervisor lifetime | Auto-started by clients; exits after 10 minutes with no clients |
| Transport | Unix-domain socket (Go stdlib; Windows 10 1803+), newline-delimited JSON |
| Storage | SQLite via `modernc.org/sqlite` (no CGO), WAL, `PRAGMA user_version` migrations |
| Process control | Windows Job Object with `KILL_ON_JOB_CLOSE`; process groups on Unix |
| State directory | `NARBY_STATE_DIR`, else `%LOCALAPPDATA%\narby` or `$XDG_STATE_HOME/narby` |

## Failure model

The supervisor is the single owner of state by design. Instead of replicating
it, the design ensures its failure corrupts nothing, orphans nothing, and
recovers without user action. The design is crash-only: no clean shutdown is
required for correctness.

| Failure | Handling |
| --- | --- |
| Supervisor crashes | OS releases the instance lock; Job Objects kill owned trees; next client starts a new supervisor, which records the crash |
| Supervisor hangs | Client calls time out; `narby supervisor stop --force` kills the lock holder's PID |
| Two supervisors start | The instance lock admits one; the other exits with `ErrAlreadyRunning` |
| Stale socket file | Removed only by the lock holder |
| Handler panics | Recovered per request and returned as an `internal` error |
| Oversized or invalid frame | That connection closes; others continue (1 MiB limit) |
| Protocol mismatch | Handshake rejects with an explanation; no launch attempt |
| Newer database schema | Refuses to open; pending migrations back up to `narby.db.bak` first |

## Packages

| Package | Owns |
| --- | --- |
| `internal/proc` | Starting a command as an owned tree; killing it; no descendant outlives `Wait` |
| `internal/store` | Database open, integrity check, migrations, supervisor run records |
| `internal/ipc` | Framing, hello handshake, server, client |
| `internal/supervisor` | Instance lock, lifecycle, idle exit, status, connect/launch/stop |
| `internal/cli` | `status`, `supervisor run`, `supervisor stop [--force]` |

When Phase 1 shipped, `internal/proc` was not yet used by the supervisor. It
now runs every agent process, check, script and git command the supervisor
starts, behind the approval boundary Phase 3 introduced.

## Flows

1. `narby status`: dial the socket; if unreachable, launch a detached
   `narby supervisor run` (output to `supervisor.log`) and retry for 5 seconds;
   handshake; call `status`.
2. Supervisor start: lock, write PID, remove stale socket, open and migrate the
   database, mark unfinished runs crashed, record this run, listen.
3. Supervisor stop (request, Ctrl+C, or idle): stop accepting, finish in-flight
   requests (5 seconds), record a clean end, remove the socket, release the lock.

## Known limits

- On Unix, owned processes are not killed if the supervisor crashes; Unix support
  is not claimed. Windows is the tested platform.
- A descendant created between process creation and Job Object assignment would
  escape the job; the window is microseconds before the child runs.
- The socket's access control comes from its directory. Narby refuses a state
  directory that anyone but the user (and SYSTEM and Administrators on
  Windows) owns or can write to, makes one it creates private, and clients
  check it before connecting. Read-only grants are allowed.
- `stop --force` trusts the PID recorded by the lock holder.
