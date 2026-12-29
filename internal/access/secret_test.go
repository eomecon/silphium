package access

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func testMasterKey(t *testing.T) []byte {
	t.Helper()
	key, err := randomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestSecretProviderEnvAndEncryptedFile(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SILPHIUM_ACCESS_TEST_PASSWORD", "pw-from-env")
	master := testMasterKey(t)
	p := NewSecretProvider(master)
	m, err := p.Resolve(ctx, "env://SILPHIUM_ACCESS_TEST_PASSWORD")
	if err != nil {
		t.Fatal(err)
	}
	if m.Password != "pw-from-env" {
		t.Fatalf("password = %q", m.Password)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "secret.json")
	sealed, err := sealSecretFile(SecretMaterial{
		PrivateKey: []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"), // gitleaks:allow
		Passphrase: "key-pass",
	}, master)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, sealed, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err = p.Resolve(ctx, "encrypted-file://"+path)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.PrivateKey) == 0 || m.Passphrase != "key-pass" {
		t.Fatalf("material = %+v", m)
	}
	if _, err := NewSecretProvider(testMasterKey(t)).Resolve(ctx, "encrypted-file://"+path); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("wrong master key err = %v, want ErrSecretUnavailable", err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Resolve(ctx, "encrypted-file://"+link); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("symlink err = %v, want ErrSecretUnavailable", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Resolve(ctx, "encrypted-file://"+path); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("over-permissive secret file err = %v, want ErrSecretUnavailable", err)
	}
}

func TestSecretProviderFailsClosed(t *testing.T) {
	ctx := context.Background()
	p := NewSecretProvider(testMasterKey(t))
	for _, ref := range []string{"", "plain", "env://SILPHIUM_ACCESS_TEST_MISSING", "keychain://onlyservice", "encrypted-file://relative"} {
		if _, err := p.Resolve(ctx, ref); !errors.Is(err, ErrSecretUnavailable) {
			t.Fatalf("Resolve(%q) err = %v, want ErrSecretUnavailable", ref, err)
		}
	}
	t.Setenv("SILPHIUM_ACCESS_TEST_EMPTY", "")
	if _, err := p.Resolve(ctx, "env://SILPHIUM_ACCESS_TEST_EMPTY"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("empty env err = %v", err)
	}
}

func TestSecretMaterialPrivateKeyHeuristic(t *testing.T) {
	pem := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----" // gitleaks:allow
	m, err := parseSecretMaterial([]byte(pem))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.PrivateKey) == 0 || m.Password != "" {
		t.Fatalf("material = %+v", m)
	}
}

func TestLoadMasterKeyEnvAndFile(t *testing.T) {
	key := testMasterKey(t)
	t.Setenv(MasterKeyEnv, base64.StdEncoding.EncodeToString(key))
	loaded, err := LoadMasterKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if string(loaded) != string(key) {
		t.Fatal("env master key mismatch")
	}

	t.Setenv(MasterKeyEnv, "")
	dir := t.TempDir()
	loaded, err = LoadMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := LoadMasterKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	if string(loaded) != string(again) {
		t.Fatal("generated master key changed between loads")
	}
	info, err := os.Stat(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("master.key mode = %o, want 600", info.Mode().Perm())
	}
	if err := os.Chmod(filepath.Join(dir, "master.key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadMasterKey(dir); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("over-permissive key err = %v", err)
	}
}
