package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/github/ghtest"
	"github.com/NarForDev/narby/internal/supervisor"
)

func TestMain(m *testing.M) {
	codextest.Main()
	ghtest.Main()
	os.Exit(m.Run())
}

// serveWithCodex runs a supervisor whose app-server is the fake and whose gh
// is gh (a fakeGH), if given.
func serveWithCodex(t *testing.T, opts codextest.Options, gh ...string) {
	t.Helper()
	dir := shortStateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	cfg := offline(t, supervisor.Config{Dir: dir, Version: "test-version", Codex: codextest.Command(t, opts)})
	if len(gh) > 0 {
		cfg.GH = gh[0]
	}
	go func() { done <- supervisor.Run(ctx, cfg) }()
	t.Cleanup(func() { cancel(); <-done })
	ready, err := supervisor.Connect(context.Background(), dir, "test-version", func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ready.Close()
}

// offline points cfg's Ollama, Claude Code and gh where nothing answers, so
// tests never reach a developer's real ones.
func offline(t *testing.T, cfg supervisor.Config) supervisor.Config {
	missing := t.TempDir()
	cfg.Ollama = "http://127.0.0.1:1"
	cfg.Claude = []string{filepath.Join(missing, "claude")}
	cfg.GH = filepath.Join(missing, "gh")
	return cfg
}

// fakeGH is the path of the gh executable fake answers as.
func fakeGH(fake *ghtest.Fake) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(fake.Dir, "gh.exe")
	}
	return filepath.Join(fake.Dir, "gh")
}

func TestCodexCommands(t *testing.T) {
	serveWithCodex(t, codextest.Options{StateFile: filepath.Join(t.TempDir(), "state")})
	run := func(args ...string) string {
		t.Helper()
		out, _, err := execute(args...)
		if err != nil {
			t.Fatalf("narby %v: %v", args, err)
		}
		return out
	}
	if out := run("codex", "status"); out != "Codex 0.159.2: not signed in. Run `narby codex login`.\n" {
		t.Fatalf("status: %q", out)
	}
	out := run("codex", "login")
	for _, want := range []string{"https://auth.example.test/login", "signed in with ChatGPT (plus) as dev@example.test"} {
		if !strings.Contains(out, want) {
			t.Fatalf("login output lacks %q: %q", want, out)
		}
	}
	if out := run("codex", "login"); !strings.HasPrefix(out, "Already signed in.") {
		t.Fatalf("second login: %q", out)
	}
	var st supervisor.CodexStatus
	if err := json.Unmarshal([]byte(run("codex", "status", "--json")), &st); err != nil || !st.SignedIn || st.Account.Plan != "plus" {
		t.Fatalf("status --json: %+v %v", st, err)
	}
	if out := run("codex", "logout"); !strings.Contains(out, "not signed in") {
		t.Fatalf("logout: %q", out)
	}

	// --json writes the started sign-in, then the result.
	decoder := json.NewDecoder(strings.NewReader(run("codex", "login", "--device-code", "--json")))
	var started supervisor.CodexLoginStart
	if err := decoder.Decode(&started); err != nil || started.Login == nil || started.Login.UserCode == "" {
		t.Fatalf("started: %+v %v", started, err)
	}
	if err := decoder.Decode(&st); err != nil || !st.SignedIn {
		t.Fatalf("result: %+v %v", st, err)
	}
}

func TestCodexLoginFailureIsAnError(t *testing.T) {
	serveWithCodex(t, codextest.Options{LoginError: "access denied"})
	if _, _, err := execute("codex", "login"); err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("got %v", err)
	}
}

func TestOpenBrowserRefusesNonHTTPS(t *testing.T) {
	for _, url := range []string{"http://example.test", "file:///etc/passwd", "calc.exe"} {
		if openBrowser(url) == nil {
			t.Errorf("opened %q", url)
		}
	}
}
