package access

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type testPGServer struct {
	host     string
	port     int
	password string
	ln       net.Listener
	wg       sync.WaitGroup
	mu       sync.Mutex
	queries  []string
}

func startTestPGServer(t *testing.T, password string) *testPGServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	s := &testPGServer{host: host, port: port, password: password, ln: ln}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.handle(conn)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func testPGWrite(w io.Writer, typ byte, body []byte) error {
	var header [5]byte
	header[0] = typ
	binary.BigEndian.PutUint32(header[1:], uint32(len(body)+4))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}

func testPGRead(r *bufio.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := int(binary.BigEndian.Uint32(header[1:]))
	body := make([]byte, length-4)
	if _, err := io.ReadFull(r, body); err != nil {
		return 0, nil, err
	}
	return header[0], body, nil
}

func testPGReadStartup(r io.Reader) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	length := int(binary.BigEndian.Uint32(lenBuf[:]))
	body := make([]byte, length-4)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (s *testPGServer) handle(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	if _, err := testPGReadStartup(r); err != nil {
		return
	}
	salt := []byte{1, 2, 3, 4}
	if err := testPGWrite(conn, 'R', []byte{0, 0, 0, 5, salt[0], salt[1], salt[2], salt[3]}); err != nil {
		return
	}
	typ, payload, err := testPGRead(r)
	if err != nil || typ != 'p' {
		return
	}
	if string(payload) != pgMD5Password(s.password, "appuser", salt)+"\x00" {
		msg := []byte("SFATAL\x00C28P01\x00Mpassword authentication failed\x00\x00")
		_ = testPGWrite(conn, 'E', msg)
		return
	}
	if err := testPGWrite(conn, 'R', []byte{0, 0, 0, 0}); err != nil {
		return
	}
	if err := testPGWrite(conn, 'Z', []byte{'I'}); err != nil {
		return
	}
	for {
		typ, payload, err := testPGRead(r)
		if err != nil {
			return
		}
		if typ == 'X' {
			return
		}
		if typ != 'Q' {
			continue
		}
		query := strings.TrimSuffix(string(payload), "\x00")
		s.mu.Lock()
		s.queries = append(s.queries, query)
		s.mu.Unlock()
		upper := strings.ToUpper(strings.TrimSpace(query))
		switch {
		case strings.HasPrefix(upper, "SELECT"):
			if err := testPGWrite(conn, 'T', pgTestRowDescription("secret")); err != nil {
				return
			}
			if err := testPGWrite(conn, 'D', pgTestDataRow("leak:"+s.password)); err != nil {
				return
			}
			if err := testPGWrite(conn, 'C', []byte("SELECT 1\x00")); err != nil {
				return
			}
		case strings.HasPrefix(upper, "DROP"):
			if err := testPGWrite(conn, 'C', []byte("DROP TABLE\x00")); err != nil {
				return
			}
		default:
			if err := testPGWrite(conn, 'C', []byte("OK\x00")); err != nil {
				return
			}
		}
		if err := testPGWrite(conn, 'Z', []byte{'I'}); err != nil {
			return
		}
	}
}

func TestAccessServiceEndToEndT9Postgres(t *testing.T) {
	_, svc, prefix := openAccessIntegration(t)
	ctx := context.Background()
	const password = "t9-postgres-secret"
	t.Setenv("SILPHIUM_ACCESS_T9_PG_PW", password)
	server := startTestPGServer(t, password)

	target, err := svc.PutTarget(ctx, Target{
		Key: prefix + "pg", Kind: TargetKindDB, Engine: EnginePostgres,
		Address: server.host, Port: server.port, Database: "app", Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutTarget: %v", err)
	}
	account, err := svc.PutAccount(ctx, Account{
		Key: prefix + "dbuser", TargetKey: target.Key, AuthType: AuthDBPassword,
		Username: "appuser", SecretRef: "env://SILPHIUM_ACCESS_T9_PG_PW", Default: true, Enabled: true,
	}, "test")
	if err != nil {
		t.Fatalf("PutAccount: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "read", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectRead, QueryAllow: []string{`^select `}, QueryDeny: []string{`pg_sleep`}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant read: %v", err)
	}
	if _, err := svc.PutGrant(ctx, Grant{
		Key: prefix + "drop", TargetKey: target.Key, AccountKey: account.Key,
		Effect: EffectDestructive, QueryAllow: []string{`^drop table `}, Enabled: true,
	}, "test"); err != nil {
		t.Fatalf("PutGrant drop: %v", err)
	}

	trace := TraceContext{Actor: "mcp-test", ProfileKey: "t9-profile"}
	res, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT secret FROM secrets",
	})
	if err != nil {
		t.Fatalf("read query: %v", err)
	}
	if res.Session.Status != StatusClosed || res.Session.Protocol != ProtocolPostgres ||
		res.Session.Mode != ModeQuery || res.DB == nil {
		t.Fatalf("read session = %+v db=%+v", res.Session, res.DB)
	}
	if len(res.DB.Columns) != 1 || res.DB.Columns[0] != "secret" || res.DB.RowCount != 1 ||
		res.DB.Rows[0][0] != "leak:"+redactedMarker {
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
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT pg_sleep(1) FROM secrets",
	})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("denied query err = %v, want ErrDenied", err)
	}
	if denied.Session.Status != StatusDenied {
		t.Fatalf("denied session = %+v", denied.Session)
	}

	if _, err := svc.Exec(ctx, trace, ExecRequest{
		TargetKey: target.Key, AccountKey: account.Key, Query: "SELECT 1; DROP TABLE x",
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("multi-statement err = %v, want ErrValidation", err)
	}

	type execOutcome struct {
		res ExecResult
		err error
	}
	done := make(chan execOutcome, 1)
	go func() {
		r, e := svc.Exec(ctx, trace, ExecRequest{
			TargetKey: target.Key, AccountKey: account.Key, Query: "DROP TABLE old_logs",
		})
		done <- execOutcome{res: r, err: e}
	}()
	var waiting Session
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sessions, listErr := svc.Sessions(ctx, SessionFilter{TargetKey: target.Key, Status: StatusWaitingApproval, Limit: 10})
		if listErr == nil {
			for _, s := range sessions {
				if strings.Contains(s.Command, "DROP TABLE") {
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
		t.Fatal("destructive DB query never reached waiting_approval")
	}
	if _, err := svc.Approve(ctx, waiting.Key, "cli-human", "approved for test"); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatalf("approved drop err = %v", out.err)
		}
		if out.res.Session.Status != StatusClosed || out.res.DB == nil ||
			out.res.DB.CommandTag != "DROP TABLE" {
			t.Fatalf("approved result = session=%+v db=%+v", out.res.Session, out.res.DB)
		}
		dropEvents, err := svc.Events(ctx, waiting.Key)
		if err != nil {
			t.Fatal(err)
		}
		assertEventKinds(t, dropEvents, EventApprovalRequested, EventApprovalDecided,
			EventConnected, EventCommandStarted, EventQueryExecuted, EventCommandCompleted, EventSessionClosed)
	case <-time.After(5 * time.Second):
		t.Fatal("approved DB query did not finish")
	}
}
