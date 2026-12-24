package service

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// SurrealInstallVersion is the SurrealDB release installed when none is found.
const SurrealInstallVersion = "v4.0.2"

// surrealInstallDir is where an auto-installed surreal binary is placed.
func surrealInstallDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "bin")
	}
	return filepath.Join(home, ".local", "bin")
}

// EnsureSurrealBin returns the path to a usable surreal binary, downloading
// one into ~/.local/bin when none is found on PATH or in the usual locations.
// Set SILPHIUM_NO_INSTALL=1 to forbid automatic downloads: then a missing
// binary is an error instead.
func EnsureSurrealBin(logf func(format string, args ...any)) (string, error) {
	if bin, err := findSurrealBin(); err == nil {
		return bin, nil
	}

	if logf == nil {
		logf = func(string, ...any) {}
	}

	if os.Getenv("SILPHIUM_NO_INSTALL") != "" {
		return "", fmt.Errorf("surreal binary not found (auto-install disabled by SILPHIUM_NO_INSTALL)")
	}

	asset, ok := surrealAssetFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return "", fmt.Errorf("no prebuilt surreal for %s/%s; install it manually", runtime.GOOS, runtime.GOARCH)
	}

	version := os.Getenv("SURREAL_VERSION")
	if version == "" {
		version = SurrealInstallVersion
	}
	url := fmt.Sprintf("https://github.com/surrealdb/surrealdb/releases/download/%s/surreal-%s.%s.tgz", version, version, asset)

	dir := surrealInstallDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	tmpDir, err := os.MkdirTemp("", "silphium-surreal-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	tgz := filepath.Join(tmpDir, "surreal.tgz")
	logf("surreal not found; downloading %s", url)
	if err := downloadFile(url, tgz); err != nil {
		return "", fmt.Errorf("download surreal: %w", err)
	}

	if err := exec.Command("tar", "xzf", tgz, "-C", tmpDir, "surreal").Run(); err != nil {
		return "", fmt.Errorf("extract surreal: %w", err)
	}
	dest := filepath.Join(dir, "surreal")
	if err := os.Rename(filepath.Join(tmpDir, "surreal"), dest); err != nil {
		// Cross-device fallback: copy
		if err2 := copyFile(filepath.Join(tmpDir, "surreal"), dest); err2 != nil {
			return "", fmt.Errorf("install surreal: %w", err2)
		}
	}
	if err := os.Chmod(dest, 0755); err != nil {
		return "", err
	}
	logf("installed surreal %s to %s", version, dest)
	return dest, nil
}

// surrealAssetFor maps GOOS/GOARCH to the surreal release asset name suffix.
func surrealAssetFor(goos, goarch string) (string, bool) {
	var osName string
	switch goos {
	case "darwin":
		osName = "darwin"
	case "linux":
		osName = "linux"
	default:
		return "", false
	}
	var archName string
	switch goarch {
	case "amd64":
		archName = "amd64"
	case "arm64":
		archName = "arm64"
	default:
		return "", false
	}
	return osName + "-" + archName, true
}

func downloadFile(url, dest string) error {
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, resp.Body)
	return err
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0755)
}

// looksLikeSurreal ensures a path is an executable named surreal (used in
// tests/guards).
func looksLikeSurreal(p string) bool {
	return strings.HasSuffix(filepath.Base(p), "surreal")
}
