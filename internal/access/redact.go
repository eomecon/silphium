package access

import (
	"regexp"
	"sort"
	"strings"
)

const redactedMarker = "[REDACTED]"

var redactionPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{
		re:   regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		repl: "[REDACTED PRIVATE KEY]",
	},
	{
		re:   regexp.MustCompile(`(?i)("(?:password|passwd|secret|token|api[_-]?key|access_token|refresh_token|client_secret|id_token)"\s*:\s*)"(?:\\.|[^"\\])*"`),
		repl: "${1}\"" + redactedMarker + "\"",
	},
	{
		re:   regexp.MustCompile(`(?i)(\bbearer\s+)[A-Za-z0-9._~+/=-]+`),
		repl: "${1}" + redactedMarker,
	},
	{
		re:   regexp.MustCompile(`(?i)(authorization\s*:\s*bearer\s+)[^\s]+`),
		repl: "${1}" + redactedMarker,
	},
	{
		re:   regexp.MustCompile(`(?i)((?:password|passwd|secret|token|api[_-]?key)\s*[=:]\s*)[^\s,;]+`),
		repl: "${1}" + redactedMarker,
	},
	{
		re:   regexp.MustCompile(`(?i)(--?(?:password|passwd|token|secret)\s+)[^\s]+`),
		repl: "${1}" + redactedMarker,
	},
	{
		re:   regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^/:@\s]+:)[^@/\s]+(@)`),
		repl: "${1}" + redactedMarker + "${2}",
	},
	{
		re:   regexp.MustCompile(`(?i)([?&](?:token|access_token|key|secret|password)=)[^&\s]+`),
		repl: "${1}" + redactedMarker,
	},
}

type Redactor struct {
	secrets []string
}

func NewRedactor(secretValues ...string) *Redactor {
	r := &Redactor{}
	r.Add(secretValues...)
	return r
}

func (r *Redactor) Add(values ...string) {
	if r == nil {
		return
	}
	seen := make(map[string]bool, len(r.secrets)+len(values))
	for _, v := range r.secrets {
		seen[v] = true
	}
	for _, v := range values {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		r.secrets = append(r.secrets, v)
	}
	sort.Slice(r.secrets, func(i, j int) bool {
		if len(r.secrets[i]) != len(r.secrets[j]) {
			return len(r.secrets[i]) > len(r.secrets[j])
		}
		return r.secrets[i] < r.secrets[j]
	})
}

// Redact removes resolved secret values first, then scrubs common credential
// shapes. Callers must redact before truncating so a secret straddling a cut
// boundary cannot survive as a fragment.
func (r *Redactor) Redact(s string) string {
	if s == "" {
		return ""
	}
	if r != nil {
		for _, secret := range r.secrets {
			s = strings.ReplaceAll(s, secret, redactedMarker)
		}
	}
	for _, p := range redactionPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}

func (r *Redactor) RedactBytes(b []byte) []byte {
	if len(b) == 0 {
		return b
	}
	return []byte(r.Redact(string(b)))
}
