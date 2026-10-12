package agent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// TurnOptions are what Suki adds to one turn beyond the task's settings.
type TurnOptions struct {
	// Plan runs the turn read-only, to propose a plan, using the provider's
	// own controls: Codex's read-only sandbox, Claude Code's plan mode, or
	// Ollama without the tools that write files and run commands.
	Plan bool
	// Personality is the text of the personality profile the settings
	// name, delivered through the provider's supported instruction channel.
	Personality string
}

// optionsRun is a Run that takes TurnOptions before Begin.
type optionsRun interface{ setOptions(TurnOptions) }

// TakesTurnOptions reports whether p's turns can run in plan mode and take
// personality profiles.
func TakesTurnOptions(p Provider) bool {
	_, ok := p.(interface{ takesTurnOptions() })
	return ok
}

// maxInstructions bounds the repository instructions a turn uses, in all:
// Codex's default limit, which Suki applies to the files it adds itself.
const maxInstructions = 32 << 10

// InstructionFile is a repository instruction file in a task's worktree.
type InstructionFile struct {
	Path  string `json:"path"` // relative to the worktree's root, slash-separated
	Bytes int64  `json:"bytes"`
	// LoadedBy is what gives it to the agent: the provider itself ("codex"),
	// or "suki", which adds it to the agent's instructions.
	LoadedBy string `json:"loaded_by"`
	// Truncated means only its first part, within the limit, is used.
	Truncated bool `json:"truncated"`
	// Error is why Suki could not read it, such as a link leading outside
	// the worktree; Suki then adds none of it.
	Error string `json:"error,omitempty"`
}

// Instructions are the repository instructions a provider's turns use in a
// worktree.
type Instructions struct {
	Provider string            `json:"provider"`
	Files    []InstructionFile `json:"files"`
	// Notes say what else the provider loads, or what it does not.
	Notes []string `json:"notes"`
}

// InstructionReporter is a provider that can say which repository
// instruction files its turns use in a worktree.
type InstructionReporter interface {
	Instructions(cwd string) (Instructions, error)
}

// findInstructions looks for instruction files in the worktree cwd. Each
// group lists alternatives in order of precedence: the first that exists
// and is not empty is used. Files are opened through os.Root, so a link
// leading outside the worktree is not followed: such a file is reported
// with its Error and not used. If read, the files' texts are returned
// (one per file, "" if not used), cut to maxInstructions in all.
func findInstructions(cwd string, groups [][]string, loadedBy string, read bool) ([]InstructionFile, []string, error) {
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	files := []InstructionFile{}
	texts := []string{}
	budget := int64(maxInstructions)
	for _, group := range groups {
		for _, name := range group {
			file, text, ok := readInstruction(root, name, budget, read)
			if !ok {
				continue
			}
			file.LoadedBy = loadedBy
			if file.Error == "" {
				budget -= file.Bytes
			}
			files, texts = append(files, file), append(texts, text)
			break
		}
	}
	return files, texts, nil
}

// readInstruction reads up to budget bytes of the file name in root. It
// reports false if there is no such file, or it is empty or not a regular
// file.
func readInstruction(root *os.Root, name string, budget int64, read bool) (InstructionFile, string, bool) {
	file := InstructionFile{Path: name}
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return file, "", false
	}
	if err != nil {
		file.Error = err.Error()
		return file, "", true
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		file.Error = err.Error()
		return file, "", true
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return file, "", false
	}
	file.Bytes, file.Truncated = info.Size(), info.Size() > budget
	if !read {
		return file, "", true
	}
	data, err := io.ReadAll(io.LimitReader(f, max(budget, 0)))
	if err != nil {
		file.Error = err.Error()
		return file, "", true
	}
	return file, string(data), true
}

// instructionPrompt is the instruction files' texts as Suki adds them to
// the agent's instructions; "" if there are none.
func instructionPrompt(files []InstructionFile, texts []string) string {
	var b strings.Builder
	for i, f := range files {
		if texts[i] == "" {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("The repository gives these instructions to agents working in it.\n")
		}
		fmt.Fprintf(&b, "\n# From %s\n\n%s\n", f.Path, strings.TrimRight(texts[i], "\n"))
		if f.Truncated {
			fmt.Fprintf(&b, "\n(%s continues; only its first part is included.)\n", f.Path)
		}
	}
	return b.String()
}

// noticeInstructions shows the turn which instruction files it uses.
func noticeInstructions(h Handler, files []InstructionFile) {
	if len(files) == 0 {
		return
	}
	parts := make([]string, len(files))
	for i, f := range files {
		if f.Error != "" {
			parts[i] = fmt.Sprintf("%s (Suki could not read it: %s)", f.Path, f.Error)
			continue
		}
		by := "loaded by " + f.LoadedBy
		if f.LoadedBy == "suki" {
			by = "added by Suki"
		}
		parts[i] = fmt.Sprintf("%s (%d bytes, %s", f.Path, f.Bytes, by)
		if f.Truncated {
			parts[i] += fmt.Sprintf(", cut to the %d-byte limit", maxInstructions)
		}
		parts[i] += ")"
	}
	h.Event("notice", map[string]string{"text": "Repository instructions: " + strings.Join(parts, "; ")})
}

// planInstructions tell the agent what a plan-mode turn is for.
const planInstructions = `Plan mode: the user wants a plan before any change. Read what you need, then
reply with a concise, numbered plan: the files to change, how, and how to verify
it. You cannot change files or run commands that change anything in this turn;
the user approves the plan in Suki before work starts.`

// joinInstructions joins the non-empty parts with blank lines.
func joinInstructions(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}
