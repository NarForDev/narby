# Automation

Every `narby` command can be scripted. This page is the contract scripts can
rely on; the tests named here enforce it.

## JSON output

Add `--json` to any command to get structured data on stdout instead of text.
Diagnostics and errors go to stderr, never into the JSON.

```sh
narby task list --json
narby task show 3 --json | jq -r .workspace.path
narby check results 3 --json
```

A command that returns one result writes one JSON document. Commands that
report a sequence of results write **NDJSON**: one compact JSON value per line,
written as each result arrives.

| Command | NDJSON values |
| --- | --- |
| `narby chat <task> [message] --json` | one event per line (`seq`, `task_id`, `turn_id`, `type`, `at`, `data`); live reasoning and command output (`reasoning.delta`, `output.delta`) only with `--partial`; with `--detach`, a single turn-start document instead, and with `--queue` too when a turn is running (otherwise the new turn streams as usual) |
| `narby check run <task> --json` | one check run per line, as each check finishes |
| `narby codex login --json` | the started sign-in, then the final status |
| `narby review agent <task> --json` | one value per line (`type`, with `snapshot`, `text` or `review`): the diff snapshot under review, progress lines, then the finished review |

Stored events have a positive `seq`, increasing within a task's chat; a
client resumes after the last one it saw. Live `delta` message events (text
streaming before its final `message` event) are not stored and have `seq` 0,
as do `reasoning.delta` and `output.delta`. `--partial` cannot be combined
with `--detach` or `--queue` (exit code 2).

`narby codex login --with-api-key --json` has no sign-in to wait for, so it
writes a single status document instead of these two values.

In `narby usage --json`, token counts are sums over the turns that reported
them. `session_cost_usd` is different: it is the latest estimate Claude Code
reported for the whole conversation, so it is never summed. When a failed resume
makes Claude Code start a new conversation, the estimate covers only the new one,
and the replaced conversation's spend is no longer counted.

`narby export --format json|ndjson` writes a transcript and has no `--json`;
`narby preset export` always writes JSON. `narby version`, `narby supervisor run`
and `narby supervisor stop` are the other commands without it, as are bare
`narby` (the TUI, or help), `help` and `completion`.

Field names are `snake_case` and stable: a field may be added, but one that
exists is not renamed or removed without a deliberate, noted change.
Timestamps are RFC 3339. An optional value that is not set may be omitted or
`null`; treat both as absent.

Enforced by `TestEveryCommandOffersJSON`, `TestStreamingCommandsWriteNDJSON`
and `TestJSONFieldNamesAreStable`, which checks every result type's fields
against `internal/cli/testdata/json-fields.txt`.

## Exit codes

| Code | Meaning | Examples |
| --- | --- | --- |
| 0 | Success | |
| 1 | Error not covered below | a failed turn, failed checks, git or Codex errors, an unreachable supervisor; something the provider cannot do (`unsupported`, such as `steer` on Claude Code or Ollama); a provider that cannot be reached or cannot list its models (`unavailable`) |
| 2 | Usage: the command was invoked wrongly | unknown command or flag, wrong number of arguments, a missing required flag or conflicting flags, an id that is not a number, an invalid `--since` or `--priority`, an empty message |
| 3 | Conflict: valid, but the current state does not allow it | starting a task that is already active, removing a worktree with uncommitted changes, a busy supervisor, scripts or copied files not yet trusted (`untrusted`), worktree git hooks that differ from the repository's (`hooks_changed`) |
| 4 | Not found | no such repository, task, check, snippet, approval or personality profile |

The message on stderr says what went wrong; the code says what kind of failure
it was. The supervisor's error code (in parentheses above) is not printed; it
decides the exit code. Further codes may be added for new kinds of failure;
existing codes keep their meaning.

Enforced by `TestExitCodeClassifiesErrors` and `TestCommandsExitWithDocumentedCodes`.

```sh
narby task start 3
case $? in
  0) echo started ;;
  3) echo "already running" ;;
  4) echo "no task 3" ;;
  *) exit 1 ;;
esac
```
