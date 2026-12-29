package access

import (
	"strings"
	"testing"
)

func basePolicyInput() PolicyInput {
	return PolicyInput{
		Target: Target{Key: "web", Kind: TargetKindSSH, Address: "127.0.0.1", Port: 22, Enabled: true},
		Account: Account{Key: "root", TargetKey: "web", AuthType: AuthPassword,
			Username: "root", SecretRef: "env://TEST_SECRET", Enabled: true},
		Grants: []Grant{{
			Key: "g-read", TargetKey: "web", Effect: EffectRead,
			ArgvAllow: [][]string{{"systemctl", "status"}}, Enabled: true,
		}},
		Trace:   TraceContext{Actor: "test", ProfileKey: "prod"},
		Request: ExecRequest{TargetKey: "web", Argv: []string{"systemctl", "status", "nginx"}, Effect: EffectRead},
	}
}

func TestPolicyAllowsMatchingPrefix(t *testing.T) {
	in := basePolicyInput()
	decision := Check(in)
	if !decision.Allow || decision.RequiresApproval {
		t.Fatalf("decision = %+v, want allow without approval", decision)
	}
	if decision.GrantKey != "g-read" {
		t.Fatalf("grant = %q", decision.GrantKey)
	}
}

func TestPolicyDeniesUnmatchedByDefault(t *testing.T) {
	in := basePolicyInput()
	in.Request.Argv = []string{"systemctl", "restart", "nginx"}
	decision := Check(in)
	if decision.Allow {
		t.Fatal("unexpected allow for unmatched command")
	}
}

func TestPolicyDeniesDenyPatternAndEffectGap(t *testing.T) {
	in := basePolicyInput()
	in.Grants[0].ArgvDeny = []string{`\brestart\b`}
	in.Request.Argv = []string{"systemctl", "restart", "nginx"}
	if decision := Check(in); decision.Allow {
		t.Fatal("deny pattern should win")
	}

	in = basePolicyInput()
	in.Request.Effect = EffectWrite
	in.Request.Argv = []string{"systemctl", "status", "nginx"}
	if decision := Check(in); decision.Allow {
		t.Fatal("read grant must not allow write")
	}
}

func TestPolicyDestructiveRequiresApproval(t *testing.T) {
	in := basePolicyInput()
	in.Grants[0].Effect = EffectDestructive
	in.Request.Effect = EffectDestructive
	in.Request.Argv = []string{"systemctl", "status", "nginx"}
	decision := Check(in)
	if !decision.Allow || !decision.RequiresApproval {
		t.Fatalf("decision = %+v, want allow with approval", decision)
	}
}

func TestPolicyPrefersLeastPrivilegeGrant(t *testing.T) {
	in := basePolicyInput()
	in.Grants = append(in.Grants, Grant{
		Key: "g-destructive", TargetKey: "web", AccountKey: "root", Effect: EffectDestructive,
		ArgvAllow: [][]string{{"systemctl", "status"}}, RequireApproval: true, Enabled: true,
	})
	decision := Check(in)
	if !decision.Allow || decision.RequiresApproval || decision.GrantKey != "g-read" {
		t.Fatalf("read request should pick the read grant, got %+v", decision)
	}
	in.Request.Effect = EffectDestructive
	decision = Check(in)
	if !decision.Allow || !decision.RequiresApproval || decision.GrantKey != "g-destructive" {
		t.Fatalf("destructive request should pick the destructive grant, got %+v", decision)
	}
}

func TestPolicyProfileAndAccountScope(t *testing.T) {
	in := basePolicyInput()
	in.Grants[0].ProfileKey = "staging"
	if decision := Check(in); decision.Allow {
		t.Fatal("profile mismatch must deny")
	}
	in = basePolicyInput()
	in.Grants[0].AccountKey = "other"
	if decision := Check(in); decision.Allow {
		t.Fatal("account mismatch must deny")
	}
}

func TestPolicyInvalidDenyRegexFailsClosed(t *testing.T) {
	in := basePolicyInput()
	in.Grants[0].ArgvDeny = []string{"("}
	if decision := Check(in); decision.Allow {
		t.Fatal("invalid deny regex must fail closed")
	}
}

func TestPolicyRejectsInteractiveInFirstSlice(t *testing.T) {
	in := basePolicyInput()
	in.Request.Interactive = true
	if decision := Check(in); decision.Allow {
		t.Fatal("interactive exec is not allowed in the exec slice")
	}
}

func TestPolicyGatesShellPTYAndSFTPByGrantFlags(t *testing.T) {
	in := basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-shell", TargetKey: "web", Effect: EffectWrite,
		AllowShell: true, AllowPTY: true, AllowSFTP: true, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", Shell: true, Effect: EffectWrite}
	if decision := Check(in); !decision.Allow || decision.GrantKey != "g-shell" {
		t.Fatalf("shell with allow_shell denied: %+v", decision)
	}
	in.Request.Effect = EffectRead
	if decision := Check(in); decision.Allow {
		t.Fatal("shell must require write effect")
	}

	in = basePolicyInput()
	in.Request = ExecRequest{TargetKey: "web", Argv: []string{"systemctl", "status", "nginx"}, Interactive: true, Effect: EffectRead}
	if decision := Check(in); decision.Allow {
		t.Fatal("interactive exec must require allow_pty")
	}
	in.Grants[0].AllowPTY = true
	if decision := Check(in); !decision.Allow {
		t.Fatalf("interactive exec with allow_pty denied: %+v", decision)
	}

	in = basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-sftp-read", TargetKey: "web", Effect: EffectRead, AllowSFTP: true, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", SFTP: true, SFTPOp: "list", RemotePath: "/etc", Effect: EffectRead}
	if decision := Check(in); !decision.Allow {
		t.Fatalf("sftp list denied: %+v", decision)
	}
	in.Request.SFTPOp = "upload"
	in.Request.Effect = EffectRead
	if decision := Check(in); decision.Allow {
		t.Fatal("sftp upload must require write effect")
	}
	in.Request.Effect = EffectWrite
	if decision := Check(in); decision.Allow {
		t.Fatal("sftp upload must respect grant effect")
	}
}

func TestPolicyShellRequiresPTY(t *testing.T) {
	in := basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-shell", TargetKey: "web", Effect: EffectWrite, AllowShell: true, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", Shell: true, Effect: EffectWrite, Input: []byte("id")}
	decision := Check(in)
	if decision.Allow || decision.Reason != "授权未开启 allow_pty" {
		t.Fatalf("shell without allow_pty = %+v", decision)
	}
	in.Grants[0].AllowShell = false
	decision = Check(in)
	if decision.Allow || decision.Reason != "授权未开启 allow_shell" {
		t.Fatalf("shell without allow_shell = %+v", decision)
	}
}

func TestPolicyExecRequiresArgvAllow(t *testing.T) {
	in := basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-shell", TargetKey: "web", Effect: EffectDestructive,
		AllowShell: true, AllowPTY: true, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", Argv: []string{"cat", "/etc/shadow"}, Effect: EffectDestructive}
	decision := Check(in)
	if decision.Allow {
		t.Fatalf("shell-only grant authorized exec: %+v", decision)
	}

	in = basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-sftp", TargetKey: "web", Effect: EffectRead, AllowSFTP: true, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", Argv: []string{"id"}, Effect: EffectRead}
	decision = Check(in)
	if decision.Allow {
		t.Fatalf("sftp-only grant authorized exec: %+v", decision)
	}

	in = basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-empty", TargetKey: "web", Effect: EffectRead, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", Argv: []string{"id"}, Effect: EffectRead}
	if decision := Check(in); decision.Allow {
		t.Fatalf("exec grant with empty argv_allow authorized exec: %+v", decision)
	}
}

func TestPolicyInteractiveExecMissingPTYReason(t *testing.T) {
	in := basePolicyInput()
	in.Request.Interactive = true
	decision := Check(in)
	if decision.Allow || decision.Reason != "授权未开启 allow_pty" {
		t.Fatalf("interactive exec without allow_pty = %+v", decision)
	}
}

func TestPolicySFTPRemoveDestructiveNeedsApproval(t *testing.T) {
	in := basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-sftp-del", TargetKey: "web", Effect: EffectDestructive, AllowSFTP: true, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", SFTP: true, SFTPOp: "remove", RemotePath: "/tmp/x", Effect: EffectDestructive}
	decision := Check(in)
	if !decision.Allow || !decision.RequiresApproval {
		t.Fatalf("decision = %+v, want destructive sftp allow with approval", decision)
	}
}

func TestSummarizeOutputCapsTotal(t *testing.T) {
	out := []byte("1234567890")
	errOut := []byte("abcdefghij")
	gotOut, gotErr, outTrunc, errTrunc := summarizeOutput(out, errOut, 10)
	if len(gotOut)+len(gotErr) > 10 {
		t.Fatalf("total = %d, want <= 10", len(gotOut)+len(gotErr))
	}
	if !outTrunc || !errTrunc {
		t.Fatalf("truncation flags = %v/%v", outTrunc, errTrunc)
	}
}

func TestPolicyShellDeniesArgvDenyAndRequiresPTY(t *testing.T) {
	in := basePolicyInput()
	in.Grants = []Grant{{
		Key: "g-shell", TargetKey: "web", Effect: EffectWrite,
		AllowShell: true, AllowPTY: true, ArgvDeny: []string{`rm\s+-rf`}, Enabled: true,
	}}
	in.Request = ExecRequest{TargetKey: "web", Shell: true, Input: []byte("rm -rf /"), Effect: EffectWrite}
	decision := Check(in)
	if decision.Allow || !strings.Contains(decision.Reason, "argv_deny") {
		t.Fatalf("shell deny decision = %+v", decision)
	}
	in.Request.Input = []byte("ls -la")
	if decision := Check(in); !decision.Allow {
		t.Fatalf("safe shell denied: %+v", decision)
	}
}

func TestPolicyRejectsModeConflicts(t *testing.T) {
	cases := []ExecRequest{
		{TargetKey: "web", SFTP: true, SFTPOp: "download", RemotePath: "/tmp/x", Input: []byte("id")},
		{TargetKey: "web", Query: "SELECT 1", Content: []byte("x")},
		{TargetKey: "web", Shell: true, Input: []byte("id"), RemotePath: "/tmp/x"},
		{TargetKey: "web", Argv: []string{"id"}, Content: []byte("x")},
	}
	for _, req := range cases {
		in := basePolicyInput()
		in.Request = req
		if decision := Check(in); decision.Allow || !strings.Contains(decision.Reason, "模式冲突") {
			t.Fatalf("conflict request %+v decided %+v", req, decision)
		}
	}
}
