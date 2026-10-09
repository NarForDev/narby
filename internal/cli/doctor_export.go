package cli

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/NarForDev/suki/internal/transcript"
)

// maxExportLog is how much of the end of the supervisor log an export keeps.
const maxExportLog = 1 << 20

const exportReadme = `Suki diagnostics export

report.json     what ` + "`suki doctor --json`" + ` reported
supervisor.log  the end of the supervisor's log (at most 1 MiB)

Secret-shaped text (keys, tokens, passwords, private keys, credentials in
URLs) was replaced with [redacted] and the home directory with ~. Redaction
cannot recognise every secret: read this before sharing it.
The database, transcripts and credentials are not included.
`

// writeExport writes report and the end of the log at logPath, redacted,
// to a new zip file at path. It never replaces an existing file.
func writeExport(path string, report doctorReport, logPath string) (err error) {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	log, err := readTail(logPath, maxExportLog)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(path) // a partial export is useless
		}
	}()
	archive := zip.NewWriter(file)
	for _, f := range []struct{ name, body string }{
		{"README.txt", exportReadme},
		{"report.json", redactExport(string(data))},
		{"supervisor.log", redactExport(log)},
	} {
		w, err := archive.Create(f.name)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, f.body); err != nil {
			return err
		}
	}
	return archive.Close()
}

// redactExport removes secret-shaped text and the home directory, which
// names the user.
func redactExport(s string) string {
	s = transcript.Redact(s)
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		s = strings.ReplaceAll(s, home, "~")
		// JSON escapes Windows path separators.
		s = strings.ReplaceAll(s, strings.ReplaceAll(home, `\`, `\\`), "~")
	}
	return s
}

// readTail returns up to the last max bytes of the file at path; a missing
// file reads as empty (no supervisor was ever launched in the background).
func readTail(path string, max int64) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() > max {
		if _, err := f.Seek(-max, io.SeekEnd); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, max))
	return string(data), err
}
