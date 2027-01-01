package access

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestAccessServiceCMDBSecretRef exercises the cmdb:// path end to end: the
// account secret_ref is resolved through the injected resolver for the target
// being reached, authenticates the SSH session, and is redacted like any
// other scheme. A resolver refusal (CI not linked to this target) fails
// closed before any network dial.
func TestAccessServiceCMDBSecretRef(t *testing.T) {
	_, svc, prefix := openAccessIntegration(t)
	ctx := context.Background()
	const password = "cmdb-s3cret-pw-01" // gitleaks:allow (test fixture)
	// The fake SSH server runs "sh -c" in-process, so the remote command reads
	// the printed value from this env var. Access itself resolves cmdb:// only.
	t.Setenv("SILPHIUM_ACCESS_TEST_PASSWORD", password)

	server := startTestSSHServer(t, password)
	targetKey := prefix + "web"
	accountKey := prefix + "tester"
	target, err := svc.PutTarget(ctx, Target{
		Key: targetKey, Kind: TargetKindSSH, Name: "test ssh cmdb", Address: server.host,
		Port: server.port, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	account, err := svc.PutAccount(ctx, Account{
		Key: accountKey, TargetKey: target.Key, AuthType: AuthPassword,
		Username: "tester", SecretRef: "cmdb://service:order-api/db_password", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "read", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectRead, ArgvAllow: [][]string{{"sh", "-c"}}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant: %v", err)
	}
	req := ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Effect: EffectRead,
		Argv: []string{"sh", "-c", `printf "out:$SILPHIUM_ACCESS_TEST_PASSWORD"`},
	}
	trace := TraceContext{Actor: "cmdb-test", SessionID: "cmdb-s1", TurnID: "cmdb-t1", ProfileKey: "test-profile"}

	// No resolver wired yet: fails closed.
	if _, err := svc.Exec(ctx, trace, req); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("exec without resolver err = %v, want ErrSecretUnavailable", err)
	}

	var calls [][3]string
	svc.SetCMDBSecretResolver(func(_ context.Context, ciKey, name, targetKey string) (string, error) {
		calls = append(calls, [3]string{ciKey, name, targetKey})
		if ciKey != "service:order-api" || name != "db_password" || targetKey != target.Key {
			return "", errors.New("ci 未与该 target 绑定")
		}
		return password, nil
	})

	// First call still fails on the untrusted host key, after the secret resolved.
	first, err := svc.Exec(ctx, trace, req)
	if !errors.Is(err, ErrHostKeyUntrusted) {
		t.Fatalf("first exec err = %v, want ErrHostKeyUntrusted", err)
	}
	if len(calls) != 1 || calls[0] != [3]string{"service:order-api", "db_password", target.Key} {
		t.Fatalf("resolver calls = %v", calls)
	}
	if _, err := svc.TrustHostKey(ctx, first.Session.Key, "cli-human"); err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}
	second, err := svc.Exec(ctx, trace, req)
	if err != nil {
		t.Fatalf("second exec: %v", err)
	}
	if !strings.Contains(second.Stdout, "[REDACTED]") || strings.Contains(second.Stdout, password) {
		t.Fatalf("cmdb secret not redacted: %q", second.Stdout)
	}

	// A target the resolver refuses fails closed before dialing.
	otherKey := prefix + "other"
	if _, err := svc.PutTarget(ctx, Target{
		Key: otherKey, Kind: TargetKindSSH, Name: "other ssh", Address: server.host,
		Port: server.port, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutTarget other: %v", err)
	}
	otherAccount := prefix + "other-tester"
	if _, err := svc.PutAccount(ctx, Account{
		Key: otherAccount, TargetKey: otherKey, AuthType: AuthPassword,
		Username: "tester", SecretRef: "cmdb://service:order-api/db_password", Default: true, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutAccount other: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "other-read", TargetKey: otherKey, AccountKey: otherAccount,
		Effect: EffectRead, ArgvAllow: [][]string{{"sh", "-c"}}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant other: %v", err)
	}
	if _, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: otherKey, AccountKey: otherAccount, Effect: EffectRead,
		Argv: []string{"sh", "-c", "true"},
	}); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("unlinked target exec err = %v, want ErrSecretUnavailable", err)
	}
}
