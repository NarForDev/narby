package tui

import (
	"context"
	"fmt"
	"io"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/NarForDev/suki/internal/roadmap"
	"github.com/NarForDev/suki/internal/runtimecheck"
)

type featureItem struct{ feature roadmap.Feature }

func (i featureItem) Title() string       { return fmt.Sprintf("%02d  %s", i.feature.ID, i.feature.Name) }
func (i featureItem) Description() string { return i.feature.Status + " · " + i.feature.Delivery }
func (i featureItem) FilterValue() string { return i.feature.Name + " " + i.feature.Description }

type model struct {
	version       string
	roadmap       list.Model
	checks        []runtimecheck.Check
	showRoadmap   bool
	width, height int
	err           error
}

func newModel(version string) model {
	features, err := roadmap.Search("")
	items := make([]list.Item, 0, len(features))
	for _, feature := range features {
		items = append(items, featureItem{feature})
	}
	l := list.New(items, list.NewDefaultDelegate(), 76, 18)
	l.Title = "Product roadmap"
	l.SetStatusBarItemName("planned feature", "planned features")
	l.DisableQuitKeybindings()
	return model{version: version, roadmap: l, checks: runtimecheck.Inspect(), width: 80, height: 24, err: err}
}

func Run(ctx context.Context, version string, input io.Reader, output io.Writer) error {
	p := tea.NewProgram(newModel(version), tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output))
	_, err := p.Run()
	return err
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.roadmap.SetSize(max(1, msg.Width-4), max(1, msg.Height-5))
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "tab":
			if m.roadmap.FilterState() != list.Filtering {
				m.showRoadmap = !m.showRoadmap
				return m, nil
			}
		case "q":
			if !m.showRoadmap || m.roadmap.FilterState() != list.Filtering {
				return m, tea.Quit
			}
		}
	}
	if m.showRoadmap {
		var cmd tea.Cmd
		m.roadmap, cmd = m.roadmap.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m model) View() tea.View {
	var body string
	switch {
	case m.width < 40 || m.height < 12:
		body = "Terminal too small. Resize to 40×12 or use suki --help.\nCtrl+C quits."
	case m.err != nil:
		body = fmt.Sprintf("Cannot load roadmap: %v\nCtrl+C quits.", m.err)
	case m.showRoadmap:
		body = m.roadmap.View() + "\nTab: foundation · /: search · q: quit"
	default:
		var b strings.Builder
		fmt.Fprintf(&b, "SUKI %s\n\nFoundation\n\n", m.version)
		b.WriteString("Go CLI/TUI initialized. All 74 product features remain planned.\n")
		b.WriteString("Manage repos and tasks with `suki repo` and `suki task`; sign in with\n`suki codex login` and talk to a task's agent with `suki chat`.\n\n")
		b.WriteString("Executable availability (not authentication or connectivity):\n")
		for _, check := range m.checks {
			status := "missing"
			if check.Installed {
				status = "installed"
			}
			fmt.Fprintf(&b, "  %-8s %s\n", check.Name, status)
		}
		b.WriteString("\nTab: product roadmap · q: quit\n")
		body = b.String()
	}
	v := tea.NewView(lipgloss.NewStyle().Padding(1, 2).Render(body))
	v.AltScreen = true
	return v
}
