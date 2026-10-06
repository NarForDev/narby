# Terminal interface design

The current interface exposes the foundation and a searchable product roadmap.
It does not display fake connected accounts, simulated tasks, or invented usage.

## Navigation

- `suki` opens the TUI only when input and output are terminals; otherwise help.
- `suki ui` fails clearly without an interactive terminal.
- Tab switches foundation/roadmap when not entering a filter.
- `/` enters roadmap filtering. Normal typed characters, including `q`, belong to
  the active filter. Ctrl+C always exits.
- A small-terminal fallback replaces an unusable layout.
- Colors are presentation only. Structured output contains no terminal styling.

## Future views

Projects, backlog, tasks, conversations, attention, files, changes, checks, logs,
and settings are proposed views. They will be added with working backend behavior.
The attention queue must clearly distinguish approvals, user questions, failures,
and review-ready work. Read-only and mutating actions must be distinguishable.

Keep selected rows stable during streaming updates. Preserve scrollback unless the
user opts into following output. Never block rendering on filesystem/network work.
Sanitize untrusted terminal control sequences in ordinary text/log views.

Editor and media handoffs must show which workspace/file they open. Do not require
embedded editors, image protocols, or a browser for core task operation.
