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
	opsMCPProtocolVersion = "2025-03-26"
	opsMCPServerName      = "silphium-ops"
	opsMCPServerVersion   = "0.1.0"
	opsMCPMaxLineBytes    = 16 << 20
)

const opsMCPInstructions = "Silphium ops orchestration. List confirmed playbooks before starting work, start runs only through ops_start_run (playbook/version/profile/params/idempotency_key), inspect the fixed summary envelope with ops_run_status, and answer gates explicitly with ops_answer_gate. Never expect raw command logs: read redacted evidence metadata with ops_list_events and ops_read_evidence."

type opsMCPRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type opsMCPResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *opsMCPError    `json:"error,omitempty"`
}

type opsMCPError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const (
	opsMCPCodeParse          = -32700
	opsMCPCodeInvalidRequest = -32600
	opsMCPCodeMethodNotFound = -32601
	opsMCPCodeInvalidParams  = -32602
	opsMCPCodeInternal       = -32603
)

func opsMCPMarshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func opsMCPTool(name, description string, properties map[string]any, required []string) map[string]any {
	schema := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return map[string]any{
		"name": name, "description": description, "inputSchema": schema,
	}
}

func opsMCPTools() []map[string]any {
	return []map[string]any{
		opsMCPTool("ops_list_playbooks", "列出已确认可启动的运维剧本及其版本、所需能力、人工确认点与回滚步骤；草稿不会出现。", map[string]any{
			"profile": map[string]any{"type": "string", "description": "按环境 profile 过滤"},
			"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
			"cursor":  map[string]any{"type": "string"},
		}, nil),
		opsMCPTool("ops_start_run", "启动一份已确认剧本并返回固定摘要信封；只接受 playbook/version/profile/params/idempotency_key，不接受原始命令或 adapter。", map[string]any{
			"playbook":        map[string]any{"type": "string"},
			"version":         map[string]any{"type": "integer", "minimum": 1},
			"profile":         map[string]any{"type": "string"},
			"params":          map[string]any{"type": "object"},
			"idempotency_key": map[string]any{"type": "string"},
		}, []string{"playbook", "profile"}),
		opsMCPTool("ops_run_status", "查看运行状态摘要信封、待确认点和证据引用。", map[string]any{
			"run_id": map[string]any{"type": "string"},
		}, []string{"run_id"}),
		opsMCPTool("ops_list_runs", "分页列出运行摘要信封，可按 profile/status 过滤。", map[string]any{
			"profile": map[string]any{"type": "string"},
			"status":  map[string]any{"type": "string"},
			"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
			"cursor":  map[string]any{"type": "string"},
		}, nil),
		opsMCPTool("ops_resume_run", "恢复一份 interrupted 运行并返回摘要信封。", map[string]any{
			"run_id": map[string]any{"type": "string"},
		}, []string{"run_id"}),
		opsMCPTool("ops_cancel_run", "取消运行并保留已有证据；返回摘要信封。", map[string]any{
			"run_id": map[string]any{"type": "string"},
			"reason": map[string]any{"type": "string"},
		}, []string{"run_id"}),
		opsMCPTool("ops_answer_gate", "显式审批人工确认点：必须传入 decision=approve|reject（或 approve/reject=true），不会默认批准。", map[string]any{
			"gate_id":  map[string]any{"type": "string"},
			"decision": map[string]any{"type": "string", "enum": []string{"approve", "reject"}},
			"approve":  map[string]any{"type": "boolean"},
			"reject":   map[string]any{"type": "boolean"},
			"reason":   map[string]any{"type": "string"},
		}, []string{"gate_id"}),
		opsMCPTool("ops_read_evidence", "读取脱敏证据正文，默认截断到 16 KiB 并返回 truncated 与 sha256；可用 cursor 分页读取完整脱敏内容。", map[string]any{
			"evidence_id": map[string]any{"type": "string"},
			"limit":       map[string]any{"type": "integer", "minimum": 1},
			"cursor":      map[string]any{"type": "string"},
		}, []string{"evidence_id"}),
		opsMCPTool("ops_list_events", "分页查看运行审计事件；不返回原始命令输出。", map[string]any{
			"run_id": map[string]any{"type": "string"},
			"kind":   map[string]any{"type": "string"},
			"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 200},
			"cursor": map[string]any{"type": "string"},
		}, nil),
	}
}

func serveOpsMCP(ctx context.Context, client *opsGatewayClient, in io.Reader, out io.Writer) error {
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
			resp, respond := handleOpsMCPLine(ctx, client, line)
			if !respond {
				continue
			}
			if err := write(resp); err != nil {
				return err
			}
		}
	}
}

func handleOpsMCPLine(ctx context.Context, client *opsGatewayClient, line string) (opsMCPResponse, bool) {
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
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: opsMCPInitializeResult(req.Params)}, true
	case "ping":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return opsMCPResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": opsMCPTools()}}, true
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
			return opsMCPErrorResponse(req.ID, opsMCPCodeInternal, "ops gateway client is not configured"), true
		}
		data, err := callOpsMCPTool(ctx, client, name, params.Arguments)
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

func opsMCPInitializeResult(params json.RawMessage) map[string]any {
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
		"serverInfo":   map[string]any{"name": opsMCPServerName, "version": opsMCPServerVersion},
		"instructions": opsMCPInstructions,
	}
}

func opsMCPErrorResponse(id json.RawMessage, code int, message string) opsMCPResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return opsMCPResponse{JSONRPC: "2.0", ID: id, Error: &opsMCPError{Code: code, Message: message}}
}

func callOpsMCPTool(ctx context.Context, client *opsGatewayClient, name string, args map[string]any) ([]byte, error) {
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "ops_list_playbooks":
		if err := opsMCPAllowedArgs(args, "profile", "limit", "cursor"); err != nil {
			return nil, err
		}
		q, err := opsMCPQuery(args, "profile", "limit", "cursor")
		if err != nil {
			return nil, err
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/playbooks", q, nil)
		return data, err
	case "ops_start_run":
		if err := opsMCPAllowedArgs(args, "playbook", "version", "profile", "params", "idempotency_key"); err != nil {
			return nil, err
		}
		playbook, err := opsMCPRequiredString(args, "playbook")
		if err != nil {
			return nil, err
		}
		profile, err := opsMCPRequiredString(args, "profile")
		if err != nil {
			return nil, err
		}
		body := map[string]any{"playbook": playbook, "profile": profile}
		if version, ok, err := opsMCPIntArg(args, "version"); err != nil {
			return nil, err
		} else if ok {
			if version <= 0 {
				return nil, fmt.Errorf("version 必须是正整数")
			}
			body["version"] = version
		}
		if raw, ok := args["params"]; ok && raw != nil {
			params, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("params 必须是 JSON 对象")
			}
			body["params"] = params
		}
		if idem, ok, err := opsMCPStringArg(args, "idempotency_key"); err != nil {
			return nil, err
		} else if ok && idem != "" {
			body["idempotency_key"] = idem
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/runs", nil, body)
		return data, err
	case "ops_run_status":
		if err := opsMCPAllowedArgs(args, "run_id", "id"); err != nil {
			return nil, err
		}
		runID, err := opsMCPRequiredStringAlias(args, "run_id", "id")
		if err != nil {
			return nil, err
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/runs/"+url.PathEscape(runID), nil, nil)
		return data, err
	case "ops_list_runs":
		if err := opsMCPAllowedArgs(args, "profile", "status", "limit", "cursor"); err != nil {
			return nil, err
		}
		q, err := opsMCPQuery(args, "profile", "status", "limit", "cursor")
		if err != nil {
			return nil, err
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/runs", q, nil)
		return data, err
	case "ops_resume_run":
		if err := opsMCPAllowedArgs(args, "run_id", "id"); err != nil {
			return nil, err
		}
		runID, err := opsMCPRequiredStringAlias(args, "run_id", "id")
		if err != nil {
			return nil, err
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/runs/"+url.PathEscape(runID)+"/resume", nil, nil)
		return data, err
	case "ops_cancel_run":
		if err := opsMCPAllowedArgs(args, "run_id", "id", "reason"); err != nil {
			return nil, err
		}
		runID, err := opsMCPRequiredStringAlias(args, "run_id", "id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		if reason, ok, err := opsMCPStringArg(args, "reason"); err != nil {
			return nil, err
		} else if ok && reason != "" {
			body["reason"] = reason
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/runs/"+url.PathEscape(runID)+"/cancel", nil, body)
		return data, err
	case "ops_answer_gate":
		if err := opsMCPAllowedArgs(args, "gate_id", "id", "decision", "approve", "reject", "reason"); err != nil {
			return nil, err
		}
		gateID, err := opsMCPRequiredStringAlias(args, "gate_id", "id")
		if err != nil {
			return nil, err
		}
		decision, err := opsMCPGateDecision(args)
		if err != nil {
			return nil, err
		}
		body := map[string]any{"decision": decision}
		if reason, ok, err := opsMCPStringArg(args, "reason"); err != nil {
			return nil, err
		} else if ok && reason != "" {
			body["reason"] = reason
		}
		data, _, err := client.do(ctx, http.MethodPost, "/api/ops/gates/"+url.PathEscape(gateID)+"/decide", nil, body)
		return data, err
	case "ops_read_evidence":
		if err := opsMCPAllowedArgs(args, "evidence_id", "id", "limit", "cursor"); err != nil {
			return nil, err
		}
		evidenceID, err := opsMCPRequiredStringAlias(args, "evidence_id", "id")
		if err != nil {
			return nil, err
		}
		q, err := opsMCPQuery(args, "limit", "cursor")
		if err != nil {
			return nil, err
		}
		data, _, err := client.do(ctx, http.MethodGet, "/api/ops/evidence/"+url.PathEscape(evidenceID), q, nil)
		return data, err
	case "ops_list_events":
		if err := opsMCPAllowedArgs(args, "run_id", "kind", "limit", "cursor"); err != nil {
			return nil, err
		}
		q, err := opsMCPQuery(args, "kind", "limit", "cursor")
		if err != nil {
			return nil, err
		}
		path := "/api/ops/events"
		if runID, ok, err := opsMCPStringArg(args, "run_id"); err != nil {
			return nil, err
		} else if ok && runID != "" {
			path = "/api/ops/runs/" + url.PathEscape(runID) + "/events"
		}
		data, _, err := client.do(ctx, http.MethodGet, path, q, nil)
		return data, err
	default:
		return nil, fmt.Errorf("unknown ops tool: %s", name)
	}
}

func opsMCPAllowedArgs(args map[string]any, allowed ...string) error {
	set := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		set[name] = true
	}
	for name := range args {
		if !set[name] {
			return fmt.Errorf("不支持的参数 %q；只接受 %s", name, strings.Join(allowed, ", "))
		}
	}
	return nil
}

func opsMCPStringArg(args map[string]any, key string) (string, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", false, nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("参数 %s 必须是字符串", key)
	}
	return strings.TrimSpace(value), true, nil
}

func opsMCPRequiredString(args map[string]any, key string) (string, error) {
	value, ok, err := opsMCPStringArg(args, key)
	if err != nil {
		return "", err
	}
	if !ok || value == "" {
		return "", fmt.Errorf("缺少必填参数 %s", key)
	}
	return value, nil
}

func opsMCPRequiredStringAlias(args map[string]any, keys ...string) (string, error) {
	for _, key := range keys {
		value, ok, err := opsMCPStringArg(args, key)
		if err != nil {
			return "", err
		}
		if ok && value != "" {
			return value, nil
		}
	}
	return "", fmt.Errorf("缺少必填参数 %s", keys[0])
}

func opsMCPIntArg(args map[string]any, key string) (int, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, false, nil
	}
	switch value := raw.(type) {
	case float64:
		n := int(value)
		if float64(n) != value {
			return 0, false, fmt.Errorf("参数 %s 必须是整数", key)
		}
		return n, true, nil
	case json.Number:
		n, err := value.Int64()
		if err != nil {
			return 0, false, fmt.Errorf("参数 %s 必须是整数", key)
		}
		return int(n), true, nil
	case int:
		return value, true, nil
	case int64:
		return int(value), true, nil
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0, false, fmt.Errorf("参数 %s 必须是整数", key)
		}
		return n, true, nil
	default:
		return 0, false, fmt.Errorf("参数 %s 必须是整数", key)
	}
}

func opsMCPBoolArg(args map[string]any, key string) (bool, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return false, false, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, false, fmt.Errorf("参数 %s 必须是布尔值", key)
	}
	return value, true, nil
}

func opsMCPGateDecision(args map[string]any) (string, error) {
	decisionRaw, hasDecision, err := opsMCPStringArg(args, "decision")
	if err != nil {
		return "", err
	}
	decision := strings.ToLower(decisionRaw)
	if hasDecision && decision != "" && decision != "approve" && decision != "reject" {
		return "", fmt.Errorf("decision 必须是 approve 或 reject")
	}
	if hasDecision && decision == "" {
		hasDecision = false
	}
	approve, hasApprove, err := opsMCPBoolArg(args, "approve")
	if err != nil {
		return "", err
	}
	reject, hasReject, err := opsMCPBoolArg(args, "reject")
	if err != nil {
		return "", err
	}
	if approve && reject {
		return "", fmt.Errorf("approve 与 reject 不能同时为 true")
	}
	if !hasDecision {
		switch {
		case approve:
			return "approve", nil
		case reject:
			return "reject", nil
		default:
			return "", fmt.Errorf("必须显式传入 decision=approve|reject，或 approve/reject=true")
		}
	}
	if hasApprove && approve != (decision == "approve") {
		return "", fmt.Errorf("decision 与 approve 冲突")
	}
	if hasReject && reject != (decision == "reject") {
		return "", fmt.Errorf("decision 与 reject 冲突")
	}
	return decision, nil
}

func opsMCPQuery(args map[string]any, keys ...string) (url.Values, error) {
	q := url.Values{}
	for _, key := range keys {
		switch key {
		case "limit":
			if n, ok, err := opsMCPIntArg(args, key); err != nil {
				return nil, err
			} else if ok {
				if n <= 0 {
					return nil, fmt.Errorf("limit 必须是正整数")
				}
				q.Set("limit", strconv.Itoa(n))
			}
		default:
			if value, ok, err := opsMCPStringArg(args, key); err != nil {
				return nil, err
			} else if ok && value != "" {
				q.Set(key, value)
			}
		}
	}
	return q, nil
}

func runOpsMCP(args []string) error {
	fs := newFlagSet("mcp ops")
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
	client := newOpsGatewayClientForConfig(opsActorFromEnv(), base, cfg.Gateway.Token)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serveOpsMCP(ctx, client, os.Stdin, os.Stdout); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	return nil
}
