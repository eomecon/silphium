package cmdb

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Secret kinds accepted by cmdb_secret.kind (kept in sync with the schema).
const (
	SecretKindPassword   = "password"
	SecretKindToken      = "token"
	SecretKindSSHKey     = "ssh_key"
	SecretKindKubeconfig = "kubeconfig"
)

// Event kinds appended to cmdb_event for secret writes and runtime use. Their
// detail never carries the value — only name / kind / fingerprint / rev (and
// the access target for secret_used).
const (
	EventSecretAdded   = "secret_added"
	EventSecretRotated = "secret_rotated"
	EventSecretDeleted = "secret_deleted"
	EventSecretUsed    = "secret_used"
)

const (
	secretSealInfo        = "silphium-cmdb-secret-seal-v1" // gitleaks:allow (HKDF info, not a key)
	secretFingerprintInfo = "silphium-cmdb-secret-fingerprint-v1"
	// MaxSecretValueBytes caps one stored value (64 KiB, e.g. a kubeconfig).
	MaxSecretValueBytes = 64 << 10
	// SecretRefScheme prefixes a reference to a stored secret, e.g.
	// "cmdb://service:order-api/db_password". References are safe to put in
	// prompts and configs; values are not.
	SecretRefScheme = "cmdb://"
)

var (
	secretNameRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
	validSecretKinds  = []string{SecretKindPassword, SecretKindToken, SecretKindSSHKey, SecretKindKubeconfig}
	secretFingerprint = 8 // bytes of HMAC-SHA256 kept as hex (16 chars)
)

// SecretMeta is the only view of a stored secret that leaves the package:
// name, kind, fingerprint (keyed hash prefix for "has it changed?"), rev and
// timestamps. It never contains the value or the ciphertext.
type SecretMeta struct {
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Fingerprint string    `json:"fingerprint"`
	Rev         int       `json:"rev"`
	CreatedAt   time.Time `json:"created_at,omitempty"`
	CreatedBy   string    `json:"created_by,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitempty"`
	UpdatedBy   string    `json:"updated_by,omitempty"`
}

// SecretInput is the write payload accepted by the HTTP API. The plaintext
// value travels only from the local terminal to the local gateway; String /
// GoString redact it so an accidental %v / %#v in a log stays clean.
type SecretInput struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

func (i SecretInput) String() string {
	return fmt.Sprintf("{Name:%s Kind:%s Value:[REDACTED]}", i.Name, i.Kind)
}

func (i SecretInput) GoString() string { return i.String() }

func validateSecretName(name string) error {
	if !secretNameRe.MatchString(name) {
		return fmt.Errorf("%w: 密钥名 %q 必须匹配 ^[a-z][a-z0-9_]{0,47}$（1–48 字符，小写字母开头）", ErrValidation, name)
	}
	return nil
}

func normalizeSecretKind(kind string) (string, error) {
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = SecretKindPassword
	}
	if !slices.Contains(validSecretKinds, kind) {
		return "", fmt.Errorf("%w: kind %q 必须是 password / token / ssh_key / kubeconfig 之一", ErrValidation, kind)
	}
	return kind, nil
}

// ParseSecretRef splits "cmdb://<ci-key>/<name>" into its two parts. It only
// checks the shape; existence and permissions are checked at resolve time.
func ParseSecretRef(ref string) (ciKey, name string, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(ref), SecretRefScheme)
	if !found {
		return "", "", false
	}
	ciKey, name, found = strings.Cut(rest, "/")
	if !found || ciKey == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	if !secretNameRe.MatchString(name) {
		return "", "", false
	}
	return ciKey, name, true
}

func secretSubkey(masterKey []byte, info string) ([]byte, error) {
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("%w: 主密钥必须为 32 字节", ErrSecretUnavailable)
	}
	key, err := hkdf.Key(sha256.New, masterKey, nil, info, 32)
	if err != nil {
		return nil, fmt.Errorf("%w: 派生密钥失败: %v", ErrSecretUnavailable, err)
	}
	return key, nil
}

// secretAAD binds a ciphertext to its (ci_key, name) entry so a row copied
// from one entry to another fails to open.
func secretAAD(ciKey, name string) []byte {
	return []byte("cmdb_secret\x00" + ciKey + "\x00" + name)
}

// sealSecretValue encrypts value with AES-256-GCM under a subkey of the
// access master key and returns base64(nonce || ciphertext) plus a keyed
// fingerprint. The fingerprint is an HMAC (not a bare hash) so a low-entropy
// password cannot be brute-forced from it.
func sealSecretValue(masterKey []byte, ciKey, name, value string) (sealed, fingerprint string, err error) {
	key, err := secretSubkey(masterKey, secretSealInfo)
	if err != nil {
		return "", "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", fmt.Errorf("%w: 初始化加密失败: %v", ErrSecretUnavailable, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", fmt.Errorf("%w: 初始化加密失败: %v", ErrSecretUnavailable, err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", "", fmt.Errorf("%w: 生成随机数失败: %v", ErrSecretUnavailable, err)
	}
	out := gcm.Seal(nonce, nonce, []byte(value), secretAAD(ciKey, name))

	fpKey, err := secretSubkey(masterKey, secretFingerprintInfo)
	if err != nil {
		return "", "", err
	}
	mac := hmac.New(sha256.New, fpKey)
	_, _ = mac.Write([]byte(value))
	return base64.StdEncoding.EncodeToString(out), hex.EncodeToString(mac.Sum(nil)[:secretFingerprint]), nil
}

// openSecretValue reverses sealSecretValue. A wrong master key, a tampered
// ciphertext or a row moved to another (ci_key, name) all fail closed.
func openSecretValue(masterKey []byte, ciKey, name, sealed string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", fmt.Errorf("%w: 密文格式无效", ErrSecretUnavailable)
	}
	key, err := secretSubkey(masterKey, secretSealInfo)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("%w: 初始化解密失败: %v", ErrSecretUnavailable, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("%w: 初始化解密失败: %v", ErrSecretUnavailable, err)
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return "", fmt.Errorf("%w: 密文过短", ErrSecretUnavailable)
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, secretAAD(ciKey, name))
	if err != nil {
		return "", fmt.Errorf("%w: 解密失败（条目被移动、密文被改动或主密钥不匹配）", ErrSecretUnavailable)
	}
	return string(plain), nil
}
