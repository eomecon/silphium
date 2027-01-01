package repomap

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
)

// matchRank scores how well name matches query: 0 exact, 1 case-insensitive
// equal, 2 case-insensitive prefix, 3 case-insensitive substring, -1 no match.
func matchRank(query, name string) int {
	if name == query {
		return 0
	}
	if strings.EqualFold(name, query) {
		return 1
	}
	lq, ln := strings.ToLower(query), strings.ToLower(name)
	if strings.HasPrefix(ln, lq) {
		return 2
	}
	if strings.Contains(ln, lq) {
		return 3
	}
	return -1
}

type defCandidate struct {
	rank int
	path string
	hit  Hit
}

// Search finds definitions (and optionally references) matching opt.Query.
func Search(ctx context.Context, opt SearchOptions) (SearchResult, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := checkContext(ctx); err != nil {
		return SearchResult{}, err
	}
	query := strings.TrimSpace(opt.Query)
	if query == "" {
		return SearchResult{}, fmt.Errorf("%w: query 不能为空", ErrBadQuery)
	}
	if len([]rune(query)) > MaxQueryRunes {
		return SearchResult{}, fmt.Errorf("%w: query 超过 %d 个字符", ErrBadQuery, MaxQueryRunes)
	}
	kind := strings.TrimSpace(opt.Kind)
	if kind != "" && !validSearchKind(kind) {
		return SearchResult{}, fmt.Errorf("%w: kind=%q 不在允许值内（function method class interface type struct enum const var module）", ErrBadQuery, kind)
	}
	limit := opt.Limit
	if limit == 0 {
		limit = DefaultSearchLimit
	}
	if limit < 1 || limit > MaxSearchLimit {
		return SearchResult{}, fmt.Errorf("%w: limit=%d（范围 1–%d）", ErrBadQuery, limit, MaxSearchLimit)
	}
	realRoot, _, err := resolveInRoot(strings.TrimSpace(opt.Root), ".")
	if err != nil {
		return SearchResult{}, err
	}
	scopeArg := strings.TrimSpace(opt.Scope)
	scopeDir := realRoot
	scopeOut := "."
	if scopeArg != "" && scopeArg != "." {
		realScope, relSlash, rerr := resolveInRoot(realRoot, scopeArg)
		if rerr != nil {
			return SearchResult{}, rerr
		}
		fi, serr := os.Stat(realScope)
		if serr != nil {
			return SearchResult{}, fmt.Errorf("读取搜索范围失败: %w", serr)
		}
		if !fi.IsDir() {
			return SearchResult{}, fmt.Errorf("%w: %s", ErrNotDir, relSlash)
		}
		scopeDir = realScope
		scopeOut = relSlash
		if scopeOut == "" {
			scopeOut = "."
		}
	}

	walk, err := collectFiles(realRoot, scopeDir)
	if err != nil {
		return SearchResult{}, err
	}

	res := SearchResult{
		Root:         realRoot,
		Scope:        scopeOut,
		Query:        query,
		FilesIndexed: len(walk.sources),
		Skipped:      walk.skipped,
	}
	var cands []defCandidate
	// refLines collects reference line numbers for names that match a def,
	// keyed by name then file path then line.
	refLines := map[string]map[string][]int{}
	nameKind := map[string]string{}
	matchedNames := map[string]bool{}

	for _, sf := range walk.sources {
		if err := checkContext(ctx); err != nil {
			return SearchResult{}, err
		}
		ft, terr := loadTags(sf)
		if terr != nil {
			res.Skipped++
			continue
		}
		res.DefsIndexed += len(ft.Defs)
		for _, def := range ft.Defs {
			if kind != "" && def.Kind != kind {
				continue
			}
			rank := matchRank(query, def.Name)
			if rank < 0 {
				continue
			}
			cands = append(cands, defCandidate{
				rank: rank,
				path: sf.rel,
				hit: Hit{
					Path:      sf.rel,
					Line:      def.Line,
					Kind:      def.Kind,
					Signature: def.Signature,
					Name:      def.Name,
				},
			})
			matchedNames[def.Name] = true
			if _, ok := nameKind[def.Name]; !ok {
				nameKind[def.Name] = def.Kind
			}
		}
		if opt.IncludeRefs {
			for name, lines := range ft.RefLines {
				if len(lines) == 0 {
					continue
				}
				if refLines[name] == nil {
					refLines[name] = map[string][]int{}
				}
				refLines[name][sf.rel] = append(refLines[name][sf.rel], lines...)
			}
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.path != b.path {
			return a.path < b.path
		}
		if a.hit.Line != b.hit.Line {
			return a.hit.Line < b.hit.Line
		}
		return a.hit.Name < b.hit.Name
	})

	res.Matches = len(cands)
	var refsByDef map[string][]Hit
	if opt.IncludeRefs && len(matchedNames) > 0 {
		refsByDef = map[string][]Hit{}
		for name := range matchedNames {
			byFile := refLines[name]
			if len(byFile) == 0 {
				continue
			}
			paths := make([]string, 0, len(byFile))
			for p := range byFile {
				paths = append(paths, p)
			}
			sort.Strings(paths)
			k := nameKind[name]
			for _, p := range paths {
				lines := append([]int(nil), byFile[p]...)
				sort.Ints(lines)
				for _, ln := range lines {
					refsByDef[name] = append(refsByDef[name], Hit{
						Path: p, Line: ln, Kind: k, Signature: "(ref)", Name: name, Ref: true,
					})
				}
				res.Matches += len(lines)
			}
		}
	}

	hits := make([]Hit, 0, limit)
	emittedRefs := map[string]bool{}
	for _, c := range cands {
		if len(hits) >= limit {
			break
		}
		hits = append(hits, c.hit)
		if opt.IncludeRefs && !emittedRefs[c.hit.Name] {
			emittedRefs[c.hit.Name] = true
			for _, rh := range refsByDef[c.hit.Name] {
				if len(hits) >= limit {
					break
				}
				hits = append(hits, rh)
			}
		}
	}
	res.Hits = hits
	res.Truncated = res.Matches > len(res.Hits)

	// Render text output.
	var b strings.Builder
	fmt.Fprintf(&b, "repo_search_symbol: root=%s scope=%s query=%s kind=%s matches=%d shown=%d truncated=%t\n",
		res.Root, res.Scope, res.Query, kind, res.Matches, len(res.Hits), res.Truncated)
	if len(cands) == 0 {
		fmt.Fprintf(&b, "无命中：已索引 %d 个文件、%d 个定义。可放宽 query、去掉 kind 过滤，或用 repo_map 先看骨架。\n",
			res.FilesIndexed, res.DefsIndexed)
	}
	for _, h := range res.Hits {
		if h.Ref {
			fmt.Fprintf(&b, "%s:%d  %s  (ref)\n", h.Path, h.Line, h.Kind)
			continue
		}
		sig := h.Signature
		if sig == "" {
			sig = h.Kind + " " + h.Name
		}
		fmt.Fprintf(&b, "%s:%d  %s  %s\n", h.Path, h.Line, h.Kind, sig)
	}
	res.Text = b.String()
	return res, nil
}
