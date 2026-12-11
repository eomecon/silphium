package memory

import (
	"crypto/sha256"
	"encoding/hex"
)

// Dedupe is the stable identity of a memory: scope, type and the normalized
// content. The unique index on this hash is what makes Propose idempotent, and
// an identical hash also counts as "the same memory" when adopting.
func Dedupe(scope, typ, content string) string {
	sum := sha256.Sum256([]byte(scope + "|" + typ + "|" + Normalize(content)))
	return hex.EncodeToString(sum[:])
}
