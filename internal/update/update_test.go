package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testVersion  = "9.9.9"
	testPlatform = "linux_amd64"
	testAsset    = "silphium_9.9.9_linux_amd64.tar.gz"
)

// release is a fake release root: one redirect for "latest", one checksums.txt
// and one tarball. served counts what was fetched so a test can prove a path was
// never taken.
type release struct {
	server *httptest.Server
	served map[string]int
	checks string
	asset  []byte
	latest int
	broken map[string]int
}

func newRelease(t *testing.T, asset []byte, checks string) *release {
	t.Helper()
	r := &release{served: map[string]int{}, broken: map[string]int{}, asset: asset, checks: checks}
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, req *http.Request) {
		if r.latest != 0 {
			w.WriteHeader(r.latest)
			return
		}
		http.Redirect(w, req, "/releases/tag/v"+testVersion, http.StatusFound)
	})
	mux.HandleFunc("/releases/download/v"+testVersion+"/checksums.txt", func(w http.ResponseWriter, _ *http.Request) {
		r.served["checksums"]++
		if code := r.broken["checksums"]; code != 0 {
			w.WriteHeader(code)
			return
		}
		_, _ = fmt.Fprint(w, r.checks)
	})
	mux.HandleFunc("/releases/download/v"+testVersion+"/"+testAsset, func(w http.ResponseWriter, _ *http.Request) {
		r.served["asset"]++
		if code := r.broken["asset"]; code != 0 {
			w.WriteHeader(code)
			return
		}
		_, _ = w.Write(r.asset)
	})
	r.server = httptest.NewServer(mux)
	t.Cleanup(r.server.Close)
	return r
}

func (r *release) options(version string) Options {
	return Options{BaseURL: r.server.URL, Platform: testPlatform, Version: version}
}

// versionScript is the staged binary almost every test installs: a shell script
// that answers `version` the way silphium does, so the pre-install probe sees
// the expected release.
func versionScript(version string) string {
	return "#!/bin/sh\necho " + version + "\n"
}

// testBinary is the released build in the common case.
var testBinary = versionScript(testVersion)

// tarball builds a release archive holding one binary with the given content.
func tarball(t *testing.T, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte(content)
	if err := tw.WriteHeader(&tar.Header{
		Name: "silphium_" + testVersion + "_" + testPlatform + "/" + binaryName,
		Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatalf("write tar body: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip writer: %v", err)
	}
	return buf.Bytes()
}

// oversizedTarball declares a binary just over the entry limit without writing
// its body: the extractor must reject it from the header alone, so the test
// stays cheap.
func oversizedTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{
		Name: "silphium_" + testVersion + "_" + testPlatform + "/" + binaryName,
		Mode: 0o755, Size: maxBinaryBytes + 1, Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatalf("write tar header: %v", err)
	}
	// Close reports the missing body, but the header is already in the stream,
	// which is what the limit check reads.
	_ = tw.Close()
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

// checksums renders a checksums.txt naming asset with the hash of body.
func checksums(t *testing.T, asset string, body []byte) string {
	t.Helper()
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]) + "  " + asset + "\n"
}

// fakeBinary writes a stand-in for the installed silphium and returns its path.
func fakeBinary(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "silphium")
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	return path
}

// TestRunReplacesBinary is the happy path: checksum verified, staged binary
// probed, old file backed up, new file in place, no staging leftovers.
func TestRunReplacesBinary(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	res, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.UpToDate || res.Checked || res.Downgrade {
		t.Errorf("flags = up_to_date %v checked %v downgrade %v, want all false",
			res.UpToDate, res.Checked, res.Downgrade)
	}
	if res.Target != testVersion || res.Asset != testAsset || res.Installed != path {
		t.Errorf("result = %+v", res)
	}
	if res.Path != "" {
		t.Errorf("path = %q, want empty when the binary is not a symlink", res.Path)
	}
	if res.VersionSkipped != "" {
		t.Errorf("version_skipped = %q, want empty for two releases", res.VersionSkipped)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read installed binary: %v", err)
	}
	if string(got) != testBinary {
		t.Errorf("installed = %q, want %q", got, testBinary)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat installed: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("installed mode = %v, want -rwxr-xr-x", info.Mode().Perm())
	}
	if res.Backup != path+".bak-1.0.0" {
		t.Errorf("backup = %q, want %q", res.Backup, path+".bak-1.0.0")
	}
	old, err := os.ReadFile(res.Backup)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(old) != "old-binary" {
		t.Errorf("backup = %q, want the previous binary", old)
	}
	if leftovers := stagingLeftovers(t, filepath.Dir(path)); len(leftovers) > 0 {
		t.Errorf("staging files left behind: %v", leftovers)
	}
}

func TestRunNoBackupDropsTheCopy(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	opts := r.options("")
	opts.NoBackup = true
	res, err := Run(context.Background(), opts, "1.0.0", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Backup != "" {
		t.Errorf("backup = %q, want none", res.Backup)
	}
	if _, err := os.Stat(path + ".bak-1.0.0"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("backup file exists despite NoBackup: %v", err)
	}
}

// TestRunRejectsChecksumMismatch is the rule that a bad artifact writes
// nothing at all: not the binary, not a backup, not a staging file.
func TestRunRejectsChecksumMismatch(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, []byte("something else")))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
	assertUntouched(t, path, "old-binary")
	if _, statErr := os.Stat(path + ".bak-1.0.0"); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a refused artifact still produced a backup: %v", statErr)
	}
}

func TestRunRejectsMissingChecksumLine(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, "0000000000000000000000000000000000000000000000000000000000000000  silphium_other_platform.tar.gz\n")
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("err = %v, want ErrChecksum", err)
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunUpToDateWritesNothing(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	res, err := Run(context.Background(), r.options(""), testVersion, path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.UpToDate {
		t.Errorf("up_to_date = false, want true")
	}
	if r.served["asset"] != 0 || r.served["checksums"] != 0 {
		t.Errorf("downloaded anyway: %v", r.served)
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunTreatsNewerCurrentAsUpToDate(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	res, err := Run(context.Background(), r.options(""), "10.0.0", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.UpToDate || res.Downgrade {
		t.Errorf("flags = up_to_date %v downgrade %v, want up_to_date without a downgrade", res.UpToDate, res.Downgrade)
	}
	if r.served["asset"] != 0 || r.served["checksums"] != 0 {
		t.Errorf("downloaded an older release: %v", r.served)
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunCheckWritesNothing(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")
	// Prove --check never downloads: the asset would 500 if it were fetched.
	r.broken["asset"] = http.StatusInternalServerError

	opts := r.options("")
	opts.Check = true
	res, err := Run(context.Background(), opts, "1.0.0", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.Checked || res.Installed != "" || res.Backup != "" {
		t.Errorf("result = %+v, want a report only", res)
	}
	if res.Target != testVersion || res.Latest != testVersion {
		t.Errorf("target = %q latest = %q, want %q", res.Target, res.Latest, testVersion)
	}
	if r.served["asset"] != 0 || r.served["checksums"] != 0 {
		t.Errorf("--check fetched the release anyway: %v", r.served)
	}
	assertUntouched(t, path, "old-binary")
}

// TestRunCheckOnDevBuildSkipsComparison: a development build downloads nothing
// but still reports what the latest release is and the reason it did not compare.
func TestRunCheckOnDevBuildSkipsComparison(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	opts := r.options("")
	opts.Check = true
	res, err := Run(context.Background(), opts, "dev", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.Checked || res.UpToDate {
		t.Errorf("flags = checked %v up_to_date %v, want checked without a comparison", res.Checked, res.UpToDate)
	}
	if res.VersionSkipped != "开发构建，跳过版本比较" {
		t.Errorf("version_skipped = %q", res.VersionSkipped)
	}
	if res.Latest != testVersion || res.Target != testVersion {
		t.Errorf("latest = %q target = %q", res.Latest, res.Target)
	}
	if r.served["asset"] != 0 || r.served["checksums"] != 0 {
		t.Errorf("--check on dev downloaded the release: %v", r.served)
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunRefusesDowngrade(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(testVersion), "10.0.0", path)
	if !errors.Is(err, ErrDowngrade) {
		t.Fatalf("err = %v, want ErrDowngrade", err)
	}
	want := "从 10.0.0 降到 9.9.9 需要 --allow-downgrade"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("message = %q, want it to carry %q", err, want)
	}
	if r.served["asset"] != 0 || r.served["checksums"] != 0 {
		t.Errorf("a refused downgrade still downloaded: %v", r.served)
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunAllowsDowngradeWhenAsked(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	opts := r.options(testVersion)
	opts.AllowDowngrade = true
	res, err := Run(context.Background(), opts, "10.0.0", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !res.Downgrade || res.UpToDate {
		t.Errorf("flags = downgrade %v up_to_date %v, want a downgrade", res.Downgrade, res.UpToDate)
	}
	if res.Latest != testVersion {
		t.Errorf("latest = %q, want the explicit target %q", res.Latest, testVersion)
	}
	if got, _ := os.ReadFile(path); string(got) != testBinary {
		t.Errorf("installed = %q, want the older release", got)
	}
	if res.Backup != path+".bak-10.0.0" {
		t.Errorf("backup = %q, want %q", res.Backup, path+".bak-10.0.0")
	}
}

func TestRunReportsServerFailures(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	r.broken["checksums"] = http.StatusBadGateway
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the 502 to surface")
	}
	if errors.Is(err, ErrChecksum) {
		t.Errorf("a transport failure must not be reported as a checksum problem: %v", err)
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunUsesExplicitVersion(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	r.latest = http.StatusNotFound // a mirror has no "latest" redirect
	path := fakeBinary(t, "old-binary")

	res, err := Run(context.Background(), r.options("v"+testVersion), "1.0.0", path)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Latest != testVersion {
		t.Errorf("latest = %q, want the explicit target %q", res.Latest, testVersion)
	}
	if got, _ := os.ReadFile(path); string(got) != testBinary {
		t.Errorf("installed = %q, want the explicit version", got)
	}
}

func TestRunRejectsMirrorWithoutVersion(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	r.latest = http.StatusNotFound
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the missing latest redirect to surface")
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunRejectsBrokenArchive(t *testing.T) {
	asset := []byte("this is not gzip")
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the unreadable archive to surface")
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunRejectsOversizedAsset(t *testing.T) {
	asset := bytes.Repeat([]byte("a"), maxAssetBytes+1)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the oversized download to be refused")
	}
	for _, want := range []string{"67108864", "67108865"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message = %q, want it to carry %q", err, want)
		}
	}
	assertUntouched(t, path, "old-binary")
}

func TestRunRejectsOversizedBinary(t *testing.T) {
	asset := oversizedTarball(t)
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the oversized entry to be refused")
	}
	for _, want := range []string{"134217728", "134217729"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message = %q, want it to carry %q", err, want)
		}
	}
	assertUntouched(t, path, "old-binary")
}

// TestRunKeepsSymlink: the link is the user's, the file behind it is ours to
// replace. Both paths are reported so a caller can tell which is which.
func TestRunKeepsSymlink(t *testing.T) {
	asset := tarball(t, testBinary)
	r := newRelease(t, asset, checksums(t, testAsset, asset))

	dir := t.TempDir()
	real := filepath.Join(dir, "silphium-1.0.0")
	if err := os.WriteFile(real, []byte("old-binary"), 0o755); err != nil {
		t.Fatalf("write real binary: %v", err)
	}
	// EvalSymlinks rewrites /var to /private/var on macOS, which is what the
	// package reports as the replaced file.
	realPath, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatalf("resolve real binary: %v", err)
	}
	link := filepath.Join(dir, "silphium")
	if err := os.Symlink(real, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	res, err := Run(context.Background(), r.options(""), "1.0.0", link)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("lstat link: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("%s is no longer a symlink (mode %v)", link, info.Mode())
	}
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("readlink: %v", err)
	}
	if target != real {
		t.Errorf("link points at %q, want %q", target, real)
	}
	if got, _ := os.ReadFile(real); string(got) != testBinary {
		t.Errorf("real binary = %q, want the release", got)
	}
	if got, _ := os.ReadFile(link); string(got) != testBinary {
		t.Errorf("binary through the link = %q, want the release", got)
	}
	if res.Installed != realPath {
		t.Errorf("installed = %q, want the real file %q", res.Installed, realPath)
	}
	if res.Path != link {
		t.Errorf("path = %q, want the given link %q", res.Path, link)
	}
	if res.Backup != realPath+".bak-1.0.0" {
		t.Errorf("backup = %q, want %q", res.Backup, realPath+".bak-1.0.0")
	}
	if leftovers := stagingLeftovers(t, dir); len(leftovers) > 0 {
		t.Errorf("staging files left behind: %v", leftovers)
	}
}

func TestRunRejectsMismatchedStagedVersion(t *testing.T) {
	asset := tarball(t, versionScript("8.8.8"))
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the version mismatch to abort the install")
	}
	want := `报告的版本是 "8.8.8"，应为 9.9.9`
	if !strings.Contains(err.Error(), want) {
		t.Errorf("message = %q, want it to carry %q", err, want)
	}
	assertUntouched(t, path, "old-binary")
	if _, statErr := os.Stat(path + ".bak-1.0.0"); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("a refused package still produced a backup: %v", statErr)
	}
}

func TestRunRejectsUnrunnableStagedBinary(t *testing.T) {
	asset := tarball(t, "this is not an executable")
	r := newRelease(t, asset, checksums(t, testAsset, asset))
	path := fakeBinary(t, "old-binary")

	_, err := Run(context.Background(), r.options(""), "1.0.0", path)
	if err == nil {
		t.Fatal("err = nil, want the unrunnable staged binary to abort the install")
	}
	if !strings.Contains(err.Error(), "运行待安装二进制") {
		t.Errorf("message = %q, want it to name the failing probe", err)
	}
	assertUntouched(t, path, "old-binary")
}

func TestReleaseNamesPerPlatform(t *testing.T) {
	cases := []struct {
		platform, asset, binary string
	}{
		{"linux_amd64", "silphium_9.9.9_linux_amd64.tar.gz", "silphium"},
		{"darwin_arm64", "silphium_9.9.9_darwin_arm64.tar.gz", "silphium"},
		{"windows_amd64", "silphium_9.9.9_windows_amd64.zip", "silphium.exe"},
		{"windows_arm64", "silphium_9.9.9_windows_arm64.zip", "silphium.exe"},
	}
	for _, c := range cases {
		if got := assetNameFor(testVersion, c.platform); got != c.asset {
			t.Errorf("assetNameFor(%q) = %q, want %q", c.platform, got, c.asset)
		}
		if got := binaryNameFor(c.platform); got != c.binary {
			t.Errorf("binaryNameFor(%q) = %q, want %q", c.platform, got, c.binary)
		}
	}
}

func TestExtractZipBinary(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "release.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(f)
	if _, err := zw.Create("silphium_9.9.9_windows_amd64/"); err != nil {
		t.Fatalf("write dir entry: %v", err)
	}
	w, err := zw.Create("silphium_9.9.9_windows_amd64/silphium.exe")
	if err != nil {
		t.Fatalf("write binary entry: %v", err)
	}
	want := "windows-binary"
	if _, err := w.Write([]byte(want)); err != nil {
		t.Fatalf("write binary body: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close zip file: %v", err)
	}

	var out bytes.Buffer
	if err := extractZipBinary(archive, &out, windowsBinaryName); err != nil {
		t.Fatalf("extractZipBinary: %v", err)
	}
	if out.String() != want {
		t.Errorf("extracted = %q, want %q", out.String(), want)
	}

	var missing bytes.Buffer
	if err := extractZipBinary(archive, &missing, "other.exe"); err == nil {
		t.Error("extractZipBinary accepted an archive without the requested entry")
	}

	bad := filepath.Join(t.TempDir(), "bad.zip")
	if err := os.WriteFile(bad, []byte("not a zip"), 0o644); err != nil {
		t.Fatalf("write bad zip: %v", err)
	}
	if err := extractZipBinary(bad, &missing, windowsBinaryName); err == nil {
		t.Error("extractZipBinary accepted invalid zip data")
	}
}

// assertUntouched proves a failed run left the installed binary as it was.
func assertUntouched(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("installed = %q, want it untouched at %q", got, want)
	}
	if leftovers := stagingLeftovers(t, filepath.Dir(path)); len(leftovers) > 0 {
		t.Errorf("staging files left behind: %v", leftovers)
	}
}

// stagingLeftovers lists the temporary files a run may create next to the
// binary; a finished run, successful or not, must leave none of them.
func stagingLeftovers(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".silphium-*"))
	if err != nil {
		t.Fatalf("glob staging files: %v", err)
	}
	return matches
}
