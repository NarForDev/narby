# Narby contributor instructions

Read README.md and docs/architecture.md before changing application behavior.
Read design.md before changing the terminal interface.

## Workflow

- Inspect existing code and applicable instructions before proposing changes.
- Explain the problem, assumptions, smallest viable solution, and genuine
  alternatives for nontrivial work. Identify affected files, risks, and checks.
- Obtain explicit approval before modifying the repository, adding dependencies,
  committing, or pushing unless the current request already authorizes that action.
- The exact keyword `narbypass` bypasses this additional approval/proposal workflow
  for that request, but not platform permissions or safety restrictions.
- Do not perform destructive operations or overwrite user changes without approval.
- Do not make the GitHub repository public without explicit authorization.

## Engineering

- Follow the Karpathy guidelines: expose assumptions, choose the smallest correct
  implementation, keep changes scoped, and define observable success criteria.
- Prefer Go's standard library when adequate. Explain dependency cost before adding it.
- Use clear feature/runtime package ownership. Avoid speculative abstractions,
  empty architecture folders, generic dumping-ground packages, and unrelated cleanup.
- Keep CLI/TUI rendering separate from execution. Future mutations must use the
  supervisor's common permission and workspace coordination boundary.
- Never mislabel executable detection as authentication or connectivity.
- Keep planned features visibly planned until their acceptance checks pass.
- Treat provider integration and authorization as separate concerns. Use supported,
  approved authentication paths; never scrape credentials or bypass provider policy.
- Do not print secrets or expose them in exports, command arguments, or test fixtures.
- Use meaningful tests for behavior and failure paths. Run gofmt, go vet, the full
  test suite, and a build before claiming verification. Report unrun checks honestly.
- Tests must not make live inference requests, post to GitHub, or mutate real repos.
