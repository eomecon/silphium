package service

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// SurrealInstallVersion is the SurrealDB release installed when none is found.
const SurrealInstallVersion = "v4.0.2"

// surrealBinName is the executable name on the current platform.
func surrealBinName() string {
	if runtime.GOOS == "windows" {
		return "surreal.exe"
	}
	return "surreal"
}

// surrealInstallDir is where an auto-installed surreal binary is placed.
func surrealInstallDir() string {
	if runtime.GOOS == "windows" {
		if base, err := os.UserCacheDir(); err == nil && base != "" {
			return filepath.Join(base, "silphium", "bin")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "bin")
	}
	return filepath.Join(home, ".local", "bin")
}

// EnsureSurrealBin returns the path to a usable surreal binary, downloading
// one into the per-user install directory when none is found on PATH or in the
// usual locations. Set SILPHIUM_NO_INSTALL=1 to forbid automatic downloads:
// then a missing binary is an error instead.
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
	url := surrealDownloadURL(version, asset)

	dir := surrealInstallDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	tmpDir, err := os.MkdirTemp("", "silphium-surreal-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	download := filepath.Join(tmpDir, "surreal.download")
	logf("surreal not found; downloading %s", url)
	if err := downloadFile(url, download); err != nil {
		return "", fmt.Errorf("download surreal: %w", err)
	}

	extracted := download
	if strings.HasSuffix(asset, ".tgz") || strings.HasSuffix(url, ".tgz") {
		extracted = filepath.Join(tmpDir, "surreal")
		if err := extractSurrealArchive(download, extracted); err != nil {
			return "", err
		}
	}

	dest := filepath.Join(dir, surrealBinName())
	if err := os.Rename(extracted, dest); err != nil {
		// Cross-device fallback (and Windows cannot overwrite a running file):
		// copy instead.
		if err2 := copyFile(extracted, dest); err2 != nil {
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
// SurrealDB publishes windows builds only for amd64.
func surrealAssetFor(goos, goarch string) (string, bool) {
	var osName string
	switch goos {
	case "darwin":
		osName = "darwin"
	case "linux":
		osName = "linux"
	case "windows":
		if goarch != "amd64" {
			return "", false
		}
		return "windows-amd64", true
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

// surrealDownloadURL builds the release asset URL. Unix builds ship as .tgz
// archives containing the "surreal" binary; Windows ships a bare .exe.
func surrealDownloadURL(version, asset string) string {
	const base = "https://github.com/surrealdb/surrealdb/releases/download"
	if strings.HasPrefix(asset, "windows-") {
		return fmt.Sprintf("%s/%s/surreal-%s.%s.exe", base, version, version, asset)
	}
	return fmt.Sprintf("%s/%s/surreal-%s.%s.tgz", base, version, version, asset)
}

// extractSurrealArchive pulls the "surreal" entry out of the downloaded
// release archive. It parses the archive in-process so Windows does not depend
// on an external tar.exe being present.
func extractSurrealArchive(archive, dest string) error {
	file, err := os.Open(archive)
	if err != nil {
		return fmt.Errorf("open surreal archive: %w", err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return fmt.Errorf("extract surreal: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("extract surreal: archive has no %s entry", "surreal")
		}
		if err != nil {
			return fmt.Errorf("extract surreal: %w", err)
		}
		base := strings.TrimSuffix(filepath.Base(header.Name), ".exe")
		if header.Typeflag != tar.TypeReg || base != "surreal" {
			continue
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		if err != nil {
			return fmt.Errorf("extract surreal: %w", err)
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return fmt.Errorf("extract surreal: %w", err)
		}
		if err := out.Close(); err != nil {
			return fmt.Errorf("extract surreal: %w", err)
		}
		return nil
	}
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
// tests/guards). On Windows the executable is surreal.exe.
func looksLikeSurreal(p string) bool {
	base := strings.TrimSuffix(filepath.Base(p), ".exe")
	return strings.HasSuffix(base, "surreal")
}
