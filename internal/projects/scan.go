package projects

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Scan limits; variables so tests can lower them.
var (
	maxScanEntries = 500
	scanBudget     = 2 * time.Second
)

// Scan walks each root looking for git worktrees. A directory with a .git
// entry is reported and not descended into. depth is the number of levels
// below a root that may be searched: 0 means the default 2, capped at 4.
// Hidden directories, node_modules, vendor and symlinks are skipped.
func Scan(roots []string, depth int) []Entry {
	if depth <= 0 {
		depth = 2
	}
	if depth > 4 {
		depth = 4
	}
	start := time.Now()
	out := []Entry{}
	seen := map[string]bool{}

	var walk func(dir string, level int)
	walk = func(dir string, level int) {
		if len(out) >= maxScanEntries || time.Since(start) > scanBudget {
			return
		}
		if hasGit(dir) {
			if !seen[dir] {
				seen[dir] = true
				out = append(out, Entry{Name: filepath.Base(dir), Path: dir, Source: SourceScan})
			}
			return
		}
		if level >= depth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if len(out) >= maxScanEntries || time.Since(start) > scanBudget {
				return
			}
			if !e.IsDir() || e.Type()&os.ModeSymlink != 0 {
				continue
			}
			name := e.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				continue
			}
			walk(filepath.Join(dir, name), level+1)
		}
	}

	for _, root := range roots {
		abs := expandHome(root)
		if abs == "" || !isDir(abs) {
			continue
		}
		walk(abs, 0)
	}
	return out
}
