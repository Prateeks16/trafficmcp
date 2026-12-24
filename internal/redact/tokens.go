package redact

import (
	"regexp"
	"strings"
)

// tokenPatterns describe secrets that can be recognised anywhere in a text. The
// part in parentheses is the secret. The lengths keep ordinary words out.
var tokenPatterns = []*regexp.Regexp{
	// Values of an Authorization header. The word "basic" is common in normal
	// text, so what follows must have a capital, digit or sign in the middle.
	regexp.MustCompile(`(?i:bearer)(?:\s|%20|\+)+([A-Za-z0-9._~+/=-]{8,})`),
	regexp.MustCompile(`(?i:basic)(?:\s|%20|\+)+([A-Za-z0-9+/][a-z]*[A-Z0-9+/=][A-Za-z0-9+/=]{4,})`),

	// The password in postgres://user:password@host.
	regexp.MustCompile(`://[^/\s:@"'<>]*:([^/\s@"'<>]+)@`),

	// OpenAI and others. "sk-" is also the end of words like "task-", so it
	// must start a word, or follow an escaped line break.
	regexp.MustCompile(`(?:\b|\\[nrt])(sk-[A-Za-z0-9_-]{16,})`),
	regexp.MustCompile(`([rs]k_(?:live|test)_[A-Za-z0-9]{8,})`),                                   // Stripe
	regexp.MustCompile(`(gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,})`),               // GitHub
	regexp.MustCompile(`(xox[a-z]-[A-Za-z0-9-]{8,})`),                                             // Slack
	regexp.MustCompile(`((?:AKIA|ASIA)[A-Z0-9]{12,})`),                                            // AWS
	regexp.MustCompile(`(AIza[A-Za-z0-9_-]{30,})`),                                                // Google
	regexp.MustCompile(`(eyJ[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)+)`),                             // JSON Web Token
	regexp.MustCompile(`(?s)(-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]+-----|\z))`), // PEM file
}

// maskTokens masks every known kind of token in a text.
func (r *Redactor) maskTokens(text string) string {
	for _, pattern := range tokenPatterns {
		text = maskMatches(text, pattern, r.mask)
	}
	return text
}

// maskMatches masks the first group of every match and keeps the rest.
func maskMatches(text string, pattern *regexp.Regexp, mask func(string) string) string {
	matches := pattern.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return text
	}
	var out strings.Builder
	done := 0
	for _, m := range matches {
		secretStart, secretEnd := m[2], m[3]
		out.WriteString(text[done:secretStart])
		out.WriteString(mask(text[secretStart:secretEnd]))
		done = secretEnd
	}
	out.WriteString(text[done:])
	return out.String()
}
