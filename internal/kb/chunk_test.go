package kb

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/kbchunk"
)

// assertChunkIntegrity verifies every chunk is an exact slice of the body at
// its rune offset, stays under the hard cap, and has sequential indices.
func assertChunkIntegrity(t *testing.T, body string, chunks []kbchunk.Chunk, maxRunes int) {
	t.Helper()
	rs := []rune(body)
	for i, c := range chunks {
		if c.Index != i {
			t.Fatalf("chunk %d has index %d", i, c.Index)
		}
		if c.Offset < 0 || c.Offset > len(rs) {
			t.Fatalf("chunk %d offset %d out of range %d", i, c.Offset, len(rs))
		}
		if !strings.HasPrefix(string(rs[c.Offset:]), c.Text) {
			t.Fatalf("chunk %d text not at offset %d: %q", i, c.Offset, c.Text)
		}
		if n := utf8.RuneCountInString(c.Text); maxRunes > 0 && n > maxRunes {
			t.Fatalf("chunk %d has %d runes, hard cap %d", i, n, maxRunes)
		}
		if c.Text == "" {
			t.Fatalf("chunk %d is empty", i)
		}
	}
}

func TestChunkEmptyAndWhitespace(t *testing.T) {
	for _, body := range []string{"", "   \n\n\t\r\n  "} {
		if got := kbchunk.Split(body); len(got) != 0 {
			t.Fatalf("Split(%q) = %+v, want no chunks", body, got)
		}
	}
}

func TestChunkShortTextKeepsOffsetZero(t *testing.T) {
	body := "  Hello 世界，这是一段短文本。\n\n第二段。  "
	chunks := kbchunk.Split(body)
	if len(chunks) != 1 {
		t.Fatalf("got %d chunks, want 1: %+v", len(chunks), chunks)
	}
	if chunks[0].Offset != 2 {
		t.Fatalf("offset = %d, want 2 (leading spaces trimmed)", chunks[0].Offset)
	}
	if chunks[0].Text != "Hello 世界，这是一段短文本。\n\n第二段。" {
		t.Fatalf("text = %q", chunks[0].Text)
	}
	assertChunkIntegrity(t, body, chunks, kbchunk.DefaultMaxRunes)
}

func TestChunkMixedChineseEnglish(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 12; i++ {
		b.WriteString("段落 ")
		b.WriteString(strings.Repeat("中文内容混合 English words 和数字 12345。", 4))
		b.WriteString("\n\n")
	}
	body := b.String()
	chunks := kbchunk.Split(body)
	if len(chunks) < 2 {
		t.Fatalf("want multiple chunks, got %d", len(chunks))
	}
	assertChunkIntegrity(t, body, chunks, kbchunk.DefaultMaxRunes)
	// Rune offsets, not byte offsets: a Chinese prefix must not corrupt text.
	for _, c := range chunks {
		if !utf8.ValidString(c.Text) {
			t.Fatalf("chunk %d is not valid UTF-8", c.Index)
		}
	}
}

func TestChunkMarkdownHeadings(t *testing.T) {
	body := `# 一、概览
这是一段简介。

## 二、部署步骤
先运行 make check，再发布。

### 细节
部署前检查配置。

## 三、回滚
回滚到上一个版本。
`
	chunks := kbchunk.Split(body)
	if len(chunks) != 4 {
		t.Fatalf("got %d chunks, want 4 (one per heading): %+v", len(chunks), chunks)
	}
	wantHeadings := []string{"一、概览", "二、部署步骤", "细节", "三、回滚"}
	for i, want := range wantHeadings {
		if chunks[i].Heading != want {
			t.Fatalf("chunk %d heading = %q, want %q", i, chunks[i].Heading, want)
		}
		if !strings.Contains(chunks[i].Text, want) {
			t.Fatalf("chunk %d text %q should include heading line", i, chunks[i].Text)
		}
	}
	if !strings.Contains(chunks[1].Text, "make check") || !strings.Contains(chunks[2].Text, "检查配置") {
		t.Fatalf("chunks lost section content: %+v", chunks)
	}
	assertChunkIntegrity(t, body, chunks, kbchunk.DefaultMaxRunes)
}

func TestChunkHeadingInsideCodeFenceIsNotHeading(t *testing.T) {
	body := "## 安装\n\n```sh\n# this is a shell comment\necho hi\n```\n\n继续正文。\n"
	chunks := kbchunk.Split(body)
	if len(chunks) != 1 {
		t.Fatalf("got %d chunks, want 1: %+v", len(chunks), chunks)
	}
	if chunks[0].Heading != "安装" {
		t.Fatalf("heading = %q, want 安装", chunks[0].Heading)
	}
	if !strings.Contains(chunks[0].Text, "# this is a shell comment") {
		t.Fatalf("code fence content lost: %q", chunks[0].Text)
	}
	assertChunkIntegrity(t, body, chunks, kbchunk.DefaultMaxRunes)
}

func TestChunkLongParagraphWindowsWithOverlap(t *testing.T) {
	// One paragraph with no blank lines, longer than the hard cap.
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("第")
		b.WriteString(strings.Repeat("长", 10))
		b.WriteString("句话结束。")
	}
	body := b.String()
	opts := kbchunk.Options{TargetRunes: 200, MaxRunes: 300, OverlapRunes: 40}
	chunks := kbchunk.SplitWith(body, opts)
	if len(chunks) < 3 {
		t.Fatalf("want multiple windows, got %d", len(chunks))
	}
	assertChunkIntegrity(t, body, chunks, opts.MaxRunes)

	rs := []rune(body)
	for i := 1; i < len(chunks); i++ {
		prev, cur := chunks[i-1], chunks[i]
		prevEnd := prev.Offset + len([]rune(prev.Text))
		if cur.Offset >= prevEnd {
			t.Fatalf("chunk %d starts at %d, no overlap with previous end %d", i, cur.Offset, prevEnd)
		}
		overlap := string(rs[cur.Offset:prevEnd])
		if overlap == "" {
			t.Fatalf("chunk %d overlap is empty", i)
		}
		if !strings.HasPrefix(cur.Text, overlap) || !strings.HasSuffix(prev.Text, overlap) {
			t.Fatalf("chunk %d overlap mismatch: prev=%q cur=%q overlap=%q", i, prev.Text, cur.Text, overlap)
		}
		if len([]rune(overlap)) < opts.OverlapRunes/2 {
			t.Fatalf("chunk %d overlap %d runes, want ~%d", i, len([]rune(overlap)), opts.OverlapRunes)
		}
	}
	// Every rune of the paragraph must be covered by at least one window,
	// ignoring the trailing full stop trimmed after a sentence cut.
	covered := make([]bool, len(rs))
	for _, c := range chunks {
		start := c.Offset
		for i := start; i < start+len([]rune(c.Text)); i++ {
			covered[i] = true
		}
	}
	for i, r := range rs {
		if !covered[i] && r != '。' {
			t.Fatalf("rune %d (%q) not covered by any chunk", i, r)
		}
	}
}

func TestChunkLongMixedDocumentCoversAllContent(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 160; i++ {
		b.WriteString("## 章节 ")
		b.WriteString(strings.Repeat("章", i%10+1))
		b.WriteString("\n")
		b.WriteString(strings.Repeat("这是该章节的正文内容，包含 English words 与标点。", 4))
		b.WriteString("\n\n")
	}
	body := b.String()
	if n := utf8.RuneCountInString(body); n <= 20000 {
		t.Fatalf("test body only %d runes, want > old 20000 cap", n)
	}
	chunks := kbchunk.Split(body)
	assertChunkIntegrity(t, body, chunks, kbchunk.DefaultMaxRunes)

	rs := []rune(body)
	covered := make([]bool, len(rs))
	for _, c := range chunks {
		for i := c.Offset; i < c.Offset+len([]rune(c.Text)); i++ {
			covered[i] = true
		}
	}
	for i, r := range rs {
		if !covered[i] && r != '。' && r != '\n' {
			t.Fatalf("rune %d (%q) not covered", i, r)
		}
	}
	if kbchunk.DefaultMaxRunes > 20000 {
		t.Fatalf("DefaultMaxRunes %d exceeds the old 20000 per-FTS-record budget", kbchunk.DefaultMaxRunes)
	}
}

func TestChunkLongHeadingPlusLongParagraphKeepsHeading(t *testing.T) {
	body := "## 长段落\n" + strings.Repeat("这是一句很长的正文。", 300)
	opts := kbchunk.Options{TargetRunes: 200, MaxRunes: 300, OverlapRunes: 30}
	chunks := kbchunk.SplitWith(body, opts)
	if len(chunks) < 2 {
		t.Fatalf("got %d chunks, want multiple", len(chunks))
	}
	assertChunkIntegrity(t, body, chunks, opts.MaxRunes)
	if chunks[0].Heading != "长段落" {
		t.Fatalf("chunk 0 heading = %q", chunks[0].Heading)
	}
	if !strings.Contains(chunks[0].Text, "## 长段落") {
		t.Fatalf("first window should keep the heading: %q", chunks[0].Text)
	}
	for i, c := range chunks {
		if !strings.Contains(c.Text, "## 长段落") && c.Heading != "长段落" {
			t.Fatalf("chunk %d lost heading label: %+v", i, c)
		}
	}
}
