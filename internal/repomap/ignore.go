package repomap

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// builtinIgnoredDirs are directory names skipped at any depth. "bin" is
// intentionally absent (silphium itself has bin/).
var builtinIgnoredDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, "node_modules": true,
	"vendor": true, "dist": true, "build": true, "target": true,
	".venv": true, "venv": true, "env": true, "__pycache__": true,
	".tox": true, ".mypy_cache": true, ".pytest_cache": true,
	".ruff_cache": true, ".next": true, ".nuxt": true, ".cache": true,
	"coverage": true, ".idea": true, ".gradle": true, ".terraform": true,
	"bower_components": true,
}

// sensitivePatterns are basename globs that are never opened.
var sensitivePatterns = []string{
	".env", ".env.*", "*.pem", "*.key", "*.p12", "*.pfx", "*.jks",
	"*.keystore", "id_rsa*", "id_ed25519*", "id_ecdsa*", "id_dsa*",
	".npmrc", ".pypirc", ".netrc", "credentials", "credentials.*",
	"secrets.*", "*.secret",
}

// isSensitiveName reports whether a file basename is on the never-open list.
func isSensitiveName(name string) bool {
	n := strings.ToLower(name)
	for _, pat := range sensitivePatterns {
		if ok, _ := filepath.Match(pat, n); ok {
			return true
		}
	}
	return false
}

// gitignoreRule is one compiled .gitignore line.
type gitignoreRule struct {
	re      *regexp.Regexp
	dirOnly bool
}

// gitignoreMatcher evaluates the supported subset of the root .gitignore.
type gitignoreMatcher struct {
	rules []gitignoreRule
}

// loadGitignore reads root/.gitignore (if present) and compiles the supported
// subset: trailing "/" = directory only, leading "/" or an interior "/" =
// anchored to root, leading "**/" = any depth, "*" and "?" inside a segment.
// Negation ("!") lines are ignored.
func loadGitignore(root string) *gitignoreMatcher {
	m := &gitignoreMatcher{}
	f, err := os.Open(filepath.Join(root, ".gitignore"))
	if err != nil {
		return m
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		if rule, ok := compileGitignoreLine(sc.Text()); ok {
			m.rules = append(m.rules, rule)
		}
	}
	return m
}

func compileGitignoreLine(line string) (gitignoreRule, bool) {
	line = strings.TrimRight(line, "\r")
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
		return gitignoreRule{}, false
	}
	dirOnly := strings.HasSuffix(trimmed, "/")
	if dirOnly {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "" {
		return gitignoreRule{}, false
	}
	anchored := false
	if strings.HasPrefix(trimmed, "/") {
		anchored = true
		trimmed = strings.TrimPrefix(trimmed, "/")
	} else if strings.Contains(trimmed, "/") {
		anchored = true
	}
	if trimmed == "" {
		return gitignoreRule{}, false
	}
	expr := globToRegexp(trimmed)
	if anchored {
		expr = "^" + expr + "$"
	} else {
		expr = "(^|/)" + expr + "$"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return gitignoreRule{}, false
	}
	return gitignoreRule{re: re, dirOnly: dirOnly}, true
}

// globToRegexp converts a gitignore glob to a regexp fragment.
func globToRegexp(pat string) string {
	var b strings.Builder
	for i := 0; i < len(pat); {
		switch {
		case strings.HasPrefix(pat[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case strings.HasPrefix(pat[i:], "**"):
			b.WriteString(".*")
			i += 2
		case pat[i] == '*':
			b.WriteString("[^/]*")
			i++
		case pat[i] == '?':
			b.WriteString("[^/]")
			i++
		default:
			b.WriteString(regexp.QuoteMeta(string(pat[i])))
			i++
		}
	}
	return b.String()
}

// match reports whether rel (slash path relative to root) is ignored. isDir
// says whether rel is a directory.
func (m *gitignoreMatcher) match(rel string, isDir bool) bool {
	if m == nil {
		return false
	}
	for _, r := range m.rules {
		if r.dirOnly && !isDir {
			continue
		}
		if r.re.MatchString(rel) {
			return true
		}
	}
	return false
}
