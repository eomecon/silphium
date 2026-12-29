package kb

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHasSearchRune(t *testing.T) {
	cases := map[string]bool{
		"":        false,
		"   ":     false,
		"???":     false,
		"👋🌙":      false,
		"部署":      true,
		"make":    true,
		"20180":   true,
		"文档 怎么弄？": true,
	}
	for query, want := range cases {
		if got := hasSearchRune(query); got != want {
			t.Errorf("hasSearchRune(%q) = %v, want %v", query, got, want)
		}
	}
}

func TestDocSnippetShortBodyUnchanged(t *testing.T) {
	body := "  短文档正文  "
	if got := docSnippet(body, "正文", 50); got != "短文档正文" {
		t.Fatalf("docSnippet = %q, want trimmed body", got)
	}
}

func TestDocSnippetClipsAroundMatch(t *testing.T) {
	body := strings.Repeat("前", 500) + "关键句在这里" + strings.Repeat("后", 500)
	got := docSnippet(body, "关键句", 100)
	if n := utf8.RuneCountInString(got); n > 100 {
		t.Fatalf("snippet is %d runes, want <= 100", n)
	}
	if !strings.Contains(got, "关键句在这里") {
		t.Fatalf("snippet lost the match:\n%s", got)
	}
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatalf("clipped snippet should mark both ends:\n%s", got)
	}
	if !utf8.ValidString(got) {
		t.Fatal("snippet broke a multi-byte rune")
	}
}

func TestDocSnippetFallsBackToHead(t *testing.T) {
	body := strings.Repeat("甲", 300)
	got := docSnippet(body, "完全没有出现", 100)
	runes := []rune(got)
	if len(runes) != 100 {
		t.Fatalf("snippet len = %d runes, want 100", len(runes))
	}
	if !strings.HasPrefix(got, "甲") || !strings.HasSuffix(got, "…") {
		t.Fatalf("head fallback = %q", got)
	}
}

func TestDocSnippetMatchAtTailStaysInBounds(t *testing.T) {
	body := strings.Repeat("甲", 990) + "尾巴关键词" + strings.Repeat("乙", 100)
	got := docSnippet(body, "尾巴关键词", 80)
	if n := utf8.RuneCountInString(got); n > 80 {
		t.Fatalf("snippet is %d runes, want <= 80", n)
	}
	if !strings.Contains(got, "尾巴关键词") {
		t.Fatalf("tail match clipped away:\n%s", got)
	}
}

func TestMatchRuneOffsetCaseInsensitive(t *testing.T) {
	if got := matchRuneOffset("Use Make Build now", "make build"); got != 4 {
		t.Fatalf("offset = %d, want 4", got)
	}
	if got := matchRuneOffset("部署前请运行 make check", "部署 check"); got != 0 {
		t.Fatalf("whole-query match should win, got %d", got)
	}
	if got := matchRuneOffset("hello world", "xx world"); got != 6 {
		t.Fatalf("token fallback offset = %d, want 6", got)
	}
	if got := matchRuneOffset("hello", "nothing"); got != -1 {
		t.Fatalf("offset = %d, want -1", got)
	}
}
