package cli

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/transcript"
)

// chatSubcommands manage a task's chats: several conversations sharing its
// worktree, of which one at a time runs a turn. `narby chat <task>` addresses
// the current chat, or another with --chat.
func chatSubcommands(version string) []*cobra.Command {
	var provider string
	var from, at int64
	newChat := func() any { return &store.Session{} }
	return []*cobra.Command{
		command{
			use: "list <task-id>", short: "List the task's chats", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "chat.list", result: func() any { return &[]store.ChatInfo{} },
			params: taskArg,
			print: func(w io.Writer, r any) error {
				chats := *r.(*[]store.ChatInfo)
				if len(chats) == 0 {
					_, err := fmt.Fprintln(w, "No chats yet; the first starts with the task's first message.")
					return err
				}
				t := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintln(t, "CHAT\tPROVIDER\tTURNS\tLAST TURN\tFORK")
				for _, c := range chats {
					mark := " "
					if c.Current {
						mark = "*"
					}
					last := "-"
					if c.Running {
						last = "running"
					} else if !c.ActiveAt.IsZero() {
						last = c.ActiveAt.Format(time.DateTime)
					}
					fork := c.Fork.Label()
					if fork == "" {
						fork = "-"
					}
					fmt.Fprintf(t, "%s%d\t%s\t%d\t%s\t%s\n", mark, c.ID, transcript.Clean(c.Provider), c.Turns, last, fork)
				}
				if err := t.Flush(); err != nil {
					return err
				}
				_, err := fmt.Fprintln(w, "* current: `narby chat <task>` sends there; --chat <id> sends to another.")
				return err
			},
		}.build(version),
		command{
			use: "new <task-id>", short: "Start a new chat in the task's worktree and make it current", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "chat.new", result: newChat,
			flags: func(cmd *cobra.Command) {
				cmd.Flags().StringVar(&provider, "provider", "", "Provider of the new chat (default: the current chat's, with its settings)")
			},
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"task": id, "provider": provider}, err
			},
			print: printChat("Started"),
		}.build(version),
		command{
			use: "select <task-id> <chat-id>", short: "Make one of the task's chats current", args: cobra.ExactArgs(2),
			timeout: quickTimeout, method: "chat.select", result: newChat,
			params: func(args []string) (any, error) {
				task, err := parseID("task", args[0])
				if err != nil {
					return nil, err
				}
				chat, err := parseID("chat", args[1])
				return map[string]any{"task": task, "chat": chat}, err
			},
			print: printChat("Selected"),
		}.build(version),
		command{
			use: "fork <task-id>", short: "Copy a chat into a new, current chat that continues it separately", args: cobra.ExactArgs(1),
			timeout: quickTimeout, method: "chat.fork", result: newChat,
			flags: func(cmd *cobra.Command) {
				cmd.Flags().Int64Var(&from, "chat", 0, "The chat `id` to fork (default: the current chat; see narby chat list)")
				cmd.Flags().Int64Var(&at, "at", 0, "Fork as of this event sequence (default: the latest); earlier than the latest replays history as text")
				cmd.Flags().StringVar(&provider, "provider", "", "Continue with this provider (default: the chat's); another provider gets the history as text and its default settings")
			},
			params: func(args []string) (any, error) {
				id, err := parseID("task", args[0])
				return map[string]any{"task": id, "chat": from, "at": at, "provider": provider}, err
			},
			print: printChat("Created"),
		}.build(version),
	}
}

func taskArg(args []string) (any, error) {
	id, err := parseID("task", args[0])
	return map[string]int64{"task": id}, err
}

func printChat(verb string) func(io.Writer, any) error {
	return func(w io.Writer, r any) error {
		c := r.(*store.Session)
		line := fmt.Sprintf("%s chat %d (%s) on task %d; it is now current.", verb, c.ID, transcript.Clean(c.Provider), c.TaskID)
		if label := c.Fork.Label(); label != "" {
			line = fmt.Sprintf("%s chat %d (%s) on task %d, %s; it is now current.", verb, c.ID, transcript.Clean(c.Provider), c.TaskID, label)
		}
		_, err := fmt.Fprintln(w, line)
		return err
	}
}
