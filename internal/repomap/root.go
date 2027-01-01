package repomap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// langByExt maps supported source extensions to their internal language name.
var langByExt = map[string]string{
	".go":  "go",
	".ts":  "typescript",
	".mts": "typescript",
	".cts": "typescript",
	".tsx": "tsx",
	".js":  "javascript",
	".mjs": "javascript",
	".cjs": "javascript",
	".jsx": "javascript",
	".py":  "python",
	".pyi": "python",
}

// otherCodeExt is the set of code files without a symbol extractor in v1.
// They are listed at the end of a map as "other code files".
var otherCodeExt = map[string]bool{
	".rs": true, ".java": true, ".kt": true, ".kts": true, ".scala": true,
	".rb": true, ".php": true, ".cs": true, ".swift": true, ".c": true,
	".h": true, ".cc": true, ".cpp": true, ".cxx": true, ".hpp": true,
	".m": true, ".mm": true, ".sh": true, ".bash": true, ".zsh": true,
	".ps1": true, ".bat": true, ".sql": true, ".lua": true, ".pl": true,
	".r": true, ".dart": true, ".vue": true, ".svelte": true, ".ex": true,
	".exs": true, ".erl": true, ".hs": true, ".ml": true, ".zig": true,
	".nim": true, ".proto": true, ".graphql": true, ".tf": true,
	".groovy": true, ".clj": true, ".elm": true, ".fs": true,
}

// prettyLangNames gives readable names for unsupported extensions in
// repo_outline headers.
var prettyLangNames = map[string]string{
	"rs": "rust", "java": "java", "kt": "kotlin", "kts": "kotlin",
	"scala": "scala", "rb": "ruby", "php": "php", "cs": "csharp",
	"swift": "swift", "c": "c", "h": "c", "cc": "cpp", "cpp": "cpp",
	"cxx": "cpp", "hpp": "cpp", "m": "objc", "mm": "objc",
	"sh": "shell", "bash": "shell", "zsh": "shell", "ps1": "powershell",
	"bat": "batch", "sql": "sql", "lua": "lua", "pl": "perl", "r": "r",
	"dart": "dart", "vue": "vue", "svelte": "svelte", "ex": "elixir",
	"exs": "elixir", "erl": "erlang", "hs": "haskell", "ml": "ocaml",
	"zig": "zig", "nim": "nim", "proto": "protobuf", "graphql": "graphql",
	"tf": "hcl", "groovy": "groovy", "clj": "clojure", "elm": "elm",
	"fs": "fsharp",
}

// langForExt returns the supported language for an extension (lowercase,
// with leading dot) or "".
func langForExt(ext string) string {
	return langByExt[strings.ToLower(ext)]
}

// displayLangForExt returns a readable language name for any extension.
func displayLangForExt(ext string) string {
	e := strings.TrimPrefix(strings.ToLower(ext), ".")
	if name, ok := prettyLangNames[e]; ok {
		return name
	}
	return e
}

// withTimeout derives a context bounded by DefaultTimeout unless ctx already
// carries a shorter deadline.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < DefaultTimeout {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, DefaultTimeout)
}

// resolveInRoot resolves rel (relative to root, or absolute) to a real path
// inside root. It follows symlinks to check containment and rejects anything
// that escapes root.
func resolveInRoot(root, rel string) (real string, relSlash string, err error) {
	base, err := filepath.EvalSymlinks(root)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: %s", ErrNoPath, root)
		}
		return "", "", fmt.Errorf("解析根路径失败: %w", err)
	}
	fi, err := os.Stat(base)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: %s", ErrNoPath, root)
		}
		return "", "", fmt.Errorf("读取根路径失败: %w", err)
	}
	if !fi.IsDir() {
		return "", "", fmt.Errorf("%w: %s", ErrNotDir, root)
	}
	var abs string
	if filepath.IsAbs(rel) {
		abs = filepath.Clean(rel)
	} else {
		abs = filepath.Clean(filepath.Join(base, rel))
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", fmt.Errorf("%w: %s", ErrNoPath, rel)
		}
		return "", "", fmt.Errorf("解析路径失败: %w", err)
	}
	relOut, err := filepath.Rel(base, resolved)
	if err != nil {
		return "", "", fmt.Errorf("%w: %s", ErrOutsideRoot, rel)
	}
	if relOut == ".." || strings.HasPrefix(relOut, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("%w: %s", ErrOutsideRoot, rel)
	}
	return resolved, filepath.ToSlash(relOut), nil
}

// ResolveRoot resolves the repository root and target for a request.
//
// serverRoot is the fixed root from --root (may be empty), argPath is the
// explicit path argument (may be empty). It returns the absolute root, the
// slash scope relative to root ("." for the root itself), the resolved
// absolute target path, and any error. Missing targets wrap ErrNoPath;
// targets outside root wrap ErrOutsideRoot.
func ResolveRoot(serverRoot, argPath string) (root, scope, target string, err error) {
	base := strings.TrimSpace(serverRoot)
	if base == "" {
		wd, werr := os.Getwd()
		if werr != nil {
			return "", "", "", fmt.Errorf("无法获取当前目录: %w", werr)
		}
		base = wd
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", "", "", fmt.Errorf("解析根路径失败: %w", err)
	}
	realBase, err := filepath.EvalSymlinks(absBase)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "", fmt.Errorf("%w: %s", ErrNoPath, base)
		}
		return "", "", "", fmt.Errorf("解析根路径失败: %w", err)
	}
	fi, err := os.Stat(realBase)
	if err != nil {
		return "", "", "", fmt.Errorf("读取根路径失败: %w", err)
	}
	if !fi.IsDir() {
		return "", "", "", fmt.Errorf("%w: %s", ErrNotDir, base)
	}
	target = realBase
	if p := strings.TrimSpace(argPath); p != "" {
		var abs string
		if filepath.IsAbs(p) {
			abs = filepath.Clean(p)
		} else {
			abs = filepath.Clean(filepath.Join(realBase, p))
		}
		resolved, rerr := filepath.EvalSymlinks(abs)
		if rerr != nil {
			if os.IsNotExist(rerr) {
				return "", "", "", fmt.Errorf("%w: %s（根是 %s）", ErrNoPath, p, realBase)
			}
			return "", "", "", fmt.Errorf("解析路径失败: %w", rerr)
		}
		target = resolved
	}
	rel, err := filepath.Rel(realBase, target)
	if err != nil {
		return "", "", "", fmt.Errorf("%w: %s", ErrOutsideRoot, argPath)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", "", fmt.Errorf("%w（root=%s）", ErrOutsideRoot, realBase)
	}
	scope = filepath.ToSlash(rel)
	if scope == "" {
		scope = "."
	}
	return realBase, scope, target, nil
}

// normalizeTokens validates and defaults a token budget.
func normalizeTokens(tokens int) (int, error) {
	if tokens == 0 {
		return DefaultTokens, nil
	}
	if tokens < MinTokens || tokens > MaxTokens {
		return 0, fmt.Errorf("%w: tokens=%d（范围 %d–%d）", ErrBadTokens, tokens, MinTokens, MaxTokens)
	}
	return tokens, nil
}

// normalizeFocus trims and truncates focus to MaxFocusRunes.
func normalizeFocus(focus string) string {
	focus = strings.TrimSpace(focus)
	r := []rune(focus)
	if len(r) > MaxFocusRunes {
		focus = string(r[:MaxFocusRunes])
	}
	return focus
}

// checkContext converts context cancellation to ErrTimeout when the deadline
// passed.
func checkContext(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("%w（%s）；请用 path 缩小到子目录，或调大范围前先 repo_search_symbol", ErrTimeout, DefaultTimeout)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}
