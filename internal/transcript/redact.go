package transcript

import "regexp"

// Redacted replaces secret-shaped text in exports.
const Redacted = "[redacted]"

// secretName is part of a variable or JSON key name that says it holds a
// secret. PASS and PWD need a prefix: PWD alone is the working directory.
const secretName = `SECRET|TOKEN|PASSWORD|PASSWD|API_?KEY|ACCESS_?KEY|PRIVATE_?KEY|CREDENTIALS?|_KEY|_PASS|_PWD`

// secretWord ends a header, YAML key or command-line flag that holds a
// secret; pass and pwd only as a whole word, so "bypass" is not one.
const secretWord = `(?:[\w.-]*?(?:secret|token|password|passwd|api[_-]?key|access[_-]?key|private[_-]?key|credentials?|authorization)|(?:[\w.-]*[_.-])?(?:pass|pwd))`

// secretValue is a quoted value or one word on the same line: a name with
// no value after it, as in prose, is kept.
const secretValue = `("[^"\n]*"|'[^'\n]*'|[^\s"'=-][^\s"']*)`

// redactions replace secret-shaped text; the first group of each, if any,
// is kept.
var redactions = []struct {
	pattern *regexp.Regexp
	with    string
}{
	// NAME=value, in any case, in environment listings, .env files and query
	// strings, where the name says it holds a secret.
	{regexp.MustCompile(`(?i)\b((?:[a-z][a-z0-9_]*)?(?:` + secretName + `)[a-z0-9_]*=)("[^"\n]*"|'[^'\n]*'|\S+)`), "${1}" + Redacted},
	// "name": "value" in JSON.
	{regexp.MustCompile(`(?i)("[^"\n]*(?:` + secretName + `)[^"\n]*"\s*:\s*)"[^"\n]*"`), `${1}"` + Redacted + `"`},
	// name: value in HTTP headers and YAML, keeping an Authorization scheme.
	{regexp.MustCompile(`(?im)((?:^|[\s"'{,(])` + secretWord + `[ \t]*:[ \t]*(?:(?:bearer|basic|token|digest)[ \t]+)?)` + secretValue), "${1}" + Redacted},
	// --name value and --name=value command-line flags.
	{regexp.MustCompile(`(?i)((?:^|\s)--?` + secretWord + `(?:=|[ \t]+))` + secretValue), "${1}" + Redacted},
	{regexp.MustCompile(`(-----BEGIN [A-Z ]*PRIVATE KEY-----)[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), "${1} " + Redacted},
	{regexp.MustCompile(`\b(Bearer |Basic )[A-Za-z0-9._~+/=-]{12,}`), "${1}" + Redacted},
	{regexp.MustCompile(`(://)[^/\s:@]+:[^/\s@]+@`), "${1}" + Redacted + "@"}, // user:password@ in URLs
	{regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}`), Redacted},       // OpenAI, Anthropic, Stripe
	{regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), Redacted},
	{regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`), Redacted},
	{regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`), Redacted},                              // Slack
	{regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`), Redacted},                                // AWS access key ids
	{regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35,}`), Redacted},                                     // Google API keys
	{regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]+`), Redacted}, // JWTs
}

// Redact replaces secret-shaped text: values of environment variables, JSON
// and YAML keys, HTTP headers and command-line flags named like API_KEY or
// password (whatever their case), bearer tokens, private keys,
// credentials in URLs and well-known token formats. It cannot recognise
// every secret, so exports may still contain private content.
func Redact(s string) string {
	for _, r := range redactions {
		s = r.pattern.ReplaceAllString(s, r.with)
	}
	return s
}
