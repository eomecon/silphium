package llm

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"
)

// Execution sources shown in the debug view. They name the path that actually
// produced the call, not a session's configured CLI profile.
const (
	ExecutorChatWeb = "silphium-chat-web"
	ExecutorChatCLI = "silphium-chat-cli"
	ExecutorQoderCN = "qodercn"
)

// maxTraceBytes bounds each captured request/response. Prompts are already
// large; keeping a full copy indefinitely would turn the debug table into a
// second transcript store.
const maxTraceBytes = 1 << 20

// Usage is the token accounting parsed from one model response.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CachedTokens     int
	CacheWriteTokens int
}

// CacheHitRate is the share of prompt tokens served from cache, in [0, 1].
func (u Usage) CacheHitRate() float64 {
	if u.PromptTokens <= 0 {
		return 0
	}
	return float64(u.CachedTokens) / float64(u.PromptTokens)
}

// CallMeta identifies the executor and conversation that caused a model call.
type CallMeta struct {
	Executor  string
	SessionID string
	TurnID    string
}

// Call is one captured model request/response pair.
type Call struct {
	CreatedAt         time.Time
	Executor          string
	SessionID         string
	TurnID            string
	Model             string
	Endpoint          string
	HTTPStatus        int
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
	RequestJSON       string
	ResponseRaw       string
	OutputText        string
	ToolCalls         []ToolCall
	Usage             Usage
	RequestTruncated  bool
	ResponseTruncated bool
	ReasoningRedacted bool
}

// Observer receives finished calls. The model client calls it on the stream's
// goroutine, so implementations must not block: persist through a buffer.
type Observer interface {
	ObserveCall(Call)
}

// ObserverFunc adapts a function to Observer.
type ObserverFunc func(Call)

func (f ObserverFunc) ObserveCall(call Call) { f(call) }

type observerContextKey struct{}
type metaContextKey struct{}

// WithObserver attaches a call observer to ctx.
func WithObserver(ctx context.Context, observer Observer) context.Context {
	if observer == nil {
		return ctx
	}
	return context.WithValue(ctx, observerContextKey{}, observer)
}

// WithCallMeta attaches executor/session metadata to ctx.
func WithCallMeta(ctx context.Context, meta CallMeta) context.Context {
	return context.WithValue(ctx, metaContextKey{}, meta)
}

func observerFromContext(ctx context.Context) Observer {
	if ctx == nil {
		return nil
	}
	observer, _ := ctx.Value(observerContextKey{}).(Observer)
	return observer
}

func callMetaFromContext(ctx context.Context) CallMeta {
	if ctx == nil {
		return CallMeta{}
	}
	meta, _ := ctx.Value(metaContextKey{}).(CallMeta)
	return meta
}

type callTrace struct {
	observer          Observer
	call              Call
	started           time.Time
	response          strings.Builder
	output            strings.Builder
	outputChars       int
	requestTruncated  bool
	responseTruncated bool
	reasoningRedacted bool
	done              bool
}

type traceRequestShape struct {
	Messages []struct {
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		ToolCalls []struct {
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"messages"`
	Tools []json.RawMessage `json:"tools"`
}

func requestShape(body []byte) traceRequestShape {
	var shape traceRequestShape
	_ = json.Unmarshal(body, &shape)
	return shape
}

func contentChars(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return utf8.RuneCountInString(text)
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		total := 0
		for _, part := range parts {
			total += utf8.RuneCountInString(part.Text)
		}
		return total
	}
	return utf8.RuneCountInString(string(raw))
}

func traceFromContext(ctx context.Context, model, endpoint string, body []byte) *callTrace {
	observer := observerFromContext(ctx)
	if observer == nil {
		return nil
	}
	meta := callMetaFromContext(ctx)
	now := time.Now().UTC()
	shape := requestShape(body)
	promptChars, systemChars := 0, 0
	for _, m := range shape.Messages {
		chars := contentChars(m.Content)
		for _, call := range m.ToolCalls {
			chars += utf8.RuneCountInString(call.Function.Name) + utf8.RuneCountInString(call.Function.Arguments)
		}
		promptChars += chars
		if m.Role == "system" || m.Role == "developer" {
			systemChars += contentChars(m.Content)
		}
	}
	request, truncated := truncateUTF8(string(body), maxTraceBytes)
	return &callTrace{
		observer: observer,
		started:  now,
		call: Call{
			CreatedAt:        now,
			Executor:         meta.Executor,
			SessionID:        meta.SessionID,
			TurnID:           meta.TurnID,
			Model:            model,
			Endpoint:         endpoint,
			PromptChars:      promptChars,
			SystemChars:      systemChars,
			MessagesCount:    len(shape.Messages),
			ToolsCount:       len(shape.Tools),
			RequestJSON:      request,
			RequestTruncated: truncated,
		},
	}
}

func (t *callTrace) responseLine(line string) {
	if t == nil || t.responseTruncated {
		return
	}
	clean, redacted := sanitizeSSELine(line)
	if redacted {
		t.reasoningRedacted = true
	}
	if t.response.Len()+len(clean)+1 > maxTraceBytes {
		remaining := maxTraceBytes - t.response.Len() - len("\n[truncated]\n")
		if remaining > 0 {
			part, _ := truncateUTF8(clean, remaining)
			t.response.WriteString(part)
		}
		t.response.WriteString("\n[truncated]\n")
		t.responseTruncated = true
		return
	}
	t.response.WriteString(clean)
	t.response.WriteByte('\n')
}

func (t *callTrace) firstToken() {
	if t == nil || t.call.TTFTMS > 0 {
		return
	}
	elapsed := time.Since(t.started).Milliseconds()
	if elapsed <= 0 {
		elapsed = 1
	}
	t.call.TTFTMS = elapsed
}

func (t *callTrace) recordDelta(content string) {
	if t == nil || content == "" {
		return
	}
	t.outputChars += utf8.RuneCountInString(content)
	if t.output.Len() >= maxTraceBytes {
		return
	}
	remaining := maxTraceBytes - t.output.Len()
	part, _ := truncateUTF8(content, remaining)
	t.output.WriteString(part)
}

func (t *callTrace) usage(u Usage) {
	if t == nil {
		return
	}
	t.call.Usage = u
}

func (t *callTrace) finish(status, code, message, finishReason string, calls []ToolCall) {
	if t == nil || t.done {
		return
	}
	t.done = true
	if status == "" {
		status = "ok"
	}
	t.call.Status = status
	t.call.ErrorCode = code
	t.call.ErrorMessage = message
	t.call.LatencyMS = time.Since(t.started).Milliseconds()
	if t.call.LatencyMS < t.call.TTFTMS {
		t.call.LatencyMS = t.call.TTFTMS
	}
	t.call.FinishReason = finishReason
	t.call.OutputChars = t.outputChars
	t.call.ToolCallCount = len(calls)
	t.call.ResponseRaw = t.response.String()
	t.call.ResponseTruncated = t.responseTruncated
	t.call.OutputText = t.output.String()
	t.call.ToolCalls = calls
	t.call.ReasoningRedacted = t.reasoningRedacted
	t.call.RequestTruncated = t.requestTruncated
	t.observer.ObserveCall(t.call)
}

// wireUsage covers OpenAI chat usage, including cached-token extensions, plus
// the Anthropic field names some compatible endpoints return.
type wireUsage struct {
	PromptTokens         int              `json:"prompt_tokens"`
	CompletionTokens     int              `json:"completion_tokens"`
	TotalTokens          int              `json:"total_tokens"`
	PromptCacheHitTokens int              `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails  *wireUsageDetail `json:"prompt_tokens_details"`
	InputTokens          int              `json:"input_tokens"`
	OutputTokens         int              `json:"output_tokens"`
	CacheReadInputTokens int              `json:"cache_read_input_tokens"`
	CacheCreationTokens  int              `json:"cache_creation_input_tokens"`
}

type wireUsageDetail struct {
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

func (u *wireUsage) canonical() Usage {
	if u == nil {
		return Usage{}
	}
	prompt := u.PromptTokens
	if prompt == 0 {
		prompt = u.InputTokens
	}
	completion := u.CompletionTokens
	if completion == 0 {
		completion = u.OutputTokens
	}
	cached := u.PromptCacheHitTokens
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		cached = u.PromptTokensDetails.CachedTokens
	}
	if cached == 0 {
		cached = u.CacheReadInputTokens
	}
	cacheWrite := u.CacheCreationTokens
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CacheWriteTokens > 0 {
		cacheWrite = u.PromptTokensDetails.CacheWriteTokens
	}
	total := u.TotalTokens
	if total == 0 {
		total = prompt + completion
	}
	return Usage{
		PromptTokens:     prompt,
		CompletionTokens: completion,
		TotalTokens:      total,
		CachedTokens:     cached,
		CacheWriteTokens: cacheWrite,
	}
}

var reasoningKeys = []string{
	"reasoning_content",
	"reasoning",
	"reasoning_details",
	"thinking",
	"thinking_blocks",
	"thoughts",
}

// sanitizeSSELine keeps the raw data line byte-for-byte when it carries no
// provider reasoning. When it does, the reasoning fields are removed and the
// frame is re-encoded: raw capture must never become a second leak path for
// content streamFrame deliberately refuses to decode.
func sanitizeSSELine(line string) (string, bool) {
	data, ok := sseData(line)
	if !ok || data == "" || data == "[DONE]" {
		return line, false
	}
	var payload any
	if err := json.Unmarshal([]byte(data), &payload); err != nil {
		for _, key := range reasoningKeys {
			if strings.Contains(line, `"`+key+`"`) {
				return "[redacted malformed frame containing " + key + "]", true
			}
		}
		return line, false
	}
	if !removeReasoningFields(&payload) {
		return line, false
	}
	clean, err := json.Marshal(payload)
	if err != nil {
		return "[redacted reasoning frame]", true
	}
	return "data: " + string(clean), true
}

func removeReasoningFields(value *any) bool {
	changed := false
	switch v := (*value).(type) {
	case map[string]any:
		for _, key := range reasoningKeys {
			if _, exists := v[key]; exists {
				delete(v, key)
				changed = true
			}
		}
		for _, child := range v {
			c := any(child)
			if removeReasoningFields(&c) {
				changed = true
			}
		}
	case []any:
		for i := range v {
			if removeReasoningFields(&v[i]) {
				changed = true
			}
		}
	}
	return changed
}

func truncateUTF8(s string, limit int) (string, bool) {
	if len(s) <= limit {
		return s, false
	}
	if limit <= 0 {
		return "", true
	}
	b := []byte(s[:limit])
	for len(b) > 0 {
		r, size := utf8.DecodeLastRune(b)
		if r == utf8.RuneError && size == 1 {
			b = b[:len(b)-1]
			continue
		}
		break
	}
	return string(b), true
}
