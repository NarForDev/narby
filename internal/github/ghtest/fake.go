// Package ghtest is a scripted stand-in for the GitHub CLI, so tests never
// reach GitHub. Install copies the running test binary into a temporary
// directory as gh (gh.exe on Windows), writes the scripted responses beside
// it and puts the directory first on PATH. Run as gh, the binary answers from
// the script: a package using Install must call Main first in its TestMain.
//
// A command no response matches fails, so a test can only do what it scripts.
package ghtest

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const (
	scriptName = "ghtest.json"
	logName    = "calls.log"
	stdinName  = "stdin.log"
	maxStdin   = 1 << 20
)

// Response answers every gh command whose arguments start with Args. The
// first matching response is used.
type Response struct {
	Args   []string `json:"args"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// SignedIn answers `gh auth status` for github.com as signed in as login.
func SignedIn(login string) Response {
	return Response{Args: []string{"auth", "status"},
		Stdout: `{"hosts":{"github.com":[{"state":"success","active":true,"host":"github.com","login":"` + login + `","tokenSource":"keyring"}]}}`}
}

// SignedOut answers `gh auth status` as having no account.
func SignedOut() Response {
	return Response{Args: []string{"auth", "status"}, Stdout: `{"hosts":{}}`}
}

// JSON answers commands starting with args with v encoded as JSON.
func JSON(t testing.TB, v any, args ...string) Response {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return Response{Args: args, Stdout: string(data)}
}

// Fake is an installed fake gh.
type Fake struct {
	Dir string // holds the fake executable
}

// Install puts a fake gh scripted with responses first on PATH for the rest
// of the test. Tests using it cannot run in parallel.
func Install(t testing.TB, responses ...Response) *Fake {
	t.Helper()
	dir := t.TempDir()
	name := "gh"
	if runtime.GOOS == "windows" {
		name = "gh.exe"
	}
	if err := copyExecutable(os.Args[0], filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
	f := &Fake{Dir: dir}
	f.Script(t, responses...)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

// Script replaces the fake's responses.
func (f *Fake) Script(t testing.TB, responses ...Response) {
	t.Helper()
	data, err := json.Marshal(responses)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.Dir, scriptName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Calls returns the arguments of every command the fake received, oldest first.
func (f *Fake) Calls(t testing.TB) [][]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.Dir, logName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var calls [][]string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var args []string
		if line != "" && json.Unmarshal([]byte(line), &args) == nil {
			calls = append(calls, args)
		}
	}
	return calls
}

// Stdins returns the standard input of every command the fake received,
// oldest first, in the order of Calls.
func (f *Fake) Stdins(t testing.TB) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.Dir, stdinName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var stdins []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var in string
		if line != "" && json.Unmarshal([]byte(line), &in) == nil {
			stdins = append(stdins, in)
		}
	}
	return stdins
}

func copyExecutable(from, to string) error {
	// Windows cannot delete a hard link to the still-running test binary.
	if runtime.GOOS != "windows" {
		if err := os.Link(from, to); err == nil {
			return nil
		}
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Main answers as the fake gh and exits if this process is one Install
// created; otherwise it returns at once.
func Main() {
	if base := strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe"); base != "gh" {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Dir(self)
	data, err := os.ReadFile(filepath.Join(dir, scriptName))
	if err != nil {
		return // not a fake: some other program named gh
	}
	os.Exit(answer(dir, data, os.Args[1:]))
}

func answer(dir string, script []byte, args []string) int {
	stdin, _ := io.ReadAll(io.LimitReader(os.Stdin, maxStdin))
	logLine(filepath.Join(dir, logName), args)
	logLine(filepath.Join(dir, stdinName), string(stdin))
	var responses []Response
	if err := json.Unmarshal(script, &responses); err != nil {
		fmt.Fprintln(os.Stderr, "ghtest: bad script:", err)
		return 2
	}
	for _, r := range responses {
		if len(args) >= len(r.Args) && slices.Equal(args[:len(r.Args)], r.Args) {
			fmt.Fprint(os.Stdout, r.Stdout)
			fmt.Fprint(os.Stderr, r.Stderr)
			return r.Exit
		}
	}
	fmt.Fprintf(os.Stderr, "ghtest: unexpected command: gh %s\n", strings.Join(args, " "))
	return 1
}

func logLine(path string, v any) {
	if line, err := json.Marshal(v); err == nil {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			f.Write(append(line, '\n'))
			f.Close()
		}
	}
}
