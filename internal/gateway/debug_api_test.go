package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/store"
)

type fakeDebugStore struct {
	summaries    []store.DebugCallSummary
	calls        map[string]store.DebugCall
	recorded     []store.DebugCall
	dispatches   []sdlc.Dispatch
	dispatchByID map[string]sdlc.Dispatch
	events       map[string][]sdlc.DispatchEvent
	feedback     map[string]store.DebugFeedback
	pruned       int
	listErr      error
}

func (f *fakeDebugStore) DebugCallSummaries(ctx context.Context, since time.Time, executor string, limit int) ([]store.DebugCallSummary, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if executor == "" {
		return f.summaries, nil
	}
	var out []store.DebugCallSummary
	for _, row := range f.summaries {
		if row.Executor == executor {
			out = append(out, row)
		}
	}
	return out, nil
}

func (f *fakeDebugStore) DebugCall(ctx context.Context, id string) (store.DebugCall, error) {
	call, ok := f.calls[id]
	if !ok {
		return store.DebugCall{}, store.ErrDebugCallNotFound
	}
	return call, nil
}

func (f *fakeDebugStore) RecentSDLCDispatches(ctx context.Context, limit int) ([]sdlc.Dispatch, error) {
	return f.dispatches, nil
}

func (f *fakeDebugStore) SDLCDispatch(ctx context.Context, id string) (sdlc.Dispatch, error) {
	d, ok := f.dispatchByID[id]
	if !ok {
		return sdlc.Dispatch{}, store.ErrSDLCNotFound
	}
	return d, nil
}

func (f *fakeDebugStore) SDLCDispatchEvents(ctx context.Context, dispatchID string) ([]sdlc.DispatchEvent, error) {
	return f.events[dispatchID], nil
}

func (f *fakeDebugStore) DebugFeedbackFor(ctx context.Context, callIDs []string) (map[string]store.DebugFeedback, error) {
	out := map[string]store.DebugFeedback{}
	for _, id := range callIDs {
		if fb, ok := f.feedback[id]; ok {
			out[id] = fb
		}
	}
	return out, nil
}

func (f *fakeDebugStore) SaveDebugFeedback(ctx context.Context, fb store.DebugFeedback) error {
	if f.feedback == nil {
		f.feedback = map[string]store.DebugFeedback{}
	}
	if fb.Rating == "" {
		delete(f.feedback, fb.CallID)
		return nil
	}
	fb.UpdatedAt = time.Now().UTC()
	f.feedback[fb.CallID] = fb
	return nil
}

func (f *fakeDebugStore) PruneDebugCalls(ctx context.Context, before time.Time) error {
	f.pruned++
	return nil
}

func (f *fakeDebugStore) RecordDebugCall(ctx context.Context, call store.DebugCall) error {
	f.recorded = append(f.recorded, call)
	return nil
}

func newDebugTestServer(ds *fakeDebugStore) http.Handler {
	s := &Server{debugStore: ds}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/debug/calls", s.handleDebugCalls)
	mux.HandleFunc("GET /api/debug/calls/{id}", s.handleDebugCallDetail)
	mux.HandleFunc("PUT /api/debug/calls/{id}/feedback", s.handleDebugFeedback)
	return mux
}

func debugFixture() *fakeDebugStore {
	now := time.Now().UTC()
	completed := now.Add(-20 * time.Minute)
	ds := &fakeDebugStore{
		summaries: []store.DebugCallSummary{
			{
				ID:               "debug_call:c1",
				CreatedAt:        now.Add(-time.Hour),
				Executor:         llm.ExecutorChatWeb,
				SessionID:        "sess-1",
				TurnID:           "turn-1",
				Model:            "web-model",
				Status:           "ok",
				LatencyMS:        120,
				TTFTMS:           30,
				FinishReason:     "stop",
				PromptChars:      120,
				SystemChars:      40,
				MessagesCount:    2,
				ToolsCount:       1,
				OutputChars:      5,
				ToolCallCount:    1,
				PromptTokens:     100,
				CompletionTokens: 10,
				TotalTokens:      110,
				CachedTokens:     50,
			},
		},
		calls: map[string]store.DebugCall{
			"debug_call:c1": {
				ID:                "debug_call:c1",
				CreatedAt:         now.Add(-time.Hour),
				Executor:          llm.ExecutorChatWeb,
				SessionID:         "sess-1",
				TurnID:            "turn-1",
				Model:             "web-model",
				Endpoint:          "http://upstream/v1",
				Status:            "ok",
				LatencyMS:         120,
				TTFTMS:            30,
				FinishReason:      "stop",
				PromptChars:       120,
				SystemChars:       40,
				MessagesCount:     2,
				ToolsCount:        1,
				OutputChars:       5,
				ToolCallCount:     1,
				PromptTokens:      100,
				CompletionTokens:  10,
				TotalTokens:       110,
				CachedTokens:      50,
				RawRequest:        `{"model":"web-model","messages":[{"role":"user","content":"hi"}]}`,
				RawResponse:       "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n",
				OutputText:        "hello",
				ToolCallsJSON:     `[{"id":"call-1","name":"search","arguments":"{}"}]`,
				ReasoningRedacted: true,
			},
		},
		dispatchByID: map[string]sdlc.Dispatch{},
		events:       map[string][]sdlc.DispatchEvent{},
		feedback:     map[string]store.DebugFeedback{},
	}
	dispatch := sdlc.Dispatch{
		ID:          "dispatch:d1",
		WorkItemID:  "work_item:w1",
		DriverKey:   llm.ExecutorQoderCN,
		Stage:       sdlc.StageImplementation,
		Status:      sdlc.DispatchCompleted,
		SessionID:   "qoder-sess",
		Model:       "qoder-model",
		PromptText:  "raw qoder prompt",
		PromptHash:  "hash-1",
		Cwd:         "/tmp/project",
		CreatedAt:   now.Add(-30 * time.Minute),
		StartedAt:   now.Add(-25 * time.Minute),
		CompletedAt: &completed,
		Usage: map[string]any{
			"input_tokens":            float64(200),
			"output_tokens":           float64(20),
			"total_tokens":            float64(220),
			"cache_read_input_tokens": float64(150),
		},
	}
	ds.dispatches = []sdlc.Dispatch{dispatch}
	ds.dispatchByID["dispatch:d1"] = dispatch
	ds.events["dispatch:d1"] = []sdlc.DispatchEvent{
		{Seq: 1, Type: string(driver.EventThinking), Payload: json.RawMessage(`{"text":"hidden thoughts"}`)},
		{Seq: 2, Type: string(driver.EventText), Payload: json.RawMessage(`{"text":"working"}`)},
		{Seq: 3, Type: string(driver.EventResult), Payload: json.RawMessage(`{"text":"done","reasoning_content":"nested secret"}`)},
	}
	return ds
}

func TestDebugCallsListMergesSourcesAndComputesCacheRate(t *testing.T) {
	h := newDebugTestServer(debugFixture())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Calls         []debugCallItem `json:"calls"`
		Summary       debugSummary    `json:"summary"`
		RetentionDays int             `json:"retention_days"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.RetentionDays != 7 {
		t.Fatalf("retention_days = %d", body.RetentionDays)
	}
	if len(body.Calls) != 2 {
		t.Fatalf("calls = %+v", body.Calls)
	}
	if body.Calls[0].Source != llm.ExecutorQoderCN || body.Calls[0].Kind != "agent" || body.Calls[0].SourceLabel != "QoderCN" {
		t.Fatalf("first call = %+v", body.Calls[0])
	}
	if body.Calls[0].PromptTokens != 200 || body.Calls[0].CompletionTokens != 20 || body.Calls[0].CachedTokens != 150 {
		t.Fatalf("dispatch tokens = %+v", body.Calls[0])
	}
	if body.Calls[0].CacheHitRate != 0.75 {
		t.Fatalf("dispatch cache rate = %v", body.Calls[0].CacheHitRate)
	}
	if body.Calls[0].LatencyMS != 5*60*1000 {
		t.Fatalf("dispatch latency = %d", body.Calls[0].LatencyMS)
	}
	if body.Calls[1].Source != llm.ExecutorChatWeb || body.Calls[1].Kind != "llm" {
		t.Fatalf("second call = %+v", body.Calls[1])
	}
	if body.Summary.Total != 2 || body.Summary.PromptTokens != 300 || body.Summary.CachedTokens != 200 {
		t.Fatalf("summary = %+v", body.Summary)
	}
	if body.Summary.CacheHitRate < 0.666 || body.Summary.CacheHitRate > 0.667 {
		t.Fatalf("summary cache rate = %v", body.Summary.CacheHitRate)
	}
	if body.Summary.BySource[llm.ExecutorChatWeb] != 1 || body.Summary.BySource[llm.ExecutorQoderCN] != 1 {
		t.Fatalf("by_source = %+v", body.Summary.BySource)
	}
	if body.Calls[0].PromptChars != 16 || body.Calls[1].PromptChars != 120 || body.Calls[1].TTFTMS != 30 ||
		body.Calls[1].FinishReason != "stop" || body.Calls[1].OutputChars != 5 || body.Calls[1].ToolCallCount != 1 {
		t.Fatalf("call metrics = %+v / %+v", body.Calls[0], body.Calls[1])
	}
	if body.Summary.AvgTTFTMS != 30 || body.Summary.P95TTFTMS != 30 ||
		body.Summary.AvgPromptChars != 68 || body.Summary.AvgSystemChars != 40 ||
		body.Summary.AvgMessages != 2 || body.Summary.AvgTools != 1 {
		t.Fatalf("summary metrics = %+v", body.Summary)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls?executor=qodercn", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("filter status = %d", w.Code)
	}
	body.Calls = nil
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode filtered: %v", err)
	}
	if len(body.Calls) != 1 || body.Calls[0].Source != llm.ExecutorQoderCN {
		t.Fatalf("filtered calls = %+v", body.Calls)
	}
}

func TestDebugCallsListMarksQoderSummaryAsAgent(t *testing.T) {
	ds := &fakeDebugStore{
		summaries: []store.DebugCallSummary{{
			ID:            "debug_call:q1",
			CreatedAt:     time.Now().Add(-time.Minute),
			Executor:      llm.ExecutorQoderCN,
			SessionID:     "s1",
			TurnID:        "t1",
			Model:         "silphium",
			Status:        "completed",
			ToolCallCount: 2,
		}},
		calls: map[string]store.DebugCall{},
	}
	s := &Server{debugStore: ds}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Calls []debugCallItem `json:"calls"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Calls) != 1 {
		t.Fatalf("calls = %+v", body.Calls)
	}
	call := body.Calls[0]
	if call.Source != llm.ExecutorQoderCN || call.Kind != "agent" || call.SourceLabel != "QoderCN" || call.ToolCallCount != 2 {
		t.Fatalf("qoder summary item = %+v", call)
	}
}

func TestDebugCallDetailBuiltinAndDispatch(t *testing.T) {
	h := newDebugTestServer(debugFixture())

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls/debug_call:c1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("builtin detail status = %d body=%s", w.Code, w.Body.String())
	}
	var builtin debugCallDetail
	if err := json.Unmarshal(w.Body.Bytes(), &builtin); err != nil {
		t.Fatalf("decode builtin: %v", err)
	}
	if builtin.Source != llm.ExecutorChatWeb || builtin.RawRequest == "" || builtin.RawResponse == "" ||
		builtin.OutputText != "hello" || !builtin.ReasoningRedacted {
		t.Fatalf("builtin detail = %+v", builtin)
	}
	if !strings.Contains(string(builtin.ToolCalls), `"name":"search"`) {
		t.Fatalf("tool_calls = %s", builtin.ToolCalls)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls/dispatch:d1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("dispatch detail status = %d body=%s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	if strings.Contains(raw, "hidden thoughts") || strings.Contains(raw, "nested secret") {
		t.Fatalf("dispatch detail leaked thinking: %s", raw)
	}
	var dispatch debugCallDetail
	if err := json.Unmarshal(w.Body.Bytes(), &dispatch); err != nil {
		t.Fatalf("decode dispatch: %v", err)
	}
	if dispatch.Source != llm.ExecutorQoderCN || dispatch.RawRequest != "raw qoder prompt" ||
		dispatch.OutputText != "done" || !dispatch.ReasoningRedacted {
		t.Fatalf("dispatch detail = %+v", dispatch)
	}
	if len(dispatch.Events) != 2 || dispatch.Events[0].Type != string(driver.EventText) {
		t.Fatalf("events = %+v", dispatch.Events)
	}
	if _, leaked := dispatch.Events[1].Payload["reasoning_content"]; leaked {
		t.Fatalf("event payload retained reasoning: %+v", dispatch.Events[1].Payload)
	}
}

func TestDebugCallDetailGuardsAndErrors(t *testing.T) {
	h := newDebugTestServer(debugFixture())

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls/turn:secret", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("arbitrary record status = %d", w.Code)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/debug/calls", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST list status = %d", w.Code)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls/debug_call:missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing builtin status = %d", w.Code)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls/dispatch:missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing dispatch status = %d", w.Code)
	}

	noStore := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/debug/calls", noStore.handleDebugCalls)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d", w.Code)
	}
}

func TestDebugFeedbackSaveListDetailAndClear(t *testing.T) {
	ds := debugFixture()
	h := newDebugTestServer(ds)
	req := httptest.NewRequest(http.MethodPut, "/api/debug/calls/debug_call:c1/feedback",
		strings.NewReader(`{"rating":" GOOD ","tags":["答非所问","不准确","不准确","","123456789012345678901234567890123"],"note":"  再看一下  "}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("save status = %d body=%s", w.Code, w.Body.String())
	}
	var saved struct {
		Feedback *debugFeedbackView `json:"feedback"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode save: %v", err)
	}
	if saved.Feedback == nil || saved.Feedback.Rating != "good" || saved.Feedback.Note != "再看一下" ||
		len(saved.Feedback.Tags) != 2 || saved.Feedback.Tags[0] != "答非所问" {
		t.Fatalf("saved feedback = %+v", saved.Feedback)
	}
	if saved.Feedback.UpdatedAt.IsZero() {
		t.Fatalf("feedback updated_at missing")
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d", w.Code)
	}
	var list struct {
		Calls   []debugCallItem `json:"calls"`
		Summary debugSummary    `json:"summary"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.Calls[1].Feedback == nil || list.Calls[1].Feedback.Rating != "good" {
		t.Fatalf("list feedback = %+v", list.Calls[1].Feedback)
	}
	if list.Summary.FeedbackTotal != 1 || list.Summary.PositiveFeedback != 1 || list.Summary.NegativeFeedback != 0 ||
		list.Summary.PositiveRate != 1 || len(list.Summary.FeedbackTags) != 2 {
		t.Fatalf("feedback summary = %+v", list.Summary)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/debug/calls/debug_call:c1", nil))
	var detail debugCallDetail
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.Feedback == nil || detail.Feedback.Rating != "good" {
		t.Fatalf("detail feedback = %+v", detail.Feedback)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/debug/calls/dispatch:d1/feedback",
		strings.NewReader(`{"rating":"bad","tags":["响应慢"],"note":"太慢"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("dispatch save status = %d body=%s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/debug/calls/debug_call:c1/feedback",
		strings.NewReader(`{"rating":"","tags":["忽略"],"note":"忽略"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("clear status = %d body=%s", w.Code, w.Body.String())
	}
	if _, exists := ds.feedback["debug_call:c1"]; exists {
		t.Fatalf("feedback not cleared: %+v", ds.feedback)
	}
}

func TestDebugFeedbackValidationAndErrors(t *testing.T) {
	h := newDebugTestServer(debugFixture())
	cases := []struct {
		name   string
		method string
		path   string
		body   string
		want   int
	}{
		{"method", http.MethodGet, "/api/debug/calls/debug_call:c1/feedback", "", http.StatusMethodNotAllowed},
		{"bad id", http.MethodPut, "/api/debug/calls/turn:x/feedback", `{"rating":"good"}`, http.StatusBadRequest},
		{"missing call", http.MethodPut, "/api/debug/calls/debug_call:missing/feedback", `{"rating":"good"}`, http.StatusNotFound},
		{"missing dispatch", http.MethodPut, "/api/debug/calls/dispatch:missing/feedback", `{"rating":"good"}`, http.StatusNotFound},
		{"bad json", http.MethodPut, "/api/debug/calls/debug_call:c1/feedback", `{`, http.StatusBadRequest},
		{"bad rating", http.MethodPut, "/api/debug/calls/debug_call:c1/feedback", `{"rating":"meh"}`, http.StatusBadRequest},
		{"long note", http.MethodPut, "/api/debug/calls/debug_call:c1/feedback", `{"rating":"good","note":"` + strings.Repeat("长", 2001) + `"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Fatalf("%s: status = %d want %d body=%s", tc.name, w.Code, tc.want, w.Body.String())
		}
	}

	noStore := &Server{}
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /api/debug/calls/{id}/feedback", noStore.handleDebugFeedback)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/debug/calls/debug_call:c1/feedback", strings.NewReader(`{}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d", w.Code)
	}
}

func TestDebugSummarySignalsAndPercentiles(t *testing.T) {
	items := []debugCallItem{
		{Kind: "llm", Source: llm.ExecutorChatWeb, LatencyMS: 1000, TTFTMS: 100, CompletionTokens: 90, PromptTokens: 2000, CachedTokens: 100, OutputChars: 100, Status: "ok"},
		{Kind: "llm", Source: llm.ExecutorChatWeb, LatencyMS: 3000, TTFTMS: 600, CompletionTokens: 0, PromptTokens: 2000, CachedTokens: 100, Status: "error", FinishReason: "length"},
		{Kind: "llm", Source: llm.ExecutorChatWeb, LatencyMS: 2000, PromptChars: 300, SystemChars: 100, MessagesCount: 3, ToolsCount: 2, Status: "ok", Feedback: &debugFeedbackView{Rating: "bad", Tags: []string{"答非所问"}}},
	}
	summary := summarizeDebugItems(items)
	if summary.Errors != 1 || summary.ErrorRate < 0.33 || summary.ErrorRate > 0.34 {
		t.Fatalf("errors = %+v", summary)
	}
	if summary.P50LatencyMS != 2000 || summary.P95LatencyMS != 3000 || summary.AvgLatencyMS != 2000 {
		t.Fatalf("latency = avg %v p50 %d p95 %d", summary.AvgLatencyMS, summary.P50LatencyMS, summary.P95LatencyMS)
	}
	if summary.AvgTTFTMS != 350 || summary.P95TTFTMS != 600 {
		t.Fatalf("ttft = avg %v p95 %d", summary.AvgTTFTMS, summary.P95TTFTMS)
	}
	if summary.OutputTPS <= 0 || summary.Truncated != 1 || summary.EmptyOutputs != 1 || summary.ToolCalls != 0 {
		t.Fatalf("quality = %+v", summary)
	}
	if summary.FeedbackTotal != 1 || summary.NegativeFeedback != 1 || summary.PositiveRate != 0 ||
		len(summary.FeedbackTags) != 1 || summary.FeedbackTags[0].Tag != "答非所问" {
		t.Fatalf("feedback = %+v", summary)
	}
	if summary.AvgPromptChars != 300 || summary.AvgSystemChars != 100 || summary.AvgMessages != 3 || summary.AvgTools != 2 {
		t.Fatalf("prompt shape = %+v", summary)
	}
	titles := map[string]bool{}
	for _, signal := range summary.Signals {
		titles[signal.Title] = true
	}
	for _, want := range []string{"失败或中断 1 次", "收到 1 条负反馈", "输出截断 1 次", "空响应 1 次", "缓存命中率偏低（5%）"} {
		if !titles[want] {
			t.Fatalf("missing signal %q in %+v", want, summary.Signals)
		}
	}
	if debugPercentile(nil, 0.95) != 0 || debugPercentile([]int64{5}, 0.95) != 5 {
		t.Fatalf("percentile edge cases failed")
	}
}

func TestSetDebugStorePrunes(t *testing.T) {
	ds := debugFixture()
	s := &Server{}
	if err := s.SetDebugStore(context.Background(), ds); err != nil {
		t.Fatalf("SetDebugStore: %v", err)
	}
	if ds.pruned != 1 || s.debugStore != ds {
		t.Fatalf("pruned=%d store=%v", ds.pruned, s.debugStore)
	}
	if err := s.SetDebugStore(context.Background(), nil); err != nil {
		t.Fatalf("SetDebugStore(nil): %v", err)
	}
}
