package gateway

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/eomecon/silphium/web"
)

const uiContentSecurityPolicy = "default-src 'self'; script-src 'self' 'sha256-JZmdCVXNR068dFGgwxMoSpvr+ewG0aWX7iQ2WZ2GH/U='; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

var uiDistFS = mustSubFS(web.Dist, "dist")

func mustSubFS(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// isPublicUIAsset reports whether path can be fetched without a gateway token
// so the unauthenticated device-login page can load the embedded SPA bundle.
func isPublicUIAsset(p string) bool {
	if p == "/ui/favicon.png" {
		return true
	}
	if !strings.HasPrefix(p, "/ui/assets/") {
		return false
	}
	name := strings.TrimPrefix(p, "/ui/assets/")
	return name != "" && !strings.ContainsAny(name, "/\\") && !strings.Contains(name, "..")
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	http.Redirect(w, r, "/ui/", http.StatusFound)
}

func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ui" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		http.Redirect(w, r, "/ui/", http.StatusMovedPermanently)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/ui/")
	if name == "" || name == "index.html" {
		s.serveUIIndex(w, r)
		return
	}
	if !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	if s.serveUIAsset(w, r, name) {
		return
	}
	if strings.HasPrefix(name, "assets/") || name == "favicon.png" || path.Ext(name) != "" {
		http.NotFound(w, r)
		return
	}
	s.serveUIIndex(w, r)
}

// serveUIAsset writes the embedded file at name and reports whether it found
// one. Missing files are left to the caller so SPA routes can fall back to
// index.html while missing assets still return 404.
func (s *Server) serveUIAsset(w http.ResponseWriter, r *http.Request, name string) bool {
	info, err := fs.Stat(uiDistFS, name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Printf("stat ui asset %q: %v\n", name, err)
		}
		return false
	}
	if info.IsDir() {
		return false
	}
	data, err := fs.ReadFile(uiDistFS, name)
	if err != nil {
		fmt.Printf("read ui asset %q: %v\n", name, err)
		return false
	}
	header := w.Header()
	header.Set("Content-Type", uiContentType(name, data))
	header.Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(name, "assets/") {
		header.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		header.Set("Cache-Control", "public, max-age=86400")
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	return true
}

func (s *Server) serveUIIndex(w http.ResponseWriter, r *http.Request) {
	data, err := fs.ReadFile(uiDistFS, "index.html")
	if err != nil {
		fmt.Printf("read ui index: %v\n", err)
		http.Error(w, "ui unavailable", http.StatusInternalServerError)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Content-Security-Policy", uiContentSecurityPolicy)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "DENY")
	header.Set("Referrer-Policy", "no-referrer")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(data))
}

func uiContentType(name string, data []byte) string {
	switch path.Ext(name) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json":
		return "application/json"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".ico":
		return "image/x-icon"
	case ".woff2":
		return "font/woff2"
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}
	return http.DetectContentType(data)
}
