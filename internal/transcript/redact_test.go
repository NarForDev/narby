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
		// Names in any case, and PASS and PWD with a prefix.
		"api_key=abc123 db_password=x":      "api_key=[redacted] db_password=[redacted]",
		"DB_PASS=hunter2 MYSQL_PWD=hunter2": "DB_PASS=[redacted] MYSQL_PWD=[redacted]",
		"GET /cb?access_token=abc123&x=1":   "GET /cb?access_token=[redacted]",
		// Headers and YAML.
		"X-Api-Key: abc123":                          "X-Api-Key: [redacted]",
		`curl -H "X-Api-Key: abc123" https://x.test`: `curl -H "X-Api-Key: [redacted]" https://x.test`,
		"Authorization: Basic dXNlcjpw":              "Authorization: Basic [redacted]",
		"authorization: token abc":                   "authorization: token [redacted]",
		"db:\n  password: hunter2\n  user: me":       "db:\n  password: [redacted]\n  user: me",
		"client_secret: 'two words'":                 "client_secret: [redacted]",
		"smtp_pass: hunter2":                         "smtp_pass: [redacted]",
		// Command-line flags.
		"mysql --password hunter2 db":    "mysql --password [redacted] db",
		"gh auth login --token=abc123":   "gh auth login --token=[redacted]",
		`tool --api-key "a b" --verbose`: `tool --api-key [redacted] --verbose`,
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
		"https://github.com/NarForDev/narby/pull/15",
		"max_tokens: 4096",
		// A secret's name with no value after it.
		"the password reset flow",
		"Fix the token refresh: it expired",
		"password:\n  min_length: 12",
		"docker login --password-stdin",
		"use the --token-file flag",
		"mysql --password --verbose",
		"bypass: true",
		"OLDPWD=/src",
	} {
		if got := Redact(in); got != in {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
	if strings.Contains(Redact("SECRET=x"), "x") {
		t.Error("short secret kept")
	}
}
