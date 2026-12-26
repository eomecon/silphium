package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/protocol"
	"github.com/eomecon/silphium/internal/service"
)

func TestMetricsTokenStatsByVendorAndModel(t *testing.T) {
	m := NewMetrics(10)
	m.RecordRequest(RequestRecord{
		Endpoint: "/v1/chat/completions",
		Status:   200,
		Vendor:   "deepseek",
		Model:    "deepseek-chat",
		Usage: protocol.Usage{
			PromptTokens:     100,
			CompletionTokens: 20,
			CachedTokens:     40,
			CacheWriteTokens: 10,
		},
	})
	m.RecordRequest(RequestRecord{
		Endpoint: "/v1/chat/completions",
		Status:   200,
		Vendor:   "deepseek",
		Model:    "deepseek-chat",
		Usage: protocol.Usage{
			PromptTokens:     50,
			CompletionTokens: 5,
			CachedTokens:     10,
		},
	})
	m.RecordRequest(RequestRecord{
		Endpoint: "/v1/messages",
		Status:   200,
		Model:    "kimi-k3",
		Usage: protocol.Usage{
			PromptTokens:     200,
			CompletionTokens: 30,
			CachedTokens:     100,
		},
	})
	m.RecordRequest(RequestRecord{Endpoint: "/v1/messages", Status: 500, ErrMsg: "boom"})

	s := m.Snapshot()
	if s.PromptTokens != 350 || s.CompletionTokens != 55 || s.CachedTokens != 150 || s.CacheWriteTokens != 10 {
		t.Fatalf("global tokens = prompt:%d completion:%d cached:%d write:%d",
			s.PromptTokens, s.CompletionTokens, s.CachedTokens, s.CacheWriteTokens)
	}
	if s.CacheHitRate != 150.0/350.0 {
		t.Fatalf("global hit rate = %v, want %v", s.CacheHitRate, 150.0/350.0)
	}

	ds := s.ByVendor["deepseek"]
	if ds == nil || ds.Requests != 2 || ds.PromptTokens != 150 || ds.CompletionTokens != 25 ||
		ds.CachedTokens != 50 || ds.CacheWriteTokens != 10 {
		t.Fatalf("deepseek stats = %+v", ds)
	}
	if ds.CacheHitRate != 50.0/150.0 {
		t.Fatalf("deepseek hit rate = %v", ds.CacheHitRate)
	}
	if s.ByVendor["unknown"] == nil || s.ByVendor["unknown"].Requests != 1 {
		t.Fatalf("unknown vendor stats = %+v", s.ByVendor["unknown"])
	}

	model := s.ByModel["deepseek-chat"]
	if model == nil || model.Requests != 2 || model.PromptTokens != 150 || model.CachedTokens != 50 {
		t.Fatalf("deepseek-chat stats = %+v", model)
	}
	if kimi := s.ByModel["kimi-k3"]; kimi == nil || kimi.Requests != 1 || kimi.CachedTokens != 100 {
		t.Fatalf("kimi-k3 stats = %+v", kimi)
	}
	// Mutating the snapshot must not affect subsequent snapshots.
	ds.PromptTokens = 999
	s2 := m.Snapshot()
	if s2.ByVendor["deepseek"].PromptTokens != 150 {
		t.Fatalf("snapshot mutation leaked into metrics: %d", s2.ByVendor["deepseek"].PromptTokens)
	}
}

func TestExtractResponseUsage(t *testing.T) {
	tests := []struct {
		name     string
		upstream string
		body     string
		want     protocol.Usage
	}{
		{
			name:     "openai chat",
			upstream: protocol.OpenAI,
			body:     `{"usage":{"prompt_tokens":120,"completion_tokens":30,"total_tokens":150,"prompt_tokens_details":{"cached_tokens":80,"cache_write_tokens":5}}}`,
			want:     protocol.Usage{PromptTokens: 120, CompletionTokens: 30, TotalTokens: 150, CachedTokens: 80, CacheWriteTokens: 5},
		},
		{
			name:     "deepseek cache hit alias",
			upstream: protocol.OpenAI,
			body:     `{"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"prompt_cache_hit_tokens":60}}`,
			want:     protocol.Usage{PromptTokens: 100, CompletionTokens: 10, TotalTokens: 110, CachedTokens: 60},
		},
		{
			name:     "anthropic",
			upstream: protocol.Anthropic,
			body:     `{"usage":{"input_tokens":20,"output_tokens":10,"cache_read_input_tokens":70,"cache_creation_input_tokens":10}}`,
			want:     protocol.Usage{PromptTokens: 100, CompletionTokens: 10, TotalTokens: 110, CachedTokens: 70, CacheWriteTokens: 10},
		},
		{
			name:     "responses",
			upstream: protocol.Responses,
			body:     `{"response":{"usage":{"input_tokens":90,"output_tokens":15,"total_tokens":105,"input_tokens_details":{"cached_tokens":45}}}}`,
			want:     protocol.Usage{PromptTokens: 90, CompletionTokens: 15, TotalTokens: 105, CachedTokens: 45},
		},
		{
			name:     "no usage",
			upstream: protocol.OpenAI,
			body:     `{"id":"x"}`,
			want:     protocol.Usage{},
		},
		{
			name:     "invalid json",
			upstream: protocol.OpenAI,
			body:     `not json`,
			want:     protocol.Usage{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := extractResponseUsage(tc.upstream, []byte(tc.body))
			if got != tc.want {
				t.Fatalf("usage = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestSSEUsageSniffer(t *testing.T) {
	tests := []struct {
		name     string
		upstream string
		stream   string
		want     protocol.Usage
	}{
		{
			name:     "openai chat final usage",
			upstream: protocol.OpenAI,
			stream: "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120,\"prompt_tokens_details\":{\"cached_tokens\":75}}}\n\n" +
				"data: [DONE]\n\n",
			want: protocol.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, CachedTokens: 75},
		},
		{
			name:     "responses completed",
			upstream: protocol.Responses,
			stream: "event: response.completed\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":80,\"output_tokens\":12,\"total_tokens\":92,\"input_tokens_details\":{\"cached_tokens\":30}}}}\n\n",
			want: protocol.Usage{PromptTokens: 80, CompletionTokens: 12, TotalTokens: 92, CachedTokens: 30},
		},
		{
			name:     "anthropic message start and delta",
			upstream: protocol.Anthropic,
			stream: "event: message_start\n" +
				"data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10,\"output_tokens\":1,\"cache_read_input_tokens\":50,\"cache_creation_input_tokens\":20}}}\n\n" +
				"event: message_delta\n" +
				"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":40}}\n\n",
			want: protocol.Usage{PromptTokens: 80, CompletionTokens: 40, TotalTokens: 120, CachedTokens: 50, CacheWriteTokens: 20},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sniffer := newSSEUsageSniffer(tc.upstream)
			// Feed in arbitrary chunks to exercise line buffering.
			raw := []byte(tc.stream)
			for len(raw) > 0 {
				n := min(len(raw), 7)
				if _, err := sniffer.Write(raw[:n]); err != nil {
					t.Fatalf("Write: %v", err)
				}
				raw = raw[n:]
			}
			if got := sniffer.Usage(); got != tc.want {
				t.Fatalf("usage = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestProxyRecordsTokenUsageForRawResponses(t *testing.T) {
	tests := []struct {
		name     string
		stream   bool
		respCT   string
		respBody string
		want     protocol.Usage
	}{
		{
			name:     "json",
			respCT:   "application/json",
			respBody: `{"id":"x","object":"chat.completion","created":1,"model":"deepseek-chat","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":60}}}`,
			want:     protocol.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, CachedTokens: 60},
		},
		{
			name:   "sse",
			stream: true,
			respCT: "text/event-stream",
			respBody: "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n" +
				"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120,\"prompt_tokens_details\":{\"cached_tokens\":60}}}\n\n" +
				"data: [DONE]\n\n",
			want: protocol.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, CachedTokens: 60},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := newProviderTestConfig(service.ProviderConfig{
				Name:    "provider",
				BaseURL: "https://api.example.com/v1",
				APIKey:  "test-key",
				APIType: "openai",
				Vendor:  "deepseek",
				Models:  []string{"deepseek-chat"},
			})
			srv := NewServer(cfg)
			srv.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				h := make(http.Header)
				h.Set("Content-Type", tc.respCT)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     h,
					Body:       io.NopCloser(strings.NewReader(tc.respBody)),
					Request:    r,
				}, nil
			})}
			body := `{"model":"deepseek-chat","messages":[{"role":"user","content":"hi"}]`
			if tc.stream {
				body += `,"stream":true`
			}
			body += `}`
			w := httptest.NewRecorder()
			srv.handleChatCompletions(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body)))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
			}
			s := srv.metrics.Snapshot()
			if s.PromptTokens != int64(tc.want.PromptTokens) ||
				s.CompletionTokens != int64(tc.want.CompletionTokens) ||
				s.CachedTokens != int64(tc.want.CachedTokens) {
				t.Fatalf("global tokens = %+v, want %+v", s, tc.want)
			}
			if s.CacheHitRate != 0.6 {
				t.Fatalf("CacheHitRate = %v, want 0.6", s.CacheHitRate)
			}
			vendor := s.ByVendor["deepseek"]
			if vendor == nil || vendor.Requests != 1 || vendor.PromptTokens != 100 || vendor.CachedTokens != 60 || vendor.CacheHitRate != 0.6 {
				t.Fatalf("vendor stats = %+v", vendor)
			}
			model := s.ByModel["deepseek-chat"]
			if model == nil || model.Requests != 1 || model.PromptTokens != 100 || model.CachedTokens != 60 || model.CacheHitRate != 0.6 {
				t.Fatalf("model stats = %+v", model)
			}

			statsRec := httptest.NewRecorder()
			srv.handleStats(statsRec, httptest.NewRequest("GET", "/stats", nil))
			var payload map[string]any
			if err := json.Unmarshal(statsRec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode stats: %v", err)
			}
			if payload["cached_tokens"] != float64(60) {
				t.Fatalf("cached_tokens = %v, want 60", payload["cached_tokens"])
			}
			if payload["by_vendor"] == nil || payload["by_model"] == nil {
				t.Fatalf("stats payload missing breakdowns: %v", payload)
			}
		})
	}
}
