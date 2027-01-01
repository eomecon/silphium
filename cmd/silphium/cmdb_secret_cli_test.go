package main

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/cmdb"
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

func TestCMDBSecretInteractivePlaintextPrompts(t *testing.T) {
	// Two matching visible entries are accepted; the prompts announce plaintext
	// echo and the helper never prints the value itself.
	var prompts strings.Builder
	got, err := readCMDBSecretInteractive(strings.NewReader("hunter2\nhunter2\n"), &prompts)
	if err != nil {
		t.Fatalf("matching input rejected: %v", err)
	}
	if got != "hunter2" {
		t.Errorf("value = %q, want hunter2", got)
	}
	p := prompts.String()
	if !strings.Contains(p, "明文显示") || strings.Count(p, "请再输入一次") != 1 {
		t.Errorf("prompts = %q", p)
	}
	if strings.Contains(p, "hunter2") {
		t.Errorf("helper echoed the value itself: %q", p)
	}

	long := strings.Repeat("x", cmdb.MaxSecretValueBytes+1)
	over := strings.Repeat("y", 2*cmdb.MaxSecretValueBytes)
	cases := []struct {
		name, in, wantErr string
	}{
		{"mismatch", "hunter2\nhunter3\n", "两次输入不一致"},
		{"empty", "\n\n", "密钥值为空"},
		{"eof", "", "未读到输入"},
		{"one byte over limit", long + "\n" + long + "\n", "字节上限"},
		{"far over limit", over + "\n" + over + "\n", "字节上限"},
	}
	for _, tc := range cases {
		var out strings.Builder
		v, err := readCMDBSecretInteractive(strings.NewReader(tc.in), &out)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: value=%q err=%v, want error containing %q", tc.name, v, err, tc.wantErr)
		}
		if v != "" {
			t.Errorf("%s: rejected input returned value %q", tc.name, v)
		}
	}

	// A value of exactly the limit is accepted and keeps surrounding spaces.
	exact := strings.Repeat("z", cmdb.MaxSecretValueBytes)
	if v, err := readCMDBSecretInteractive(strings.NewReader(exact+"\n"+exact+"\n"), &strings.Builder{}); err != nil || v != exact {
		t.Errorf("exact-limit value: len=%d err=%v", len(v), err)
	}
	if v, err := readCMDBSecretInteractive(strings.NewReader(" a b \n a b \n"), &strings.Builder{}); err != nil || v != " a b " {
		t.Errorf("spaces must be kept: value=%q err=%v", v, err)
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
