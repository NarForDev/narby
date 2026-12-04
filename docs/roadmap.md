# Product roadmap

All 74 features are retained. An entry stays **planned** until its acceptance checks pass.

The machine-readable source is `internal/roadmap/features.json`; this table is generated from it, and `TestRoadmapTableMatchesCatalog` fails when they differ. Account integration requires the supported provider approval path. Companion features may use local editors/viewers/engines.

| ID | Feature | Delivery | Status | Implementation direction |
| --- | --- | --- | --- | --- |
| 1 | Parallel agents | Native | implemented | Run concurrent sessions in separate workspaces; a lead task's approved plan can delegate parts to agents of any provider and model, at most three running at once, with the TUI attention queue. |
| 2 | Own Claude/Codex accounts | Conditional | planned | Supported provider sign-in flows; account eligibility and third-party permissions must be resolved. |
| 3 | Local Ollama | Native | implemented | Detect the local server, discover models, and run Narby’s tool loop against it. |
| 4 | Own API keys | Conditional | planned | Local credential profiles for supported provider paths; secure storage and explicit authentication selection. |
| 5 | Model picker | Conditional | implemented | Choose from the models a provider lists (narby models, the TUI’s /model list) and validate the choice; pass names through where a provider cannot list them. |
| 6 | Model/effort presets | Native + conditional | implemented | Named presets storing provider, model, supported effort and personality profile. Permissions and context preferences are not part of presets yet. |
| 7 | Import/export presets | Native | implemented | Versioned JSON files. Exclude credentials; reject unsupported fields or versions clearly. |
| 8 | Repository import | Native | planned | Register an existing repository; optionally clone through an explicit command. |
| 9 | Isolated task workspaces | Native | implemented | Each editing task gets a separate working directory. Explain shared external resources. |
| 10 | Git worktrees + branches | Native | implemented | Create, inspect, and manage worktrees and task branches through Git. |
| 11 | Multiple chats per workspace | Native | implemented | Several persisted conversations attached to one workspace; coordinate concurrent writers. |
| 12 | Start from branch/PR/issue | Native + integration | implemented | Select a branch or fetch PR context through the user’s GitHub connection. Issues supply context; users select a base branch. |
| 13 | Local backlog | Native | implemented | Tasks with descriptions, priorities, labels, dependencies, and provider preferences. |
| 14 | Archive/restore workspaces | Native | implemented | Archive task records and retain workspaces by default. Removing files is a separate operation. |
| 15 | Preferred editor | Companion | planned | Open the workspace or a selected file in the configured editor. |
| 16 | Plan mode + approval | Native + conditional | implemented | Store a proposed plan and approval. Enforce read-oriented access using supported runtime controls. |
| 17 | Fast/reasoning controls | Conditional | implemented | Expose only settings actually supported by the selected provider and model. |
| 18 | Agent personalities | Conditional | implemented | Named instruction profiles; native personality controls where available. |
| 19 | Persistent task goals | Native | implemented | Store objective, acceptance criteria and progress notes across sessions, and give them, with repository memory, to every turn of every chat and provider. |
| 20 | Repository instructions | Native + conditional | implemented | Discover applicable instructions and show what was loaded; preserve provider-specific precedence. |
| 21 | Local skills/slash commands | Native + conditional | planned | Searchable local commands and reusable prompts; integrate native provider skills separately. |
| 22 | Own MCP servers | Conditional | planned | Configure local or remote MCP connections, capabilities, authentication, and permissions. |
| 23 | Checkpoints + restore | Native | planned | Snapshot selected source state, compare, preview restoration, and protect subsequent edits. |
| 24 | Streaming chat | Native | implemented | Incremental conversation rendering with scrollback and bounded updates. |
| 25 | Tool activity/logs | Native | planned | Structured tool entries, output inspection, filtering, and diagnostic views. |
| 26 | Approve/deny operations | Native + conditional | implemented | Central approval queue; decisions routed to the corresponding runtime request. |
| 27 | Stop/resume agents | Conditional | implemented | Native interruption and resume where supported; otherwise explicit restart with preserved context. |
| 28 | Follow-up queue/live steering | Native + conditional | implemented | Queue messages universally; inject into active turns only where supported. |
| 29 | Fork conversations | Native + conditional | implemented | Native forks where supported. Otherwise create a new session with selected history and label the difference. |
| 30 | File/context attachments | Native + conditional | planned | Attach files, line ranges, patches, and piped input. Images require a capable model/runtime. |
| 31 | Chat search | Native | implemented | Search local conversations by text, project, provider, task, and date. |
| 32 | Transcript export | Native | implemented | Markdown, JSON, or NDJSON, with selectable tool output and sensitive-data exclusions. |
| 33 | Prompt snippets | Native | implemented | Named snippets with parameters and searchable insertion. |
| 34 | Local speech-to-text | Companion | planned | Record or import audio, transcribe locally, then let the user edit before sending. |
| 35 | Attention queue | Native | planned | Aggregate approvals, questions, failures, completed checks, and changes ready for review. |
| 36 | File tree + quick-open | Native | planned | Keyboard-driven tree and fuzzy filename picker. |
| 37 | Editing/editor handoff | Companion initially | planned | Open the configured editor at a file/location. A small terminal editor is optional later. |
| 38 | Cross-file search | Native | planned | Repository search with filters, bounded results, and navigation to matches. |
| 39 | CSV/JSON previews | Native | planned | CSV table view; expandable JSON with search and size limits. |
| 40 | Image/video previews | Companion | planned | Open local viewers. Optional inline images on compatible terminals; video handoff is the reliable default. |
| 41 | Diagram rendering | Native + companion | planned | Text diagrams in the terminal; render richer diagrams to local files and open a viewer. |
| 42 | Terminal sessions | Native | planned | Shell sessions and attach/detach controls. Start with full-terminal handoff rather than embedded panes. |
| 43 | Command output/search | Native | planned | Persist bounded logs, follow output, search, and filter stdout/stderr. |
| 44 | Setup/run/cleanup scripts | Native | implemented | Named project commands with working directory, environment, approval, and lifecycle rules. |
| 45 | Concurrent/exclusive execution | Native | planned | Per-workspace execution coordination and named resource locks. |
| 46 | Local port management | Native | planned | Allocate suggested ports, pass environment values, inspect conflicts, and track owned processes. |
| 47 | Copy env/config files | Native | implemented | Explicit allowlist and preview; preserve permissions and avoid automatically exposing secrets to agents. |
| 48 | Tests/builds/lint | Native | implemented | Named checks recording output, exit status, duration, and the workspace state tested. |
| 49 | Shared repository config | Native | implemented | Versioned project configuration, with machine-specific and secret values kept local. |
| 50 | Monorepo/multi-directory access | Native | planned | Select scoped roots and project commands; validate permissions separately for each root. |
| 51 | Diff viewer | Native | implemented | Unified diff in the CLI and TUI, colored in the TUI. A side-by-side view on wide terminals is not built yet. |
| 52 | Commit-filtered diffs | Native | implemented | Select commits, ranges, task base, or working-tree changes. |
| 53 | Inline comments → agent | Native | implemented | Select a diff line/hunk, add feedback, and send it with file and revision context. |
| 54 | Mark files reviewed | Native | implemented | Persist reviewed content fingerprints; invalidate status when the content changes. |
| 55 | Agent code review | Conditional | implemented | Review a fixed diff snapshot through the selected provider using read-oriented permissions. |
| 56 | Commit/push/update branch | Native | implemented | Explicit Git actions with status previews and conflict handling. |
| 57 | PR creation/descriptions | Conditional | implemented | User-authenticated GitHub integration; generate descriptions from actual changes and checks. |
| 58 | PR comments/review threads | Conditional | implemented | Read and respond through the user’s authorized GitHub connection. |
| 59 | CI/deployment status | Conditional | implemented | CI status from the user’s GitHub connection (pull request checks, else workflow runs); display “unknown” with the reason when unavailable. Deployment status is not read yet. |
| 60 | Fix checks/respond to reviews | Native + integration | implemented | Import failing checks (with log tails) and unresolved review feedback into one corrective turn. Rerunning checks and replying stay explicit user commands; replies are not drafted. |
| 61 | Merge-blocking todos | Native + integration | implemented | Block Narby’s merge action locally. Enforcing the block outside Narby requires a GitHub-side check or rule. |
| 62 | Merge/automerge | Conditional | implemented | Request supported GitHub merge actions; respect repository permissions and protections. |
| 63 | Stacked PRs | Native + integration | implemented | Track branch dependencies, PR relationships, base changes, and deliberate restacking. |
| 64 | Task dashboard/status | Native | planned | TUI dashboard plus list/status commands with JSON output. |
| 65 | Pins/custom groups | Native | planned | Local grouping, pinning, ordering, and filtered views. |
| 66 | Shortcuts/command palette | Native | implemented | Keyboard bindings and searchable actions, with conflicts resolved by focused view. |
| 67 | Themes/focus mode | Native | planned | Terminal color themes, reduced-motion preferences, and focused conversation views. |
| 68 | Notifications/sounds | Native + OS integration | planned | Attention indicators; optional OS notifications and sound where supported. |
| 69 | Diagnostics/resource monitoring | Native | planned | Runtime versions, process state, CPU/memory signals, errors, and local diagnostic export. |
| 70 | Provider usage/limits | Conditional | implemented | Display reported values; distinguish estimates and unavailable information. |
| 71 | Scheduled routines | Native with background execution | planned | Persist schedules and execute through a local supervisor or OS scheduler. |
| 72 | GitHub-triggered local polling | Native + integration | implemented | Poll with the user’s credentials; deduplicate events and handle rate limits. |
| 73 | CLI/JSON automation | Native | implemented | Stable commands, JSON results, NDJSON events, documented exit codes. |
| 74 | Local MCP control interface | Native | planned | Expose selected Narby operations through a local MCP server, subject to permissions. |

## Delivery sequence

1. Runtime feasibility and approved authentication paths.
2. Supervisor/IPC/storage and task workspaces.
3. Complete Codex, Claude, and Ollama workflows.
4. Daily conversations, context, files, scripts, checks and review.
5. Recovery, checkpoints and background execution.
6. GitHub, MCP, schedules, polling and stacked PRs.
7. Optional local companions and distribution.

Review/check results must become stale when their source state changes. Local schedules require a running machine and supervisor. Worktrees do not isolate ports, databases, or independent processes.
