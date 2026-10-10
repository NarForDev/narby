//go:build unix

package proc

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// list reads the process table with ps, which Linux and macOS both have.
func list() ([]Info, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=", "-o", "ppid=", "-o", "rss=", "-o", "time=", "-o", "comm=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return parsePS(string(out))
}

// fill does nothing: ps reported usage with the table.
func fill([]Info) {}

// parsePS parses lines of "pid ppid rss-KiB cpu-time command"; the command
// is last because it may contain spaces.
func parsePS(out string) ([]Info, error) {
	var all []Info
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		rss, err3 := strconv.ParseUint(f[2], 10, 64)
		cpu, err4 := parseCPUTime(f[3])
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			return nil, fmt.Errorf("unexpected ps line %q", line)
		}
		all = append(all, Info{PID: pid, PPID: ppid, Name: strings.Join(f[4:], " "), CPU: cpu, Memory: rss << 10})
	}
	return all, nil
}

// parseCPUTime parses ps's cumulative time: [[dd-]hh:]mm:ss on Linux,
// mm:ss.ss on macOS.
func parseCPUTime(s string) (time.Duration, error) {
	var days int
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, err
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("invalid cpu time %q", s)
	}
	seconds, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil {
		return 0, err
	}
	total := time.Duration(days)*24*time.Hour + time.Duration(seconds*float64(time.Second))
	for i, unit := range []time.Duration{time.Minute, time.Hour}[:len(parts)-1] {
		n, err := strconv.Atoi(parts[len(parts)-2-i])
		if err != nil {
			return 0, err
		}
		total += time.Duration(n) * unit
	}
	return total, nil
}
