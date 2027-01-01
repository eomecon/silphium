package access

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/mink"
)

func seedSQLiteDB(t *testing.T, path string, password string) {
	t.Helper()
	ctx := context.Background()
	conn, err := mink.Open(ctx, mink.Spec{Driver: "sqlite", Path: path})
	if err != nil {
		t.Fatalf("seed open: %v", err)
	}
	defer func() { _ = conn.Close() }()
	batch, err := conn.Exec(ctx, []mink.Stmt{
		{SQL: "CREATE TABLE secrets (secret TEXT)"},
		{SQL: "CREATE TABLE old_logs (id INTEGER)"},
		{SQL: "INSERT INTO secrets VALUES ('leak:" + password + "')"},
	}, mink.Opts{})
	if err != nil || !batch.Success {
		t.Fatalf("seed exec: err=%v batch=%+v", err, batch)
	}
}

func TestAccessServiceEndToEndSQLite(t *testing.T) {
	_, svc, prefix := openAccessIntegration(t)
	ctx := context.Background()
	const password = "t9-sqlite-secret"
	t.Setenv("SILPHIUM_ACCESS_T9_DB_PW", password)
	dbPath := filepath.Join(t.TempDir(), "app.db")
	seedSQLiteDB(t, dbPath, password)

	target, err := svc.PutTarget(ctx, Target{
		Key: prefix + "sqlite", Kind: TargetKindDB, Engine: EngineSQLite,
		Database: dbPath, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	if target.Port != 0 || target.Address != "" {
		t.Fatalf("sqlite target should not need address/port: %+v", target)
	}
	// Empty username and empty-password accounts are covered by
	// TestAccessServiceSQLiteEmptyPassword; here a password comes from env so
	// redaction can be observed.
	account, err := svc.PutAccount(ctx, Account{
		Key: prefix + "dbuser", TargetKey: target.Key, AuthType: AuthDBPassword,
		Username: "app", SecretRef: "env://SILPHIUM_ACCESS_T9_DB_PW", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "read", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectRead, QueryAllow: []string{`^select `}, QueryDeny: []string{`sqlite_master`}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant read: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "write", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectWrite, QueryAllow: []string{`(?s).*`}, RequireApproval: true, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant write: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "destructive", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectDestructive, QueryAllow: []string{`(?s).*`}, RequireApproval: true, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant destructive: %v", err)
	}

	trace := TraceContext{Actor: "mcp-test", ProfileKey: "t9-profile"}
	res, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT secret FROM secrets",
	})
	if err != nil {
		t.Fatalf("read query: %v", err)
	}
	if res.Session.Status != StatusClosed || res.Session.Protocol != EngineSQLite ||
		res.Session.Mode != ModeQuery || res.DB == nil {
		t.Fatalf("read session = %+v db=%+v", res.Session, res.DB)
	}
	if len(res.DB.Columns) != 1 || res.DB.Columns[0] != "secret" || res.DB.RowCount != 1 ||
		res.DB.Rows[0][0] != "leak:"+redactedMarker || res.DB.Engine != EngineSQLite {
		t.Fatalf("db result = %+v", res.DB)
	}
	if strings.Contains(res.Stdout, password) || !strings.Contains(res.Stdout, redactedMarker) {
		t.Fatalf("stdout was not redacted: %q", res.Stdout)
	}
	events, err := svc.Events(ctx, res.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, events, EventConnected, EventCommandStarted, EventQueryExecuted,
		EventCommandCompleted, EventSessionClosed)
	assertNoSecret(t, password, res.Session, events)
	view, err := svc.Recording(ctx, res.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(view.Content, password) || !strings.Contains(view.Content, "SELECT secret FROM secrets") {
		t.Fatalf("recording = %q", view.Content)
	}

	denied, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT name FROM sqlite_master",
	})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("denied query err = %v, want ErrDenied", err)
	}
	if denied.Session.Status != StatusDenied {
		t.Fatalf("denied session = %+v", denied.Session)
	}

	multi, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT 1; DELETE FROM secrets",
	})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("multi-statement err = %v, want ErrDenied", err)
	}
	if multi.Session.Status != StatusDenied {
		t.Fatalf("multi-statement session = %+v", multi.Session)
	}

	type execOutcome struct {
		res ExecResult
		err error
	}
	runApproved := func(query, match string) ExecResult {
		t.Helper()
		done := make(chan execOutcome, 1)
		go func() {
			r, e := svc.Exec(ctx, trace, ExecRequest{
				TargetKey: target.Key, AccountKey: account.Key, Query: query,
			})
			done <- execOutcome{res: r, err: e}
		}()
		var waiting Session
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			sessions, listErr := svc.Sessions(ctx, SessionFilter{TargetKey: target.Key, Status: StatusWaitingApproval, Limit: 10})
			if listErr == nil {
				for _, s := range sessions {
					if strings.Contains(s.Command, match) {
						waiting = s
						break
					}
				}
			}
			if waiting.Key != "" {
				break
			}
			select {
			case out := <-done:
				t.Fatalf("query finished before approval: err=%v session=%+v db=%+v", out.err, out.res.Session, out.res.DB)
			default:
			}
			time.Sleep(20 * time.Millisecond)
		}
		if waiting.Key == "" {
			t.Fatal("DB query never reached waiting_approval")
		}
		if _, err := svc.Approve(ctx, waiting.Key, "cli-human", "approved for test"); err != nil {
			t.Fatalf("Approve: %v", err)
		}
		select {
		case out := <-done:
			if out.err != nil {
				t.Fatalf("approved query err = %v", out.err)
			}
			if out.res.Session.Status != StatusClosed || out.res.DB == nil || out.res.DB.CommandTag != "OK" {
				t.Fatalf("approved result = session=%+v db=%+v", out.res.Session, out.res.DB)
			}
			return out.res
		case <-time.After(5 * time.Second):
			t.Fatal("approved DB query did not finish")
			return ExecResult{}
		}
	}

	writeRes := runApproved("UPDATE secrets SET secret = 'changed' WHERE secret LIKE 'leak:%'", "UPDATE secrets")
	if writeRes.DB.AffectedRows != 1 {
		t.Fatalf("update result = %+v", writeRes.DB)
	}
	dropRes := runApproved("DROP TABLE old_logs", "DROP TABLE old_logs")
	dropEvents, err := svc.Events(ctx, dropRes.Session.Key)
	if err != nil {
		t.Fatal(err)
	}
	assertEventKinds(t, dropEvents, EventApprovalRequested, EventApprovalDecided,
		EventConnected, EventCommandStarted, EventQueryExecuted, EventCommandCompleted, EventSessionClosed)
}

func TestAccessServiceSQLiteEmptyPassword(t *testing.T) {
	_, svc, prefix := openAccessIntegration(t)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "empty.db")
	seedSQLiteDB(t, dbPath, "seed-only")

	target, err := svc.PutTarget(ctx, Target{
		Key: prefix + "lite", Kind: TargetKindDB, Engine: "sqlite3", Database: dbPath, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	if target.Engine != EngineSQLite {
		t.Fatalf("engine = %q, want sqlite", target.Engine)
	}
	account, err := svc.PutAccount(ctx, Account{
		Key: prefix + "lite-default", TargetKey: target.Key, AuthType: AuthDBPassword,
		SecretRef: "", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "lite-read", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectRead, QueryAllow: []string{`(?s).*`}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant: %v", err)
	}
	res, err := svc.Exec(ctx, TraceContext{Actor: "test"}, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT count(*) AS n FROM secrets",
	})
	if err != nil {
		t.Fatalf("empty-password sqlite query: %v", err)
	}
	if res.DB == nil || res.DB.RowCount != 1 {
		t.Fatalf("db result = %+v", res.DB)
	}
}
