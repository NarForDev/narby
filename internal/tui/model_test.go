package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestTabOpensRoadmapAndReturnsToHome(t *testing.T) {
	m := newModel("test-version")
	if !strings.Contains(m.View().Content, "Foundation") {
		t.Fatal("initial foundation screen missing")
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(next.View().Content, "Product roadmap") {
		t.Fatal("Tab did not open roadmap")
	}
	next, _ = next.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(next.View().Content, "Foundation") {
		t.Fatal("Tab did not return to foundation")
	}
}

func TestQuitKeyDoesNotExitWhileEnteringSearch(t *testing.T) {
	m := newModel("test-version")
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	next, _ = next.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	_, cmd := next.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd != nil {
		if _, quitting := cmd().(tea.QuitMsg); quitting {
			t.Fatal("typing q into search exited the application")
		}
	}
}

func TestControlCAlwaysExits(t *testing.T) {
	m := newModel("test-version")
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("no quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("Control-C did not quit")
	}
}

func TestSmallTerminalGetsUsableFallback(t *testing.T) {
	m := newModel("test-version")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 30, Height: 8})
	if !strings.Contains(next.View().Content, "Terminal too small") {
		t.Fatal("small terminal fallback missing")
	}
}
