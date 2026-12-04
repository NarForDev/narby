package cli

import (
	"bytes"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/NarForDev/narby/internal/supervisor"
	"github.com/NarForDev/narby/internal/transcript"
)

// maxStdin is how much piped input can be attached: the most a message holds.
const maxStdin = 32 << 10

// lineRange is the :start-end or :line suffix of an attachment.
var lineRange = regexp.MustCompile(`^(.+):(\d+)(?:-(\d+))?$`)

// attachment returns the text to inline for spec: a file of the task's
// worktree, path[:start-end], or - for standard input, under a header that
// says where it came from.
func attachment(cmd *cobra.Command, version string, task int64, spec string) (string, error) {
	if spec == "-" {
		data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxStdin+1))
		if err != nil {
			return "", err
		}
		if len(data) > maxStdin {
			return "", fmt.Errorf("standard input is larger than %d KiB", maxStdin>>10)
		}
		if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return "", fmt.Errorf("standard input is not text")
		}
		return "Standard input:\n" + transcript.Fence("", strings.TrimRight(string(data), "\n")), nil
	}
	params := map[string]any{"task": task, "path": spec}
	if m := lineRange.FindStringSubmatch(spec); m != nil {
		start, _ := strconv.Atoi(m[2])
		end := start
		if m[3] != "" {
			end, _ = strconv.Atoi(m[3])
		}
		if start < 1 {
			return "", usage(fmt.Errorf("invalid line range in --attach %s: lines start at 1", spec))
		}
		if end < start {
			return "", usage(fmt.Errorf("invalid line range in --attach %s: the end line is before the start", spec))
		}
		params["path"], params["start"], params["end"] = m[1], start, end
	}
	var a supervisor.Attachment
	if err := callSupervisor(cmd, version, quickTimeout, "attachment.read", params, &a); err != nil {
		return "", err
	}
	header := fmt.Sprintf("File %s:", a.Path)
	if a.Start > 1 || a.End < a.Lines {
		header = fmt.Sprintf("File %s, lines %d-%d of %d:", a.Path, a.Start, a.End, a.Lines)
	}
	return header + "\n" + transcript.Fence(strings.TrimPrefix(path.Ext(a.Path), "."), strings.TrimRight(a.Text, "\n")), nil
}
