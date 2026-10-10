//go:build unix

package proc

import (
	"testing"
	"time"
)

func TestParsePSReadsLinuxAndMacOSFormats(t *testing.T) {
	out := "    1     0  1204 00:00:03 init\n" +
		"  812     1 20480 1-02:03:04 /usr/bin/codex app-server\n" +
		"  813   812   512 0:01.50 /Applications/My App.app/x\n"
	got, err := parsePS(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []Info{
		{PID: 1, PPID: 0, Name: "init", CPU: 3 * time.Second, Memory: 1204 << 10},
		{PID: 812, PPID: 1, Name: "/usr/bin/codex app-server", CPU: 26*time.Hour + 3*time.Minute + 4*time.Second, Memory: 20480 << 10},
		{PID: 813, PPID: 812, Name: "/Applications/My App.app/x", CPU: 1500 * time.Millisecond, Memory: 512 << 10},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	if _, err := parsePS("12 1 x 00:00:01 bad\n"); err == nil {
		t.Fatal("accepted a malformed line")
	}
}
