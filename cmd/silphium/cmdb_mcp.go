package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/eomecon/silphium/internal/service"
)

const (
	cmdbMCPServerName    = "silphium-cmdb"
	cmdbMCPServerVersion = "0.1.0"
)

const cmdbMCPInstructions = "Silphium CMDB（只读）。先用 cmdb_search 按服务名 / 环境 / 标签 / 负责人定位 CI，再用 cmdb_context 一次性拿到邻居、绑定的 access target 摘要与文档；拿到 target key 后再调用 access_exec。不要凭猜测拼 target key；CMDB 不返回任何凭据。"

// cmdbMCPTools is the read-only tool set (R10): no write tool is exposed.
func cmdbMCPTools() []map[string]any {
	return []map[string]any{
		opsMCPTool("cmdb_search", "按关键字 / 类型 / 项目 / 环境 / 负责人 / 标签搜索配置项（CI）。q 子串匹配 key、name、owner、project；默认只返回 active，status=all 包含 retired。", map[string]any{
			"q":       map[string]any{"type": "string", "description": "关键字（key / name / owner / project 的子串）"},
			"type":    map[string]any{"type": "string", "description": "CI 类型：service|host|database|kube_cluster|kube_namespace|workload|domain"},
			"project": map[string]any{"type": "string", "description": "project 精确匹配"},
			"env":     map[string]any{"type": "string", "description": "env 精确匹配"},
			"owner":   map[string]any{"type": "string", "description": "owner 精确匹配"},
			"label":   map[string]any{"type": "string", "description": "标签过滤，k:v 形式，例如 tier:core"},
			"status":  map[string]any{"type": "string", "enum": []string{"active", "retired", "all"}, "description": "默认 active"},
			"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "description": "默认 20，最大 100"},
		}, nil),
		opsMCPTool("cmdb_get", "查看一个配置项（CI）的完整字段及其绑定列表（access target / 文档的 ref_kind、ref_key、role）；不含邻居与文档正文。", map[string]any{
			"key": map[string]any{"type": "string", "description": "CI key，例如 service:payment-api"},
		}, []string{"key"}),
		opsMCPTool("cmdb_neighbors", "查看一个 CI 的拓扑邻居（有向边双向都算邻居，depth 1 或 2，节点上限 200、边上限 500，超出时 truncated=true）。", map[string]any{
			"key":   map[string]any{"type": "string", "description": "CI key"},
			"depth": map[string]any{"type": "integer", "enum": []int{1, 2}, "description": "跳数，默认 1"},
			"rel":   map[string]any{"type": "string", "description": "关系谓词过滤：runs_on|connects_to|depends_on|member_of|exposes"},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "description": "节点上限，默认 200"},
		}, []string{"key"}),
		opsMCPTool("cmdb_context", "一次性拿到一个 CI 的上下文包：CI 摘要、1 跳邻居、绑定的 access target 摘要（不含任何凭据）、关联文档标题、最近 10 条事件。排查前优先调用它。", map[string]any{
			"key": map[string]any{"type": "string", "description": "CI key"},
		}, []string{"key"}),
	}
}

func cmdbMCPQueryString(args map[string]any, key string) (string, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("%s 必须是字符串", key)
	}
	return s, true, nil
}

func cmdbMCPQueryInt(args map[string]any, key string) (int, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, false, nil
	}
	switch v := raw.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, false, fmt.Errorf("%s 必须是整数", key)
		}
		return int(v), true, nil
	case int:
		return v, true, nil
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false, fmt.Errorf("%s 必须是整数", key)
		}
		return int(n), true, nil
	default:
		return 0, false, fmt.Errorf("%s 必须是整数", key)
	}
}

func callCMDBMCPTool(ctx context.Context, client *accessGatewayClient, name string, args map[string]any) ([]byte, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "cmdb_search":
		if err := opsMCPAllowedArgs(args, "q", "type", "project", "env", "owner", "label", "status", "limit"); err != nil {
			return nil, err
		}
		q := url.Values{}
		for _, k := range []string{"q", "type", "project", "env", "owner", "label", "status"} {
			v, present, err := cmdbMCPQueryString(args, k)
			if err != nil {
				return nil, err
			}
			if present && strings.TrimSpace(v) != "" {
				q.Set(k, v)
			}
		}
		if n, present, err := cmdbMCPQueryInt(args, "limit"); err != nil {
			return nil, err
		} else if present {
			if n < 1 || n > 100 {
				return nil, fmt.Errorf("limit 必须在 1–100 之间")
			}
			q.Set("limit", strconv.Itoa(n))
		}
		data, err := client.do(ctx, http.MethodGet, "/api/cmdb/cis", q, nil)
		return data, formatAccessMCPError(err)
	case "cmdb_get":
		if err := opsMCPAllowedArgs(args, "key"); err != nil {
			return nil, err
		}
		key, err := opsMCPRequiredString(args, "key")
		if err != nil {
			return nil, err
		}
		data, err := client.do(ctx, http.MethodGet, "/api/cmdb/cis/"+url.PathEscape(key), nil, nil)
		return data, formatAccessMCPError(err)
	case "cmdb_neighbors":
		if err := opsMCPAllowedArgs(args, "key", "depth", "rel", "limit"); err != nil {
			return nil, err
		}
		key, err := opsMCPRequiredString(args, "key")
		if err != nil {
			return nil, err
		}
		q := url.Values{}
		if n, present, err := cmdbMCPQueryInt(args, "depth"); err != nil {
			return nil, err
		} else if present {
			if n != 1 && n != 2 {
				return nil, fmt.Errorf("depth 只能是 1 或 2")
			}
			q.Set("depth", strconv.Itoa(n))
		}
		if rel, present, err := cmdbMCPQueryString(args, "rel"); err != nil {
			return nil, err
		} else if present && strings.TrimSpace(rel) != "" {
			q.Set("rel", rel)
		}
		if n, present, err := cmdbMCPQueryInt(args, "limit"); err != nil {
			return nil, err
		} else if present {
			if n < 1 || n > 200 {
				return nil, fmt.Errorf("limit 必须在 1–200 之间")
			}
			q.Set("limit", strconv.Itoa(n))
		}
		data, err := client.do(ctx, http.MethodGet, "/api/cmdb/cis/"+url.PathEscape(key)+"/neighbors", q, nil)
		return data, formatAccessMCPError(err)
	case "cmdb_context":
		if err := opsMCPAllowedArgs(args, "key"); err != nil {
			return nil, err
		}
		key, err := opsMCPRequiredString(args, "key")
		if err != nil {
			return nil, err
		}
		data, err := client.do(ctx, http.MethodGet, "/api/cmdb/cis/"+url.PathEscape(key)+"/context", nil, nil)
		return data, formatAccessMCPError(err)
	default:
		return nil, fmt.Errorf("未知 cmdb 工具: %s", name)
	}
}

func cmdbMCPInitializeResult(params json.RawMessage) map[string]any {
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
		"serverInfo":   map[string]any{"name": cmdbMCPServerName, "version": cmdbMCPServerVersion},
		"instructions": cmdbMCPInstructions,
	}
}

func handleCMDBMCPLine(ctx context.Context, client *accessGatewayClient, line string) (opsMCPResponse, bool) {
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
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: cmdbMCPInitializeResult(req.Params)}, true
	case "ping":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": cmdbMCPTools()}}, true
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
			return opsMCPErrorResponse(req.ID, opsMCPCodeInternal, "cmdb gateway client is not configured"), true
		}
		data, err := callCMDBMCPTool(ctx, client, name, params.Arguments)
		if err != nil {
			return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
				"isError": true,
			}}, true
		}
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(bytes.TrimSpace(data))}},
			"isError": false,
		}}, true
	default:
		return opsMCPErrorResponse(req.ID, opsMCPCodeMethodNotFound, "method not found: "+req.Method), true
	}
}

func serveCMDBMCP(ctx context.Context, client *accessGatewayClient, in io.Reader, out io.Writer) error {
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
			resp, respond := handleCMDBMCPLine(ctx, client, line)
			if !respond {
				continue
			}
			if err := write(resp); err != nil {
				return err
			}
		}
	}
}

func runCMDBMCP(args []string) error {
	fs := newFlagSet("mcp cmdb")
	gatewayURL := fs.String("gateway", "", "Gateway 地址，默认使用配置")
	if err := parseSkillArgs(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("未知参数: %s", strings.Join(fs.Args(), " "))
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	base := strings.TrimSpace(*gatewayURL)
	if base == "" {
		base = cfg.Gateway.BaseURL()
	}
	client := newAccessGatewayClientForConfig(accessTraceFromEnv(), base, cfg.Gateway.Token)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serveCMDBMCP(ctx, client, os.Stdin, os.Stdout); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}
