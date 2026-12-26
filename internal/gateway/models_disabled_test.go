package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestModelsEndpointSkipsDisabledProvidersAndModels(t *testing.T) {
	cfg := service.DefaultConfig()
	cfg.Gateway.Providers = []service.ProviderConfig{
		{Name: "alpha", BaseURL: "https://alpha.example/v1", Models: []string{"a1", "a2"}, DisabledModels: []string{"a2"}},
		{Name: "off", BaseURL: "https://off.example/v1", Models: []string{"b1"}, Disabled: true},
		{Name: "gamma", BaseURL: "https://gamma.example/v1", Models: []string{"g1", "g2"}, DisabledModels: []string{"g2"}},
	}
	cfg.Gateway.DefaultModel = "g2"
	srv := NewServer(&cfg.Gateway)

	h := srv.guard(srv.routes())
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.RemoteAddr = "127.0.0.1:4321"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	got := make([]string, 0, len(payload.Data))
	for _, card := range payload.Data {
		got = append(got, card.ID)
	}
	if want := []string{"a1", "g1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
}
