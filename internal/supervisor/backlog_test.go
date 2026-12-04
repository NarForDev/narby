package supervisor

import (
	"slices"
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
)

func ptr[T any](v T) *T { return &v }

func TestEditTaskAndFilterTheBacklogOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var project ProjectView
	must(t, call(t, dir, "project.add", projectAddParams{Path: newRepo(t, "")}, &project))
	var a, b, c TaskView
	for _, x := range []struct {
		title string
		task  *TaskView
	}{{"A", &a}, {"B", &b}, {"C", &c}} {
		must(t, call(t, dir, "task.create", taskCreateParams{Project: project.ID, Title: x.title}, x.task))
	}

	var edited TaskView
	must(t, call(t, dir, "task.edit", taskEditParams{ID: a.ID, Title: ptr("  A2 "), Description: ptr("why"), Priority: ptr(1),
		AddLabels: []string{"Bug", "ui"}, AddDeps: []int64{b.ID}}, &edited))
	if edited.Title != "A2" || edited.Description != "why" || edited.Priority != 1 || !slices.Equal(edited.Labels, []string{"bug", "ui"}) ||
		!slices.Equal(edited.Blockers, []int64{b.ID}) || edited.Goal == nil {
		t.Fatalf("edited: %+v", edited)
	}
	must(t, call(t, dir, "task.edit", taskEditParams{ID: c.ID, Priority: ptr(4), AddLabels: []string{"bug"}}, nil))

	for name, c := range map[string]struct {
		p    taskEditParams
		code string
	}{
		"empty title":  {taskEditParams{ID: a.ID, Title: ptr(" ")}, "bad_request"},
		"long text":    {taskEditParams{ID: a.ID, Description: ptr(strings.Repeat("x", maxDescription+1))}, "bad_request"},
		"priority":     {taskEditParams{ID: a.ID, Priority: ptr(5)}, "bad_request"},
		"label":        {taskEditParams{ID: a.ID, AddLabels: []string{"a,b"}}, "bad_request"},
		"cycle":        {taskEditParams{ID: b.ID, AddDeps: []int64{a.ID}}, "conflict"},
		"unknown dep":  {taskEditParams{ID: a.ID, AddDeps: []int64{999}}, "not_found"},
		"unknown task": {taskEditParams{ID: 999}, "not_found"},
	} {
		if err := call(t, dir, "task.edit", c.p, nil); errCode(err) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}

	ids := func(p taskListParams) []int64 {
		var list []TaskView
		must(t, call(t, dir, "task.list", p, &list))
		var out []int64
		for _, v := range list {
			out = append(out, v.ID)
		}
		return out
	}
	if got := ids(taskListParams{Sort: "priority"}); !slices.Equal(got, []int64{c.ID, a.ID, b.ID}) {
		t.Fatalf("by priority: %v", got)
	}
	if got := ids(taskListParams{Label: "BUG"}); !slices.Equal(got, []int64{a.ID, c.ID}) {
		t.Fatalf("label bug: %v", got)
	}
	if err := call(t, dir, "task.list", taskListParams{Sort: "title"}, nil); errCode(err) != "bad_request" {
		t.Fatalf("bad sort: %v", err)
	}

	// Finishing the dependency unblocks the task.
	must(t, call(t, dir, "task.start", taskStartParams{ID: b.ID}, nil))
	must(t, call(t, dir, "task.done", idParams{ID: b.ID}, nil))
	var shown TaskView
	must(t, call(t, dir, "task.show", idParams{ID: a.ID}, &shown))
	if len(shown.Blockers) != 0 || !slices.Equal(shown.DependsOn, []int64{b.ID}) {
		t.Fatalf("after the dependency is done: %+v", shown)
	}
}
