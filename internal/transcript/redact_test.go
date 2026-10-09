package transcript

import (
	"strings"
	"testing"
)

func TestRedactRemovesSecretShapedText(t *testing.T) {
	for in, want := range map[string]string{
		"OPENAI_API_KEY=sk-proj-abcdefghijklmnop0123":                                 "OPENAI_API_KEY=[redacted]",
		"export GITHUB_TOKEN='ghp_abc def'":                                           "export GITHUB_TOKEN=[redacted]",
		"DB_PASSWORD=\"hunter2 hunter2\" PORT=5432":                                   "DB_PASSWORD=[redacted] PORT=5432",
		"STRIPE_KEY=rk_live_x\nHOME=/home/me":                                         "STRIPE_KEY=[redacted]\nHOME=/home/me",
		`{"apiKey": "abc123", "name": "x"}`:                                           `{"apiKey": "[redacted]", "name": "x"}`,
		"Authorization: Bearer abcdefghijklmnop.qrs":                                  "Authorization: Bearer [redacted]",
		"git clone https://me:s3cret@github.com/a/b":                                  "git clone https://[redacted]@github.com/a/b",
		"key sk-ant-api03-abcdefghijklmnopqrstu end":                                  "key [redacted] end",
		"ghp_0123456789abcdefghijABCDEFGHIJ":                                          "[redacted]",
		"github_pat_11ABCDEFG0123456789_abcdefghij":                                   "[redacted]",
		"aws AKIAIOSFODNN7EXAMPLE ok":                                                 "aws [redacted] ok",
		"xoxb-1234567890-abcdefghij":                                                  "[redacted]",
		"AIzaSyA-0123456789abcdefghijklmnopqrstuv":                                    "[redacted]",
		"jwt eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.sig_x-y":                               "jwt [redacted]",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----\nafter": "-----BEGIN RSA PRIVATE KEY----- [redacted]\nafter",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestRedactKeepsOrdinaryText(t *testing.T) {
	for _, in := range []string{
		"token := getToken()",
		"the password field is validated",
		"PATH=/usr/bin GOPATH=/go PWD=/src",
		"go test ./... -run TestLogin",
		"https://github.com/NarForDev/suki/pull/15",
		"max_tokens: 4096",
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
	if strings.Contains(Redact("SECRET=x"), "x") {
		t.Error("short secret kept")
	}
}
