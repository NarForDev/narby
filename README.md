# Narby

**Native Agents, Run By You.** Run Claude Code, Codex and local Ollama agents
side by side from one terminal. Each task gets its own git worktree, every
agent turn gets the task's goal and your repository's memory, a lead task can
hand parts to other agents, and nothing leaves an agent's sandbox without your
approval.

![A Claude Code turn in Narby](docs/images/chat.png)

> **Public preview (v0.1).** Narby is free and runs locally, with no account and
> no telemetry. Bring your own Codex (ChatGPT plan or API key) or Claude Code
> (used as you have it configured, under your plan's terms; an API key works
> too), or run local models with Ollama. Delegation and repository memory are
> new: expect rough edges. `narby roadmap` lists what works and what's planned.

## Install

Download a binary for Windows, macOS or Linux from
[Releases](https://github.com/NarForDev/narby/releases) and check it against
`SHA256SUMS`, or build it with Go 1.26+:

    go install github.com/NarForDev/narby/cmd/narby@latest

You need `git` and at least one agent: Codex, Claude Code or Ollama. `gh` is
optional, for pull requests.

## Quickstart

    cd your-repo
    narby doctor       # which agents and tools are installed
    narby repo add .   # register the repository
    narby              # open the TUI and type a message to start a task

| | |
|---|---|
| ![Approvals](docs/images/approval.png) | ![Review](docs/images/review.png) |
| ![Sessions](docs/images/sessions.png) | ![Slash commands](docs/images/commands.png) |

## Run

Requires Go 1.26 or newer.

```sh
go run ./cmd/narby --help
go run ./cmd/narby doctor
go run ./cmd/narby doctor --json
go run ./cmd/narby roadmap --query ollama
go run ./cmd/narby roadmap --json
go run ./cmd/narby version
go run ./cmd/narby
```

`narby status [--json]` starts the per-user supervisor if needed and reports its
health. `narby supervisor stop [--force]` stops it; it also exits after 10 minutes
without clients. State lives in `%LOCALAPPDATA%\narby` (or `NARBY_STATE_DIR`).
Keep a custom `NARBY_STATE_DIR` short: the supervisor's socket path inside it
must fit in 108 bytes (103 on macOS and the BSDs). Narby refuses a state
directory that other users own or can write to (on Windows, anyone but your
user, SYSTEM and Administrators; read-only access is allowed), makes one it
creates or finds empty private when it would otherwise inherit such access,
and on Unix requires it to be yours and not group- or other-writable. `narby completion
<shell>` prints a shell completion script.
Use a built binary for these commands: `go run` binaries are temporary.

```sh
narby repo add .                       # register the repository you are in; also repo list, repo remove <id>
narby task new 1 "Fix login timeout" --objective "Login works on slow networks" --criterion "tests pass"
narby task start 1                     # new worktree on branch narby/1-fix-login-timeout
narby task list                        # every task, its state, and its workspace
narby task show 1                      # its goal, progress notes and workspace; task done 1 marks it done
narby task goal 1 --objective "..." --criterion "..."   # replace the goal; task note 1 "text" adds progress
narby task archive 1                   # hide it from lists (worktree and chat kept); list --archived, task restore 1
narby task edit 1 --priority high --label bug --depends-on 2   # also --description, --unlabel, --no-depends-on
narby task list --label bug --sort priority
narby workspace remove 1               # remove a clean worktree; the branch is kept
                                      # (add --discard-ignored to also delete .env, build output;
                                      # not needed for copied files identical to the repository's)
```

```sh
narby codex status                     # Codex version, signed-in account, ChatGPT usage limits
narby codex login                      # sign in with ChatGPT in your browser (--device-code elsewhere)
op read op://dev/openai/key | narby codex login --with-api-key   # or type it, unechoed, at a terminal
narby codex logout
```

Codex runs the sign-in and stores the credentials; Narby only sees the account
type, plan and email that Codex reports. With `--with-api-key`, Narby reads the
key from stdin (never a flag or an environment dump) and passes it to Codex's own
API-key sign-in through the local supervisor; Codex stores it, Narby keeps no
copy, and Codex does not check the key until a turn uses it. `codex status` then
says "signed in with an API key". For a ChatGPT sign-in it also shows the usage
limits Codex reports: percent used of each window and when it resets.

```sh
narby chat 1 "add a test for the login timeout"   # Codex works in task 1's worktree; output streams
narby chat 1                           # show the latest turn; follow it if still running
narby chat 1 "..." --detach            # send and return; --json streams one event per line
narby chat 1 "..." --json --partial    # also live reasoning and command output (not with --detach or --queue)
narby stop 1                           # interrupt the running turn (killed after 10 seconds)
narby steer 1 "also cover the error path"   # add to the running turn
narby chat 1 "then update the docs" --queue # start after the running turn completes
narby queue 1                          # queued messages; --clear drops them, --send starts the next
narby diff 1                           # what changed since the task started, new files included
narby diff 1 --stat                    # changed files and line counts
narby diff 1 --commit HEAD             # one commit's changes; or --range main..HEAD
narby diff 1 --worktree                # uncommitted changes only
narby review mark 1 fix.go             # record that you reviewed fix.go as it is now
narby review status 1                  # reviewed, changed since review, or unreviewed
narby comment add 1 --file fix.go --line 10-12 "handle the timeout"  # --rev base|<commit>; text - reads stdin
narby comment list 1                   # marks comments whose lines have changed as outdated; --pending: unsent only
narby comment remove 4                 # delete comment 4
narby comment send 1                   # every unsent comment, with file, lines and revision, in one message
narby review agent 1                   # the task's provider reviews the diff read-only, in its own conversation
narby review agents 1                  # past agent reviews, stale once the worktree changes; review findings <id>
narby approvals                        # requests waiting for an answer
narby approve 3                        # allow; or: narby deny 3 [--cancel-turn]
narby search "login timeout"           # every conversation, newest first; --task, --repo, --provider, --since 7d, --limit
narby export 1 -o fix.md              # the conversation as Markdown; --format json|ndjson, --no-tool-output
narby snippet add review "Review {{file}} for bugs"   # also: snippet list [query], show, rm
narby chat 1 --snippet review --set file=login.go     # text after the snippet is appended
narby chat 1 "why?" --attach login.go:10-40  # inline worktree files (paths from its root); --attach - for piped input
narby chat new 1                       # another conversation in task 1's worktree; --provider claude for another agent
narby chat list 1                      # the task's chats; * marks the current one, which `narby chat 1` uses
narby chat 1 "..." --chat 2            # send to (or show) chat 2 instead of the current one
narby chat select 1 2                  # make chat 2 current
narby chat fork 1                      # copy the current chat (--chat 2 for another) into a new, current chat
narby chat fork 1 --at 40              # as of event 40: its messages are replayed as text, not copied natively
narby chat fork 1 --provider claude    # continue with another agent; it gets the history as text
```

A task can have several chats sharing its worktree. Only one runs a turn at a
time, since any turn may change files: sending to another chat while one is
running is refused (queued messages start on the current chat). A fork
copies the conversation natively when it is taken at the chat's latest event:
Codex's `thread/fork`, Claude Code's `--resume <id> --fork-session`, and for
Ollama a copy of the history Narby keeps. Forking at an earlier event, or for
a provider without native forks, starts a new conversation whose first prompt
carries the earlier user and agent messages as text (not tool calls or command
output). `chat list` and the fork's first turn say which kind it is.

Codex may edit files inside the task's worktree; network access is off. It asks
before anything else, such as a command that needs the network. In a terminal,
`chat` asks inline; otherwise answer with `approve` or `deny`. Closing `chat` does
not stop the agent; `narby stop` does. The next message continues the same
conversation.

Tasks use Codex unless created with `--provider claude`
(`narby task new 1 "Fix login" --provider claude`); a chat keeps its agent, and
`narby chat new <task> --provider <name>` starts another chat with a different one.
Claude Code runs as `claude -p` with your own Claude Code sign-in, which Narby
never reads. It reads freely but asks through Narby's approvals before running
commands or changing files. Only your user settings load, not hooks or MCP
servers from the worktree. `steer` is not supported (use `--queue`), and
`stop` ends a Claude turn by killing it.

`claude -p` inherits the supervisor's environment, so if `ANTHROPIC_API_KEY` is
set there, Claude Code bills that key instead of your subscription. Narby keeps
no key of its own. `narby claude status` says whether `ANTHROPIC_API_KEY` (or a
credential Claude Code prefers over it, `ANTHROPIC_AUTH_TOKEN` or a cloud
provider) is set, never its value, and does not claim the key works. Restart the
supervisor (`narby supervisor stop`) after changing the environment.

```sh
narby usage                            # tokens per task and provider; --json
narby usage 1                          # one task
```

After each turn Narby stores the usage the provider reported as a `usage` event,
which `chat`, the TUI and exports show as one line (`150 tokens in (30 cached),
15 out`). Rows stay apart by how the provider said the turn was signed in: Codex's
account type and plan, or Claude Code's `apiKeySource` (`none` means no API key;
Narby does not guess which login). Input counts every input token, cached ones
included. Claude Code's cost is its own estimate for the whole conversation so
far, not a bill, and is shown as reported, never summed. A Claude Code usage
limit warning appears in the conversation as a notice.

`narby models` lists the models Codex offers (from its app-server's model list)
with the reasoning efforts each accepts, and the models installed in Ollama. `narby task set 1 --model M --effort E`
(or `--model`/`--effort` on `task new`) chooses them for the task's next turns;
a flag you leave out keeps its value and `--model ""` goes back to the
provider's default. Narby checks Codex settings against that list. A Codex
conversation keeps the model and effort it last used, so for an unset model
Narby sends the model Codex lists as its default, and for an unset effort that
model's default effort; a reset therefore takes effect on the next turn (if
Codex cannot list its models, unset settings are left to Codex). Claude Code cannot list models, so any name is
passed as `--model` (an alias such as `sonnet` or a full name) for Claude Code
to accept or refuse, and `--effort` takes its documented levels (low, medium,
high, xhigh, max). No provider offers native personalities today (Codex's setting
is deprecated), so a personality names one of your own profiles (see below). In the TUI, the line under a tab's input shows the
task's model; `/model` lists models, and `/model <id> [effort]` or
`/effort <level>` choose them.

With `--provider ollama`, Narby runs the conversation itself against your local
Ollama server (`OLLAMA_HOST`, or `http://127.0.0.1:11434`). Ollama has no
default model, so a turn fails until the task names an installed one:
`narby models --provider ollama` lists them and `narby task set <id> --model M`
chooses one. The model gets four tools confined to the task's worktree: read a file, list a directory, write a file (replacing one only with the hash
of the content it last read, and never through a hard link) and run a command
(without a shell, only after you approve it, with its real exit code and
output returned). Turns record the token counts Ollama reports. Each turn allows
at most 25 rounds of tool calls. Ollama keeps no conversations, so Narby keeps a
bounded history per task under its state directory's `ollama` folder. `steer`
is not supported (use `--queue`); `stop` ends the turn at once. Ollama
`:cloud` models are not local: your Ollama server forwards their prompts, file
contents and command output to ollama.com.

```sh
narby plan start 1                     # task 1's turns are read-only and propose a plan
narby chat 1 "how would you fix the login timeout?"
narby plan show 1                      # the plan the latest plan-mode turn proposed, and its id
narby plan approve 1 p3fa2c1d9e0b4     # approve that plan (by the id shown); the next turn is given it
narby chat 1 "go ahead"                # or: narby plan cancel 1
```

In plan mode, read-only access is enforced with each provider's own controls:
Codex runs in its read-only sandbox with the `untrusted` approval policy, and
Narby declines every request it makes; Claude Code runs with `--permission-mode plan`, and Narby
declines its requests to run commands and records the plan it offers with
`ExitPlanMode`; Ollama models get only `read_file` and `list_dir`. The proposed
plan is the latest completed plan-mode turn's plan, or else its last message.
`plan show` prints the plan's id; `plan approve` needs it and refuses if a newer
plan was proposed since. Approving ends plan mode, and the next message starts
with the plan.

Every turn is given the task brief in its instructions: the task's objective,
acceptance criteria and progress notes (`task goal`, `task note`), and the
repository's newest memory notes. So a new chat, a fork to another provider or a
supervisor restart does not lose them. The brief is at most 8 KiB of goal and
notes (the oldest progress notes are left out first) plus 4 KiB of memory.

```sh
narby memory add 1 "Reports use decimal, never float"   # a note for every agent in repository 1
narby memory list 1 [query]            # newest first, or those containing query
narby memory forget 1 4                # delete note 4
```

Ollama and Claude Code agents also keep and search notes themselves, with
`remember` and `recall` tools (Claude Code's through Narby's own MCP server,
allowed without a prompt); each call is shown in the turn. Codex agents read the
notes in their brief but have no tool to add them.

```sh
narby delegate on 7                    # task 7 is a lead: its plans may delegate
narby plan start 7
narby chat 7 "add CSV export with tests and docs; split the work"
narby plan show 7                      # the plan ends with a narby-delegate block
narby plan approve 7 p…                # creates and starts the delegated tasks
narby delegate list 7                  # their states and reports
```

A lead's plan-mode turns are told how to delegate: the plan ends with a
`narby-delegate` block, a JSON list of parts, each with a title, a provider
(codex, claude or ollama), an optional model and instructions. Approving the
plan checks the block (at most 6 parts) and creates a task for each part,
stacked on the lead so its branch starts from the lead's branch. Its first
message holds its part and the other parts' names. At most three delegated
tasks run at once, across leads; the rest wait. Each runs with its own
provider's sandbox and asks you for approvals as usual. When one's turn
completes, Narby commits everything in its worktree to its branch, through the
same checks as `narby commit`. When all of a plan's tasks have ended, Narby sends
the lead their reports (each agent's last message, cut to 4 KiB) as its next
message, queued if a turn is running, together with the approved plan. The
lead's agent then merges their branches and finishes the work. Until then, the
lead's turns are not given the plan. Delegated tasks cannot delegate further.
If the supervisor stops while they run, they are marked lost at its next start
and reported. A lead whose report turn cannot start (for example, it was
archived) is not retried; `delegate list` keeps the reports.

```sh
narby personality add terse "Answer in one or two sentences."   # or - to read standard input
narby personality list                 # also: personality show <name>, personality rm <name>
narby task set 1 --personality terse   # task 1's next turns get the profile
narby task instructions 1              # the repository instruction files task 1's agent loads
```

A personality is a named profile of instructions, delivered through the
provider's supported instruction channel: Codex's developer instructions,
Claude Code's appended system prompt (from a file, never a command argument), or
the Ollama model's system prompt. A task naming a profile that was removed fails
to start turns ("personality profile X not found", exit code 4) until its
personality is changed.

Repository instructions keep each provider's own rules. Codex reads
`AGENTS.override.md`, or else `AGENTS.md`, itself; Narby only reports them.
Narby starts Claude Code with only user settings, so worktree hooks and MCP
servers cannot run, which also stops it loading the worktree's `CLAUDE.md` and
`.claude/CLAUDE.md`: Narby adds those to its system prompt instead
(`CLAUDE.local.md`, `@imports` and subdirectory files are not loaded). For Ollama,
Narby adds `AGENTS.override.md` or `AGENTS.md` to the system prompt. Files Narby
adds are read through the worktree's root (links leading outside are not
followed) and cut to 32 KiB in all. Each turn starts with a notice naming the
files used; a file that differs from the task's base commit is marked "changed
in this task", since the agent may have written it.

```sh
narby preset add deep --provider codex --model gpt-5 --effort high --description "hard bugs"
narby preset list                      # also: preset show <name>, preset rm <name>
narby task new 1 "Fix login" --preset deep  # the preset's agent and settings (not with --model/--effort)
narby preset apply deep 2              # task 2's next turns use deep; it must use the same agent
narby preset export -o presets.json    # all presets, or name some; import with --replace to overwrite
narby preset import presets.json       # validated first; all or nothing
```

A preset names a provider and the model, effort and personality its turns use;
empty settings leave the provider's defaults. Presets are checked like
`narby task set`: against the provider's model list where it has one. Applying
a preset changes the task's settings from its next turn. Presets do not yet
hold permissions or context preferences. Preset files are versioned JSON
(`{"version": 1, "presets": [...]}`) and hold no credentials; import rejects
other versions and unknown fields.

```sh
narby check add 1 test -- go test ./...   # a named command for repo 1, run without a shell
narby check add 1 lint --timeout 5m -- golangci-lint run
narby check list 1
narby check run 1                      # every check, in task 1's worktree; fails if any fails
narby check run 1 test                 # only the named checks
narby check results 1                  # latest result of each; stale once the worktree changes
narby check remove 2                   # delete check 2 and its results
```

Checks run with your privileges, not in Codex's sandbox: only add commands you
would run yourself. No agent turn starts while checks run. On Windows, a check,
script or approved Ollama command that resolves to a `.bat` or `.cmd` file is
refused if an argument contains `"`, `&`, `|`, `<`, `>`, `^`, `%`, `!` or a
newline, which cmd.exe would interpret.

```sh
narby config 1                         # repo 1's shared .narby/config.json and local settings
```

`.narby/config.json` is versioned and committed with the repository; unknown
fields and versions are rejected. It is read from the repository's checkout,
never from a task's worktree, so an agent cannot change it. Machine-specific and
secret values go in the local file `narby config` names, in Narby's state
directory, which overrides the shared one; Narby never shows local values.

```json
{"version": 1, "env": {"NODE_ENV": "development"}, "scripts": {
  "setup":   {"command": ["npm", "ci"], "timeout": "5m"},
  "cleanup": {"command": ["docker", "compose", "down"]},
  "seed":    {"command": ["npm", "run", "seed"], "dir": "server"}
}}
```

```sh
narby scripts 1                        # review repo 1's scripts and shared env
narby scripts trust 1 3fa2c1d9e0b4     # trust exactly what you reviewed (the digest it showed)
narby run 1 seed                       # run a script in task 1's worktree
```

`setup` runs after `task start` creates the worktree and `cleanup` before
`workspace remove` removes it (each at most 10 minutes), only once the worktree
can be removed; a failed cleanup keeps the worktree, and `--skip-cleanup`
removes it without running cleanup. Scripts run like checks: without a shell, in the worktree, with
your privileges, plus the configured env and `NARBY_TASK`, `NARBY_REPO`,
`NARBY_REPO_ROOT` and `NARBY_WORKTREE`. They arrive with the repository, so none
run until you trust them, and any change to them or the shared env needs
trusting again.

Files git ignores, such as `.env`, are not in a new worktree. List the ones
tasks need under `copy`, as paths or globs relative to the repository:

```json
{"version": 1, "copy": [".env", ".env.local", "config/*.local.yml"]}
```

```sh
narby copy preview 1                   # which files repo 1 copies, their sizes and permissions
narby copy 7                           # copy them into task 7's worktree again; --force replaces existing ones
```

`task start` copies them from the repository's checkout into each new worktree,
before `setup` runs, and says which. Only regular files git does not track are
copied, with their permissions; links and directories are skipped, and a path
with `.git` in any segment (including Windows aliases such as `GIT~1` or a
trailing dot) is refused. Case-insensitive matching uses the names on disk, so
a tracked file is never overwritten. A file the worktree has already is kept
unless `--force`, which replaces it atomically (a temporary file, then a
rename), read-only files included, and carries on past a file that fails. If
copying fails when a task starts, the error names the files copied and failed
and says to run `narby copy N`, then `narby run N setup`. `workspace remove`
needs no `--discard-ignored` when the only ignored files are copied files
identical to the repository's. The agent can read copied files, so list
secrets only if it needs them. The list is part of what `narby scripts trust`
trusts: nothing is copied until you have reviewed it.

```sh
narby commit 1                         # what is staged, modified and untracked in task 1's worktree
narby commit 1 -m "Fix login" --all    # stage every change and commit; without --all, only what is staged
narby push 1 --dry-run                 # remote, branch and the commits origin lacks (as of the last fetch)
narby push 1                           # show that, then push to the branch of the same name on origin (--remote for another)
narby push 1 --force                   # replace a diverged remote branch, only with --force-with-lease
narby update 1                         # merge the task's base branch into its branch; --base to choose
```

These run only when you ask, never during the task's agent turn, and only with
the worktree on the task's branch. Your own `.git/hooks` run as for plain git.
A hooks directory that resolves inside the task's worktree (a relative
`core.hooksPath` such as `.husky/_` or `.githooks`) is worktree content the
agent can change: if a file in it (for husky, also in `.husky` beside `_`)
differs from the repository checkout's, `commit`, `push`, `update` and
`stack restack` refuse (`hooks_changed`, exit code 3), and new task worktrees
are created with hooks from a relative `core.hooksPath` disabled. Unchanged
hooks still run whatever they call, such as linters and tests, on the
worktree's code. An empty commit is refused. `update` merges rather than rebases, so a pushed task
branch keeps its commits and the next push needs no force; it needs a clean
worktree, and a conflicting merge is aborted, leaving the worktree as it was,
with the conflicting files listed. A task's base is the branch it started from
(`task start` from `HEAD` records the branch your checkout is on); a task
started from a commit ID has none, so give `--base`.

GitHub features use the GitHub CLI (`gh`) with your own sign-in; Narby stores
no GitHub credentials and never reads gh's. The repository is the `origin`
remote's, and every gh command names it explicitly.

```sh
narby github status --repo 1           # is gh installed, and (separately) signed in?
narby task new 1 --from-pr 42          # start at pull request 42's head; title from the PR unless given
narby task new 1 "Fix" --from-issue 7 --base main   # the issue is context; you choose the base branch
narby task new 1 "Hotfix" --from-branch release     # start from, and update from, a branch
narby ci 1                             # the checks on task 1's branch: pass, fail, pending or unknown
```

`--from-pr` reads the pull request with `gh pr view` and fetches its head from
origin into `refs/narby/pr/<n>` and its base into `origin/<base>`, which the
task is then updated from. The task works on its own branch: `narby push`
publishes that branch, not the pull request's. A pull request's or issue's title and body are written by
whoever opened it, so they go to the agent once, with the first message,
between random markers as untrusted data rather than instructions (the body is
cut at 8 KiB); titles lose terminal escapes and control characters. A task
from a fork's pull request says so when it is created and shown, on `commit`
and on `check run`: checks, scripts and commit hooks run its code with your
privileges.
`narby ci` shows the checks of the branch's pull request (`gh pr checks`), or
else the workflow runs on its head commit (`gh run list`); it says `unknown`,
and why, when gh is missing or signed out, origin is not on GitHub, or nothing
is found.

```sh
narby pr create 1 --dry-run            # title and description generated from the branch's commits, files and checks
narby pr create 1 --push --draft       # push the branch first if needed, show the preview, then open a draft; --title, --base
narby pr comments 1                    # conversation (c…), reviews (v…) and review threads (r…)
echo "Fixed in abc123." | narby pr reply 1 r456 -   # reply in a thread; the text is read from stdin (--dry-run shows where)
narby pr fix 1 --dry-run               # the corrective message: failing checks and unresolved review feedback
narby pr fix 1                         # start that turn (--checks or --comments for only one kind; --queue after a running turn)
```

`narby pr create` opens a pull request only from a branch pushed to origin as it
is, into the task's recorded base (or `--base`). Its description lists the
commits and changed files against origin's base and each check's latest result,
marking stale ones; the body goes to gh on standard input. The pull request is
recorded for the task; `comments`, `reply` and `fix` use it, else the latest
pull request for the branch, else the one the task started from. Comments are
others' text: shown without terminal escapes, each cut at 4 KiB. `narby pr fix`
puts the failing checks (with the last 6 KiB of up to three failed runs'
logs) and the unresolved threads and change requests into one turn, between
random markers as untrusted data, with the usual approvals. Nothing is posted
for you: afterwards run `narby check run`, push, and `narby pr reply`.

```sh
narby todo add 1 "update the changelog"   # a todo that blocks Narby's merge; --non-blocking to only track it
narby todo list 1                      # and: narby todo done 1 <id>, narby todo rm 1 <id>
narby pr merge 1                       # preview: state, mergeability, review, CI and open todos
narby pr merge 1 --squash --yes        # ask GitHub to merge it; --merge/--rebase, --auto, --delete-branch
narby task stack 2 --on 1              # task 2 builds on task 1's branch; --off unstacks it onto its parent's base
narby stack show 2                     # the stack, and which tasks are behind their parent
narby stack restack 1                  # merge each parent into the tasks above it, in order
narby stack retarget 2 --yes           # after task 1's PR merged: move task 2's PR to its base (preview without --yes)
narby github watch 1 --interval 5m     # poll repository 1's task pull requests for changes; github unwatch 1 stops
narby github events 2                  # what polling recorded for task 2, newest first (--limit, default 50)
```

Blocking todos stop only Narby's own merge: a merge on GitHub, or with gh
directly, ignores them. Enforcing them outside Narby needs a GitHub-side rule
or required check, which Narby does not set up. `narby pr merge` finds the pull
request whose head is the task's branch in the repository itself (never a
fork's branch of the same name) and, with `--yes` and a method, runs
`gh pr merge --match-head-commit <the head shown>`, so a head that moved after
the preview is not merged. Narby refuses only for open blocking todos or a pull
request that is closed, merged or a draft; GitHub decides everything else
(branch protection, required reviews and checks, your permissions), and its
refusal is shown as given. Narby never passes `--admin`. `--delete-branch`
deletes the branch on GitHub only, never the local one.

A stacked task starts from its parent task's branch, and `narby update` merges
from it. `stack restack` updates the task (if stacked) and then each task above
it, parents first, by merging, and stops at the first that conflicts, has
uncommitted changes or is running a turn, leaving it and the rest untouched.
Nothing is rebased or force-pushed. Once GitHub has merged the parent's pull
request, `stack retarget --yes` changes the child's pull request base with
`gh pr edit --base` and makes that base what the child updates from; it does
nothing while the parent is unmerged.

`narby github watch` polls, with your gh sign-in, the pull request of each
active task in the repository: state, review decision, checks, and new
comments and reviews (by GitHub id, so each is recorded once; a pull request
seen for the first time is recorded as found, without replaying its history).
Changes join the task's attention queue until you open the task; comment
bodies are not read. Polling only reads. The interval is at least a minute
(default 5); a failure doubles the wait up to an hour, and when fewer than 100
API requests remain (`gh api rate_limit`), polling waits for the reset.
Polling runs only while the supervisor does, which exits after 10 minutes with
no clients; `narby github poll 1` polls once, now, and `narby github watches`
shows how polling is going.

Worktrees live under `%LOCALAPPDATA%\narby\wt`, one per task. Your main
checkout is never modified. A worktree isolates files only: tasks still share
ports, databases, caches, services and anything else outside the worktree, so
two tasks' dev servers or tests can collide.

Run `narby` with no arguments in a terminal for the interactive interface. It
opens straight into a chat, with a tab per task across the top: the
repository's latest task, plus every task that is running or needs you
(marked `●` running, `?` approval, `✗` failure, `!` GitHub change, `✓`
finished). Alt+1..9, Alt+←/→ (or Ctrl+Tab, Ctrl+PgUp/PgDn) switch tabs, Ctrl+T
opens an empty one and Ctrl+W closes one without stopping its agent. In an
empty tab, typing a message offers to start a task with it (registering the
repository you started in if needed); `/new "Fix login"` creates and starts
one with flags. Ctrl+O opens the sessions overlay: what needs you, every task
(Enter opens it in a tab, `n` creates one) and `r` to register the repository.
Ctrl+P opens the command palette. In a tab, Enter sends a message; during a
running turn it steers Codex turns and queues for Claude Code and Ollama,
which cannot be steered. Tab queues a message, `y`/`n`/`c` answer an approval
while the input box is empty, Ctrl+R expands or collapses the agent's
reasoning and Esc stops the turn. `/review` opens a review screen of the
task's changed files (mark them reviewed, comment on lines), `/switch
<provider>` continues the chat with another agent, and `/model` lists and
chooses models. Type `/` for a popup of commands, then any command
above, such as `/diff` or `/check run`; the tab's task is filled in. Commands
that read standard input (`-`), such as `/pr reply`, need the CLI. With
redirected input or output, `narby` prints help.

`doctor` resolves installed executable paths and, if a Narby supervisor is
already running, reports its version, uptime, database schema, running turns
and the CPU time and memory of its processes. It does not start a supervisor,
run providers, read credentials, verify authentication, contact a remote
server, or start Ollama. An installed runtime is not a connected account.
`doctor --export diagnostics.zip` also writes that report and the end of the
supervisor log, with secret-shaped text and the home directory redacted, for
sharing in a bug report. Redaction (here and in `narby export`) ignores case and
covers `name: value` pairs, HTTP headers, names with PASS or PWD and
`--token`/`--password` arguments, but it is best effort, so read it first.

## Build and verify

```sh
go build -o bin/narby ./cmd/narby
go vet ./...
go test ./...
```

On Windows, build with `go build -o bin/narby.exe ./cmd/narby`.
See [development](docs/development.md) for the race detector and CI details.

## Product commitments

- Go CLI/TUI with one local supervisor per user.
- Users bring their own provider accounts, API keys, Ollama models, GitHub access,
  and MCP servers. Requests go directly to those services from their machine.
- Tasks, chats, goals, and workspace metadata stay local. No Narby-hosted inference
  backend is required.
- Provider-dependent controls are explicitly capability-checked.
- Provider approval and supported authentication paths are release dependencies.
- All 74 features are retained in the [roadmap](docs/roadmap.md).
- Editors, media viewers, and speech engines are optional local companions.

## Documentation

- [Architecture](docs/architecture.md)
- [74-feature roadmap](docs/roadmap.md)
- [First engineering milestone](docs/first-milestone.md)
- [Development](docs/development.md)
- [Automation: JSON output and exit codes](docs/automation.md)
- [Security and provider access](docs/security.md)
- [Terminal design](design.md)

Only dependencies the code uses are included, among them the pure-Go SQLite
driver (`modernc.org/sqlite`). MCP, terminal process bindings, schedulers and
provider SDKs will be introduced with their features after the required
review and approval.
