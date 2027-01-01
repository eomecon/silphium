package access

import (
	"regexp"

	"github.com/eomecon/silphium/internal/sqlpolicy"
)

// analyzeSQL classifies a statement with the shared sqlpolicy package after
// normalizing the engine alias to one of access's canonical engine names.
func analyzeSQL(engine, query string) (sqlpolicy.Analysis, error) {
	return sqlpolicy.Analyze(normalizeDBEngine(engine), query)
}

func compileSQLPolicyPattern(pattern string) (*regexp.Regexp, error) {
	return sqlpolicy.CompilePattern(pattern)
}
