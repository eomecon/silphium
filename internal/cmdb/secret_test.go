package cmdb

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
)

func testMasterKey() []byte { return bytes.Repeat([]byte{0x42}, 32) }

func TestSealOpenRoundTrip(t *testing.T) {
	key := testMasterKey()
	sealed, fp, err := sealSecretValue(key, "service:order-api", "db_password", "hunter2")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if strings.Contains(sealed, "hunter2") {
		t.Fatalf("sealed value contains plaintext: %q", sealed)
	}
	if _, err := hex.DecodeString(fp); err != nil || len(fp) != secretFingerprint*2 {
		t.Errorf("fingerprint = %q (want %d hex chars)", fp, secretFingerprint*2)
	}
	got, err := openSecretValue(key, "service:order-api", "db_password", sealed)
	if err != nil || got != "hunter2" {
		t.Fatalf("open = %q, %v", got, err)
	}

	// Random nonce: sealing the same value twice yields different ciphertext
	// but the same fingerprint.
	sealed2, fp2, err := sealSecretValue(key, "service:order-api", "db_password", "hunter2")
	if err != nil {
		t.Fatalf("seal2: %v", err)
	}
	if sealed == sealed2 {
		t.Errorf("two seals produced identical ciphertext")
	}
	if fp != fp2 {
		t.Errorf("fingerprint changed for the same value: %s vs %s", fp, fp2)
	}
	_, fp3, _ := sealSecretValue(key, "service:order-api", "db_password", "hunter3")
	if fp3 == fp {
		t.Errorf("fingerprint did not change for a different value")
	}
}

func TestOpenSecretFailsClosed(t *testing.T) {
	key := testMasterKey()
	sealed, _, err := sealSecretValue(key, "service:order-api", "db_password", "hunter2")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if _, err := openSecretValue(bytes.Repeat([]byte{0x24}, 32), "service:order-api", "db_password", sealed); err == nil {
		t.Errorf("opened with the wrong master key")
	}
	if _, err := openSecretValue(key, "service:other", "db_password", sealed); err == nil {
		t.Errorf("opened when the row moved to another ci_key")
	}
	if _, err := openSecretValue(key, "service:order-api", "other_name", sealed); err == nil {
		t.Errorf("opened when the row moved to another name")
	}
	raw, _ := base64.StdEncoding.DecodeString(sealed)
	raw[len(raw)-1] ^= 0xff
	if _, err := openSecretValue(key, "service:order-api", "db_password", base64.StdEncoding.EncodeToString(raw)); err == nil {
		t.Errorf("opened a tampered ciphertext")
	}
	if _, err := openSecretValue(key, "service:order-api", "db_password", "not-base64!"); err == nil {
		t.Errorf("opened invalid base64")
	}
	if _, err := openSecretValue(key, "service:order-api", "db_password", base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Errorf("opened a too-short ciphertext")
	}
	if _, _, err := sealSecretValue([]byte("short"), "service:order-api", "db_password", "x"); err == nil {
		t.Errorf("sealed with a non-32-byte master key")
	}
}

func TestSealLengthMatchesAESGCM(t *testing.T) {
	// Sanity: sealed length is nonce + ciphertext + tag for AES-256-GCM.
	key := testMasterKey()
	sealed, _, err := sealSecretValue(key, "service:x", "token", "abc")
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(sealed)
	subkey, err := secretSubkey(key, secretSealInfo)
	if err != nil {
		t.Fatalf("subkey: %v", err)
	}
	block, _ := aes.NewCipher(subkey)
	gcm, _ := cipher.NewGCM(block)
	if len(raw) != gcm.NonceSize()+len("abc")+gcm.Overhead() {
		t.Errorf("sealed length = %d, want %d", len(raw), gcm.NonceSize()+len("abc")+gcm.Overhead())
	}
}

func TestValidateSecretInput(t *testing.T) {
	for _, name := range []string{"db_password", "a", "api_token_2"} {
		if err := validateSecretName(name); err != nil {
			t.Errorf("validateSecretName(%q) = %v", name, err)
		}
	}
	for _, name := range []string{"", "DB", "1abc", "has-dash", "has/slash", strings.Repeat("a", 49)} {
		if err := validateSecretName(name); err == nil {
			t.Errorf("validateSecretName(%q) accepted", name)
		}
	}
	kind, err := normalizeSecretKind("")
	if err != nil || kind != SecretKindPassword {
		t.Errorf("empty kind → %q, %v", kind, err)
	}
	for _, k := range validSecretKinds {
		if got, err := normalizeSecretKind(k); err != nil || got != k {
			t.Errorf("normalizeSecretKind(%q) = %q, %v", k, got, err)
		}
	}
	if _, err := normalizeSecretKind("opaque"); err == nil {
		t.Errorf("unknown kind accepted")
	}
}

func TestParseSecretRef(t *testing.T) {
	ci, name, ok := ParseSecretRef("cmdb://service:order-api/db_password")
	if !ok || ci != "service:order-api" || name != "db_password" {
		t.Errorf("ParseSecretRef = %q, %q, %v", ci, name, ok)
	}
	for _, ref := range []string{
		"env://X", "cmdb://", "cmdb://service:x", "cmdb://service:x/", "cmdb:///name",
		"cmdb://service:x/a/b", "cmdb://service:x/BAD", "keychain://a/b",
	} {
		if _, _, ok := ParseSecretRef(ref); ok {
			t.Errorf("ParseSecretRef(%q) accepted", ref)
		}
	}
}

func TestSecretInputRedactsInFormatting(t *testing.T) {
	in := SecretInput{Name: "db_password", Kind: "password", Value: "hunter2"}
	for _, s := range []string{in.String(), in.GoString()} {
		if strings.Contains(s, "hunter2") {
			t.Errorf("SecretInput formatting leaked plaintext: %q", s)
		}
	}
}
