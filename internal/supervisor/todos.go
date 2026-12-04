package supervisor

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/NarForDev/narby/internal/store"
)

const maxTodoText = 500

type todoAddParams struct {
	Task        int64  `json:"task"`
	Text        string `json:"text"`
	NonBlocking bool   `json:"non_blocking"`
}

type todoParams struct {
	Task int64 `json:"task"`
	ID   int64 `json:"id"`
}

func (s *supervisor) todoHandlers() map[string]func(json.RawMessage) (any, error) {
	return map[string]func(json.RawMessage) (any, error){
		"todo.add":  with(s.addTodo),
		"todo.list": with(func(p taskParams) (any, error) { return s.todos(p.Task) }),
		"todo.done": with(s.finishTodo),
		"todo.rm":   with(s.removeTodo),
	}
}

func (s *supervisor) addTodo(p todoAddParams) (any, error) {
	text := strings.TrimSpace(p.Text)
	if text == "" || len(text) > maxTodoText || strings.ContainsAny(text, "\x00\n\r") {
		return nil, badRequest("a todo must be one line of 1 to %d bytes", maxTodoText)
	}
	todo, err := s.store.AddTodo(p.Task, text, !p.NonBlocking, time.Now())
	if err != nil {
		return nil, fmt.Errorf("task %d: %w", p.Task, err)
	}
	return todo, nil
}

func (s *supervisor) todos(task int64) ([]store.Todo, error) {
	if _, err := s.store.Task(task); err != nil {
		return nil, fmt.Errorf("task %d: %w", task, err)
	}
	return s.store.Todos(task)
}

func (s *supervisor) finishTodo(p todoParams) (any, error) {
	if err := s.store.FinishTodo(p.Task, p.ID, time.Now()); err != nil {
		return nil, fmt.Errorf("task %d's todo %d: %w", p.Task, p.ID, err)
	}
	return s.store.TaskTodo(p.Task, p.ID)
}

func (s *supervisor) removeTodo(p todoParams) (any, error) {
	todo, err := s.store.TaskTodo(p.Task, p.ID)
	if err != nil {
		return nil, fmt.Errorf("task %d's todo %d: %w", p.Task, p.ID, err)
	}
	return todo, s.store.RemoveTodo(p.Task, p.ID)
}

// openBlockers are the task's open blocking todos, which stop Narby's merge.
func (s *supervisor) openBlockers(task int64) ([]store.Todo, error) {
	todos, err := s.store.Todos(task)
	if err != nil {
		return nil, err
	}
	open := []store.Todo{}
	for _, t := range todos {
		if t.Blocking && t.DoneAt == nil {
			open = append(open, t)
		}
	}
	return open, nil
}
