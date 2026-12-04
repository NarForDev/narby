package supervisor

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/NarForDev/narby/internal/git"
	"github.com/NarForDev/narby/internal/ipc"
)

// maxAttachedFile is how much of a file is read to pick lines from.
const maxAttachedFile = 4 << 20

type attachParams struct {
	Task  int64  `json:"task"`
	Path  string `json:"path"`  // relative to the worktree's root, or absolute inside it
	Start int    `json:"start"` // first line, from 1; 0 for the whole file
	End   int    `json:"end"`   // last line; 0 for the end of the file
}

// Attachment is text from a file in a task's worktree, to inline in a
// message. Start and End are the lines it holds.
type Attachment struct {
	Path  string `json:"path"` // relative to the worktree's root, with forward slashes
	Start int    `json:"start"`
	End   int    `json:"end"`
	Lines int    `json:"lines"` // in the whole file
	Text  string `json:"text"`
}

func (s *supervisor) attachmentHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"attachment.read": with(s.readAttachment),
	}
}

// readAttachment reads a text file, or some of its lines, from the task's
// worktree. Symbolic links are followed only if they stay inside it.
func (s *supervisor) readAttachment(p attachParams) (any, error) {
	if p.Start < 0 || p.End < 0 || (p.End != 0 && p.End < p.Start) {
		return nil, badRequest("invalid line range %d-%d", p.Start, p.End)
	}
	_, w, err := s.worktree(p.Task)
	if err != nil {
		return nil, err
	}
	rel, ok := worktreeRel(w.Path, p.Path)
	if !ok && !filepath.IsAbs(p.Path) && strings.Contains(p.Path, ":") {
		return nil, badRequest("%s is not a file path; a line range is <file>:<line> or <file>:<start>-<end>", p.Path)
	}
	if !ok {
		return nil, badRequest("%s is outside task %d's worktree", p.Path, p.Task)
	}
	if git.GitPath(filepath.ToSlash(rel)) {
		return nil, badRequest("%s is in .git, or a name Windows may open as .git; it cannot be attached", p.Path)
	}
	// os.Root refuses links, Windows junctions included, that lead out of
	// the worktree, at the moment of opening; filepath.EvalSymlinks does not
	// follow junctions.
	root, err := os.OpenRoot(w.Path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ipc.Errorf("not_found", "%s does not exist in task %d's worktree", p.Path, p.Task)
	}
	if err != nil {
		return nil, badRequest("%s cannot be read inside task %d's worktree: %v", p.Path, p.Task, err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, badRequest("%s is not a file", p.Path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAttachedFile+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxAttachedFile {
		return nil, badRequest("%s is larger than %d MiB", p.Path, maxAttachedFile>>20)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return nil, badRequest("%s is not a text file", p.Path)
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1] // the file ends with a newline
	}
	a := Attachment{Path: filepath.ToSlash(rel), Start: max(p.Start, 1), End: p.End, Lines: len(lines)}
	if a.End == 0 || a.End > len(lines) {
		a.End = len(lines)
	}
	if a.Start > a.End && len(lines) > 0 {
		return nil, badRequest("%s has %d lines", p.Path, len(lines))
	}
	if len(lines) > 0 {
		a.Text = strings.Join(lines[a.Start-1:a.End], "")
	}
	if len(a.Text) > maxPrompt {
		return nil, badRequest("%s is %d bytes; a message holds at most %d. Attach a line range: %s:<start>-<end>", p.Path, len(a.Text), maxPrompt, p.Path)
	}
	return a, nil
}

// worktreeRel returns path, relative to the worktree or absolute, as a local
// path relative to it. It reports false for a path that leaves it by name;
// links are left for os.Root to refuse.
func worktreeRel(worktree, path string) (string, bool) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(worktree, path)
	}
	for _, base := range []string{worktree, evalOrSelf(worktree)} {
		if rel, err := filepath.Rel(base, path); err == nil && filepath.IsLocal(rel) {
			return rel, true
		}
	}
	return "", false
}

func evalOrSelf(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}
