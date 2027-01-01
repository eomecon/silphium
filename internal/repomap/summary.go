package repomap

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// LangCount is one language's share of a repository summary.
type LangCount struct {
	Lang    string `json:"lang"`
	Files   int    `json:"files"`
	Symbols int    `json:"symbols"`
}

// Summary is a count-only index of a repository root: no ranking, no rendering.
type Summary struct {
	Root      string      `json:"root"`
	Files     int         `json:"files"`     // collected supported source files
	Symbols   int         `json:"symbols"`   // definition tags across Files
	Languages []LangCount `json:"languages"` // by files desc, then lang asc
	Skipped   int         `json:"skipped"`   // unreadable / unparsable files
	Truncated bool        `json:"truncated"` // hit MaxFiles
	ElapsedMS int64       `json:"elapsed_ms"`
}

// Summarize indexes root and returns counts only. Same root rules, ignore rules,
// sensitive-file rules and timeout as Build.
func Summarize(ctx context.Context, root string) (Summary, error) {
	start := time.Now()
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	if err := checkContext(ctx); err != nil {
		return Summary{}, err
	}

	rootArg := strings.TrimSpace(root)
	if rootArg == "" {
		return Summary{}, fmt.Errorf("%w: 缺少仓库路径", ErrNoPath)
	}
	realRoot, _, err := resolveInRoot(rootArg, ".")
	if err != nil {
		return Summary{}, err
	}
	fi, err := os.Stat(realRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return Summary{}, fmt.Errorf("%w: %s", ErrNoPath, rootArg)
		}
		return Summary{}, fmt.Errorf("读取根路径失败: %w", err)
	}
	if !fi.IsDir() {
		return Summary{}, fmt.Errorf("%w: %s", ErrNotDir, rootArg)
	}

	walk, err := collectFiles(realRoot, realRoot)
	if err != nil {
		return Summary{}, err
	}
	if err := checkContext(ctx); err != nil {
		return Summary{}, err
	}

	byLang := map[string]*LangCount{}
	out := Summary{
		Root:      realRoot,
		Files:     len(walk.sources),
		Skipped:   walk.skipped,
		Truncated: walk.fileLimitHit,
	}
	for _, sf := range walk.sources {
		if err := checkContext(ctx); err != nil {
			return Summary{}, err
		}
		ft, terr := loadTags(sf)
		if terr != nil {
			out.Skipped++
			continue
		}
		lc := byLang[sf.lang]
		if lc == nil {
			lc = &LangCount{Lang: sf.lang}
			byLang[sf.lang] = lc
		}
		lc.Files++
		lc.Symbols += len(ft.Defs)
		out.Symbols += len(ft.Defs)
	}

	out.Languages = make([]LangCount, 0, len(byLang))
	for _, lc := range byLang {
		out.Languages = append(out.Languages, *lc)
	}
	sort.Slice(out.Languages, func(i, j int) bool {
		a, b := out.Languages[i], out.Languages[j]
		if a.Files != b.Files {
			return a.Files > b.Files
		}
		return a.Lang < b.Lang
	})
	out.ElapsedMS = time.Since(start).Milliseconds()
	return out, nil
}
