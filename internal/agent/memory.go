package agent

import "github.com/NarForDev/narby/internal/ollama"

// Memory keeps notes for the agents of a task's repository: decisions,
// conventions and findings that later turns, in any task or provider,
// should know. A turn with one offers the agent remember and recall tools
// where Narby controls the agent's tools (Ollama, and Claude Code through
// Narby's MCP server).
type Memory interface {
	// Remember keeps text and says what was kept.
	Remember(text string) (string, error)
	// Recall returns the notes containing query, as text for the agent.
	Recall(query string) (string, error)
}

const memoryPrompt = `remember keeps one short note (a decision, convention or finding) for this
repository's later turns and other agents; recall searches those notes. The task
brief lists the newest. Keep notes factual; never put secrets in them.`

var memoryTools = []ollama.Tool{
	tool("remember", "Keep a short note for this repository's later turns and other agents: a decision, convention or finding.",
		`{"type":"object","required":["text"],"properties":{"text":{"type":"string","description":"The note, one or two sentences"}}}`),
	tool("recall", "Search the notes kept for this repository; an empty query lists the newest.",
		`{"type":"object","properties":{"query":{"type":"string","description":"Text the notes contain"}}}`),
}

// callMemory runs a remember or recall call, shown to the user as an item
// of the turn, and returns what the agent gets back.
func callMemory(h Handler, m Memory, name, arg string) string {
	h.Event("item", map[string]string{"item_type": name, "detail": arg})
	var out string
	var err error
	if name == "remember" {
		out, err = m.Remember(arg)
	} else {
		out, err = m.Recall(arg)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return out
}
