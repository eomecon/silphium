// Package kbchunk splits a knowledge-base document body into searchable
// chunks. It is pure text logic with no database or service dependency so
// both the store (search backfill) and the kb service can share it.
//
// The split is structure-first: Markdown ATX headings start a new chunk, blank
// lines separate paragraphs, and paragraphs are packed into chunks up to a
// soft target. A single block longer than the hard cap is cut into fixed
// windows with sentence-aware boundaries and a rune overlap, so a long
// paragraph never loses the sentence that straddles a boundary.
package kbchunk

import (
	"strings"
	"unicode"
)

const (
	// DefaultTargetRunes is the soft packing target for one chunk.
	DefaultTargetRunes = 800
	// DefaultMaxRunes is the hard cap for one chunk (well under the old
	// 20000-rune whole-document FTS limit).
	DefaultMaxRunes = 1200
	// DefaultOverlapRunes is the overlap between windows of a long block.
	DefaultOverlapRunes = 120
)

// Options controls SplitWith. Zero values fall back to the defaults.
type Options struct {
	TargetRunes  int
	MaxRunes     int
	OverlapRunes int // negative disables overlap
}

// Chunk is one searchable slice of a document body.
type Chunk struct {
	// Index is the zero-based ordinal in the document.
	Index int
	// Text is the chunk content, trimmed of leading/trailing whitespace.
	Text string
	// Heading is the nearest Markdown heading at or before the chunk.
	Heading string
	// Offset is the rune offset of Text's first rune in the source body.
	Offset int
}

// Split chunks body using the default options.
func Split(body string) []Chunk {
	return SplitWith(body, Options{})
}

// SplitWith chunks body with explicit options. Offsets are counted in runes so
// mixed Chinese/English text never splits a UTF-8 sequence.
func SplitWith(body string, opt Options) []Chunk {
	target, hardMax, overlap := normalizeOptions(opt)
	rs := []rune(body)
	blocks := splitBlocks(rs)
	if len(blocks) == 0 {
		return nil
	}

	var chunks []Chunk
	curStart, curEnd := -1, -1
	curHeading := ""
	curHasBody := false
	activeHeading := ""

	flush := func() {
		if curStart < 0 {
			return
		}
		emit(&chunks, rs, curStart, curEnd, curHeading)
		curStart, curEnd = -1, -1
		curHeading = ""
		curHasBody = false
	}

	for _, b := range blocks {
		if b.heading {
			activeHeading = b.title
			flush()
			curStart, curEnd = b.start, b.end
			curHeading = activeHeading
			continue
		}
		blockLen := b.end - b.start
		if blockLen > hardMax {
			// Flush whatever came before. If the open chunk is only a heading,
			// keep the heading as the prefix of the first window instead of
			// emitting a heading-only chunk.
			if curStart >= 0 && !curHasBody {
				splitWindows(&chunks, rs, curStart, b.end, curHeading, target, hardMax, overlap)
				curStart, curEnd = -1, -1
				curHeading = ""
				curHasBody = false
				continue
			}
			flush()
			splitWindows(&chunks, rs, b.start, b.end, activeHeading, target, hardMax, overlap)
			continue
		}
		// A heading-only open chunk may absorb a block that is a bit past the
		// soft target, as long as the combined chunk stays under the hard cap.
		if curStart >= 0 && (b.end-curStart > hardMax || (curHasBody && b.end-curStart > target)) {
			flush()
		}
		if curStart < 0 {
			curStart, curEnd = b.start, b.end
			curHeading = activeHeading
		} else {
			curEnd = b.end
		}
		curHasBody = true
	}
	flush()
	return chunks
}

func normalizeOptions(opt Options) (target, hardMax, overlap int) {
	target = opt.TargetRunes
	if target <= 0 {
		target = DefaultTargetRunes
	}
	hardMax = opt.MaxRunes
	if hardMax <= 0 {
		hardMax = DefaultMaxRunes
	}
	if hardMax < target {
		hardMax = target
	}
	switch {
	case opt.OverlapRunes < 0:
		overlap = 0
	case opt.OverlapRunes == 0:
		overlap = DefaultOverlapRunes
	default:
		overlap = opt.OverlapRunes
	}
	if overlap >= hardMax {
		overlap = hardMax / 4
	}
	return target, hardMax, overlap
}

type block struct {
	start, end int
	heading    bool
	title      string
}

// splitBlocks turns the body into heading and paragraph ranges (rune offsets).
// Fenced code blocks keep their internal blank lines and never treat a "#" line
// inside them as a heading.
func splitBlocks(rs []rune) []block {
	var blocks []block
	n := len(rs)
	inFence := false
	fenceChar := byte(0)
	paraStart, paraEnd := -1, -1

	flushPara := func() {
		if paraStart >= 0 {
			blocks = append(blocks, block{start: paraStart, end: paraEnd})
			paraStart, paraEnd = -1, -1
		}
	}

	pos := 0
	for pos < n {
		lineStart := pos
		for pos < n && rs[pos] != '\n' {
			pos++
		}
		lineEnd := pos
		if pos < n {
			pos++
		}
		line := strings.TrimRight(string(rs[lineStart:lineEnd]), "\r")
		trimmed := strings.TrimSpace(line)

		if inFence {
			paraEnd = lineEnd
			if isFenceClose(trimmed, fenceChar) {
				inFence = false
				fenceChar = 0
				flushPara()
			}
			continue
		}
		if marker, ok := fenceOpen(trimmed); ok {
			flushPara()
			inFence = true
			fenceChar = marker
			paraStart, paraEnd = lineStart, lineEnd
			continue
		}
		if trimmed == "" {
			flushPara()
			continue
		}
		if title, ok := headingTitle(trimmed); ok {
			flushPara()
			blocks = append(blocks, block{start: lineStart, end: lineEnd, heading: true, title: title})
			continue
		}
		if paraStart < 0 {
			paraStart = lineStart
		}
		paraEnd = lineEnd
	}
	flushPara()
	return blocks
}

func fenceOpen(trimmed string) (byte, bool) {
	if strings.HasPrefix(trimmed, "```") {
		return '`', true
	}
	if strings.HasPrefix(trimmed, "~~~") {
		return '~', true
	}
	return 0, false
}

func isFenceClose(trimmed string, marker byte) bool {
	if marker == 0 {
		return false
	}
	prefix := strings.Repeat(string(marker), 3)
	return strings.HasPrefix(trimmed, prefix)
}

// headingTitle recognizes an ATX heading ("# Title" .. "###### Title").
func headingTitle(line string) (string, bool) {
	i := 0
	for i < len(line) && line[i] == '#' {
		i++
	}
	if i == 0 || i > 6 {
		return "", false
	}
	if i < len(line) && line[i] != ' ' && line[i] != '\t' {
		return "", false
	}
	title := strings.TrimSpace(strings.TrimRight(line[i:], "# \t"))
	if title == "" {
		return "", false
	}
	return title, true
}

// splitWindows cuts one oversized block into sentence-aware windows of at
// most hardMax runes, each overlapping the previous by overlap runes.
func splitWindows(out *[]Chunk, rs []rune, start, end int, heading string, target, hardMax, overlap int) {
	pos := start
	for pos < end {
		limit := pos + hardMax
		if limit >= end {
			emit(out, rs, pos, end, heading)
			break
		}
		minCut := pos + target/2
		if minCut > limit {
			minCut = limit
		}
		if minCut <= pos {
			minCut = pos + 1
		}
		cut := lastSentenceCut(rs, minCut, limit)
		if cut <= pos {
			cut = limit
		}
		emit(out, rs, pos, cut, heading)
		next := cut - overlap
		if next <= pos {
			next = pos + 1
		}
		pos = next
	}
}

// lastSentenceCut returns the offset just past the last sentence terminator in
// rs[lo:hi], or hi when there is none. Cutting after the terminator keeps the
// sentence whole in the current window.
func lastSentenceCut(rs []rune, lo, hi int) int {
	if lo < 0 {
		lo = 0
	}
	if hi > len(rs) {
		hi = len(rs)
	}
	for i := hi - 1; i >= lo; i-- {
		switch rs[i] {
		case '。', '！', '？', '；', '.', '!', '?', ';', '\n':
			return i + 1
		}
	}
	return hi
}

func emit(out *[]Chunk, rs []rune, start, end int, heading string) {
	if start < 0 {
		start = 0
	}
	if end > len(rs) {
		end = len(rs)
	}
	for start < end && unicode.IsSpace(rs[start]) {
		start++
	}
	for end > start && unicode.IsSpace(rs[end-1]) {
		end--
	}
	if start >= end {
		return
	}
	*out = append(*out, Chunk{
		Index:   len(*out),
		Text:    string(rs[start:end]),
		Heading: heading,
		Offset:  start,
	})
}
