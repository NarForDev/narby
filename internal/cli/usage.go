package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

func usageCommand(version string) *cobra.Command {
	cmd := command{
		use: "usage [task-id]", short: "Show the tokens each task's turns used, by provider and sign-in",
		args:    cobra.MaximumNArgs(1),
		timeout: quickTimeout, method: "usage", result: func() any { return &[]store.UsageSummary{} },
		params: func(args []string) (any, error) {
			var id int64
			if len(args) == 1 {
				var err error
				if id, err = parseID("task", args[0]); err != nil {
					return nil, err
				}
			}
			return map[string]int64{"task": id}, nil
		},
		print: func(w io.Writer, r any) error { return printUsage(w, *r.(*[]store.UsageSummary)) },
	}.build(version)
	cmd.Long = "Add up the token usage the providers reported for each task's turns. Rows are kept\n" +
		"apart by how the provider said the turns were signed in, such as a ChatGPT plan or an\n" +
		"API key. Input counts every input token, cached ones included. Claude Code's cost is\n" +
		"its own estimate for the whole conversation so far, not a bill."
	return cmd
}

func printUsage(w io.Writer, rows []store.UsageSummary) error {
	if len(rows) == 0 {
		_, err := fmt.Fprintln(w, "No usage recorded yet.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tPROVIDER\tSIGNED IN WITH\tTURNS\tINPUT\tCACHED\tOUTPUT\tEST. COST")
	for _, u := range rows {
		cost := "-"
		if u.SessionCostUSD != nil {
			cost = fmt.Sprintf("$%.4f", *u.SessionCostUSD)
		}
		fmt.Fprintf(tw, "%d %s\t%s\t%s\t%d\t%d\t%d\t%d\t%s\n", u.TaskID, transcript.Clean(u.TaskTitle), u.Provider,
			authLabel(u.Provider, u.Auth, u.Plan), u.Turns, u.InputTokens, u.CachedInputTokens, u.OutputTokens, cost)
	}
	return tw.Flush()
}

// authLabel names a sign-in as the provider reported it, without guessing
// what it does not say.
func authLabel(provider, auth, plan string) string {
	var label string
	switch {
	case auth == "":
		return "not reported"
	case provider == "codex" && auth == "chatgpt":
		label = "ChatGPT"
	case auth == "apiKey" || auth == "ANTHROPIC_API_KEY":
		label = "API key"
		if auth == "ANTHROPIC_API_KEY" {
			label += " (ANTHROPIC_API_KEY)"
		}
	case provider == "claude" && auth == "none":
		label = "no API key" // a Claude login, bearer token or cloud provider
	case provider == "ollama" && auth == "local":
		label = "local Ollama server"
	default:
		label = transcript.Clean(auth)
	}
	if plan != "" {
		label += " (" + transcript.Clean(plan) + ")"
	}
	return label
}

func claudeCommand(version string) *cobra.Command {
	cmd := &cobra.Command{Use: "claude", Short: "Check how Claude Code turns are billed", Args: cobra.NoArgs}
	cmd.AddCommand(command{
		use: "status", short: "Say whether an API key in the environment overrides your Claude Code login",
		args: cobra.NoArgs, timeout: quickTimeout, method: "claude.status",
		result: func() any { return &supervisor.ClaudeStatus{} },
		params: func([]string) (any, error) { return nil, nil },
		print:  func(w io.Writer, r any) error { return printClaudeStatus(w, *r.(*supervisor.ClaudeStatus)) },
	}.build(version))
	return cmd
}

func printClaudeStatus(w io.Writer, st supervisor.ClaudeStatus) error {
	var lines []string
	switch {
	case st.CloudProviderSet:
		lines = append(lines, "A cloud provider is selected (CLAUDE_CODE_USE_BEDROCK, _VERTEX or _FOUNDRY): Claude Code turns use its credentials.")
	case st.AuthTokenSet:
		lines = append(lines, "ANTHROPIC_AUTH_TOKEN is set: Claude Code turns send it instead of your Claude Code login.")
	case st.APIKeySet:
		lines = append(lines, "ANTHROPIC_API_KEY is set: Claude Code turns are billed to that API key, not your subscription.")
	default:
		lines = append(lines, "ANTHROPIC_API_KEY is not set: Claude Code turns use your Claude Code login.")
	}
	if st.APIKeySet && (st.CloudProviderSet || st.AuthTokenSet) {
		lines = append(lines, "ANTHROPIC_API_KEY is also set, but Claude Code prefers the credential above.")
	}
	lines = append(lines,
		"This is the supervisor's environment, which Narby passes to `claude -p`; restart the",
		"supervisor (`narby supervisor stop`) after changing it. Narby does not check that a key works.")
	for _, l := range lines {
		if _, err := fmt.Fprintln(w, l); err != nil {
			return err
		}
	}
	return nil
}
