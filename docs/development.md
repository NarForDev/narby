# Development

## Prerequisites

- Go 1.26 or newer and Git.
- An interactive terminal for `narby` with no arguments (the TUI); command/JSON
  output works without one.
- Claude, Codex, Ollama, GitHub CLI, and ripgrep are optional discovery targets.
  No provider account, key, or running model is required for tests or the scaffold.

## Commands

```sh
go mod download
go mod verify
gofmt -w cmd internal
go vet ./...
go test ./...
go build -o bin/narby ./cmd/narby
```

Use `bin/narby.exe` as the build output on Windows. `go test -race ./...` is an
additional check where the race detector and required C toolchain are available.
CI performs that check on Linux. A cross-compile is not proof of runtime behavior.
The Linux job also fails if total statement coverage drops below 70%; check locally
with `go test -coverprofile=coverage.out ./...` and `go tool cover -func=coverage.out`.

Tests never start the real Codex: `internal/codex/codextest` re-executes the test
binary as a scripted app server. `TestSchemaMatchesCodex` checks Narby's messages
against a slice of Codex's generated protocol schema in
`internal/codex/testdata/schema`. After updating Codex, regenerate it with
`go test ./internal/codex -run Schema -update-schema` and review the diff.

For versioned builds:

```sh
go build -ldflags "-X main.version=0.1.0-dev" -o bin/narby ./cmd/narby
```

## Release builds

`.github/scripts/build-release.sh <version>` cross-compiles Windows, Linux and
macOS binaries for amd64 and arm64 into `dist/` (CGO disabled; the SQLite
driver is pure Go), stamps the version, and writes `dist/SHA256SUMS`. Run it
from the repository root with Bash; `sha256sum -c SHA256SUMS` in `dist/`
checks the result.

The **Release build** workflow runs it when a `v*` tag is pushed (the version is
the tag without its `v`), or on demand from the Actions tab as a dry run
versioned `0.0.0-dryrun.<commit>`. It runs the tests first, checks that the
Linux binary reports the stamped version, and keeps the files as a workflow
artifact for 14 days. It does not publish a GitHub release or sign binaries;
publishing remains a deliberate manual step. A cross-compiled binary is not
proof that it runs on that platform.

## Repository ownership

- `cmd/narby`: executable entry point and process exit behavior.
- `internal/cli`: command contracts, argument validation and output formats.
- `internal/tui`: terminal navigation and rendering.
- `internal/runtimecheck`: nonexecuting PATH discovery.
- `internal/roadmap`: embedded product catalog and searching.
- `internal/supervisor`: the request layer behind every client: request
  validation and task rules for every supervisor method, wiring of the
  providers, git, checks, scripts and GitHub, plus its own lifecycle, instance
  lock, launch and stop.
- `internal/agent`: sessions, chats, turns, stored events, approvals and
  followers for every provider, and the Codex, Claude Code and Ollama adapters.
- `internal/codex` (+ `codextest`): the Codex app-server JSON-RPC client, and a
  scripted fake app-server for tests.
- `internal/claude` (+ `claudetest`): running `claude -p`, its stream and its
  approval bridge (a loopback MCP permission-prompt server), and a
  scripted fake for tests.
- `internal/ollama`: the Ollama HTTP client.
- `internal/github` (+ `ghtest`): running the `gh` CLI, and a scripted fake `gh`.
- `internal/checks`: running a check in a worktree with time and output limits.
- `internal/transcript`: decoding, formatting, cleaning and redacting events.
- `internal/ipc`: local socket protocol, handshake, client and server.
- `internal/store`: SQLite database, migrations and queries.
- `internal/proc`: owned process trees that cannot outlive their owner.
- `internal/git`: running git safely (no shell, no prompts, bounded, killable).
- `internal/workspace`: task worktree lifecycle and crash reconciliation.
- `internal/config`: shared `.narby/config.json` and machine-local repository settings.
- `internal/scripts`: running project scripts (setup, cleanup, named commands).
- `docs`: approved direction, planned implementation, and developer guidance.

The machine-readable source of feature definitions is
`internal/roadmap/features.json`. Generate or update the Markdown table in
`docs/roadmap.md` from that catalog when a feature changes;
`TestRoadmapTableMatchesCatalog` fails, printing the expected rows, when they
differ. Do not mark a feature implemented until its documented acceptance
checks pass.

## Test boundaries

Tests use temporary directories and controlled PATH values. They must not inspect
real credentials, make inference requests, post to GitHub, or alter real repos.
Test observable command output/errors and session transitions rather than framework
internals. Add protocol fixtures and temporary-Git integration tests with their
owning milestones.

CI uses pinned action commits, read-only permissions, Go version from go.mod, module
verification, formatting, vet, tests, and builds on Linux/Windows/macOS. It runs
on pushes to every branch and on pull requests.

## Scope

No package scaffold for unimplemented domains, no global service locator, no
unneeded dependencies. Changes to provider policy, public licensing, distribution,
autoupdates, and repository visibility require explicit decisions.
