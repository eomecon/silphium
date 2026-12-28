package ops

import (
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	DefaultEvidenceMaxBytes = 256 * 1024
	DefaultSummaryMaxBytes  = 4 * 1024
	RedactedMarker          = "[REDACTED]"
)

// Redactor removes secrets from text before it is persisted. A redaction error
// must fail the step instead of falling back to the raw text.
type Redactor interface {
	Redact(text string) (string, error)
}

// SecretRedactor replaces known secret values and common escaped forms with a
// fixed marker.
type SecretRedactor struct {
	patterns []string
}

func NewRedactor(secrets ...string) *SecretRedactor {
	seen := make(map[string]bool)
	var patterns []string
	add := func(value string) {
		if value == "" || seen[value] {
			return
		}
		seen[value] = true
		patterns = append(patterns, value)
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		add(secret)
		if encoded, err := json.Marshal(secret); err == nil && len(encoded) >= 2 {
			add(string(encoded[1 : len(encoded)-1]))
		}
		add(strconv.Quote(secret)[1 : len(strconv.Quote(secret))-1])
		add(url.QueryEscape(secret))
		add(url.PathEscape(secret))
	}
	sort.Slice(patterns, func(i, j int) bool {
		if len(patterns[i]) == len(patterns[j]) {
			return patterns[i] < patterns[j]
		}
		return len(patterns[i]) > len(patterns[j])
	})
	return &SecretRedactor{patterns: patterns}
}

func (r *SecretRedactor) Redact(text string) (string, error) {
	if r == nil || len(r.patterns) == 0 || text == "" {
		return text, nil
	}
	out := text
	for _, pattern := range r.patterns {
		out = strings.ReplaceAll(out, pattern, RedactedMarker)
	}
	return out, nil
}

func truncateUTF8Bytes(text string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text, false
	}
	cut := maxBytes
	for cut > 0 && (text[cut]&0xC0) == 0x80 {
		cut--
	}
	return text[:cut], true
}

func (e *Executor) evidenceMaxBytes() int {
	if e != nil && e.opts.MaxEvidenceBytes > 0 {
		return e.opts.MaxEvidenceBytes
	}
	return DefaultEvidenceMaxBytes
}

func (e *Executor) summaryMaxBytes() int {
	if e != nil && e.opts.MaxSummaryBytes > 0 {
		return e.opts.MaxSummaryBytes
	}
	return DefaultSummaryMaxBytes
}

func (e *Executor) defaultMaxOutputBytes() int {
	if e != nil && e.opts.DefaultMaxOutputBytes > 0 {
		return e.opts.DefaultMaxOutputBytes
	}
	return DefaultEvidenceMaxBytes
}
