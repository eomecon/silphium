package repomap

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCacheRoundTripAndNoSentinel(t *testing.T) {
	home := isolateCache(t, false)
	root := t.TempDir()
	p := writeFile(t, root, "a.go", "package a\nfunc Alpha() string {\n\treturn \"SENTINEL_BODY_STRING\"\n}\n")
	ft, err := loadTags(sourceFile{rel: "a.go", abs: p, lang: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Defs) != 1 || ft.Defs[0].Name != "Alpha" {
		t.Fatalf("tags = %+v", ft)
	}
	// Cache file must exist under HOME/.silphium/cache/repomap/v1 and must
	// not contain the function body sentinel.
	cacheFile := cacheFilePath(p)
	if !strings.HasPrefix(cacheFile, home) {
		t.Errorf("cache path %q not under HOME %q", cacheFile, home)
	}
	data, err := os.ReadFile(cacheFile)
	if err != nil {
		t.Fatalf("cache file missing: %v", err)
	}
	if strings.Contains(string(data), "SENTINEL") {
		t.Errorf("cache file contains function body sentinel")
	}
	info, _ := os.Stat(cacheFile)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("cache file mode = %o, want 600", info.Mode().Perm())
	}
	dirInfo, _ := os.Stat(filepath.Dir(cacheFile))
	if dirInfo.Mode().Perm()&0o077 != 0 {
		t.Errorf("cache dir mode = %o, want no group/other access", dirInfo.Mode().Perm())
	}
	var ce cacheEntry
	if err := json.Unmarshal(data, &ce); err != nil || ce.V != CacheVersion {
		t.Errorf("cache entry invalid: %v v=%d", err, ce.V)
	}
}

func TestCacheInvalidationAndFailOpen(t *testing.T) {
	isolateCache(t, false)
	root := t.TempDir()
	p := writeFile(t, root, "a.go", "package a\nfunc Alpha() {}\n")
	sf := sourceFile{rel: "a.go", abs: p, lang: "go"}
	if _, err := loadTags(sf); err != nil {
		t.Fatal(err)
	}
	// Clear the in-process cache to force the disk path.
	tagsCacheMu.Lock()
	tagsCache = map[fileKey]fileTags{}
	tagsCacheMu.Unlock()
	// Change size and mtime → cache must miss and re-extract the new symbol.
	if err := os.WriteFile(p, []byte("package a\nfunc Alpha() {}\nfunc Beta() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	ft, err := loadTags(sf)
	if err != nil {
		t.Fatal(err)
	}
	if len(ft.Defs) != 2 {
		t.Fatalf("cache not invalidated: %+v", ft.Defs)
	}
	// Corrupt the cache JSON → ignored, recomputed.
	if err := os.WriteFile(cacheFilePath(p), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	tagsCacheMu.Lock()
	tagsCache = map[fileKey]fileTags{}
	tagsCacheMu.Unlock()
	ft, err = loadTags(sf)
	if err != nil || len(ft.Defs) != 2 {
		t.Fatalf("corrupt cache not fail-open: %v %+v", err, ft)
	}
}

func TestCacheOffWritesNothing(t *testing.T) {
	home := isolateCache(t, true)
	root := t.TempDir()
	p := writeFile(t, root, "a.go", "package a\nfunc Alpha() {}\n")
	if _, err := loadTags(sourceFile{rel: "a.go", abs: p, lang: "go"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".silphium")); !os.IsNotExist(err) {
		t.Errorf("SILPHIUM_REPOMAP_CACHE=off should not write cache, stat err=%v", err)
	}
}

func TestBuildUsesCache(t *testing.T) {
	isolateCache(t, false)
	root := t.TempDir()
	writeFile(t, root, "a.go", "package a\nfunc Alpha() {}\n")
	if _, err := Build(context.Background(), Options{Root: root, Path: root}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(cacheDir()))
	if err != nil || len(entries) == 0 {
		t.Errorf("expected cache shard dir after Build: %v %v", entries, err)
	}
}
