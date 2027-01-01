package repomap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/eomecon/silphium/internal/service"
)

// fileKey identifies a file version for the in-process tag cache.
type fileKey struct {
	abs     string
	size    int64
	mtimeNS int64
}

var (
	tagsCacheMu sync.RWMutex
	tagsCache   = map[fileKey]fileTags{}
)

const tagsCacheCap = 50000

// cacheEnabled reports whether the on-disk tag cache is active.
func cacheEnabled() bool {
	return os.Getenv("SILPHIUM_REPOMAP_CACHE") != "off"
}

// cacheDir returns the on-disk cache directory.
func cacheDir() string {
	return filepath.Join(service.HomeDir(), ".silphium", "cache", "repomap", fmt.Sprintf("v%d", CacheVersion))
}

// cacheFilePath returns the cache file path for an absolute source path.
func cacheFilePath(abs string) string {
	sum := sha256.Sum256([]byte(abs))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(cacheDir(), h[:2], h+".json")
}

// cacheEntry is the on-disk JSON document. It stores only relative paths,
// names, kinds, line numbers, signatures and reference counts/lines — never
// source text or function bodies.
type cacheEntry struct {
	V       int      `json:"v"`
	Size    int64    `json:"size"`
	MtimeNS int64    `json:"mtime_ns"`
	Tags    fileTags `json:"tags"`
}

// cachedTags looks up tags in the in-process cache, then the disk cache.
func cachedTags(abs, rel, lang string, size, mtimeNS int64) (fileTags, bool) {
	key := fileKey{abs: abs, size: size, mtimeNS: mtimeNS}
	tagsCacheMu.RLock()
	ft, ok := tagsCache[key]
	tagsCacheMu.RUnlock()
	if ok {
		return ft, true
	}
	if !cacheEnabled() {
		return fileTags{}, false
	}
	data, err := os.ReadFile(cacheFilePath(abs))
	if err != nil {
		return fileTags{}, false
	}
	var ce cacheEntry
	if err := json.Unmarshal(data, &ce); err != nil {
		return fileTags{}, false
	}
	if ce.V != CacheVersion || ce.Size != size || ce.MtimeNS != mtimeNS {
		return fileTags{}, false
	}
	ft = ce.Tags
	ft.Rel = rel
	rememberTags(key, ft)
	return ft, true
}

// rememberTags stores tags in the in-process cache, clearing it when full.
func rememberTags(key fileKey, ft fileTags) {
	tagsCacheMu.Lock()
	defer tagsCacheMu.Unlock()
	if len(tagsCache) >= tagsCacheCap {
		tagsCache = map[fileKey]fileTags{}
	}
	tagsCache[key] = ft
}

// writeCache persists tags atomically. Failures are ignored (fail-open).
func writeCache(abs string, size, mtimeNS int64, ft fileTags) {
	if !cacheEnabled() {
		return
	}
	path := cacheFilePath(abs)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(cacheEntry{V: CacheVersion, Size: size, MtimeNS: mtimeNS, Tags: ft})
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

// loadTags returns the tags for one source file, using the memory cache, the
// disk cache, or extracting them freshly (then caching them).
func loadTags(sf sourceFile) (fileTags, error) {
	info, err := os.Stat(sf.abs)
	if err != nil {
		return fileTags{}, err
	}
	size, mtimeNS := info.Size(), info.ModTime().UnixNano()
	if ft, ok := cachedTags(sf.abs, sf.rel, sf.lang, size, mtimeNS); ok {
		ft.Rel = sf.rel
		return ft, nil
	}
	tg := taggerFor(sf.lang)
	if tg == nil {
		return fileTags{}, fmt.Errorf("不支持的语言: %s", sf.lang)
	}
	src, err := os.ReadFile(sf.abs)
	if err != nil {
		return fileTags{}, err
	}
	ft, err := recoverTags(func() (fileTags, error) { return tg.tags(sf.rel, src) })
	if err != nil {
		return fileTags{}, err
	}
	if ft.Refs == nil {
		ft.Refs = map[string]int{}
	}
	if ft.RefLines == nil {
		ft.RefLines = map[string][]int{}
	}
	ft.Rel = sf.rel
	rememberTags(fileKey{abs: sf.abs, size: size, mtimeNS: mtimeNS}, ft)
	writeCache(sf.abs, size, mtimeNS, ft)
	return ft, nil
}
