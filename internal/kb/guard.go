package kb

import (
	"errors"
	"regexp"
	"strings"
)

var (
	errSecretLike  = errors.New("内容疑似包含密钥或证件信息，已拒绝写入知识库；请脱敏后再试")
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}\b`),
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
		regexp.MustCompile(`(?i)\b(password|passwd|secret|api[_-]?key|access[_-]?token)\s*[:=]\s*\S{4,}`),
		regexp.MustCompile(`\b[1-9]\d{5}(19|20)\d{2}(0[1-9]|1[0-2])(0[1-9]|[12]\d|3[01])\d{3}[0-9Xx]\b`),
	}
)

// ScanContent rejects text that looks like a credential or a national id
// before it is written to the knowledge base.
func ScanContent(content string) error {
	text := strings.TrimSpace(content)
	for _, re := range secretPatterns {
		if re.MatchString(text) {
			return errSecretLike
		}
	}
	return nil
}
