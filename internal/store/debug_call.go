package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// DebugCallTTL is how long raw model call captures are retained.
const DebugCallTTL = 7 * 24 * time.Hour

// DebugCall is one sanitized model request/response capture.
type DebugCall struct {
	ID                string
	CreatedAt         time.Time
	Executor          string
	SessionID         string
	TurnID            string
	Model             string
	Endpoint          string
	Status            string
	ErrorCode         string
	ErrorMessage      string
	LatencyMS         int64
	TTFTMS            int64
	FinishReason      string
	PromptChars       int
	SystemChars       int
	MessagesCount     int
	ToolsCount        int
	OutputChars       int
	ToolCallCount     int
	PromptTokens      int
	CompletionTokens  int
	TotalTokens       int
	CachedTokens      int
	CacheWriteTokens  int
	RawRequest        string
	RawResponse       string
	OutputText        string
	ToolCallsJSON     string
	RequestTruncated  bool
	ResponseTruncated bool
	ReasoningRedacted bool
}

// DebugCallSummary is the list-row shape without the large raw payloads.
type DebugCallSummary struct {
	ID               string    `json:"id"`
	CreatedAt        time.Time `json:"created_at"`
	Executor         string    `json:"executor"`
	SessionID        string    `json:"session_id"`
	TurnID           string    `json:"turn_id"`
	Model            string    `json:"model"`
	Status           string    `json:"status"`
	ErrorCode        string    `json:"error_code"`
	ErrorMessage     string    `json:"error_message"`
	LatencyMS        int64     `json:"latency_ms"`
	TTFTMS           int64     `json:"ttft_ms"`
	FinishReason     string    `json:"finish_reason"`
	PromptChars      int       `json:"prompt_chars"`
	SystemChars      int       `json:"system_chars"`
	MessagesCount    int       `json:"messages_count"`
	ToolsCount       int       `json:"tools_count"`
	OutputChars      int       `json:"output_chars"`
	ToolCallCount    int       `json:"tool_call_count"`
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	CachedTokens     int       `json:"cached_tokens"`
	CacheWriteTokens int       `json:"cache_write_tokens"`
}

// ErrDebugCallNotFound is returned when a captured call does not exist.
var ErrDebugCallNotFound = errors.New("调试调用记录不存在")

func (s *Store) RecordDebugCall(ctx context.Context, c DebugCall) error {
	createdAt := c.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	if _, err := list[debugCallRow](ctx, s.db, `
		CREATE debug_call SET created_at = $createdAt, executor = $executor,
			session_id = $sessionID, turn_id = $turnID, model = $model, endpoint = $endpoint,
			status = $status, error_code = $errorCode, error_message = $errorMessage,
			latency_ms = $latencyMS, ttft_ms = $ttftMS, finish_reason = $finishReason,
			prompt_chars = $promptChars, system_chars = $systemChars,
			messages_count = $messagesCount, tools_count = $toolsCount,
			output_chars = $outputChars, tool_call_count = $toolCallCount,
			prompt_tokens = $promptTokens,
			completion_tokens = $completionTokens, total_tokens = $totalTokens,
			cached_tokens = $cachedTokens, cache_write_tokens = $cacheWriteTokens,
			raw_request = $rawRequest, raw_response = $rawResponse,
			output_text = $outputText, tool_calls = $toolCalls,
			request_truncated = $requestTruncated, response_truncated = $responseTruncated,
			reasoning_redacted = $reasoningRedacted;`,
		map[string]any{
			"createdAt":         createdAt,
			"executor":          c.Executor,
			"sessionID":         c.SessionID,
			"turnID":            c.TurnID,
			"model":             c.Model,
			"endpoint":          c.Endpoint,
			"status":            c.Status,
			"errorCode":         c.ErrorCode,
			"errorMessage":      c.ErrorMessage,
			"latencyMS":         c.LatencyMS,
			"ttftMS":            c.TTFTMS,
			"finishReason":      c.FinishReason,
			"promptChars":       c.PromptChars,
			"systemChars":       c.SystemChars,
			"messagesCount":     c.MessagesCount,
			"toolsCount":        c.ToolsCount,
			"outputChars":       c.OutputChars,
			"toolCallCount":     c.ToolCallCount,
			"promptTokens":      c.PromptTokens,
			"completionTokens":  c.CompletionTokens,
			"totalTokens":       c.TotalTokens,
			"cachedTokens":      c.CachedTokens,
			"cacheWriteTokens":  c.CacheWriteTokens,
			"rawRequest":        c.RawRequest,
			"rawResponse":       c.RawResponse,
			"outputText":        c.OutputText,
			"toolCalls":         c.ToolCallsJSON,
			"requestTruncated":  c.RequestTruncated,
			"responseTruncated": c.ResponseTruncated,
			"reasoningRedacted": c.ReasoningRedacted,
		}); err != nil {
		return fmt.Errorf("写入 debug_call 失败: %w", err)
	}
	return nil
}

// DebugCallSummaries lists recent calls newest first, optionally filtered by
// executor. Raw payloads are deliberately excluded from the list query.
func (s *Store) DebugCallSummaries(ctx context.Context, since time.Time, executor string, limit int) ([]DebugCallSummary, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	query := `SELECT id, created_at, executor, session_id, turn_id, model, status,
		error_code, error_message, latency_ms, ttft_ms, finish_reason,
		prompt_chars, system_chars, messages_count, tools_count, output_chars, tool_call_count,
		prompt_tokens, completion_tokens,
		total_tokens, cached_tokens, cache_write_tokens
		FROM debug_call WHERE created_at >= $since`
	vars := map[string]any{"since": since}
	if executor != "" {
		query += ` AND executor = $executor`
		vars["executor"] = executor
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT %d;`, limit)
	rows, err := list[debugCallSummaryRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, fmt.Errorf("读取 debug_call 列表失败: %w", err)
	}
	out := make([]DebugCallSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.summary())
	}
	return out, nil
}

// DebugCall loads one full capture by record id.
func (s *Store) DebugCall(ctx context.Context, id string) (DebugCall, error) {
	rows, err := list[debugCallRow](ctx, s.db, `SELECT * FROM type::record($id) LIMIT 1;`, map[string]any{"id": id})
	if err != nil {
		return DebugCall{}, fmt.Errorf("读取 debug_call 失败: %w", err)
	}
	if len(rows) == 0 {
		return DebugCall{}, ErrDebugCallNotFound
	}
	return rows[0].call(), nil
}

// PruneDebugCalls deletes captures created before before.
func (s *Store) PruneDebugCalls(ctx context.Context, before time.Time) error {
	if _, err := list[debugCallRow](ctx, s.db, `DELETE debug_call WHERE created_at < $before;`, map[string]any{"before": before}); err != nil {
		return fmt.Errorf("清理 debug_call 失败: %w", err)
	}
	if _, err := list[debugFeedbackRow](ctx, s.db, `DELETE debug_feedback WHERE updated_at < $before;`, map[string]any{"before": before}); err != nil {
		return fmt.Errorf("清理 debug_feedback 失败: %w", err)
	}
	return nil
}

// RecentSDLCDispatches lists recent QoderCN/SDLC dispatch rows newest first.
func (s *Store) RecentSDLCDispatches(ctx context.Context, limit int) ([]sdlc.Dispatch, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := list[sdlcDispatchRow](ctx, s.db, fmt.Sprintf(`SELECT * FROM dispatch ORDER BY created_at DESC LIMIT %d;`, limit), nil)
	if err != nil {
		return nil, fmt.Errorf("读取 dispatch 列表失败: %w", err)
	}
	out := make([]sdlc.Dispatch, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.dispatch())
	}
	return out, nil
}

type debugCallSummaryRow struct {
	ID               *models.RecordID `json:"id,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	Executor         string           `json:"executor"`
	SessionID        string           `json:"session_id"`
	TurnID           string           `json:"turn_id"`
	Model            string           `json:"model"`
	Status           string           `json:"status"`
	ErrorCode        string           `json:"error_code"`
	ErrorMessage     string           `json:"error_message"`
	LatencyMS        int64            `json:"latency_ms"`
	TTFTMS           int64            `json:"ttft_ms"`
	FinishReason     string           `json:"finish_reason"`
	PromptChars      int              `json:"prompt_chars"`
	SystemChars      int              `json:"system_chars"`
	MessagesCount    int              `json:"messages_count"`
	ToolsCount       int              `json:"tools_count"`
	OutputChars      int              `json:"output_chars"`
	ToolCallCount    int              `json:"tool_call_count"`
	PromptTokens     int              `json:"prompt_tokens"`
	CompletionTokens int              `json:"completion_tokens"`
	TotalTokens      int              `json:"total_tokens"`
	CachedTokens     int              `json:"cached_tokens"`
	CacheWriteTokens int              `json:"cache_write_tokens"`
}

func (r debugCallSummaryRow) summary() DebugCallSummary {
	return DebugCallSummary{
		ID:               recordID(r.ID),
		CreatedAt:        r.CreatedAt,
		Executor:         r.Executor,
		SessionID:        r.SessionID,
		TurnID:           r.TurnID,
		Model:            r.Model,
		Status:           r.Status,
		ErrorCode:        r.ErrorCode,
		ErrorMessage:     r.ErrorMessage,
		LatencyMS:        r.LatencyMS,
		TTFTMS:           r.TTFTMS,
		FinishReason:     r.FinishReason,
		PromptChars:      r.PromptChars,
		SystemChars:      r.SystemChars,
		MessagesCount:    r.MessagesCount,
		ToolsCount:       r.ToolsCount,
		OutputChars:      r.OutputChars,
		ToolCallCount:    r.ToolCallCount,
		PromptTokens:     r.PromptTokens,
		CompletionTokens: r.CompletionTokens,
		TotalTokens:      r.TotalTokens,
		CachedTokens:     r.CachedTokens,
		CacheWriteTokens: r.CacheWriteTokens,
	}
}

type debugCallRow struct {
	ID                *models.RecordID `json:"id,omitempty"`
	CreatedAt         time.Time        `json:"created_at"`
	Executor          string           `json:"executor"`
	SessionID         string           `json:"session_id"`
	TurnID            string           `json:"turn_id"`
	Model             string           `json:"model"`
	Endpoint          string           `json:"endpoint"`
	Status            string           `json:"status"`
	ErrorCode         string           `json:"error_code"`
	ErrorMessage      string           `json:"error_message"`
	LatencyMS         int64            `json:"latency_ms"`
	TTFTMS            int64            `json:"ttft_ms"`
	FinishReason      string           `json:"finish_reason"`
	PromptChars       int              `json:"prompt_chars"`
	SystemChars       int              `json:"system_chars"`
	MessagesCount     int              `json:"messages_count"`
	ToolsCount        int              `json:"tools_count"`
	OutputChars       int              `json:"output_chars"`
	ToolCallCount     int              `json:"tool_call_count"`
	PromptTokens      int              `json:"prompt_tokens"`
	CompletionTokens  int              `json:"completion_tokens"`
	TotalTokens       int              `json:"total_tokens"`
	CachedTokens      int              `json:"cached_tokens"`
	CacheWriteTokens  int              `json:"cache_write_tokens"`
	RawRequest        string           `json:"raw_request"`
	RawResponse       string           `json:"raw_response"`
	OutputText        string           `json:"output_text"`
	ToolCalls         string           `json:"tool_calls"`
	RequestTruncated  bool             `json:"request_truncated"`
	ResponseTruncated bool             `json:"response_truncated"`
	ReasoningRedacted bool             `json:"reasoning_redacted"`
}

func (r debugCallRow) call() DebugCall {
	return DebugCall{
		ID:                recordID(r.ID),
		CreatedAt:         r.CreatedAt,
		Executor:          r.Executor,
		SessionID:         r.SessionID,
		TurnID:            r.TurnID,
		Model:             r.Model,
		Endpoint:          r.Endpoint,
		Status:            r.Status,
		ErrorCode:         r.ErrorCode,
		ErrorMessage:      r.ErrorMessage,
		LatencyMS:         r.LatencyMS,
		TTFTMS:            r.TTFTMS,
		FinishReason:      r.FinishReason,
		PromptChars:       r.PromptChars,
		SystemChars:       r.SystemChars,
		MessagesCount:     r.MessagesCount,
		ToolsCount:        r.ToolsCount,
		OutputChars:       r.OutputChars,
		ToolCallCount:     r.ToolCallCount,
		PromptTokens:      r.PromptTokens,
		CompletionTokens:  r.CompletionTokens,
		TotalTokens:       r.TotalTokens,
		CachedTokens:      r.CachedTokens,
		CacheWriteTokens:  r.CacheWriteTokens,
		RawRequest:        r.RawRequest,
		RawResponse:       r.RawResponse,
		OutputText:        r.OutputText,
		ToolCallsJSON:     r.ToolCalls,
		RequestTruncated:  r.RequestTruncated,
		ResponseTruncated: r.ResponseTruncated,
		ReasoningRedacted: r.ReasoningRedacted,
	}
}
