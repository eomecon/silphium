package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/eomecon/silphium/internal/dbtool"
)

const (
	dbMCPServerName    = "silphium-db"
	dbMCPServerVersion = "0.1.0"
)

const dbMCPInstructions = "Silphium DB. Use db_list to see CMDB database CIs (only ready=true ones are usable), then db_query with ci and one statement. Read-only statements run directly; writes, destructive statements and anything unclassifiable block in waiting_approval (up to 5 minutes) until a human approves at /ui/access or with `silphium access approve <session_key>`. Tell the user the ci and statement before a write, and do not call db_query again while waiting: approval tools are not exposed here. Multiple statements are denied; results are capped (1000 rows, 64 KiB per cell) and flagged truncated=true."

func dbMCPTools() []map[string]any {
	return []map[string]any{
		opsMCPTool("db_list", "列出 CMDB 的 database CI：引擎、目标地址、库名、用户名、是否配置了密钥密码、是否就绪（ready）。不返回任何密码。", map[string]any{
			"q":      map[string]any{"type": "string", "description": "对 CI key / 名称 / 引擎做小写子串过滤"},
			"status": map[string]any{"type": "string", "enum": []string{"active", "retired", "all"}, "description": "缺省 active"},
			"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "缺省 50，最大 200"},
		}, nil),
		opsMCPTool("db_query", "按 CMDB database CI 执行一条语句并返回结构化结果（columns/rows/row_count/affected_rows/truncated）。只读语句直接执行；写、破坏或无法判定的语句会阻塞等待人工在 /ui/access 或 `silphium access approve <session_key>` 批准（最长 5 分钟），等待期间不要重复调用。", map[string]any{
			"ci":          map[string]any{"type": "string", "description": "CMDB database CI key，例如 db:orders-prod"},
			"sql":         map[string]any{"type": "string", "description": "恰好一条语句"},
			"timeout_sec": map[string]any{"type": "integer", "minimum": 1, "maximum": 3600, "description": "执行超时秒数（不含审批等待）"},
		}, []string{"ci", "sql"}),
	}
}

func dbMCPInitializeResult(params json.RawMessage) map[string]any {
	version := opsMCPProtocolVersion
	if len(params) > 0 {
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if err := json.Unmarshal(params, &p); err == nil && strings.TrimSpace(p.ProtocolVersion) != "" {
			version = strings.TrimSpace(p.ProtocolVersion)
		}
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo":   map[string]any{"name": dbMCPServerName, "version": dbMCPServerVersion},
		"instructions": dbMCPInstructions,
	}
}

func handleDBMCPLine(ctx context.Context, client *dbtool.Client, line string) (opsMCPResponse, bool) {
	var req opsMCPRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return opsMCPErrorResponse(nil, opsMCPCodeParse, "invalid JSON: "+err.Error()), true
	}
	if len(req.ID) == 0 {
		return opsMCPResponse{}, false
	}
	if strings.TrimSpace(req.Method) == "" {
		return opsMCPErrorResponse(req.ID, opsMCPCodeInvalidRequest, "missing method"), true
	}
	switch req.Method {
	case "initialize":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: dbMCPInitializeResult(req.Params)}, true
	case "ping":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": dbMCPTools()}}, true
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return opsMCPErrorResponse(req.ID, opsMCPCodeInvalidParams, "invalid params: "+err.Error()), true
			}
		}
		name := strings.TrimSpace(params.Name)
		if name == "" {
			return opsMCPErrorResponse(req.ID, opsMCPCodeInvalidParams, "missing tool name"), true
		}
		if client == nil {
			return opsMCPErrorResponse(req.ID, opsMCPCodeInternal, "db gateway client is not configured"), true
		}
		data, err := callDBMCPTool(ctx, client, name, params.Arguments)
		if err != nil {
			return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
				"isError": true,
			}}, true
		}
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": strings.TrimSpace(string(data))}},
			"isError": false,
		}}, true
	default:
		return opsMCPErrorResponse(req.ID, opsMCPCodeMethodNotFound, "method not found: "+req.Method), true
	}
}

func callDBMCPTool(ctx context.Context, client *dbtool.Client, name string, args map[string]any) ([]byte, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "db_list":
		if err := opsMCPAllowedArgs(args, "q", "status", "limit"); err != nil {
			return nil, err
		}
		q, _, err := opsMCPStringArg(args, "q")
		if err != nil {
			return nil, err
		}
		status, _, err := opsMCPStringArg(args, "status")
		if err != nil {
			return nil, err
		}
		status = strings.ToLower(strings.TrimSpace(status))
		switch status {
		case "", "active", "retired", "all":
		default:
			return nil, fmt.Errorf("status 必须是 active、retired 或 all")
		}
		limit, hasLimit, err := opsMCPIntArg(args, "limit")
		if err != nil {
			return nil, err
		}
		if hasLimit && (limit < 1 || limit > 200) {
			return nil, fmt.Errorf("limit 必须在 1–200 之间")
		}
		raw, _, err := client.List(ctx, q, status, limit)
		return raw, formatDBMCPError(err)
	case "db_query":
		if err := opsMCPAllowedArgs(args, "ci", "sql", "timeout_sec"); err != nil {
			return nil, err
		}
		ci, err := opsMCPRequiredString(args, "ci")
		if err != nil {
			return nil, err
		}
		sqlText, err := opsMCPRequiredString(args, "sql")
		if err != nil {
			return nil, err
		}
		timeoutSec, hasTimeout, err := opsMCPIntArg(args, "timeout_sec")
		if err != nil {
			return nil, err
		}
		if hasTimeout && (timeoutSec < 1 || timeoutSec > 3600) {
			return nil, fmt.Errorf("timeout_sec 必须在 1–3600 之间")
		}
		raw, _, err := client.Query(ctx, ci, sqlText, timeoutSec)
		return raw, formatDBMCPError(err)
	default:
		return nil, fmt.Errorf("未知 db 工具: %s", name)
	}
}

// formatDBMCPError keeps the gateway's error and kind and adds the session
// line plus a human-approval hint for the kinds that need one.
func formatDBMCPError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *dbtool.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	var b strings.Builder
	b.WriteString(apiErr.Message)
	if apiErr.Kind != "" {
		fmt.Fprintf(&b, "\nkind: %s", apiErr.Kind)
	}
	if apiErr.Session != nil && apiErr.Session.Key != "" {
		s := apiErr.Session
		fmt.Fprintf(&b, "\nsession: %s (status %s)", s.Key, s.Status)
		if s.Status == "waiting_approval" {
			fmt.Fprintf(&b, "\n需要人工批准：请在 /ui/access 批准，或运行 `silphium access approve %s`；不要重复调用 db_query。", s.Key)
		}
	}
	return errors.New(b.String())
}

func serveDBMCP(ctx context.Context, client *dbtool.Client, in io.Reader, out io.Writer) error {
	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 0, 64*1024), opsMCPMaxLineBytes)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			select {
			case lines <- line:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			scanErr <- err
		}
	}()

	write := func(resp opsMCPResponse) error {
		data, err := opsMCPMarshal(resp)
		if err != nil {
			return fmt.Errorf("编码 MCP 响应失败: %w", err)
		}
		if _, err := out.Write(append(data, '\n')); err != nil {
			return fmt.Errorf("写入 MCP 响应失败: %w", err)
		}
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-scanErr:
			return fmt.Errorf("读取 MCP 输入失败: %w", err)
		case line, ok := <-lines:
			if !ok {
				return nil
			}
			resp, respond := handleDBMCPLine(ctx, client, line)
			if !respond {
				continue
			}
			if err := write(resp); err != nil {
				return err
			}
		}
	}
}

func runDBMCP(args []string) error {
	fs := newFlagSet("mcp db")
	gatewayURL := fs.String("gateway", "", "Gateway 地址，默认使用配置")
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
	}
	client, err := dbtool.NewGatewayClient(*gatewayURL, dbtool.TraceFromEnv(dbtool.ActorMCP))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serveDBMCP(ctx, client, os.Stdin, os.Stdout); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}
