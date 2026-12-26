package router

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestClassifyToolsWin(t *testing.T) {
	body := []byte(`{"model":"silphium","tools":[{"type":"function"}],"messages":[{"role":"user","content":"hello"}]}`)
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	got := Classify(body, req)
	if got.Intent != IntentCode || got.Reason != "tools_present" || !got.HasTools {
		t.Fatalf("classification = %+v, want code/tools_present", got)
	}
}

func TestClassifyLargeBodyIsLong(t *testing.T) {
	text := strings.Repeat("a", LongBodyThreshold)
	body, err := json.Marshal(map[string]any{
		"model":    "silphium",
		"messages": []any{map[string]any{"role": "user", "content": text}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := Classify(body, map[string]any{"messages": []any{map[string]any{"role": "user", "content": text}}})
	if got.Intent != IntentLong || got.Reason != "large_request" {
		t.Fatalf("classification = %+v, want long/large_request", got)
	}
}

func TestClassifyKeywordRules(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		intent Intent
		reason string
	}{
		{name: "code fence", body: "{\"messages\":[{\"role\":\"user\",\"content\":\"please ```go\\nfmt.Println()\\n```\"}]}", intent: IntentCode, reason: "code_fence"},
		{name: "code keyword", body: `{"messages":[{"role":"user","content":"Please refactor this function"}]}`, intent: IntentCode, reason: "code_keyword:function"},
		{name: "reasoning keyword", body: `{"messages":[{"role":"user","content":"Why does this architecture trade off latency?"}]}`, intent: IntentReasoning, reason: "reasoning_keyword:why"},
		{name: "word boundary", body: `{"messages":[{"role":"user","content":"capital of France?"}]}`, intent: IntentChat, reason: "default_chat"},
		{name: "last user message wins", body: `{"messages":[{"role":"user","content":"debug this code"},{"role":"assistant","content":"done"},{"role":"user","content":"hello there"}]}`, intent: IntentChat, reason: "default_chat"},
		{name: "assistant ignored", body: `{"messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"refactor code"}]}`, intent: IntentChat, reason: "default_chat"},
		{name: "chinese keyword", body: `{"messages":[{"role":"user","content":"帮我实现这个函数"}]}`, intent: IntentCode, reason: "code_keyword:函数"},
		{name: "content parts", body: `{"messages":[{"role":"user","content":[{"type":"text","text":"hello "},{"type":"text","text":"prove it"}]}]}`, intent: IntentReasoning, reason: "reasoning_keyword:prove"},
		{name: "responses input", body: `{"input":[{"role":"user","content":[{"type":"input_text","text":"analyze this"}]}]}`, intent: IntentReasoning, reason: "reasoning_keyword:analyze"},
		{name: "prompt fallback", body: `{"prompt":"write a script"}`, intent: IntentCode, reason: "code_keyword:script"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req map[string]any
			if err := json.Unmarshal([]byte(tc.body), &req); err != nil {
				t.Fatal(err)
			}
			got := Classify([]byte(tc.body), req)
			if got.Intent != tc.intent || got.Reason != tc.reason {
				t.Fatalf("classification = %+v, want %s/%s", got, tc.intent, tc.reason)
			}
		})
	}
}

func TestClassifyEstimateIncludesMaxTokens(t *testing.T) {
	body := []byte(`{"max_tokens":1000,"messages":[{"role":"user","content":"hello"}]}`)
	var req map[string]any
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	got := Classify(body, req)
	want := (len(body)+3)/4 + 1000
	if got.EstimatedTokens != want {
		t.Fatalf("EstimatedTokens = %d, want %d", got.EstimatedTokens, want)
	}
}

func TestPickPrefersCodingPlan(t *testing.T) {
	candidates := []Candidate{
		{Provider: "payg", Model: "best", Billing: service.BillingPostpaid, Capabilities: []string{service.CapabilityCode}, Quality: 5, Cost: 1, Priority: 100},
		{Provider: "token", Model: "token", Billing: service.BillingPostpaid, Capabilities: []string{service.CapabilityCode}, Quality: 5, Cost: 1, Priority: 100},
		{Provider: "coding", Model: "coding", Billing: service.BillingCodingPlan, Capabilities: []string{service.CapabilityReasoning}, Quality: 1, Cost: 5},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentCode, EstimatedTokens: 100})
	if !ok {
		t.Fatal("expected a candidate")
	}
	if decision.Chosen.Provider != "coding" {
		t.Fatalf("chosen = %+v, want coding plan", decision.Chosen)
	}
	if decision.Billing != service.BillingCodingPlan {
		t.Fatalf("billing = %q", decision.Billing)
	}
}

func TestPickCapabilityAndCostQuality(t *testing.T) {
	candidates := []Candidate{
		{Provider: "a", Model: "code-low", Billing: service.BillingCodingPlan, Capabilities: []string{service.CapabilityChat}, Quality: 4, Cost: 1},
		{Provider: "b", Model: "code-good", Billing: service.BillingCodingPlan, Capabilities: []string{service.CapabilityCode}, Quality: 4, Cost: 1},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentCode, EstimatedTokens: 100})
	if !ok {
		t.Fatal("expected a candidate")
	}
	if decision.Chosen.Model != "code-good" {
		t.Fatalf("chosen = %+v, want code-good", decision.Chosen)
	}

	tie := []Candidate{
		{Provider: "a", Model: "first", Billing: service.BillingPostpaid, Quality: 3, Cost: 2, Order: 0},
		{Provider: "b", Model: "second", Billing: service.BillingPostpaid, Quality: 3, Cost: 2, Order: 1},
	}
	decision, ok = Pick(tie, Classification{Intent: IntentChat, EstimatedTokens: 100})
	if !ok || decision.Chosen.Model != "first" {
		t.Fatalf("tie decision = %+v, want first", decision)
	}
}

func TestPickContextWindowFiltersAndExplainability(t *testing.T) {
	candidates := []Candidate{
		{Provider: "small", Model: "small", Billing: service.BillingCodingPlan, ContextWindow: 8000},
		{Provider: "big", Model: "big", Billing: service.BillingPostpaid, ContextWindow: 128000, Capabilities: []string{service.CapabilityLongContext}},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentLong, EstimatedTokens: 32000})
	if !ok {
		t.Fatal("expected big candidate")
	}
	if decision.Chosen.Model != "big" {
		t.Fatalf("chosen = %+v, want big", decision.Chosen)
	}
	if len(decision.Rejected) != 1 || decision.Rejected[0].Model != "small" || decision.Rejected[0].Reason != "context_window" {
		t.Fatalf("rejected = %+v", decision.Rejected)
	}
	if len(decision.Breakdown) == 0 {
		t.Fatal("expected score breakdown")
	}
}

func TestPickAllRejected(t *testing.T) {
	candidates := []Candidate{
		{Provider: "small", Model: "small", ContextWindow: 100},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentLong, EstimatedTokens: 1000})
	if ok {
		t.Fatalf("expected no candidate, got %+v", decision.Chosen)
	}
	if len(decision.Rejected) != 1 {
		t.Fatalf("rejected = %+v", decision.Rejected)
	}
}
