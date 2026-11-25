# First engineering milestone: runtime feasibility

**Completed.** This was the proposal that followed the foundation scaffold;
the work it led to is described in the [Phase 1](phase-1-design.md),
[Phase 2](phase-2-design.md) and [Phase 3](phase-3-design.md) designs, and
what is implemented now is recorded in the [catalog](roadmap.md). It is kept
for its probe rules, which still apply, and is not permission to call live
providers.

## Experiments

1. Codex: run a permitted authenticated turn in a disposable checkout through
   app server. Verify streaming, approval denial, interruption, and native resume.
2. Claude: validate structured CLI streaming and its MCP permission-prompt bridge.
   Verify the documented unapprovable cases, timeouts, interruption, and resume.
3. Ollama: complete one local model/tool/result cycle with strict local-only setup,
   bounded output, malformed arguments, and cancellation.
4. Windows process control: run and stop a long-lived child tree; verify no orphaned
   writer remains. Evaluate ConPTY and Job Object compatibility with real runtimes.
5. Local persistence/IPC: evaluate SQLite packaging and a user-restricted pipe with
   version handshake and simultaneous-start protection.

## Acceptance

Record runtime versions, supported authentication, exact outcomes, limitations,
and required dependencies. A printed answer does not prove tools or permissions.
No scraping tokens, bypassing policy, disabling approvals, or replaying uncertain
mutations. Do not run against a real user's repository during these probes.

## Build order after feasibility

1. Supervisor/IPC/storage and diagnostics.
2. Task/worktree lifecycle and goals.
3. One complete Codex workflow.
4. Claude and Ollama workflows with capability-aware presets.
5. Conversations/context/navigation/review/checks.
6. Recovery/checkpoints/background execution.
7. GitHub/MCP/routines/stacked PRs.
8. Optional local speech/media/diagram companions and distribution.

Each increment requires a concrete reviewed scope and appropriate acceptance checks.
