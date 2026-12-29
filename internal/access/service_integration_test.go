package access

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

func openAccessIntegration(t *testing.T) (*Store, *Service, string) {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过 access 集成测试（需要真库）")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_access_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })

	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("读取迁移失败: %v", err)
	}
	for _, m := range migrations {
		for i, stmt := range store.SplitStatements(m.SQL) {
			upper := strings.ToUpper(strings.TrimSpace(stmt))
			if strings.HasPrefix(upper, "USE ") {
				continue
			}
			qs := []surrealdb.QueryStmt{{SQL: stmt}}
			if err := store.QueryRaw(ctx, db, &qs); err != nil {
				t.Fatalf("应用迁移 %s 第 %d 条失败: %v", m.Name, i+1, err)
			}
		}
	}
	wipeAccessTestTables(t, db)
	t.Cleanup(func() { wipeAccessTestTables(t, db) })

	key := testMasterKey(t)
	t.Setenv(MasterKeyEnv, base64.StdEncoding.EncodeToString(key))
	st := NewStore(db)
	svc, err := NewService(st, ServiceOptions{DataDir: t.TempDir(), ModelOutputLimit: 4096, RecordingLimit: 64 * 1024})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return st, svc, fmt.Sprintf("acc_%d_", time.Now().UnixNano())
}

func envOrTest(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func wipeAccessTestTables(t *testing.T, db *store.Store) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tables := []string{
		"access_event", "access_recording", "access_host_key", "access_ticket",
		"access_session", "access_grant", "access_account", "access_target", "access_gateway",
	}
	for _, table := range tables {
		qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			t.Logf("清理 %s 失败: %v", table, err)
		}
	}
}

func TestAccessServiceEndToEndSSH(t *testing.T) {
	st, svc, prefix := openAccessIntegration(t)
	ctx := context.Background()
	const password = "s3cr3t-access-pw"
	t.Setenv("SILPHIUM_ACCESS_TEST_PASSWORD", password)

	server := startTestSSHServer(t, password)
	targetKey := prefix + "web"
	accountKey := prefix + "tester"
	target, err := svc.PutTarget(ctx, Target{
		Key: targetKey, Kind: TargetKindSSH, Name: "test ssh", Address: server.host,
		Port: server.port, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	account, err := svc.PutAccount(ctx, Account{
		Key: accountKey, TargetKey: target.Key, AuthType: AuthPassword,
		Username: "tester", SecretRef: "env://SILPHIUM_ACCESS_TEST_PASSWORD", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "read", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectRead, ArgvAllow: [][]string{{"sh", "-c"}}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant read: %v", err)
	}

	trace := TraceContext{
		Actor: "mcp-test", SessionID: "trace-session-1", TurnID: "trace-turn-1",
		RunID: "trace-run-1", StepID: "trace-step-1", ProfileKey: "test-profile",
	}
	req := ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Effect: EffectRead,
		Argv: []string{"sh", "-c", `printf "out:$SILPHIUM_ACCESS_TEST_PASSWORD"; printf "err:$SILPHIUM_ACCESS_TEST_PASSWORD" >&2`},
	}

	// First call must fail closed on an unknown host key and leave an auditable session.
	first, err := svc.Exec(ctx, trace, req)
	if !errors.Is(err, ErrHostKeyUntrusted) {
		t.Fatalf("first exec err = %v, want ErrHostKeyUntrusted", err)
	}
	if first.Session.Key == "" || first.Session.Status != StatusFailed || first.Session.HostKeyFingerprint == "" {
		t.Fatalf("first session = %+v", first.Session)
	}
	firstEvents, err := svc.Events(ctx, first.Session.Key)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	assertEventKinds(t, firstEvents, EventSessionCreated, EventSessionAuthorized, EventHostKeyUntrusted)
	assertNoSecret(t, password, first.Session, firstEvents)

	// Human trust is explicit and recorded on the original session.
	hk, err := svc.TrustHostKey(ctx, first.Session.Key, "cli-human")
	if err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}
	if hk.Status != HostKeyTrusted || hk.ApprovedBy != "cli-human" {
		t.Fatalf("trusted host key = %+v", hk)
	}

	// Retry succeeds, records encrypted output, and redacts the resolved secret.
	second, err := svc.Exec(ctx, trace, req)
	if err != nil {
		t.Fatalf("second exec: %v", err)
	}
	if second.Session.Status != StatusClosed || second.ExitCode != 0 {
		t.Fatalf("second session = %+v exit=%d", second.Session, second.ExitCode)
	}
	if !strings.Contains(second.Stdout, "[REDACTED]") || !strings.Contains(second.Stderr, "[REDACTED]") {
		t.Fatalf("output not redacted: stdout=%q stderr=%q", second.Stdout, second.Stderr)
	}
	if strings.Contains(second.Stdout+second.Stderr, password) {
		t.Fatal("secret leaked in model summary")
	}
	if second.Recording == nil || second.Recording.Key == "" {
		t.Fatal("missing recording metadata")
	}
	view, err := svc.Recording(ctx, second.Session.Key)
	if err != nil {
		t.Fatalf("Recording: %v", err)
	}
	if strings.Contains(view.Content, password) || !strings.Contains(view.Content, "[REDACTED]") {
		t.Fatalf("recording content not redacted")
	}
	secondEvents, err := svc.Events(ctx, second.Session.Key)
	if err != nil {
		t.Fatalf("second Events: %v", err)
	}
	assertEventKinds(t, secondEvents, EventSessionCreated, EventSessionAuthorized, EventConnected,
		EventCommandStarted, EventCommandCompleted, EventSessionClosed)
	assertNoSecret(t, password, second.Session, secondEvents)

	// A request outside the granted effect is denied without connecting.
	denied, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Effect: EffectWrite,
		Argv: []string{"sh", "-c", "rm -rf /tmp/should-not-run"},
	})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("denied exec err = %v, want ErrDenied", err)
	}
	if denied.Session.Status != StatusDenied {
		t.Fatalf("denied session = %+v", denied.Session)
	}
	deniedEvents, err := svc.Events(ctx, denied.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, deniedEvents, EventSessionCreated, EventSessionDenied)

	// Destructive operation waits for explicit human approval before connecting.
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "destructive", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectDestructive, ArgvAllow: [][]string{{"sh", "-c"}}, RequireApproval: true, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant destructive: %v", err)
	}
	type execOutcome struct {
		res ExecResult
		err error
	}
	done := make(chan execOutcome, 1)
	go func() {
		res, err := svc.Exec(ctx, trace, ExecRequest{
			TargetKey: target.Key, AccountKey: account.Key, Effect: EffectDestructive,
			Argv: []string{"sh", "-c", "printf approved"},
		})
		done <- execOutcome{res: res, err: err}
	}()
	var waiting Session
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sessions, listErr := svc.Sessions(ctx, SessionFilter{TargetKey: target.Key, Status: StatusWaitingApproval, Limit: 10})
		if listErr == nil {
			for _, s := range sessions {
				if strings.Contains(s.Command, "approved") {
					waiting = s
					break
				}
			}
		}
		if waiting.Key != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if waiting.Key == "" {
		t.Fatal("destructive session never reached waiting_approval")
	}
	if _, err := svc.Approve(ctx, waiting.Key, "cli-human", "looks good"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("approved exec err = %v", out.err)
		}
		if out.res.ExitCode != 0 || out.res.Stdout != "approved" || out.res.Session.Status != StatusClosed {
			t.Fatalf("approved result = %+v exit=%d stdout=%q", out.res.Session, out.res.ExitCode, out.res.Stdout)
		}
		events, err := svc.Events(ctx, waiting.Key)
		if err != nil {
			t.Fatal(err)
		}
		assertEventKinds(t, events, EventSessionCreated, EventApprovalRequested, EventApprovalDecided,
			EventConnected, EventCommandStarted, EventCommandCompleted, EventSessionClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("approved exec did not finish")
	}

	// Cancelling an active command records the cancellation and partial recording.
	cancelDone := make(chan execOutcome, 1)
	go func() {
		res, err := svc.Exec(ctx, trace, ExecRequest{
			TargetKey: target.Key, AccountKey: account.Key, Effect: EffectRead,
			Argv: []string{"sh", "-c", "printf before; sleep 5; printf after"},
		})
		cancelDone <- execOutcome{res: res, err: err}
	}()
	var running Session
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sessions, listErr := svc.Sessions(ctx, SessionFilter{TargetKey: target.Key, Status: StatusActive, Limit: 10})
		if listErr == nil {
			for _, s := range sessions {
				if !strings.Contains(s.Command, "before") {
					continue
				}
				events, evErr := svc.Events(ctx, s.Key)
				if evErr != nil {
					continue
				}
				for _, ev := range events {
					if ev.Kind == EventCommandStarted {
						running = s
						break
					}
				}
				if running.Key != "" {
					break
				}
			}
		}
		if running.Key != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if running.Key == "" {
		t.Fatal("command session never became active")
	}
	cancelled, err := svc.Cancel(ctx, running.Key, "cli-human", "stop test")
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if cancelled.Status != StatusCancelled {
		t.Fatalf("cancelled session = %+v", cancelled)
	}
	select {
	case out := <-cancelDone:
		if !errors.Is(out.err, ErrSessionClosed) {
			t.Fatalf("cancelled exec err = %v, want ErrSessionClosed", out.err)
		}
		if out.res.Session.Status != StatusCancelled || out.res.Recording == nil {
			t.Fatalf("cancelled result = session=%+v recording=%+v", out.res.Session, out.res.Recording)
		}
		events, err := svc.Events(ctx, running.Key)
		if err != nil {
			t.Fatal(err)
		}
		assertEventKinds(t, events, EventCommandStarted, EventSessionCancelled, EventSessionClosed)
		view, err := svc.Recording(ctx, running.Key)
		if err != nil {
			t.Fatalf("cancelled Recording: %v", err)
		}
		if !strings.Contains(view.Content, `"cancelled"`) {
			t.Fatalf("cancelled recording = %q", view.Content)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled exec did not finish")
	}

	// Startup recovery marks non-terminal sessions interrupted.
	stale, err := st.CreateSession(ctx, Session{
		TargetKey: target.Key, AccountKey: account.Key, Effect: EffectRead, Actor: "test",
	}, "test", nil)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := st.AuthorizeDirect(ctx, stale.Key, "test", prefix+"read"); err != nil {
		t.Fatalf("AuthorizeDirect: %v", err)
	}
	recovered, err := svc.Init(ctx)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if recovered < 1 {
		t.Fatalf("recovered = %d, want >= 1", recovered)
	}
	reloaded, err := svc.Session(ctx, stale.Key)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != StatusInterrupted {
		t.Fatalf("stale session status = %s, want interrupted", reloaded.Status)
	}
}

func TestAccessServiceEndToEndT8(t *testing.T) {
	st, svc, prefix := openAccessIntegration(t)
	_ = st
	ctx := context.Background()
	const gatewayPassword = "t8-gateway-pw"
	const targetPassword = "t8-target-pw"
	t.Setenv("SILPHIUM_ACCESS_T8_GW_PW", gatewayPassword)
	t.Setenv("SILPHIUM_ACCESS_T8_TARGET_PW", targetPassword)

	gatewayServer := startTestSSHServer(t, gatewayPassword)
	targetServer := startTestSSHServer(t, targetPassword)
	gatewayKey := prefix + "gw"
	targetKey := prefix + "web"
	accountKey := prefix + "tester"
	gateway, err := svc.PutGateway(ctx, Gateway{
		Key: gatewayKey, Name: "test gateway", Address: gatewayServer.host, Port: gatewayServer.port,
		Username: "tester", AuthType: AuthPassword, SecretRef: "env://SILPHIUM_ACCESS_T8_GW_PW", Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutGateway: %v", err)
	}
	target, err := svc.PutTarget(ctx, Target{
		Key: targetKey, Kind: TargetKindSSH, Name: "test ssh via gateway", Address: targetServer.host,
		Port: targetServer.port, GatewayKey: gateway.Key, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	account, err := svc.PutAccount(ctx, Account{
		Key: accountKey, TargetKey: target.Key, AuthType: AuthPassword,
		Username: "tester", SecretRef: "env://SILPHIUM_ACCESS_T8_TARGET_PW", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	for _, grant := range []Grant{
		{Key: prefix + "shell", TargetKey: target.Key, AccountKey: account.Key,
			Effect: EffectWrite, AllowShell: true, AllowPTY: true, Enabled: true},
		{Key: prefix + "sftp-read", TargetKey: target.Key, AccountKey: account.Key,
			Effect: EffectRead, AllowSFTP: true, Enabled: true},
		{Key: prefix + "sftp-write", TargetKey: target.Key, AccountKey: account.Key,
			Effect: EffectWrite, AllowSFTP: true, Enabled: true},
	} {
		if _, err := svc.PutGrant(ctx, grant, "test"); err != nil {
			t.Fatalf("PutGrant %s: %v", grant.Key, err)
		}
	}

	trace := TraceContext{Actor: "mcp-test", ProfileKey: "t8-profile"}
	shellReq := ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Effect: EffectWrite, Shell: true,
		Input: []byte("printf \"out:$SILPHIUM_ACCESS_T8_TARGET_PW\"; exit\n"),
	}
	first, err := svc.Exec(ctx, trace, shellReq)
	if !errors.Is(err, ErrHostKeyUntrusted) {
		t.Fatalf("first shell err = %v, want ErrHostKeyUntrusted", err)
	}
	if _, err := svc.TrustHostKey(ctx, first.Session.Key, "cli-human"); err != nil {
		t.Fatalf("trust gateway key: %v", err)
	}
	second, err := svc.Exec(ctx, trace, shellReq)
	if !errors.Is(err, ErrHostKeyUntrusted) {
		t.Fatalf("second shell err = %v, want target ErrHostKeyUntrusted", err)
	}
	if _, err := svc.TrustHostKey(ctx, second.Session.Key, "cli-human"); err != nil {
		t.Fatalf("trust target key: %v", err)
	}
	shellRes, err := svc.Exec(ctx, trace, shellReq)
	if err != nil {
		t.Fatalf("shell exec: %v", err)
	}
	if shellRes.Session.Status != StatusClosed || shellRes.Session.Mode != ModeShell ||
		shellRes.Session.GatewayKey != gateway.Key {
		t.Fatalf("shell session = %+v", shellRes.Session)
	}
	if strings.Contains(shellRes.Stdout, targetPassword) || !strings.Contains(shellRes.Stdout, redactedMarker) {
		t.Fatalf("shell stdout was not redacted: %q", shellRes.Stdout)
	}
	shellEvents, err := svc.Events(ctx, shellRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, shellEvents, EventConnected, EventCommandStarted, EventCommandCompleted, EventSessionClosed)
	shellRecording, err := svc.Recording(ctx, shellRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(shellRecording.Content, targetPassword) || !strings.Contains(shellRecording.Content, `"kind":"input"`) {
		t.Fatalf("shell recording = %q", shellRecording.Content)
	}

	downloadRes, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, SFTP: true, SFTPOp: "download",
		RemotePath: "/hello.txt",
	})
	if err != nil {
		t.Fatalf("sftp download: %v", err)
	}
	if downloadRes.SFTP == nil || string(downloadRes.SFTP.Content) != "hello sftp" ||
		downloadRes.Session.Mode != ModeSFTP {
		t.Fatalf("download result = %+v", downloadRes)
	}
	downloadEvents, err := svc.Events(ctx, downloadRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, downloadEvents, EventConnected, EventCommandStarted, EventFileTransferred,
		EventCommandCompleted, EventSessionClosed)

	uploadRes, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, SFTP: true, SFTPOp: "upload",
		RemotePath: "/uploaded.txt", Content: []byte("uploaded by broker"),
	})
	if err != nil {
		t.Fatalf("sftp upload: %v", err)
	}
	if uploadRes.SFTP == nil || uploadRes.Session.BytesIn != len("uploaded by broker") {
		t.Fatalf("upload result = %+v", uploadRes)
	}
	listRes, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, SFTP: true, SFTPOp: "list", RemotePath: "/",
	})
	if err != nil {
		t.Fatalf("sftp list: %v", err)
	}
	found := false
	for _, entry := range listRes.SFTP.Entries {
		if entry.Name == "uploaded.txt" {
			found = true
		}
	}
	if !found {
		t.Fatalf("list entries = %+v", listRes.SFTP.Entries)
	}
	failRes, failErr := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, SFTP: true, SFTPOp: "download",
		RemotePath: "/missing-" + targetPassword + ".txt",
	})
	if failErr == nil {
		t.Fatalf("missing sftp file unexpectedly succeeded: %+v", failRes.SFTP)
	}
	if failRes.SFTP == nil || strings.Contains(failRes.SFTP.Path, targetPassword) {
		t.Fatalf("failed sftp result = %+v", failRes.SFTP)
	}
	failEvents, err := svc.Events(ctx, failRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, failEvents, EventConnected, EventCommandStarted, EventFileTransferred, EventSessionCreated)
	assertNoSecret(t, targetPassword, failRes.Session, failEvents)
}

func assertEventKinds(t *testing.T, events []Event, want ...string) {
	t.Helper()
	seen := map[string]bool{}
	for _, ev := range events {
		seen[ev.Kind] = true
	}
	for _, kind := range want {
		if !seen[kind] {
			t.Fatalf("missing event kind %s in %+v", kind, events)
		}
	}
}

func assertNoSecret(t *testing.T, secret string, session Session, events []Event) {
	t.Helper()
	raw, err := json.Marshal(session)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("secret leaked in session: %s", raw)
	}
	for _, ev := range events {
		raw, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), secret) {
			t.Fatalf("secret leaked in event %s: %s", ev.Kind, raw)
		}
	}
}
