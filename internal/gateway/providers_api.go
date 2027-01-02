package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

const (
	maxProviderAPIBodyBytes  = 1 << 20
	maxProviderModelsBytes   = 4 << 20
	providerModelsTimeout    = 15 * time.Second
	maxProviderErrorRunes    = 240
	providerModelsAPIVersion = "2023-06-01"
)

type providerAPIView struct {
	Name           string                           `json:"name"`
	BaseURL        string                           `json:"base_url"`
	APIType        string                           `json:"api_type"`
	Vendor         string                           `json:"vendor"`
	ModelVendors   map[string]string                `json:"model_vendors,omitempty"`
	Models         []string                         `json:"models"`
	Disabled       bool                             `json:"disabled"`
	DisabledModels []string                         `json:"disabled_models,omitempty"`
	Billing        string                           `json:"billing,omitempty"`
	UsageSecretRef string                           `json:"usage_secret_ref,omitempty"`
	Account        string                           `json:"account,omitempty"`
	DefaultModel   string                           `json:"default_model,omitempty"`
	ModelMeta      map[string]service.ModelMetadata `json:"model_meta,omitempty"`
	HasAPIKey      bool                             `json:"has_api_key"`
	TokenPlan      bool                             `json:"token_plan"`
	CodingPlan     bool                             `json:"coding_plan"`
	ConsoleURL     string                           `json:"console_url,omitempty"`
}

type gatewayAPIView struct {
	Compress              bool   `json:"compress"`
	CompressMin           int    `json:"compress_min"`
	CompressKeep          int    `json:"compress_keep"`
	Auth                  string `json:"auth"`
	TokenSet              bool   `json:"token_set"`
	LogFile               string `json:"log_file"`
	BailianUsageSecretRef string `json:"bailian_usage_secret_ref"`
}

type providerAPIResponse struct {
	DefaultModel string            `json:"default_model"`
	AutoRoute    bool              `json:"auto_route"`
	Gateway      gatewayAPIView    `json:"gateway"`
	Providers    []providerAPIView `json:"providers"`
}

type providerAPIRequest struct {
	Name           string                           `json:"name"`
	BaseURL        string                           `json:"base_url"`
	APIKey         *string                          `json:"api_key"`
	APIType        string                           `json:"api_type"`
	Vendor         string                           `json:"vendor"`
	ModelVendors   map[string]string                `json:"model_vendors"`
	Models         []string                         `json:"models"`
	Disabled       *bool                            `json:"disabled"`
	DisabledModels []string                         `json:"disabled_models"`
	Billing        string                           `json:"billing"`
	UsageSecretRef *string                          `json:"usage_secret_ref"`
	Account        *string                          `json:"account"`
	DefaultModel   *string                          `json:"default_model"`
	ModelMeta      map[string]service.ModelMetadata `json:"model_meta"`
}

type providerStatusAPIRequest struct {
	Disabled bool `json:"disabled"`
}

type providerModelStatusAPIRequest struct {
	Model    string `json:"model"`
	Disabled bool   `json:"disabled"`
}

type defaultModelAPIRequest struct {
	DefaultModel string `json:"default_model"`
}

type autoRouteAPIRequest struct {
	AutoRoute bool `json:"auto_route"`
}

type fetchProviderModelsAPIRequest struct {
	Name    string  `json:"name"`
	BaseURL string  `json:"base_url"`
	APIType string  `json:"api_type"`
	APIKey  *string `json:"api_key"`
}

type fetchProviderModelsAPIResponse struct {
	Models []string `json:"models"`
}

func newProviderAPIResponse(gw service.GatewayConfig) providerAPIResponse {
	views := make([]providerAPIView, 0, len(gw.Providers))
	for _, raw := range gw.Providers {
		p := raw.Normalized()
		view := providerAPIView{
			Name:           p.Name,
			BaseURL:        p.BaseURL,
			APIType:        p.APIType,
			Vendor:         p.Vendor,
			ModelVendors:   p.ModelVendors,
			Models:         p.Models,
			Disabled:       p.Disabled,
			DisabledModels: p.DisabledModels,
			Billing:        p.Billing,
			UsageSecretRef: p.UsageSecretRef,
			Account:        p.Account,
			DefaultModel:   p.DefaultModel,
			ModelMeta:      p.ModelMeta,
			HasAPIKey:      p.APIKey != "",
		}
		if service.IsBailianCodingPlanProvider(p) {
			view.CodingPlan = true
			view.ConsoleURL = service.BailianCodingPlanConsoleURL
		} else if service.IsBailianTokenPlanProvider(p) {
			view.TokenPlan = true
			view.ConsoleURL = service.BailianTokenPlanConsoleURL
		}
		views = append(views, view)
	}
	auth := strings.TrimSpace(gw.Auth)
	if auth == "" {
		auth = "none"
	}
	gateway := gatewayAPIView{
		Compress:              gw.Compress,
		CompressMin:           gw.CompressMin,
		CompressKeep:          gw.CompressKeep,
		Auth:                  auth,
		TokenSet:              strings.TrimSpace(gw.Token) != "",
		LogFile:               strings.TrimSpace(gw.LogFile),
		BailianUsageSecretRef: strings.TrimSpace(gw.BailianUsageSecretRef),
	}
	return providerAPIResponse{
		DefaultModel: strings.TrimSpace(gw.DefaultModel),
		AutoRoute:    gw.AutoRoute,
		Gateway:      gateway,
		Providers:    views,
	}
}

func (s *Server) handleListProviders(w http.ResponseWriter, r *http.Request) {
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleCreateProvider(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req providerAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	p := service.ProviderConfig{
		Name:           req.Name,
		BaseURL:        req.BaseURL,
		APIType:        req.APIType,
		Vendor:         req.Vendor,
		ModelVendors:   req.ModelVendors,
		Models:         req.Models,
		DisabledModels: req.DisabledModels,
		Billing:        req.Billing,
		ModelMeta:      req.ModelMeta,
	}
	if req.Disabled != nil {
		p.Disabled = *req.Disabled
	}
	if req.APIKey != nil {
		p.APIKey = *req.APIKey
	}
	if req.UsageSecretRef != nil {
		p.UsageSecretRef = *req.UsageSecretRef
	}
	if req.Account != nil {
		p.Account = *req.Account
	}
	if req.DefaultModel != nil {
		p.DefaultModel = *req.DefaultModel
	}
	p = p.Normalized()
	if p.Name != "" && findProviderIndex(cfg.Gateway.Providers, p.Name) >= 0 {
		writeAPIError(w, http.StatusConflict, fmt.Sprintf("provider %q already exists", p.Name))
		return
	}
	cfg.Gateway.Providers = append(cfg.Gateway.Providers, p)
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyProviderRoutes(cfg.Gateway.Providers)
	writeAPIJSON(w, http.StatusCreated, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleUpdateProvider(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req providerAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	idx := findProviderIndex(cfg.Gateway.Providers, name)
	if idx < 0 {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("provider %q not found", name))
		return
	}
	existing := cfg.Gateway.Providers[idx].Normalized()
	p := service.ProviderConfig{
		Name:           req.Name,
		BaseURL:        req.BaseURL,
		APIType:        req.APIType,
		Vendor:         req.Vendor,
		ModelVendors:   req.ModelVendors,
		Models:         req.Models,
		Disabled:       existing.Disabled,
		DisabledModels: existing.DisabledModels,
		Billing:        req.Billing,
		UsageSecretRef: existing.UsageSecretRef,
		Account:        existing.Account,
		DefaultModel:   existing.DefaultModel,
		ModelMeta:      req.ModelMeta,
		APIKey:         existing.APIKey,
	}
	if req.Disabled != nil {
		p.Disabled = *req.Disabled
	}
	if req.DisabledModels != nil {
		p.DisabledModels = req.DisabledModels
	}
	if req.APIKey != nil {
		p.APIKey = *req.APIKey
	}
	if req.UsageSecretRef != nil {
		p.UsageSecretRef = *req.UsageSecretRef
	}
	if req.Account != nil {
		p.Account = *req.Account
	}
	if req.DefaultModel != nil {
		p.DefaultModel = *req.DefaultModel
	}
	p = p.Normalized()
	if p.Name != existing.Name {
		if findProviderIndex(cfg.Gateway.Providers, p.Name) >= 0 {
			writeAPIError(w, http.StatusConflict, fmt.Sprintf("provider %q already exists", p.Name))
			return
		}
	}
	cfg.Gateway.Providers[idx] = p
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyProviderRoutes(cfg.Gateway.Providers)
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleProviderStatus(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req providerStatusAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	idx := findProviderIndex(cfg.Gateway.Providers, name)
	if idx < 0 {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("provider %q not found", name))
		return
	}
	p := cfg.Gateway.Providers[idx].Normalized()
	p.Disabled = req.Disabled
	cfg.Gateway.Providers[idx] = p
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyProviderRoutes(cfg.Gateway.Providers)
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleProviderModelStatus(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req providerModelStatusAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		writeAPIError(w, http.StatusBadRequest, "model is required")
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	idx := findProviderIndex(cfg.Gateway.Providers, name)
	if idx < 0 {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("provider %q not found", name))
		return
	}
	p := cfg.Gateway.Providers[idx].Normalized()
	if len(p.Models) > 0 {
		configured := false
		for _, m := range p.Models {
			if m == model {
				configured = true
				break
			}
		}
		if !configured {
			writeAPIError(w, http.StatusBadRequest, fmt.Sprintf("model %q is not configured on provider %q", model, name))
			return
		}
	}
	disabledModels := make([]string, 0, len(p.DisabledModels)+1)
	found := false
	for _, existing := range p.DisabledModels {
		if existing == model {
			found = true
			if req.Disabled {
				disabledModels = append(disabledModels, existing)
			}
			continue
		}
		disabledModels = append(disabledModels, existing)
	}
	if req.Disabled && !found {
		disabledModels = append(disabledModels, model)
	}
	p.DisabledModels = disabledModels
	cfg.Gateway.Providers[idx] = p.Normalized()
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyProviderRoutes(cfg.Gateway.Providers)
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	idx := findProviderIndex(cfg.Gateway.Providers, name)
	if idx < 0 {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("provider %q not found", name))
		return
	}
	if len(cfg.Gateway.Providers) == 1 {
		writeAPIError(w, http.StatusConflict, "cannot remove the last provider; add another provider first")
		return
	}
	cfg.Gateway.Providers = append(cfg.Gateway.Providers[:idx], cfg.Gateway.Providers[idx+1:]...)
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyProviderRoutes(cfg.Gateway.Providers)
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleDefaultModel(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req defaultModelAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	cfg.Gateway.DefaultModel = strings.TrimSpace(req.DefaultModel)
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyDefaultModel(cfg.Gateway.DefaultModel)
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) handleProviderUsage(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	s.configMu.Lock()
	cfg, err := service.LoadConfig(s.configPath)
	s.configMu.Unlock()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	idx := findProviderIndex(cfg.Gateway.Providers, name)
	if idx < 0 {
		writeAPIError(w, http.StatusNotFound, fmt.Sprintf("provider %q not found", name))
		return
	}
	provider := cfg.Gateway.Providers[idx].Normalized()
	if bailianUsageKindForProvider(provider) == "" {
		writeAPIError(w, http.StatusBadRequest, "用量查询仅支持百炼 Token Plan / Coding Plan 厂商")
		return
	}
	fetcher := s.bailianUsage
	if fetcher == nil {
		fetcher = newBailianUsageFetcher()
	}
	// Per-request copy: the shared fetcher stays read-only, while this query
	// carries the current config's secret ref and the CMDB reader. A provider's
	// own usage_secret_ref wins over gateway.bailian_usage_secret_ref so each
	// Bailian account can be backed by its own sealed AK/SK.
	queryFetcher := *fetcher
	queryFetcher.secretRef = strings.TrimSpace(provider.UsageSecretRef)
	if queryFetcher.secretRef == "" {
		queryFetcher.secretRef = strings.TrimSpace(cfg.Gateway.BailianUsageSecretRef)
	}
	queryFetcher.resolveSecret = s.bailianUsageSecretReader
	usage, err := queryFetcher.fetch(r.Context(), provider)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, usage)
}

func (s *Server) handleFetchProviderModels(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req fetchProviderModelsAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	baseURL := strings.TrimSpace(req.BaseURL)
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		writeAPIError(w, http.StatusBadRequest, "base_url must be a valid http or https URL")
		return
	}
	apiType := strings.ToLower(strings.TrimSpace(req.APIType))
	if apiType == "" {
		apiType = "openai"
	}
	if apiType != "openai" && apiType != "anthropic" {
		writeAPIError(w, http.StatusBadRequest, `api_type must be "openai" or "anthropic"`)
		return
	}
	apiKey := ""
	if req.APIKey != nil {
		apiKey = strings.TrimSpace(*req.APIKey)
	}
	name := strings.TrimSpace(req.Name)
	if apiKey == "" && name != "" {
		s.configMu.Lock()
		cfg, loadErr := service.LoadConfig(s.configPath)
		s.configMu.Unlock()
		if loadErr != nil {
			writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", loadErr))
			return
		}
		if idx := findProviderIndex(cfg.Gateway.Providers, name); idx >= 0 {
			apiKey = cfg.Gateway.Providers[idx].Normalized().APIKey
		}
	}
	models, err := s.fetchProviderModels(r.Context(), baseURL, apiType, apiKey)
	if err != nil {
		writeAPIError(w, http.StatusBadGateway, fmt.Sprintf("fetch models: %v", err))
		return
	}
	writeAPIJSON(w, http.StatusOK, fetchProviderModelsAPIResponse{Models: models})
}

func (s *Server) fetchProviderModels(ctx context.Context, baseURL, apiType, apiKey string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, providerModelsTimeout)
	defer cancel()

	target := upstreamTarget(baseURL, "/v1/models")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %v", redactProviderSecret(err.Error(), apiKey))
	}
	req.Header.Set("Accept", "application/json")
	applyProviderAuth(req.Header, proxyTarget{upstream: baseURL, apiKey: apiKey, apiType: apiType})
	if apiType == "anthropic" {
		req.Header.Set("anthropic-version", providerModelsAPIVersion)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request upstream: %v", redactProviderSecret(err.Error(), apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxProviderModelsBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read upstream response: %v", redactProviderSecret(err.Error(), apiKey))
	}
	if len(body) > maxProviderModelsBytes {
		return nil, fmt.Errorf("upstream response exceeds %d bytes", maxProviderModelsBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := summarizeProviderError(body)
		if detail != "" {
			return nil, fmt.Errorf("upstream returned HTTP %d: %s", resp.StatusCode, redactProviderSecret(detail, apiKey))
		}
		return nil, fmt.Errorf("upstream returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode upstream response: %v", redactProviderSecret(err.Error(), apiKey))
	}
	models := make([]string, 0, len(payload.Data))
	seen := make(map[string]bool, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, id)
	}
	return models, nil
}

func summarizeProviderError(body []byte) string {
	text := strings.TrimSpace(string(body))
	if text == "" {
		return ""
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal(body, &payload) == nil {
		if raw, ok := payload["error"]; ok {
			var nested struct {
				Message string `json:"message"`
			}
			var msg string
			switch {
			case json.Unmarshal(raw, &nested) == nil && strings.TrimSpace(nested.Message) != "":
				text = nested.Message
			case json.Unmarshal(raw, &msg) == nil && strings.TrimSpace(msg) != "":
				text = msg
			}
		} else if raw, ok := payload["message"]; ok {
			var msg string
			if json.Unmarshal(raw, &msg) == nil && strings.TrimSpace(msg) != "" {
				text = msg
			}
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	if runes := []rune(text); len(runes) > maxProviderErrorRunes {
		text = string(runes[:maxProviderErrorRunes]) + "…"
	}
	return text
}

func redactProviderSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[redacted]")
}

func (s *Server) handleAutoRoute(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req autoRouteAPIRequest
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cfg, err := service.LoadConfig(s.configPath)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("load config: %v", err))
		return
	}
	cfg.Gateway.AutoRoute = req.AutoRoute
	if err := cfg.Gateway.Validate(); err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := service.SaveConfig(s.configPath, cfg); err != nil {
		writeAPIError(w, http.StatusInternalServerError, fmt.Sprintf("save config: %v", err))
		return
	}
	s.applyAutoRoute(cfg.Gateway.AutoRoute)
	writeAPIJSON(w, http.StatusOK, newProviderAPIResponse(cfg.Gateway))
}

func (s *Server) applyProviderRoutes(providers []service.ProviderConfig) {
	next := *s.rt.Load()
	next.providers = buildProviderRoutes(providers)
	s.rt.Store(&next)
}

func (s *Server) applyDefaultModel(model string) {
	next := *s.rt.Load()
	next.defaultModel = strings.TrimSpace(model)
	s.rt.Store(&next)
}

func (s *Server) applyAutoRoute(enabled bool) {
	next := *s.rt.Load()
	next.autoRoute = enabled
	s.rt.Store(&next)
}

func findProviderIndex(providers []service.ProviderConfig, name string) int {
	for i, raw := range providers {
		if raw.Normalized().Name == name {
			return i
		}
	}
	return -1
}

func requireSameOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		writeAPIError(w, http.StatusForbidden, "cross-origin request rejected")
		return false
	}
	return true
}

func decodeAPIJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeAPIError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxProviderAPIBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "body must contain a single JSON object")
		return false
	}
	return true
}

func writeAPIJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		fmt.Printf("encode api response: %v\n", err)
	}
}

func writeAPIError(w http.ResponseWriter, status int, msg string) {
	writeAPIJSON(w, status, map[string]string{"error": msg})
}
