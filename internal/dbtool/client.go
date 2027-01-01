// Package dbtool is the thin client behind `silphium tool db` and
// `silphium mcp db`. It lists CMDB database CIs and executes one statement
// through the gateway's access API (/api/access/databases and
// /api/access/exec with ci); it holds no credentials and no connection logic,
// and it never offers an approve/reject tool.
package dbtool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/service"
)

const (
	// ActorCLI is the X-Silphium-Actor default for `silphium tool db`.
	ActorCLI = "silphium-db-cli"
	// ActorMCP is the X-Silphium-Actor default for `silphium mcp db`.
	ActorMCP = "silphium-db-mcp"

	actorHeader = "X-Silphium-Actor"
	traceHeader = "X-Silphium-Trace"
	tokenHeader = "X-Silphium-Token"
)

// Trace mirrors the gateway's X-Silphium-Trace payload.
type Trace struct {
	Actor     string `json:"actor,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
}

// TraceFromEnv builds the trace for a CLI or MCP invocation. An injected
// SILPHIUM_ACTOR (bot/session/turn) wins over defaultActor when it names a bot.
func TraceFromEnv(defaultActor string) Trace {
	trace := Trace{Actor: defaultActor}
	raw := strings.TrimSpace(os.Getenv(driver.ActorEnv))
	if raw == "" {
		return trace
	}
	var a driver.Actor
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return trace
	}
	if strings.TrimSpace(a.BotKey) != "" {
		trace.Actor = strings.TrimSpace(a.BotKey)
	}
	trace.SessionID = a.SessionID
	trace.TurnID = a.TurnID
	return trace
}

// APIError is a non-2xx gateway response: message, kind and optional session.
type APIError struct {
	Message string
	Kind    string
	Status  int
	Session *Session
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.Kind != "" {
		return fmt.Sprintf("%s (%s)", e.Message, e.Kind)
	}
	return e.Message
}

// DatabaseItem is one row of GET /api/access/databases.
type DatabaseItem struct {
	CIKey            string `json:"ci_key"`
	Name             string `json:"name,omitempty"`
	Engine           string `json:"engine,omitempty"`
	Target           string `json:"target"`
	Database         string `json:"database,omitempty"`
	Username         string `json:"username,omitempty"`
	SecretConfigured bool   `json:"secret_configured"`
	SecretName       string `json:"secret_name,omitempty"`
	TargetKey        string `json:"target_key"`
	Ready            bool   `json:"ready"`
	Problem          string `json:"problem,omitempty"`
}

// DatabaseList is the GET /api/access/databases response.
type DatabaseList struct {
	Items     []DatabaseItem `json:"items"`
	Truncated bool           `json:"truncated"`
}

// DBResult mirrors access.DBResult inside an ExecResult.
type DBResult struct {
	Engine       string   `json:"engine"`
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowCount     int      `json:"row_count"`
	AffectedRows int64    `json:"affected_rows,omitempty"`
	CommandTag   string   `json:"command_tag,omitempty"`
	Truncated    bool     `json:"truncated,omitempty"`
}

// Session is the subset of access.Session the thin client displays.
type Session struct {
	Key       string `json:"key"`
	Status    string `json:"status"`
	TargetKey string `json:"target_key,omitempty"`
	Effect    string `json:"effect,omitempty"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
	ErrorKind string `json:"error_kind,omitempty"`
	Error     string `json:"error,omitempty"`
}

// ExecResult is the subset of access.ExecResult the thin client displays.
type ExecResult struct {
	Session  Session   `json:"session"`
	Stdout   string    `json:"stdout,omitempty"`
	Stderr   string    `json:"stderr,omitempty"`
	ExitCode int       `json:"exit_code"`
	DB       *DBResult `json:"db,omitempty"`
}

// Client talks to the gateway's access database endpoints.
type Client struct {
	BaseURL string
	Token   string
	Trace   Trace
	HTTP    *http.Client
}

// NewClient builds a client for the given gateway base URL. HTTP has no total
// timeout because a write or destructive statement may wait up to 5 minutes
// for human approval.
func NewClient(baseURL, token string, trace Trace) *Client {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:20188"
	}
	if strings.TrimSpace(trace.Actor) == "" {
		trace.Actor = ActorCLI
	}
	return &Client{BaseURL: base, Token: token, Trace: trace, HTTP: &http.Client{Timeout: 0}}
}

// NewGatewayClient loads ~/.silphium/config.toml and builds a client. A
// non-empty gatewayURL overrides the configured address (the `--gateway` flag).
func NewGatewayClient(gatewayURL string, trace Trace) (*Client, error) {
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return nil, fmt.Errorf("加载配置失败: %w", err)
	}
	base := strings.TrimSpace(gatewayURL)
	if base == "" {
		base = cfg.Gateway.BaseURL()
	}
	return NewClient(base, cfg.Gateway.Token, trace), nil
}

// List calls GET /api/access/databases. raw is the verbatim response body.
func (c *Client) List(ctx context.Context, q, status string, limit int) (json.RawMessage, DatabaseList, error) {
	params := url.Values{}
	if strings.TrimSpace(q) != "" {
		params.Set("q", strings.TrimSpace(q))
	}
	if strings.TrimSpace(status) != "" {
		params.Set("status", strings.TrimSpace(status))
	}
	if limit > 0 {
		params.Set("limit", fmt.Sprintf("%d", limit))
	}
	raw, err := c.do(ctx, http.MethodGet, "/api/access/databases", params, nil)
	if err != nil {
		return nil, DatabaseList{}, err
	}
	var list DatabaseList
	if err := json.Unmarshal(raw, &list); err != nil {
		return raw, DatabaseList{}, fmt.Errorf("解析数据库列表失败: %w", err)
	}
	if list.Items == nil {
		list.Items = []DatabaseItem{}
	}
	return raw, list, nil
}

// Query calls POST /api/access/exec with the ci field. raw is the verbatim
// response body (the ExecResult JSON).
func (c *Client) Query(ctx context.Context, ciKey, sqlText string, timeoutSec int) (json.RawMessage, ExecResult, error) {
	body := map[string]any{"ci": strings.TrimSpace(ciKey), "query": sqlText}
	if timeoutSec > 0 {
		body["timeout_sec"] = timeoutSec
	}
	raw, err := c.do(ctx, http.MethodPost, "/api/access/exec", nil, body)
	if err != nil {
		return nil, ExecResult{}, err
	}
	var res ExecResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return raw, ExecResult{}, fmt.Errorf("解析执行结果失败: %w", err)
	}
	return raw, res, nil
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	target := c.BaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("编码请求失败: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set(tokenHeader, c.Token)
	}
	if strings.TrimSpace(c.Trace.Actor) != "" {
		req.Header.Set(actorHeader, c.Trace.Actor)
	}
	if raw, err := json.Marshal(c.Trace); err == nil {
		req.Header.Set(traceHeader, string(raw))
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 0}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var payload struct {
			Error   string   `json:"error"`
			Kind    string   `json:"kind"`
			Session *Session `json:"session"`
		}
		if json.Unmarshal(data, &payload) == nil && payload.Error != "" {
			return nil, &APIError{
				Message: payload.Error, Kind: payload.Kind,
				Status: resp.StatusCode, Session: payload.Session,
			}
		}
		msg := strings.TrimSpace(string(data))
		msg = strings.ToValidUTF8(msg, "")
		if len(msg) > 2048 {
			msg = msg[:2048] + "..."
		}
		if msg == "" {
			msg = resp.Status
		}
		return nil, &APIError{Message: msg, Status: resp.StatusCode}
	}
	return data, nil
}

// IsAPIError reports whether err is a non-2xx gateway response.
func IsAPIError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr)
}
