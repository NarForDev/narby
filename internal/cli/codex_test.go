package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NarForDev/suki/internal/codex/codextest"
	"github.com/NarForDev/suki/internal/github/ghtest"
	"github.com/NarForDev/suki/internal/supervisor"
)

func TestMain(m *testing.M) {
	codextest.Main()
	ghtest.Main()
	os.Exit(m.Run())
}

// serveWithCodex runs a supervisor whose app-server is the fake.
func serveWithCodex(t *testing.T, opts codextest.Options) {
	t.Helper()
	dir := shortStateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	command := codextest.Command(t, opts)
	go func() {
		done <- supervisor.Run(ctx, supervisor.Config{Dir: dir, Version: "test-version", Codex: command})
	}()
	t.Cleanup(func() { cancel(); <-done })
	ready, err := supervisor.Connect(context.Background(), dir, "test-version", func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ready.Close()
}

func TestCodexCommands(t *testing.T) {
	serveWithCodex(t, codextest.Options{StateFile: filepath.Join(t.TempDir(), "state")})
	run := func(args ...string) string {
		t.Helper()
		out, _, err := execute(args...)
		if err != nil {
			t.Fatalf("suki %v: %v", args, err)
		}
		return out
	}
	if out := run("codex", "status"); out != "Codex 0.159.2: not signed in. Run `suki codex login`.\n" {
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
