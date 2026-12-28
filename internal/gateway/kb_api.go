package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/kb"
)

// KBService is the built-in knowledge-base governance surface exposed over
// HTTP. The concrete implementation is *kb.Service; tests use a stub.
type KBService interface {
	Call(ctx context.Context, tool string, actor driver.Actor, args map[string]any) (any, error)
}

// SetKB injects the knowledge-base service. Call before Start.
func (s *Server) SetKB(svc KBService) { s.kb = svc }

func (s *Server) handleKBTools(w http.ResponseWriter, r *http.Request) {
	writeAPIJSON(w, http.StatusOK, map[string]any{"tools": kb.Tools()})
}

func (s *Server) handleKBStats(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "知识库服务未启用")
		return
	}
	days := 7
	if raw := strings.TrimSpace(r.URL.Query().Get("days")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 180 {
			writeAPIError(w, http.StatusBadRequest, "days 必须是 1-180 的整数")
			return
		}
		days = parsed
	}
	result, err := s.kb.Call(r.Context(), "kb_stats", driver.Actor{}, map[string]any{"days": days})
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, result)
}

func (s *Server) handleKBToolCall(w http.ResponseWriter, r *http.Request) {
	if s.kb == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "知识库服务未启用")
		return
	}
	tool := strings.TrimSpace(r.PathValue("tool"))
	if tool == "" {
		writeAPIError(w, http.StatusBadRequest, "缺少工具名")
		return
	}
	args := map[string]any{}
	if r.Body != nil {
		defer func() { _ = r.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "读取请求失败: "+err.Error())
			return
		}
		if len(bytes.TrimSpace(body)) > 0 {
			if err := json.Unmarshal(body, &args); err != nil {
				writeAPIError(w, http.StatusBadRequest, "请求体必须是 JSON 对象: "+err.Error())
				return
			}
		}
	}
	result, err := s.kb.Call(r.Context(), tool, driver.Actor{}, args)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, result)
}
