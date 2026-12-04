package cli

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// readZip returns the files in the zip at path by name.
func readZip(t *testing.T, path string) map[string]string {
	t.Helper()
	archive, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	files := map[string]string{}
	for _, f := range archive.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(data)
	}
	return files
}

func TestDoctorExportRedactsSecretsAndHome(t *testing.T) {
	dir := shortStateDir(t)
	home := filepath.Join(t.TempDir(), "home", "alice")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	secrets := []string{
		"sk-proj4abcdefghijklmnopqrstuv",
		"ghp_abcdefghijklmnopqrstuvwxyz0123",
		"hunter2-password",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.c2lnbmF0dXJl",
		"s3cr3t-bearer-token-value",
	}
	log := strings.Join([]string{
		"2026/10/10 10:00:00 supervisor dev (pid 1) serving " + filepath.Join(home, "AppData", "narby", "supervisor.sock"),
		"codex: OPENAI_API_KEY=" + secrets[0],
		"git push https://alice:" + secrets[2] + "@github.com/alice/repo.git",
		"token " + secrets[1],
		"Authorization: Bearer " + secrets[4],
		`{"access_token": "` + secrets[3] + `"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "supervisor.log"), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "diag.zip")
	out, stderr, err := execute("doctor", "--json", "--export", path)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(out)) || !strings.Contains(stderr, "Wrote "+path) {
		t.Fatalf("stdout must stay JSON and the notice go to stderr:\nstdout %q\nstderr %q", out, stderr)
	}
	files := readZip(t, path)
	if len(files) != 3 || files["README.txt"] == "" || !json.Valid([]byte(files["report.json"])) {
		t.Fatalf("export files: %v", files)
	}
	for name, body := range files {
		for _, secret := range secrets {
			if strings.Contains(body, secret) {
				t.Errorf("%s leaks %q:\n%s", name, secret, body)
			}
		}
		if strings.Contains(body, home) || strings.Contains(body, strings.ReplaceAll(home, `\`, `\\`)) {
			t.Errorf("%s names the home directory:\n%s", name, body)
		}
	}
	if got := files["supervisor.log"]; strings.Count(got, "[redacted]") < len(secrets) || !strings.Contains(got, "serving ~") {
		t.Fatalf("redacted log:\n%s", got)
	}

	if _, _, err := execute("doctor", "--export", path); err == nil {
		t.Fatal("overwrote an existing export")
	}
	if len(readZip(t, path)) != 3 {
		t.Fatal("the existing export was damaged")
	}
}

func TestReadTailKeepsTheEndOfALongLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(path, []byte("old lines\nnewest line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := readTail(path, 12); err != nil || got != "newest line\n" {
		t.Fatalf("tail: %q %v", got, err)
	}
	if got, err := readTail(filepath.Join(t.TempDir(), "missing"), 12); err != nil || got != "" {
		t.Fatalf("missing log: %q %v", got, err)
	}
}

func TestRedactExportFindsHomeWrittenAnyWay(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home", "Alice")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	variants := []string{home, filepath.ToSlash(home), strings.ReplaceAll(home, `\`, `\`)}
	if runtime.GOOS == "windows" {
		variants = append(variants, strings.ToLower(home), strings.ToUpper(filepath.ToSlash(home)))
	}
	for _, v := range variants {
		if got := redactExport("at " + v + "/repo"); got != "at ~/repo" {
			t.Errorf("%q redacted to %q", v, got)
		}
	}
}

func TestReadTailStartsAfterACutSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	head := "Authorization: Bearer s3cr3t-bearer-token-value\n-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA0123456789abcdef\n"
	rest := "-----END RSA PRIVATE KEY-----\nnewest line\n"
	if err := os.WriteFile(path, []byte(head+rest), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cut := range []int{len(rest) + 20, len(rest) + 40, len(head) + len(rest) - 30} {
		got, err := readTail(path, int64(cut))
		got = redactExport(got)
		if err != nil || !strings.HasSuffix(got, "\nnewest line\n") && got != "newest line\n" ||
			strings.Contains(got, "s3cr3t") || strings.Contains(got, "MIIEpA") {
			t.Errorf("tail of %d: %q %v", cut, got, err)
		}
	}
}
