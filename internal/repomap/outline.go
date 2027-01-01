package repomap

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// OutlineFile returns the outline of one source file inside root. tokens is
// the approximate budget (0 → DefaultTokens).
func OutlineFile(ctx context.Context, root, file string, tokens int) (Outline, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := checkContext(ctx); err != nil {
		return Outline{}, err
	}
	budget, err := normalizeTokens(tokens)
	if err != nil {
		return Outline{}, err
	}
	realRoot, _, err := resolveInRoot(root, ".")
	if err != nil {
		return Outline{}, err
	}
	realFile, relSlash, err := resolveInRoot(realRoot, file)
	if err != nil {
		return Outline{}, err
	}
	fi, err := os.Stat(realFile)
	if err != nil {
		if os.IsNotExist(err) {
			return Outline{}, fmt.Errorf("%w: %s", ErrNoPath, file)
		}
		return Outline{}, fmt.Errorf("读取文件失败: %w", err)
	}
	if fi.IsDir() {
		return Outline{}, fmt.Errorf("%w: %s", ErrNotFile, relSlash)
	}
	if !fi.Mode().IsRegular() {
		return Outline{}, fmt.Errorf("%w: %s", ErrNotFile, relSlash)
	}
	if isSensitiveName(filepath.Base(realFile)) {
		return Outline{}, fmt.Errorf("%w: 敏感文件不读取", ErrBadQuery)
	}
	if fi.Size() > MaxFileBytes {
		return Outline{}, fmt.Errorf("%w: 文件超过 1 MiB（%s）", ErrBadQuery, relSlash)
	}
	data, err := os.ReadFile(realFile)
	if err != nil {
		return Outline{}, fmt.Errorf("读取文件失败: %w", err)
	}
	lines := 0
	if len(data) > 0 {
		lines = strings.Count(string(data), "\n")
		if !strings.HasSuffix(string(data), "\n") {
			lines++
		}
	}
	ext := strings.ToLower(filepath.Ext(realFile))
	lang := langForExt(ext)
	out := Outline{
		Root:      realRoot,
		File:      relSlash,
		Language:  lang,
		Lines:     lines,
		Budget:    budget,
		Supported: lang != "",
	}

	compose := func(syms []OutlineSym, shown int, truncated bool, tokensVal int) string {
		head := fmt.Sprintf("repo_outline: root=%s file=%s language=%s symbols=%d/%d lines=%d tokens≈%d/%d truncated=%t",
			out.Root, out.File, out.Language, shown, len(syms), out.Lines, tokensVal, budget, truncated)
		if !out.Supported {
			head = fmt.Sprintf("repo_outline: root=%s file=%s language=%s supported=false symbols=0/0 lines=%d tokens≈%d/%d truncated=false",
				out.Root, out.File, out.Language, out.Lines, tokensVal, budget)
			return head + "\nv1 支持的语言: go, typescript, tsx, javascript, python\n"
		}
		var b strings.Builder
		b.WriteString(head)
		b.WriteByte('\n')
		for i := 0; i < shown; i++ {
			s := syms[i]
			indent := strings.Repeat("  ", s.Depth)
			lineRange := strconv.Itoa(s.Line)
			if s.EndLine > s.Line {
				lineRange = fmt.Sprintf("%d-%d", s.Line, s.EndLine)
			}
			sig := s.Signature
			if sig == "" {
				sig = s.Kind + " " + s.Name
			}
			fmt.Fprintf(&b, "%s%s  %-10s  %s\n", indent, lineRange, s.Kind, sig)
		}
		if truncated {
			fmt.Fprintf(&b, "… 还有 %d 个符号\n", len(syms)-shown)
		}
		return b.String()
	}
	fixedPoint := func(build func(tok int) string) (string, int) {
		tok := 0
		var text string
		for i := 0; i < 6; i++ {
			text = build(tok)
			nt := EstimateTokens(text)
			if nt == tok {
				break
			}
			tok = nt
		}
		text = build(tok)
		return text, EstimateTokens(text)
	}

	if !out.Supported {
		out.Language = displayLangForExt(ext)
		text, tok := fixedPoint(func(t int) string { return compose(nil, 0, false, t) })
		out.Text = text
		out.Tokens = tok
		return out, nil
	}

	tg := taggerFor(lang)
	syms, terr := recoverOutline(func() ([]OutlineSym, error) { return tg.outline(relSlash, data) })
	if terr != nil {
		return Outline{}, fmt.Errorf("解析失败（%s）: %w", relSlash, terr)
	}
	out.Total = len(syms)

	// Find the largest shown count that fits the budget.
	best := 0
	var bestText string
	bestTok := 0
	for k := 1; k <= len(syms); k++ {
		truncated := k < len(syms)
		text, tok := fixedPoint(func(t int) string { return compose(syms, k, truncated, t) })
		if tok > budget {
			break
		}
		best, bestText, bestTok = k, text, tok
	}
	if best == 0 {
		bestText, bestTok = fixedPoint(func(t int) string { return compose(syms, 0, len(syms) > 0, t) })
	}
	out.Truncated = best < len(syms)
	out.Text = bestText
	out.Tokens = bestTok
	if best > 0 {
		out.Symbols = append([]OutlineSym(nil), syms[:best]...)
	}
	return out, nil
}
