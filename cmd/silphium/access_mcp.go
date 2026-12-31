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
	"strings"
	"syscall"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/service"
)

const (
	accessMCPServerName    = "silphium-access"
	accessMCPServerVersion = "0.1.0"
)

const accessMCPInstructions = "Silphium Access Broker. Prefer cmdb_search / cmdb_context to locate a CI and its bound target keys instead of treating access_list_targets as the default entry point. AI sessions never hold target credentials; every SSH command, database SQL query, or Kubernetes API operation goes through access_exec and is recorded with an auditable session. List targets first, declare the narrowest effect (read/write/destructive), and pass SSH commands as an argv array (no shell), database queries as a single SQL statement in query, or Kubernetes operations as a k8s object (verb/resource/namespace/name). Host-key trust and approval are human-only: when a result says host_key_untrusted or approval is required, give the user the session_key and the next CLI command; do not try to bypass the broker."

func accessMCPTools() []map[string]any {
	return []map[string]any{
		opsMCPTool("access_list_targets", "列出已登记的访问目标（不包含任何密钥）。可按 ci（CMDB 绑定）、project、env、kind 精确过滤，q 对 key/name/address 做子串匹配；优先先 cmdb_search / cmdb_context 定位 CI 与已绑定的 target key，不要把全量列表当作默认入口。", map[string]any{
			"ci":      map[string]any{"type": "string", "description": "只列出绑定到该 CMDB CI 的 target"},
			"project": map[string]any{"type": "string", "description": "project 精确匹配"},
			"env":     map[string]any{"type": "string", "description": "env 精确匹配"},
			"kind":    map[string]any{"type": "string", "description": "ssh|db|k8s"},
			"q":       map[string]any{"type": "string", "description": "对 key / name / address 的小写子串匹配"},
		}, nil),
		opsMCPTool("access_exec", "通过 Access Broker 在目标 SSH 主机上执行非交互命令、在 DB 目标上执行单条 SQL，或在 Kubernetes 目标上执行受策略控制的 API 操作。SSH 命令以 argv 数组提交，不经本地 shell；DB SQL 以 query 字符串提交；Kubernetes 以 k8s 对象提交（verb 支持 get/list/create/update/patch/delete/logs/exec/port-forward）。每次调用生成可审计 session 并返回脱敏后的 stdout/stderr 或结构化 db/k8s 结果、exit_code、session_key 与录像元数据。", map[string]any{
			"target":  map[string]any{"type": "string", "description": "target key"},
			"account": map[string]any{"type": "string", "description": "可选 account key；省略时使用目标默认账号"},
			"argv": map[string]any{
				"type": "array", "items": map[string]any{"type": "string"},
				"description": "SSH 命令及参数数组，例如 [\"systemctl\", \"status\", \"nginx\"]；与 query 二选一",
			},
			"query": map[string]any{
				"type":        "string",
				"description": "DB 单条 SQL 查询，例如 \"SELECT id, name FROM users LIMIT 10\"；与 argv/k8s 三选一",
			},
			"k8s": map[string]any{
				"type":        "object",
				"description": "Kubernetes API 操作；与 argv/query 三选一",
				"properties": map[string]any{
					"verb":        map[string]any{"type": "string", "enum": []string{"get", "list", "create", "update", "patch", "delete", "logs", "exec", "port-forward"}},
					"resource":    map[string]any{"type": "string", "description": "资源名，如 pods、deployments、services"},
					"api_group":   map[string]any{"type": "string", "description": "API group，默认 core/v1"},
					"api_version": map[string]any{"type": "string", "description": "API version，默认 v1"},
					"namespace":   map[string]any{"type": "string", "description": "namespace，默认 default"},
					"name":        map[string]any{"type": "string", "description": "资源名"},
					"container":   map[string]any{"type": "string", "description": "exec/logs 容器名"},
					"command":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "exec command 数组"},
					"port":        map[string]any{"type": "integer", "description": "port-forward 端口"},
					"path":        map[string]any{"type": "string", "description": "port-forward HTTP 路径"},
					"patch_type":  map[string]any{"type": "string", "enum": []string{"merge", "strategic", "json"}},
					"body":        map[string]any{"type": "string", "description": "create/update/patch 的 JSON 字符串"},
				},
				"required": []string{"verb", "resource"},
			},
			"effect": map[string]any{
				"type": "string", "enum": []string{access.EffectRead, access.EffectWrite, access.EffectDestructive},
				"description": "声明操作影响级别；未授权或更高影响级别会被拒绝",
			},
			"timeout_sec": map[string]any{"type": "integer", "minimum": 1, "maximum": 3600},
		}, []string{"target"}),
		opsMCPTool("access_session_get", "查看一次访问会话的状态、trace 关联、退出码、错误与录像元数据。", map[string]any{
			"session_key": map[string]any{"type": "string"},
		}, []string{"session_key"}),
		opsMCPTool("access_session_events", "按序查看一次访问会话的审计事件（session/approval/connected/command/exit 等）。", map[string]any{
			"session_key": map[string]any{"type": "string"},
		}, []string{"session_key"}),
	}
}

func accessTraceFromEnv() access.TraceContext {
	a := actorFromEnv()
	actor := strings.TrimSpace(a.BotKey)
	if actor == "" {
		actor = "mcp"
	}
	return access.TraceContext{
		Actor: actor, SessionID: a.SessionID, TurnID: a.TurnID,
	}
}

func accessMCPStringSliceArg(args map[string]any, key string) ([]string, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, false, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, false, fmt.Errorf("%s 必须是字符串数组", key)
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		value, ok := item.(string)
		if !ok {
			return nil, false, fmt.Errorf("%s[%d] 必须是字符串", key, i)
		}
		out = append(out, value)
	}
	return out, true, nil
}

func callAccessMCPTool(ctx context.Context, client *accessGatewayClient, name string, args map[string]any) ([]byte, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "access_list_targets":
		if err := opsMCPAllowedArgs(args, "ci", "project", "env", "kind", "q"); err != nil {
			return nil, err
		}
		q := url.Values{}
		for _, k := range []string{"ci", "project", "env", "kind", "q"} {
			raw, ok := args[k]
			if !ok || raw == nil {
				continue
			}
			v, ok := raw.(string)
			if !ok {
				return nil, fmt.Errorf("%s 必须是字符串", k)
			}
			if strings.TrimSpace(v) != "" {
				q.Set(k, v)
			}
		}
		data, err := client.do(ctx, http.MethodGet, "/api/access/targets", q, nil)
		return data, formatAccessMCPError(err)
	case "access_exec":
		if err := opsMCPAllowedArgs(args, "target", "account", "argv", "query", "k8s", "effect", "timeout_sec"); err != nil {
			return nil, err
		}
		target, err := opsMCPRequiredString(args, "target")
		if err != nil {
			return nil, err
		}
		argv, hasArgv, err := accessMCPStringSliceArg(args, "argv")
		if err != nil {
			return nil, err
		}
		query, _, err := opsMCPStringArg(args, "query")
		if err != nil {
			return nil, err
		}
		query = strings.TrimSpace(query)
		var k8sReq *access.K8sRequest
		if rawK8s, hasK8s := args["k8s"]; hasK8s && rawK8s != nil {
			raw, merr := json.Marshal(rawK8s)
			if merr != nil {
				return nil, fmt.Errorf("k8s 参数无效: %w", merr)
			}
			var parsed access.K8sRequest
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if uerr := dec.Decode(&parsed); uerr != nil {
				return nil, fmt.Errorf("k8s 参数无效: %w", uerr)
			}
			var trailing any
			if uerr := dec.Decode(&trailing); uerr != io.EOF {
				return nil, fmt.Errorf("k8s 参数无效: 只能提供一个对象")
			}
			k8sReq = &parsed
		}
		if query != "" && hasArgv && len(argv) > 0 {
			return nil, fmt.Errorf("argv 与 query 只能提供一个")
		}
		provided := 0
		if query != "" {
			provided++
		}
		if hasArgv && len(argv) > 0 {
			provided++
		}
		if k8sReq != nil {
			provided++
		}
		if provided != 1 {
			return nil, fmt.Errorf("必须且只能提供 argv、query 或 k8s 之一")
		}
		account, _, err := opsMCPStringArg(args, "account")
		if err != nil {
			return nil, err
		}
		effect, _, err := opsMCPStringArg(args, "effect")
		if err != nil {
			return nil, err
		}
		effect = strings.ToLower(strings.TrimSpace(effect))
		switch effect {
		case "", access.EffectRead, access.EffectWrite, access.EffectDestructive:
		default:
			return nil, fmt.Errorf("effect 必须是 read、write 或 destructive")
		}
		timeoutSec, hasTimeout, err := opsMCPIntArg(args, "timeout_sec")
		if err != nil {
			return nil, err
		}
		if hasTimeout && (timeoutSec < 1 || timeoutSec > 3600) {
			return nil, fmt.Errorf("timeout_sec 必须在 1–3600 之间")
		}
		req := access.ExecRequest{
			TargetKey: target, AccountKey: account, Argv: argv, Query: query, K8s: k8sReq,
			Effect: effect, TimeoutSec: timeoutSec,
		}
		data, err := client.do(ctx, http.MethodPost, "/api/access/exec", nil, req)
		return data, formatAccessMCPError(err)
	case "access_session_get":
		if err := opsMCPAllowedArgs(args, "session_key"); err != nil {
			return nil, err
		}
		key, err := opsMCPRequiredString(args, "session_key")
		if err != nil {
			return nil, err
		}
		data, err := client.do(ctx, http.MethodGet, "/api/access/sessions/"+url.PathEscape(key), nil, nil)
		return data, formatAccessMCPError(err)
	case "access_session_events":
		if err := opsMCPAllowedArgs(args, "session_key"); err != nil {
			return nil, err
		}
		key, err := opsMCPRequiredString(args, "session_key")
		if err != nil {
			return nil, err
		}
		data, err := client.do(ctx, http.MethodGet, "/api/access/sessions/"+url.PathEscape(key)+"/events", nil, nil)
		return data, formatAccessMCPError(err)
	default:
		return nil, fmt.Errorf("未知 access 工具: %s", name)
	}
}

func formatAccessMCPError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *accessAPIError
	if !errors.As(err, &apiErr) || apiErr.Session == nil {
		return err
	}
	s := apiErr.Session
	var b strings.Builder
	b.WriteString(apiErr.Error())
	fmt.Fprintf(&b, "\nsession: %s (status %s)", s.Key, s.Status)
	if s.HostKeyAddress != "" || s.HostKeyFingerprint != "" {
		fmt.Fprintf(&b, "\nhost_key: %s %s", s.HostKeyAddress, s.HostKeyFingerprint)
	}
	if apiErr.Kind == "host_key_untrusted" {
		fmt.Fprintf(&b, "\nHost-key trust is human-only: ask the user to run `silphium access trust %s`, then retry the same access_exec call.", s.Key)
	}
	return errors.New(b.String())
}

func serveAccessMCP(ctx context.Context, client *accessGatewayClient, in io.Reader, out io.Writer) error {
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
			resp, respond := handleAccessMCPLine(ctx, client, line)
			if !respond {
				continue
			}
			if err := write(resp); err != nil {
				return err
			}
		}
	}
}

func accessMCPInitializeResult(params json.RawMessage) map[string]any {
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
		"serverInfo":   map[string]any{"name": accessMCPServerName, "version": accessMCPServerVersion},
		"instructions": accessMCPInstructions,
	}
}

func handleAccessMCPLine(ctx context.Context, client *accessGatewayClient, line string) (opsMCPResponse, bool) {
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
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: accessMCPInitializeResult(req.Params)}, true
	case "ping":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": accessMCPTools()}}, true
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
			return opsMCPErrorResponse(req.ID, opsMCPCodeInternal, "access gateway client is not configured"), true
		}
		data, err := callAccessMCPTool(ctx, client, name, params.Arguments)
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

func runAccessMCP(args []string) error {
	fs := newFlagSet("mcp access")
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
	if err := serveAccessMCP(ctx, client, os.Stdin, os.Stdout); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}
