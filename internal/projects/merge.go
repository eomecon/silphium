package projects

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// expandHome turns "~" or "~/..." into the user's home directory and Cleans
// everything else. A failed home lookup leaves the cleaned path unchanged.
func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return filepath.Clean(home)
			}
			return filepath.Clean(filepath.Join(home, p[2:]))
		}
	}
	return filepath.Clean(p)
}

// CanonicalPath resolves p the way Merge identifies projects: expand "~",
// clean, then follow symlinks when the path resolves. Unresolvable paths keep
// the cleaned absolute form; an empty path stays empty.
func CanonicalPath(p string) string {
	abs := expandHome(p)
	if abs == "" {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real)
	}
	return abs
}

// hasGit reports whether dir contains a .git entry (directory or worktree file).
func hasGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

// Merge deduplicates entries by canonical path and inspects each result on
// disk. Sources are kept in sourceOrder; the name comes from the highest
// priority source that supplied one (project > workspace), falling back to the
// directory base name. The result is sorted by lower-cased name, then path.
func Merge(entries []Entry) []Project {
	type group struct {
		path    string
		sources map[SourceKind]bool
		name    string
		namePri int // index in sourceOrder of the source that supplied name; -1 none
	}
	groups := map[string]*group{}
	order := []string{}
	for _, e := range entries {
		canon := CanonicalPath(e.Path)
		if canon == "" {
			continue
		}
		g := groups[canon]
		if g == nil {
			g = &group{path: canon, sources: map[SourceKind]bool{}, namePri: -1}
			groups[canon] = g
			order = append(order, canon)
		}
		g.sources[e.Source] = true
		if e.Source == SourceProject || e.Source == SourceWorkspace {
			name := strings.TrimSpace(e.Name)
			if name != "" {
				if pri := sourcePriority(e.Source); g.namePri < 0 || pri < g.namePri {
					g.name = name
					g.namePri = pri
				}
			}
		}
	}

	out := make([]Project, 0, len(groups))
	for _, canon := range order {
		g := groups[canon]
		p := Project{Path: canon}
		for _, src := range sourceOrder {
			if g.sources[src] {
				p.Sources = append(p.Sources, string(src))
			}
		}
		p.Name = g.name
		if p.Name == "" {
			p.Name = filepath.Base(canon)
		}
		p.Exists = isDir(canon)
		p.IsGit = p.Exists && hasGit(canon)
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].Path < out[j].Path
	})
	return out
}

func sourcePriority(src SourceKind) int {
	for i, s := range sourceOrder {
		if s == src {
			return i
		}
	}
	return len(sourceOrder)
}
