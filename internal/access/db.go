package access

import (
	"context"
	"encoding/json"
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

// normalizeDBEngine maps an engine name or alias to one of the eight engines
// mink can execute. It is the single place the engine set and aliases live.
func normalizeDBEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case EnginePostgres, "postgresql", "pg":
		return EnginePostgres
	case EngineMySQL, "mariadb":
		return EngineMySQL
	case EngineClickHouse:
		return EngineClickHouse
	case EngineMSSQL, "sqlserver":
		return EngineMSSQL
	case EngineSQLite, "sqlite3":
		return EngineSQLite
	case EngineSurrealDB:
		return EngineSurrealDB
	case EngineTrino:
		return EngineTrino
	case EngineRedis:
		return EngineRedis
	default:
		return ""
	}
}

// NormalizeDBEngine exposes the canonical engine name so the gateway's CMDB
// derivation uses the same engine set and aliases as access itself.
func NormalizeDBEngine(engine string) string { return normalizeDBEngine(engine) }

// DBDefaultPort exposes the per-engine default port for CMDB derivation.
func DBDefaultPort(engine string) int { return dbDefaultPort(engine) }

func dbDefaultPort(engine string) int {
	switch normalizeDBEngine(engine) {
	case EngineMySQL:
		return 3306
	case EnginePostgres:
		return 5432
	case EngineClickHouse:
		return 9000
	case EngineMSSQL:
		return 1433
	case EngineRedis:
		return 6379
	case EngineSurrealDB:
		return 8000
	case EngineTrino:
		return 8080
	default:
		return 0
	}
}

func dbProtocol(engine string) string {
	return normalizeDBEngine(engine)
}

// dbTLSMode maps the target's tls_mode (or the legacy tls bool) to a mink TLS
// mode. Unknown non-empty values fail closed to verify-full.
func dbTLSMode(target Target) string {
	switch strings.ToLower(strings.TrimSpace(target.TLSMode)) {
	case "disable", "skip-verify", "preferred", "verify-full":
		return strings.ToLower(strings.TrimSpace(target.TLSMode))
	case "":
		if target.TLS {
			return "verify-full"
		}
		return "disable"
	default:
		return "verify-full"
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
	}
	return "", fmt.Errorf("%w: 数据库认证材料不可用", ErrSecretUnavailable)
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

func sanitizeDBConnectError(err error) string {
	msg := err.Error()
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return msg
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
