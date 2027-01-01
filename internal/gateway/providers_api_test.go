package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
)

func newProviderAPITestEnv(t *testing.T, providers ...service.ProviderConfig) (*Server, *httptest.Server) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg := service.DefaultConfig()
	gw := newTestConfig("")
	gw.Providers = providers
	cfg.Gateway = *gw
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	srv := NewServer(&cfg.Gateway)
	ts := httptest.NewServer(srv.guard(srv.routes()))
	t.Cleanup(ts.Close)
	return srv, ts
}

func doProviderAPITestRequest(t *testing.T, method, url, body, contentType, origin, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.Header.Set("X-Silphium-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return resp
}

func readProviderAPIResponse(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return raw
}

func decodeProviderAPIResponse(t *testing.T, resp *http.Response, out any) []byte {
	t.Helper()
	raw := readProviderAPIResponse(t, resp)
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("decode %q: %v", raw, err)
		}
	}
	return raw
}

func findProviderAPIView(resp providerAPIResponse, name string) *providerAPIView {
	for i := range resp.Providers {
		if resp.Providers[i].Name == name {
			return &resp.Providers[i]
		}
	}
	return nil
}

func savedProvider(t *testing.T, name string) *service.ProviderConfig {
	t.Helper()
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	for _, raw := range cfg.Gateway.Providers {
		p := raw.Normalized()
		if p.Name == name {
			return &p
		}
	}
	return nil
}

func TestProviderAPIExposesTokenPlanMetadata(t *testing.T) {
	srv, ts := newProviderAPITestEnv(t,
		service.ProviderConfig{
			Name:    "token-bailian",
			BaseURL: service.BailianTokenPlanBaseURL,
			APIKey:  "sk-sp-secret",
			APIType: "openai",
			Models:  []string{"m1"},
		},
		service.ProviderConfig{
			Name:    "coding-plan-bailian",
			BaseURL: service.BailianCodingPlanBaseURL,
			APIKey:  "sk-sp-coding-secret",
			APIType: "openai",
			Models:  []string{"m3"},
		},
		service.ProviderConfig{
			Name:    "other",
			BaseURL: "https://api.example.com/v1",
			APIKey:  "sk-normal",
			APIType: "openai",
			Models:  []string{"m2"},
		},
	)
	_ = srv

	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got providerAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &got)
	if strings.Contains(string(raw), "sk-sp-secret") || strings.Contains(string(raw), "sk-sp-coding-secret") || strings.Contains(string(raw), "sk-normal") {
		t.Fatal("list response leaked API key")
	}
	bailian := findProviderAPIView(got, "token-bailian")
	if bailian == nil {
		t.Fatalf("token-bailian missing: %+v", got.Providers)
	}
	if !bailian.TokenPlan || bailian.CodingPlan || bailian.ConsoleURL != service.BailianTokenPlanConsoleURL {
		t.Errorf("bailian view = %+v, want token_plan and console_url", *bailian)
	}
	coding := findProviderAPIView(got, "coding-plan-bailian")
	if coding == nil {
		t.Fatalf("coding-plan-bailian missing: %+v", got.Providers)
	}
	if coding.TokenPlan || !coding.CodingPlan || coding.ConsoleURL != service.BailianCodingPlanConsoleURL {
		t.Errorf("coding view = %+v, want coding_plan and console_url", *coding)
	}
	other := findProviderAPIView(got, "other")
	if other == nil {
		t.Fatalf("other missing: %+v", got.Providers)
	}
	if other.TokenPlan || other.CodingPlan || other.ConsoleURL != "" {
		t.Errorf("other view = %+v, want non plan", *other)
	}
}

func TestProviderAPIUsageSecretRefAndGatewayDefault(t *testing.T) {
	_, ts := newProviderAPITestEnv(t)
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Gateway.BailianUsageSecretRef = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// Create accepts a per-provider usage_secret_ref (trimmed) and the gateway
	// view exposes the default ref the UI uses to explain which one applies.
	createBody := `{"name":"token-bailian","base_url":"` + service.BailianTokenPlanBaseURL + `","api_key":"sk-sp-a","api_type":"openai","models":["m1"],"usage_secret_ref":" cmdb://service:aliyun-yitushenghua/aliyun_aksk_b "}`
	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers", createBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var created providerAPIResponse
	decodeProviderAPIResponse(t, resp, &created)
	if created.Gateway.BailianUsageSecretRef != "cmdb://service:aliyun-yitushenghua/aliyun_aksk" {
		t.Errorf("gateway.bailian_usage_secret_ref = %q", created.Gateway.BailianUsageSecretRef)
	}
	p := findProviderAPIView(created, "token-bailian")
	if p == nil || p.UsageSecretRef != "cmdb://service:aliyun-yitushenghua/aliyun_aksk_b" {
		t.Fatalf("created provider = %+v, want trimmed usage_secret_ref", p)
	}

	// Omitting usage_secret_ref on update preserves the existing ref.
	updateBody := `{"name":"token-bailian","base_url":"` + service.BailianTokenPlanBaseURL + `","api_type":"openai","models":["m1"]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/token-bailian", updateBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var updated providerAPIResponse
	decodeProviderAPIResponse(t, resp, &updated)
	if p = findProviderAPIView(updated, "token-bailian"); p == nil || p.UsageSecretRef != "cmdb://service:aliyun-yitushenghua/aliyun_aksk_b" {
		t.Fatalf("provider after update without ref = %+v, want ref preserved", p)
	}

	// A malformed ref is rejected without touching disk.
	badBody := `{"name":"token-bailian","base_url":"` + service.BailianTokenPlanBaseURL + `","api_type":"openai","models":["m1"],"usage_secret_ref":"env://ALIYUN_AK"}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/token-bailian", badBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad ref status = %d, want 400: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	} else if raw := readProviderAPIResponse(t, resp); !strings.Contains(string(raw), "usage_secret_ref must be a cmdb://") {
		t.Errorf("bad ref error = %s", raw)
	}
	if disk := savedProvider(t, "token-bailian"); disk == nil || disk.UsageSecretRef != "cmdb://service:aliyun-yitushenghua/aliyun_aksk_b" {
		t.Fatalf("saved provider after rejected ref = %+v", disk)
	}

	// An explicit empty string clears the per-provider ref (back to the gateway default).
	clearBody := `{"name":"token-bailian","base_url":"` + service.BailianTokenPlanBaseURL + `","api_type":"openai","models":["m1"],"usage_secret_ref":""}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/token-bailian", clearBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	raw := readProviderAPIResponse(t, resp)
	var cleared providerAPIResponse
	if err := json.Unmarshal(raw, &cleared); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p = findProviderAPIView(cleared, "token-bailian"); p == nil || p.UsageSecretRef != "" {
		t.Fatalf("provider after clearing ref = %+v, want empty usage_secret_ref", p)
	}
}

func TestProviderAPIResponseGatewaySettingsOmitsToken(t *testing.T) {
	const secret = "gateway-super-secret-token"
	gw := service.GatewayConfig{
		Token:        secret,
		Auth:         "device",
		Compress:     true,
		CompressMin:  2048,
		CompressKeep: 6,
		LogFile:      "/tmp/gateway.log",
	}
	raw, err := json.Marshal(newProviderAPIResponse(gw))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("provider API response leaked gateway token")
	}
	var got providerAPIResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := gatewayAPIView{
		Compress:     true,
		CompressMin:  2048,
		CompressKeep: 6,
		Auth:         "device",
		TokenSet:     true,
		LogFile:      "/tmp/gateway.log",
	}
	if got.Gateway != want {
		t.Errorf("gateway = %+v, want %+v", got.Gateway, want)
	}
}

func TestProviderAPIListMasksKeyAndNormalizes(t *testing.T) {
	const secret = "sk-super-secret-value"
	srv, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    " alpha ",
		BaseURL: "http://127.0.0.1:1/v1/",
		APIKey:  "  " + secret + "  ",
		APIType: "",
		Models:  []string{" m1 ", "m1", ""},
	})
	_ = srv

	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got providerAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &got)
	if strings.Contains(string(raw), secret) {
		t.Fatal("list response leaked API key")
	}
	if strings.Contains(string(raw), `"api_key"`) {
		t.Fatal("list response contains api_key field")
	}
	if got.DefaultModel != "" {
		t.Errorf("default_model = %q, want empty", got.DefaultModel)
	}
	if len(got.Providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(got.Providers))
	}
	p := got.Providers[0]
	if p.Name != "alpha" || p.BaseURL != "http://127.0.0.1:1/v1" || p.APIType != "openai" {
		t.Errorf("unexpected normalized provider: %+v", p)
	}
	if !p.HasAPIKey {
		t.Error("has_api_key = false, want true")
	}
	if len(p.Models) != 1 || p.Models[0] != "m1" {
		t.Errorf("models = %v, want [m1]", p.Models)
	}
}

func TestProviderAPICRUDHotAppliesRoutes(t *testing.T) {
	upA, gotA := captureUpstream()
	defer upA.Close()
	upB, gotB := captureUpstream()
	defer upB.Close()

	srv, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    "alpha",
		BaseURL: upA.URL + "/v1",
		APIKey:  "key-a",
		APIType: "openai",
		Models:  []string{"alpha-model"},
	})
	baseB := upB.URL + "/v1"

	createBody := `{"name":" beta ","base_url":"` + baseB + `/","api_key":"  beta-key  ","api_type":"ANTHROPIC","vendor":"BAILIAN","model_vendors":{"beta-chat":"deepseek"},"models":[" beta-chat ","beta-chat"]}`
	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers", createBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusCreated {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("create status = %d, want 201: %s", resp.StatusCode, raw)
	}
	var listed providerAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &listed)
	if strings.Contains(string(raw), "beta-key") || strings.Contains(string(raw), `"api_key"`) {
		t.Fatal("create response leaked API key")
	}
	beta := findProviderAPIView(listed, "beta")
	if beta == nil {
		t.Fatalf("created provider missing: %+v", listed.Providers)
	}
	if beta.Name != "beta" || beta.BaseURL != baseB || beta.APIType != "anthropic" || !beta.HasAPIKey {
		t.Errorf("unexpected created provider: %+v", *beta)
	}
	if beta.Vendor != "bailian" || beta.ModelVendors["beta-chat"] != "deepseek" {
		t.Errorf("vendor metadata = %q %+v", beta.Vendor, beta.ModelVendors)
	}
	if len(beta.Models) != 1 || beta.Models[0] != "beta-chat" {
		t.Errorf("models = %v, want [beta-chat]", beta.Models)
	}
	diskBeta := savedProvider(t, "beta")
	if diskBeta == nil || diskBeta.APIKey != "beta-key" || diskBeta.Vendor != "bailian" || diskBeta.ModelVendors["beta-chat"] != "deepseek" {
		t.Fatalf("saved beta provider = %+v, want key and vendor metadata persisted", diskBeta)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(service.ConfigPath())
		if err != nil {
			t.Fatalf("stat config: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("config mode = %o, want 600", info.Mode().Perm())
		}
	}

	target, forwarded, err := srv.rt.Load().resolveTarget("beta-chat")
	if err != nil {
		t.Fatalf("resolveTarget after create: %v", err)
	}
	if target.upstream != baseB || target.apiKey != "beta-key" || target.apiType != "anthropic" || target.vendor != "deepseek" || forwarded != "beta-chat" {
		t.Errorf("runtime target after create = %+v, %q", target, forwarded)
	}
	if got := target.effectiveVendor(); got != "deepseek" {
		t.Errorf("effective vendor = %q, want deepseek", got)
	}
	if w := postChat(srv, "beta-chat"); w.Code != http.StatusOK {
		t.Fatalf("proxy after create: status=%d body=%s", w.Code, w.Body.String())
	}
	if reqs := gotA(); len(reqs) != 0 {
		t.Errorf("alpha received %d requests, want 0", len(reqs))
	}
	reqsB := gotB()
	if len(reqsB) != 1 {
		t.Fatalf("beta received %d requests, want 1", len(reqsB))
	}
	if reqsB[0].header.Get("x-api-key") != "beta-key" || reqsB[0].header.Get("Authorization") != "" {
		t.Errorf("beta auth headers: x-api-key=%q Authorization=%q",
			reqsB[0].header.Get("x-api-key"), reqsB[0].header.Get("Authorization"))
	}
	if reqsB[0].body["model"] != "beta-chat" {
		t.Errorf("beta model = %v, want beta-chat", reqsB[0].body["model"])
	}

	// Omitting api_key preserves the existing key.
	updateBody := `{"name":"beta","base_url":"` + baseB + `","api_type":"openai","vendor":"generic","models":["beta-2"]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/beta", updateBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("update status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var updated providerAPIResponse
	raw = decodeProviderAPIResponse(t, resp, &updated)
	if strings.Contains(string(raw), "beta-key") {
		t.Fatal("update response leaked API key")
	}
	beta = findProviderAPIView(updated, "beta")
	if beta == nil || !beta.HasAPIKey || beta.APIType != "openai" || beta.Vendor != "generic" || len(beta.ModelVendors) != 0 {
		t.Fatalf("updated beta = %+v, want key preserved, openai and generic vendor", beta)
	}
	if diskBeta = savedProvider(t, "beta"); diskBeta == nil || diskBeta.APIKey != "beta-key" {
		t.Fatalf("saved beta key after omitted update = %+v", diskBeta)
	}
	target, forwarded, err = srv.rt.Load().resolveTarget("beta-2")
	if err != nil || target.apiKey != "beta-key" || target.apiType != "openai" || target.vendor != "generic" || forwarded != "beta-2" {
		t.Errorf("runtime target after update = %+v, %q, err=%v", target, forwarded, err)
	}

	// Renaming onto an existing provider is a conflict and leaves disk/runtime untouched.
	conflictBody := `{"name":"alpha","base_url":"` + baseB + `","models":["beta-2"]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/beta", conflictBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusConflict {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("rename conflict status = %d, want 409: %s", resp.StatusCode, raw)
	}
	if p := savedProvider(t, "beta"); p == nil || p.APIKey != "beta-key" {
		t.Fatalf("beta changed after conflict: %+v", p)
	}
	if _, _, err := srv.rt.Load().resolveTarget("beta-2"); err != nil {
		t.Errorf("runtime route lost after conflict: %v", err)
	}

	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/missing", conflictBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusNotFound {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("update missing status = %d, want 404: %s", resp.StatusCode, raw)
	}

	// Explicit api_key: "" clears the saved key.
	clearBody := `{"name":"beta","base_url":"` + baseB + `","api_key":"","api_type":"openai","models":["beta-2"]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/beta", clearBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("clear key status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var cleared providerAPIResponse
	decodeProviderAPIResponse(t, resp, &cleared)
	beta = findProviderAPIView(cleared, "beta")
	if beta == nil || beta.HasAPIKey {
		t.Fatalf("beta after clear = %+v, want has_api_key=false", beta)
	}
	if diskBeta = savedProvider(t, "beta"); diskBeta == nil || diskBeta.APIKey != "" {
		t.Fatalf("saved beta after clear = %+v, want empty key", diskBeta)
	}
	if target, _, err = srv.rt.Load().resolveTarget("beta-2"); err != nil || target.apiKey != "" {
		t.Errorf("runtime target after clear = %+v, err=%v", target, err)
	}

	// Rename succeeds and updates runtime explicit provider names.
	renameBody := `{"name":"gamma","base_url":"` + baseB + `","api_type":"openai","models":["beta-2"]}`
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/providers/beta", renameBody, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("rename status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var renamed providerAPIResponse
	decodeProviderAPIResponse(t, resp, &renamed)
	if findProviderAPIView(renamed, "beta") != nil || findProviderAPIView(renamed, "gamma") == nil {
		t.Fatalf("providers after rename = %+v", renamed.Providers)
	}
	if p := savedProvider(t, "gamma"); p == nil {
		t.Fatal("renamed gamma not saved to disk")
	}
	if _, forwarded, err = srv.rt.Load().resolveTarget("gamma/beta-2"); err != nil || forwarded != "beta-2" {
		t.Errorf("resolve gamma/beta-2: forwarded=%q err=%v", forwarded, err)
	}
	if _, _, err = srv.rt.Load().resolveTarget("beta/beta-2"); err == nil {
		t.Error("old provider name still resolves after rename")
	}

	resp = doProviderAPITestRequest(t, "DELETE", ts.URL+"/api/providers/gamma", "", "", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("delete status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var afterDelete providerAPIResponse
	decodeProviderAPIResponse(t, resp, &afterDelete)
	if len(afterDelete.Providers) != 1 || afterDelete.Providers[0].Name != "alpha" {
		t.Fatalf("providers after delete = %+v", afterDelete.Providers)
	}
	if savedProvider(t, "gamma") != nil {
		t.Error("deleted gamma still present on disk")
	}
	if _, _, err = srv.rt.Load().resolveTarget("gamma/beta-2"); err == nil {
		t.Error("deleted provider still resolves at runtime")
	}
	if _, _, err = srv.rt.Load().resolveTarget("alpha-model"); err != nil {
		t.Errorf("remaining alpha route lost: %v", err)
	}

	resp = doProviderAPITestRequest(t, "DELETE", ts.URL+"/api/providers/missing", "", "", ts.URL, "")
	if resp.StatusCode != http.StatusNotFound {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("delete missing status = %d, want 404: %s", resp.StatusCode, raw)
	}

	resp = doProviderAPITestRequest(t, "DELETE", ts.URL+"/api/providers/alpha", "", "", ts.URL, "")
	if resp.StatusCode != http.StatusConflict {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("delete last status = %d, want 409: %s", resp.StatusCode, raw)
	}
	if savedProvider(t, "alpha") == nil {
		t.Fatal("last provider was removed")
	}
}

func TestProviderAPIValidationAndRequestGuards(t *testing.T) {
	upA, _ := captureUpstream()
	defer upA.Close()

	_, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    "alpha",
		BaseURL: upA.URL,
		APIKey:  "alpha-secret",
		APIType: "openai",
		Models:  []string{"shared"},
	})

	cases := []struct {
		name        string
		method      string
		path        string
		body        string
		contentType string
		origin      string
		want        int
	}{
		{
			name:        "non-json content type",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com"}`,
			contentType: "text/plain",
			origin:      ts.URL,
			want:        http.StatusUnsupportedMediaType,
		},
		{
			name:   "missing content type",
			method: "POST",
			path:   "/api/providers",
			body:   `{"name":"beta","base_url":"http://example.com"}`,
			origin: ts.URL,
			want:   http.StatusUnsupportedMediaType,
		},
		{
			name:        "invalid json",
			method:      "POST",
			path:        "/api/providers",
			body:        `{`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "unknown field",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com","extra":true}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "trailing json",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com"}{}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "missing name",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"base_url":"http://example.com"}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "name with slash",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"a/b","base_url":"http://example.com"}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "invalid base url",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"ftp://example.com"}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "invalid api type",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com","api_type":"gemini"}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "duplicate provider",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":" alpha ","base_url":"http://example.com"}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusConflict,
		},
		{
			name:        "duplicate model",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com","models":[" shared "]}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "api key wrong type",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com","api_key":123}`,
			contentType: "application/json",
			origin:      ts.URL,
			want:        http.StatusBadRequest,
		},
		{
			name:        "cross-origin create",
			method:      "POST",
			path:        "/api/providers",
			body:        `{"name":"beta","base_url":"http://example.com"}`,
			contentType: "application/json",
			origin:      "https://evil.example",
			want:        http.StatusForbidden,
		},
		{
			name:        "cross-origin different port",
			method:      "PUT",
			path:        "/api/providers/alpha",
			body:        `{"name":"alpha","base_url":"http://example.com"}`,
			contentType: "application/json",
			origin:      "http://127.0.0.1:1",
			want:        http.StatusForbidden,
		},
		{
			name:   "cross-origin delete",
			method: "DELETE",
			path:   "/api/providers/alpha",
			origin: "https://evil.example",
			want:   http.StatusForbidden,
		},
		{
			name:        "cross-origin default model",
			method:      "PUT",
			path:        "/api/default-model",
			body:        `{"default_model":"alpha/shared"}`,
			contentType: "application/json",
			origin:      "https://evil.example",
			want:        http.StatusForbidden,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := doProviderAPITestRequest(t, tc.method, ts.URL+tc.path, tc.body, tc.contentType, tc.origin, "")
			raw := readProviderAPIResponse(t, resp)
			if resp.StatusCode != tc.want {
				t.Fatalf("status = %d, want %d: %s", resp.StatusCode, tc.want, raw)
			}
		})
	}

	t.Run("oversized body", func(t *testing.T) {
		body := strings.Repeat(" ", maxProviderAPIBodyBytes+1)
		resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers", body, "application/json", ts.URL, "")
		raw := readProviderAPIResponse(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", resp.StatusCode, raw)
		}
	})

	// None of the failed mutations may change the saved config.
	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", resp.StatusCode)
	}
	var listed providerAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &listed)
	if len(listed.Providers) != 1 || listed.Providers[0].Name != "alpha" {
		t.Fatalf("providers after failed mutations = %+v", listed.Providers)
	}
	if strings.Contains(string(raw), "alpha-secret") {
		t.Fatal("list response leaked API key")
	}
	if p := savedProvider(t, "alpha"); p == nil || p.APIKey != "alpha-secret" {
		t.Fatalf("alpha config changed after failed mutations: %+v", p)
	}

	// Default model saves trimmed value and persists it.
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/default-model", `{"default_model":"  alpha/shared  "}`, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("default model status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var withDefault providerAPIResponse
	decodeProviderAPIResponse(t, resp, &withDefault)
	if withDefault.DefaultModel != "alpha/shared" {
		t.Errorf("default_model = %q, want alpha/shared", withDefault.DefaultModel)
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Gateway.DefaultModel != "alpha/shared" {
		t.Errorf("saved default_model = %q, want alpha/shared", cfg.Gateway.DefaultModel)
	}
	if len(cfg.Gateway.Providers) != 1 || cfg.Gateway.Providers[0].APIKey != "alpha-secret" {
		t.Errorf("providers changed by default-model update: %+v", cfg.Gateway.Providers)
	}

	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/default-model", `{"default_model":"  "}`, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		raw := readProviderAPIResponse(t, resp)
		t.Fatalf("clear default model status = %d, want 200: %s", resp.StatusCode, raw)
	}
	var clearedDefault providerAPIResponse
	decodeProviderAPIResponse(t, resp, &clearedDefault)
	if clearedDefault.DefaultModel != "" {
		t.Errorf("default_model = %q, want empty", clearedDefault.DefaultModel)
	}
}

func TestProviderAPIRemoteAuthGated(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := service.DefaultConfig()
	gw := newTestConfig("")
	gw.Token = "gateway-api-test-token"
	gw.Providers = []service.ProviderConfig{{
		Name:    "alpha",
		BaseURL: "http://127.0.0.1:1",
		APIKey:  "alpha-secret",
		Models:  []string{"shared"},
	}}
	cfg.Gateway = *gw
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	srv := NewServer(&cfg.Gateway)
	h := srv.guard(srv.routes())

	remote := func(method, path, body, token, origin string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://gateway.example"+path, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.10:4567"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("X-Silphium-Token", token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	validCreate := `{"name":"beta","base_url":"http://example.com","models":["beta-model"]}`
	for _, tc := range []struct {
		method, path, body string
	}{
		{"GET", "/api/providers", ""},
		{"POST", "/api/providers", validCreate},
		{"POST", "/api/providers/models", `{"base_url":"http://example.com"}`},
		{"DELETE", "/api/providers/alpha", ""},
		{"PUT", "/api/default-model", `{"default_model":"alpha/shared"}`},
	} {
		w := remote(tc.method, tc.path, tc.body, "", "http://gateway.example")
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token: status = %d, want 401", tc.method, tc.path, w.Code)
		}
	}
	if w := remote("GET", "/api/providers", "", "wrong-token", ""); w.Code != http.StatusUnauthorized {
		t.Errorf("GET with invalid token: status = %d, want 401", w.Code)
	}

	w := remote("GET", "/api/providers", "", "gateway-api-test-token", "")
	if w.Code != http.StatusOK {
		t.Fatalf("GET with token: status = %d, want 200", w.Code)
	}
	var listed providerAPIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listed.Providers) != 1 || listed.Providers[0].Name != "alpha" || !listed.Providers[0].HasAPIKey {
		t.Fatalf("providers = %+v", listed.Providers)
	}
	if strings.Contains(w.Body.String(), "alpha-secret") {
		t.Fatal("authenticated list leaked API key")
	}

	w = remote("POST", "/api/providers", validCreate, "gateway-api-test-token", "http://gateway.example")
	if w.Code != http.StatusCreated {
		t.Fatalf("authenticated create: status = %d, want 201: %s", w.Code, w.Body.String())
	}
	if p := savedProvider(t, "beta"); p == nil {
		t.Fatal("authenticated create did not persist beta")
	}

	w = remote("POST", "/api/providers", `{"name":"gamma","base_url":"http://example.com"}`, "gateway-api-test-token", "https://evil.example")
	if w.Code != http.StatusForbidden {
		t.Errorf("authenticated cross-origin create: status = %d, want 403", w.Code)
	}
	if savedProvider(t, "gamma") != nil {
		t.Error("cross-origin create persisted gamma")
	}

	w = remote("PUT", "/api/default-model", `{"default_model":"beta/beta-model"}`, "gateway-api-test-token", "http://gateway.example")
	if w.Code != http.StatusOK {
		t.Fatalf("authenticated default model: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	diskCfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if diskCfg.Gateway.DefaultModel != "beta/beta-model" {
		t.Errorf("saved default_model = %q", diskCfg.Gateway.DefaultModel)
	}
}

func TestProviderAPIFetchModelsOpenAI(t *testing.T) {
	var gotPath, gotMethod, gotAuth, gotAPIKey, gotAnthropicVersion, gotAccept string
	calls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotPath = r.URL.Path
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotAnthropicVersion = r.Header.Get("anthropic-version")
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":" model-a "},{"id":"model-a"},{"id":""},{"id":"model-b"}]}`)
	}))
	defer upstream.Close()
	_, ts := newProviderAPITestEnv(t)

	body := `{"base_url":"` + upstream.URL + `/v1/","api_type":"openai","api_key":"  sk-typed  "}`
	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", body, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var got fetchProviderModelsAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &got)
	if len(got.Models) != 2 || got.Models[0] != "model-a" || got.Models[1] != "model-b" {
		t.Errorf("models = %v, want [model-a model-b]; raw=%s", got.Models, raw)
	}
	if calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1/models" {
		t.Errorf("upstream request = %s %s, want GET /v1/models", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sk-typed" {
		t.Errorf("Authorization = %q, want Bearer sk-typed", gotAuth)
	}
	if gotAPIKey != "" || gotAnthropicVersion != "" {
		t.Errorf("unexpected anthropic headers: x-api-key=%q version=%q", gotAPIKey, gotAnthropicVersion)
	}
	if gotAccept != "application/json" {
		t.Errorf("Accept = %q, want application/json", gotAccept)
	}
	if strings.Contains(string(raw), "sk-typed") {
		t.Fatal("fetch response leaked API key")
	}
}

func TestProviderAPIFetchModelsAnthropicAndNoVersionBase(t *testing.T) {
	var gotPath, gotAuth, gotAPIKey, gotVersion string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"claude-a"},{"id":"claude-b"}]}`)
	}))
	defer upstream.Close()
	_, ts := newProviderAPITestEnv(t)

	body := `{"base_url":"` + upstream.URL + `","api_type":"anthropic","api_key":"sk-ant"}`
	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", body, "application/json", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var got fetchProviderModelsAPIResponse
	decodeProviderAPIResponse(t, resp, &got)
	if len(got.Models) != 2 || got.Models[0] != "claude-a" || got.Models[1] != "claude-b" {
		t.Errorf("models = %v, want [claude-a claude-b]", got.Models)
	}
	if gotPath != "/v1/models" {
		t.Errorf("path = %q, want /v1/models", gotPath)
	}
	if gotAPIKey != "sk-ant" || gotAuth != "" {
		t.Errorf("auth headers: Authorization=%q x-api-key=%q", gotAuth, gotAPIKey)
	}
	if gotVersion != "2023-06-01" {
		t.Errorf("anthropic-version = %q, want 2023-06-01", gotVersion)
	}
}

func TestProviderAPIFetchModelsSavedKeyFallbackAndOverride(t *testing.T) {
	var gotAuth, gotAPIKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotAPIKey = r.Header.Get("x-api-key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"new-model"}]}`)
	}))
	defer upstream.Close()
	_, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    "alpha",
		BaseURL: upstream.URL,
		APIKey:  "saved-secret",
		APIType: "openai",
		Models:  []string{"old-model"},
	})

	body := `{"name":"alpha","base_url":"` + upstream.URL + `","api_type":"openai","api_key":""}`
	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", body, "application/json", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("saved-key fallback status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var got fetchProviderModelsAPIResponse
	decodeProviderAPIResponse(t, resp, &got)
	if len(got.Models) != 1 || got.Models[0] != "new-model" {
		t.Errorf("models = %v, want [new-model]", got.Models)
	}
	if gotAuth != "Bearer saved-secret" {
		t.Errorf("fallback Authorization = %q, want Bearer saved-secret", gotAuth)
	}

	body = `{"name":"alpha","base_url":"` + upstream.URL + `","api_type":"openai","api_key":"override-secret"}`
	resp = doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", body, "application/json", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("override status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	readProviderAPIResponse(t, resp)
	if gotAuth != "Bearer override-secret" {
		t.Errorf("override Authorization = %q, want Bearer override-secret", gotAuth)
	}

	body = `{"name":"unknown","base_url":"` + upstream.URL + `","api_type":"openai"}`
	resp = doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", body, "application/json", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("no-key status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	readProviderAPIResponse(t, resp)
	if gotAuth != "" || gotAPIKey != "" {
		t.Errorf("no-key request sent auth: Authorization=%q x-api-key=%q", gotAuth, gotAPIKey)
	}
}

func TestProviderAPIFetchModelsValidationAndErrors(t *testing.T) {
	upstreamCalls := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		switch {
		case strings.HasPrefix(r.URL.Path, "/error/"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"message":"invalid key sk-error-secret for model"}}`)
		case strings.HasPrefix(r.URL.Path, "/badjson/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `not-json`)
		case strings.HasPrefix(r.URL.Path, "/large/"):
			_, _ = io.WriteString(w, strings.Repeat("x", maxProviderModelsBytes+1))
		case strings.HasPrefix(r.URL.Path, "/empty/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[]}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"data":[{"id":"m"}]}`)
		}
	}))
	defer upstream.Close()
	_, ts := newProviderAPITestEnv(t)

	checkError := func(name, body, contentType, origin string, wantStatus int) string {
		t.Helper()
		resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", body, contentType, origin, "")
		raw := readProviderAPIResponse(t, resp)
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s: status = %d, want %d: %s", name, resp.StatusCode, wantStatus, raw)
		}
		var apiErr map[string]string
		if err := json.Unmarshal(raw, &apiErr); err != nil {
			t.Fatalf("%s: decode error response %q: %v", name, raw, err)
		}
		return apiErr["error"]
	}

	checkError("missing scheme", `{"base_url":"example.com"}`, "application/json", "", http.StatusBadRequest)
	checkError("invalid api type", `{"base_url":"`+upstream.URL+`","api_type":"grpc"}`, "application/json", "", http.StatusBadRequest)
	checkError("bad content type", `{"base_url":"`+upstream.URL+`"}`, "text/plain", "", http.StatusUnsupportedMediaType)
	checkError("cross origin", `{"base_url":"`+upstream.URL+`"}`, "application/json", "https://evil.example", http.StatusForbidden)
	checkError("unknown field", `{"base_url":"`+upstream.URL+`","extra":true}`, "application/json", "", http.StatusBadRequest)
	if upstreamCalls != 0 {
		t.Fatalf("upstream called %d times during rejected requests", upstreamCalls)
	}

	errResp := checkError("upstream error", `{"base_url":"`+upstream.URL+`/error","api_key":"sk-error-secret"}`, "application/json", "", http.StatusBadGateway)
	if !strings.Contains(errResp, "invalid key [redacted] for model") {
		t.Errorf("upstream error message = %q, want redacted key", errResp)
	}
	if strings.Contains(errResp, "sk-error-secret") {
		t.Fatalf("upstream error leaked API key: %q", errResp)
	}

	checkError("invalid JSON", `{"base_url":"`+upstream.URL+`/badjson"}`, "application/json", "", http.StatusBadGateway)
	checkError("oversized response", `{"base_url":"`+upstream.URL+`/large"}`, "application/json", "", http.StatusBadGateway)

	resp := doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers/models", `{"base_url":"`+upstream.URL+`/empty"}`, "application/json", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty models status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var empty fetchProviderModelsAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &empty)
	if empty.Models == nil || len(empty.Models) != 0 {
		t.Errorf("empty models = %#v, want non-nil empty slice; raw=%s", empty.Models, raw)
	}
}

func TestProviderAPIModelMetadataAndAutoRoute(t *testing.T) {
	srv, ts := newProviderAPITestEnv(t, service.ProviderConfig{
		Name:    "alpha",
		BaseURL: "https://alpha.example/v1",
		APIKey:  "sk-alpha-secret",
		APIType: "openai",
		Models:  []string{"m1"},
		Billing: "Coding-Plan",
		ModelMeta: map[string]service.ModelMetadata{
			"m1": {Capabilities: []string{"coding", "tool"}, ContextWindow: 128000, Quality: 4, Cost: 1, Priority: 20},
		},
	})

	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var list providerAPIResponse
	raw := decodeProviderAPIResponse(t, resp, &list)
	if strings.Contains(string(raw), "sk-alpha-secret") {
		t.Fatal("provider list leaked API key")
	}
	if list.AutoRoute {
		t.Error("auto_route = true initially, want false")
	}
	alpha := findProviderAPIView(list, "alpha")
	if alpha == nil {
		t.Fatalf("alpha missing: %+v", list.Providers)
	}
	if alpha.Billing != service.BillingCodingPlan {
		t.Errorf("billing = %q, want coding_plan", alpha.Billing)
	}
	meta := alpha.ModelMeta["m1"]
	if meta.ContextWindow != 128000 || meta.Quality != 4 || meta.Cost != 1 || meta.Priority != 20 {
		t.Errorf("meta = %+v", meta)
	}
	if len(meta.Capabilities) != 2 || meta.Capabilities[0] != service.CapabilityCode || meta.Capabilities[1] != service.CapabilityTools {
		t.Errorf("capabilities = %v, want normalized code/tools", meta.Capabilities)
	}

	// Enable smart routing through the API and verify persistence + hot apply.
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/auto-route", `{"auto_route":true}`, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("enable auto_route status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var updated providerAPIResponse
	decodeProviderAPIResponse(t, resp, &updated)
	if !updated.AutoRoute {
		t.Error("response auto_route = false, want true")
	}
	if !srv.rt.Load().autoRoute {
		t.Error("runtime auto_route not hot applied")
	}
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !cfg.Gateway.AutoRoute {
		t.Error("auto_route not saved to config")
	}

	// Auto-route candidates make the virtual model visible even without a default.
	modelsResp := doProviderAPITestRequest(t, "GET", ts.URL+"/v1/models", "", "", "", "")
	if modelsResp.StatusCode != http.StatusOK {
		t.Fatalf("models status = %d, want 200: %s", modelsResp.StatusCode, readProviderAPIResponse(t, modelsResp))
	}
	if raw := string(readProviderAPIResponse(t, modelsResp)); !strings.Contains(raw, `"`+service.GatewayVirtualModel+`"`) {
		t.Errorf("models response missing virtual model with auto_route: %s", raw)
	}

	// Cross-origin and malformed updates are rejected without changing state.
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/auto-route", `{"auto_route":false}`, "application/json", "https://evil.example", "")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin auto_route status = %d, want 403: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	resp = doProviderAPITestRequest(t, "PUT", ts.URL+"/api/auto-route", `{"auto_route":false,"extra":1}`, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field status = %d, want 400: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	if !srv.rt.Load().autoRoute {
		t.Error("rejected update changed runtime auto_route")
	}

	// Creating a provider validates metadata and rejects unknown model references.
	badMeta := `{"name":"beta","base_url":"https://beta.example/v1","api_type":"openai","models":["m2"],"billing":"token_plan","model_meta":{"ghost":{"quality":1}}}`
	resp = doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers", badMeta, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown model_meta status = %d, want 400: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	goodMeta := `{"name":"beta","base_url":"https://beta.example/v1","api_type":"openai","models":["m2"],"billing":"Token Plan","model_meta":{"m2":{"capabilities":["long","function_calling"],"context_window":200000,"quality":5,"cost":2,"priority":7}}}`
	resp = doProviderAPITestRequest(t, "POST", ts.URL+"/api/providers", goodMeta, "application/json", ts.URL, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create beta status = %d, want 201: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	beta := savedProvider(t, "beta")
	if beta == nil {
		t.Fatal("beta not saved")
	}
	if beta.Billing != service.BillingPostpaid {
		t.Errorf("beta billing = %q, want postpaid", beta.Billing)
	}
	betaMeta := beta.ModelMeta["m2"]
	if betaMeta.ContextWindow != 200000 || betaMeta.Quality != 5 || betaMeta.Cost != 2 || betaMeta.Priority != 7 {
		t.Errorf("beta meta = %+v", betaMeta)
	}
	if len(betaMeta.Capabilities) != 2 || betaMeta.Capabilities[0] != service.CapabilityLongContext || betaMeta.Capabilities[1] != service.CapabilityTools {
		t.Errorf("beta capabilities = %v", betaMeta.Capabilities)
	}
}

func TestProviderAPIFetchModelsRemoteSameOrigin(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer upstream.Close()

	t.Setenv("HOME", t.TempDir())
	cfg := service.DefaultConfig()
	gw := newTestConfig("")
	gw.Token = "gateway-api-test-token"
	gw.Providers = []service.ProviderConfig{{
		Name:    "alpha",
		BaseURL: upstream.URL,
		APIKey:  "alpha-secret",
		Models:  []string{"m"},
	}}
	cfg.Gateway = *gw
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	srv := NewServer(&cfg.Gateway)
	h := srv.guard(srv.routes())

	remote := func(origin string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"name":"alpha","base_url":"` + upstream.URL + `","api_type":"openai"}`
		req := httptest.NewRequest(http.MethodPost, "http://gateway.example/api/providers/models", strings.NewReader(body))
		req.RemoteAddr = "192.0.2.10:4567"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Silphium-Token", "gateway-api-test-token")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	if w := remote("https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("remote cross-origin status = %d, want 403", w.Code)
	}
	w := remote("http://gateway.example")
	if w.Code != http.StatusOK {
		t.Fatalf("remote same-origin status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if gotAuth != "Bearer alpha-secret" {
		t.Errorf("remote fetch Authorization = %q, want Bearer alpha-secret", gotAuth)
	}
	if strings.Contains(w.Body.String(), "alpha-secret") {
		t.Fatal("remote fetch response leaked API key")
	}
}
