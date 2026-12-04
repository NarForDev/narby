package agent

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/narby/internal/checks"
	"github.com/NarForDev/narby/internal/ollama"
)

const (
	maxToolResult = 16 << 10 // what the model gets back from one tool call
	maxToolFile   = 4 << 20  // largest file read_file or write_file handles
	maxDirEntries = 500
)

// ollamaCommandTimeout is how long run_command lets a command run.
var ollamaCommandTimeout = 5 * time.Minute

// ollamaTools are the tools the model may call, all confined to the task's
// worktree.
var ollamaTools = []ollama.Tool{
	tool("read_file", "Read a text file. Returns its text and sha256, or only its start and no sha256 if it is too large to show whole.",
		`{"type":"object","required":["path"],"properties":{"path":{"type":"string","description":"File path relative to the worktree root"}}}`),
	tool("list_dir", "List a directory's entries; directories end with /.",
		`{"type":"object","properties":{"path":{"type":"string","description":"Directory path relative to the worktree root; . for the root"}}}`),
	tool("write_file", "Create a file, or replace an existing file's whole content. Replacing needs the sha256 from your latest read_file of it.",
		`{"type":"object","required":["path","content"],"properties":{"path":{"type":"string","description":"File path relative to the worktree root"},"content":{"type":"string","description":"The file's whole new content"},"sha256":{"type":"string","description":"The sha256 read_file returned; omit only to create a new file"}}}`),
	tool("run_command", "Run one program with arguments in the worktree root, without a shell, once the user approves. Returns its exit code and the end of its output.",
		`{"type":"object","required":["argv"],"properties":{"argv":{"type":"array","items":{"type":"string"},"description":"The program and its arguments, such as [\"go\",\"test\",\"./...\"]"},"reason":{"type":"string","description":"Why it should run, shown to the user"}}}`),
}

// ollamaReadTools are the tools of a read-only turn (a plan or a review):
// read_file and list_dir.
var ollamaReadTools = ollamaTools[:2:2]

func tool(name, description, parameters string) ollama.Tool {
	return ollama.Tool{Type: "function", Function: ollama.Function{Name: name, Description: description, Parameters: json.RawMessage(parameters)}}
}

type toolArgs struct {
	Path    string   `json:"path"`
	Content *string  `json:"content"`
	SHA256  string   `json:"sha256"`
	Argv    []string `json:"argv"`
	Reason  string   `json:"reason"`
	Text    string   `json:"text"`
	Query   string   `json:"query"`
}

// call runs one tool call with item id id and returns what the model gets
// back. cancelled reports that the user cancelled the turn.
func (r *ollamaRun) call(id string, f ollama.FunctionCall) (result string, cancelled bool) {
	raw := f.Arguments
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil { // arguments sent as a JSON string
		raw = json.RawMessage(encoded)
	}
	var in toolArgs
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &in); err != nil {
			return fmt.Sprintf("error: the arguments of %s are not valid: %v", f.Name, err), false
		}
	}
	switch f.Name {
	case "read_file":
		r.h.Event("item", map[string]string{"item_type": "read_file", "detail": in.Path})
		return r.readFile(in.Path), false
	case "list_dir":
		r.h.Event("item", map[string]string{"item_type": "list_dir", "detail": in.Path})
		return r.listDir(in.Path), false
	case "write_file", "run_command":
		switch {
		case r.opts.review:
			return "error: " + errReadOnly.Error(), false
		case r.opts.Plan: // not offered in plan mode, but called anyway
			return fmt.Sprintf("error: %s is not available in plan mode; only read_file and list_dir are", f.Name), false
		}
		if f.Name == "write_file" {
			return r.writeFile(id, in), false
		}
		return r.runCommand(id, in)
	case "remember", "recall":
		if r.opts.Memory == nil {
			return fmt.Sprintf("error: %s is not available in this turn", f.Name), false
		}
		arg := in.Text
		if f.Name == "recall" {
			arg = in.Query
		}
		return callMemory(r.h, r.opts.Memory, f.Name, arg), false
	}
	return fmt.Sprintf("error: there is no tool %q; use read_file, list_dir, write_file or run_command", f.Name), false
}

// resolve turns p, relative to the worktree's root unless absolute, into a
// name to open through root and the same name with forward slashes. It
// refuses names that leave the worktree lexically, pass through any .git,
// or (on Windows) hold a colon, as alternate data streams do. Links are
// left to os.Root, which refuses those leading outside.
//
// .git is refused by identity as well as by name: on Windows a component
// ending in a dot or space (".git.") and an 8.3 short name ("GIT~1") open
// .git without being called that, so any existing prefix of the path that
// is the same file as the worktree's .git, or as the .git beside it, is
// refused too, and on Windows so is any component ending in '.' or ' '.
func (r *ollamaRun) resolve(root *os.Root, p string) (name, rel string, err error) {
	name, rel, err = r.resolveName(p)
	if err != nil {
		return "", "", err
	}
	if rel != "." && touchesGit(root, name) {
		return "", "", fmt.Errorf("%s is inside .git, which the agent may not touch", p)
	}
	return name, rel, nil
}

// touchesGit reports whether some existing prefix of name in root, with or
// without its links followed, is the worktree's .git or the .git in the
// directory holding that prefix.
func touchesGit(root *os.Root, name string) bool {
	parts := strings.Split(name, string(filepath.Separator))
	for i := range parts {
		prefix := filepath.Join(parts[:i+1]...)
		gits := []string{".git"}
		if i > 0 {
			gits = append(gits, filepath.Join(filepath.Join(parts[:i]...), ".git"))
		}
		for _, g := range gits {
			if isSame(root, prefix, g) {
				return true
			}
		}
	}
	return false
}

// isSame reports whether name in root, as itself or with links followed,
// is the same file as git, which exists.
func isSame(root *os.Root, name, git string) bool {
	gi, err := root.Lstat(git)
	if err != nil {
		return false
	}
	for _, stat := range []func(string) (os.FileInfo, error){root.Lstat, root.Stat} {
		if fi, err := stat(name); err == nil && os.SameFile(fi, gi) {
			return true
		}
	}
	return false
}

// resolveName does resolve's checks that need no file system.
func (r *ollamaRun) resolveName(p string) (name, rel string, err error) {
	if p == "" {
		p = "."
	}
	name = filepath.Clean(filepath.FromSlash(p))
	if filepath.IsAbs(name) { // allowed inside the worktree, as cwd or with links resolved
		abs := name
		name, err = filepath.Rel(r.cwd, abs)
		if err != nil || name != "." && !filepath.IsLocal(name) {
			if name, err = filepath.Rel(r.root, abs); err != nil {
				return "", "", fmt.Errorf("%s is outside the task's worktree", p)
			}
		}
	}
	if name != "." && !filepath.IsLocal(name) {
		return "", "", fmt.Errorf("%s is outside the task's worktree", p)
	}
	rel = filepath.ToSlash(name)
	for _, part := range strings.Split(rel, "/") {
		if strings.EqualFold(part, ".git") {
			return "", "", fmt.Errorf("%s is inside .git, which the agent may not touch", p)
		}
		// Windows drops trailing dots and spaces, so such a name never
		// names what it says (".git." opens .git).
		if runtime.GOOS == "windows" && part != "." && (strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ")) {
			return "", "", fmt.Errorf("%s has a name ending in a dot or space, which Windows does not keep", p)
		}
	}
	if runtime.GOOS == "windows" && strings.Contains(rel, ":") {
		return "", "", fmt.Errorf("%s names an alternate data stream or drive, which the agent may not use", p)
	}
	return name, rel, nil
}

// openRoot opens the worktree. Every file the tools touch is opened through
// it, so the operating system refuses links and junctions that lead outside,
// even ones swapped in after a check.
func (r *ollamaRun) openRoot() (*os.Root, error) { return os.OpenRoot(r.root) }

// readWhole reads name in root, which must be a regular file of at most
// maxToolFile bytes. It reports fs.ErrNotExist if there is none.
func readWhole(root *os.Root, name string) ([]byte, os.FileMode, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxToolFile+1))
	if err == nil && len(data) > maxToolFile {
		err = fmt.Errorf("larger than %d MiB", maxToolFile>>20)
	}
	return data, info.Mode().Perm(), err
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func toolJSON(v any) string {
	data, _ := json.Marshal(v)
	return string(data)
}

// fitJSON encodes out, calling shrink with how many bytes too long it is
// until it fits in maxToolResult, so the result is never cut into invalid
// JSON. shrink reports false if it cannot shrink out any further.
func fitJSON(out map[string]any, shrink func(excess int) bool) string {
	for {
		s := toolJSON(out)
		if len(s) <= maxToolResult {
			return s
		}
		if !shrink(len(s) - maxToolResult) {
			return "error: the result is too large to return"
		}
	}
}

// shrunk is how many bytes of text to show next when showing n made the
// result excess bytes too long: n scaled down by how much too long the
// result is, and always less than n.
func shrunk(n, excess int) int {
	return min(n-1, n*maxToolResult/(maxToolResult+excess)-64)
}

func (r *ollamaRun) readFile(p string) string {
	root, err := r.openRoot()
	if err != nil {
		return "error: " + err.Error()
	}
	defer root.Close()
	name, rel, err := r.resolve(root, p)
	if err != nil {
		return "error: " + err.Error()
	}
	data, _, err := readWhole(root, name)
	if err != nil {
		return fmt.Sprintf("error: cannot read %s: %v", rel, err)
	}
	// A file shown only in part has no sha256: write_file could otherwise
	// replace all of it with what the model saw.
	out := map[string]any{"path": rel, "bytes": len(data)}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		out["note"] = "binary file; its content is not shown and write_file cannot replace it"
		return toolJSON(out)
	}
	if len(data) <= maxToolResult*3/4 {
		out["content"], out["sha256"] = string(data), digest(data)
		if s := toolJSON(out); len(s) <= maxToolResult {
			return s
		}
		delete(out, "sha256") // escaping made it too long: show only the start
	}
	// Escaping (\n, \t, \", < for <) can make the encoded content much
	// longer than the file, so shrink what is shown until the result fits.
	shown := min(len(data), maxToolResult*3/4)
	out["content"] = strings.ToValidUTF8(string(data[:shown]), "")
	out["note"] = "only the start is shown; write_file cannot replace a file shown in part"
	return fitJSON(out, func(excess int) bool {
		if shown = shrunk(shown, excess); shown <= 0 {
			return false
		}
		out["content"] = strings.ToValidUTF8(string(data[:shown]), "")
		return true
	})
}

func (r *ollamaRun) listDir(p string) string {
	root, err := r.openRoot()
	if err != nil {
		return "error: " + err.Error()
	}
	defer root.Close()
	name, rel, err := r.resolve(root, p)
	if err != nil {
		return "error: " + err.Error()
	}
	dir, err := root.Open(name)
	if err != nil {
		return fmt.Sprintf("error: cannot list %s: %v", rel, err)
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return fmt.Sprintf("error: cannot list %s: %v", rel, err)
	}
	var names []string
	for _, e := range entries {
		entry := filepath.Join(name, e.Name())
		if strings.EqualFold(e.Name(), ".git") || isSame(root, entry, ".git") || isSame(root, entry, filepath.Join(name, ".git")) {
			continue
		}
		shown := e.Name()
		if e.IsDir() {
			shown += "/"
		}
		names = append(names, shown)
	}
	slices.Sort(names)
	out := map[string]any{"path": rel, "entries": names}
	shown := min(len(names), maxDirEntries)
	note := func() {
		if shown < len(names) {
			out["entries"], out["note"] = names[:shown], fmt.Sprintf("%d entries; only the first %d are shown", len(names), shown)
		}
	}
	note()
	return fitJSON(out, func(excess int) bool {
		// Drop at least enough entries to remove excess bytes.
		for drop := 0; drop < excess && shown > 0; {
			shown--
			drop += len(toolJSON(names[shown])) + 1
		}
		if shown == 0 {
			return false
		}
		note()
		return true
	})
}

// writeFile creates or replaces a file. Replacing requires the hash of the
// content the model last read, so it cannot overwrite changes it has not
// seen.
func (r *ollamaRun) writeFile(id string, in toolArgs) string {
	if in.Content == nil {
		return "error: write_file needs content"
	}
	if len(*in.Content) > maxToolFile {
		return fmt.Sprintf("error: content is larger than %d MiB", maxToolFile>>20)
	}
	root, err := r.openRoot()
	if err != nil {
		return "error: " + err.Error()
	}
	defer root.Close()
	name, rel, err := r.resolve(root, in.Path)
	if err != nil || rel == "." {
		if err == nil {
			err = errors.New("write_file needs a file path")
		}
		return "error: " + err.Error()
	}
	old, perm, err := readWhole(root, name)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("error: cannot replace %s: %v", rel, err)
	case exists && (len(old) > maxToolResult*3/4 || bytes.IndexByte(old, 0) >= 0 || !utf8.Valid(old)):
		return fmt.Sprintf("error: %s is too large or not text, so write_file cannot replace it", rel)
	case exists && in.SHA256 == "":
		return fmt.Sprintf("error: %s already exists; read_file it and pass its sha256 to replace it", rel)
	case exists && !strings.EqualFold(in.SHA256, digest(old)):
		return fmt.Sprintf("error: %s has changed since that sha256 was read (or the sha256 is wrong); read_file it again, then write", rel)
	case !exists && in.SHA256 != "":
		return fmt.Sprintf("error: %s does not exist; omit sha256 to create it", rel)
	}
	kind := "update"
	if exists {
		err = replaceFile(root, name, *in.Content, perm)
	} else {
		kind = "add"
		if dir := filepath.Dir(name); dir != "." {
			err = root.MkdirAll(dir, 0o755)
		}
		if err == nil {
			err = writeNew(root, name, *in.Content, 0o644)
		}
	}
	status := "completed"
	if err != nil {
		status = "failed"
	}
	r.h.Event("file_change", map[string]any{"item_id": id, "status": status,
		"changes": []map[string]string{{"path": rel, "kind": kind, "diff": lineDiff(rel, string(old), *in.Content)}}})
	if err != nil {
		return fmt.Sprintf("error: cannot write %s: %v", rel, err)
	}
	return toolJSON(map[string]any{"path": rel, "sha256": digest([]byte(*in.Content)), "written": kind})
}

// writeNew writes data to name in root, which must not exist yet.
func writeNew(root *os.Root, name, data string, perm os.FileMode) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = f.WriteString(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// replaceFile writes data beside name and renames it over name, rather than
// writing into name: os.Root cannot tell a hard link from a file, and writing
// into one would change its other names, which may be outside the worktree.
func replaceFile(root *os.Root, name, data string, perm os.FileMode) error {
	tmp := name + "." + rand.Text()[:8] + ".narby-tmp"
	if err := writeNew(root, tmp, data, perm); err != nil {
		return err
	}
	err := root.Rename(tmp, name)
	if err != nil {
		root.Remove(tmp)
	}
	return err
}

// lineDiff shows the lines that differ between old and new, between the
// lines they start and end with in common.
func lineDiff(path, old, new string) string {
	a, b := lines(old), lines(new)
	p := 0
	for p < len(a) && p < len(b) && a[p] == b[p] {
		p++
	}
	s := 0
	for s < len(a)-p && s < len(b)-p && a[len(a)-1-s] == b[len(b)-1-s] {
		s++
	}
	out := []string{"--- " + path, "+++ " + path, fmt.Sprintf("@@ -%d,%d +%d,%d @@", p+1, len(a)-p-s, p+1, len(b)-p-s)}
	for _, l := range a[p : len(a)-s] {
		out = append(out, "-"+l)
	}
	for _, l := range b[p : len(b)-s] {
		out = append(out, "+"+l)
	}
	return head(strings.Join(out, "\n"), maxDiff)
}

// runCommand runs argv in the worktree if the user approves it.
func (r *ollamaRun) runCommand(id string, in toolArgs) (string, bool) {
	if len(in.Argv) == 0 || in.Argv[0] == "" {
		return "error: run_command needs argv, such as [\"go\",\"test\",\"./...\"]", false
	}
	command := displayArgv(in.Argv)
	r.h.Event("command.started", map[string]string{"item_id": id, "command": command, "cwd": r.cwd})
	decision := r.ask(ApprovalRequest{Kind: "command", Detail: command, Cwd: r.cwd, Reason: in.Reason})
	if decision != "accept" {
		r.h.Event("command", map[string]any{"item_id": id, "command": command, "cwd": r.cwd, "status": "declined",
			"exit_code": nil, "duration_ms": nil, "output": ""})
		if decision == "cancel" {
			if r.ctx.Err() != nil {
				return "The turn was stopped before this command ran.", true
			}
			return "The user cancelled the turn.", true
		}
		return "The user declined this command. Continue without it, or ask how to proceed.", false
	}
	res := checks.Run(r.ctx, r.cwd, in.Argv, ollamaCommandTimeout)
	status := "completed"
	if res.ExitCode == nil {
		status = "failed"
	}
	output := tail(res.Output, maxOutput)
	r.h.Event("command", map[string]any{"item_id": id, "command": command, "cwd": r.cwd, "status": status,
		"exit_code": res.ExitCode, "duration_ms": res.Duration.Milliseconds(), "output": output})
	shown := min(len(output), maxToolResult-512)
	out := map[string]any{"exit_code": res.ExitCode, "state": res.State, "output": tail(output, shown)}
	return fitJSON(out, func(excess int) bool {
		if shown = shrunk(shown, excess); shown <= 0 {
			return false
		}
		out["output"] = strings.ToValidUTF8(tail(output, shown), "")
		return true
	}), false
}

// displayArgv shows argv as one line, quoting arguments that need it: those
// with spaces or quotes, and those with characters that would not show as
// themselves (Unicode spaces, control and format characters, invalid UTF-8),
// which strconv.Quote escapes, so an approval prompt shows what will run.
func displayArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || !utf8.ValidString(a) || strings.ContainsFunc(a, func(c rune) bool {
			return c == ' ' || c == '"' || c == '\'' || !strconv.IsPrint(c)
		}) {
			a = strconv.Quote(a)
		}
		parts[i] = a
	}
	return strings.Join(parts, " ")
}
