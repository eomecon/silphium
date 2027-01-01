package repomap

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
)

// Build produces a budget-bounded, relevance-ranked symbol map of the
// directory opt.Path (a subdirectory of, or equal to, opt.Root).
func Build(ctx context.Context, opt Options) (Result, error) {
	start := time.Now()
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := checkContext(ctx); err != nil {
		return Result{}, err
	}

	budget, err := normalizeTokens(opt.Tokens)
	if err != nil {
		return Result{}, err
	}
	focus := normalizeFocus(opt.Focus)

	rootArg := strings.TrimSpace(opt.Root)
	pathArg := strings.TrimSpace(opt.Path)
	if rootArg == "" {
		rootArg = pathArg
	}
	if pathArg == "" {
		pathArg = rootArg
	}
	if rootArg == "" {
		return Result{}, fmt.Errorf("%w: 缺少仓库路径", ErrNoPath)
	}
	realRoot, _, err := resolveInRoot(rootArg, ".")
	if err != nil {
		return Result{}, err
	}
	realPath, scopeSlash, err := resolveInRoot(realRoot, pathArg)
	if err != nil {
		return Result{}, err
	}
	fi, err := os.Stat(realPath)
	if err != nil {
		if os.IsNotExist(err) {
			return Result{}, fmt.Errorf("%w: %s", ErrNoPath, pathArg)
		}
		return Result{}, fmt.Errorf("读取路径失败: %w", err)
	}
	if !fi.IsDir() {
		return Result{}, fmt.Errorf("%w: %s（path 必须是目录）", ErrNotDir, scopeSlash)
	}
	scope := scopeSlash
	if scope == "" {
		scope = "."
	}

	walk, err := collectFiles(realRoot, realPath)
	if err != nil {
		return Result{}, err
	}
	if err := checkContext(ctx); err != nil {
		return Result{}, err
	}

	tags := make([]fileTags, len(walk.sources))
	skipped := walk.skipped
	for i, sf := range walk.sources {
		if err := checkContext(ctx); err != nil {
			return Result{}, err
		}
		ft, terr := loadTags(sf)
		if terr != nil {
			skipped++
			tags[i] = fileTags{Rel: sf.rel}
			continue
		}
		tags[i] = ft
	}

	totalDefs := 0
	g := buildGraph(walk.sources, tags, walk.others, focus, &totalDefs)
	items := mapItems(g)

	info := headerInfo{
		root:         realRoot,
		scope:        scope,
		filesIndexed: len(walk.sources),
		symbolsTotal: totalDefs,
		budget:       budget,
		skipped:      skipped,
		elapsedMS:    time.Since(start).Milliseconds(),
		fileLimit:    walk.fileLimitHit,
		edgeLimit:    g.edgeLimitHit,
	}
	text, infoOut, filesShown, symbolsShown, files := renderMap(g, items, info)
	res := Result{
		Root:         realRoot,
		Scope:        scope,
		Map:          text,
		Budget:       budget,
		Tokens:       EstimateTokens(text),
		Truncated:    infoOut.truncated,
		FilesIndexed: len(walk.sources),
		FilesShown:   filesShown,
		SymbolsShown: symbolsShown,
		Skipped:      skipped,
		ElapsedMS:    time.Since(start).Milliseconds(),
		Files:        files,
	}
	if infoOut.tokens != res.Tokens {
		res.Tokens = EstimateTokens(text)
	}
	return res, nil
}
