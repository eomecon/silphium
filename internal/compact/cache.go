package compact

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// CacheInput is everything that changes the summary text for the same history.
type CacheInput struct {
	PromptVersion string   // PromptVersion constant
	Model         string   // summary model (Compactor.Model resolved value)
	LimitRunes    int      // c.maxSummaryRunes()
	Focus         string   // trimmed focus at Prepare entry (empty = none)
	Previous      string   // previous full content, verbatim (empty = none)
	Turns         []Turn   // candidate segment (the folded middle), seq ascending
	Files         []string // mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))
}

// CacheScheme is the versioned prefix of the canonical key bytes.
const CacheScheme = "silphium-compression-key-v1"

// CacheKey is the sha256 hex (lowercase) of the canonical byte string
// (design 4.6 / PRD 3.2.2). M2 reads and writes it; M1 only the pure function.
func CacheKey(in CacheInput) string {
	return sha256Hex(cacheCanonical(in))
}

// cacheCanonical builds the canonical byte string (forked for tests and
// debugging).
func cacheCanonical(in CacheInput) string {
	var b strings.Builder
	writeField(&b, "scheme", CacheScheme)
	writeField(&b, "prompt_version", in.PromptVersion)
	writeField(&b, "model", in.Model)
	writeField(&b, "limit_runes", strconv.Itoa(in.LimitRunes))
	focus := strings.TrimSpace(in.Focus)
	if focus == "" {
		b.WriteString("focus=none\n")
	} else {
		writeField(&b, "focus", focus)
	}
	if in.Previous == "" {
		b.WriteString("prev_hash=none\n")
	} else {
		writeField(&b, "prev_hash", sha256Hex(in.Previous))
	}
	writeTurnsAndFiles(&b, in.Turns, in.Files)
	return b.String()
}

// inputHash is the sha256 hex of the turns+files segment only (no scheme,
// prompt version, model, limit, focus or previous). Used for diagnostics in
// conversation_summary.input_hash; it does not take part in the cache key.
func inputHash(turns []Turn, files []string) string {
	var b strings.Builder
	writeTurnsAndFiles(&b, turns, files)
	return sha256Hex(b.String())
}

// prevHash normalises the previous summary: empty is "none", otherwise the
// sha256 hex of its raw bytes (no TrimSpace).
func prevHash(previous string) string {
	if previous == "" {
		return "none"
	}
	return sha256Hex(previous)
}

func writeTurnsAndFiles(b *strings.Builder, turns []Turn, files []string) {
	b.WriteString("turns=")
	b.WriteString(strconv.Itoa(len(turns)))
	b.WriteString("\n")
	for i, turn := range turns {
		value := strconv.Itoa(turn.Seq) + "\t" + turn.Role + "\t" + strings.TrimSpace(turn.Content)
		b.WriteString("  [")
		b.WriteString(strconv.Itoa(i))
		b.WriteString("] ")
		writeLengthValue(b, value)
	}
	b.WriteString("files=")
	b.WriteString(strconv.Itoa(len(files)))
	b.WriteString("\n")
	for i, file := range files {
		b.WriteString("  [")
		b.WriteString(strconv.Itoa(i))
		b.WriteString("] ")
		writeLengthValue(b, file)
	}
}

// writeField writes "name=<byte length>:<value>\n".
func writeField(b *strings.Builder, name, value string) {
	b.WriteString(name)
	b.WriteString("=")
	writeLengthValue(b, value)
}

func writeLengthValue(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteString(":")
	b.WriteString(value)
	b.WriteString("\n")
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
