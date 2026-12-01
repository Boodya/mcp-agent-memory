// Package secrets rejects text that looks like credentials.
package secrets

import "regexp"

var patterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"private key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	{"AWS access key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,})\b`)},
	{"API key (sk-)", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{"Slack token", regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`)},
	{"JWT", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)},
	{"Azure connection secret", regexp.MustCompile(`(?i)(?:AccountKey|SharedAccessKey|SharedAccessSignature)\s*=\s*[A-Za-z0-9+/=]{16,}`)},
	{"password assignment", regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])(?:password|passwd|pwd|секрет|пароль)\s*[:=]\s*[^\s,;]{6,}`)},
	{"bearer token", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._-]{24,}`)},
}

// Find returns the name of the first secret pattern found in text, or "".
func Find(text string) string {
	for _, p := range patterns {
		if p.re.MatchString(text) {
			return p.name
		}
	}
	return ""
}

// Redact replaces every secret found in text with a marker and returns the
// names of the patterns that matched.
func Redact(text string) (string, []string) {
	var names []string
	for _, p := range patterns {
		if p.re.MatchString(text) {
			names = append(names, p.name)
			text = p.re.ReplaceAllString(text, " [REDACTED] ")
		}
	}
	return text, names
}
