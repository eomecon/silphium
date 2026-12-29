package access

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactorJSONKeysAndStandaloneBearer(t *testing.T) {
	r := NewRedactor()
	cases := []struct {
		input  string
		leaked []string
	}{
		{`{"token":"abc.def","password": "hunter2"}`, []string{"abc.def", "hunter2"}},
		{`Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig`, []string{"eyJhbGciOiJIUzI1NiJ9"}},
	}
	for _, tc := range cases {
		out := r.Redact(tc.input)
		for _, leaked := range tc.leaked {
			if strings.Contains(out, leaked) {
				t.Fatalf("Redact(%q) leaked %q: %q", tc.input, leaked, out)
			}
		}
	}
}

func TestRedactorRemovesResolvedSecretValuesAndPatterns(t *testing.T) {
	secret := "s3cr3t-value"
	r := NewRedactor(secret)
	input := strings.Join([]string{
		"password=" + secret,
		"Authorization: Bearer abc.def.ghi",
		"redis://user:pass@example.com/0",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----", // gitleaks:allow
		"curl https://x.test/?token=xyz",
		"--password topsecret",
	}, "\n")
	out := r.Redact(input)
	for _, leaked := range []string{secret, "abc.def.ghi", "user:pass", "AAAA", "token=xyz", "topsecret"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("redacted output still contains %q:\n%s", leaked, out)
		}
	}
	if !strings.Contains(out, redactedMarker) {
		t.Fatalf("redacted output missing marker:\n%s", out)
	}
}

func TestRedactBeforeTruncatingDoesNotLeavePartialSecret(t *testing.T) {
	secret := "0123456789abcdef" // gitleaks:allow
	r := NewRedactor(secret)
	redacted := r.Redact("prefix " + secret + " suffix")
	cut := redacted[:10]
	if strings.Contains(cut, secret[:4]) {
		t.Fatalf("truncated redacted string leaked a secret fragment: %q", cut)
	}
}

func TestSecretMaterialSerializationIsRedacted(t *testing.T) {
	m := SecretMaterial{Password: "pw", PrivateKey: []byte("KEY"), Passphrase: "pp"}
	if m.String() != "[REDACTED]" || m.GoString() != "[REDACTED]" {
		t.Fatalf("String/GoString = %q/%q", m.String(), m.GoString())
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `"[REDACTED]"` {
		t.Fatalf("json = %s", raw)
	}
}
