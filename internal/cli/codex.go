package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
)

func codexCommand(version string) *cobra.Command {
	cmd := &cobra.Command{Use: "codex", Short: "Sign in to Codex and check its account", Args: cobra.NoArgs}
	cmd.AddCommand(
		command{
			use: "status", short: "Show the Codex version and signed-in account", args: cobra.NoArgs,
			timeout: quickTimeout, method: "codex.status", result: func() any { return &supervisor.CodexStatus{} },
			params: func([]string) (any, error) { return nil, nil },
			print:  func(w io.Writer, r any) error { return printCodexStatus(w, *r.(*supervisor.CodexStatus)) },
		}.build(version),
		codexLoginCommand(version),
		command{
			use: "logout", short: "Sign Codex out (Codex deletes its stored credentials)", args: cobra.NoArgs,
			timeout: quickTimeout, method: "codex.logout", result: func() any { return &supervisor.CodexStatus{} },
			params: func([]string) (any, error) { return nil, nil },
			print:  func(w io.Writer, r any) error { return printCodexStatus(w, *r.(*supervisor.CodexStatus)) },
		}.build(version),
	)
	return cmd
}

func codexLoginCommand(version string) *cobra.Command {
	var deviceCode, withAPIKey, asJSON bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to Codex with ChatGPT or an API key (Codex stores the credentials)",
		Long: "Sign in to Codex with ChatGPT. Codex runs the sign-in and stores the credentials;\n" +
			"Narby never sees them. With --json, writes the started sign-in, then the result.\n\n" +
			"With --with-api-key, reads an OpenAI API key from stdin (typed without echo at a\n" +
			"terminal) and hands it to Codex's own API-key sign-in. Codex stores the key; Narby\n" +
			"keeps no copy. Codex does not check the key until a turn uses it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if withAPIKey {
				if deviceCode {
					return usage(fmt.Errorf("--with-api-key and --device-code cannot be combined"))
				}
				key, err := readAPIKey(cmd)
				if err != nil {
					return err
				}
				var status supervisor.CodexStatus
				if err := callSupervisor(cmd, version, quickTimeout, "codex.login.apikey", map[string]string{"api_key": key}, &status); err != nil {
					return err
				}
				if asJSON {
					return writeJSON(out, status)
				}
				return printCodexStatus(out, status)
			}
			var started supervisor.CodexLoginStart
			if err := callSupervisor(cmd, version, quickTimeout, "codex.login.start", map[string]bool{"device_code": deviceCode}, &started); err != nil {
				return err
			}
			if asJSON {
				if err := writeEvent(out, started); err != nil {
					return err
				}
			}
			if started.Status != nil {
				if asJSON {
					return nil
				}
				fmt.Fprintln(out, "Already signed in.")
				return printCodexStatus(out, *started.Status)
			}
			if !asJSON {
				printLoginInstructions(cmd, *started.Login)
			}
			var status supervisor.CodexStatus
			timeout := supervisor.LoginTimeout + quickTimeout
			if err := callSupervisor(cmd, version, timeout, "codex.login.wait", map[string]string{"id": started.Login.ID}, &status); err != nil {
				return err
			}
			if asJSON {
				return writeEvent(out, status)
			}
			return printCodexStatus(out, status)
		},
	}
	cmd.Flags().BoolVar(&deviceCode, "device-code", false, "Sign in by entering a code on another device")
	cmd.Flags().BoolVar(&withAPIKey, "with-api-key", false, "Sign in with an OpenAI API key read from stdin")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

// readAPIKey reads a key from stdin: without echo at a terminal, otherwise
// the first line of what is piped in. It never prints the key.
func readAPIKey(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	var key string
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		fmt.Fprint(cmd.ErrOrStderr(), "OpenAI API key (not shown): ")
		raw, err := term.ReadPassword(f.Fd())
		fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", fmt.Errorf("read the API key: %w", err)
		}
		key = string(raw)
	} else {
		// Some terminals, such as mintty, give programs a pipe: typed
		// input would then echo.
		fmt.Fprintln(cmd.ErrOrStderr(), "Reading the API key from stdin; input is not hidden here, so pipe it in rather than typing it.")
		line, err := bufio.NewReader(io.LimitReader(in, 64<<10)).ReadString('\n')
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("read the API key from stdin: %w", err)
		}
		key = line
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", usage(fmt.Errorf("no API key on stdin; pipe it in, for example from a password manager"))
	}
	return key, nil
}

func printLoginInstructions(cmd *cobra.Command, login supervisor.CodexLogin) {
	out := cmd.OutOrStdout()
	if login.UserCode != "" {
		fmt.Fprintf(out, "Go to %s and enter the code %s\n", login.VerificationURL, login.UserCode)
	} else {
		fmt.Fprintf(out, "Sign in to Codex in your browser:\n  %s\n", login.AuthURL)
		if isTerminal(out) {
			if err := openBrowser(login.AuthURL); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "narby: could not open a browser: %v\n", err)
			}
		}
	}
	fmt.Fprintf(out, "Waiting up to %s. Ctrl+C stops waiting; the sign-in stays open until then.\n", supervisor.LoginTimeout)
}

func printCodexStatus(w io.Writer, st supervisor.CodexStatus) error {
	if !st.SignedIn {
		_, err := fmt.Fprintf(w, "Codex %s: not signed in. Run `narby codex login`.\n", st.Version)
		return err
	}
	how := map[string]string{"chatgpt": "ChatGPT", "apiKey": "an API key", "amazonBedrock": "Amazon Bedrock"}[st.Account.Type]
	if how == "" {
		how = st.Account.Type
	}
	if st.Account.Plan != "" {
		how += " (" + st.Account.Plan + ")"
	}
	if st.Account.Email != "" {
		how += " as " + st.Account.Email
	}
	if _, err := fmt.Fprintf(w, "Codex %s: signed in with %s\n", st.Version, how); err != nil {
		return err
	}
	if st.Account.Type == "apiKey" {
		fmt.Fprintln(w, "Turns are billed to that OpenAI API key; Codex checks it when a turn uses it.")
	}
	if st.RateLimitsError != "" {
		fmt.Fprintf(w, "Usage limits: not available (%s)\n", st.RateLimitsError)
	}
	for _, l := range st.RateLimits {
		name := l.Name
		if name == "" {
			name = l.ID
		}
		if name == "" {
			name = "Codex"
		}
		var parts []string
		for _, win := range l.Windows {
			parts = append(parts, formatWindow(win))
		}
		if _, err := fmt.Fprintf(w, "Usage limit %s: %s\n", name, strings.Join(parts, "; ")); err != nil {
			return err
		}
	}
	return nil
}

// formatWindow reads like "42% of 5h used, resets Oct 10 15:04".
func formatWindow(win supervisor.CodexLimitWindow) string {
	s := fmt.Sprintf("%d%%", win.UsedPercent)
	if win.WindowMinutes != nil {
		s += " of " + formatMinutes(*win.WindowMinutes)
	}
	s += " used"
	if win.ResetsAt != nil {
		s += ", resets " + win.ResetsAt.Local().Format("Jan 2 15:04")
	}
	return s
}

func formatMinutes(m int64) string {
	d := time.Duration(m) * time.Minute
	switch {
	case m%(24*60) == 0:
		return fmt.Sprintf("%dd", m/(24*60))
	case m%60 == 0:
		return fmt.Sprintf("%dh", m/60)
	}
	return d.String()
}

// openBrowser opens an https URL in the default browser without a shell.
func openBrowser(url string) error {
	if !strings.HasPrefix(url, "https://") {
		return fmt.Errorf("not opening %q: not an https URL", url)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
