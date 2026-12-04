package cli

import "testing"

func TestTUICommandsListsRunnableCommands(t *testing.T) {
	byPath := map[string]string{}
	for _, c := range tuiCommands(NewCommand("test")) {
		byPath[c.Path] = c.Short
	}
	for _, want := range []string{"task list", "repo add", "diff", "check run"} {
		if byPath[want] == "" {
			t.Errorf("%q missing or without a description: %v", want, byPath)
		}
	}
	for _, unwanted := range []string{"help", "completion", "task", "narby task list"} {
		if _, ok := byPath[unwanted]; ok {
			t.Errorf("%q listed", unwanted)
		}
	}
}
