package router

import (
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestClassifyKeywordHitWeighting(t *testing.T) {
	// Two reasoning hits (explain, why) beat two code hits? "explain why" are
	// two reasoning keywords, "fix code" are two code keywords: tie picks code.
	tie := Classify(nil, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "explain why and fix the code"}},
	})
	if tie.Intent != IntentCode || !strings.HasPrefix(tie.Reason, "code_keyword:") {
		t.Fatalf("tie classification = %+v, want code keyword", tie)
	}

	reasoning := Classify(nil, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "fix the architecture design and analyze the tradeoff"}},
	})
	if reasoning.Intent != IntentReasoning || !strings.HasPrefix(reasoning.Reason, "reasoning_keyword:") {
		t.Fatalf("weighted classification = %+v, want reasoning keyword", reasoning)
	}

	// Chinese keywords match as substrings and use the same hit weighting.
	zh := Classify(nil, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "为什么这个接口报错"}},
	})
	if zh.Intent != IntentCode || zh.Reason != "code_keyword:报错" {
		t.Fatalf("chinese classification = %+v, want code_keyword:报错", zh)
	}

	// ASCII keywords require word boundaries to avoid matching substrings.
	ascii := Classify(nil, map[string]any{
		"messages": []any{map[string]any{"role": "user", "content": "the bugfix is in debugger"}},
	})
	if ascii.Intent != IntentChat {
		t.Fatalf("substring classification = %+v, want default chat", ascii)
	}
}

func TestPickNeverLeavesHealthyCodingPlanForPostpaid(t *testing.T) {
	candidates := []Candidate{
		{
			Provider: "coding", Model: "cheap", Billing: service.BillingCodingPlan,
			Quality: 1, Cost: 9, Priority: 0, Order: 0,
		},
		{
			Provider: "postpaid", Model: "best", Billing: service.BillingPostpaid,
			Quality: 5, Cost: 1, Priority: 100, Order: 1,
		},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentChat, EstimatedTokens: 100})
	if !ok {
		t.Fatal("expected coding plan candidate")
	}
	if decision.Chosen.Provider != "coding" || decision.BillingClass != service.BillingCodingPlan {
		t.Fatalf("chosen = %+v, want coding plan", decision.Chosen)
	}
	if decision.BillingFallback {
		t.Fatal("healthy coding plan must not report billing fallback")
	}
	if len(decision.Rejected) != 1 || decision.Rejected[0].Provider != "postpaid" ||
		decision.Rejected[0].Reason != "billing_tier" {
		t.Fatalf("rejected = %+v, want postpaid billing_tier", decision.Rejected)
	}
}

func TestPickFallsBackToPostpaidOnlyWhenCodingPlanUnavailable(t *testing.T) {
	candidates := []Candidate{
		{
			Provider: "coding", Model: "coding-code", Billing: service.BillingCodingPlan,
			Capabilities: []string{service.CapabilityChat}, Unavailable: true,
			UnavailableReason: "cooldown",
		},
		{
			Provider: "postpaid", Model: "payg-top", Billing: service.BillingPostpaid,
			Capabilities: []string{service.CapabilityChat},
		},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentChat, EstimatedTokens: 100})
	if !ok {
		t.Fatal("expected postpaid fallback candidate")
	}
	if decision.Chosen.Provider != "postpaid" || decision.BillingClass != service.BillingPostpaid {
		t.Fatalf("chosen = %+v, want postpaid", decision.Chosen)
	}
	if !decision.BillingFallback {
		t.Fatal("expected billing fallback=true when coding plan was skipped")
	}
	if len(decision.Rejected) != 1 || decision.Rejected[0].Reason != "unavailable:cooldown" {
		t.Fatalf("rejected = %+v, want unavailable:cooldown", decision.Rejected)
	}
}

func TestPickTreatsLegacyAndUnmarkedBillingAsPostpaid(t *testing.T) {
	candidates := []Candidate{
		{Provider: "legacy-token", Model: "t", Billing: "token_plan", Quality: 2},
		{Provider: "legacy-payg", Model: "p", Billing: "payg", Quality: 4},
		{Provider: "unmarked", Model: "u", Billing: "", Quality: 3},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentChat, EstimatedTokens: 10})
	if !ok {
		t.Fatal("expected postpaid candidate")
	}
	if decision.Chosen.Provider != "legacy-payg" || decision.BillingClass != service.BillingPostpaid {
		t.Fatalf("chosen = %+v, want highest quality postpaid", decision.Chosen)
	}
	if decision.BillingFallback {
		t.Fatal("no coding plan configured: must not report fallback")
	}

	withCoding := append([]Candidate{{
		Provider: "coding", Model: "c", Billing: service.BillingCodingPlan,
	}}, candidates...)
	decision, ok = Pick(withCoding, Classification{Intent: IntentChat, EstimatedTokens: 10})
	if !ok || decision.Chosen.Provider != "coding" {
		t.Fatalf("chosen = %+v, want coding plan over legacy postpaid spellings", decision.Chosen)
	}
	for _, rej := range decision.Rejected {
		if rej.Reason != "billing_tier" {
			t.Fatalf("rejected = %+v, want billing_tier for all postpaid variants", decision.Rejected)
		}
	}
}

func TestPickPrefersLowLatencyAndCapsPenalty(t *testing.T) {
	candidates := []Candidate{
		{Provider: "slow", Model: "slow", Billing: service.BillingPostpaid, Quality: 3, LatencyMs: 100000},
		{Provider: "fast", Model: "fast", Billing: service.BillingPostpaid, Quality: 3, LatencyMs: 100},
	}
	decision, ok := Pick(candidates, Classification{Intent: IntentChat, EstimatedTokens: 10})
	if !ok {
		t.Fatal("expected candidate")
	}
	if decision.Chosen.Provider != "fast" {
		t.Fatalf("chosen = %+v, want fast", decision.Chosen)
	}
	slowPenaltyFound := false
	// Re-score the slow candidate separately to verify penalty capping.
	score, lines := scoreCandidate(candidates[0], Classification{Intent: IntentChat}, service.BillingPostpaid)
	if score != 60-400 {
		t.Fatalf("slow score = %d, want quality 60 minus capped penalty 400", score)
	}
	for _, line := range lines {
		if line.Factor == "latency" && line.Points == -maxLatencyPenalty {
			slowPenaltyFound = true
		}
	}
	if !slowPenaltyFound {
		t.Fatalf("breakdown = %+v, want capped latency penalty", lines)
	}

	tieCandidates := []Candidate{
		{Provider: "first", Model: "m1", Billing: service.BillingPostpaid, Quality: 3},
		{Provider: "second", Model: "m2", Billing: service.BillingPostpaid, Quality: 3},
	}
	decision, ok = Pick(tieCandidates, Classification{Intent: IntentChat, EstimatedTokens: 10})
	if !ok || decision.Chosen.Provider != "first" {
		t.Fatalf("tie chosen = %+v, want earlier candidate", decision.Chosen)
	}
}

func TestPickCarriesToolFlagIntoDecision(t *testing.T) {
	candidates := []Candidate{{
		Provider: "coding", Model: "m", Billing: service.BillingCodingPlan,
		Capabilities: []string{service.CapabilityTools},
	}}
	decision, ok := Pick(candidates, Classification{
		Intent: IntentCode, Reason: "tools_present", EstimatedTokens: 20, HasTools: true,
	})
	if !ok || !decision.HasTools || decision.IntentReason != "tools_present" {
		t.Fatalf("decision = %+v", decision)
	}
	if decision.Chosen.Provider != "coding" {
		t.Fatalf("chosen = %+v", decision.Chosen)
	}
}
