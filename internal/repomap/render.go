package repomap

import (
	"fmt"
	"strings"
)

// mapItem is one candidate in the map's total order: either a definition or
// an unsigned "other code" file.
type mapItem struct {
	other   bool
	fileIdx int
	defIdx  int
	rel     string
}

// headerInfo carries everything the map header line reports.
type headerInfo struct {
	root         string
	scope        string
	filesIndexed int
	filesShown   int
	symbolsShown int
	symbolsTotal int
	budget       int
	truncated    bool
	skipped      int
	elapsedMS    int64
	fileLimit    bool
	edgeLimit    bool
	tokens       int
}

func (h headerInfo) line() string {
	s := fmt.Sprintf("repo_map: root=%s scope=%s files=%d/%d symbols=%d/%d tokens≈%d/%d truncated=%t skipped=%d elapsed_ms=%d",
		h.root, h.scope, h.filesShown, h.filesIndexed, h.symbolsShown, h.symbolsTotal,
		h.tokens, h.budget, h.truncated, h.skipped, h.elapsedMS)
	if h.fileLimit {
		s += " note=file_limit"
	}
	if h.edgeLimit {
		s += " note=edge_limit"
	}
	return s
}

// mapItems returns the total candidate order: ranked definitions first, then
// unsigned code files.
func mapItems(g graphResult) []mapItem {
	items := make([]mapItem, 0, len(g.ranked)+len(g.others))
	for _, r := range g.ranked {
		items = append(items, mapItem{fileIdx: r.fileIdx, defIdx: r.defIdx, rel: g.files[r.fileIdx].rel})
	}
	for _, rel := range g.others {
		items = append(items, mapItem{other: true, rel: rel})
	}
	return items
}

// renderBody renders items[:prefixLen] without the header line.
func renderBody(g graphResult, items []mapItem, prefixLen int) (body string, filesShown, symbolsShown int, firstFile, firstName string, shownFiles []FileResult) {
	if prefixLen > len(items) {
		prefixLen = len(items)
	}
	order := make([]int, 0)
	retained := map[int]map[int]bool{}
	var otherPaths []string
	for i := 0; i < prefixLen; i++ {
		it := items[i]
		if it.other {
			otherPaths = append(otherPaths, it.rel)
			continue
		}
		if retained[it.fileIdx] == nil {
			retained[it.fileIdx] = map[int]bool{}
			order = append(order, it.fileIdx)
		}
		retained[it.fileIdx][it.defIdx] = true
	}

	var b strings.Builder
	for _, fi := range order {
		defs := g.tags[fi].Defs
		rel := g.files[fi].rel
		b.WriteString(rel)
		b.WriteByte('\n')
		if firstFile == "" {
			firstFile = rel
		}
		kept := retained[fi]
		// suffixHas[j] = exists k >= j retained
		suffixHas := make([]bool, len(defs)+1)
		for j := len(defs) - 1; j >= 0; j-- {
			suffixHas[j] = suffixHas[j+1] || kept[j]
		}
		seenAny := false
		emittedOmit := false
		var fr FileResult
		fr.Path = rel
		for j, def := range defs {
			if kept[j] {
				sig := def.Signature
				if sig == "" {
					sig = def.Kind + " " + def.Name
				}
				b.WriteString("  ")
				b.WriteString(sig)
				b.WriteByte('\n')
				symbolsShown++
				fr.Symbols = append(fr.Symbols, Symbol{
					Name: def.Name, Kind: def.Kind, Line: def.Line, EndLine: def.EndLine,
					Signature: def.Signature, Scope: def.Scope,
				})
				if firstName == "" {
					firstName = def.Name
				}
				seenAny = true
				emittedOmit = false
				continue
			}
			if !emittedOmit && (j == 0 || seenAny) && suffixHas[j+1] {
				b.WriteString("  ⋮\n")
				emittedOmit = true
			}
		}
		filesShown++
		shownFiles = append(shownFiles, fr)
	}

	if len(otherPaths) > 0 {
		b.WriteString(otherLine(otherPaths))
		b.WriteByte('\n')
	}
	if firstFile != "" {
		b.WriteString("next: repo_outline ")
		b.WriteString(firstFile)
		if firstName != "" {
			b.WriteString(" · repo_search_symbol ")
			b.WriteString(firstName)
		}
		b.WriteByte('\n')
	}
	return b.String(), filesShown, symbolsShown, firstFile, firstName, shownFiles
}

// otherLine renders the unsigned code files block, truncating the path list
// to 300 runes when it is longer.
func otherLine(paths []string) string {
	const prefix = "其它代码文件（无符号）: "
	const maxRunes = 300
	list := strings.Join(paths, " ")
	r := []rune(list)
	if len(r) > maxRunes {
		list = string(r[:maxRunes]) + " …"
	}
	return prefix + list
}

// renderMap binary-searches the largest prefix of items whose rendered text
// fits the budget. It returns the text, the shown counts, the number of defs
// shown, and the retained FileResults.
func renderMap(g graphResult, items []mapItem, info headerInfo) (text string, infoOut headerInfo, filesShown, symbolsShown int, files []FileResult) {
	budget := info.budget
	build := func(n int) (string, int, int, string, string, []FileResult) {
		body, fs, ss, ff, fn, fr := renderBody(g, items, n)
		if n == 0 {
			if len(items) == 0 {
				body = "（没有可展示的符号：仓库内没有受支持的源码文件）\n"
			} else {
				body = "（预算过小，未放下任何符号；可调大 tokens）\n"
			}
			fs, ss, ff, fn, fr = 0, 0, "", "", nil
		}
		h := info
		h.filesShown, h.symbolsShown = fs, ss
		h.truncated = n < len(items) || info.fileLimit || info.edgeLimit
		if len(items) == 0 {
			h.truncated = info.fileLimit || info.edgeLimit
		}
		// Fixed point for the tokens value embedded in the header.
		tokens := 0
		var full string
		for i := 0; i < 6; i++ {
			h.tokens = tokens
			full = h.line() + "\n" + body
			nt := EstimateTokens(full)
			if nt == tokens {
				break
			}
			tokens = nt
		}
		h.tokens = tokens
		full = h.line() + "\n" + body
		return full, fs, ss, ff, fn, fr
	}

	lo, hi := 0, len(items)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		full, _, _, _, _, _ := build(mid)
		if EstimateTokens(full) <= budget {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	// Guard against non-monotonic corner cases: shrink until it fits.
	for lo > 0 {
		full, _, _, _, _, _ := build(lo)
		if EstimateTokens(full) <= budget {
			break
		}
		lo--
	}
	full, fs, ss, _, _, fr := build(lo)
	infoOut = info
	infoOut.filesShown, infoOut.symbolsShown = fs, ss
	infoOut.truncated = lo < len(items) || info.fileLimit || info.edgeLimit
	if len(items) == 0 {
		infoOut.truncated = info.fileLimit || info.edgeLimit
	}
	infoOut.tokens = EstimateTokens(full)
	return full, infoOut, fs, ss, fr
}
