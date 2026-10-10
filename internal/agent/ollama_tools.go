package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/suki/internal/checks"
	"github.com/NarForDev/suki/internal/ollama"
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
	tool("read_file", "Read a text file. Returns its sha256 and up to 12 KiB of its text.",
		`{"type":"object","required":["path"],"properties":{"path":{"type":"string","description":"File path relative to the worktree root"}}}`),
	tool("list_dir", "List a directory's entries; directories end with /.",
		`{"type":"object","properties":{"path":{"type":"string","description":"Directory path relative to the worktree root; . for the root"}}}`),
	tool("write_file", "Create a file, or replace an existing file's whole content. Replacing needs the sha256 from your latest read_file of it.",
		`{"type":"object","required":["path","content"],"properties":{"path":{"type":"string","description":"File path relative to the worktree root"},"content":{"type":"string","description":"The file's whole new content"},"sha256":{"type":"string","description":"The sha256 read_file returned; omit only to create a new file"}}}`),
	tool("run_command", "Run one program with arguments in the worktree root, without a shell, once the user approves. Returns its exit code and the end of its output.",
		`{"type":"object","required":["argv"],"properties":{"argv":{"type":"array","items":{"type":"string"},"description":"The program and its arguments, such as [\"go\",\"test\",\"./...\"]"},"reason":{"type":"string","description":"Why it should run, shown to the user"}}}`),
}

func tool(name, description, parameters string) ollama.Tool {
	return ollama.Tool{Type: "function", Function: ollama.Function{Name: name, Description: description, Parameters: json.RawMessage(parameters)}}
}

type toolArgs struct {
	Path    string   `json:"path"`
	Content *string  `json:"content"`
	SHA256  string   `json:"sha256"`
	Argv    []string `json:"argv"`
	Reason  string   `json:"reason"`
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
	case "write_file":
		return r.writeFile(id, in), false
	case "run_command":
		return r.runCommand(id, in)
	}
	return fmt.Sprintf("error: there is no tool %q; use read_file, list_dir, write_file or run_command", f.Name), false
}

// resolve returns the real path of p, relative to the worktree's root
// unless absolute, with symbolic links resolved, and the path relative to
// the root. It refuses paths outside the worktree or inside .git. p need
// not exist.
func (r *ollamaRun) resolve(p string) (real, rel string, err error) {
	if p == "" {
		p = "."
	}
	path := p
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.root, path)
	}
	path = filepath.Clean(path)
	// Resolve the deepest part that exists; what follows it has no links.
	existing, rest := path, ""
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", "", fmt.Errorf("%s does not exist", p)
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = parent
	}
	base, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", "", err
	}
	real = filepath.Join(base, rest)
	rel, err = filepath.Rel(r.root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("%s is outside the task's worktree", p)
	}
	rel = filepath.ToSlash(rel)
	if first, _, _ := strings.Cut(rel, "/"); strings.EqualFold(first, ".git") {
		return "", "", fmt.Errorf("%s is inside .git, which the agent may not touch", p)
	}
	return real, rel, nil
}

// readWhole reads the file at real, which must be a regular file of at most
// maxToolFile bytes. It reports fs.ErrNotExist if there is none.
func readWhole(real string) ([]byte, os.FileMode, error) {
	f, err := os.Open(real)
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

func (r *ollamaRun) readFile(p string) string {
	real, rel, err := r.resolve(p)
	if err != nil {
		return "error: " + err.Error()
	}
	data, _, err := readWhole(real)
	if err != nil {
		return fmt.Sprintf("error: cannot read %s: %v", rel, err)
	}
	out := map[string]any{"path": rel, "sha256": digest(data), "bytes": len(data)}
	switch {
	case bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data):
		out["note"] = "binary file; its content is not shown"
	case len(data) > maxToolResult*3/4:
		out["content"] = strings.ToValidUTF8(string(data[:maxToolResult*3/4]), "")
		out["note"] = "only the start is shown"
	default:
		out["content"] = string(data)
	}
	return toolJSON(out)
}

func (r *ollamaRun) listDir(p string) string {
	real, rel, err := r.resolve(p)
	if err != nil {
		return "error: " + err.Error()
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return fmt.Sprintf("error: cannot list %s: %v", rel, err)
	}
	var names []string
	for _, e := range entries {
		if strings.EqualFold(e.Name(), ".git") {
			continue
		}
		name := e.Name()
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	slices.Sort(names)
	out := map[string]any{"path": rel, "entries": names}
	if len(names) > maxDirEntries {
		out["entries"], out["note"] = names[:maxDirEntries], fmt.Sprintf("%d entries; only the first %d are shown", len(names), maxDirEntries)
	}
	return toolJSON(out)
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
	real, rel, err := r.resolve(in.Path)
	if err != nil || rel == "." {
		if err == nil {
			err = errors.New("write_file needs a file path")
		}
		return "error: " + err.Error()
	}
	old, perm, err := readWhole(real)
	exists := err == nil
	switch {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("error: cannot replace %s: %v", rel, err)
	case exists && in.SHA256 == "":
		return fmt.Sprintf("error: %s already exists; read_file it and pass its sha256 to replace it", rel)
	case exists && !strings.EqualFold(in.SHA256, digest(old)):
		return fmt.Sprintf("error: %s has changed since that sha256 was read (or the sha256 is wrong); read_file it again, then write", rel)
	case !exists && in.SHA256 != "":
		return fmt.Sprintf("error: %s does not exist; omit sha256 to create it", rel)
	}
	kind := "update"
	if !exists {
		kind, perm = "add", 0o644
		err = os.MkdirAll(filepath.Dir(real), 0o755)
	}
	if err == nil {
		err = os.WriteFile(real, []byte(*in.Content), perm)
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
	return toolJSON(map[string]any{"exit_code": res.ExitCode, "state": res.State, "output": tail(output, maxToolResult-512)}), false
}

// displayArgv shows argv as one line, quoting arguments that need it.
func displayArgv(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\n\"'") {
			a = strconv.Quote(a)
		}
		parts[i] = a
	}
	return strings.Join(parts, " ")
}
