package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/store"
)

// DebugStore is the persistence surface behind the settings debug view.
type DebugStore interface {
	DebugCallSummaries(ctx context.Context, since time.Time, executor string, limit int) ([]store.DebugCallSummary, error)
	DebugCall(ctx context.Context, id string) (store.DebugCall, error)
	RecentSDLCDispatches(ctx context.Context, limit int) ([]sdlc.Dispatch, error)
	SDLCDispatch(ctx context.Context, id string) (sdlc.Dispatch, error)
	SDLCDispatchEvents(ctx context.Context, dispatchID string) ([]sdlc.DispatchEvent, error)
	PruneDebugCalls(ctx context.Context, before time.Time) error
	DebugFeedbackFor(ctx context.Context, callIDs []string) (map[string]store.DebugFeedback, error)
	SaveDebugFeedback(ctx context.Context, fb store.DebugFeedback) error
}

// SetDebugStore enables the debug API and prunes captures past retention.
func (s *Server) SetDebugStore(ctx context.Context, ds DebugStore) error {
	if ds == nil {
		return nil
	}
	if err := ds.PruneDebugCalls(ctx, time.Now().Add(-store.DebugCallTTL)); err != nil {
		return err
	}
	s.debugStore = ds
	return nil
}

// SetDebugObserver receives sanitized model call captures from built-in chat.
func (s *Server) SetDebugObserver(obs llm.Observer) {
	s.debugObs = obs
}

func (s *Server) pruneDebugHistory(ctx context.Context) {
	if s.debugStore == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, usagePruneTimeout)
	defer cancel()
	if err := s.debugStore.PruneDebugCalls(pctx, time.Now().Add(-store.DebugCallTTL)); err != nil {
		fmt.Printf("gateway: prune debug capture: %v\n", err)
	}
}

type debugFeedbackView struct {
	Rating    string    `json:"rating"`
	Tags      []string  `json:"tags"`
	Note      string    `json:"note"`
	UpdatedAt time.Time `json:"updated_at"`
}

type debugCallItem struct {
	ID               string             `json:"id"`
	Source           string             `json:"source"`
	SourceLabel      string             `json:"source_label"`
	Kind             string             `json:"kind"`
	SessionID        string             `json:"session_id,omitempty"`
	TurnID           string             `json:"turn_id,omitempty"`
	WorkItemID       string             `json:"work_item_id,omitempty"`
	Stage            string             `json:"stage,omitempty"`
	Model            string             `json:"model,omitempty"`
	Status           string             `json:"status"`
	Error            string             `json:"error,omitempty"`
	LatencyMS        int64              `json:"latency_ms"`
	TTFTMS           int64              `json:"ttft_ms"`
	FinishReason     string             `json:"finish_reason,omitempty"`
	PromptChars      int                `json:"prompt_chars"`
	SystemChars      int                `json:"system_chars"`
	MessagesCount    int                `json:"messages_count"`
	ToolsCount       int                `json:"tools_count"`
	OutputChars      int                `json:"output_chars"`
	ToolCallCount    int                `json:"tool_call_count"`
	PromptTokens     int                `json:"prompt_tokens"`
	CompletionTokens int                `json:"completion_tokens"`
	TotalTokens      int                `json:"total_tokens"`
	CachedTokens     int                `json:"cached_tokens"`
	CacheWriteTokens int                `json:"cache_write_tokens"`
	CacheHitRate     float64            `json:"cache_hit_rate"`
	Feedback         *debugFeedbackView `json:"feedback,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
}

type debugTagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type debugSignal struct {
	Level  string `json:"level"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type debugSummary struct {
	Total               int             `json:"total"`
	Errors              int             `json:"errors"`
	ErrorRate           float64         `json:"error_rate"`
	PromptTokens        int             `json:"prompt_tokens"`
	CompletionTokens    int             `json:"completion_tokens"`
	CachedTokens        int             `json:"cached_tokens"`
	CacheHitRate        float64         `json:"cache_hit_rate"`
	AvgLatencyMS        float64         `json:"avg_latency_ms"`
	P50LatencyMS        int64           `json:"p50_latency_ms"`
	P95LatencyMS        int64           `json:"p95_latency_ms"`
	AvgTTFTMS           float64         `json:"avg_ttft_ms"`
	P95TTFTMS           int64           `json:"p95_ttft_ms"`
	OutputTPS           float64         `json:"output_tps"`
	AvgPromptTokens     float64         `json:"avg_prompt_tokens"`
	AvgCompletionTokens float64         `json:"avg_completion_tokens"`
	AvgPromptChars      float64         `json:"avg_prompt_chars"`
	AvgSystemChars      float64         `json:"avg_system_chars"`
	AvgMessages         float64         `json:"avg_messages"`
	AvgTools            float64         `json:"avg_tools_count"`
	Truncated           int             `json:"truncated"`
	EmptyOutputs        int             `json:"empty_outputs"`
	ToolCalls           int             `json:"tool_calls"`
	FeedbackTotal       int             `json:"feedback_total"`
	PositiveFeedback    int             `json:"positive_feedback"`
	NegativeFeedback    int             `json:"negative_feedback"`
	FeedbackRate        float64         `json:"feedback_rate"`
	PositiveRate        float64         `json:"positive_rate"`
	FeedbackTags        []debugTagCount `json:"feedback_tags"`
	Signals             []debugSignal   `json:"signals"`
	BySource            map[string]int  `json:"by_source"`
}

type debugEvent struct {
	Seq       int            `json:"seq"`
	Type      string         `json:"type"`
	Payload   map[string]any `json:"payload,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

type debugCallDetail struct {
	debugCallItem
	RawRequest        string          `json:"raw_request"`
	RawResponse       string          `json:"raw_response"`
	OutputText        string          `json:"output_text"`
	ToolCalls         json.RawMessage `json:"tool_calls,omitempty"`
	Events            []debugEvent    `json:"events,omitempty"`
	PromptHash        string          `json:"prompt_hash,omitempty"`
	Cwd               string          `json:"cwd,omitempty"`
	Endpoint          string          `json:"endpoint,omitempty"`
	RequestTruncated  bool            `json:"request_truncated"`
	ResponseTruncated bool            `json:"response_truncated"`
	ReasoningRedacted bool            `json:"reasoning_redacted"`
}

func (s *Server) handleDebugCalls(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.debugStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "debug storage not configured")
		return
	}
	executor := strings.TrimSpace(r.URL.Query().Get("executor"))
	limit := 200
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	since := time.Now().Add(-store.DebugCallTTL)
	items := make([]debugCallItem, 0, limit)

	rows, err := s.debugStore.DebugCallSummaries(r.Context(), since, executor, limit)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, row := range rows {
		items = append(items, debugItemFromSummary(row))
	}
	if executor == "" || executor == llm.ExecutorQoderCN || !isBuiltinExecutor(executor) {
		dispatches, err := s.debugStore.RecentSDLCDispatches(r.Context(), limit)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, d := range dispatches {
			source := dispatchSource(d)
			if executor != "" && source != executor {
				continue
			}
			item := debugItemFromDispatch(d, source)
			if !item.CreatedAt.IsZero() && item.CreatedAt.Before(since) {
				continue
			}
			items = append(items, item)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID > items[j].ID
		}
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	if err := s.attachDebugFeedback(r.Context(), items); err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"calls":          items,
		"summary":        summarizeDebugItems(items),
		"retention_days": int(store.DebugCallTTL / (24 * time.Hour)),
	})
}

func (s *Server) attachDebugFeedback(ctx context.Context, items []debugCallItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	feedback, err := s.debugStore.DebugFeedbackFor(ctx, ids)
	if err != nil {
		return err
	}
	for i := range items {
		if fb, ok := feedback[items[i].ID]; ok && fb.Rating != "" {
			items[i].Feedback = feedbackView(fb)
		}
	}
	return nil
}

func (s *Server) loadDebugFeedback(ctx context.Context, id string) (*debugFeedbackView, error) {
	feedback, err := s.debugStore.DebugFeedbackFor(ctx, []string{id})
	if err != nil {
		return nil, err
	}
	fb, ok := feedback[id]
	if !ok || fb.Rating == "" {
		return nil, nil
	}
	return feedbackView(fb), nil
}

func feedbackView(fb store.DebugFeedback) *debugFeedbackView {
	tags := fb.Tags
	if tags == nil {
		tags = []string{}
	}
	return &debugFeedbackView{
		Rating:    fb.Rating,
		Tags:      tags,
		Note:      fb.Note,
		UpdatedAt: fb.UpdatedAt,
	}
}

func (s *Server) handleDebugFeedback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", "PUT")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.debugStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "debug storage not configured")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || (!strings.HasPrefix(id, "debug_call:") && !strings.HasPrefix(id, "dispatch:")) {
		writeAPIError(w, http.StatusBadRequest, "invalid call id")
		return
	}
	exists, err := s.debugCallExists(r.Context(), id)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !exists {
		writeAPIError(w, http.StatusNotFound, "debug call not found")
		return
	}

	var req struct {
		Rating string   `json:"rating"`
		Tags   []string `json:"tags"`
		Note   string   `json:"note"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid feedback body")
		return
	}
	rating := strings.ToLower(strings.TrimSpace(req.Rating))
	if rating != "" && rating != "good" && rating != "bad" {
		writeAPIError(w, http.StatusBadRequest, "rating must be good, bad, or empty")
		return
	}
	note := strings.TrimSpace(req.Note)
	if len([]rune(note)) > 2000 {
		writeAPIError(w, http.StatusBadRequest, "note is too long")
		return
	}
	tags := normalizeDebugTags(req.Tags)
	if rating == "" {
		tags = []string{}
		note = ""
	}
	if err := s.debugStore.SaveDebugFeedback(r.Context(), store.DebugFeedback{
		CallID: id,
		Rating: rating,
		Tags:   tags,
		Note:   note,
	}); err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var view *debugFeedbackView
	if rating != "" {
		view, err = s.loadDebugFeedback(r.Context(), id)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"feedback": view})
}

func (s *Server) debugCallExists(ctx context.Context, id string) (bool, error) {
	if strings.HasPrefix(id, "dispatch:") {
		_, err := s.debugStore.SDLCDispatch(ctx, id)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, store.ErrSDLCNotFound) {
			return false, nil
		}
		return false, err
	}
	_, err := s.debugStore.DebugCall(ctx, id)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, store.ErrDebugCallNotFound) {
		return false, nil
	}
	return false, err
}

func normalizeDebugTags(raw []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, tag := range raw {
		tag = strings.TrimSpace(tag)
		if tag == "" || len([]rune(tag)) > 32 || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) == 8 {
			break
		}
	}
	return out
}

func (s *Server) handleDebugCallDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s.debugStore == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "debug storage not configured")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "missing call id")
		return
	}
	switch {
	case strings.HasPrefix(id, "dispatch:"):
		s.writeDispatchDebugDetail(w, r, id)
	case strings.HasPrefix(id, "debug_call:"):
		s.writeBuiltinDebugDetail(w, r, id)
	default:
		writeAPIError(w, http.StatusNotFound, "debug call not found")
	}
}

func (s *Server) writeBuiltinDebugDetail(w http.ResponseWriter, r *http.Request, id string) {
	call, err := s.debugStore.DebugCall(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrDebugCallNotFound) {
			writeAPIError(w, http.StatusNotFound, err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	source := strings.TrimSpace(call.Executor)
	if source == "" {
		source = "silphium-chat"
	}
	detail := debugCallDetail{
		debugCallItem: debugCallItem{
			ID:               call.ID,
			Source:           source,
			SourceLabel:      debugSourceLabel(source),
			Kind:             debugKindForSource(source),
			SessionID:        call.SessionID,
			TurnID:           call.TurnID,
			Model:            call.Model,
			Status:           call.Status,
			Error:            joinNonEmpty(call.ErrorCode, call.ErrorMessage),
			LatencyMS:        call.LatencyMS,
			TTFTMS:           call.TTFTMS,
			FinishReason:     call.FinishReason,
			PromptChars:      call.PromptChars,
			SystemChars:      call.SystemChars,
			MessagesCount:    call.MessagesCount,
			ToolsCount:       call.ToolsCount,
			OutputChars:      call.OutputChars,
			ToolCallCount:    call.ToolCallCount,
			PromptTokens:     call.PromptTokens,
			CompletionTokens: call.CompletionTokens,
			TotalTokens:      call.TotalTokens,
			CachedTokens:     call.CachedTokens,
			CacheWriteTokens: call.CacheWriteTokens,
			CacheHitRate:     debugCacheHitRate(call.PromptTokens, call.CachedTokens),
			CreatedAt:        call.CreatedAt,
		},
		RawRequest:        call.RawRequest,
		RawResponse:       call.RawResponse,
		OutputText:        call.OutputText,
		Endpoint:          call.Endpoint,
		RequestTruncated:  call.RequestTruncated,
		ResponseTruncated: call.ResponseTruncated,
		ReasoningRedacted: call.ReasoningRedacted,
	}
	if raw := strings.TrimSpace(call.ToolCallsJSON); raw != "" && json.Valid([]byte(raw)) {
		detail.ToolCalls = json.RawMessage(raw)
	}
	feedback, err := s.loadDebugFeedback(r.Context(), id)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail.Feedback = feedback
	writeAPIJSON(w, http.StatusOK, detail)
}

func (s *Server) writeDispatchDebugDetail(w http.ResponseWriter, r *http.Request, id string) {
	dispatch, err := s.debugStore.SDLCDispatch(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrSDLCNotFound) {
			writeAPIError(w, http.StatusNotFound, err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	source := dispatchSource(dispatch)
	rawEvents, err := s.debugStore.SDLCDispatchEvents(r.Context(), id)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	events, redacted := sanitizeDispatchEvents(rawEvents)
	detail := debugCallDetail{
		debugCallItem:     debugItemFromDispatch(dispatch, source),
		RawRequest:        dispatch.PromptText,
		OutputText:        dispatchResultText(rawEvents),
		Events:            events,
		PromptHash:        dispatch.PromptHash,
		Cwd:               dispatch.Cwd,
		ReasoningRedacted: redacted || dispatchUsageHasReasoning(dispatch.Usage),
	}
	feedback, err := s.loadDebugFeedback(r.Context(), id)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail.Feedback = feedback
	writeAPIJSON(w, http.StatusOK, detail)
}

func isBuiltinExecutor(executor string) bool {
	return executor == llm.ExecutorChatWeb || executor == llm.ExecutorChatCLI || executor == "silphium-chat"
}

func debugSourceLabel(source string) string {
	switch source {
	case llm.ExecutorChatWeb:
		return "Silphium Chat · Web"
	case llm.ExecutorChatCLI:
		return "Silphium Chat · CLI"
	case llm.ExecutorQoderCN:
		return "QoderCN"
	case "silphium-chat":
		return "Silphium Chat"
	default:
		if source == "" {
			return "Silphium Chat"
		}
		return source
	}
}

func debugCacheHitRate(promptTokens, cachedTokens int) float64 {
	if promptTokens <= 0 {
		return 0
	}
	return float64(cachedTokens) / float64(promptTokens)
}

func joinNonEmpty(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			kept = append(kept, strings.TrimSpace(p))
		}
	}
	return strings.Join(kept, ": ")
}

func debugItemFromSummary(row store.DebugCallSummary) debugCallItem {
	source := strings.TrimSpace(row.Executor)
	if source == "" {
		source = "silphium-chat"
	}
	return debugCallItem{
		ID:               row.ID,
		Source:           source,
		SourceLabel:      debugSourceLabel(source),
		Kind:             debugKindForSource(source),
		SessionID:        row.SessionID,
		TurnID:           row.TurnID,
		Model:            row.Model,
		Status:           row.Status,
		Error:            joinNonEmpty(row.ErrorCode, row.ErrorMessage),
		LatencyMS:        row.LatencyMS,
		TTFTMS:           row.TTFTMS,
		FinishReason:     row.FinishReason,
		PromptChars:      row.PromptChars,
		SystemChars:      row.SystemChars,
		MessagesCount:    row.MessagesCount,
		ToolsCount:       row.ToolsCount,
		OutputChars:      row.OutputChars,
		ToolCallCount:    row.ToolCallCount,
		PromptTokens:     row.PromptTokens,
		CompletionTokens: row.CompletionTokens,
		TotalTokens:      row.TotalTokens,
		CachedTokens:     row.CachedTokens,
		CacheWriteTokens: row.CacheWriteTokens,
		CacheHitRate:     debugCacheHitRate(row.PromptTokens, row.CachedTokens),
		CreatedAt:        row.CreatedAt,
	}
}

func debugKindForSource(source string) string {
	if source == llm.ExecutorQoderCN {
		return "agent"
	}
	return "llm"
}

func dispatchSource(d sdlc.Dispatch) string {
	if source := strings.TrimSpace(d.DriverKey); source != "" {
		return source
	}
	return llm.ExecutorQoderCN
}

func debugItemFromDispatch(d sdlc.Dispatch, source string) debugCallItem {
	prompt, completion, total, cached, cacheWrite := dispatchUsage(d)
	return debugCallItem{
		ID:               d.ID,
		Source:           source,
		SourceLabel:      debugSourceLabel(source),
		Kind:             "agent",
		SessionID:        d.SessionID,
		WorkItemID:       d.WorkItemID,
		Stage:            string(d.Stage),
		Model:            d.Model,
		Status:           string(d.Status),
		Error:            d.Error,
		LatencyMS:        dispatchLatencyMS(d),
		PromptChars:      utf8.RuneCountInString(d.PromptText),
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TotalTokens:      total,
		CachedTokens:     cached,
		CacheWriteTokens: cacheWrite,
		CacheHitRate:     debugCacheHitRate(prompt, cached),
		CreatedAt:        d.CreatedAt,
	}
}

func dispatchLatencyMS(d sdlc.Dispatch) int64 {
	if d.StartedAt.IsZero() {
		return 0
	}
	end := d.CreatedAt
	if d.CompletedAt != nil {
		end = *d.CompletedAt
	} else if d.Status == sdlc.DispatchRunning {
		end = time.Now().UTC()
	}
	if end.Before(d.StartedAt) {
		return 0
	}
	return end.Sub(d.StartedAt).Milliseconds()
}

func dispatchUsage(d sdlc.Dispatch) (prompt, completion, total, cached, cacheWrite int) {
	usage := d.Usage
	if len(usage) == 0 {
		return 0, 0, 0, 0, 0
	}
	prompt = usageNumber(usage, "prompt_tokens", "input_tokens")
	completion = usageNumber(usage, "completion_tokens", "output_tokens")
	total = usageNumber(usage, "total_tokens")
	if total == 0 {
		total = prompt + completion
	}
	cached = usageNumber(usage, "prompt_cache_hit_tokens", "cached_tokens", "cache_read_input_tokens", "cache_read_tokens")
	cacheWrite = usageNumber(usage, "cache_write_tokens", "cache_creation_input_tokens")
	if details, ok := usage["prompt_tokens_details"].(map[string]any); ok {
		if cached == 0 {
			cached = usageNumber(details, "cached_tokens")
		}
		if cacheWrite == 0 {
			cacheWrite = usageNumber(details, "cache_write_tokens")
		}
	}
	return prompt, completion, total, cached, cacheWrite
}

func usageNumber(m map[string]any, keys ...string) int {
	for _, key := range keys {
		v, ok := m[key]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case int:
			return n
		case int64:
			return int(n)
		case float64:
			return int(n)
		case json.Number:
			if i, err := n.Int64(); err == nil {
				return int(i)
			}
		case string:
			if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				return i
			}
		}
	}
	return 0
}

func dispatchUsageHasReasoning(usage map[string]any) bool {
	if len(usage) == 0 {
		return false
	}
	for _, key := range []string{"reasoning_content", "reasoning", "thinking", "reasoning_details"} {
		if _, ok := usage[key]; ok {
			return true
		}
	}
	return false
}

func dispatchResultText(events []sdlc.DispatchEvent) string {
	var text strings.Builder
	for _, ev := range events {
		if ev.Type != string(driver.EventText) && ev.Type != string(driver.EventResult) {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			continue
		}
		if s, ok := payload["text"].(string); ok && s != "" {
			if ev.Type == string(driver.EventResult) {
				text.Reset()
			}
			text.WriteString(s)
		}
	}
	return text.String()
}

func sanitizeDispatchEvents(events []sdlc.DispatchEvent) ([]debugEvent, bool) {
	out := make([]debugEvent, 0, len(events))
	redacted := false
	for _, ev := range events {
		if ev.Type == string(driver.EventThinking) || strings.EqualFold(ev.Type, "thinking") {
			redacted = true
			continue
		}
		var payload map[string]any
		if len(ev.Payload) > 0 {
			_ = json.Unmarshal(ev.Payload, &payload)
		}
		if payload != nil && stripReasoningMap(payload) {
			redacted = true
		}
		out = append(out, debugEvent{
			Seq:       ev.Seq,
			Type:      ev.Type,
			Payload:   payload,
			CreatedAt: ev.CreatedAt,
		})
	}
	return out, redacted
}

func stripReasoningMap(m map[string]any) bool {
	keys := []string{"reasoning_content", "reasoning", "reasoning_details", "thinking", "thinking_blocks", "thoughts"}
	changed := false
	for _, key := range keys {
		if _, ok := m[key]; ok {
			delete(m, key)
			changed = true
		}
	}
	for _, v := range m {
		switch child := v.(type) {
		case map[string]any:
			if stripReasoningMap(child) {
				changed = true
			}
		case []any:
			for _, item := range child {
				if nested, ok := item.(map[string]any); ok && stripReasoningMap(nested) {
					changed = true
				}
			}
		}
	}
	return changed
}

func summarizeDebugItems(items []debugCallItem) debugSummary {
	summary := debugSummary{
		Total:        len(items),
		BySource:     map[string]int{},
		FeedbackTags: []debugTagCount{},
		Signals:      []debugSignal{},
	}
	var latencies, ttfts []int64
	var latSum, ttftSum float64
	var genTokens, genMS int64
	var promptCharsSum, systemCharsSum, messagesSum, toolsSum float64
	var promptCharsN, systemCharsN, messagesN, toolsN int
	tagCounts := map[string]int{}
	for _, item := range items {
		summary.BySource[item.Source]++
		summary.PromptTokens += item.PromptTokens
		summary.CompletionTokens += item.CompletionTokens
		summary.CachedTokens += item.CachedTokens
		switch item.Status {
		case "", "ok", "completed", "running":
		default:
			summary.Errors++
		}
		if item.LatencyMS > 0 {
			latencies = append(latencies, item.LatencyMS)
			latSum += float64(item.LatencyMS)
		}
		if item.TTFTMS > 0 {
			ttfts = append(ttfts, item.TTFTMS)
			ttftSum += float64(item.TTFTMS)
		}
		if item.CompletionTokens > 0 && item.LatencyMS > 0 {
			gen := item.LatencyMS
			if item.TTFTMS > 0 && item.TTFTMS < item.LatencyMS {
				gen = item.LatencyMS - item.TTFTMS
			}
			genTokens += int64(item.CompletionTokens)
			genMS += gen
		}
		if item.PromptChars > 0 {
			promptCharsSum += float64(item.PromptChars)
			promptCharsN++
		}
		if item.Kind == "llm" && item.MessagesCount > 0 {
			systemCharsSum += float64(item.SystemChars)
			systemCharsN++
			messagesSum += float64(item.MessagesCount)
			messagesN++
			toolsSum += float64(item.ToolsCount)
			toolsN++
		}
		if item.FinishReason == "length" {
			summary.Truncated++
		}
		if item.Kind == "llm" && item.MessagesCount > 0 && item.OutputChars == 0 && item.ToolCallCount == 0 {
			switch item.Status {
			case "", "ok":
				summary.EmptyOutputs++
			}
		}
		summary.ToolCalls += item.ToolCallCount
		if item.Feedback != nil && item.Feedback.Rating != "" {
			summary.FeedbackTotal++
			switch item.Feedback.Rating {
			case "good":
				summary.PositiveFeedback++
			case "bad":
				summary.NegativeFeedback++
			}
			for _, tag := range item.Feedback.Tags {
				tagCounts[tag]++
			}
		}
	}
	if summary.Total > 0 {
		total := float64(summary.Total)
		summary.ErrorRate = float64(summary.Errors) / total
		summary.AvgPromptTokens = round1(float64(summary.PromptTokens) / total)
		summary.AvgCompletionTokens = round1(float64(summary.CompletionTokens) / total)
		summary.FeedbackRate = float64(summary.FeedbackTotal) / total
	}
	if votes := summary.PositiveFeedback + summary.NegativeFeedback; votes > 0 {
		summary.PositiveRate = float64(summary.PositiveFeedback) / float64(votes)
	}
	if len(latencies) > 0 {
		summary.AvgLatencyMS = round1(latSum / float64(len(latencies)))
		summary.P50LatencyMS = debugPercentile(latencies, 0.50)
		summary.P95LatencyMS = debugPercentile(latencies, 0.95)
	}
	if len(ttfts) > 0 {
		summary.AvgTTFTMS = round1(ttftSum / float64(len(ttfts)))
		summary.P95TTFTMS = debugPercentile(ttfts, 0.95)
	}
	if genMS > 0 {
		summary.OutputTPS = round1(float64(genTokens) / (float64(genMS) / 1000))
	}
	if promptCharsN > 0 {
		summary.AvgPromptChars = round1(promptCharsSum / float64(promptCharsN))
	}
	if systemCharsN > 0 {
		summary.AvgSystemChars = round1(systemCharsSum / float64(systemCharsN))
	}
	if messagesN > 0 {
		summary.AvgMessages = round1(messagesSum / float64(messagesN))
	}
	if toolsN > 0 {
		summary.AvgTools = round1(toolsSum / float64(toolsN))
	}
	summary.CacheHitRate = debugCacheHitRate(summary.PromptTokens, summary.CachedTokens)

	tags := make([]debugTagCount, 0, len(tagCounts))
	for tag, count := range tagCounts {
		tags = append(tags, debugTagCount{Tag: tag, Count: count})
	}
	sort.Slice(tags, func(i, j int) bool {
		if tags[i].Count != tags[j].Count {
			return tags[i].Count > tags[j].Count
		}
		return tags[i].Tag < tags[j].Tag
	})
	if len(tags) > 8 {
		tags = tags[:8]
	}
	summary.FeedbackTags = tags
	summary.Signals = debugSignals(summary)
	return summary
}

func debugPercentile(values []int64, p float64) int64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func debugSignals(summary debugSummary) []debugSignal {
	signals := []debugSignal{}
	if summary.Errors > 0 {
		level := "info"
		if summary.ErrorRate >= 0.1 {
			level = "warn"
		}
		signals = append(signals, debugSignal{
			Level:  level,
			Title:  fmt.Sprintf("失败或中断 %d 次", summary.Errors),
			Detail: fmt.Sprintf("失败率 %.0f%%，查看失败调用的错误码与上游响应以定位问题。", summary.ErrorRate*100),
		})
	}
	if summary.NegativeFeedback > 0 {
		detail := "查看对应调用的提示词与输出，补充问题标签便于归类。"
		if len(summary.FeedbackTags) > 0 {
			top := summary.FeedbackTags
			if len(top) > 3 {
				top = top[:3]
			}
			parts := make([]string, 0, len(top))
			for _, tag := range top {
				parts = append(parts, fmt.Sprintf("%s（%d）", tag.Tag, tag.Count))
			}
			detail = "主要问题标签：" + strings.Join(parts, "、") + "。"
		}
		signals = append(signals, debugSignal{
			Level:  "warn",
			Title:  fmt.Sprintf("收到 %d 条负反馈", summary.NegativeFeedback),
			Detail: detail,
		})
	}
	if summary.Truncated > 0 {
		signals = append(signals, debugSignal{
			Level:  "warn",
			Title:  fmt.Sprintf("输出截断 %d 次", summary.Truncated),
			Detail: "finish_reason=length，检查上下文长度与 max_tokens 配置。",
		})
	}
	if summary.EmptyOutputs > 0 {
		signals = append(signals, debugSignal{
			Level:  "info",
			Title:  fmt.Sprintf("空响应 %d 次", summary.EmptyOutputs),
			Detail: "成功返回但既无文本也无工具调用，检查提示词、模型能力与工具定义。",
		})
	}
	if summary.PromptTokens >= 1000 && summary.CacheHitRate < 0.2 {
		signals = append(signals, debugSignal{
			Level:  "info",
			Title:  fmt.Sprintf("缓存命中率偏低（%.0f%%）", summary.CacheHitRate*100),
			Detail: "提示词前缀可能不稳定；固定 system 与工具定义有助于提高缓存命中。",
		})
	}
	return signals
}
