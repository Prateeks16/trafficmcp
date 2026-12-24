package redact

import (
	"regexp"
	"strings"
)

// tokenPattern describes a secret that can be recognised anywhere in a text. The
// part in parentheses is the secret. The lengths keep ordinary words out.
//
// Some patterns are slow. A hint is a part that such a secret always has, in small
// letters. Without it, there is no need to look closer.
type tokenPattern struct {
	hint    string
	pattern *regexp.Regexp
}

var tokenPatterns = []tokenPattern{
	// Values of an Authorization header. The word "basic" is common in normal
	// text, so what follows must have a capital, digit or sign in the middle.
	{"bearer", regexp.MustCompile(`(?i:bearer)(?:\s|%20|\+)+([A-Za-z0-9._~+/=-]{8,})`)},
	{"basic", regexp.MustCompile(`(?i:basic)(?:\s|%20|\+)+([A-Za-z0-9+/][a-z]*[A-Z0-9+/=][A-Za-z0-9+/=]{4,})`)},

	// The password in postgres://user:password@host.
	{"://", regexp.MustCompile(`://[^/\s:@"'<>]*:([^/\s@"'<>]+)@`)},

	// OpenAI and others. "sk-" is also the end of words like "task-", so it
	// must start a word, or follow an escaped line break.
	{"sk-", regexp.MustCompile(`(?:\b|\\[nrt])(sk-[A-Za-z0-9_-]{16,})`)},
	{"k_", regexp.MustCompile(`([rs]k_(?:live|test)_[A-Za-z0-9]{8,})`)},                                                 // Stripe
	{"", regexp.MustCompile(`(gh[pousr]_[A-Za-z0-9]{16,}|github_pat_[A-Za-z0-9_]{16,})`)},                               // GitHub
	{"xox", regexp.MustCompile(`(xox[a-z]-[A-Za-z0-9-]{8,})`)},                                                          // Slack
	{"", regexp.MustCompile(`((?:AKIA|ASIA)[A-Z0-9]{12,})`)},                                                            // AWS
	{"aiza", regexp.MustCompile(`(AIza[A-Za-z0-9_-]{30,})`)},                                                            // Google
	{"eyj", regexp.MustCompile(`(eyJ[A-Za-z0-9_-]{8,}(?:\.[A-Za-z0-9_-]*)+)`)},                                          // JSON Web Token
	{"private key-----", regexp.MustCompile(`(?s)(-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]+-----|\z))`)}, // PEM file
}

// tokens masks every known kind of token in a text.
func (r *Redactor) tokens(text string) []change {
	lower := strings.ToLower(text)
	var changes []change
	for _, token := range tokenPatterns {
		if !strings.Contains(lower, token.hint) {
			continue
		}
		for _, m := range token.pattern.FindAllStringSubmatchIndex(text, -1) {
			// m[2] and m[3] are the ends of the first group.
			changes = append(changes, change{m[2], m[3], r.mask(text[m[2]:m[3]])})
		}
	}
	return changes
}
