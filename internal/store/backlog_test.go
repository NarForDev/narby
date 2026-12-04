package store

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func TestEditTaskBacklogFields(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, a := newTask(t, s)
	b, err := s.CreateTask(p.ID, "B", "b", Goal{}, now)
	must(t, err)
	c, err := s.CreateTask(p.ID, "C", "c", Goal{}, now)
	must(t, err)
	if task, _ := s.Task(a); task.Description != "" || task.Priority != 0 || len(task.Labels) != 0 || len(task.DependsOn) != 0 || task.Labels == nil {
		t.Fatalf("new task: %+v", task)
	}

	title, desc, prio := "Fix login fast", "Users time out", 3
	must(t, s.EditTask(a, TaskEdit{Title: &title, Description: &desc, Priority: &prio,
		AddLabels: []string{"ui", "bug", "ui"}, AddDeps: []int64{c, b}}, now))
	task, _ := s.Task(a)
	if task.Title != title || task.Slug != "fix-login" || task.Description != desc || task.Priority != 3 ||
		!slices.Equal(task.Labels, []string{"bug", "ui"}) || !slices.Equal(task.DependsOn, []int64{b, c}) {
		t.Fatalf("edited: %+v", task)
	}
	must(t, s.EditTask(a, TaskEdit{RemoveLabels: []string{"ui", "nope"}, RemoveDeps: []int64{c}}, now))
	if task, _ := s.Task(a); !slices.Equal(task.Labels, []string{"bug"}) || !slices.Equal(task.DependsOn, []int64{b}) {
		t.Fatalf("after removals: %+v", task)
	}

	// c -> b -> a would close a loop through a -> b.
	must(t, s.EditTask(b, TaskEdit{AddDeps: []int64{c}}, now))
	for name, c := range map[string]struct {
		id   int64
		edit TaskEdit
		want error
	}{
		"self":         {a, TaskEdit{AddDeps: []int64{a}}, ErrConflict},
		"direct cycle": {b, TaskEdit{AddDeps: []int64{a}}, ErrConflict},
		"long cycle":   {c, TaskEdit{AddDeps: []int64{a}}, ErrConflict},
		"unknown dep":  {a, TaskEdit{AddDeps: []int64{999}}, ErrNotFound},
		"unknown task": {999, TaskEdit{}, ErrNotFound},
	} {
		if err := s.EditTask(c.id, c.edit, now); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A failed edit changes nothing.
	if err := s.EditTask(a, TaskEdit{Title: &desc, AddDeps: []int64{a}}, now); err == nil {
		t.Fatal("self dependency accepted")
	}
	if task, _ := s.Task(a); task.Title != title {
		t.Fatalf("failed edit applied: %+v", task)
	}
	if tasks, _ := s.Tasks(); len(tasks) != 3 || !slices.Equal(tasks[0].Labels, []string{"bug"}) {
		t.Fatalf("tasks: %+v", tasks)
	}
}
