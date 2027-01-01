package repomap

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxFiles caps collected files; a variable so tests can lower it.
var maxFiles = MaxFiles

// walkResult is the deterministic file set for one scope.
type walkResult struct {
	sources      []sourceFile
	others       []string
	skipped      int
	fileLimitHit bool
}

// collectFiles walks scopeAbs (inside root) and returns supported source
// files and "other code" files. It never follows symlinks and never opens
// sensitive files.
func collectFiles(root, scopeAbs string) (walkResult, error) {
	var res walkResult
	gi := loadGitignore(root)
	err := filepath.WalkDir(scopeAbs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Unreadable entries are skipped, not fatal.
			return nil
		}
		if path == scopeAbs {
			return nil
		}
		relFS, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return nil
		}
		rel := filepath.ToSlash(relFS)
		name := d.Name()
		if d.IsDir() {
			if builtinIgnoredDirs[name] || gi.match(rel, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		if isSensitiveName(name) {
			return nil
		}
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".min.js") || strings.HasSuffix(lower, ".min.css") {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(name))
		lang := langForExt(ext)
		isOther := false
		if lang == "" {
			if !otherCodeExt[ext] {
				return nil
			}
			isOther = true
		}
		if gi.match(rel, false) {
			return nil
		}
		if len(res.sources)+len(res.others) >= maxFiles {
			res.fileLimitHit = true
			return filepath.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil {
			res.skipped++
			return nil
		}
		if info.Size() > MaxFileBytes {
			res.skipped++
			return nil
		}
		if isOther {
			res.others = append(res.others, rel)
			return nil
		}
		if sniffBinary(path) {
			res.skipped++
			return nil
		}
		res.sources = append(res.sources, sourceFile{rel: rel, abs: path, lang: lang})
		return nil
	})
	if err != nil {
		return res, err
	}
	return res, nil
}

// sniffBinary reads up to the first 512 bytes and reports whether the content
// looks binary: a NUL byte or more than 30% invalid UTF-8.
func sniffBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 512)
	n, _ := io.ReadFull(f, buf)
	if n == 0 {
		return false
	}
	buf = buf[:n]
	if bytes.IndexByte(buf, 0) >= 0 {
		return true
	}
	invalid := 0
	for i := 0; i < len(buf); {
		r, size := utf8.DecodeRune(buf[i:])
		if r == utf8.RuneError && size == 1 {
			invalid++
			i++
			continue
		}
		i += size
	}
	return float64(invalid) > 0.30*float64(len(buf))
}
