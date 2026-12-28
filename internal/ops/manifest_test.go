package ops

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixturePackageDir = "../../testdata/ops/aws-cli-kit"

func writeOpsPackage(t *testing.T, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: demo-kit\n---\n"), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write %s: %v", ManifestFile, err)
	}
	return dir
}

func TestLoadPackageAWSFixture(t *testing.T) {
	pkgPath := filepath.Join(t.TempDir(), "skills", "aws-cli-kit")
	pkg, found, err := LoadPackage(fixturePackageDir, "aws-cli-kit", pkgPath)
	if err != nil {
		t.Fatalf("LoadPackage: %v", err)
	}
	if !found {
		t.Fatal("expected ops package found")
	}
	if pkg.APIVersion != ManifestAPIVersion || pkg.Name != "aws-cli-kit" {
		t.Fatalf("unexpected header: %+v", pkg)
	}
	if pkg.SourceSkill != "aws-cli-kit" || pkg.PackagePath != pkgPath {
		t.Fatalf("source/path not propagated: %+v", pkg)
	}
	if !strings.HasPrefix(pkg.PackageHash, "sha256:") || len(pkg.PackageHash) != len("sha256:")+64 {
		t.Fatalf("unexpected package hash: %q", pkg.PackageHash)
	}
	if len(pkg.Capabilities) != 4 || len(pkg.Adapters) != 4 {
		t.Fatalf("capabilities=%d adapters=%d", len(pkg.Capabilities), len(pkg.Adapters))
	}

	var updateCap *Capability
	for i := range pkg.Capabilities {
		if pkg.Capabilities[i].Key == "aws.ecs.update_service" && pkg.Capabilities[i].Version == 1 {
			updateCap = &pkg.Capabilities[i]
		}
	}
	if updateCap == nil {
		t.Fatal("missing aws.ecs.update_service@1")
	}
	if updateCap.Effect != EffectWrite || updateCap.Risk != "medium" || !updateCap.Idempotent {
		t.Fatalf("unexpected update capability: %+v", *updateCap)
	}
	if updateCap.TimeoutSec != 60 || updateCap.Docs != "SKILL.md" || updateCap.Name == "" {
		t.Fatalf("unexpected update capability metadata: %+v", *updateCap)
	}
	if updateCap.InputSchema == nil || updateCap.InputSchema["type"] != "object" || updateCap.OutputSchema == nil {
		t.Fatalf("schemas not decoded: %+v", updateCap)
	}
	if updateCap.SourceSkill != "aws-cli-kit" || updateCap.PackageHash != pkg.PackageHash {
		t.Fatalf("capability package binding missing: %+v", *updateCap)
	}

	var updateAdapter *Adapter
	for i := range pkg.Adapters {
		if pkg.Adapters[i].Key == "aws-cli.ecs.update_service" && pkg.Adapters[i].Version == 1 {
			updateAdapter = &pkg.Adapters[i]
		}
	}
	if updateAdapter == nil {
		t.Fatal("missing aws-cli.ecs.update_service@1")
	}
	if updateAdapter.Capability != "aws.ecs.update_service" || updateAdapter.CapabilityVersion != 1 {
		t.Fatalf("adapter capability mismatch: %+v", *updateAdapter)
	}
	if updateAdapter.Kind != AdapterKindCLI || updateAdapter.Command != "aws" || updateAdapter.Workdir != "temp" {
		t.Fatalf("unexpected adapter: %+v", *updateAdapter)
	}
	if updateAdapter.TimeoutSec != 60 || updateAdapter.MaxOutputBytes != 262144 {
		t.Fatalf("unexpected adapter limits: %+v", *updateAdapter)
	}
	if !slices.Contains(updateAdapter.ArgsTemplate, "{{input.cluster}}") {
		t.Fatalf("args template not decoded: %v", updateAdapter.ArgsTemplate)
	}
	if !slices.Contains(updateAdapter.EnvAllowlist, "AWS_PROFILE") {
		t.Fatalf("env allowlist not decoded: %v", updateAdapter.EnvAllowlist)
	}
	if updateAdapter.SourceSkill != "aws-cli-kit" || updateAdapter.PackagePath != pkgPath || updateAdapter.PackageHash != pkg.PackageHash {
		t.Fatalf("adapter package binding missing: %+v", *updateAdapter)
	}
}

func TestLoadPackageAbsentAndValidTableSchema(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: plain\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, found, err := LoadPackage(dir, "plain", "")
	if err != nil || found || len(pkg.Capabilities) != 0 {
		t.Fatalf("absent manifest: pkg=%+v found=%v err=%v", pkg, found, err)
	}

	dir = writeOpsPackage(t, `api_version = "ops.silphium/v1"
package = "table-kit"

[[capabilities]]
key = "demo.table"
version = 1
name = "Table Schema"
effect = "write"

[capabilities.input_schema]
type = "object"
`)
	pkg, found, err = LoadPackage(dir, "table-kit", "")
	if err != nil || !found {
		t.Fatalf("table schema manifest: found=%v err=%v", found, err)
	}
	if got := pkg.PackagePath; got != filepath.Clean(dir) {
		t.Fatalf("default package path = %q, want %q", got, filepath.Clean(dir))
	}
	if len(pkg.Capabilities) != 1 || pkg.Capabilities[0].InputSchema["type"] != "object" {
		t.Fatalf("table schema not decoded: %+v", pkg.Capabilities)
	}
	if pkg.Capabilities[0].Risk != "low" {
		t.Fatalf("default risk = %q", pkg.Capabilities[0].Risk)
	}
}

func TestLoadPackageRejectsInvalidDeclarations(t *testing.T) {
	validCap := `api_version = "ops.silphium/v1"
package = "demo-kit"

[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read"
effect = "read"
`
	cases := []struct {
		name     string
		manifest string
		want     string
	}{
		{"unknown top-level", validCap + "future = true\n", "未支持字段"},
		{"unknown nested", `api_version = "ops.silphium/v1"
package = "demo-kit"

[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read"
effect = "read"
extra = "nope"
`, "未支持字段"},
		{"bad api version", strings.Replace(validCap, ManifestAPIVersion, "ops.silphium/v2", 1), "api_version"},
		{"missing package", `api_version = "ops.silphium/v1"
[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read"
effect = "read"
`, "package"},
		{"no capabilities", `api_version = "ops.silphium/v1"
package = "demo-kit"
`, "capability"},
		{"duplicate capability", validCap + `
[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read Again"
effect = "read"
`, "重复声明 capability"},
		{"invalid effect", strings.Replace(validCap, `effect = "read"`, `effect = "mutate"`, 1), "effect"},
		{"invalid risk", strings.Replace(validCap, `effect = "read"`, "effect = \"read\"\nrisk = \"extreme\"", 1), "risk"},
		{"missing name", strings.Replace(validCap, `name = "Demo Read"`, `name = ""`, 1), "name"},
		{"empty schema string", validCap + "input_schema = ''\n", "input_schema"},
		{"invalid schema json", validCap + "input_schema = '{bad'\n", "input_schema"},
		{"non-object schema", validCap + "input_schema = [\"x\"]\n", "input_schema"},
		{"missing docs file", validCap + "docs = \"MISSING.md\"\n", "docs"},
		{"docs escapes package", validCap + "docs = \"../SKILL.md\"\n", "docs"},
		{"negative timeout", validCap + "timeout_sec = -1\n", "timeout_sec"},
		{"invalid adapter kind", validCap + `
[[adapters]]
key = "demo.read.adapter"
version = 1
capability = "demo.read"
capability_version = 1
kind = "ssh"
command = "echo"
`, "kind"},
		{"cli adapter missing command", validCap + `
[[adapters]]
key = "demo.read.adapter"
version = 1
capability = "demo.read"
capability_version = 1
kind = "cli"
`, "command"},
		{"http adapter missing url", validCap + `
[[adapters]]
key = "demo.read.adapter"
version = 1
capability = "demo.read"
capability_version = 1
kind = "http"
`, "url"},
		{"invalid headers_ref", validCap + `
[[adapters]]
key = "demo.read.adapter"
version = 1
capability = "demo.read"
capability_version = 1
kind = "http"
url = "https://example.invalid/api"
headers_ref = { Authorization = "" }
`, "headers_ref"},
		{"duplicate adapter", validCap + `
[[adapters]]
key = "demo.read.adapter"
version = 1
capability = "demo.read"
capability_version = 1
kind = "cli"
command = "echo"

[[adapters]]
key = "demo.read.adapter"
version = 1
capability = "demo.read"
capability_version = 1
kind = "cli"
command = "echo"
`, "重复声明 adapter"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeOpsPackage(t, tc.manifest)
			_, _, err := LoadPackage(dir, "demo-kit", "")
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !errors.Is(err, ErrValidation) {
				t.Fatalf("error does not wrap ErrValidation: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestLoadPackageRejectsUnsafeEntries(t *testing.T) {
	dir := writeOpsPackage(t, `api_version = "ops.silphium/v1"
package = "demo-kit"

[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read"
effect = "read"
`)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(filepath.Join(dir, "SKILL.md"), link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, _, err := LoadPackage(dir, "demo-kit", ""); !errors.Is(err, ErrValidation) {
		t.Fatalf("symlink package error = %v", err)
	}

	symlinkDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(symlinkDir, ManifestFile), []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(symlinkDir, ManifestFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, ManifestFile), filepath.Join(symlinkDir, ManifestFile)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, _, err := LoadPackage(symlinkDir, "demo-kit", ""); !errors.Is(err, ErrValidation) {
		t.Fatalf("symlink manifest error = %v", err)
	}
}

func TestHashPackageDeterministicAndContentSensitive(t *testing.T) {
	dir := writeOpsPackage(t, `api_version = "ops.silphium/v1"
package = "demo-kit"

[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read"
effect = "read"
`)
	first, err := HashPackage(dir)
	if err != nil {
		t.Fatalf("HashPackage: %v", err)
	}
	second, err := HashPackage(dir)
	if err != nil || second != first {
		t.Fatalf("hash not deterministic: %q vs %q (%v)", first, second, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}
	withGit, err := HashPackage(dir)
	if err != nil || withGit != first {
		t.Fatalf(".git should be ignored: %q vs %q (%v)", withGit, first, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: changed\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := HashPackage(dir)
	if err != nil || changed == first {
		t.Fatalf("hash unchanged after content edit: %q (%v)", changed, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "a.sh"), []byte("echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	added, err := HashPackage(dir)
	if err != nil || added == changed {
		t.Fatalf("hash unchanged after file add: %q (%v)", added, err)
	}
}
