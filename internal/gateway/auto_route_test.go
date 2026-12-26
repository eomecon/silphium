package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/router"
	"github.com/eomecon/silphium/internal/service"
)

func postChatBody(srv *Server, model, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	srv.handleChatCompletions(w, req)
	return w
}

func chatBody(model, userContent string, extra map[string]any) string {
	doc := map[string]any{
		"model":    model,
		"messages": []any{map[string]any{"role": "user", "content": userContent}},
	}
	for k, v := range extra {
		doc[k] = v
	}
	raw, _ := json.Marshal(doc)
	return string(raw)
}

func TestAutoRoutePrefersCodingPlanAndFollowsIntent(t *testing.T) {
	codeUp, gotCode := captureUpstream()
	defer codeUp.Close()
	reasonUp, gotReason := captureUpstream()
	defer reasonUp.Close()
	paygUp, gotPayg := captureUpstream()
	defer paygUp.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:    "code",
			BaseURL: codeUp.URL + "/v1",
			APIKey:  "code-key",
			Models:  []string{"coding-code"},
			Billing: service.BillingCodingPlan,
			ModelMeta: map[string]service.ModelMetadata{
				"coding-code": {Capabilities: []string{service.CapabilityCode}, Quality: 4},
			},
		},
		service.ProviderConfig{
			Name:    "reason",
			BaseURL: reasonUp.URL + "/v1",
			APIKey:  "reason-key",
			Models:  []string{"coding-reason"},
			Billing: service.BillingCodingPlan,
			ModelMeta: map[string]service.ModelMetadata{
				"coding-reason": {Capabilities: []string{service.CapabilityReasoning}, Quality: 4},
			},
		},
		service.ProviderConfig{
			Name:    "payg",
			BaseURL: paygUp.URL + "/v1",
			APIKey:  "payg-key",
			Models:  []string{"payg-top"},
			Billing: service.BillingPostpaid,
			ModelMeta: map[string]service.ModelMetadata{
				"payg-top": {Capabilities: []string{service.CapabilityChat}, Quality: 5, Priority: 100},
			},
		},
	)
	cfg.AutoRoute = true
	cfg.DefaultModel = "payg-top"
	srv := NewServer(cfg)

	// Tools indicate coding intent and pick the coding-plan code model.
	toolsBody := chatBody("silphium", "hi", map[string]any{
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	})
	if w := postChatBody(srv, "silphium", toolsBody); w.Code != http.StatusOK {
		t.Fatalf("tools request status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotCode(); len(reqs) != 1 || reqs[0].body["model"] != "coding-code" {
		t.Fatalf("code upstream requests = %+v, want coding-code", reqs)
	}

	// Reasoning wording routes to the coding-plan reasoning model.
	reasoningBody := chatBody("silphium", "Please explain the tradeoff and analyze the plan", nil)
	if w := postChatBody(srv, "silphium", reasoningBody); w.Code != http.StatusOK {
		t.Fatalf("reasoning request status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotReason(); len(reqs) != 1 || reqs[0].body["model"] != "coding-reason" {
		t.Fatalf("reason upstream requests = %+v, want coding-reason", reqs)
	}

	// A coding-plan model still beats a higher-quality payg model for chat.
	chat := chatBody("silphium", "hello there", nil)
	if w := postChatBody(srv, "silphium", chat); w.Code != http.StatusOK {
		t.Fatalf("chat request status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotPayg(); len(reqs) != 0 {
		t.Fatalf("payg got %d requests, want 0 while coding plan is available", len(reqs))
	}
	if reqs := gotCode(); len(reqs) != 2 || reqs[1].body["model"] != "coding-code" {
		t.Fatalf("code upstream requests = %+v, want second request coding-code", reqs)
	}

	// Explicit model naming bypasses auto routing.
	if w := postChat(srv, "payg-top"); w.Code != http.StatusOK {
		t.Fatalf("explicit model status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotPayg(); len(reqs) != 1 || reqs[0].body["model"] != "payg-top" {
		t.Fatalf("payg upstream requests = %+v, want explicit payg-top", reqs)
	}

	// Explicit provider prefix also bypasses auto routing.
	if w := postChat(srv, "payg/payg-top"); w.Code != http.StatusOK {
		t.Fatalf("provider prefix status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotPayg(); len(reqs) != 2 || reqs[1].body["model"] != "payg-top" {
		t.Fatalf("payg upstream requests = %+v, want prefixed payg-top", reqs)
	}
}

func TestAutoRouteFiltersByContextWindowAndFallsBack(t *testing.T) {
	smallUp, gotSmall := captureUpstream()
	defer smallUp.Close()
	longUp, gotLong := captureUpstream()
	defer longUp.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:    "small",
			BaseURL: smallUp.URL + "/v1",
			Models:  []string{"small-coding"},
			Billing: service.BillingCodingPlan,
			ModelMeta: map[string]service.ModelMetadata{
				"small-coding": {ContextWindow: 1000},
			},
		},
		service.ProviderConfig{
			Name:    "long",
			BaseURL: longUp.URL + "/v1",
			Models:  []string{"token-long"},
			Billing: service.BillingPostpaid,
			ModelMeta: map[string]service.ModelMetadata{
				"token-long": {Capabilities: []string{service.CapabilityLongContext}, ContextWindow: 128000},
			},
		},
	)
	cfg.AutoRoute = true
	cfg.DefaultModel = "small-coding"
	srv := NewServer(cfg)

	large := chatBody("silphium", strings.Repeat("x", router.LongBodyThreshold), nil)
	if w := postChatBody(srv, "silphium", large); w.Code != http.StatusOK {
		t.Fatalf("large request status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotLong(); len(reqs) != 1 || reqs[0].body["model"] != "token-long" {
		t.Fatalf("long upstream requests = %+v, want token-long because coding context is too small", reqs)
	}
	if reqs := gotSmall(); len(reqs) != 0 {
		t.Fatalf("small upstream got %d requests, want 0", len(reqs))
	}

	// Small request picks the coding-plan candidate.
	small := chatBody("silphium", "hello", nil)
	if w := postChatBody(srv, "silphium", small); w.Code != http.StatusOK {
		t.Fatalf("small request status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotSmall(); len(reqs) != 1 || reqs[0].body["model"] != "small-coding" {
		t.Fatalf("small upstream requests = %+v, want small-coding", reqs)
	}

	// When every candidate is context-rejected, auto route reports a 400 and
	// never falls back to default_model (even if it is explicitly configured).
	fallbackCfg := newProviderTestConfig(service.ProviderConfig{
		Name:    "small",
		BaseURL: smallUp.URL + "/v1",
		Models:  []string{"small-coding"},
		Billing: service.BillingCodingPlan,
		ModelMeta: map[string]service.ModelMetadata{
			"small-coding": {ContextWindow: 1000},
		},
	})
	fallbackCfg.AutoRoute = true
	fallbackCfg.DefaultModel = "small-coding"
	fallbackSrv := NewServer(fallbackCfg)
	w := postChatBody(fallbackSrv, "silphium", large)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("all context-rejected status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(strings.ToLower(w.Body.String()), "context window") {
		t.Fatalf("context-rejected response should mention context window: %s", w.Body.String())
	}
	if reqs := gotSmall(); len(reqs) != 1 {
		t.Fatalf("small upstream got extra request: %+v", reqs)
	}
}

func TestAutoRouteDisabledUsesDefaultModel(t *testing.T) {
	codeUp, gotCode := captureUpstream()
	defer codeUp.Close()
	paygUp, gotPayg := captureUpstream()
	defer paygUp.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:    "code",
			BaseURL: codeUp.URL + "/v1",
			Models:  []string{"coding-code"},
			Billing: service.BillingCodingPlan,
		},
		service.ProviderConfig{
			Name:    "payg",
			BaseURL: paygUp.URL + "/v1",
			Models:  []string{"payg-top"},
			Billing: service.BillingPostpaid,
		},
	)
	cfg.DefaultModel = "payg-top"
	srv := NewServer(cfg)

	if w := postChat(srv, "silphium"); w.Code != http.StatusOK {
		t.Fatalf("status = %d, body: %s", w.Code, w.Body.String())
	}
	if reqs := gotPayg(); len(reqs) != 1 || reqs[0].body["model"] != "payg-top" {
		t.Fatalf("payg requests = %+v, want default payg-top", reqs)
	}
	if reqs := gotCode(); len(reqs) != 0 {
		t.Fatalf("code requests = %+v, want none when auto_route is off", reqs)
	}
}
