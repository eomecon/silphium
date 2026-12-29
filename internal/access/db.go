package access

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	dbMaxQueryBytes = 1 << 20
	dbMaxRows       = 1000
	dbMaxCellBytes  = 64 << 10
)

type dbResultLimits struct {
	MaxRows      int
	MaxBytes     int
	MaxCellBytes int
}

type dbSession interface {
	Query(query string, limits dbResultLimits) (DBResult, error)
	SetDeadline(t time.Time) error
	Close() error
}

func normalizeDBEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case EnginePostgres, "postgresql", "pg":
		return EnginePostgres
	case EngineMySQL, "mariadb":
		return EngineMySQL
	default:
		return ""
	}
}

func dbDefaultPort(engine string) int {
	switch normalizeDBEngine(engine) {
	case EnginePostgres:
		return 5432
	case EngineMySQL:
		return 3306
	default:
		return 0
	}
}

func dbProtocol(engine string) string {
	switch normalizeDBEngine(engine) {
	case EnginePostgres:
		return ProtocolPostgres
	case EngineMySQL:
		return ProtocolMySQL
	default:
		return ""
	}
}

func dbAuthPassword(authType string, material SecretMaterial) (string, error) {
	switch strings.ToLower(strings.TrimSpace(authType)) {
	case AuthDBPassword:
		if material.Password != "" {
			return material.Password, nil
		}
	case AuthDBToken:
		if material.Token != "" {
			return material.Token, nil
		}
		if material.Password != "" {
			return material.Password, nil
		}
	}
	return "", fmt.Errorf("%w: 数据库认证材料不可用", ErrSecretUnavailable)
}

func dialDBTCP(ctx context.Context, address string, timeout time.Duration) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrConnectFailed, err)
	}
	return conn, nil
}

func dialDBThroughGateway(ctx context.Context, gateway Gateway, gatewayMaterial SecretMaterial, gatewayVerifier *hostKeyVerifier, targetAddress string, timeout time.Duration) (net.Conn, func(), error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	gatewayAuth, err := sshAuthMethods(gateway.AuthType, gatewayMaterial)
	if err != nil {
		return nil, nil, err
	}
	gatewayAddress := net.JoinHostPort(gateway.Address, strconv.Itoa(gateway.Port))
	gwConn, err := dialSSHTCP(ctx, gatewayAddress, timeout)
	if err != nil {
		return nil, nil, err
	}
	gwClient, _, err := dialSSHConn(ctx, gatewayAddress, gwConn, gateway.Username, gatewayAuth, gatewayVerifier, timeout)
	if err != nil {
		return nil, nil, err
	}
	type dialOutcome struct {
		conn net.Conn
		err  error
	}
	dialCh := make(chan dialOutcome, 1)
	go func() {
		conn, dialErr := gwClient.Dial("tcp", targetAddress)
		dialCh <- dialOutcome{conn: conn, err: dialErr}
	}()
	select {
	case <-ctx.Done():
		_ = gwClient.Close()
		return nil, nil, ctx.Err()
	case out := <-dialCh:
		if out.err != nil {
			_ = gwClient.Close()
			return nil, nil, fmt.Errorf("%w: %v", ErrConnectFailed, out.err)
		}
		cleanup := func() {
			_ = out.conn.Close()
			_ = gwClient.Close()
		}
		return out.conn, cleanup, nil
	}
}

func openDBSession(ctx context.Context, target Target, username, password string, conn net.Conn, timeout time.Duration) (dbSession, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	var (
		sess dbSession
		err  error
	)
	switch normalizeDBEngine(target.Engine) {
	case EnginePostgres:
		sess, err = newPostgresSession(conn, username, password, target.Database, target.Address, target.TLS)
	case EngineMySQL:
		sess, err = newMySQLSession(conn, username, password, target.Database, target.Address, target.TLS)
	default:
		err = fmt.Errorf("%w: 不支持的数据库引擎", ErrUnsupportedProtocol)
	}
	stop()
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrConnectFailed) || errors.Is(err, ErrSecretUnavailable) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", ErrConnectFailed, sanitizeDBConnectError(err))
	}
	_ = conn.SetDeadline(time.Time{})
	return sess, nil
}

func sanitizeDBConnectError(err error) string {
	msg := err.Error()
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return msg
}

func runDBQuery(ctx context.Context, sess dbSession, query string, limits dbResultLimits) (DBResult, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = sess.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() {
		_ = sess.Close()
	})
	defer stop()
	result, err := sess.Query(query, limits)
	if err != nil && ctx.Err() != nil {
		return result, ctx.Err()
	}
	return result, err
}

func redactDBResult(res *DBResult, redactor *Redactor) {
	if res == nil || redactor == nil {
		return
	}
	res.Engine = redactor.Redact(res.Engine)
	for i := range res.Columns {
		res.Columns[i] = redactor.Redact(res.Columns[i])
	}
	for i := range res.Rows {
		for j := range res.Rows[i] {
			if s, ok := res.Rows[i][j].(string); ok {
				res.Rows[i][j] = redactor.Redact(s)
			}
		}
	}
	res.CommandTag = redactor.Redact(res.CommandTag)
}

func dbResultJSON(res *DBResult, limit int) []byte {
	if res == nil {
		return nil
	}
	if limit > 0 {
		for len(res.Rows) > 0 {
			raw, err := json.Marshal(res)
			if err != nil {
				return []byte(`{"error":"encode failed"}`)
			}
			if len(raw) <= limit {
				return raw
			}
			res.Truncated = true
			res.Rows = res.Rows[:len(res.Rows)-1]
			res.RowCount = len(res.Rows)
		}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return []byte(`{"error":"encode failed"}`)
	}
	if limit > 0 && len(raw) > limit {
		res.Rows = nil
		res.RowCount = 0
		res.Truncated = true
		raw, _ = json.Marshal(res)
		if len(raw) > limit {
			raw = []byte(`{"engine":"` + res.Engine + `","row_count":0,"truncated":true}`)
		}
	}
	return raw
}
