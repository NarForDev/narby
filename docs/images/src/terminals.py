"""Generates the animated README images in docs/images.

Terminal windows draw every run of text with a fixed textLength, so columns
line up in whatever monospace font the viewer has. Animations are plain CSS
keyframes (opacity and transform), which GitHub's image proxy keeps.
"""
import sys
from html import escape
from pathlib import Path

OUT = Path(sys.argv[1])

MONO = "ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace"
SANS = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Helvetica Neue', Arial, sans-serif"

# Terminal palette, taken from the interface screenshots.
C = {
    "fg": "#d4d4e2", "bold": "#f0f0f7", "dim": "#71718a", "purple": "#b8a0f5",
    "yellow": "#e8b96a", "green": "#9fd27f", "red": "#f2899f", "cyan": "#78cdf2",
    "bg": "#16161f", "bar": "#1f1f2c", "edge": "#2e2e40", "frame": "#555570",
}

CW, LH, FS = 8.4, 22, 14  # cell width, line height, font size
PADX, TOP = 22, 38        # inner padding, title bar height


class Term:
    def __init__(self, name, cols, rows, cycle, title="narby — invoice-api"):
        self.name, self.cols, self.rows, self.T, self.title = name, cols, rows, cycle, title
        self.w = int(PADX * 2 + cols * CW)
        self.h = int(TOP + 16 + rows * LH + 12)
        self.css, self.body, self.n = [], [], 0

    def x(self, col):
        return PADX + col * CW

    def y(self, row):  # text baseline of a row
        return TOP + 16 + row * LH + 15

    def pct(self, t):
        return f"{max(0.0, min(100.0, t / self.T * 100)):.3f}%"

    def show(self, on, off=None):
        """A class whose element is visible from on to off (seconds)."""
        self.n += 1
        k = f"a{self.n}"
        end = self.T - 0.5 if off is None else off
        frames = [f"0%{{opacity:0}}"]
        if on > 0:
            frames.append(f"{self.pct(on)}{{opacity:0}}")
        frames.append(f"{self.pct(on + 0.02)}{{opacity:1}}")
        frames.append(f"{self.pct(end)}{{opacity:1}}")
        frames.append(f"{self.pct(end + 0.02)}{{opacity:0}}")
        frames.append("100%{opacity:0}")
        self.css.append(f"@keyframes {k}{{{''.join(frames)}}}.{k}{{opacity:0;animation:{k} {self.T}s linear infinite}}")
        return k

    def segs(self, row, col, segs):
        """Text runs: [(text, colour, bold)], starting at col."""
        out = []
        for text, color, *rest in segs:
            bold = rest and rest[0]
            body = text.strip(" ")
            at = col + len(text) - len(text.lstrip(" "))
            if body:
                w = ' font-weight="700"' if bold else ""
                out.append(
                    f'<text x="{self.x(at):.1f}" y="{self.y(row)}" fill="{C[color]}"{w} '
                    f'textLength="{len(body) * CW:.1f}" lengthAdjust="spacingAndGlyphs">{escape(body)}</text>'
                )
            col += len(text)
        return "".join(out)

    def line(self, row, segs, on=0, off=None, col=0):
        if isinstance(segs, str):
            segs = [(segs, "fg")]
        if col == "right":
            col = self.cols - sum(len(s[0]) for s in segs)
        k = self.show(on, off)
        self.body.append(f'<g class="{k}">{self.segs(row, col, segs)}</g>')

    def typed(self, row, segs, on, speed=0.045, off=None, col=0, cursor=True):
        """Text that is typed out from on; returns when typing ends."""
        if isinstance(segs, str):
            segs = [(segs, "fg")]
        n = sum(len(s[0]) for s in segs)
        done = on + n * speed
        k = self.show(on, off)
        self.n += 1
        m = f"a{self.n}"
        x0, wide = self.x(col), n * CW
        end = self.T - 0.5 if off is None else off
        self.css.append(
            f"@keyframes {m}{{0%{{transform:translateX(0)}}{self.pct(on)}{{transform:translateX(0);animation-timing-function:steps({n},end)}}"
            f"{self.pct(done)}{{transform:translateX({wide:.1f}px)}}100%{{transform:translateX({wide:.1f}px)}}}}"
            f".{m}{{animation:{m} {self.T}s linear infinite}}"
        )
        cur = ""
        if cursor:
            c = self.show(on, min(end, done + 0.9))
            cur = f'<rect class="{c}" x="{x0:.1f}" y="{self.y(row) - 13}" width="{CW:.1f}" height="17" fill="{C["fg"]}"/>'
        self.body.append(
            f'<g class="{k}">{self.segs(row, col, segs)}'
            f'<g class="{m}"><rect x="{x0:.1f}" y="{self.y(row) - 16}" width="{wide + CW * 2:.1f}" height="{LH}" fill="{C["bg"]}"/>{cur}</g></g>'
        )
        return done

    def raw(self, svg, on=0, off=None):
        k = self.show(on, off)
        self.body.append(f'<g class="{k}">{svg}</g>')

    def box(self, row, nrows, col=0, cols=None, color="frame"):
        """A rounded frame around rows row..row+nrows-1."""
        cols = self.cols if cols is None else cols
        x, y = self.x(col) - 4, TOP + 16 + row * LH - 3
        return f'<rect x="{x:.1f}" y="{y}" width="{cols * CW + 8:.1f}" height="{nrows * LH + 6}" rx="5" fill="none" stroke="{C[color]}" stroke-width="1.4"/>'

    def rule(self, row):
        y = TOP + 16 + (row + 1) * LH - 1
        return f'<line x1="{self.x(0)}" y1="{y}" x2="{self.x(self.cols)}" y2="{y}" stroke="{C["frame"]}" stroke-width="1.4"/>'

    def svg(self):
        m = 18  # margin for the shadow
        W, H = self.w + 2 * m, self.h + 2 * m
        dots = "".join(
            f'<circle cx="{m + 22 + i * 20}" cy="{m + 19}" r="6" fill="{c}"/>'
            for i, c in enumerate(["#ff5f57", "#febc2e", "#28c840"])
        )
        return f'''<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{H}" viewBox="0 0 {W} {H}" role="img" aria-label="{escape(self.name)}">
<title>{escape(self.name)}</title>
<defs>
<filter id="s" x="-10%" y="-10%" width="120%" height="130%"><feDropShadow dx="0" dy="6" stdDeviation="8" flood-color="#000" flood-opacity="0.35"/></filter>
<clipPath id="w"><rect x="0" y="0" width="{self.w}" height="{self.h}" rx="12"/></clipPath>
</defs>
<style>text{{font-family:{MONO};font-size:{FS}px;white-space:pre}}{''.join(self.css)}
@media (prefers-reduced-motion: reduce){{*{{animation-play-state:paused!important}}}}</style>
<rect x="{m}" y="{m}" width="{self.w}" height="{self.h}" rx="12" fill="{C["bg"]}" stroke="{C["edge"]}" filter="url(#s)"/>
<g transform="translate({m} {m})" clip-path="url(#w)">
<rect width="{self.w}" height="{TOP}" fill="{C["bar"]}"/>
<text x="{self.w / 2:.1f}" y="24" text-anchor="middle" fill="{C["dim"]}" style="font-size:13px">{escape(self.title)}</text>
{''.join(self.body)}
</g>
{dots}
</svg>
'''

    def write(self, file):
        (OUT / file).write_text(self.svg(), encoding="utf-8")


def P(t):  # a shell prompt
    return [("$ ", "green", True), (t, "bold")]


# 1. Install and check -------------------------------------------------------
t = Term("Installing Narby and running narby doctor", 84, 13, 13, title="~/code")
d = t.typed(0, P("go install github.com/NarForDev/narby/cmd/narby@latest"), 0.6, speed=0.035)
d += 0.4
t.line(1, [("go: downloading github.com/NarForDev/narby v0.1.0", "dim")], d)
d += 1.0
t.line(2, P(""), d, off=d + 0.4)
d = t.typed(2, P("narby doctor"), d + 0.4, speed=0.07)
d += 0.5
rows = [
    ("RUNTIME  INSTALLED  PATH", "fg"),
    ("git      true       /usr/bin/git", "fg"),
    ("codex    true       /usr/local/bin/codex", "fg"),
    ("claude   true       /usr/local/bin/claude", "fg"),
    ("ollama   true       /usr/local/bin/ollama", "fg"),
    ("gh       true       /usr/local/bin/gh", "fg"),
    ("rg       false", "fg"),
]
for i, (s, c) in enumerate(rows):
    t.line(3 + i, [(s, c)], d + i * 0.08)
d += 0.8
t.line(11, [("Availability only. Authentication and server connectivity were not checked.", "fg")], d)
t.line(12, [("Supervisor: not running", "fg")], d + 0.3)
t.write("step-install.svg")

# 2. Register the repository and open the interface --------------------------
t = Term("Registering a repository and opening Narby", 84, 15, 12, title="~/code/invoice-api")
tui = 0.6 + 16 * 0.07 + 0.5 + 0.7 + 5 * 0.12 + 0.6
d = t.typed(0, P("narby repo add ."), 0.6, speed=0.07, off=tui - 0.05)
d += 0.5
t.line(1, "Registered repo 1: invoice-api (/home/you/code/invoice-api)", d, off=tui - 0.05)
d += 0.7
t.line(2, P(""), d - 0.3, off=d)
d = t.typed(2, P("narby"), d, speed=0.12, off=tui - 0.05)
d += 0.6
# the interface takes over the screen
tui = d
t.line(0, [("New chat in invoice-api", "bold", True)], tui)
t.raw(t.rule(0), tui)
t.line(2, [("Type a message to start a task in invoice-api, / for commands, or Ctrl+O to open one.", "dim")], tui + 0.25)
t.raw(t.box(12, 1), tui)
t.line(12, [("> ", "bold"), ("message the agent, or / for commands", "dim")], tui, col=1)
t.line(14, [("Ctrl+T new · Ctrl+O sessions · Ctrl+P palette", "dim")], tui, col="right")
t.write("step-open.svg")

# 3. Start a task: the whole first turn --------------------------------------
MSG = "Add CSV export"
BR = "narby/1-add-csv-export"
t = Term("Starting a task by typing a message", 104, 25, 26)
R_IN, R_ST = 22, 24
# header: new chat, then running, then idle
yes = 4.6
t.line(0, [("New chat in invoice-api", "bold", True)], 0, off=yes)
t.line(0, [(MSG + " · running", "bold", True)], yes, off=20.2)
t.line(0, [(MSG + " · idle", "bold", True)], 20.2)
t.raw(t.rule(0))
t.line(2, [("Type a message to start a task in invoice-api, / for commands, or Ctrl+O to open one.", "dim")], 0, off=yes)
t.raw(t.box(R_IN, 1))
t.line(R_IN, [("> ", "bold"), ("message the agent, or / for commands", "dim")], 0, off=0.8, col=1)
t.line(R_IN, [("> ", "bold")], 0.8, off=yes, col=1)
typed = t.typed(R_IN, [(MSG, "fg")], 0.8, speed=0.05, off=yes, col=3)
t.line(R_IN, [("> ", "bold"), ("message the agent, or / for commands", "dim")], yes, col=1)
# the confirmation above the input
t.line(R_IN - 2, [("? Start a task in invoice-api with this message? It creates a worktree and branch.", "yellow")], typed + 0.5, off=yes)
t.line(R_IN - 1, [("  Enter or y start · n or Esc edit the message", "dim")], typed + 0.5, off=yes)
t.line(R_ST, [("Ctrl+T new · Ctrl+O sessions · Ctrl+P palette", "dim")], 0, off=yes, col="right")
t.line(R_ST, [("codex", "cyan"), (", its defaults · " + BR, "dim")], yes)
t.line(R_ST, [("Enter steer · Tab queue · Esc stop", "dim")], yes, off=20.2, col="right")
t.line(R_ST, [("Ctrl+T new · Ctrl+O sessions · Ctrl+P palette", "dim")], 20.2, col="right")
# the turn
d = yes + 0.3
script = [
    ([("› " + MSG, "bold", True)], 0.0),
    ([("! The task brief (its goal, progress notes and repository memory) was added to the agent's instructions.", "yellow")], 0.5),
    ([("· Reports are served by List in reports/handler.go; add a format switch there.  (Ctrl+R)", "dim")], 1.2),
    ([("$ ", "fg"), ('rg -n "func List" reports/', "fg")], 2.0),
    ([("  exit 0", "fg")], 2.4),
    ([("  │ reports/handler.go:9:func List(w http.ResponseWriter, r *http.Request) {", "fg")], 2.5),
    ([("  ✎ reports/handler.go (update)", "fg")], 3.6),
    ([("  ✎ reports/csv_test.go (add)", "fg")], 4.2),
    ([("$ ", "fg"), ("go test ./reports/...", "fg")], 5.0),
    ([("? The agent asks to run: go test ./reports/...", "yellow")], 5.4),
    ([("  because: run the tests", "fg")], 5.5),
    ([("  approval 1 accepted", "fg")], 8.4),
    ([("  exit 0 in 1.2s", "fg")], 9.4),
    ([("  │ ok      invoice-api/reports    1.204s", "fg")], 9.5),
    ([("List now writes CSV for ?format=csv: a header row, then one line per report row.", "purple")], 10.6),
    ([("Tests pass.", "purple")], 11.2),
    ([("  9840 tokens in (6200 cached), 1420 out", "fg")], 11.6),
    ([("✓ turn completed", "green")], 11.9),
]
for i, (segs, at) in enumerate(script):
    t.line(2 + i, segs, d + at)
# activity and the approval prompt above the input
t.line(R_IN - 1, [("⠋ running a command · 2s", "dim")], d + 2.0, off=d + 5.4)
ask = d + 5.6
t.line(R_IN - 2, [("? approval waiting: go test ./reports/...", "yellow")], ask, off=d + 8.4)
t.line(R_IN - 1, [("  y accept · n decline · c cancel turn · Tab back to typing", "dim")], ask, off=d + 8.4)
t.line(R_IN - 1, [("⠴ running a command · 6s", "dim")], d + 8.4, off=d + 10.4)
t.line(R_IN - 1, [("⠦ writing · 7s", "dim")], d + 10.4, off=d + 11.9)
t.write("step-start.svg")

# 4. Ship: commit, push and open a pull request from the tab -----------------
t = Term("Committing, pushing and opening a pull request with slash commands", 104, 26, 22)
R_IN, R_ST = 23, 25
t.line(0, [(MSG + " · idle", "bold", True)])
t.raw(t.rule(0))
t.line(1, [("✓ turn completed", "green")])
t.raw(t.box(R_IN, 1))
t.line(R_ST, [("codex", "cyan"), (", its defaults · " + BR, "dim")])
t.line(R_ST, [("Ctrl+T new · Ctrl+O sessions · Ctrl+P palette", "dim")], col="right")


def command(text, at, outputs, row, gap=0.08):
    """Types /text into the input, sends it, then prints its output."""
    t.line(R_IN, [("> ", "bold")], at, off=at + 0.01 + len(text) * 0.05 + 0.6, col=1)
    done = t.typed(R_IN, [(text, "fg")], at, speed=0.05, off=at + len(text) * 0.05 + 0.6, col=3)
    sent = done + 0.6
    t.line(row, [("⌘ " + text, "bold", True)], sent)
    for i, o in enumerate(outputs):
        segs = o if isinstance(o, list) else [("│ " + o, "fg")]
        t.line(row + 1 + i, segs, sent + 0.5 + i * gap)
    return sent + 0.5 + len(outputs) * gap


placeholder_until = []
a = 0.8
e = command('/commit -m "Add CSV export" --all', a, [
    "Committed 2f1f1758e536 on " + BR + ": 2 file(s)",
], 3)
b = e + 1.2
e = command("/pr create --push --draft", b, [
    BR + " is a new branch on origin.",
    "1 commit(s) to push from " + BR + " (2f1f1758e536):",
    "  2f1f1758e536 Add CSV export",
    "Pushed " + BR + " to origin at 2f1f1758e536",
    "Draft pull request in you/invoice-api: " + BR + " into main (1 commit(s), at 2f1f1758e536)",
    "Title: Add CSV export",
    "  ## Commits",
    "  - 2f1f1758e536 `Add CSV export`",
    "  ## Changes",
    "  2 file(s) changed, +22 -1",
    "  ## Checks",
    "  - test: passed",
], 6, gap=0.12)
t.line(19, [("│ ", "fg"), ("Opened pull request #12: https://github.com/you/invoice-api/pull/12", "green")], e + 1.0)
# placeholder whenever nothing is being typed
t.line(R_IN, [("> ", "bold"), ("message the agent, or / for commands", "dim")], 0, off=a, col=1)
t.line(R_IN, [("> ", "bold"), ("message the agent, or / for commands", "dim")], a + 34 * 0.05 + 0.6, off=b, col=1)
t.line(R_IN, [("> ", "bold"), ("message the agent, or / for commands", "dim")], b + 25 * 0.05 + 0.6, col=1)
t.write("step-ship.svg")

# 5. Scripting the same commands ---------------------------------------------
t = Term("Driving Narby from a shell script", 90, 16, 16, title="~/code/invoice-api")
d = t.typed(0, P("narby task list"), 0.6, speed=0.06)
d += 0.4
t.line(1, [("ID  REPO         STATE   WORKSPACE  PRIORITY  TITLE", "fg")], d)
t.line(2, "1   invoice-api  active  ready      -         " + MSG, d + 0.1)
d += 1.0
t.line(3, P(""), d, off=d + 0.3)
d = t.typed(3, P("narby diff 1 --stat"), d + 0.3, speed=0.06)
d += 0.4
t.line(4, [(" reports/csv_test.go ", "fg"), ("|", "fg"), (" +5 -0", "fg")], d)
t.line(5, [(" reports/handler.go  ", "fg"), ("|", "fg"), (" +17 -1", "fg")], d + 0.08)
t.line(6, [("2 files changed, +22 -1 on " + BR + " since 63e338992a4a", "fg")], d + 0.16)
d += 1.0
t.line(7, P(""), d, off=d + 0.3)
d = t.typed(7, P("narby chat 1 \"also cover an empty report\" --json | jq -r .type"), d + 0.3, speed=0.035)
d += 0.6
for i, ev in enumerate(["turn.started", "notice", "command.started", "command", "file_change", "message", "usage", "turn.completed"]):
    t.line(8 + i, [(ev, "purple")], d + i * 0.45)
t.write("step-script.svg")
print("terminals written")
