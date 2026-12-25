package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// issuedTokenPrefix marks tokens issued through the device-code login flow so
// they are easy to recognise and revoke.
const issuedTokenPrefix = "sph_"

// TokenRecord is the persisted metadata of a device-issued token. Only the
// SHA-256 hash of the secret is stored; the raw token is shown to the client
// once and never persisted by the server.
type TokenRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name,omitempty"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
}

type tokenFileData struct {
	Tokens []TokenRecord `json:"tokens"`
}

// tokenStore keeps device-issued token hashes in a small JSON file. It mirrors
// the file (re-reading when its mtime/size changes) so revocations done by the
// `silphium gateway tokens revoke` CLI take effect without restarting the
// gateway.
type tokenStore struct {
	mu      sync.Mutex
	path    string
	tokens  map[string]TokenRecord // hash -> record
	modTime time.Time
	size    int64
	loaded  bool
}

func newTokenStore(path string) *tokenStore {
	return &tokenStore{
		path:   path,
		tokens: map[string]TokenRecord{},
	}
}

// reloadLocked refreshes the in-memory view from disk when the file changed.
// Callers must hold s.mu.
func (s *tokenStore) reloadLocked(force bool) {
	if s.path == "" {
		return
	}
	info, err := os.Stat(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.tokens = map[string]TokenRecord{}
			s.modTime = time.Time{}
			s.size = 0
			s.loaded = true
		}
		return
	}
	if !force && s.loaded && info.ModTime().Equal(s.modTime) && info.Size() == s.size {
		return
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	records := []TokenRecord{}
	if len(strings.TrimSpace(string(data))) > 0 {
		var doc tokenFileData
		if err := json.Unmarshal(data, &doc); err != nil {
			// A corrupt file must not silently grant access; keep whatever we
			// had before (empty on first load).
			return
		}
		records = doc.Tokens
	}
	next := make(map[string]TokenRecord, len(records))
	for _, rec := range records {
		if rec.Hash != "" {
			next[rec.Hash] = rec
		}
	}
	s.tokens = next
	s.modTime = info.ModTime()
	s.size = info.Size()
	s.loaded = true
}

// Valid reports whether raw is a currently issued device token.
func (s *tokenStore) Valid(raw string) bool {
	if raw == "" {
		return false
	}
	want := hashToken(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked(false)
	for hash := range s.tokens {
		if subtle.ConstantTimeCompare([]byte(hash), []byte(want)) == 1 {
			return true
		}
	}
	return false
}

// Issue creates a new random token, persists its hash and returns the raw
// token (only the caller sees it in plaintext).
func (s *tokenStore) Issue(name string) (string, TokenRecord, error) {
	rawBytes := make([]byte, 32)
	if _, err := rand.Read(rawBytes); err != nil {
		return "", TokenRecord{}, fmt.Errorf("generate token: %w", err)
	}
	raw := issuedTokenPrefix + base64.RawURLEncoding.EncodeToString(rawBytes)
	idBytes := make([]byte, 4)
	if _, err := rand.Read(idBytes); err != nil {
		return "", TokenRecord{}, fmt.Errorf("generate token id: %w", err)
	}
	rec := TokenRecord{
		ID:        hex.EncodeToString(idBytes),
		Name:      sanitizeTokenName(name),
		Hash:      hashToken(raw),
		CreatedAt: time.Now().UTC(),
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.reloadLocked(false)
	for idTaken(s.tokens, rec.ID) {
		if _, err := rand.Read(idBytes); err != nil {
			return "", TokenRecord{}, fmt.Errorf("generate token id: %w", err)
		}
		rec.ID = hex.EncodeToString(idBytes)
	}
	records := make([]TokenRecord, 0, len(s.tokens)+1)
	for _, existing := range s.tokens {
		records = append(records, existing)
	}
	records = append(records, rec)
	sortTokenRecords(records)
	if err := writeTokensToFile(s.path, records); err != nil {
		return "", TokenRecord{}, err
	}
	s.tokens[rec.Hash] = rec
	if info, err := os.Stat(s.path); err == nil {
		s.modTime = info.ModTime()
		s.size = info.Size()
		s.loaded = true
	}
	return raw, rec, nil
}

func idTaken(tokens map[string]TokenRecord, id string) bool {
	for _, rec := range tokens {
		if rec.ID == id {
			return true
		}
	}
	return false
}

func sanitizeTokenName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	const maxRunes = 80
	runes := []rune(name)
	if len(runes) > maxRunes {
		name = string(runes[:maxRunes])
	}
	return name
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func sortTokenRecords(records []TokenRecord) {
	sort.Slice(records, func(i, j int) bool {
		if records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].ID < records[j].ID
		}
		return records[i].CreatedAt.Before(records[j].CreatedAt)
	})
}

func loadTokensFromFile(path string) ([]TokenRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var doc tokenFileData
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("decode tokens file %s: %w", path, err)
	}
	sortTokenRecords(doc.Tokens)
	return doc.Tokens, nil
}

// writeTokensToFile atomically replaces path with owner-only permissions.
func writeTokensToFile(path string, records []TokenRecord) error {
	if path == "" {
		return fmt.Errorf("tokens file path is empty")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create token dir: %w", err)
	}
	out, err := json.MarshalIndent(tokenFileData{Tokens: records}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode tokens: %w", err)
	}
	out = append(out, '\n')

	tmp, err := os.CreateTemp(dir, ".tokens-*.tmp")
	if err != nil {
		return fmt.Errorf("create tokens temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("chmod tokens temp file: %w", err)
	}
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write tokens temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close tokens temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("replace tokens file: %w", err)
	}
	_ = os.Chmod(path, 0600)
	return nil
}

// ListTokens returns the device-issued token metadata stored at path.
func ListTokens(path string) ([]TokenRecord, error) {
	return loadTokensFromFile(path)
}

// RevokeToken removes the token with the given id (or unique id prefix) from
// the tokens file. It reports whether a token was removed.
func RevokeToken(path, id string) (bool, error) {
	records, err := loadTokensFromFile(path)
	if err != nil {
		return false, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false, fmt.Errorf("token id is empty")
	}
	matches := map[int]bool{}
	for i, rec := range records {
		if rec.ID == id {
			matches = map[int]bool{i: true}
			break
		}
		if strings.HasPrefix(rec.ID, id) {
			matches[i] = true
		}
	}
	if len(matches) == 0 {
		return false, nil
	}
	if len(matches) > 1 {
		return false, fmt.Errorf("ambiguous token id prefix %q", id)
	}
	keep := make([]TokenRecord, 0, len(records)-1)
	for i, rec := range records {
		if !matches[i] {
			keep = append(keep, rec)
		}
	}
	if err := writeTokensToFile(path, keep); err != nil {
		return false, err
	}
	return true, nil
}
