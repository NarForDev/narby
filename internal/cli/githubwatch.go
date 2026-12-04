package cli

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// githubWatchCommands poll task pull requests: `narby github watch` and the rest.
func githubWatchCommands(version string) []*cobra.Command {
	repoID := func(args []string) (int64, error) { return parseID("repository", args[0]) }
	var interval time.Duration
	var limit int
	return []*cobra.Command{
		command{
			use: "watch <repo-id>", short: "Poll the repository's task pull requests for changes while the supervisor runs",
			args: cobra.ExactArgs(1), timeout: quickTimeout, method: "github.watch",
			result: func() any { return &supervisor.WatchStatus{} },
			flags: func(cmd *cobra.Command) {
				cmd.Long = "Polls, with your gh sign-in, the pull request of each active task in the repository\n" +
					"for state, review, check, comment and review changes, and records each change once\n" +
					"in the task's attention. Polling only reads from GitHub. It runs while the supervisor\n" +
					"does, waits out a nearly used-up rate limit, and backs off after failures."
				cmd.Flags().DurationVar(&interval, "interval", 5*time.Minute, "How often to poll (at least 1m)")
			},
			params: func(args []string) (any, error) {
				id, err := repoID(args)
				return map[string]int64{"repo": id, "interval_seconds": int64(interval / time.Second)}, err
			},
			print: func(w io.Writer, r any) error {
				st := r.(*supervisor.WatchStatus)
				_, err := fmt.Fprintf(w, "Polling %s every %s\n", transcript.Clean(st.Name), time.Duration(st.IntervalSeconds)*time.Second)
				return err
			},
		}.build(version),
		command{
			use: "unwatch <repo-id>", short: "Stop polling the repository", args: cobra.ExactArgs(1), timeout: quickTimeout,
			method: "github.unwatch", result: newMap,
			params: func(args []string) (any, error) {
				id, err := repoID(args)
				return map[string]int64{"repo": id}, err
			},
			print: func(w io.Writer, r any) error {
				if watched, _ := (*r.(*map[string]any))["watched"].(bool); !watched {
					_, err := fmt.Fprintln(w, "The repository was not being polled.")
					return err
				}
				_, err := fmt.Fprintln(w, "Stopped polling")
				return err
			},
		}.build(version),
		command{
			use: "watches", short: "List polled repositories and how polling is going", args: cobra.NoArgs, timeout: quickTimeout,
			method: "github.watches", result: func() any { return &[]supervisor.WatchStatus{} },
			params: func([]string) (any, error) { return nil, nil },
			print: func(w io.Writer, r any) error {
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "REPO\tNAME\tEVERY\tLAST POLL\tNEXT POLL\tSTATUS")
				for _, st := range *r.(*[]supervisor.WatchStatus) {
					status := "ok"
					if st.LastError != "" {
						status = transcript.Clean(st.LastError)
					}
					fmt.Fprintf(t, "%d\t%s\t%s\t%s\t%s\t%s\n", st.Repo, transcript.Clean(st.Name), time.Duration(st.IntervalSeconds)*time.Second,
						clock(st.LastPoll), clock(st.NextPoll), status)
				}
				return t.Flush()
			},
		}.build(version),
		command{
			use: "poll <repo-id>", short: "Poll the repository's task pull requests once, now", args: cobra.ExactArgs(1),
			timeout: 10 * quickTimeout, method: "github.poll", result: func() any { return &supervisor.PollResult{} },
			params: func(args []string) (any, error) {
				id, err := repoID(args)
				return map[string]int64{"repo": id}, err
			},
			print: func(w io.Writer, r any) error {
				p := r.(*supervisor.PollResult)
				if p.RateLimited {
					_, err := fmt.Fprintf(w, "Skipped: the GitHub rate limit is nearly used up until %s\n", clock(p.ResumeAt))
					return err
				}
				_, err := fmt.Fprintf(w, "Read %d pull request(s); %d new event(s)\n", p.PullsRead, p.Events)
				return err
			},
		}.build(version),
		command{
			use: "events <task-id>", short: "List the pull request changes polling recorded for a task", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "github.events", result: func() any { return &[]store.GitHubEvent{} },
			flags: func(cmd *cobra.Command) { cmd.Flags().IntVar(&limit, "limit", 50, "The most to list, newest first") },
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"task": id, "limit": limit}, err
			},
			print: func(w io.Writer, r any) error {
				events := *r.(*[]store.GitHubEvent)
				if len(events) == 0 {
					_, err := fmt.Fprintln(w, "No events.")
					return err
				}
				for _, e := range events {
					fmt.Fprintf(w, "%s  %s  %s\n", e.At.Local().Format("2006-01-02 15:04"), transcript.Clean(e.Summary), transcript.Clean(e.URL))
				}
				return nil
			},
		}.build(version),
	}
}

func clock(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.Local().Format("15:04:05")
}
