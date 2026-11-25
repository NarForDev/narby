package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyPatterns(t *testing.T) {
	for _, p := range []string{".env", ".env.*", "config/*.local.yml", "a/b/c.json", "[a-z]*.cfg"} {
		if err := checkCopyPattern(p); err != nil {
			t.Errorf("%q: %v", p, err)
		}
	}
	for p, want := range map[string]string{
		"":            "1 to",
		"/etc/passwd": "relative",
		"C:/x":        "relative",
		`config\.env`: `use "/"`,
		"../x":        `".."`,
		"a/../b":      `".."`,
		"./.env":      `"."`,
		"config/":     "trailing",
		".git/config": ".git",
		".GIT/hooks":  ".git",
		"sub/.git/x":  ".git",
		"sub/.Git":    ".git",
		".git./HEAD":  ".git",
		"GIT~1/HEAD":  ".git",
		"a/.git /b":   ".git",
		"[":           "invalid glob",
	} {
		if err := checkCopyPattern(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", p, want, err)
		}
	}
	root := t.TempDir()
	write(t, filepath.Join(root, Path), `{"version": 1, "copy": [".env", "../secrets"]}`)
	if _, err := Load(root, filepath.Join(root, "local.json")); err == nil || !strings.Contains(err.Error(), `copy: "../secrets"`) {
		t.Fatalf("load: %v", err)
	}
}

// The digest covers the files to copy, so a new list needs trusting again,
// but a configuration without them keeps the digest it had before.
func TestDigestCoversCopy(t *testing.T) {
	scripts := Shared{Scripts: map[string]Script{"setup": {Command: []string{"npm", "ci"}}}}
	// The digest as it was computed before copy existed.
	data, _ := json.Marshal(struct {
		Env     map[string]string `json:"env"`
		Scripts map[string]Script `json:"scripts"`
	}{scripts.Env, scripts.Scripts})
	sum := sha256.Sum256(data)
	before := scripts.Digest()
	if before != hex.EncodeToString(sum[:]) {
		t.Fatal("a configuration without copy changed digest, so its trust was lost")
	}
	withCopy := scripts
	withCopy.Copy = []string{".env"}
	if withCopy.Digest() == before {
		t.Error("adding copy kept the digest")
	}
	other := withCopy
	other.Copy = []string{".env.local"}
	if other.Digest() == withCopy.Digest() {
		t.Error("changing copy kept the digest")
	}
	if (Shared{Copy: []string{".env"}}).Digest() == "" {
		t.Error("copy alone has no digest, so it would never need trust")
	}
}
