package config

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/NarForDev/narby/internal/git"
)

const maxCopy = 100

// checkCopy validates the patterns of files to copy into worktrees. Each is
// a slash-separated path or glob (path.Match syntax, one directory level per
// *) relative to the repository: not absolute, without "." or ".." steps,
// and with no step that is, or that Windows may open as, .git.
func checkCopy(patterns []string) error {
	if len(patterns) > maxCopy {
		return fmt.Errorf("copy: at most %d entries", maxCopy)
	}
	for _, p := range patterns {
		if err := checkCopyPattern(p); err != nil {
			return fmt.Errorf("copy: %q: %w", p, err)
		}
	}
	return nil
}

func checkCopyPattern(p string) error {
	switch {
	case p == "" || len(p) > maxArg || strings.ContainsRune(p, 0):
		return fmt.Errorf("must be 1 to %d bytes, without NUL", maxArg)
	case strings.Contains(p, `\`):
		return fmt.Errorf(`use "/" to separate directories`)
	case strings.HasPrefix(p, "/") || len(p) > 1 && p[1] == ':':
		return fmt.Errorf("must be relative to the repository")
	case !fs.ValidPath(p):
		return fmt.Errorf(`must not contain "." or ".." steps, empty steps or a trailing "/"`)
	}
	if git.GitPath(p) {
		return fmt.Errorf(`must not be in .git or a name Windows opens as .git (such as ".git." or GIT~1)`)
	}
	if _, err := path.Match(p, ""); err != nil {
		return fmt.Errorf("invalid glob")
	}
	return nil
}
