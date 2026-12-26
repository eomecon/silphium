package gateway

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func firstUIAssetPath(t *testing.T, indexHTML string) string {
	t.Helper()
	idx := strings.Index(indexHTML, "/ui/assets/")
	if idx < 0 {
		t.Fatalf("index missing /ui/assets/ reference:\n%s", indexHTML)
	}
	rest := indexHTML[idx:]
	end := strings.IndexAny(rest, `"'`)
	if end < 0 {
		t.Fatalf("unterminated asset path:\n%s", indexHTML)
	}
	return rest[:end]
}

func TestIndexInlineScriptsAllowedByCSP(t *testing.T) {
	data, err := fs.ReadFile(uiDistFS, "index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	rest := string(data)
	for {
		start := strings.Index(rest, "<script>")
		if start < 0 {
			break
		}
		rest = rest[start+len("<script>"):]
		end := strings.Index(rest, "</script>")
		if end < 0 {
			t.Fatal("unterminated inline script in index.html")
		}
		sum := sha256.Sum256([]byte(rest[:end]))
		hash := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if !strings.Contains(uiContentSecurityPolicy, hash) {
			t.Errorf("inline script hash %s missing from CSP: %s", hash, uiContentSecurityPolicy)
		}
		rest = rest[end+len("</script>"):]
	}
}

func TestUIPublicAssetsGuard(t *testing.T) {
	cfg := newTestConfig("http://127.0.0.1:1")
	cfg.Auth = "device"
	cfg.Token = ""
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	h := srv.guard(srv.routes())

	remote := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.RemoteAddr = "10.0.0.5:4321"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	// The device-login page and its bundle stay reachable without a token.
	page := remote("GET", "/auth/device")
	if page.Code != http.StatusOK {
		t.Fatalf("remote /auth/device status = %d, want 200", page.Code)
	}
	assetPath := firstUIAssetPath(t, page.Body.String())
	if w := remote("GET", assetPath); w.Code != http.StatusOK {
		t.Fatalf("remote asset %s status = %d, want 200", assetPath, w.Code)
	}
	if w := remote("GET", "/ui/favicon.png"); w.Code != http.StatusOK {
		t.Fatalf("remote favicon status = %d, want 200", w.Code)
	}

	// Dashboard routes and data APIs still require a token remotely.
	for _, p := range []string{"/ui/", "/ui", "/ui/settings/models", "/stats", "/api/providers", "/ui/assets/../index.html"} {
		if w := remote("GET", p); w.Code != http.StatusUnauthorized {
			t.Errorf("remote %s status = %d, want 401", p, w.Code)
		}
	}
}
