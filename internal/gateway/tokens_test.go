package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTokenStoreIssueListRevoke(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	store := newTokenStore(path)

	raw1, rec1, err := store.Issue("laptop")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !strings.HasPrefix(raw1, issuedTokenPrefix) || len(raw1) < 32 {
		t.Errorf("raw token = %q, want prefix and enough entropy", raw1)
	}
	if rec1.ID == "" || rec1.Name != "laptop" || rec1.Hash != hashToken(raw1) {
		t.Errorf("record = %+v", rec1)
	}
	raw2, rec2, err := store.Issue("phone\x00\n")
	if err != nil {
		t.Fatalf("Issue second: %v", err)
	}
	if rec2.ID == rec1.ID {
		t.Error("token ids collided")
	}
	if strings.ContainsAny(rec2.Name, "\x00\n") {
		t.Errorf("name not sanitized: %q", rec2.Name)
	}

	if !store.Valid(raw1) || !store.Valid(raw2) {
		t.Error("issued tokens should validate")
	}
	if store.Valid("") || store.Valid("sph_not-issued") || store.Valid("other") {
		t.Error("invalid tokens should not validate")
	}

	// File is owner-only and only stores hashes.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("mode = %o, want 0600", perm)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), raw1) || strings.Contains(string(data), raw2) {
		t.Error("tokens file contains raw token")
	}

	records, err := ListTokens(path)
	if err != nil || len(records) != 2 {
		t.Fatalf("ListTokens = %d records, err %v; want 2", len(records), err)
	}

	// A fresh store reads the persisted tokens.
	fresh := newTokenStore(path)
	if !fresh.Valid(raw1) {
		t.Error("fresh store did not load persisted token")
	}

	// Revocation through the standalone helper is visible to the running store.
	removed, err := RevokeToken(path, rec1.ID)
	if err != nil || !removed {
		t.Fatalf("RevokeToken = %v, %v", removed, err)
	}
	if store.Valid(raw1) {
		t.Error("revoked token still validates in running store")
	}
	if !store.Valid(raw2) {
		t.Error("non-revoked token stopped validating")
	}

	// Unique id prefix works; ambiguous prefix is an error.
	raw3, rec3, err := store.Issue("tablet")
	if err != nil {
		t.Fatal(err)
	}
	if !store.Valid(raw3) {
		t.Error("newly issued token after revoke should validate")
	}
	// Force a shared prefix to test ambiguity detection.
	records, _ = ListTokens(path)
	records[0].ID = "abcd1111"
	records[1].ID = "abcd2222"
	if err := writeTokensToFile(path, records); err != nil {
		t.Fatal(err)
	}
	if _, err := RevokeToken(path, "abcd"); err == nil {
		t.Error("ambiguous prefix should fail")
	}
	if removed, err := RevokeToken(path, "abcd1"); err != nil || !removed {
		t.Errorf("unique prefix revoke = %v, %v; want removed", removed, err)
	}
	if removed, err := RevokeToken(path, "ffff"); err != nil || removed {
		t.Errorf("missing id revoke = %v, %v; want false, nil", removed, err)
	}
	_ = rec3
}

func TestTokenStoreMissingAndCorruptFiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	store := newTokenStore(path)
	if store.Valid("sph_x") {
		t.Error("missing tokens file should not validate")
	}
	if records, err := ListTokens(path); err != nil || len(records) != 0 {
		t.Errorf("ListTokens missing = %v, %v; want empty", records, err)
	}
	if _, err := RevokeToken(path, "abc"); err != nil {
		t.Errorf("RevokeToken missing file: %v", err)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	if store.Valid("sph_x") {
		t.Error("corrupt tokens file should not validate")
	}
	if _, err := ListTokens(path); err == nil {
		t.Error("ListTokens on corrupt file should error")
	}
}
