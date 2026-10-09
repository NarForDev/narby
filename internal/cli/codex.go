package cli

import (
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/NarForDev/suki/internal/supervisor"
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
	var deviceCode, asJSON bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign in to Codex with ChatGPT (Codex stores the credentials)",
		Long: "Sign in to Codex with ChatGPT. Codex runs the sign-in and stores the credentials;\n" +
			"Suki never sees them. With --json, writes the started sign-in, then the result.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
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
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write structured JSON")
	return cmd
}

func printLoginInstructions(cmd *cobra.Command, login supervisor.CodexLogin) {
	out := cmd.OutOrStdout()
	if login.UserCode != "" {
		fmt.Fprintf(out, "Go to %s and enter the code %s\n", login.VerificationURL, login.UserCode)
	} else {
		fmt.Fprintf(out, "Sign in to Codex in your browser:\n  %s\n", login.AuthURL)
		if isTerminal(out) {
			if err := openBrowser(login.AuthURL); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "suki: could not open a browser: %v\n", err)
			}
		}
	}
	fmt.Fprintf(out, "Waiting up to %s. Ctrl+C stops waiting; the sign-in stays open until then.\n", supervisor.LoginTimeout)
}

func printCodexStatus(w io.Writer, st supervisor.CodexStatus) error {
	if !st.SignedIn {
		_, err := fmt.Fprintf(w, "Codex %s: not signed in. Run `suki codex login`.\n", st.Version)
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
	_, err := fmt.Fprintf(w, "Codex %s: signed in with %s\n", st.Version, how)
	return err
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
