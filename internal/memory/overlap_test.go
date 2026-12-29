package memory

import "testing"

func TestBigramOverlap(t *testing.T) {
	if shared, score := BigramOverlap("", "任意内容"); shared != 0 || score != 0 {
		t.Fatalf("empty input = (%d, %v), want (0, 0)", shared, score)
	}
	shared, score := BigramOverlap("发版前要跑一遍 make test", "发版前要跑一遍 make test，确认全部通过")
	if shared == 0 || score != 1 {
		t.Fatalf("containment = (%d, %v), want all shorter bigrams shared", shared, score)
	}
	// Nouns shared, sentences unrelated: the coefficient stays well below a
	// citation-grade overlap.
	shared, score = BigramOverlap("今天天气不错，适合出门散步", "发版前要跑一遍 make test，确认全部通过")
	if shared != 0 || score != 0 {
		t.Fatalf("unrelated = (%d, %v), want (0, 0)", shared, score)
	}
	_, partial := BigramOverlap("中文标点规则", "中文标点规则和英文标点规则")
	if partial <= 0 || partial > 1 {
		t.Fatalf("partial score = %v, want in (0, 1]", partial)
	}
}
