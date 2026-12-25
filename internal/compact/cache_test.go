package compact

import "testing"

// Vector A: no prev, no focus, no files; two turns, the second with leading
// and trailing whitespace that TrimSpace removes. Design 4.6.
func TestCacheKeyVectors(t *testing.T) {
	vecA := CacheInput{
		PromptVersion: PromptVersion,
		Model:         "deepseek-v4.1-flash",
		LimitRunes:    2000,
		Focus:         "",
		Previous:      "",
		Turns: []Turn{
			turn(1, "user", "你好"),
			turn(2, "assistant", "  好的  "),
		},
		Files: nil,
	}
	if got, want := CacheKey(vecA), "3522e0f586f6b3cd1a791ea5921bcf1d4ebd12401e739211dc36b8cc94dc6846"; got != want {
		t.Fatalf("vector A CacheKey = %s, want %s", got, want)
	}
	// Canonical bytes of vector A, compared literally.
	wantCanonical := "scheme=27:silphium-compression-key-v1\n" +
		"prompt_version=10:summary-v1\n" +
		"model=19:deepseek-v4.1-flash\n" +
		"limit_runes=4:2000\n" +
		"focus=none\n" +
		"prev_hash=none\n" +
		"turns=2\n" +
		"  [0] 13:1\tuser\t你好\n" +
		"  [1] 18:2\tassistant\t好的\n" +
		"files=0\n"
	if got := cacheCanonical(vecA); got != wantCanonical {
		t.Fatalf("vector A canonical:\n%q\nwant:\n%q", got, wantCanonical)
	}

	// Vector B: focus, a real previous summary, three turns including system,
	// two files.
	vecB := CacheInput{
		PromptVersion: PromptVersion,
		Model:         "deepseek-v4.1-flash",
		LimitRunes:    2000,
		Focus:         "认证重构",
		Previous:      "上一版摘要",
		Turns: []Turn{
			turn(1, "user", "先看 internal/auth.go"),
			turn(2, "assistant", "已读，准备改 token.go"),
			turn(3, "system", "系统提示"),
		},
		Files: []string{"internal/auth.go", "internal/token.go"},
	}
	if got, want := CacheKey(vecB), "21df184e2629597ea2c1de08fa000c8d3541d4e15a6fa5bafeca242a22faaee6"; got != want {
		t.Fatalf("vector B CacheKey = %s, want %s", got, want)
	}
	if got, want := inputHash(vecB.Turns, vecB.Files), "7bdcc9e7b5cbec0789cee28c717955a51c9f534a9620ae3265726bfc01116e5c"; got != want {
		t.Fatalf("vector B inputHash = %s, want %s", got, want)
	}
	// File order matters for the turns+files segment: swapping the two files
	// changes the input hash.
	swapped := append([]string(nil), vecB.Files...)
	swapped[0], swapped[1] = swapped[1], swapped[0]
	if got := inputHash(vecB.Turns, swapped); got == "7bdcc9e7b5cbec0789cee28c717955a51c9f534a9620ae3265726bfc01116e5c" {
		t.Fatalf("swapped files kept the same input hash %s; order must be sensitive", got)
	}

	// Vector C: leading/trailing whitespace of turn content does not change
	// the key; interior whitespace does.
	vecC := vecA
	vecC.Turns = []Turn{turn(1, "user", "你好"), turn(2, "assistant", "好的")}
	if CacheKey(vecC) != CacheKey(vecA) {
		t.Fatalf("vector C: content=\"  好的  \" and \"好的\" must produce the same key")
	}
	vecC.Turns = []Turn{turn(1, "user", "你好"), turn(2, "assistant", "好 的")}
	if CacheKey(vecC) == CacheKey(vecA) {
		t.Fatalf("vector C: interior whitespace must change the key")
	}

	// Vector D: prev_hash does not TrimSpace the previous summary.
	vecD := vecB
	vecD.Previous = "上一版摘要 "
	if prevHash(vecD.Previous) == prevHash(vecB.Previous) {
		t.Fatalf("vector D: trailing space in Previous must change prev_hash")
	}
	if CacheKey(vecD) == CacheKey(vecB) {
		t.Fatalf("vector D: Previous with trailing space must change the key")
	}
	if got, want := prevHash("上一版摘要"), "2f008a5199ce9e8cc41be0fed64c3f94713ac0451a9bdfa935b69ce6dd8a9f52"; got != want {
		t.Fatalf("prevHash(上一版摘要) = %s, want %s", got, want)
	}
	if prevHash("") != "none" {
		t.Fatalf("prevHash(\"\") = %q, want none", prevHash(""))
	}
}

// Insensitive fields: prompt version, model, limit, focus, previous, turns,
// files each change the key when changed.
func TestCacheKeySensitiveFields(t *testing.T) {
	base := CacheInput{
		PromptVersion: PromptVersion,
		Model:         "deepseek-v4.1-flash",
		LimitRunes:    2000,
		Focus:         "认证重构",
		Previous:      "上一版摘要",
		Turns:         []Turn{turn(1, "user", "先看 internal/auth.go")},
		Files:         []string{"internal/auth.go"},
	}
	key := CacheKey(base)
	changed := []struct {
		name string
		mod  func(*CacheInput)
	}{
		{"prompt_version", func(in *CacheInput) { in.PromptVersion = "summary-v2" }},
		{"model", func(in *CacheInput) { in.Model = "other-model" }},
		{"limit_runes", func(in *CacheInput) { in.LimitRunes = 1000 }},
		{"focus", func(in *CacheInput) { in.Focus = "别的" }},
		{"previous", func(in *CacheInput) { in.Previous = "上一版摘要 " }},
		{"turns content", func(in *CacheInput) { in.Turns = []Turn{turn(1, "user", "别的")} }},
		{"turn seq", func(in *CacheInput) { in.Turns = []Turn{turn(2, "user", "先看 internal/auth.go")} }},
		{"files", func(in *CacheInput) { in.Files = []string{"internal/token.go"} }},
	}
	for _, tc := range changed {
		in := base
		tc.mod(&in)
		if CacheKey(in) == key {
			t.Errorf("changing %s did not change the key", tc.name)
		}
	}
	// Focus is trimmed by the function itself: " 认证重构 " == "认证重构".
	in := base
	in.Focus = "  认证重构  "
	if CacheKey(in) != key {
		t.Errorf("focus whitespace changed the key")
	}
}
