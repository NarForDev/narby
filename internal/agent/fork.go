package agent

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NarForDev/suki/internal/store"
)

// maxReplay bounds the earlier conversation a replayed fork sends; the
// oldest part is dropped beyond it.
const maxReplay = 48 << 10

// Fork adds a chat to the task that continues its chat from (the current
// one if 0) as it was at event at (its latest if 0), with the same provider
// and settings, and makes it current. The new chat starts at its first turn:
// a provider that copies conversations itself (Forker) copies the whole
// thread when at is the chat's latest event; otherwise the chat's messages
// up to at are replayed as text before the first prompt. The returned
// chat's Fork says which.
func (m *Manager) Fork(taskID, from, at int64) (store.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	parent, err := m.chatLocked(taskID, from)
	if err != nil {
		return store.Session{}, err
	}
	parent.mu.Lock()
	running, thread, settings := parent.turn != nil, parent.threadID, parent.settings
	parent.mu.Unlock()
	if running {
		return store.Session{}, conflict("chat %d is running a turn; fork it once the turn ends", parent.id)
	}
	last, err := m.cfg.Store.LastEvent(parent.id)
	if err != nil {
		return store.Session{}, err
	}
	if last == 0 {
		return store.Session{}, conflict("chat %d has no conversation to fork yet", parent.id)
	}
	if at == 0 {
		at = last
	}
	events, err := m.cfg.Store.EventsThrough(parent.id, at)
	if err != nil {
		return store.Session{}, err
	}
	if len(events) == 0 || events[len(events)-1].Seq != at {
		return store.Session{}, conflict("event %d is not in chat %d", at, parent.id)
	}
	fork := store.Fork{From: parent.id, Seq: at}
	if f, ok := parent.agent.(Forker); ok && f.NativeFork() && at == last && thread != "" {
		fork.Native, fork.Thread = true, thread
	} else {
		earlier := ""
		if !parent.fork.Native {
			earlier = parent.fork.Replay // the conversation it was given
		}
		fork.Replay = replay(earlier, events)
	}
	return m.cfg.Store.AddChat(taskID, parent.agent.Name(), settings, fork, time.Now())
}

// replay writes the user's and the agent's messages of events, after the
// earlier conversation a replayed chat was itself given, as text for the
// agent of a new conversation.
func replay(earlier string, events []store.Event) string {
	var b strings.Builder
	b.WriteString(earlier)
	for _, e := range events {
		var d struct {
			Prompt string `json:"prompt"`
			Text   string `json:"text"`
		}
		if json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		switch e.Type {
		case "turn.started":
			b.WriteString("User: " + d.Prompt + "\n\n")
		case "steer":
			b.WriteString("User: " + d.Text + "\n\n")
		case "message":
			b.WriteString("Assistant: " + d.Text + "\n\n")
		}
	}
	history := b.String()
	if len(history) > maxReplay {
		cut := len(history) - maxReplay
		for cut < len(history) && !utf8.RuneStart(history[cut]) {
			cut++
		}
		history = "…" + history[cut:]
	}
	return "[This conversation continues an earlier one, replayed below as text. Its tool calls, command " +
		"output and file contents are not included; the files are in the worktree as they are now.]\n\n" +
		history + "[End of the earlier conversation. The new message follows.]\n\n"
}
