// Package supervisor owns Narby's long-lived local process: one instance per
// user, holding the database and answering clients over internal/ipc.
//
// It is crash-only: correctness never depends on a clean shutdown. The OS
// releases the instance lock when the process dies, and every start marks a
// previous unfinished run as crashed.
package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NarForDev/narby/internal/agent"
	"github.com/NarForDev/narby/internal/ipc"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/workspace"
)

// IdleTimeout is how long a supervisor with no clients keeps running.
const IdleTimeout = 10 * time.Minute

var (
	ErrAlreadyRunning = errors.New("another supervisor is already running")
	ErrNotRunning     = errors.New("supervisor is not running")
)

type Config struct {
	Dir         string
	Version     string
	IdleTimeout time.Duration
	// Codex is the command that starts `codex app-server`; nil means
	// codex.DefaultCommand. Tests substitute a fake.
	Codex []string
	// Claude is the command that starts Claude Code; nil means
	// claude.DefaultCommand. Tests substitute a fake.
	Claude []string
	// Ollama is the Ollama server's URL; "" means OLLAMA_HOST or
	// ollama.DefaultHost. Tests substitute a fake.
	Ollama string
	// GH is the GitHub CLI executable; "" means gh on PATH.
	GH string
	// Providers, if not nil, replaces Codex, Claude and Ollama; the first is
	// the default. Tests substitute fakes.
	Providers []agent.Provider
}

// Status is the "status" response: identity, health, and resource use.
type Status struct {
	PID           int        `json:"pid"`
	Version       string     `json:"version"`
	Protocol      int        `json:"protocol"`
	StartedAt     time.Time  `json:"started_at"`
	UptimeSeconds int64      `json:"uptime_seconds"`
	StateDir      string     `json:"state_dir"`
	Goroutines    int        `json:"goroutines"`
	HeapBytes     uint64     `json:"heap_bytes"`
	LastCrash     *time.Time `json:"last_crash"`
	Operations    int64      `json:"operations_in_progress"`
}

func socketPath(dir string) string { return filepath.Join(dir, "supervisor.sock") }
func lockPath(dir string) string   { return filepath.Join(dir, "supervisor.lock") }
func logPath(dir string) string    { return filepath.Join(dir, "supervisor.log") }

// checkSocketPath refuses a state directory whose socket path is longer
// than a Unix socket address holds, which the OS reports only as "invalid
// argument".
func checkSocketPath(dir string) error {
	limit := 108 // Linux and Windows
	switch runtime.GOOS {
	case "darwin", "ios", "freebsd", "netbsd", "openbsd", "dragonfly":
		limit = 103 // 104 including the terminating NUL
	}
	if path := socketPath(dir); len(path) > limit {
		return fmt.Errorf("the supervisor socket path %s is %d bytes, longer than the %d this system allows; set NARBY_STATE_DIR to a shorter directory",
			path, len(path), limit)
	}
	return nil
}

// ensureStateDir creates dir if it does not exist, private to the current
// user, and refuses a directory other users can write to: whoever can plant
// files there can connect to the supervisor or impersonate it. An existing
// empty directory, which holds nothing planted yet, is made private too;
// checkStateDir still refuses it if someone else owns it.
func ensureStateDir(dir string) error {
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := restrictNewStateDir(dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if isEmptyDir(dir) {
		_ = restrictNewStateDir(dir) // on failure checkStateDir says why
	}
	return checkStateDir(dir)
}

func isEmptyDir(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return errors.Is(err, io.EOF)
}

// LogPath is where a launched supervisor in dir writes its log.
func LogPath(dir string) string { return logPath(dir) }

// DefaultDir is NARBY_STATE_DIR if set, otherwise the per-user local state
// directory (%LOCALAPPDATA%\narby on Windows, $XDG_STATE_HOME/narby or
// ~/.local/state/narby elsewhere).
func DefaultDir() (string, error) {
	if dir := os.Getenv("NARBY_STATE_DIR"); dir != "" {
		return dir, nil
	}
	if runtime.GOOS == "windows" {
		base, err := os.UserCacheDir() // %LOCALAPPDATA%: local, not roaming
		return filepath.Join(base, "narby"), err
	}
	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, "narby"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "narby"), err
}

type supervisor struct {
	cfg       Config
	store     *store.Store
	ws        *workspace.Manager
	startedAt time.Time
	stopOnce  sync.Once
	stop      chan struct{}
	// ops is cancelled at shutdown so long operations (git) stop promptly;
	// whatever they leave half-done is reconciled on the next start.
	ops      context.Context
	busy     atomic.Int64
	server   *ipc.Server
	handlers map[string]func(json.RawMessage) (any, error)
	agents   *agent.Manager

	loginMu sync.Mutex
	login   *signIn // the latest sign-in, finished or not

	// queueMu orders queuing a message with starting the next queued one.
	queueMu sync.Mutex

	watch watcher // GitHub polling loops

	// planMu guards planTurns: the turn given each task's approved plan
	// (task id → turn id), until it ends.
	planMu    sync.Mutex
	planTurns map[int64]int64

	// delegateMu orders starting delegated tasks, so no more than MaxRunningDelegations run.
	delegateMu sync.Mutex
}

// Run serves until ctx is cancelled, a client requests shutdown, or no client
// has connected for cfg.IdleTimeout.
func Run(ctx context.Context, cfg Config) (err error) {
	if err := checkSocketPath(cfg.Dir); err != nil {
		return err
	}
	if err := ensureStateDir(cfg.Dir); err != nil {
		return err
	}
	lock, err := acquireInstance(lockPath(cfg.Dir))
	if errors.Is(err, errLocked) {
		return ErrAlreadyRunning
	}
	if err != nil {
		return fmt.Errorf("lock %s: %w", lockPath(cfg.Dir), err)
	}
	defer lock.release()
	if err := lock.writePID(os.Getpid()); err != nil {
		return err
	}

	// Holding the lock proves any socket file is left over from a crash.
	if err := os.Remove(socketPath(cfg.Dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := store.Open(filepath.Join(cfg.Dir, "narby.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	ops, cancelOps := context.WithCancel(context.Background())
	defer cancelOps()
	ws, err := workspace.New(db, filepath.Join(cfg.Dir, "wt"))
	if err != nil {
		return err
	}
	// Turns left running by a crashed supervisor cannot continue: their
	// app-servers died with it.
	if n, err := db.RecoverTurns(time.Now()); err != nil {
		return err
	} else if n > 0 {
		log.Printf("marked %d interrupted turn(s) as lost", n)
	}
	s := &supervisor{cfg: cfg, store: db, ws: ws, startedAt: time.Now(), stop: make(chan struct{}), ops: ops, planTurns: map[int64]int64{}}
	s.agents = agent.New(agent.Config{Store: db, Providers: providers(cfg), Ops: ops, Track: s.track, Ended: s.turnEnded})
	s.handlers = s.taskHandlers()
	maps.Copy(s.handlers, s.codexHandlers())
	maps.Copy(s.handlers, s.diagnosticsHandlers())
	maps.Copy(s.handlers, s.agentHandlers())
	maps.Copy(s.handlers, s.checkHandlers())
	maps.Copy(s.handlers, s.sessionHandlers())
	maps.Copy(s.handlers, s.snippetHandlers())
	maps.Copy(s.handlers, s.memoryHandlers())
	maps.Copy(s.handlers, s.delegateHandlers())
	maps.Copy(s.handlers, s.configHandlers())
	maps.Copy(s.handlers, s.copyHandlers())
	maps.Copy(s.handlers, s.attachmentHandlers())
	maps.Copy(s.handlers, s.archiveHandlers())
	maps.Copy(s.handlers, s.attentionHandlers())
	maps.Copy(s.handlers, s.reviewHandlers())
	maps.Copy(s.handlers, s.backlogHandlers())
	maps.Copy(s.handlers, s.scriptHandlers())
	maps.Copy(s.handlers, s.usageHandlers())
	maps.Copy(s.handlers, s.settingsHandlers())
	maps.Copy(s.handlers, s.presetHandlers())
	maps.Copy(s.handlers, s.commentHandlers())
	maps.Copy(s.handlers, s.agentReviewHandlers())
	maps.Copy(s.handlers, s.planHandlers())
	maps.Copy(s.handlers, s.personalityHandlers())
	maps.Copy(s.handlers, s.instructionHandlers())
	maps.Copy(s.handlers, s.chatHandlers())
	maps.Copy(s.handlers, s.branchHandlers())
	maps.Copy(s.handlers, s.githubHandlers())
	maps.Copy(s.handlers, s.prHandlers())
	maps.Copy(s.handlers, s.todoHandlers())
	maps.Copy(s.handlers, s.mergeHandlers())
	maps.Copy(s.handlers, s.stackHandlers())
	maps.Copy(s.handlers, s.watchHandlers())
	runID, err := db.StartRun(os.Getpid(), cfg.Version, s.startedAt)
	if err != nil {
		return err
	}
	// Every return from here on is a clean exit, including startup failures.
	defer func() {
		if endErr := db.EndRun(runID, time.Now()); err == nil {
			err = endErr
		}
	}()
	listener, err := net.Listen("unix", socketPath(cfg.Dir))
	if err != nil {
		return err
	}
	defer os.Remove(socketPath(cfg.Dir))
	if err := restrictSocket(socketPath(cfg.Dir)); err != nil {
		listener.Close()
		return err
	}

	server := ipc.NewServer(cfg.Version, s.handle)
	s.server = server
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	// Reconcile after serving so clients are not kept waiting on slow git. It
	// counts as busy, and per-repository locks order it with new requests.
	reconciled := make(chan struct{})
	done := s.track()
	go func() {
		defer close(reconciled)
		defer done()
		if err := s.ws.Reconcile(ops); err != nil {
			log.Printf("reconcile workspaces: %v", err) // left pending; retried next start
		}
		s.recoverDelegations() // after reconciling: it may start worktrees
	}()
	log.Printf("supervisor %s (pid %d) serving %s", cfg.Version, os.Getpid(), socketPath(cfg.Dir))
	s.startWatches()

	err = s.wait(ctx, server, served)
	cancelOps()
	s.waitWatches()  // polling loops end with ops
	s.agents.Close() // running turns end, closing their followers' streams; no new ones start
	server.Close(5 * time.Second)
	<-reconciled
	log.Printf("supervisor stopped")
	return err
}

// acquireInstance retries briefly because `narby supervisor stop` probes the
// lock by holding it for a moment; only a lock held throughout means another
// supervisor is running.
func acquireInstance(path string) (*instanceLock, error) {
	for attempt := 1; ; attempt++ {
		lock, err := lockInstance(path)
		if !errors.Is(err, errLocked) || attempt == 5 {
			return lock, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *supervisor) wait(ctx context.Context, server *ipc.Server, served <-chan error) error {
	var tick <-chan time.Time // nil when idle exit is disabled: never fires
	if s.cfg.IdleTimeout > 0 {
		ticker := time.NewTicker(min(max(s.cfg.IdleTimeout/2, 10*time.Millisecond), 30*time.Second))
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-s.stop:
			return nil
		case err := <-served:
			return err
		case now := <-tick:
			if server.IdleFor(now) >= s.cfg.IdleTimeout && s.busy.Load() == 0 {
				log.Printf("no clients for %s; exiting", s.cfg.IdleTimeout)
				return nil
			}
		}
	}
}

type shutdownParams struct {
	// IfIdle refuses while operations are in progress (used for upgrades).
	IfIdle bool `json:"if_idle"`
}

func (s *supervisor) handle(method string, params json.RawMessage) (any, error) {
	switch method {
	case "status":
		return s.status()
	case "shutdown":
		var p shutdownParams
		if len(params) > 0 {
			if err := decode(params, &p); err != nil {
				return nil, err
			}
		}
		// The requester's own connection is one; any other client, even one
		// whose request has not reached track() yet, means not idle.
		if n, others := s.busy.Load(), s.server.OpenConns()-1; p.IfIdle && (n > 0 || others > 0) {
			return nil, ipc.Errorf("busy", "%d operation(s) in progress, %d other client(s) connected", n, others)
		}
		s.stopOnce.Do(func() { close(s.stop) })
		return struct{}{}, nil
	}
	if handler, ok := s.handlers[method]; ok {
		result, err := handler(params)
		return result, translate(err)
	}
	return nil, ipc.Errorf("unknown_method", "unknown method %q", method)
}

// track counts an operation that must finish before an idle exit or upgrade.
func (s *supervisor) track() func() {
	s.busy.Add(1)
	return func() { s.busy.Add(-1) }
}

func (s *supervisor) status() (Status, error) {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	st := Status{
		PID:           os.Getpid(),
		Version:       s.cfg.Version,
		Protocol:      ipc.ProtocolVersion,
		StartedAt:     s.startedAt,
		UptimeSeconds: int64(time.Since(s.startedAt).Seconds()),
		StateDir:      s.cfg.Dir,
		Goroutines:    runtime.NumGoroutine(),
		HeapBytes:     mem.HeapAlloc,
		Operations:    s.busy.Load(),
	}
	crash, ok, err := s.store.LastCrash()
	if err != nil {
		return Status{}, err
	}
	if ok {
		st.LastCrash = &crash
	}
	return st, nil
}

// Connect returns a client for a supervisor of the given build version in dir,
// calling launch to start one if none is reachable. A supervisor from another
// build is asked to exit if it is idle, then replaced. A handshake rejection
// is returned without launching.
func Connect(ctx context.Context, dir, version string, launch func() error) (*ipc.Client, error) {
	if err := checkSocketPath(dir); err != nil {
		return nil, err // launching would fail the same way
	}
	if err := ensureStateDir(dir); err != nil {
		return nil, err // launching would fail the same way
	}
	client, err := dial(ctx, dir)
	if isRejection(err) {
		return nil, err
	}
	if err == nil {
		if client.ServerVersion == version {
			return client, nil
		}
		if err := replace(ctx, dir, client, version); err != nil {
			return nil, err
		}
	}
	if err := launch(); err != nil {
		return nil, fmt.Errorf("start supervisor: %w", err)
	}
	// Before it listens, a supervisor checks, backs up and migrates its
	// database, which can take a while on a large database or a busy disk. Wait
	// as long as ctx allows while it is alive, which holding the instance lock
	// proves, but not for one that has exited or never started.
	launched := time.Now()
	for {
		time.Sleep(50 * time.Millisecond)
		client, err = dial(ctx, dir)
		if err == nil || isRejection(err) {
			return client, err
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("supervisor did not respond in time (log: %s): %w", logPath(dir), err)
		}
		if time.Since(launched) < startGrace {
			continue // it may not have taken the lock yet
		}
		if _, running, lockErr := lockOwner(dir); !running {
			return nil, fmt.Errorf("supervisor is not running (log: %s): %w", logPath(dir), errors.Join(err, lockErr))
		}
	}
}

// startGrace is how long a launched supervisor has to take the instance lock.
var startGrace = 5 * time.Second

// replace asks an idle supervisor from another build to exit, then waits for
// it to go. A client that disconnected a moment ago can still count as
// connected, so a busy refusal is retried briefly before giving up.
func replace(ctx context.Context, dir string, client *ipc.Client, version string) error {
	old := client.ServerVersion
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := client.Call(ctx, "shutdown", shutdownParams{IfIdle: true}, nil)
		client.Close()
		var ipcErr *ipc.Error
		if err == nil || !errors.As(err, &ipcErr) || ipcErr.Code != "busy" || time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("supervisor %q is running and cannot be replaced by %q yet: %w", old, version, err)
			}
			return waitExit(dir)
		}
		time.Sleep(100 * time.Millisecond)
		if client, err = dial(ctx, dir); err != nil {
			return waitExit(dir) // it exited on its own meanwhile
		}
	}
}

// Dial connects to the supervisor running in dir, of any build version,
// without starting or replacing one.
func Dial(ctx context.Context, dir string) (*ipc.Client, error) { return dial(ctx, dir) }

// CheckStateDir reports why the existing directory dir cannot serve as the
// state directory: its socket path is too long, or others could control it.
func CheckStateDir(dir string) error {
	if err := checkSocketPath(dir); err != nil {
		return err
	}
	return checkStateDir(dir)
}

// dial checks the state directory first: a socket in a directory others can
// write to may be theirs, and requests can carry secrets such as an API key.
func dial(ctx context.Context, dir string) (*ipc.Client, error) {
	if err := CheckStateDir(dir); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return ipc.Dial(ctx, socketPath(dir))
}

func isRejection(err error) bool {
	var ipcErr *ipc.Error
	return errors.As(err, &ipcErr)
}

// Stop asks the supervisor in dir to shut down and waits until it has exited.
// With force, it kills the process holding the instance lock instead.
func Stop(ctx context.Context, dir string, force bool) error {
	// Another user could have written the PID that --force kills; an empty
	// directory holds none.
	if err := checkStateDir(dir); err != nil && !isEmptyDir(dir) {
		return err
	}
	pid, running, err := lockOwner(dir)
	if err != nil {
		return err
	}
	if !running {
		return ErrNotRunning
	}
	if force {
		process, err := os.FindProcess(pid)
		if err != nil {
			return err
		}
		if err := process.Kill(); err != nil {
			return fmt.Errorf("kill supervisor pid %d: %w", pid, err)
		}
	} else {
		client, err := dial(ctx, dir)
		if isRejection(err) {
			return fmt.Errorf("supervisor pid %d is from an incompatible narby version (%w); use --force", pid, err)
		}
		if err != nil {
			return fmt.Errorf("supervisor pid %d is not responding (%w); use --force", pid, err)
		}
		err = client.Call(ctx, "shutdown", nil, nil)
		client.Close()
		if err != nil {
			return err
		}
	}
	return waitExit(dir)
}

// waitExit waits until no supervisor holds the lock in dir.
func waitExit(dir string) error {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, running, err := lockOwner(dir); err != nil || !running {
			return err
		}
	}
	return errors.New("supervisor did not exit within 10s")
}

// lockOwner reports whether a supervisor holds the lock in dir, and its pid.
func lockOwner(dir string) (int, bool, error) {
	lock, err := lockInstance(lockPath(dir))
	if err == nil {
		lock.release()
		return 0, false, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if !errors.Is(err, errLocked) {
		return 0, false, err
	}
	// The owner writes its PID just after locking; allow for that moment.
	for attempt := 1; ; attempt++ {
		pid, err := readLockPID(lockPath(dir))
		if err == nil || attempt == 20 {
			return pid, true, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// providers are the agents tasks can run, the default first.
func providers(cfg Config) []agent.Provider {
	if cfg.Providers != nil {
		return cfg.Providers
	}
	return []agent.Provider{agent.Codex(cfg.Codex, cfg.Version), agent.Claude(cfg.Claude),
		agent.Ollama(cfg.Ollama, filepath.Join(cfg.Dir, "ollama"))}
}
