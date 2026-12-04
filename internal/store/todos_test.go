package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestTodosStacksAndGitHubPolls(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "narby.db"))
	p, taskID := newTask(t, s)
	other, err := s.CreateTask(p.ID, "Other", "other", Goal{}, now)
	must(t, err)

	todo, err := s.AddTodo(taskID, "docs", true, now)
	must(t, err)
	if _, err := s.AddTodo(999, "x", true, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("todo on a missing task: %v", err)
	}
	if err := s.FinishTodo(other, todo.ID, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("finishing another task's todo: %v", err)
	}
	must(t, s.FinishTodo(taskID, todo.ID, now))
	must(t, s.FinishTodo(taskID, todo.ID, now.Add(time.Hour))) // the first finish is kept
	todos, err := s.Todos(taskID)
	if err != nil || len(todos) != 1 || todos[0].DoneAt == nil || !todos[0].DoneAt.Equal(now) || !todos[0].Blocking {
		t.Fatalf("todos: %+v %v", todos, err)
	}
	must(t, s.RemoveTodo(taskID, todo.ID))
	if err := s.RemoveTodo(taskID, todo.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removing twice: %v", err)
	}

	must(t, s.SetStackParent(other, taskID))
	if parent, ok, err := s.StackParent(other); err != nil || !ok || parent != taskID {
		t.Fatalf("parent: %d %v %v", parent, ok, err)
	}
	if children, err := s.StackChildren(taskID); err != nil || len(children) != 1 || children[0] != other {
		t.Fatalf("children: %v %v", children, err)
	}
	must(t, s.SetStackParent(other, 0))
	if _, ok, _ := s.StackParent(other); ok {
		t.Fatal("still stacked")
	}

	must(t, s.RecordGitHubPoll(taskID, map[string]string{"pr": "7", "item:a": "1"}, []GitHubEvent{{Kind: "pr", Summary: "found"}}, now))
	must(t, s.RecordGitHubPoll(taskID, map[string]string{"item:a": "", "pr": "8"}, []GitHubEvent{{Kind: "state", Summary: "merged"}}, now))
	seen, err := s.GitHubSeen(taskID)
	if err != nil || len(seen) != 1 || seen["pr"] != "8" {
		t.Fatalf("seen: %v %v", seen, err)
	}
	attention, err := s.Attention()
	if err != nil || len(attention) != 1 || attention[0].GitHubUnseen != 2 || attention[0].GitHubLatest != "merged" {
		t.Fatalf("attention: %+v %v", attention, err)
	}
	must(t, s.SeeGitHubEvents(taskID))
	if events, err := s.GitHubEvents(taskID, 10); err != nil || len(events) != 2 || !events[0].Seen || events[0].Summary != "merged" {
		t.Fatalf("events: %+v %v", events, err)
	}
}
