package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// RemoteTimeout bounds a fetch or push, which wait on the network.
const RemoteTimeout = 5 * time.Minute

// Change is a changed path and git's one-letter status for it: M modified,
// A added, D deleted, R renamed, C copied, T type changed, U unmerged.
type Change struct {
	Path   string `json:"path"`
	Status string `json:"status"`
}

// Status is a worktree's branch and changes, as `git status` sees them.
type Status struct {
	Branch     string   `json:"branch"` // "" when HEAD is detached
	Head       string   `json:"head"`   // "" before the first commit
	Staged     []Change `json:"staged"`
	Unstaged   []Change `json:"unstaged"`
	Untracked  []string `json:"untracked"`
	Conflicted []string `json:"conflicted"`
	// Operation is an unfinished merge, rebase, cherry-pick or revert; "" if none.
	Operation string `json:"operation"`
}

// Clean reports whether nothing is staged, modified, untracked or conflicted.
func (s Status) Clean() bool {
	return len(s.Staged)+len(s.Unstaged)+len(s.Untracked)+len(s.Conflicted) == 0
}

// WorktreeStatus reports dir's branch, changes and any unfinished operation.
func WorktreeStatus(ctx context.Context, dir string) (Status, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return Status{}, err
	}
	st := Status{Staged: []Change{}, Unstaged: []Change{}, Untracked: []string{}, Conflicted: []string{}}
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		line := fields[i]
		switch {
		case strings.HasPrefix(line, "# branch.oid "):
			if oid := strings.TrimPrefix(line, "# branch.oid "); oid != "(initial)" {
				st.Head = oid
			}
		case strings.HasPrefix(line, "# branch.head "):
			if head := strings.TrimPrefix(line, "# branch.head "); head != "(detached)" {
				st.Branch = head
			}
		case strings.HasPrefix(line, "1 "), strings.HasPrefix(line, "2 "):
			// "1 XY sub mH mI mW hH hI path"; "2 ... X<score> path", then the original path.
			n := 9
			if line[0] == '2' {
				n = 10
				i++ // skip the original path of a rename or copy
			}
			parts := strings.SplitN(line, " ", n)
			if len(parts) < n {
				continue
			}
			xy, path := parts[1], parts[n-1]
			if xy[0] != '.' {
				st.Staged = append(st.Staged, Change{Path: path, Status: xy[:1]})
			}
			if xy[1] != '.' {
				st.Unstaged = append(st.Unstaged, Change{Path: path, Status: xy[1:]})
			}
		case strings.HasPrefix(line, "u "):
			parts := strings.SplitN(line, " ", 11)
			if len(parts) == 11 {
				st.Conflicted = append(st.Conflicted, parts[10])
			}
		case strings.HasPrefix(line, "? "):
			st.Untracked = append(st.Untracked, strings.TrimPrefix(line, "? "))
		}
	}
	st.Operation, err = operation(ctx, dir)
	return st, err
}

// operation names an unfinished merge, rebase, cherry-pick or revert in dir.
func operation(ctx context.Context, dir string) (string, error) {
	markers := []struct{ path, name string }{
		{"MERGE_HEAD", "merge"}, {"rebase-merge", "rebase"}, {"rebase-apply", "rebase"},
		{"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"},
	}
	args := []string{"rev-parse"}
	for _, m := range markers {
		args = append(args, "--git-path", m.path)
	}
	out, err := Run(ctx, dir, DefaultTimeout, args...)
	if err != nil {
		return "", err
	}
	paths := strings.Split(strings.TrimSpace(out), "\n")
	for i, m := range markers {
		if i >= len(paths) {
			break
		}
		path := filepath.FromSlash(paths[i])
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if _, err := os.Lstat(path); err == nil {
			return m.name, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

// Commit records the staged changes in dir, after staging every change
// (gitignored files excepted) if all is set, and returns the new commit.
// Hooks run as for plain git, unless they are in the worktree and changed
// (ErrHooksChanged). The message goes through stdin, not arguments.
func Commit(ctx context.Context, dir, message string, all bool) (string, error) {
	if err := checkHooks(ctx, dir); err != nil {
		return "", err
	}
	if all {
		if _, err := Run(ctx, dir, DefaultTimeout, "add", "--all"); err != nil {
			return "", err
		}
	}
	if _, _, err := run(ctx, dir, WorktreeTimeout, options{stdin: strings.NewReader(message)}, "commit", "--quiet", "--file=-"); err != nil {
		return "", err
	}
	return ResolveCommit(ctx, dir, "HEAD")
}

// Remotes lists the repository's configured remotes.
func Remotes(ctx context.Context, dir string) ([]string, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "remote")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

// RemoteURL returns the URL configured for remote, as written in the
// configuration (before any url.<base>.insteadOf rewriting).
func RemoteURL(ctx context.Context, dir, remote string) (string, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "config", "--get", "remote."+remote+".url")
	if exitCode(err) == 1 {
		return "", fmt.Errorf("remote %s has no URL", remote)
	}
	return strings.TrimSpace(out), err
}

// RefCommit returns the commit a full ref name such as refs/remotes/origin/x
// points at, if it exists.
func RefCommit(ctx context.Context, dir, ref string) (string, bool, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if exitCode(err) == 1 {
		return "", false, nil
	}
	return strings.TrimSpace(out), err == nil, err
}

// FullRefName returns the full name of the branch ref names, such as
// refs/heads/main or refs/remotes/origin/main, or "" if ref is not a branch
// (a commit ID, a tag or an expression).
func FullRefName(ctx context.Context, dir, ref string) (string, error) {
	out, err := Run(ctx, dir, DefaultTimeout, "rev-parse", "--symbolic-full-name", "--verify", "--quiet", "--end-of-options", ref)
	if exitCode(err) == 1 {
		return "", fmt.Errorf("%w %s", ErrNoCommit, ref)
	}
	if err != nil {
		return "", err
	}
	full := strings.TrimSpace(out)
	if strings.HasPrefix(full, "refs/heads/") || strings.HasPrefix(full, "refs/remotes/") {
		return full, nil
	}
	return "", nil
}

// ValidBranchName reports whether name is a valid branch name.
func ValidBranchName(ctx context.Context, dir, name string) bool {
	if name == "" || strings.HasPrefix(name, "-") {
		return false
	}
	_, err := Run(ctx, dir, DefaultTimeout, "check-ref-format", "refs/heads/"+name)
	return err == nil
}

// Count returns how many commits git rev-list selects with args.
func Count(ctx context.Context, dir string, args ...string) (int, error) {
	out, err := Run(ctx, dir, DefaultTimeout, append([]string{"rev-list", "--count"}, args...)...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// LogEntry is one commit: its ID and subject line.
type LogEntry struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
}

// Log lists up to limit commits that git rev-list selects with args, newest first.
func Log(ctx context.Context, dir string, limit int, args ...string) ([]LogEntry, error) {
	out, err := Run(ctx, dir, DefaultTimeout, append([]string{"log", "--format=%H%x00%s%x00", "-n", strconv.Itoa(limit)}, args...)...)
	if err != nil {
		return nil, err
	}
	entries := []LogEntry{}
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		entries = append(entries, LogEntry{Commit: strings.TrimSpace(fields[i]), Subject: fields[i+1]})
	}
	return entries, nil
}

// Fetch fetches refspecs from remote, without tags.
func Fetch(ctx context.Context, dir, remote string, refspecs ...string) error {
	_, err := Run(ctx, dir, RemoteTimeout, append([]string{"fetch", "--quiet", "--no-tags", "--", remote}, refspecs...)...)
	return err
}

// Push pushes the local branch to the branch of the same name on remote.
// With force, it overwrites the remote branch only if it is still at lease
// ("" meaning it must not exist), as --force-with-lease does; it never
// forces unconditionally. Hooks run as for Commit.
func Push(ctx context.Context, dir, remote, branch string, force bool, lease string) error {
	if err := checkHooks(ctx, dir); err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	args := []string{"push", "--quiet"}
	if force {
		args = append(args, "--force-with-lease="+ref+":"+lease)
	}
	_, err := Run(ctx, dir, RemoteTimeout, append(args, "--", remote, ref+":"+ref)...)
	return err
}

// MergeConflictError is a merge that stopped on conflicts and was aborted:
// the worktree is as it was before.
type MergeConflictError struct {
	Ref   string
	Files []string
}

func (e *MergeConflictError) Error() string {
	return fmt.Sprintf("merging %s conflicts in %s; the merge was aborted and nothing changed", e.Ref, strings.Join(e.Files, ", "))
}

// Merge merges ref into the branch checked out in dir and returns the commit
// it then points at. If the merge stops on conflicts it is aborted, so
// nothing is left half done, and a *MergeConflictError lists the files. A
// merge that fails and cannot be aborted is reported, never left silently.
// Hooks run as for Commit.
func Merge(ctx context.Context, dir, ref string) (string, error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", fmt.Errorf("%w %q", ErrNoCommit, ref)
	}
	if err := checkHooks(ctx, dir); err != nil {
		return "", err
	}
	_, mergeErr := Run(ctx, dir, WorktreeTimeout, "merge", "--no-edit", "--no-stat", "--end-of-options", ref)
	if mergeErr == nil {
		return ResolveCommit(ctx, dir, "HEAD")
	}
	op, err := operation(ctx, dir)
	if err != nil || op != "merge" {
		return "", errors.Join(mergeErr, err) // git refused before starting, or the state is unknown
	}
	out, err := Run(ctx, dir, DefaultTimeout, "diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return "", errors.Join(mergeErr, err)
	}
	files := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	if _, err := Run(ctx, dir, DefaultTimeout, "merge", "--abort"); err != nil {
		return "", fmt.Errorf("merging %s failed and could not be aborted; the merge is still in progress in %s (finish it or run `git merge --abort` there): %w",
			ref, dir, errors.Join(mergeErr, err))
	}
	if len(files) == 0 || files[0] == "" {
		return "", fmt.Errorf("merging %s failed and was aborted; nothing changed: %w", ref, mergeErr)
	}
	return "", &MergeConflictError{Ref: ref, Files: files}
}
