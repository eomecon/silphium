package gateway

import (
	"net/http"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestDisabledProviderAndModelRouting(t *testing.T) {
	upA, gotA := captureUpstream()
	defer upA.Close()
	upB, gotB := captureUpstream()
	defer upB.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:     "alpha",
			BaseURL:  upA.URL + "/v1",
			Disabled: true,
			Models:   []string{"a1"},
		},
		service.ProviderConfig{
			Name:           "beta",
			BaseURL:        upB.URL + "/v1",
			Models:         []string{"b1", "b2"},
			DisabledModels: []string{"b2"},
		},
	)
	srv := NewServer(cfg)

	blocked := []string{"a1", "alpha/a1", "b2", "beta/b2"}
	for _, model := range blocked {
		if w := postChat(srv, model); w.Code != http.StatusServiceUnavailable {
			t.Errorf("postChat(%q) status = %d, want 503; body=%s", model, w.Code, w.Body.String())
		}
	}
	if reqs := gotA(); len(reqs) != 0 {
		t.Fatalf("disabled provider got requests: %+v", reqs)
	}
	if reqs := gotB(); len(reqs) != 0 {
		t.Fatalf("disabled model got requests: %+v", reqs)
	}

	for _, model := range []string{"b1", "beta/b1"} {
		if w := postChat(srv, model); w.Code != http.StatusOK {
			t.Fatalf("postChat(%q) status = %d, body=%s", model, w.Code, w.Body.String())
		}
	}
	reqs := gotB()
	if len(reqs) != 2 {
		t.Fatalf("beta requests = %d, want 2", len(reqs))
	}
	for _, req := range reqs {
		if req.body["model"] != "b1" {
			t.Errorf("forwarded model = %v, want b1", req.body["model"])
		}
	}
}

func TestDisabledSingleProviderFallbackAndVirtualModel(t *testing.T) {
	up, got := captureUpstream()
	defer up.Close()

	cfg := newProviderTestConfig(service.ProviderConfig{
		Name:           "solo",
		BaseURL:        up.URL + "/v1",
		DisabledModels: []string{"blocked"},
	})
	cfg.DefaultModel = "blocked"
	srv := NewServer(cfg)

	for _, model := range []string{"blocked", "silphium"} {
		if w := postChat(srv, model); w.Code != http.StatusServiceUnavailable {
			t.Errorf("postChat(%q) status = %d, want 503; body=%s", model, w.Code, w.Body.String())
		}
	}
	if reqs := got(); len(reqs) != 0 {
		t.Fatalf("blocked model got requests: %+v", reqs)
	}
	if w := postChat(srv, "allowed"); w.Code != http.StatusOK {
		t.Fatalf("postChat(allowed) status = %d, body=%s", w.Code, w.Body.String())
	}
	reqs := got()
	if len(reqs) != 1 || reqs[0].body["model"] != "allowed" {
		t.Fatalf("upstream requests = %+v, want allowed", reqs)
	}
}

func TestAutoRouteSkipsDisabledRoutes(t *testing.T) {
	codeUp, gotCode := captureUpstream()
	defer codeUp.Close()
	offUp, gotOff := captureUpstream()
	defer offUp.Close()
	paygUp, gotPayg := captureUpstream()
	defer paygUp.Close()

	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:     "off",
			BaseURL:  offUp.URL + "/v1",
			Disabled: true,
			Billing:  service.BillingCodingPlan,
			Models:   []string{"off-code"},
			ModelMeta: map[string]service.ModelMetadata{
				"off-code": {Capabilities: []string{service.CapabilityCode}, Quality: 5},
			},
		},
		service.ProviderConfig{
			Name:           "code",
			BaseURL:        codeUp.URL + "/v1",
			Billing:        service.BillingCodingPlan,
			Models:         []string{"coding-off", "coding-on"},
			DisabledModels: []string{"coding-off"},
			ModelMeta: map[string]service.ModelMetadata{
				"coding-off": {Capabilities: []string{service.CapabilityCode}, Quality: 5},
				"coding-on":  {Capabilities: []string{service.CapabilityCode}, Quality: 4},
			},
		},
		service.ProviderConfig{
			Name:    "payg",
			BaseURL: paygUp.URL + "/v1",
			Billing: service.BillingPostpaid,
			Models:  []string{"payg-top"},
			ModelMeta: map[string]service.ModelMetadata{
				"payg-top": {Capabilities: []string{service.CapabilityChat}, Quality: 5},
			},
		},
	)
	cfg.AutoRoute = true
	cfg.DefaultModel = "payg-top"
	srv := NewServer(cfg)

	body := chatBody("silphium", "hi", map[string]any{
		"tools": []any{map[string]any{"type": "function", "function": map[string]any{"name": "f"}}},
	})
	if w := postChatBody(srv, "silphium", body); w.Code != http.StatusOK {
		t.Fatalf("auto route status = %d, body=%s", w.Code, w.Body.String())
	}
	if reqs := gotCode(); len(reqs) != 1 || reqs[0].body["model"] != "coding-on" {
		t.Fatalf("code upstream requests = %+v, want coding-on", reqs)
	}
	if reqs := gotOff(); len(reqs) != 0 {
		t.Fatalf("disabled provider got requests: %+v", reqs)
	}
	if reqs := gotPayg(); len(reqs) != 0 {
		t.Fatalf("payg got requests while coding plan candidate is available: %+v", reqs)
	}

	allDisabled := newProviderTestConfig(
		service.ProviderConfig{
			Name:     "off",
			BaseURL:  offUp.URL + "/v1",
			Disabled: true,
			Billing:  service.BillingCodingPlan,
			Models:   []string{"off-code"},
		},
		service.ProviderConfig{
			Name:           "code",
			BaseURL:        codeUp.URL + "/v1",
			Billing:        service.BillingCodingPlan,
			Models:         []string{"coding-off"},
			DisabledModels: []string{"coding-off"},
		},
	)
	allDisabled.AutoRoute = true
	allDisabledServer := NewServer(allDisabled)
	if cands := allDisabledServer.rt.Load().autoCandidates(); len(cands) != 0 {
		t.Fatalf("autoCandidates with all routes disabled = %+v", cands)
	}
	if w := postChatBody(allDisabledServer, "silphium", body); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("auto route all disabled status = %d, want 503; body=%s", w.Code, w.Body.String())
	}
	if reqs := gotCode(); len(reqs) != 1 {
		t.Fatalf("disabled code upstream received extra requests: %+v", reqs)
	}
	if reqs := gotOff(); len(reqs) != 0 {
		t.Fatalf("disabled off upstream received requests: %+v", reqs)
	}
}
