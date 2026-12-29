package kb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/eomecon/silphium/internal/driver"
)

// MCP protocol constants for the built-in KB server.
const (
	mcpProtocolVersion = "2025-03-26"
	mcpServerName      = "silphium-kb"
	mcpServerVersion   = "0.1.0"
	mcpMaxLineBytes    = 16 << 20
)

const mcpInstructions = "Silphium built-in knowledge base. Search memories with kb_search (stable alias: memory_search, kept for host compatibility) and documents with kb_doc_search before starting a task, " +
	"cite rows you rely on as [kb:<id>], and record outcomes with kb_record. " +
	"You can also import attachments (kb_attach_import), list them (kb_attach_list), and manage project profiles (kb_project_save/get/list). " +
	"All governance writes (adopt, edit, merge, pin, forget, doc_save, doc_forget, attach_import, project_save, ...) require a reason, honor rev, and are audited in kb_event. " +
	"Candidates are never auto-adopted; use kb_adopt or kb_drop."

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

const (
	mcpCodeParse          = -32700
	mcpCodeInvalidRequest = -32600
	mcpCodeMethodNotFound = -32601
	mcpCodeInvalidParams  = -32602
	mcpCodeInternal       = -32603
)

func mcpMarshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// ToolCaller is the tool dispatch surface ServeStdio needs. *Service
// implements it; tests inject a stub.
type ToolCaller interface {
	Call(ctx context.Context, tool string, actor driver.Actor, args map[string]any) (any, error)
}

// ServeStdio serves the KB tool surface over newline-delimited JSON-RPC 2.0 on
// stdin/stdout, the MCP stdio transport. Every stdout line is one JSON-RPC
// message; diagnostics must never be written to out.
func ServeStdio(ctx context.Context, svc ToolCaller, in io.Reader, out io.Writer, actor driver.Actor) error {
	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 0, 64*1024), mcpMaxLineBytes)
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

	write := func(resp mcpResponse) error {
		data, err := mcpMarshal(resp)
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
			resp, respond := handleMCPLine(ctx, svc, actor, line)
			if !respond {
				continue
			}
			if err := write(resp); err != nil {
				return err
			}
		}
	}
}

func handleMCPLine(ctx context.Context, svc ToolCaller, actor driver.Actor, line string) (mcpResponse, bool) {
	var req mcpRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		return mcpErrorResponse(nil, mcpCodeParse, "invalid JSON: "+err.Error()), true
	}
	isNotification := len(req.ID) == 0
	if isNotification {
		// notifications/initialized, notifications/cancelled and notifications/... need no reply.
		return mcpResponse{}, false
	}
	if strings.TrimSpace(req.Method) == "" {
		return mcpErrorResponse(req.ID, mcpCodeInvalidRequest, "missing method"), true
	}
	switch req.Method {
	case "initialize":
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: mcpInitializeResult(req.Params)}, true
	case "ping":
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, true
	case "tools/list":
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": Tools()}}, true
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				return mcpErrorResponse(req.ID, mcpCodeInvalidParams, "invalid params: "+err.Error()), true
			}
		}
		name := strings.TrimSpace(params.Name)
		if name == "" {
			return mcpErrorResponse(req.ID, mcpCodeInvalidParams, "missing tool name"), true
		}
		if svc == nil {
			return mcpErrorResponse(req.ID, mcpCodeInternal, "knowledge base service is not configured"), true
		}
		result, err := svc.Call(ctx, name, actor, params.Arguments)
		if err != nil {
			return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
				"isError": true,
			}}, true
		}
		data, err := mcpMarshal(result)
		if err != nil {
			return mcpErrorResponse(req.ID, mcpCodeInternal, "encode result: "+err.Error()), true
		}
		return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(data)}},
			"isError": false,
		}}, true
	default:
		return mcpErrorResponse(req.ID, mcpCodeMethodNotFound, "method not found: "+req.Method), true
	}
}

func mcpInitializeResult(params json.RawMessage) map[string]any {
	version := mcpProtocolVersion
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
		"serverInfo":   map[string]any{"name": mcpServerName, "version": mcpServerVersion},
		"instructions": mcpInstructions,
	}
}

func mcpErrorResponse(id json.RawMessage, code int, message string) mcpResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return mcpResponse{JSONRPC: "2.0", ID: id, Error: &mcpError{Code: code, Message: message}}
}
