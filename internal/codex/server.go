package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/NarForDev/narby/internal/proc"
)

// MinVersion is the oldest codex-cli Narby was checked against. The app-server
// protocol is experimental; see testdata/schema.
const MinVersion = "0.159.0"

var (
	ErrNotInstalled = errors.New("codex is not installed or not on PATH")
	ErrUnsupported  = errors.New("unsupported codex version")
)

// DefaultCommand starts the app-server of the codex on PATH.
var DefaultCommand = []string{"codex", "app-server"}

// Server is a running app-server process and its connection. Closing it kills
// the process and everything it started.
type Server struct {
	*Conn
	Version   string // codex-cli version, from the handshake
	CodexHome string

	tree   *proc.Tree
	stdout *os.File
	stderr *tail
	exited chan struct{}
}

type clientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

type initializeParams struct {
	ClientInfo clientInfo `json:"clientInfo"`
}

type initializeResponse struct {
	UserAgent string `json:"userAgent"`
	CodexHome string `json:"codexHome"`
}

// Options configure an app-server. Notify and Request are called from the
// connection's reader and must not block; see NewConn.
type Options struct {
	Command      []string // DefaultCommand if empty
	NarbyVersion string
	Notify       func(Notification)
	Request      func(Request) bool
}

// Start runs the app-server, completes the initialize handshake within ctx,
// and checks the version.
func Start(ctx context.Context, opts Options) (*Server, error) {
	command := opts.Command
	if len(command) == 0 {
		command = DefaultCommand
	}
	cmd := exec.Command(command[0], command[1:]...)
	noConsole(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// An os.Pipe rather than StdoutPipe: Wait must not close the reader
	// before the last message has been read.
	stdout, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	s := &Server{stdout: stdout, stderr: &tail{limit: 8 << 10}, exited: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = w, s.stderr
	s.tree, err = proc.Start(cmd)
	w.Close()
	if err != nil {
		stdout.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNotInstalled
		}
		return nil, fmt.Errorf("start codex: %w", err)
	}
	go func() { _ = s.tree.Wait(); close(s.exited) }()
	s.Conn = NewConn(stdout, stdin, opts.Notify, opts.Request)

	var info initializeResponse
	err = s.Call(ctx, "initialize", initializeParams{ClientInfo: clientInfo{Name: "narby", Title: "Narby", Version: opts.NarbyVersion}}, &info)
	if err == nil {
		s.Version, s.CodexHome = agentVersion(info.UserAgent), info.CodexHome
		err = checkVersion(s.Version, info.UserAgent)
	}
	if err == nil {
		err = s.Notify("initialized", nil)
	}
	if err != nil {
		s.Close()
		if msg := strings.TrimSpace(s.stderr.String()); msg != "" {
			err = fmt.Errorf("%w; codex said: %s", err, msg)
		}
		return nil, err
	}
	return s, nil
}

// Exited is closed when the app-server process has exited.
func (s *Server) Exited() <-chan struct{} { return s.exited }

// Close kills the app-server and its descendants and waits for it to exit.
func (s *Server) Close() {
	_ = s.tree.Kill()
	<-s.exited
	s.stdout.Close() // in case a descendant still holds the write end
}

// agentVersion extracts the codex version from a user agent such as
// "narby/0.159.2 (Windows 10.0.26200; x86_64) ...".
func agentVersion(userAgent string) string {
	_, rest, _ := strings.Cut(userAgent, "/")
	version, _, _ := strings.Cut(rest, " ")
	return version
}

func checkVersion(version, userAgent string) error {
	have, ok := parseVersion(version)
	if !ok {
		return fmt.Errorf("%w: cannot read a version from %q", ErrUnsupported, userAgent)
	}
	want, _ := parseVersion(MinVersion)
	for i := range have {
		if have[i] != want[i] {
			if have[i] < want[i] {
				return fmt.Errorf("%w: codex %s is older than %s; update codex", ErrUnsupported, version, MinVersion)
			}
			break
		}
	}
	return nil
}

// parseVersion reads major.minor.patch, ignoring any pre-release or build suffix.
func parseVersion(v string) ([3]int, bool) {
	var out [3]int
	core, _, _ := strings.Cut(v, "-")
	core, _, _ = strings.Cut(core, "+")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// tail keeps the last limit bytes written, where errors are.
type tail struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if extra := len(t.buf) - t.limit; extra > 0 {
		t.buf = t.buf[extra:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
