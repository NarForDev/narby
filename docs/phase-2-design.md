# Phase 2: repositories and tasks

Implements the foundations of features 8 (repository import), 9 (isolated task
workspaces), 10 (worktrees and branches), 13 (local backlog), 19 (persistent
goals) and 64 (task status), CLI only. Features 9, 10 and 13 have since been
marked `implemented` (priorities, labels and dependencies came with `narby
task edit`, provider preferences with `--provider` and `--preset`). Features
8 (no clone command), 19 (no constraints or next steps, and criteria cannot be
marked met) and 64 (`task list --json` lacks provider, activity and check
status) stay `planned`.

## Decisions

| Question | Decision |
| --- | --- |
| Git access | The installed `git`, run without a shell; no Go git library |
| Worktree location | `<state dir>\wt\<repo id>\<task id>` (`%LOCALAPPDATA%\narby\wt` by default) |
| Repository hooks | Run, as plain git would. Narby adds no sandbox around them |
| Interface | CLI only; no TUI view |
| Upgrades | A client from another build replaces an idle supervisor automatically |
| Branches | `narby/<task id>-<slug>`; Narby never deletes a branch |
| Identifiers | Repository and task IDs are never reused (`AUTOINCREMENT`) |
| Paths | The worktree root is resolved to its real absolute path, as git records it |

## Commands

```
narby repo add <path> | list | remove <repo-id>
narby task new <repo-id> <title> [--objective ...] [--criterion ...]
narby task list | show <id> | start <id> [--base REF] | done <id>
narby task goal <id> [--objective ...] [--criterion ...] | note <id> <text>
narby workspace remove <task-id> [--discard-ignored]
```

Every command accepts `--json`.

## Ownership

| Package | Owns |
| --- | --- |
| `internal/git` | Running git: no shell, prompts disabled, time and output limits, process-tree kill |
| `internal/workspace` | Worktree create/remove with intent records, crash reconciliation, per-repository locks |
| `internal/store` | Projects, tasks, goals, criteria, progress notes, workspaces (migration 2, foreign keys) |
| `internal/supervisor` | Request validation, task state rules, busy tracking, version replacement |
| `internal/cli` | Commands and output |

## States

Task: `backlog -> active -> done`; removing a workspace returns an active task
to `backlog`. Workspace: `creating -> ready -> removing -> removed`, or
`creating -> failed`. Whether a repository or worktree directory still exists
is checked when read and reported as missing; it is never stored.

## Creating a workspace

1. Lock the repository (other repositories proceed in parallel).
2. If the task's branch exists and an earlier workspace of this task used it,
   resume it. If it exists otherwise, refuse. If not, resolve the base commit.
3. Refuse if the worktree path exists.
4. Record the intent (`creating`) in the database.
5. `git worktree add`, then verify git lists the path on that branch and commit.
6. Mark the workspace `ready` and the task `active` in one transaction.

If step 5 fails, Narby removes only the worktree directory it just created and
records `failed`; the branch is kept and resumed on the next start. If the
supervisor is stopping, it leaves the record for reconciliation instead.

## Removing a workspace

Refuse if the worktree has modified or untracked files (git also refuses).
Also refuse if it has gitignored files (such as `.env` or build output), which
`git worktree remove` would delete, unless `--discard-ignored` is given; the
error names up to five of them. Record `removing`, run `git worktree remove` (or prune if the directory was
deleted by hand), then mark it `removed` and return the task to the backlog.
The branch is always kept.

## Reconciliation at startup

| Record | On disk | Action |
| --- | --- | --- |
| `creating` | registered on the right branch and commit | Mark ready |
| `creating` | git answered and it is not | Undo, mark failed |
| `removing` | removable or already gone | Finish, mark removed |
| `removing` | still present and not removable | Return to ready |

Records whose repository is unavailable, or where git cannot answer or the
supervisor is stopping, are left for the next start. Reconciliation runs in the
background after the supervisor starts serving; it counts as an operation in
progress, and per-repository locks order it with new requests.

## Long operations

The supervisor counts operations in progress. Idle exit waits for zero; upgrade
replacement also waits until no other client is connected. `task done` is
refused while a workspace is being created or removed. Closing the client does not cancel an operation;
stopping the supervisor does, and reconciliation handles what is left.

## Known limits

- Repository hooks run during worktree creation with the user's privileges.
- Worktrees do not isolate ports, databases, or other shared resources.
- Removing a repository deletes its tasks and goals from Narby; files are untouched.
