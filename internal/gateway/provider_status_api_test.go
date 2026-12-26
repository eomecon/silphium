package gateway

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func TestProviderAPIStatusEndpoints(t *testing.T) {
	upA, gotA := captureUpstream()
	defer upA.Close()

	srv, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    "alpha",
		BaseURL: upA.URL + "/v1",
		APIKey:  "alpha-secret",
		APIType: "openai",
		Models:  []string{"a1", "a2"},
	})

	request := func(method, path, body, origin string) *http.Response {
		t.Helper()
		return doProviderAPITestRequest(t, method, ts.URL+path, body, "application/json", origin, "")
	}
	if resp := request("PUT", "/api/providers/alpha/status", `{"disabled":true}`, "https://evil.example"); resp.StatusCode != http.StatusForbidden {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("cross-origin status = %d, want 403: %s", resp.StatusCode, raw)
	}

	resp := request("PUT", "/api/providers/alpha/model-status", `{"model":"a2","disabled":true}`, ts.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable model status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var got providerAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &got)
	if strings.Contains(string(raw), "alpha-secret") {
		t.Fatal("model status response leaked API key")
	}
	alpha := findProviderAPIView(got, "alpha")
	if alpha == nil || !reflect.DeepEqual(alpha.DisabledModels, []string{"a2"}) || alpha.Disabled {
		t.Fatalf("alpha after model disable = %+v", alpha)
	}
	if disk := savedProvider(t, "alpha"); disk == nil || disk.APIKey != "alpha-secret" || !reflect.DeepEqual(disk.DisabledModels, []string{"a2"}) {
		t.Fatalf("saved alpha = %+v", disk)
	}
	if w := postChat(srv, "a2"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("postChat(a2) status = %d, want 503; body=%s", w.Code, w.Body.String())
	}
	if w := postChat(srv, "a1"); w.Code != http.StatusOK {
		t.Fatalf("postChat(a1) status = %d, body=%s", w.Code, w.Body.String())
	}
	if reqs := gotA(); len(reqs) != 1 || reqs[0].body["model"] != "a1" {
		t.Fatalf("upstream requests = %+v, want only a1", reqs)
	}

	resp = request("PUT", "/api/providers/alpha/model-status", `{"model":"missing","disabled":true}`, ts.URL)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown model status = %d, want 400: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}

	resp = request("PUT", "/api/providers/alpha/status", `{"disabled":true}`, ts.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable provider status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	got = providerAPIResponse{}
	raw = decodeProviderAPIResponse(t, resp, &got)
	if strings.Contains(string(raw), "alpha-secret") {
		t.Fatal("provider status response leaked API key")
	}
	alpha = findProviderAPIView(got, "alpha")
	if alpha == nil || !alpha.Disabled || !alpha.HasAPIKey {
		t.Fatalf("alpha after provider disable = %+v", alpha)
	}
	if disk := savedProvider(t, "alpha"); disk == nil || disk.APIKey != "alpha-secret" || !disk.Disabled {
		t.Fatalf("saved alpha = %+v", disk)
	}
	if w := postChat(srv, "a1"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("postChat(a1) with disabled provider status = %d, want 503; body=%s", w.Code, w.Body.String())
	}
	if reqs := gotA(); len(reqs) != 1 {
		t.Fatalf("disabled provider got extra requests: %+v", reqs)
	}

	resp = request("PUT", "/api/providers/alpha/model-status", `{"model":"a2","disabled":false}`, ts.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable model status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	got = providerAPIResponse{}
	decodeProviderAPIResponse(t, resp, &got)
	alpha = findProviderAPIView(got, "alpha")
	if alpha == nil || len(alpha.DisabledModels) != 0 {
		t.Fatalf("alpha after model enable = %+v", alpha)
	}

	resp = request("PUT", "/api/providers/alpha/status", `{"disabled":false}`, ts.URL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable provider status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	got = providerAPIResponse{}
	decodeProviderAPIResponse(t, resp, &got)
	alpha = findProviderAPIView(got, "alpha")
	if alpha == nil || alpha.Disabled {
		t.Fatalf("alpha after provider enable = %+v", alpha)
	}
	if w := postChat(srv, "a2"); w.Code != http.StatusOK {
		t.Fatalf("postChat(a2) after re-enable status = %d, body=%s", w.Code, w.Body.String())
	}

	resp = request("PUT", "/api/providers/missing/status", `{"disabled":true}`, ts.URL)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing provider status = %d, want 404: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	resp = request("PUT", "/api/providers/alpha/model-status", `{"model":" ","disabled":true}`, ts.URL)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty model status = %d, want 400: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
}

func TestProviderAPICreateUpdatePreservesDisabledFields(t *testing.T) {
	upA, _ := captureUpstream()
	defer upA.Close()
	upB, _ := captureUpstream()
	defer upB.Close()

	_, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    "alpha",
		BaseURL: upA.URL + "/v1",
		APIType: "openai",
		Models:  []string{"a1"},
	})

	createBody := `{"name":"beta","base_url":"` + upB.URL + `/v1","api_key":"beta-secret","api_type":"openai","models":["b1","b2"],"disabled":true,"disabled_models":["b2"]}`
	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers", createBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var got providerAPIResponse
	decodeProviderAPIResponse(t, resp, &got)
	beta := findProviderAPIView(got, "beta")
	if beta == nil || !beta.Disabled || !reflect.DeepEqual(beta.DisabledModels, []string{"b2"}) {
		t.Fatalf("created beta = %+v", beta)
	}

	updateBody := `{"name":"beta","base_url":"` + upB.URL + `/v1","api_type":"openai","models":["b1","b2"]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/beta", updateBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	got = providerAPIResponse{}
	decodeProviderAPIResponse(t, resp, &got)
	beta = findProviderAPIView(got, "beta")
	if beta == nil || !beta.Disabled || !reflect.DeepEqual(beta.DisabledModels, []string{"b2"}) {
		t.Fatalf("updated beta without disabled fields = %+v", beta)
	}
	if disk := savedProvider(t, "beta"); disk == nil || disk.APIKey != "beta-secret" || !disk.Disabled || !reflect.DeepEqual(disk.DisabledModels, []string{"b2"}) {
		t.Fatalf("saved beta = %+v", disk)
	}

	clearBody := `{"name":"beta","base_url":"` + upB.URL + `/v1","api_type":"openai","models":["b1","b2"],"disabled":false,"disabled_models":[]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/beta", clearBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear update status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	got = providerAPIResponse{}
	decodeProviderAPIResponse(t, resp, &got)
	beta = findProviderAPIView(got, "beta")
	if beta == nil || beta.Disabled || len(beta.DisabledModels) != 0 {
		t.Fatalf("updated beta after clearing = %+v", beta)
	}
}
