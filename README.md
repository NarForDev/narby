<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/images/hero-dark.svg">
    <img alt="Narby: Codex, Claude Code and Ollama agents side by side in one terminal" src="docs/images/hero-light.svg" width="100%">
  </picture>
</p>

<p align="center">
  <b>Native Agents, Run By You.</b> Run Claude Code, Codex and local Ollama agents side by side from one terminal.<br>
  Each task gets its own git worktree, every turn gets the task's goal and your repository's memory,<br>
  a lead task can hand parts to other agents, and nothing leaves an agent's sandbox without your approval.
</p>

<p align="center">
  <a href="#walkthrough">Walkthrough</a> ·
  <a href="docs/guide.md">Guide</a> ·
  <a href="docs/automation.md">Automation</a> ·
  <a href="docs/roadmap.md">Roadmap</a> ·
  <a href="docs/security.md">Security</a>
</p>

> [!NOTE]
> **Public preview (v0.1).** Narby is free and runs locally, with no account and
> no telemetry. Bring your own Codex (ChatGPT plan or API key) or Claude Code
> (used as you have it configured, under your plan's terms; an API key works
> too), or run local models with Ollama. Delegation and repository memory are
> new: expect rough edges. `narby roadmap` lists what works and what's planned.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/how-it-works-dark.svg">
  <img alt="You talk to a local supervisor, which runs each task's agent in its own git worktree" src="docs/images/how-it-works-light.svg" width="100%">
</picture>

- **A task is a piece of work.** It has a goal, its own branch and its own
  worktree, so agents never touch your checkout or each other's files.
- **Each task has an agent.** Codex, Claude Code or an Ollama model works in the
  task's worktree, with your sign-in to that provider. You can switch agents mid-chat.
- **You stay in charge.** Agents ask before leaving their sandbox, you review
  every change, and nothing is pushed or merged until you ask.

## Walkthrough

From install to a pull request in seven steps. The pictures follow one example:
adding CSV export to a repository called `invoice-api`.

### 1. Install Narby and connect an agent

Download a binary for Windows, macOS or Linux from
[Releases](https://github.com/NarForDev/narby/releases) and check it against
`SHA256SUMS`, or build it with Go 1.26+:

```sh
go install github.com/NarForDev/narby/cmd/narby@latest
narby doctor        # which agents and tools are installed
```

<img alt="Installing Narby and running narby doctor" src="docs/images/step-install.svg" width="100%">

You need `git` and at least one agent. `gh` is optional, for pull requests.
`doctor` only checks what is installed. Sign in with each agent's own tools:

| Agent | Sign in | Check |
|---|---|---|
| **Codex** (the default) | `narby codex login` opens ChatGPT in your browser (`--device-code` on another machine, `--with-api-key` reads a key from stdin) | `narby codex status` |
| **Claude Code** | run `claude` and sign in as usual; Narby never reads your credentials | `narby claude status` |
| **Ollama** | start Ollama and pull a model, then choose it for a task with `/model` (Ollama has no default) | `narby models --provider ollama` |

### 2. Open your repository

```sh
cd invoice-api
narby repo add .    # register the repository (optional: Narby offers it on your first task)
narby               # open the interface
```

<img alt="Registering a repository and opening Narby" src="docs/images/step-open.svg" width="100%">

Narby opens straight into an empty chat for the repository you are in.

### 3. Start a task by typing

Type what you want and press Enter. Narby asks once whether to start a task
with your message, then creates its branch and worktree and hands the message
to the agent.

<img alt="Starting a task by typing a message" src="docs/images/step-start.svg" width="100%">

While the turn runs, everything streams in: the agent's reasoning, the commands
it runs and the files it changes. Every turn also gets the task brief (its goal,
progress notes and the repository's memory), so a new chat or another agent
starts with the full picture.

| While a turn runs | |
|---|---|
| **Enter** | steer the running turn (Codex), or queue the message (Claude Code, Ollama) |
| **Tab** | queue a message for after this turn |
| **Esc** | stop the turn |
| **Ctrl+R** | show or hide the agent's reasoning |

<img alt="A finished Claude Code turn in Narby" src="docs/images/chat.png" width="100%">

### 4. Answer approvals

Agents work inside their sandbox. To do anything more, such as running a command
that needs the network, they ask, and the request waits for you.

<img alt="An approval request waiting in the chat" src="docs/images/approval.png" width="100%">

Press **y** to allow, **n** to decline (the agent continues without it) or **c**
to cancel the turn. Keep typing if you're busy; the request stays until you
answer. From another terminal, `narby approvals` lists what is waiting.

### 5. Review the changes

Type `/review` to see everything the task changed since it started.

<img alt="The review screen: changed files and a diff" src="docs/images/review.png" width="100%">

Move through lines with **↑↓** and through hunks with **n/p**. Press **m** to mark
a file reviewed and **c** to comment on a line. **s** sends your comments to the
agent as one message, with file, lines and revision. If a file changes after you
reviewed it, Narby marks it as changed since review. For a second opinion,
`/review agent` has the task's agent review the diff read-only.

### 6. Ship it

Commit, push and open a pull request from the same tab:

<img alt="Committing, pushing and opening a pull request with slash commands" src="docs/images/step-ship.svg" width="100%">

```text
/commit -m "Add CSV export" --all    stage everything and commit on the task's branch
/pr create --push --draft            push, preview the generated description, open a draft
/pr fix                              hand failing checks and review comments back to the agent
/pr merge                            preview the merge: state, reviews, CI and open todos
```

Pull requests use the GitHub CLI (`gh`) with your own sign-in. Narby merges
only after you add `--yes`, and your own git hooks run as usual.

### 7. Run more tasks side by side

Every task gets a tab: the repository's latest task, plus every task that is
running or needs you. **Ctrl+T** opens an empty tab, **Alt+1..9** switches, and
**Ctrl+W** closes one without stopping its agent. **Ctrl+O** opens the sessions
overlay: what needs you, and every task.

<img alt="The sessions overlay: what needs you and every task" src="docs/images/sessions.png" width="100%">

Tabs are marked `●` running, `?` waiting for approval, `✗` failed, `!` GitHub
change and `✓` finished. To start a task with another agent, use
`/new "Fix login" --provider claude`. To move the current chat to another agent,
use `/switch claude`; it gets the conversation so far as text.

## Every command, one keystroke away

Type `/` for the command popup, or press **Ctrl+P** for the palette.

<img alt="The slash command popup" src="docs/images/commands.png" width="100%">

The slash commands are the `narby` command line. Any `narby` command works after
`/`, and in a task's tab its task is filled in, so `/diff --stat` in task 1's
tab runs `narby diff 1 --stat`. The [guide](docs/guide.md) lists every
command.

## Go further

| | | |
|---|---|---|
| **Plan first** | Have the agent propose a plan, read-only, and approve it before it changes anything. | `/plan start` · [plan mode](docs/guide.md#plan-mode) |
| **Delegate** | Let a lead task split its plan across other agents, each in its own task and branch. | `narby delegate on` · [delegation](docs/guide.md#delegation) |
| **Remember** | Notes every agent in a repository is given, such as "Reports use decimal, never float". | `narby memory add` · [memory](docs/guide.md#task-brief-and-repository-memory) |
| **Tune agents** | Choose models and reasoning effort; save personalities and presets. | `/model` · `/effort` · [agents](docs/guide.md#agents) |
| **Check** | Run your tests, builds and linters in a task's worktree; results feed the PR description. | `/check run` · [checks](docs/guide.md#checks) |
| **Set up worktrees** | Run setup scripts and copy `.env` files into new worktrees, after you trust them. | `narby scripts` · [configuration](docs/guide.md#configuration-scripts-and-copied-files) |
| **Work with GitHub** | Start tasks from PRs and issues, stack tasks, track merge-blocking todos, watch for changes. | `/ci` · [GitHub](docs/guide.md#github) |
| **Look back** | Token usage per task, search across every conversation, export a chat to Markdown. | `narby usage` · `narby search` · `narby export` |

## Script it

Every command works from the shell too, with `--json` for structured output and
stable exit codes. Use it for scripts, CI, editor tasks, or another agent
driving Narby.

<img alt="Driving Narby from a shell script" src="docs/images/step-script.svg" width="100%">

```sh
narby chat 1 "add a test for the login timeout" --detach   # send and return
go test ./... 2>&1 | narby chat 1 "fix these" --attach -    # pipe output into a message
narby approve 3                                             # answer from anywhere
```

See [automation](docs/automation.md) for the JSON and exit-code contract.

## Good to know

- **Worktrees isolate files only.** Tasks still share ports, databases, caches
  and services, so two tasks' dev servers or tests can collide.
- **State is local.** Tasks, chats and worktrees live in `%LOCALAPPDATA%\narby`
  (or `NARBY_STATE_DIR`). A per-user supervisor runs them; it exits after 10
  minutes without clients, and `narby status` reports its health.
- **Claude Code billing.** If `ANTHROPIC_API_KEY` is set in the supervisor's
  environment, Claude Code bills that key instead of your subscription.
  `narby claude status` tells you which one applies.
- **Ollama `:cloud` models are not local.** Your Ollama server forwards their
  prompts, file contents and command output to ollama.com.
- **Reporting a bug?** `narby doctor --export diagnostics.zip` writes a redacted
  report and the end of the supervisor log. Read it before sharing.

## Build from source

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

- [Guide: every command](docs/guide.md)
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

## License

[Apache-2.0](LICENSE)
