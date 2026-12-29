package access

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	recordingFileVersion = 1
	recordingAlg         = "AES-256-GCM"
	recordingWrapInfo    = "silphium-access-recording-wrap-v1"
	recordingDataInfo    = "silphium-access-recording-v1"
	recordingKeyID       = "hkdf-sha256-v1"
)

var recordingKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type Recorder struct {
	dir       string
	masterKey []byte
}

func NewRecorder(dir string, masterKey []byte) (*Recorder, error) {
	if dir == "" {
		return nil, fmt.Errorf("%w: 未配置录像目录", ErrSecretUnavailable)
	}
	if len(masterKey) != 32 {
		return nil, fmt.Errorf("%w: master key 必须是 32 字节", ErrSecretUnavailable)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: 无法解析录像目录", ErrSecretUnavailable)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("%w: 无法创建录像目录", ErrSecretUnavailable)
	}
	return &Recorder{dir: abs, masterKey: append([]byte(nil), masterKey...)}, nil
}

type recordingFile struct {
	V          int    `json:"v"`
	Alg        string `json:"alg"`
	SessionKey string `json:"session_key"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

func (r *Recorder) Write(sessionKey string, plaintext []byte, durationMS int, truncated bool) (Recording, error) {
	if !recordingKeyPattern.MatchString(sessionKey) {
		return Recording{}, fmt.Errorf("%w: session key 不合法", ErrValidation)
	}
	dataKey, err := randomBytes(32)
	if err != nil {
		return Recording{}, fmt.Errorf("生成录像密钥失败: %w", err)
	}
	payloadNonce, err := randomBytes(12)
	if err != nil {
		return Recording{}, fmt.Errorf("生成录像 nonce 失败: %w", err)
	}
	payloadBlock, err := aes.NewCipher(dataKey)
	if err != nil {
		return Recording{}, err
	}
	payloadGCM, err := cipher.NewGCM(payloadBlock)
	if err != nil {
		return Recording{}, err
	}
	ciphertext := payloadGCM.Seal(nil, payloadNonce, plaintext, []byte(recordingDataInfo+":"+sessionKey))

	wrapKey, err := hkdf.Key(sha256.New, r.masterKey, nil, recordingWrapInfo, 32)
	if err != nil {
		return Recording{}, err
	}
	wrapBlock, err := aes.NewCipher(wrapKey)
	if err != nil {
		return Recording{}, err
	}
	wrapGCM, err := cipher.NewGCM(wrapBlock)
	if err != nil {
		return Recording{}, err
	}
	wrapNonce, err := randomBytes(12)
	if err != nil {
		return Recording{}, err
	}
	wrapped := wrapGCM.Seal(nil, wrapNonce, dataKey, []byte(recordingWrapInfo+":"+sessionKey))
	wrappedBlob := append(append([]byte(nil), wrapNonce...), wrapped...)

	header := recordingFile{
		V: recordingFileVersion, Alg: recordingAlg, SessionKey: sessionKey,
		Nonce:      base64.StdEncoding.EncodeToString(payloadNonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ciphertext),
	}
	raw, err := json.Marshal(header)
	if err != nil {
		return Recording{}, err
	}
	path := filepath.Join(r.dir, sessionKey+".rec")
	if err := writeFileAtomic(path, raw, 0o600); err != nil {
		return Recording{}, fmt.Errorf("写入录像失败: %w", err)
	}
	sum := sha256.Sum256(plaintext)
	key := "rec_" + sessionKey
	return Recording{
		Key: key, SessionKey: sessionKey, Format: FormatExecJSONL, Path: path,
		SHA256: hex.EncodeToString(sum[:]), Size: len(plaintext), Encrypted: true,
		KeyID: recordingKeyID, WrappedKey: base64.StdEncoding.EncodeToString(wrappedBlob),
		DurationMS: durationMS, Truncated: truncated, CreatedAt: time.Now().UTC(),
	}, nil
}

func (r *Recorder) Read(rec Recording) ([]byte, error) {
	if !rec.Encrypted {
		return nil, errors.New("未加密录像不受支持")
	}
	if !recordingKeyPattern.MatchString(rec.SessionKey) {
		return nil, fmt.Errorf("%w: session key 不合法", ErrValidation)
	}
	path := rec.Path
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.dir, path)
	}
	rel, err := filepath.Rel(r.dir, path)
	if err != nil || rel == ".." || len(rel) >= 3 && rel[:3] == ".."+string(filepath.Separator) {
		return nil, fmt.Errorf("%w: 录像路径越界", ErrValidation)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取录像失败: %w", err)
	}
	var header recordingFile
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, errors.New("录像文件格式无效")
	}
	if header.V != recordingFileVersion || header.Alg != recordingAlg || header.SessionKey != rec.SessionKey {
		return nil, errors.New("录像文件头不匹配")
	}
	payloadNonce, err := base64.StdEncoding.DecodeString(header.Nonce)
	if err != nil {
		return nil, errors.New("录像 nonce 无效")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(header.Ciphertext)
	if err != nil {
		return nil, errors.New("录像密文无效")
	}
	wrappedBlob, err := base64.StdEncoding.DecodeString(rec.WrappedKey)
	if err != nil || len(wrappedBlob) <= 12 {
		return nil, errors.New("录像封装密钥无效")
	}
	wrapNonce, wrapped := wrappedBlob[:12], wrappedBlob[12:]
	wrapKey, err := hkdf.Key(sha256.New, r.masterKey, nil, recordingWrapInfo, 32)
	if err != nil {
		return nil, err
	}
	wrapBlock, err := aes.NewCipher(wrapKey)
	if err != nil {
		return nil, err
	}
	wrapGCM, err := cipher.NewGCM(wrapBlock)
	if err != nil {
		return nil, err
	}
	dataKey, err := wrapGCM.Open(nil, wrapNonce, wrapped, []byte(recordingWrapInfo+":"+rec.SessionKey))
	if err != nil || len(dataKey) != 32 {
		return nil, errors.New("录像封装密钥无法解开")
	}
	payloadBlock, err := aes.NewCipher(dataKey)
	if err != nil {
		return nil, err
	}
	payloadGCM, err := cipher.NewGCM(payloadBlock)
	if err != nil {
		return nil, err
	}
	plaintext, err := payloadGCM.Open(nil, payloadNonce, ciphertext, []byte(recordingDataInfo+":"+rec.SessionKey))
	if err != nil {
		return nil, errors.New("录像解密失败")
	}
	if rec.SHA256 == "" || rec.Size < 0 {
		return nil, errors.New("录像元数据不完整")
	}
	sum := sha256.Sum256(plaintext)
	if hex.EncodeToString(sum[:]) != rec.SHA256 {
		return nil, errors.New("录像校验和不匹配")
	}
	if len(plaintext) != rec.Size {
		return nil, errors.New("录像长度不匹配")
	}
	return plaintext, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
