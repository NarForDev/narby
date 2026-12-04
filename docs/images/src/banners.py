"""Hero banner and how-it-works diagram, in dark and light variants."""
import sys
from html import escape
from pathlib import Path

OUT = Path(sys.argv[1])
MONO = "ui-monospace, SFMono-Regular, 'SF Mono', Menlo, Consolas, 'Liberation Mono', monospace"
SANS = "-apple-system, BlinkMacSystemFont, 'Segoe UI', 'Helvetica Neue', Arial, sans-serif"

THEMES = {
    "dark": dict(bg1="#121119", bg2="#1d1a2e", card="#1a1926", card2="#22202f", edge="#34324a",
                 fg="#ececf4", sub="#a9a8c0", dim="#77768f", accent="#b8a0f5",
                 green="#9fd27f", yellow="#e8b96a", cyan="#78cdf2", red="#f2899f",
                 pill="#2a2740", term="#16161f", tfg="#d4d4e2", tdim="#71718a"),
    "light": dict(bg1="#fbfbfd", bg2="#eef0f7", card="#ffffff", card2="#f6f7fb", edge="#d9dce8",
                  fg="#1c1d29", sub="#4c4f63", dim="#7a7d90", accent="#6d4fd8",
                  green="#2f8a3e", yellow="#a8650b", cyan="#0b7fae", red="#c4314b",
                  pill="#ece8fb", term="#16161f", tfg="#d4d4e2", tdim="#71718a"),
}
CW = 8.4


def mono(x, y, text, fill, size=14, bold=False, cls=""):
    w = len(text) * CW * size / 14
    b = ' font-weight="700"' if bold else ""
    c = f' class="{cls}"' if cls else ""
    return (f'<text{c} x="{x:.1f}" y="{y:.1f}" fill="{fill}"{b} textLength="{w:.1f}" lengthAdjust="spacingAndGlyphs" '
            f'style="font-family:{MONO};font-size:{size}px;white-space:pre">{escape(text)}</text>')


def sans(x, y, text, fill, size, weight=400, anchor="start", spacing=0):
    ls = f";letter-spacing:{spacing}px" if spacing else ""
    return (f'<text x="{x}" y="{y}" fill="{fill}" text-anchor="{anchor}" '
            f'style="font-family:{SANS};font-size:{size}px;font-weight:{weight}{ls}">{escape(text)}</text>')


def frame(w, h, k, body, label, css=""):
    return f'''<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h}" viewBox="0 0 {w} {h}" role="img" aria-label="{escape(label)}">
<title>{escape(label)}</title>
<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="{k["bg1"]}"/><stop offset="1" stop-color="{k["bg2"]}"/></linearGradient>
<filter id="s" x="-10%" y="-10%" width="120%" height="140%"><feDropShadow dx="0" dy="8" stdDeviation="12" flood-color="#000" flood-opacity="0.28"/></filter></defs>
<style>{css}@media (prefers-reduced-motion: reduce){{*{{animation-play-state:paused!important}}}}</style>
<rect width="{w}" height="{h}" rx="18" fill="url(#g)"/>
{body}
</svg>
'''


def hero(theme):
    k = THEMES[theme]
    W, H = 1280, 440
    css = (
        "@keyframes pulse{0%,100%{opacity:1}50%{opacity:.25}}.pulse{animation:pulse 1.4s ease-in-out infinite}"
        # row 2: approval waiting, then running after you say yes, then finished
        "@keyframes ask{0%,38%{opacity:1}39%,100%{opacity:0}}.ask{animation:ask 9s linear infinite}"
        "@keyframes run{0%,38%{opacity:0}39%,72%{opacity:1}73%,100%{opacity:0}}.run{animation:run 9s linear infinite}"
        "@keyframes done{0%,72%{opacity:0}73%,100%{opacity:1}}.done{animation:done 9s linear infinite}"
        "@keyframes key{0%,30%{opacity:0}31%,39%{opacity:1}40%,100%{opacity:0}}.key{animation:key 9s linear infinite}"
    )
    b = []
    b.append(sans(72, 118, "NATIVE AGENTS, RUN BY YOU", k["accent"], 15, 700, spacing=3))
    b.append(sans(68, 212, "narby", k["fg"], 104, 800, spacing=-3))
    b.append(sans(72, 262, "Codex, Claude Code and local Ollama agents,", k["sub"], 22))
    b.append(sans(72, 292, "side by side in one terminal.", k["sub"], 22))
    x = 72
    for text, wpx in [("a worktree per task", 172), ("nothing runs without your yes", 262), ("local, no account", 160)]:
        b.append(f'<rect x="{x}" y="326" width="{wpx}" height="34" rx="17" fill="{k["pill"]}"/>')
        b.append(sans(x + wpx / 2, 348, text, k["accent"], 14, 600, anchor="middle"))
        x += wpx + 12

    # a sessions card, in the interface's own colours
    cx, cy, cw, ch = 724, 70, 500, 300
    b.append(f'<g filter="url(#s)"><rect x="{cx}" y="{cy}" width="{cw}" height="{ch}" rx="12" fill="{k["term"]}"/></g>')
    b.append(f'<rect x="{cx}" y="{cy}" width="{cw}" height="34" rx="12" fill="#1f1f2c"/><rect x="{cx}" y="{cy + 22}" width="{cw}" height="12" fill="#1f1f2c"/>')
    for i, c in enumerate(["#ff5f57", "#febc2e", "#28c840"]):
        b.append(f'<circle cx="{cx + 20 + i * 18}" cy="{cy + 17}" r="5.5" fill="{c}"/>')
    b.append(mono(cx + 185, cy + 22, "narby — invoice-api", "#71718a", 12))
    tx, ty = cx + 24, cy + 70
    b.append(mono(tx, ty, "Sessions", "#f0f0f7", 14, True))
    b.append(mono(tx, ty + 34, "Tasks", "#f0f0f7", 14, True))
    rows = [
        ("#4", "Rate limiter   ", "codex ", None),
        ("#3", "Quickstart docs", "claude", "flip"),
        ("#2", "Add CSV export ", "ollama", "ready"),
        ("#1", "Fix login      ", "codex ", "fixed"),
    ]
    G, Y, P, D, F = "#9fd27f", "#e8b96a", "#b8a0f5", "#71718a", "#d4d4e2"
    for i, (n, title, agent, kind) in enumerate(rows):
        y = ty + 64 + i * 30
        b.append(mono(tx + 40, y, n, F))
        b.append(mono(tx + 80, y, title, F))
        b.append(mono(tx + 228, y, agent, D))
        if kind is None:
            b.append(f'<g class="pulse">{mono(tx + 16, y, "●", P)}</g>')
            b.append(mono(tx + 296, y, "running", P))
        elif kind == "flip":
            b.append(f'<g class="ask">{mono(tx + 16, y, "?", Y)}{mono(tx + 296, y, "1 waiting for you", Y)}</g>')
            b.append(f'<g class="run"><g class="pulse">{mono(tx + 16, y, "●", P)}</g>{mono(tx + 296, y, "running", P)}</g>')
            b.append(f'<g class="done">{mono(tx + 16, y, "✓", G)}{mono(tx + 296, y, "turn completed", G)}</g>')
        elif kind == "ready":
            b.append(mono(tx + 16, y, "✓", G) + mono(tx + 296, y, "turn completed", G))
        else:
            b.append(mono(tx + 296, y, "idle", D))
    b.append(f'<g class="key">{mono(tx, ty + 210, "y", Y, 14, True)}{mono(tx + 16, ty + 210, "accepted · go test ./...", D)}</g>')
    return frame(W, H, k, "".join(b), "Narby: Codex, Claude Code and Ollama agents side by side in one terminal", css)


def diagram(theme):
    k = THEMES[theme]
    W, H = 1280, 520
    css = (
        "@keyframes flow{to{stroke-dashoffset:-28}}.flow{stroke-dasharray:8 6;animation:flow 1.1s linear infinite}"
        "@keyframes back{to{stroke-dashoffset:28}}.back{stroke-dasharray:3 6;animation:back 1.6s linear infinite}"
    )
    b = []

    def box(x, y, w, h, title, lines, color):
        out = [f'<g filter="url(#s)"><rect x="{x}" y="{y}" width="{w}" height="{h}" rx="14" fill="{k["card"]}" stroke="{k["edge"]}"/></g>',
               f'<rect x="{x}" y="{y + 14}" width="4" height="{h - 28}" rx="2" fill="{color}"/>',
               sans(x + 24, y + 36, title, k["fg"], 19, 700)]
        for i, line in enumerate(lines):
            out.append(sans(x + 24, y + 64 + i * 24, line, k["sub"], 15))
        return "".join(out)

    b.append(sans(64, 64, "HOW IT WORKS", k["accent"], 14, 700, spacing=3))
    b.append(box(64, 170, 270, 150, "You", ["narby — the interface", "narby <command> — scripts", "answer approvals, review diffs"], k["accent"]))
    b.append(box(430, 170, 290, 150, "Supervisor", ["one per user, on your machine", "keeps tasks, chats, approvals", "starts and stops agents"], k["cyan"]))
    tasks = [
        ("Task #1 · Codex", "narby/1-fix-login", k["green"]),
        ("Task #2 · Claude Code", "narby/2-csv-export", k["yellow"]),
        ("Task #3 · Ollama", "narby/3-rate-limiter", k["red"]),
    ]
    for i, (t, br, c) in enumerate(tasks):
        y = 96 + i * 120
        b.append(box(840, y, 376, 96, t, ["its own worktree on " + br], c))
        b.append(f'<path class="flow" d="M720 245 C 780 245, 780 {y + 48}, 840 {y + 48}" fill="none" stroke="{c}" stroke-width="2.2"/>')
    b.append(f'<path class="flow" d="M334 230 L430 230" fill="none" stroke="{k["accent"]}" stroke-width="2.2"/>')
    b.append(f'<path class="back" d="M430 270 L334 270" fill="none" stroke="{k["yellow"]}" stroke-width="2.2"/>')
    b.append(sans(382, 222, "messages", k["dim"], 12, anchor="middle"))
    b.append(sans(382, 292, "approvals", k["dim"], 12, anchor="middle"))
    b.append(sans(64, 450, "Your main checkout is never modified: each task edits only its own git worktree and branch.", k["sub"], 16))
    b.append(sans(64, 476, "Agents ask before leaving their sandbox, and nothing is pushed or merged until you say so.", k["sub"], 16))
    return frame(W, H, k, "".join(b), "How Narby works: you talk to a local supervisor, which runs each task's agent in its own worktree", css)


for theme in THEMES:
    (OUT / f"hero-{theme}.svg").write_text(hero(theme), encoding="utf-8")
    (OUT / f"how-it-works-{theme}.svg").write_text(diagram(theme), encoding="utf-8")
print("hero and diagram written")
