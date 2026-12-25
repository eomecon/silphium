package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestModelsEndpointListsConfiguredModels(t *testing.T) {
	cfg := service.DefaultConfig()
	cfg.Gateway.Providers = []service.ProviderConfig{
		{Name: "alpha", BaseURL: "https://alpha.example/v1", Models: []string{"first-model", "shared"}},
		{Name: "beta", BaseURL: "https://beta.example/v1", Models: []string{"shared", "second-model"}},
	}
	cfg.Gateway.DefaultModel = "second-model"
	srv := NewServer(&cfg.Gateway)
	h := srv.guard(srv.routes())

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var payload struct {
		Object string `json:"object"`
		Data   []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			OwnedBy string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	if payload.Object != "list" {
		t.Errorf("object = %q, want list", payload.Object)
	}
	var ids []string
	for _, item := range payload.Data {
		ids = append(ids, item.ID)
		if item.Object != "model" {
			t.Errorf("model %q object = %q, want model", item.ID, item.Object)
		}
		if item.OwnedBy != "silphium" {
			t.Errorf("model %q owned_by = %q, want silphium", item.ID, item.OwnedBy)
		}
	}
	want := []string{service.GatewayVirtualModel, "second-model", "first-model", "shared"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Errorf("ids = %v, want %v", ids, want)
	}
}

func TestVirtualModelResolvesToDefaultModel(t *testing.T) {
	cfg := service.DefaultConfig()
	cfg.Gateway.Providers = []service.ProviderConfig{
		{Name: "alpha", BaseURL: "https://alpha.example/v1", Models: []string{"alpha-chat"}},
		{Name: "beta", BaseURL: "https://beta.example/v1", Models: []string{"beta-chat"}},
	}
	cfg.Gateway.DefaultModel = "beta/beta-chat"

	target, forwarded, err := newRuntimeConfig(&cfg.Gateway).resolveTarget(service.GatewayVirtualModel)
	if err != nil {
		t.Fatalf("resolveTarget virtual model: %v", err)
	}
	if target.upstream != "https://beta.example/v1" || forwarded != "beta-chat" {
		t.Errorf("resolveTarget virtual model = %+v, %q; want beta upstream and beta-chat", target, forwarded)
	}
}

func TestVirtualModelRequiresDefaultModel(t *testing.T) {
	cfg := service.DefaultConfig()
	cfg.Gateway.Providers = []service.ProviderConfig{{
		Name:    "alpha",
		BaseURL: "https://alpha.example/v1",
		Models:  []string{"alpha-chat"},
	}}

	_, _, err := newRuntimeConfig(&cfg.Gateway).resolveTarget(service.GatewayVirtualModel)
	if err == nil || !strings.Contains(err.Error(), "gateway.default_model") {
		t.Fatalf("resolveTarget virtual model err = %v, want default_model guidance", err)
	}
}

func TestModelsEndpointEmptyList(t *testing.T) {
	cfg := service.DefaultConfig()
	srv := NewServer(&cfg.Gateway)
	h := srv.guard(srv.routes())

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Errorf("empty data should encode as []: %s", w.Body.String())
	}
}

func TestModelsEndpointRequiresRemoteToken(t *testing.T) {
	cfg := service.DefaultConfig()
	cfg.Gateway.Token = "gateway-token"
	cfg.Gateway.Providers = []service.ProviderConfig{{
		Name:    "alpha",
		BaseURL: "https://alpha.example/v1",
		Models:  []string{"m"},
	}}
	srv := NewServer(&cfg.Gateway)
	h := srv.guard(srv.routes())

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "10.0.0.5:4321"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("remote unauthenticated status = %d, want 401", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "10.0.0.5:4321"
	req.Header.Set(gatewayTokenHeader, "gateway-token")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("remote authenticated status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}
