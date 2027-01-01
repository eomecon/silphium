package access

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

const (
	MasterKeyEnv      = "SILPHIUM_ACCESS_MASTER_KEY"
	secretFileInfo    = "silphium-access-secret-file-v1"
	secretFileVersion = 1
	secretFileAlg     = "AES-256-GCM"
)

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// cmdbSecretRefScheme marks a secret_ref owned by a CMDB configuration item:
// cmdb://<ci-key>/<name>. The value itself lives sealed in cmdb_secret and is
// only handed to an access target linked to that CI (see ResolveForTarget).
const cmdbSecretRefScheme = "cmdb://"

var cmdbSecretNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

// IsCMDBSecretRef reports whether ref uses the cmdb:// scheme.
func IsCMDBSecretRef(ref string) bool {
	return strings.HasPrefix(strings.TrimSpace(ref), cmdbSecretRefScheme)
}

// CMDBSecretResolver fetches the plaintext behind cmdb://<ci-key>/<name> for
// one access target. The target key is passed so the implementation can
// refuse CIs that are not linked to that target; it must never log the
// returned value.
type CMDBSecretResolver func(ctx context.Context, ciKey, name, targetKey string) (string, error)

type SecretMaterial struct {
	Password   string
	PrivateKey []byte
	Passphrase string
	Token      string
	Kubeconfig []byte
}

func (m SecretMaterial) String() string               { return "[REDACTED]" }
func (m SecretMaterial) GoString() string             { return "[REDACTED]" }
func (m SecretMaterial) MarshalJSON() ([]byte, error) { return []byte(`"[REDACTED]"`), nil }

func (m SecretMaterial) Empty() bool {
	return m.Password == "" && len(m.PrivateKey) == 0 && m.Passphrase == "" &&
		m.Token == "" && len(m.Kubeconfig) == 0
}

func (m SecretMaterial) RedactionValues() []string {
	out := make([]string, 0, 5)
	if m.Password != "" {
		out = append(out, m.Password)
	}
	if len(m.PrivateKey) > 0 {
		out = append(out, string(m.PrivateKey))
	}
	if m.Passphrase != "" {
		out = append(out, m.Passphrase)
	}
	if m.Token != "" {
		out = append(out, m.Token)
	}
	if len(m.Kubeconfig) > 0 {
		out = append(out, string(m.Kubeconfig))
	}
	return out
}

// LoadMasterKey reads SILPHIUM_ACCESS_MASTER_KEY or a local 0600 key file.
// New installations generate the local key on first use; an unreadable or
// malformed key fails closed.
func LoadMasterKey(dataDir string) ([]byte, error) {
	if raw := strings.TrimSpace(os.Getenv(MasterKeyEnv)); raw != "" {
		key, err := decodeMasterKey(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s 格式无效", ErrSecretUnavailable, MasterKeyEnv)
		}
		return key, nil
	}
	if dataDir == "" {
		return nil, fmt.Errorf("%w: 未配置 access 数据目录", ErrSecretUnavailable)
	}
	path := filepath.Join(dataDir, "master.key")
	if raw, err := os.ReadFile(path); err == nil {
		info, statErr := os.Stat(path)
		if statErr != nil {
			return nil, fmt.Errorf("%w: 无法检查 master.key", ErrSecretUnavailable)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return nil, fmt.Errorf("%w: master.key 权限过宽，需要 0600", ErrSecretUnavailable)
		}
		key, decodeErr := decodeMasterKey(strings.TrimSpace(string(raw)))
		if decodeErr != nil {
			return nil, fmt.Errorf("%w: master.key 格式无效", ErrSecretUnavailable)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w: 无法读取 master.key", ErrSecretUnavailable)
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("%w: 无法创建 access 数据目录", ErrSecretUnavailable)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("%w: 无法生成 master key", ErrSecretUnavailable)
	}
	encoded := base64.StdEncoding.EncodeToString(key) + "\n"
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return LoadMasterKey(dataDir)
		}
		return nil, fmt.Errorf("%w: 无法写入 master.key", ErrSecretUnavailable)
	}
	_, writeErr := f.WriteString(encoded)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("%w: 无法写入 master.key", ErrSecretUnavailable)
	}
	return key, nil
}

func decodeMasterKey(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 64 {
		if key, err := hex.DecodeString(raw); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if key, err := enc.DecodeString(raw); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	return nil, errors.New("invalid master key")
}

type SecretProvider struct {
	masterKey []byte
	getenv    func(string) (string, bool)
	run       func(context.Context, string, ...string) ([]byte, error)

	mu     sync.RWMutex
	cmdbFn CMDBSecretResolver
}

// SetCMDBResolver installs the cmdb:// backend. Without it (or for an empty
// target key) cmdb:// references fail closed with ErrSecretUnavailable.
func (p *SecretProvider) SetCMDBResolver(fn CMDBSecretResolver) {
	p.mu.Lock()
	p.cmdbFn = fn
	p.mu.Unlock()
}

func NewSecretProvider(masterKey []byte) *SecretProvider {
	return &SecretProvider{
		masterKey: append([]byte(nil), masterKey...),
		getenv:    os.LookupEnv,
		run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		},
	}
}

// Resolve resolves a secret_ref without a target binding. cmdb:// references
// need one and are rejected here; use ResolveForTarget for those.
func (p *SecretProvider) Resolve(ctx context.Context, ref string) (SecretMaterial, error) {
	return p.resolve(ctx, ref, "")
}

// ResolveForTarget resolves a secret_ref used on behalf of one access target.
// cmdb://<ci-key>/<name> is only resolved through the CMDB resolver, which
// enforces that the target is linked to that CI.
func (p *SecretProvider) ResolveForTarget(ctx context.Context, ref, targetKey string) (SecretMaterial, error) {
	return p.resolve(ctx, ref, targetKey)
}

func (p *SecretProvider) resolve(ctx context.Context, ref, targetKey string) (SecretMaterial, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return SecretMaterial{}, fmt.Errorf("%w: secret_ref 为空", ErrSecretUnavailable)
	}
	switch {
	case strings.HasPrefix(ref, "env://"):
		name := strings.TrimPrefix(ref, "env://")
		if !envNamePattern.MatchString(name) {
			return SecretMaterial{}, fmt.Errorf("%w: 环境变量 secret_ref 无效", ErrSecretUnavailable)
		}
		raw, ok := p.getenv(name)
		if !ok || raw == "" {
			return SecretMaterial{}, fmt.Errorf("%w: 环境变量 %s 未设置", ErrSecretUnavailable, name)
		}
		return parseSecretMaterial([]byte(raw))
	case strings.HasPrefix(ref, "keychain://"):
		return p.resolveKeychain(ctx, ref)
	case strings.HasPrefix(ref, "encrypted-file://"):
		return p.resolveEncryptedFile(ref)
	case strings.HasPrefix(ref, cmdbSecretRefScheme):
		return p.resolveCMDB(ctx, ref, targetKey)
	default:
		return SecretMaterial{}, fmt.Errorf("%w: 不支持的 secret_ref 方案", ErrSecretUnavailable)
	}
}

func (p *SecretProvider) resolveCMDB(ctx context.Context, ref, targetKey string) (SecretMaterial, error) {
	rest := strings.TrimPrefix(ref, cmdbSecretRefScheme)
	ciKey, name, ok := strings.Cut(rest, "/")
	if !ok || ciKey == "" || !cmdbSecretNamePattern.MatchString(name) {
		return SecretMaterial{}, fmt.Errorf("%w: cmdb secret_ref 需形如 cmdb://<ci-key>/<name>", ErrSecretUnavailable)
	}
	if targetKey == "" {
		return SecretMaterial{}, fmt.Errorf("%w: cmdb secret_ref 只能在 access target 上解析", ErrSecretUnavailable)
	}
	p.mu.RLock()
	fn := p.cmdbFn
	p.mu.RUnlock()
	if fn == nil {
		return SecretMaterial{}, fmt.Errorf("%w: 未接入 CMDB 密钥解析", ErrSecretUnavailable)
	}
	value, err := fn(ctx, ciKey, name, targetKey)
	if err != nil {
		return SecretMaterial{}, fmt.Errorf("%w: cmdb 密钥无法解析: %v", ErrSecretUnavailable, err)
	}
	if strings.TrimSpace(value) == "" {
		return SecretMaterial{}, fmt.Errorf("%w: cmdb 密钥为空", ErrSecretUnavailable)
	}
	return parseSecretMaterial([]byte(value))
}

func (p *SecretProvider) resolveKeychain(ctx context.Context, ref string) (SecretMaterial, error) {
	rest := strings.TrimPrefix(ref, "keychain://")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash == len(rest)-1 {
		return SecretMaterial{}, fmt.Errorf("%w: keychain secret_ref 需要 keychain://service/account", ErrSecretUnavailable)
	}
	service := rest[:slash]
	account := strings.TrimPrefix(rest[slash+1:], "/")
	if service == "" || account == "" {
		return SecretMaterial{}, fmt.Errorf("%w: keychain secret_ref 不完整", ErrSecretUnavailable)
	}
	raw, err := p.run(ctx, "security", "find-generic-password", "-s", service, "-a", account, "-w")
	if err != nil {
		return SecretMaterial{}, fmt.Errorf("%w: keychain 中未找到该密钥", ErrSecretUnavailable)
	}
	text := strings.TrimRight(string(raw), "\r\n")
	if text == "" {
		return SecretMaterial{}, fmt.Errorf("%w: keychain 密钥为空", ErrSecretUnavailable)
	}
	return parseSecretMaterial([]byte(text))
}

func (p *SecretProvider) resolveEncryptedFile(ref string) (SecretMaterial, error) {
	path := strings.TrimPrefix(ref, "encrypted-file://")
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return SecretMaterial{}, fmt.Errorf("%w: 无法展开用户目录", ErrSecretUnavailable)
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	if !filepath.IsAbs(path) {
		return SecretMaterial{}, fmt.Errorf("%w: encrypted-file 路径必须是绝对路径或 ~/ 开头", ErrSecretUnavailable)
	}
	info, statErr := os.Lstat(path)
	if statErr != nil {
		return SecretMaterial{}, fmt.Errorf("%w: 无法读取加密密钥文件", ErrSecretUnavailable)
	}
	if !info.Mode().IsRegular() {
		return SecretMaterial{}, fmt.Errorf("%w: encrypted-file 必须是普通文件", ErrSecretUnavailable)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return SecretMaterial{}, fmt.Errorf("%w: encrypted-file 权限必须是 0600", ErrSecretUnavailable)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return SecretMaterial{}, fmt.Errorf("%w: 无法读取加密密钥文件", ErrSecretUnavailable)
	}
	if len(p.masterKey) != 32 {
		return SecretMaterial{}, fmt.Errorf("%w: master key 不可用", ErrSecretUnavailable)
	}
	plain, err := openSecretFile(raw, p.masterKey)
	if err != nil {
		return SecretMaterial{}, fmt.Errorf("%w: 加密密钥文件无法解密", ErrSecretUnavailable)
	}
	return parseSecretMaterial(plain)
}

type secretFileEnvelope struct {
	V          int    `json:"v"`
	Alg        string `json:"alg"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

func sealSecretFile(material SecretMaterial, masterKey []byte) ([]byte, error) {
	if len(masterKey) != 32 {
		return nil, errors.New("master key must be 32 bytes")
	}
	payload, err := json.Marshal(struct {
		Password   string `json:"password,omitempty"`
		PrivateKey string `json:"private_key,omitempty"`
		Passphrase string `json:"passphrase,omitempty"`
		Token      string `json:"token,omitempty"`
		Kubeconfig string `json:"kubeconfig,omitempty"`
	}{
		Password: material.Password, PrivateKey: string(material.PrivateKey),
		Passphrase: material.Passphrase, Token: material.Token,
		Kubeconfig: string(material.Kubeconfig),
	})
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, masterKey, nil, secretFileInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ciphertext := gcm.Seal(nil, nonce, payload, []byte(secretFileInfo))
	return json.Marshal(secretFileEnvelope{
		V: secretFileVersion, Alg: secretFileAlg,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	})
}

func openSecretFile(raw, masterKey []byte) ([]byte, error) {
	var env secretFileEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	if env.V != secretFileVersion || env.Alg != secretFileAlg {
		return nil, errors.New("unsupported secret file format")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, err
	}
	ciphertext, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, masterKey, nil, secretFileInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("invalid nonce")
	}
	return gcm.Open(nil, nonce, ciphertext, []byte(secretFileInfo))
}

func parseSecretMaterial(raw []byte) (SecretMaterial, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return SecretMaterial{}, fmt.Errorf("%w: 密钥内容为空", ErrSecretUnavailable)
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			known := false
			for _, key := range []string{"password", "private_key", "passphrase", "token", "kubeconfig"} {
				if _, ok := obj[key]; ok {
					known = true
					break
				}
			}
			if known {
				var doc struct {
					Password   string `json:"password"`
					PrivateKey string `json:"private_key"`
					Passphrase string `json:"passphrase"`
					Token      string `json:"token"`
					Kubeconfig string `json:"kubeconfig"`
				}
				if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
					return SecretMaterial{}, fmt.Errorf("%w: 密钥 JSON 格式无效", ErrSecretUnavailable)
				}
				m := SecretMaterial{
					Password: doc.Password, PrivateKey: []byte(doc.PrivateKey),
					Passphrase: doc.Passphrase, Token: doc.Token,
					Kubeconfig: []byte(doc.Kubeconfig),
				}
				if m.Empty() {
					return SecretMaterial{}, fmt.Errorf("%w: 密钥内容为空", ErrSecretUnavailable)
				}
				return m, nil
			}
			if _, hasVersion := obj["apiVersion"]; hasVersion {
				if _, hasClusters := obj["clusters"]; hasClusters {
					return SecretMaterial{Kubeconfig: []byte(raw)}, nil
				}
			}
		}
	}
	if strings.Contains(trimmed, "apiVersion:") && strings.Contains(trimmed, "clusters:") {
		return SecretMaterial{Kubeconfig: []byte(raw)}, nil
	}
	if strings.Contains(trimmed, "-----BEGIN") && strings.Contains(trimmed, "PRIVATE KEY-----") {
		// Preserve the key's trailing newline when present; PEM parsers accept both.
		return SecretMaterial{PrivateKey: []byte(trimmed + "\n")}, nil
	}
	return SecretMaterial{Password: trimmed}, nil
}
