package claude

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/claude/claudetest"
)

func TestMain(m *testing.M) {
	claudetest.Main()
	os.Exit(m.Run())
}

func TestALineTooLongEndsTheRun(t *testing.T) {
	defer func(n int) { maxLine = n }(maxLine)
	maxLine = 64 << 10
	var types []string
	p, err := Start(Options{Command: claudetest.Command(t, claudetest.Options{}), Cwd: t.TempDir(),
		Message: func(m Message) { types = append(types, m.Type) }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if err := p.Send("flood"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not end after a line longer than the limit")
	}
	if p.Err() == nil || !strings.Contains(p.Err().Error(), "longer than 65536 bytes") {
		t.Fatalf("Err() = %v, want the line limit", p.Err())
	}
	// The lines before the long one were still read.
	if len(types) == 0 || types[0] != "system" {
		t.Fatalf("messages = %v, want the init message first", types)
	}
}
