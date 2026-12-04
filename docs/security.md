# Security and provider access

## Current implementation

No credential storage or public control endpoint is implemented. Provider
processes are `codex app-server` (for `narby codex` commands and Codex turns)
and `claude -p` (for Claude Code turns), each started inside a process tree the
supervisor kills on exit; Ollama turns are HTTP requests to the Ollama server,
with Narby running the tools. A Codex turn runs
in the task's worktree with Codex's `workspace-write` sandbox and network access
off; Narby never requests full access or the `never` approval policy. Codex asks
before leaving the sandbox, and nothing runs until the user approves; requests
expire when their turn ends. If Codex's Windows sandbox is not ready, the turn is
read-only and asks before almost every command. A plan-mode turn uses the
read-only sandbox with the `untrusted` policy, and Narby declines every request
Codex makes during it. In plan mode Claude Code runs with `--permission-mode plan`
and Narby declines its permission prompts; Ollama gets no tools that write or run.
A plan is approved by the identifier `plan show` printed, so a plan proposed
after the user read it is not approved by mistake.
Repository instruction files Narby gives an agent (Claude Code's `CLAUDE.md`,
Ollama's `AGENTS.md`) are read through `os.Root` on the worktree, so a link
leading outside it is not followed, and cut to 32 KiB; they are worktree content
the agent can also write, so files that differ from the task's base commit
(compared with the stored blob, without filters) are marked as changed in the
turn's notice and in the instructions given, which say they cannot grant
permissions. Personality profiles and these files reach Claude Code
in a temporary file passed with `--append-system-prompt-file`, never as command
text, which on Windows could pass through cmd.exe. Transcripts and command output
are stored locally in the database and may contain secrets that commands
printed. `narby export` replaces secret-shaped values (named API keys, tokens and
passwords, bearer tokens, private keys, URL credentials, known token formats)
with `[redacted]`, matching names without regard to case and covering `name:
value` pairs, HTTP headers, names containing PASS or PWD, and `--token` or
`--password` arguments (on Unix, `-o` files are readable only by the user); it cannot recognise
every secret, and other private content is kept. Agent text is stripped of terminal escape sequences before display. Codex runs the sign-in and keeps the credentials; Narby receives
only the account type, plan and email, and never reads `~/.codex`. An OpenAI API
key given to `narby codex login --with-api-key` is read from stdin, sent over the
supervisor socket to Codex's `account/login/start` (never a command argument),
stored by Codex, and kept, logged or echoed by Narby nowhere; an error mentioning
it is scrubbed. For Claude Code, Narby reports only whether `ANTHROPIC_API_KEY`
and the variables that outrank it are set in the supervisor's environment, never
a value, length or prefix. A browser is
opened only for an `https` sign-in URL, without a shell. The supervisor serves a socket whose
access comes from its per-user state directory. Narby refuses a state
directory that anyone but the user (and SYSTEM and Administrators on Windows)
owns or can write to; read-only grants, such as Codex's sandbox group on
`%LOCALAPPDATA%`, are allowed. A directory Narby creates, or finds empty, gets a
protected DACL for the user, SYSTEM and Administrators when its inherited
access would fail that check. Clients check the directory before connecting,
and the socket file is limited to the user. On Unix the directory must be
owned by the user, not group- or other-writable, and not a symbolic link. That keeps other users out, not the user's own agents: Codex
and Claude Code turns can usually read the state directory, including other
tasks' transcripts in the database and their worktrees, because their
sandboxes allow broad reads. Ollama's tools cannot leave the task's worktree. The only commands it runs are
git operations the user requests explicitly: it creates branches and worktrees
under its state directory and removes clean worktrees; it never deletes branches
or modifies the main checkout. `narby commit`, `push` and `update` change only the
task's branch, from its worktree, and never while its agent turn runs; a push
is never forced except with `--force`, and then only as `--force-with-lease` on
the remote commit the preview showed. `--from-pr` fetches into
`refs/narby/pr/<n>` and origin's remote-tracking branch. GitHub requests go
through the user's own `gh` sign-in: Narby stores no GitHub token, never reads
gh's files, never passes `--show-token`, names the repository explicitly, and
bounds each request's time and output. Finding `gh` is not reported as being
signed in. Pull request and issue text is passed to agents labelled as
untrusted data. The GitHub changes Narby requests, each only when the user
runs it, are `narby pr create` and `narby pr reply` (the description or reply
reaches gh on standard input, never as an argument), `narby pr merge --yes`
(`gh pr merge`, never `--admin`, pinned to the previewed head with
`--match-head-commit` and refused if the pull request number or base differ
from the preview) and `narby stack retarget --yes` (`gh pr edit --base`);
GitHub's branch protection and permissions apply. `narby pr fix` passes CI logs
and review comments to one agent turn, cleaned, bounded and between random
untrusted markers, and posts nothing.
Merge-blocking todos bind only Narby's merge, not GitHub. `narby github watch`
polling only reads, records no comment bodies, keeps only logins that look like
GitHub logins, and waits out the rate limit. The user's own `.git/hooks` run
during these operations exactly as they would for plain git, with the user's
privileges. A hooks directory that resolves inside a task's worktree (a
relative `core.hooksPath` such as `.husky/_` or `.githooks`) is content the
agent can write, so when a file directly in it (for husky's `.husky/_`, also
in `.husky`) differs from the repository checkout's, `narby commit`, `push`,
`update` and `stack restack` refuse (`hooks_changed`), and `git worktree add`
for a new task runs with hooks from a relative `core.hooksPath` disabled. This
covers the hook scripts only: an unchanged hook that runs linters, tests or
package scripts still runs code the agent may have written, and an agent that
sets an absolute `core.hooksPath` is not detected. Checks are
commands the user adds with `narby check add` and runs with `narby check run`;
they run with the user's privileges, without a shell, outside Codex's sandbox.
On Windows, a check, script or approved Ollama command that resolves to a
`.bat` or `.cmd` file runs through cmd.exe, which would interpret some
characters, so an argument containing `"&|<>^%!` or a newline is refused.
Files a repository lists under `copy` are copied only after `narby scripts
trust`, never through a path with `.git` in any segment (names Windows opens
as `.git`, such as `GIT~1` or `.git.`, included), and never over a file git
tracks.
A repository script's directory must lead, through `os.Root`, to a directory
inside the task's worktree, and the script runs in its resolved real path. On
Windows that directory is held open without delete sharing while the script
runs, so it and the directories above it cannot be renamed or replaced with a
junction, and it is checked again once held. On Unix an open directory does not
prevent that, so a directory swapped for a link between the check and the
script's start is not prevented; no agent turn runs during a script, so only a
background process the agent left running could make that swap.
Ollama turns have no provider sandbox: Narby's own tools let the model read,
list and write files only inside the task's worktree, all opened through
`os.Root`, so the OS refuses symbolic links and junctions leading outside,
even if swapped in mid-turn. Paths through any `.git` and, on Windows, paths
with `:` (alternate data streams) are refused. `.git` is refused by identity
too: any existing part of a path that is the same file as the worktree's
`.git` (or the `.git` beside it), such as a link to it or a Windows 8.3 name
like `GIT~1`, is refused and left out of listings, and on Windows so is any
name ending in a dot or space (`.git.` opens `.git`). A file is replaced only with the
hash of the whole content the model last read; files shown only in part
cannot be replaced, and `write_file` never writes through a hard link.
Writes need no approval, like Codex's `workspace-write`, and are shown as file
changes. Every command needs the user's approval and then runs with the user's
privileges, without a shell and with a timeout. Narby talks only to the Ollama
server at `OLLAMA_HOST` (default `http://127.0.0.1:11434`) and keeps each
conversation's history, which may contain file contents and command output, in
its state directory, until the task is deleted with its repository (archiving
keeps it).
`narby diff` reads git attributes from the task's base commit and disables
external diff tools, textconv and fsmonitor, so files the agent writes cannot
change what the diff shows or run programs. Every git command Narby runs
disables fsmonitor, so a `core.fsmonitor` planted in a worktree's config does
not make Narby run a program (repository hooks still run, as above).
`narby review agent` runs the task's provider read-only in a conversation of
its own: Codex with its `read-only` sandbox and the `untrusted` approval
policy, Claude Code with `--permission-mode plan`, Ollama offered only
`read_file` and `list_dir` (a write or command it asks for anyway is
refused). Every approval such a review asks for is refused without asking
the user, so it can only do what the provider allows without asking. A
review gives the agent no repository instruction files or personality
profile: the reviewed agent could have written the worktree's `CLAUDE.md` or
`AGENTS.md` (Codex still loads `AGENTS.md` itself). Codex
and Claude Code keep the review's conversation in their own history; Narby
deletes Ollama's. `narby comment` reads the commented lines through `os.Root`
(the worktree) or `git cat-file` (a commit), refusing paths into `.git` or
outside the worktree, and comment text reaches the agent only inside the
message, never as a command argument. `chat --attach` reads only text files inside the task's worktree, after resolving
symbolic links; a link swapped during the read is not prevented. Agent text, diffs and check output
are shown with terminal control and bidirectional override characters removed
or made visible. `doctor`
resolves PATH entries and queries only an already running local supervisor; its
`--export` zip redacts secret-shaped text and the home directory but cannot
recognise every secret. Do not treat an installed executable as trusted or
authenticated. The TUI is a client like the CLI: it shows supervisor state,
sends the same supervisor requests, and runs `/` commands through the CLI's
own command tree.
Every turn's instructions carry the task brief: the user's objective,
criteria and progress notes, and the repository's newest memory notes,
labelled as unable to grant permissions. Memory notes come from the user or
from Ollama and Claude Code agents' `remember` tool, which writes only to
Narby's database (Claude Code may call `remember` and `recall` without a
permission prompt for that reason; they are served by the same token-protected
loopback MCP server as `approve`). An agent that read hostile content could
keep a misleading note that later turns of other tasks are given, so notes from
agents are marked as possibly wrong, each shows which provider and task wrote
it, every `remember` call is shown in its turn, and `narby memory list` and
`forget` let the user review and delete them. Notes are cleaned of terminal
control characters, limited to 2000 bytes and should never hold secrets;
`narby export` does not include them. Review turns get no brief and no memory.
Delegation needs the user twice: `narby delegate on` makes a task a lead, and
only a plan the user approves by its id can delegate. The parts are read from
that plan's text, checked (provider codex, claude or ollama, valid model names,
at most 6 parts with bounded text, no unknown fields), and a plan with an
invalid block is refused, not partly approved. Delegated tasks are ordinary
tasks in the same repository: each runs with its provider's own sandbox and
approval rules, its approvals reach the user like any other, and delegated
tasks cannot delegate further. At most three run at once. Narby commits a
completed delegated task's worktree to its branch through `narby commit`'s
checks (changed hooks refused); it never merges or pushes them. The lead's agent
merges them in its own worktree with the commands its provider lets it run.
The lead receives the delegated agents' reports as agent-written text, cut to
4 KiB each.

## Required boundaries for later milestones

- All mutating entry points use common permission checks and workspace coordination.
- Approvals bind task/session/operation/scope and expire when the request changes.
- Repository scripts/configuration are untrusted until explicitly approved.
- Root checks are not shell sandboxes. Symlinks, junctions, multiple drives and
  concurrent file replacement require validation and platform tests.
- Preserve provider credential ownership; use OS storage for Narby-owned secrets.
- User-restricted local IPC is not protection against all same-user malware.
- Ordinary logs/chat sanitize terminal escape sequences. PTY display is distinct.
- MCP clients cannot silently approve operations or create recursive task loops.
- Source checkpoints cannot restore external side effects.
- Export controls must cover private content in transcripts/logs, not just keys.

## Authentication and release gates

Use each provider's approved third-party path, including required partner
applications, registrations and approvals. Technical CLI access is not proof of
authorization to redistribute a subscription integration.

- [Anthropic third-party guidance](https://code.claude.com/docs/en/agent-sdk/overview)
- [Codex account integration](https://learn.chatgpt.com/docs/app-server)
- [Sign in with ChatGPT](https://developers.openai.com/siwc)

The repository remains private until explicitly authorized otherwise. No public
license is selected by this scaffold. Publishable releases require review of
dependency/runtime licenses, credential handling, provider authorization, and
actual supported-platform tests.
