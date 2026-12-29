package access

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecorderRoundTripAndTamperDetection(t *testing.T) {
	key := testMasterKey(t)
	dir := t.TempDir()
	rec, err := NewRecorder(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte("{\"kind\":\"meta\"}\n{\"kind\":\"exit\",\"exit_code\":0}\n")
	meta, err := rec.Write("as_test_session", plaintext, 12, false)
	if err != nil {
		t.Fatal(err)
	}
	if !meta.Encrypted || meta.SHA256 == "" || meta.Size != len(plaintext) {
		t.Fatalf("meta = %+v", meta)
	}
	raw, err := os.ReadFile(meta.Path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("meta")) {
		t.Fatal("recording file contains plaintext")
	}
	info, err := os.Stat(meta.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("recording mode = %o, want 600", info.Mode().Perm())
	}
	got, err := rec.Read(meta)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("plaintext mismatch: %q", got)
	}

	bad := meta
	bad.SHA256 = strings.Repeat("0", 64)
	if _, err := rec.Read(bad); err == nil {
		t.Fatal("tampered hash should fail")
	}
	bad = meta
	bad.SHA256 = ""
	if _, err := rec.Read(bad); err == nil {
		t.Fatal("missing hash should fail")
	}
	bad = meta
	bad.Size = meta.Size + 1
	if _, err := rec.Read(bad); err == nil {
		t.Fatal("tampered size should fail")
	}
	bad = meta
	bad.Size = 0
	if _, err := rec.Read(bad); err == nil {
		t.Fatal("zero size with non-empty plaintext should fail")
	}
	badRecorder, err := NewRecorder(dir, testMasterKey(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badRecorder.Read(meta); err == nil {
		t.Fatal("wrong master key should fail")
	}
}

func TestRecorderRejectsPathTraversalAndUnsafeKey(t *testing.T) {
	rec, err := NewRecorder(t.TempDir(), testMasterKey(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Write("../escape", []byte("x"), 1, false); err == nil {
		t.Fatal("unsafe session key should fail")
	}
	meta, err := rec.Write("as_safe", []byte("x"), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.rec")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	meta.Path = outside
	if _, err := rec.Read(meta); err == nil {
		t.Fatal("path outside recording dir should fail")
	}
}
