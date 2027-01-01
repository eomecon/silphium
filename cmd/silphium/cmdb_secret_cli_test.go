package main

import (
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestCMDBSecretCLI(t *testing.T) {
	calls, _ := setupCMDBFakeGateway(t, func(r *http.Request) (int, string) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/cmdb/cis/service:pay/secrets":
			return 200, `{"secret":{"name":"db_password","kind":"password","fingerprint":"0123456789abcdef","rev":1}}`
		case r.Method == http.MethodGet && r.URL.Path == "/api/cmdb/cis/service:pay/secrets":
			return 200, `{"items":[{"name":"db_password","kind":"password","fingerprint":"0123456789abcdef","rev":2,"updated_by":"alice","updated_at":"2027-01-01T00:00:00Z"}]}`
		case r.Method == http.MethodDelete && r.URL.Path == "/api/cmdb/cis/service:pay/secrets/db_password":
			return 200, `{"deleted":true}`
		default:
			return 500, `{"error":"unexpected ` + r.Method + ` ` + r.URL.Path + `"}`
		}
	})

	// set --from-stdin: the value goes to the gateway body only; the receipt
	// prints fingerprint + rev and never the plaintext.
	const plain = "p@ssw0rd-from-stdin"
	oldStdin := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.WriteString(plain + "\n")
	_ = w.Close()
	os.Stdin = r
	out, err := captureStdout(t, func() error {
		return runCMDB([]string{"secret", "set", "service:pay", "db_password", "--kind", "password", "--from-stdin"})
	})
	os.Stdin = oldStdin
	_ = r.Close()
	if err != nil {
		t.Fatalf("secret set: %v", err)
	}
	if strings.Contains(out, plain) {
		t.Errorf("stdout echoed the plaintext: %q", out)
	}
	if !strings.Contains(out, "指纹=0123456789abcdef") || !strings.Contains(out, "rev=1") {
		t.Errorf("receipt = %q", out)
	}
	last := (*calls)[len(*calls)-1]
	if last.Method != http.MethodPost || last.Path != "/api/cmdb/cis/service:pay/secrets" {
		t.Fatalf("set call = %+v", last)
	}
	body := decodeCLIBody(t, last.Body)
	if body["name"] != "db_password" || body["kind"] != "password" || body["value"] != plain {
		t.Errorf("set body = %v", body)
	}

	// ls: metadata table only.
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"secret", "ls", "service:pay"})
	})
	if err != nil {
		t.Fatalf("secret ls: %v", err)
	}
	for _, want := range []string{"db_password", "password", "0123456789abcdef", "alice"} { // gitleaks:allow (fixture)
		if !strings.Contains(out, want) {
			t.Errorf("ls output missing %q: %q", want, out)
		}
	}

	// rm.
	out, err = captureStdout(t, func() error {
		return runCMDB([]string{"secret", "rm", "service:pay", "db_password"})
	})
	if err != nil {
		t.Fatalf("secret rm: %v", err)
	}
	if !strings.Contains(out, "已删除 service:pay/db_password") {
		t.Errorf("rm output = %q", out)
	}
	last = (*calls)[len(*calls)-1]
	if last.Method != http.MethodDelete || last.Path != "/api/cmdb/cis/service:pay/secrets/db_password" {
		t.Errorf("rm call = %+v", last)
	}
}

func TestCMDBSecretSetRefusesNonTerminalWithoutStdinFlag(t *testing.T) {
	calls, _ := setupCMDBFakeGateway(t, func(r *http.Request) (int, string) {
		return 500, `{"error":"should not be called"}`
	})
	oldStdin := os.Stdin
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = f
	defer func() {
		os.Stdin = oldStdin
		_ = f.Close()
	}()
	err = runCMDB([]string{"secret", "set", "service:pay", "db_password"})
	if err == nil || !strings.Contains(err.Error(), "交互式终端") {
		t.Fatalf("err = %v", err)
	}
	if len(*calls) != 0 {
		t.Errorf("gateway was called: %+v", *calls)
	}
	// An explicit value flag is rejected by the flag set (unknown flag).
	if err := runCMDB([]string{"secret", "set", "service:pay", "db_password", "--value", "hunter2"}); err == nil {
		t.Errorf("--value flag was accepted")
	}
	if len(*calls) != 0 {
		t.Errorf("gateway was called with --value: %+v", *calls)
	}
}
