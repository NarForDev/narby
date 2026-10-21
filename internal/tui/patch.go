package tui

import (
	"strconv"
	"strings"
)

// patchFile is one file's part of a unified diff, as `git diff` writes it
// without renames or color.
type patchFile struct {
	path   string
	binary bool
	lines  []patchLine
}

// patchLine is a line of a file's patch: a hunk header ('@'), an added
// ('+'), removed ('-') or unchanged (' ') line, or a "\ No newline" note
// ('\\'). Old and new are its line numbers in the old and new file, 0 where
// it has none.
type patchLine struct {
	kind     byte
	text     string
	old, new int
}

// parsePatch splits a unified diff into files. Lines before a file's first
// hunk (index, mode and ---/+++ lines) only name it; a file with no hunks,
// such as a binary one, has no lines.
func parsePatch(patch string) []patchFile {
	var files []patchFile
	var f *patchFile
	old, new := 0, 0
	inHunk := false
	for _, l := range strings.Split(strings.TrimSuffix(patch, "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			files = append(files, patchFile{path: headerPath(l)})
			f, inHunk = &files[len(files)-1], false
		case f == nil:
		case strings.HasPrefix(l, "@@"):
			inHunk = true
			old, new = hunkStart(l)
			f.lines = append(f.lines, patchLine{kind: '@', text: l})
		case !inHunk:
			switch {
			case strings.HasPrefix(l, "+++ ") && l != "+++ /dev/null":
				f.path = sidePath(l[4:], "b/")
			case strings.HasPrefix(l, "--- ") && l != "--- /dev/null" && f.path == "":
				f.path = sidePath(l[4:], "a/")
			case strings.HasPrefix(l, "Binary files "):
				f.binary = true
			}
		case l == "":
			// An empty context line some tools write without its space.
			f.lines = append(f.lines, patchLine{kind: ' ', old: old, new: new})
			old, new = old+1, new+1
		default:
			pl := patchLine{kind: l[0], text: l[1:]}
			switch l[0] {
			case '+':
				pl.new, new = new, new+1
			case '-':
				pl.old, old = old, old+1
			case ' ':
				pl.old, pl.new, old, new = old, new, old+1, new+1
			case '\\':
			default: // not part of a hunk after all
				inHunk = false
				continue
			}
			f.lines = append(f.lines, pl)
		}
	}
	return files
}

// hunkStart reads the old and new start lines of "@@ -a,b +c,d @@".
func hunkStart(header string) (old, new int) {
	fields := strings.Fields(header)
	for _, f := range fields[1:] {
		n, _, _ := strings.Cut(f[min(1, len(f)):], ",")
		v, err := strconv.Atoi(n)
		if err != nil {
			continue
		}
		switch f[0] {
		case '-':
			old = v
		case '+':
			new = v
		}
	}
	return old, new
}

// headerPath is the new path in "diff --git a/x b/x", where it is not quoted.
func headerPath(header string) string {
	rest := strings.TrimPrefix(header, "diff --git ")
	if strings.HasPrefix(rest, `"`) {
		return "" // quoted: the ---/+++ lines name it
	}
	if i := strings.LastIndex(rest, " b/"); i >= 0 {
		return rest[i+3:]
	}
	return ""
}

// sidePath is the path on a ---/+++ line, unquoted, without its a/ or b/.
func sidePath(p, prefix string) string {
	if strings.HasPrefix(p, `"`) {
		if u, err := strconv.Unquote(p); err == nil {
			p = u
		}
	}
	return strings.TrimPrefix(p, prefix)
}
