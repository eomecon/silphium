package gateway

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/eomecon/silphium/internal/bailian"
	"github.com/eomecon/silphium/internal/compress"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/deepseek"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/gemini"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/minimax"
	"github.com/eomecon/silphium/internal/moonshot"
	"github.com/eomecon/silphium/internal/protocol"
	"github.com/eomecon/silphium/internal/router"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/vendor"
	"github.com/eomecon/silphium/internal/volcengine"
)

// maxRequestBodyBytes caps the request body the gateway will read into memory.
// Model requests with long histories can be several MiB; 64 MiB is generous
// for a single turn while keeping a runaway or hostile client bounded.
const maxRequestBodyBytes = 64 << 20

// Server represents the gateway HTTP server.
type Server struct {
	config      *service.GatewayConfig
	httpServer  *http.Server
	rt          atomic.Pointer[runtimeConfig]
	client      *http.Client
	startTime   time.Time
	mu          sync.RWMutex
	requests    int64
	compressed  int64
	metrics     *Metrics
	routeHealth *routeHealthTracker
	routeLog    *routeRecorder
	debugStore  DebugStore
	debugObs    llm.Observer
	// maxBodyBytes bounds a proxied request body. A field rather than a
	// constant so tests can exercise the limit without allocating 64 MiB.
	maxBodyBytes int64
	// tokens stores hashes of tokens issued by the device-code login flow.
	tokens *tokenStore
	// devices holds pending device-code authorization sessions. Purely
	// in-memory: restarting the gateway drops in-flight logins.
	deviceMu      sync.Mutex
	devices       map[string]*deviceSession
	approvalFails map[string]*deviceFailWindow
	configPath    string
	configMu      sync.Mutex
	bailianUsage  *bailianUsageFetcher
	// bailianUsageSecretReader resolves the sealed AK/SK named by
	// gateway.bailian_usage_secret_ref. It is the CMDB execution-path reader
	// (ResolveSecretForFeature), never an HTTP-facing CMDB method.
	bailianUsageSecretReader func(ctx context.Context, ciKey, name, feature string) (string, error)

	usageMu    sync.RWMutex
	usageStore UsageStore

	// Chat dependencies (0.6)
	store     ChatStore
	core      core.Core
	agent     driver.Driver
	memory    ChatMemory
	extractor ChatExtractor

	// SDLC orchestration (M1)
	sdlc SDLCService

	// Built-in knowledge-base governance
	kb KBService

	// Ops orchestration control plane
	ops OpsService

	// Access broker: SSH (and later DB/K8s) proxying with audit ledger.
	access AccessService

	// Configuration-item ledger (CMDB).
	cmdb CMDBService

	// 事件收件箱（events）: DingTalk IM / OA / mail ingested through dws.
	events EventsService

	// 事件研判（triage）: structured AI reading of an event, human-decided.
	triage TriageService

	// 平台集成（integrations）: dws install / login managed from the Web UI.
	integrations IntegrationsService

	// 「项目」 page handler (read-only project list + repo-map previews).
	repoProjects *repoProjectsHandler

	// Authenticated proxy to the host-local database for remote clients.
	dbProxy *dbProxy
}

// ChatStore is the subset of store.Store that chat handlers need.
type ChatStore interface {
	Sessions(ctx context.Context, limit int) ([]store.SessionSummary, error)
	Session(ctx context.Context, id string) (store.Session, error)
	CreateSession(ctx context.Context, title string, path string) (store.Session, error)
	DeleteSession(ctx context.Context, id string) error
	UpdateSessionChat(ctx context.Context, id, cliProfile, model string) (store.Session, error)
	UpdateSessionPath(ctx context.Context, id, path string) (store.Session, error)
	Turns(ctx context.Context, sessionID string) ([]store.Turn, error)
	ContextTurns(ctx context.Context, sessionID string, limit int) ([]store.Turn, error)
	AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error)
	SetTurnMemories(ctx context.Context, turnID string, memories []string) error
	LockedSummary(ctx context.Context, sessionID string) (store.Summary, bool, error)
}

// ChatMemory is the subset of memory.Memory that chat handlers need.
type ChatMemory interface {
	Recall(ctx context.Context, query core.Query) ([]core.Item, error)
}

// runtimeConfig holds the settings that can change while the gateway runs.
// It is swapped atomically by Reload, so an in-flight request keeps using the
// snapshot it started with.
type runtimeConfig struct {
	providers    []providerRoute
	defaultModel string
	autoRoute    bool
	compress     bool
	compressor   *compress.Compressor
	token        string
	authRequired bool
}

type providerRoute struct {
	config         service.ProviderConfig
	models         map[string]struct{}
	disabledModels map[string]struct{}
}

func (r providerRoute) modelDisabled(model string) bool {
	if r.config.Disabled {
		return true
	}
	_, disabled := r.disabledModels[model]
	return disabled
}

type proxyTarget struct {
	provider string
	upstream string
	apiKey   string
	apiType  string
	vendor   string
	account  string
}

func newRuntimeConfig(cfg *service.GatewayConfig) *runtimeConfig {
	return &runtimeConfig{
		providers:    buildProviderRoutes(cfg.Providers),
		defaultModel: strings.TrimSpace(cfg.DefaultModel),
		autoRoute:    cfg.AutoRoute,
		compress:     cfg.Compress,
		compressor:   compress.NewCompressor(cfg.CompressMin, cfg.CompressKeep),
		token:        cfg.Token,
		authRequired: cfg.AuthRequired(),
	}
}

func buildProviderRoutes(providers []service.ProviderConfig) []providerRoute {
	routes := make([]providerRoute, 0, len(providers))
	for _, raw := range providers {
		p := raw.Normalized()
		models := make(map[string]struct{}, len(p.Models))
		for _, m := range p.Models {
			models[m] = struct{}{}
		}
		disabledModels := make(map[string]struct{}, len(p.DisabledModels))
		for _, m := range p.DisabledModels {
			disabledModels[m] = struct{}{}
		}
		routes = append(routes, providerRoute{config: p, models: models, disabledModels: disabledModels})
	}
	return routes
}

// resolveTarget picks an explicitly configured provider for model:
//   - an exact match in a provider's models list;
//   - "<provider>/<model>" selects that provider and strips the prefix;
//   - a single provider with no models list accepts any model unchanged.
//
// There is no fallback between providers.
func (rt *runtimeConfig) resolveTarget(model string) (proxyTarget, string, error) {
	if len(rt.providers) == 0 {
		return proxyTarget{}, "", errors.New("gateway: no providers configured")
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return proxyTarget{}, "", errors.New("gateway: model is required")
	}
	if model == service.GatewayVirtualModel {
		target := strings.TrimSpace(rt.defaultModel)
		if target == "" {
			return proxyTarget{}, "", fmt.Errorf("gateway: virtual model %q requires gateway.default_model to be configured", model)
		}
		if target == service.GatewayVirtualModel {
			return proxyTarget{}, "", fmt.Errorf("gateway: gateway.default_model must not be the virtual model %q", model)
		}
		model = target
	}
	var disabledErr error
	for i := range rt.providers {
		route := &rt.providers[i]
		if _, ok := route.models[model]; !ok {
			continue
		}
		if route.config.Disabled {
			if disabledErr == nil {
				disabledErr = routeUnavailableErrorf("gateway: provider %q is disabled", route.config.Name)
			}
			continue
		}
		if route.modelDisabled(model) {
			if disabledErr == nil {
				disabledErr = routeUnavailableErrorf("gateway: model %q is disabled on provider %q", model, route.config.Name)
			}
			continue
		}
		return targetFromProvider(route.config, model), model, nil
	}
	if slash := strings.IndexByte(model, '/'); slash > 0 && slash < len(model)-1 {
		name := strings.TrimSpace(model[:slash])
		rest := strings.TrimSpace(model[slash+1:])
		if rest != "" {
			for i := range rt.providers {
				route := &rt.providers[i]
				if route.config.Name == name {
					if route.config.Disabled {
						return proxyTarget{}, "", routeUnavailableErrorf("gateway: provider %q is disabled", name)
					}
					if route.modelDisabled(rest) {
						return proxyTarget{}, "", routeUnavailableErrorf("gateway: model %q is disabled on provider %q", rest, name)
					}
					return targetFromProvider(route.config, rest), rest, nil
				}
			}
		}
	}
	if len(rt.providers) == 1 && len(rt.providers[0].models) == 0 {
		route := &rt.providers[0]
		if route.config.Disabled {
			return proxyTarget{}, "", routeUnavailableErrorf("gateway: provider %q is disabled", route.config.Name)
		}
		if route.modelDisabled(model) {
			return proxyTarget{}, "", routeUnavailableErrorf("gateway: model %q is disabled on provider %q", model, route.config.Name)
		}
		return targetFromProvider(route.config, model), model, nil
	}
	if disabledErr != nil {
		return proxyTarget{}, "", disabledErr
	}
	return proxyTarget{}, "", fmt.Errorf("gateway: no provider configured for model %q", model)
}

// autoCandidates enumerates configured provider/model pairs in declaration
// order, so equal scores keep a stable winner.
func (rt *runtimeConfig) autoCandidates() []router.Candidate {
	candidates := make([]router.Candidate, 0)
	order := 0
	for _, route := range rt.providers {
		if route.config.Disabled {
			continue
		}
		for _, model := range route.config.Models {
			if route.modelDisabled(model) {
				continue
			}
			meta := route.config.ModelMeta[model]
			candidates = append(candidates, router.Candidate{
				Provider:      route.config.Name,
				Model:         model,
				Billing:       service.EffectiveBilling(route.config.Billing, meta),
				Capabilities:  meta.Capabilities,
				ContextWindow: meta.ContextWindow,
				Quality:       meta.Quality,
				Cost:          meta.Cost,
				Priority:      meta.Priority,
				Order:         order,
			})
			order++
		}
	}
	return candidates
}

func (rt *runtimeConfig) autoCandidatesWithHealth(health *routeHealthTracker) []router.Candidate {
	candidates := rt.autoCandidates()
	if health == nil {
		return candidates
	}
	for i := range candidates {
		snap := health.Snapshot(candidates[i].Provider, candidates[i].Model)
		if snap.LatencyMs > 0 {
			candidates[i].LatencyMs = snap.LatencyMs
		}
		if snap.Unavailable {
			candidates[i].Unavailable = true
			candidates[i].UnavailableReason = snap.UnavailableReason
		}
	}
	return candidates
}

// resolveRequestTarget applies opt-in auto-routing only to the virtual model.
// Explicit model names and provider/model prefixes keep their exact meaning.
// Auto-routing never falls back to default_model: when every candidate is
// unavailable or context-rejected the request fails instead of silently
// leaving the chosen routing tier.
func (rt *runtimeConfig) resolveRequestTarget(model, boundProvider string, body []byte, req map[string]any, health *routeHealthTracker) (proxyTarget, string, *router.Decision, error) {
	model = strings.TrimSpace(model)
	boundProvider = strings.TrimSpace(boundProvider)
	if model == service.GatewayVirtualModel && rt.autoRoute {
		classification := router.Classify(body, req)
		candidates := rt.autoCandidatesWithHealth(health)
		if len(candidates) == 0 {
			return proxyTarget{}, "", nil, routeUnavailableErrorf(
				"gateway: auto route has no configured models for intent %q", classification.Intent)
		}
		decision, ok := router.Pick(candidates, classification)
		if !ok {
			if routeOnlyContextRejected(decision.Rejected) {
				return proxyTarget{}, "", nil, fmt.Errorf(
					"gateway: auto route: all candidates rejected by context window for intent %q (estimated %d tokens)",
					classification.Intent, classification.EstimatedTokens)
			}
			return proxyTarget{}, "", nil, routeUnavailableErrorf(
				"gateway: auto route has no available model for intent %q: %s",
				classification.Intent, routeRejectionSummary(decision.Rejected))
		}
		for i := range rt.providers {
			if rt.providers[i].config.Name == decision.Chosen.Provider {
				target := targetFromProvider(rt.providers[i].config, decision.Chosen.Model)
				return target, decision.Chosen.Model, &decision, nil
			}
		}
		return proxyTarget{}, "", nil, routeUnavailableErrorf(
			"gateway: auto route selected unknown provider %q", decision.Chosen.Provider)
	}
	if boundProvider != "" && (model == "" || model == service.GatewayVirtualModel) {
		target, forwarded, err := rt.resolveBoundTarget(boundProvider)
		return target, forwarded, nil, err
	}
	target, forwarded, err := rt.resolveTarget(model)
	return target, forwarded, nil, err
}

// resolveBoundTarget serves the virtual model for a device token bound to a
// provider: it returns that provider's default model. A binding to a missing,
// disabled or model-less provider is an error — never a silent fallback to
// another provider, so a forgotten switch cannot spend the wrong account.
func (rt *runtimeConfig) resolveBoundTarget(providerName string) (proxyTarget, string, error) {
	for i := range rt.providers {
		route := &rt.providers[i]
		if route.config.Name != providerName {
			continue
		}
		if route.config.Disabled {
			return proxyTarget{}, "", routeUnavailableErrorf("gateway: bound provider %q is disabled", providerName)
		}
		model := route.config.ResolvedDefaultModel()
		if model == "" {
			return proxyTarget{}, "", routeUnavailableErrorf("gateway: bound provider %q has no available model", providerName)
		}
		return targetFromProvider(route.config, model), model, nil
	}
	return proxyTarget{}, "", routeUnavailableErrorf("gateway: bound provider %q is not configured", providerName)
}

func routeOnlyContextRejected(rejected []router.Rejection) bool {
	if len(rejected) == 0 {
		return false
	}
	for _, rej := range rejected {
		if rej.Reason != "context_window" {
			return false
		}
	}
	return true
}

func routeRejectionSummary(rejected []router.Rejection) string {
	if len(rejected) == 0 {
		return "no eligible candidates"
	}
	const maxShown = 6
	parts := make([]string, 0, min(len(rejected), maxShown))
	for i, rej := range rejected {
		if i >= maxShown {
			parts = append(parts, fmt.Sprintf("+%d more", len(rejected)-maxShown))
			break
		}
		parts = append(parts, fmt.Sprintf("%s/%s=%s", rej.Provider, rej.Model, rej.Reason))
	}
	return strings.Join(parts, ", ")
}

func (rt *runtimeConfig) virtualModelAvailable() bool {
	if rt.autoRoute && len(rt.autoCandidates()) > 0 {
		return true
	}
	_, _, err := rt.resolveTarget(service.GatewayVirtualModel)
	return err == nil
}

func targetFromProvider(p service.ProviderConfig, model string) proxyTarget {
	v := p.Vendor
	if modelVendor, ok := p.ModelVendors[model]; ok {
		v = modelVendor
	}
	return proxyTarget{provider: p.Name, upstream: p.BaseURL, apiKey: p.APIKey, apiType: p.APIType, vendor: v, account: p.Account}
}

func (t proxyTarget) effectiveVendor() string {
	v := vendor.Normalize(t.vendor)
	if v != vendor.Auto {
		return v
	}
	if bailian.IsEndpoint(t.upstream) {
		return vendor.Bailian
	}
	if deepseek.IsEndpoint(t.upstream) {
		return vendor.DeepSeek
	}
	if volcengine.IsEndpoint(t.upstream) {
		return vendor.Volcengine
	}
	if minimax.IsEndpoint(t.upstream) {
		return vendor.MiniMax
	}
	if moonshot.IsEndpoint(t.upstream) {
		return vendor.Moonshot
	}
	if gemini.IsEndpoint(t.upstream) {
		return vendor.Gemini
	}
	return vendor.Generic
}

func applyProviderAuth(h http.Header, target proxyTarget) {
	if target.apiKey == "" {
		if protocol.UpstreamProtocol(target.apiType) == protocol.Anthropic {
			h.Set("Anthropic-Version", "2023-06-01")
		}
		return
	}
	if protocol.UpstreamProtocol(target.apiType) == protocol.Anthropic {
		h.Del("Authorization")
		h.Del("x-api-key")
		if target.effectiveVendor() == vendor.Moonshot {
			h.Set("Authorization", "Bearer "+target.apiKey)
		} else {
			h.Set("x-api-key", target.apiKey)
		}
		h.Set("Anthropic-Version", "2023-06-01")
		return
	}
	h.Del("Authorization")
	h.Del("x-api-key")
	h.Del("Anthropic-Version")
	h.Del("anthropic-beta")
	h.Set("Authorization", "Bearer "+target.apiKey)
}

// gatewayTokenHeader is the preferred way for clients to present the gateway
// token: unlike Authorization/x-api-key it never collides with an upstream
// provider key.
const gatewayTokenHeader = "X-Silphium-Token"

// guard enforces the gateway's access policy:
//   - /health and the /auth/* login endpoints never require a token.
//   - local (loopback) requests never require a token: this is a single-user
//     machine, so processes on the gateway host are already trusted. The Host
//     header must also be a loopback name so a DNS-rebound browser request
//     cannot borrow loopback trust.
//   - when auth is enabled (gateway.token set, or gateway.auth = "device"),
//     remote requests to every other route — including /stats and /ui —
//     require either the static token or a token issued by device_code login.
//   - when auth is disabled (trusted LAN), remote requests are allowed.
//
// Whenever a request carries a matching gateway credential, that header is
// removed before proxying so the secret is never forwarded upstream.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAuthEndpoint(r.URL.Path) || isPublicUIAsset(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		rt := s.rt.Load()
		identity, authenticated := s.consumeGatewayCredential(r, rt.token)
		localRequest := isLoopbackRequest(r) && isLoopbackHostHeader(r.Host)
		if !rt.authRequired || r.URL.Path == "/health" || localRequest || authenticated {
			if !authenticated {
				if localRequest {
					identity = callerIdentity{Caller: callerLocal}
				} else {
					identity = callerIdentity{Caller: callerRemote}
				}
			}
			r = withCallerIdentity(r, identity)
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

// isAuthEndpoint reports whether path is one of the device-code login
// endpoints. Those must be reachable before a client has a token. Matching is
// exact (not a prefix) so a crafted path cannot bypass auth.
func isAuthEndpoint(path string) bool {
	switch path {
	case "/auth/status", "/auth/device/code", "/auth/device/token", "/auth/device", "/auth/device/approve":
		return true
	default:
		return false
	}
}

// isLoopbackRequest reports whether the connection came from this machine.
// Forwarding headers are deliberately ignored: they are client-controlled.
func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// isLoopbackHostHeader reports whether the request Host header names a
// loopback host (with or without a port).
func isLoopbackHostHeader(hostport string) bool {
	host := strings.TrimSpace(hostport)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.Trim(host, "[]")
	}
	return service.IsLoopbackHost(host)
}

// consumeGatewayCredential checks X-Silphium-Token, Authorization: Bearer and
// x-api-key against the static gateway token and device-issued tokens. Every
// header that carries a valid gateway credential is deleted (so it is not
// forwarded upstream) and true is returned. A present-but-invalid
// X-Silphium-Token fails outright, since it is a dedicated gateway header.
// Caller labels that do not come from a device token name. Device tokens use
// their display name (TokenRecord.Caller) so the report reads 「家里 Mac」.
const (
	callerLocal  = "local"  // loopback on the gateway host itself (kube)
	callerRemote = "remote" // auth disabled and reached over the network
	callerStatic = "token"  // the static gateway token
	callerNoAuth = ""
)

// callerIdentity is who sent a request: resolved by the auth guard from the
// gateway credential (or loopback) and carried in the request context so the
// proxy and usage attribution can see it.
type callerIdentity struct {
	Caller          string
	DefaultProvider string
}

type callerContextKey struct{}

func withCallerIdentity(r *http.Request, id callerIdentity) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), callerContextKey{}, id))
}

// callerIdentityFrom returns the request's caller identity; requests that
// bypassed the guard default to local.
func callerIdentityFrom(r *http.Request) callerIdentity {
	if id, ok := r.Context().Value(callerContextKey{}).(callerIdentity); ok && id.Caller != callerNoAuth {
		return id
	}
	return callerIdentity{Caller: callerLocal}
}

// consumeGatewayCredential checks X-Silphium-Token, Authorization: Bearer and
// x-api-key against the static gateway token and device-issued tokens. Every
// header that carries a valid gateway credential is deleted (so it is not
// forwarded upstream) and the caller identity it proves is returned. A
// present-but-invalid X-Silphium-Token fails outright, since it is a dedicated
// gateway header.
func (s *Server) consumeGatewayCredential(r *http.Request, staticToken string) (callerIdentity, bool) {
	var identity callerIdentity
	matched := false
	accept := func(candidate string) bool {
		id, ok := s.credentialIdentity(candidate, staticToken)
		if !ok {
			return false
		}
		identity = id
		matched = true
		return true
	}
	if v := strings.TrimSpace(r.Header.Get(gatewayTokenHeader)); v != "" {
		if !accept(v) {
			return callerIdentity{}, false
		}
		r.Header.Del(gatewayTokenHeader)
	}
	if v := strings.TrimSpace(r.Header.Get("Authorization")); v != "" {
		if scheme, credential, ok := strings.Cut(v, " "); ok && strings.EqualFold(scheme, "Bearer") {
			if accept(strings.TrimSpace(credential)) {
				r.Header.Del("Authorization")
			}
		}
	}
	if v := strings.TrimSpace(r.Header.Get("x-api-key")); v != "" {
		if accept(v) {
			r.Header.Del("x-api-key")
		}
	}
	return identity, matched
}

// credentialIdentity resolves candidate to the caller it proves: the static
// token, or a device token record (name + bound default provider).
func (s *Server) credentialIdentity(candidate, staticToken string) (callerIdentity, bool) {
	if candidate == "" {
		return callerIdentity{}, false
	}
	if staticToken != "" && secretEqual(candidate, staticToken) {
		return callerIdentity{Caller: callerStatic}, true
	}
	if strings.HasPrefix(candidate, issuedTokenPrefix) && s.tokens != nil {
		if rec, ok := s.tokens.Identify(candidate); ok {
			return callerIdentity{Caller: rec.Caller(), DefaultProvider: rec.DefaultProvider}, true
		}
	}
	return callerIdentity{}, false
}

func secretEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// Reload applies the hot-reloadable settings (providers, default model and
// compression) to a running server. Listener settings (host, port) cannot
// change in place: when they differ, the reloadable settings are still applied
// and the error says a restart is required.
func (s *Server) Reload(cfg *service.GatewayConfig) error {
	if cfg == nil {
		return errors.New("gateway: nil config")
	}
	if len(cfg.Providers) == 0 {
		return errors.New("gateway: no providers configured")
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("gateway: %w", err)
	}
	s.rt.Store(newRuntimeConfig(cfg))
	if s.routeHealth != nil {
		s.routeHealth.Reset()
	}
	if cfg.Host != s.config.Host || cfg.Port != s.config.Port {
		return fmt.Errorf("gateway: listener change to %s:%d requires restart (other settings reloaded)", cfg.Host, cfg.Port)
	}
	return nil
}

// upstreamResponseHeaderTimeout bounds how long the gateway waits for the
// upstream to start responding. It deliberately does NOT bound streaming body
// reads: SSE streams can run for minutes, and http.Client.Timeout would also
// cover reading the response body, cutting active streams short with
// "context deadline exceeded (Client.Timeout or context cancellation while
// reading body)". Body reads are instead cancelled via the inbound request
// context when the downstream client disconnects.
const upstreamResponseHeaderTimeout = 5 * time.Minute

// NewServer creates a new gateway server.
func NewServer(cfg *service.GatewayConfig) *Server {
	// Shared HTTP client with connection pooling so requests reuse TCP connections.
	// No overall Client.Timeout: it would kill long-lived SSE streams.
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		// ForceAttemptHTTP2 re-enables HTTP/2, which a custom DialContext
		// disables by default.
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: upstreamResponseHeaderTimeout,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       90 * time.Second,
	}
	tokenFile := strings.TrimSpace(cfg.TokenFile)
	if tokenFile == "" {
		tokenFile = service.GatewayTokensPath()
	}
	s := &Server{
		config:        cfg,
		client:        &http.Client{Transport: transport},
		startTime:     time.Now(),
		metrics:       NewMetrics(100),
		routeHealth:   newRouteHealthTracker(),
		routeLog:      newRouteRecorder(),
		maxBodyBytes:  maxRequestBodyBytes,
		tokens:        newTokenStore(tokenFile),
		devices:       map[string]*deviceSession{},
		approvalFails: map[string]*deviceFailWindow{},
		configPath:    service.ConfigPath(),
		bailianUsage:  newBailianUsageFetcher(),
	}
	s.rt.Store(newRuntimeConfig(cfg))
	return s
}

// SetChatDeps injects the store, core, and memory dependencies for chat handlers.
// Called after NewServer but before Start.
func (s *Server) SetChatDeps(store ChatStore, core core.Core, memory ChatMemory) {
	s.store = store
	s.core = core
	s.memory = memory
}

// SetChatAgent injects the external agent driver used by agent-backed web chat
// sessions. Called after NewServer but before Start.
func (s *Server) SetChatAgent(agent driver.Driver) {
	s.agent = agent
}

// BuildChatCore creates a core.Core from the current provider config.
// Returns nil if no providers are configured or the default model is unavailable.
func (s *Server) BuildChatCore() core.Core {
	rt := s.rt.Load()
	if rt == nil || len(rt.providers) == 0 {
		return nil
	}

	model := rt.defaultModel
	if model == "" {
		return nil
	}

	target, resolvedModel, err := rt.resolveTarget(model)
	if err != nil {
		return nil
	}

	llmCfg := llm.Config{
		BaseURL: target.upstream,
		Model:   resolvedModel,
		APIKey:  target.apiKey,
		Timeout: 30 * time.Second,
	}

	client := llm.NewOpenAI(llmCfg)
	return core.NewChat(client)
}

// BuildCompleter returns a non-streaming model client for background work
// (triage), recording completed calls as usage with feature triage. model
// empty → the gateway's default chat model, resolved through the configured
// providers. Returns nil when no provider can serve it.
func (s *Server) BuildCompleter(model string, timeout time.Duration) (llm.Completer, string) {
	return s.BuildFeatureCompleter(FeatureTriage, model, timeout)
}

// BuildFeatureCompleter is BuildCompleter with an explicit usage feature
// label (triage, report, auto): every successful call is persisted as gateway
// usage with caller local, that feature, and the provider and account it ran
// on. Returns nil when no provider can serve the model.
func (s *Server) BuildFeatureCompleter(feature, model string, timeout time.Duration) (llm.Completer, string) {
	rt := s.rt.Load()
	if rt == nil || len(rt.providers) == 0 {
		return nil, ""
	}
	model = strings.TrimSpace(model)
	if model == "" {
		model = rt.defaultModel
	}
	if model == "" {
		return nil, ""
	}
	target, resolvedModel, err := rt.resolveTarget(model)
	if err != nil {
		return nil, ""
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if !validUsageFeature(feature) {
		feature = FeatureChat
	}
	inner := llm.NewOpenAI(llm.Config{
		BaseURL: target.upstream,
		Model:   resolvedModel,
		APIKey:  target.apiKey,
		Timeout: timeout,
	})
	return featureCompleter{
		s: s, inner: inner, feature: feature, provider: target.provider,
		account: target.account, vendor: string(target.effectiveVendor()), model: resolvedModel,
	}, resolvedModel
}

// routes registers all plain HTTP endpoints without access control.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()

	// Health endpoint
	mux.HandleFunc("/health", s.handleHealth)

	// Observability endpoints
	mux.HandleFunc("/stats", s.handleStats)
	mux.HandleFunc("/ui", s.handleUI)
	mux.HandleFunc("/ui/", s.handleUI)

	// Provider configuration endpoints used by the dashboard.
	mux.HandleFunc("GET /api/providers", s.handleListProviders)
	mux.HandleFunc("POST /api/providers", s.handleCreateProvider)
	mux.HandleFunc("POST /api/providers/models", s.handleFetchProviderModels)
	mux.HandleFunc("GET /api/providers/{name}/usage", s.handleProviderUsage)
	mux.HandleFunc("PUT /api/providers/{name}", s.handleUpdateProvider)
	mux.HandleFunc("PUT /api/providers/{name}/status", s.handleProviderStatus)
	mux.HandleFunc("PUT /api/providers/{name}/model-status", s.handleProviderModelStatus)
	mux.HandleFunc("DELETE /api/providers/{name}", s.handleDeleteProvider)
	mux.HandleFunc("GET /api/usage/report", s.handleUsageReport)
	mux.HandleFunc("GET /api/usage/export", s.handleUsageExport)
	mux.HandleFunc("PUT /api/default-model", s.handleDefaultModel)
	mux.HandleFunc("PUT /api/auto-route", s.handleAutoRoute)

	// Chat API endpoints (0.6)
	mux.HandleFunc("GET /api/chat/sessions", s.handleChatSessions)
	mux.HandleFunc("POST /api/chat/sessions", s.handleChatSessions)
	mux.HandleFunc("GET /api/chat/sessions/{id}", s.handleChatSession)
	mux.HandleFunc("PATCH /api/chat/sessions/{id}", s.updateChatSession)
	mux.HandleFunc("DELETE /api/chat/sessions/{id}", s.handleChatSession)
	mux.HandleFunc("GET /api/chat/sessions/{id}/turns", s.handleChatTurns)
	mux.HandleFunc("POST /api/chat/sessions/{id}/turns", s.handleChatTurns)
	mux.HandleFunc("GET /api/chat/cli-profiles", s.handleChatCLIProfiles)
	mux.HandleFunc("POST /api/chat/switch-cli", s.handleChatSwitchCLI)
	mux.HandleFunc("GET /api/chat/directories", s.listDirectory)

	// Remote client database proxy (authenticated by the gateway guard).
	mux.HandleFunc("GET /api/remote/db/health", s.handleRemoteDBHealth)
	mux.HandleFunc("POST /api/remote/db/rpc", s.handleRemoteDBRPC)

	// Debug capture API.
	mux.HandleFunc("GET /api/debug/calls", s.handleDebugCalls)
	mux.HandleFunc("GET /api/debug/calls/{id}", s.handleDebugCallDetail)
	mux.HandleFunc("PUT /api/debug/calls/{id}/feedback", s.handleDebugFeedback)

	// SDLC control plane API.
	mux.HandleFunc("GET /api/sdlc/work-items", s.handleSDLCWorkItems)
	mux.HandleFunc("POST /api/sdlc/work-items", s.handleSDLCWorkItems)
	mux.HandleFunc("GET /api/sdlc/work-items/{id}", s.handleSDLCWorkItem)
	mux.HandleFunc("POST /api/sdlc/work-items/{id}/{action}", s.handleSDLCWorkItemAction)
	mux.HandleFunc("POST /api/sdlc/gates/{id}/decide", s.handleSDLCGateDecide)
	mux.HandleFunc("GET /api/sdlc/events", s.handleSDLCEvents)
	mux.HandleFunc("GET /api/sdlc/dispatches/{id}/events", s.handleSDLCDispatchEvents)
	mux.HandleFunc("GET /api/sdlc/templates", s.handleSDLCTemplates)
	mux.HandleFunc("GET /api/sdlc/bots", s.handleSDLCBots)
	mux.HandleFunc("POST /api/sdlc/bots", s.handleSDLCBots)
	mux.HandleFunc("PUT /api/sdlc/bots/{key}", s.handleSDLCBot)
	mux.HandleFunc("DELETE /api/sdlc/bots/{key}", s.handleSDLCBot)
	mux.HandleFunc("GET /api/sdlc/skills", s.handleSDLCSkills)
	mux.HandleFunc("GET /api/sdlc/mcp", s.handleSDLCServers)
	mux.HandleFunc("POST /api/sdlc/mcp", s.handleSDLCServers)
	mux.HandleFunc("PUT /api/sdlc/mcp/{key}", s.handleSDLCMCPServer)
	mux.HandleFunc("DELETE /api/sdlc/mcp/{key}", s.handleSDLCMCPServer)
	mux.HandleFunc("GET /api/sdlc/drivers", s.handleSDLCDrivers)
	mux.HandleFunc("POST /api/sdlc/intent", s.handleSDLCIntent)
	mux.HandleFunc("GET /api/sdlc/prompts", s.handleSDLCPromptList)
	mux.HandleFunc("GET /api/sdlc/prompts/{id}", s.handleSDLCPromptVersions)

	// Ops orchestration API.
	mux.HandleFunc("GET /api/ops/capabilities", s.handleOpsCapabilities)
	mux.HandleFunc("GET /api/ops/capabilities/{key}", s.handleOpsCapability)
	mux.HandleFunc("GET /api/ops/profiles", s.handleOpsProfiles)
	mux.HandleFunc("GET /api/ops/profiles/{key}", s.handleOpsProfile)
	mux.HandleFunc("PUT /api/ops/profiles/{key}", s.handleOpsProfile)
	mux.HandleFunc("GET /api/ops/playbooks", s.handleOpsPlaybooks)
	mux.HandleFunc("POST /api/ops/playbooks", s.handleOpsPlaybooks)
	mux.HandleFunc("GET /api/ops/playbooks/{key}", s.handleOpsPlaybook)
	mux.HandleFunc("POST /api/ops/playbooks/{key}/versions", s.handleOpsPlaybookVersions)
	mux.HandleFunc("PUT /api/ops/playbooks/{key}/versions/{version}", s.handleOpsPlaybookVersion)
	mux.HandleFunc("POST /api/ops/playbooks/{key}/versions/{version}/validate", s.handleOpsPlaybookValidate)
	mux.HandleFunc("POST /api/ops/playbooks/{key}/versions/{version}/confirm", s.handleOpsPlaybookConfirm)
	mux.HandleFunc("GET /api/ops/runs", s.handleOpsRuns)
	mux.HandleFunc("POST /api/ops/runs", s.handleOpsRuns)
	mux.HandleFunc("GET /api/ops/runs/{id}", s.handleOpsRun)
	mux.HandleFunc("POST /api/ops/runs/{id}/resume", s.handleOpsRunResume)
	mux.HandleFunc("POST /api/ops/runs/{id}/cancel", s.handleOpsRunCancel)
	mux.HandleFunc("GET /api/ops/runs/{id}/evidence", s.handleOpsRunEvidence)
	mux.HandleFunc("GET /api/ops/runs/{id}/events", s.handleOpsRunEvents)
	mux.HandleFunc("GET /api/ops/evidence/{id}", s.handleOpsEvidence)
	mux.HandleFunc("GET /api/ops/events", s.handleOpsEvents)
	mux.HandleFunc("POST /api/ops/gates/{id}/decide", s.handleOpsGateDecide)

	// Knowledge-base governance API.
	mux.HandleFunc("GET /api/kb/tools", s.handleKBTools)
	mux.HandleFunc("GET /api/kb/stats", s.handleKBStats)
	mux.HandleFunc("POST /api/kb/tools/{tool}", s.handleKBToolCall)
	mux.HandleFunc("POST /api/kb/feedback", s.handleKBFeedback)

	// CMDB ledger API.
	mux.HandleFunc("GET /api/cmdb/cis", s.handleCMDBSearchCIs)
	mux.HandleFunc("POST /api/cmdb/cis", s.handleCMDBCreateCI)
	mux.HandleFunc("GET /api/cmdb/cis/{key}", s.handleCMDBGetCI)
	mux.HandleFunc("POST /api/cmdb/cis/{key}", s.handleCMDBUpdateCI)
	mux.HandleFunc("POST /api/cmdb/cis/{key}/retire", s.handleCMDBRetireCI)
	mux.HandleFunc("POST /api/cmdb/cis/{key}/restore", s.handleCMDBRestoreCI)
	mux.HandleFunc("GET /api/cmdb/cis/{key}/neighbors", s.handleCMDBNeighbors)
	mux.HandleFunc("GET /api/cmdb/cis/{key}/context", s.handleCMDBContext)
	mux.HandleFunc("GET /api/cmdb/cis/{key}/events", s.handleCMDBEvents)
	// Sealed secrets (pilot): HTTP-only, local CLI writes via hidden prompt or
	// stdin; responses carry metadata only. No MCP tool touches these routes.
	mux.HandleFunc("GET /api/cmdb/cis/{key}/secrets", s.handleCMDBListSecrets)
	mux.HandleFunc("POST /api/cmdb/cis/{key}/secrets", s.handleCMDBSetSecret)
	mux.HandleFunc("DELETE /api/cmdb/cis/{key}/secrets/{name}", s.handleCMDBDeleteSecret)
	mux.HandleFunc("/api/cmdb/cis/{key}/secrets", handleCMDBSecretMethodNotAllowed)
	mux.HandleFunc("/api/cmdb/cis/{key}/secrets/{name}", handleCMDBSecretMethodNotAllowed)
	mux.HandleFunc("GET /api/cmdb/rels", s.handleCMDBListRels)
	mux.HandleFunc("POST /api/cmdb/rels", s.handleCMDBAddRel)
	mux.HandleFunc("DELETE /api/cmdb/rels", s.handleCMDBRemoveRel)
	mux.HandleFunc("GET /api/cmdb/links", s.handleCMDBListLinks)
	mux.HandleFunc("POST /api/cmdb/links", s.handleCMDBAddLink)
	mux.HandleFunc("DELETE /api/cmdb/links", s.handleCMDBRemoveLink)
	mux.HandleFunc("POST /api/cmdb/seed", s.handleCMDBSeed)
	mux.HandleFunc("GET /api/cmdb/export", s.handleCMDBExport)

	// 事件收件箱（events）API：钉钉 IM / OA / 邮件经 dws 入账的事件。
	mux.HandleFunc("GET /api/events/items", s.handleEventsItems)
	mux.HandleFunc("GET /api/events/items/{id}", s.handleEventsItem)
	mux.HandleFunc("POST /api/events/items/{id}/status", s.handleEventsItemStatus)
	mux.HandleFunc("GET /api/events/sources", s.handleEventsSources)
	mux.HandleFunc("POST /api/events/sources/{source}/pause", s.handleEventsSourcePause)
	mux.HandleFunc("POST /api/events/sources/{source}/resume", s.handleEventsSourceResume)

	// 事件研判（triage）API：一条事件的研判卡与人的决定（采纳 / 纠正 / 忽略 / 发送）。
	mux.HandleFunc("GET /api/triage/items/{eventId}", s.handleTriageGet)
	mux.HandleFunc("POST /api/triage/items/{eventId}/rerun", s.handleTriageRerun)
	mux.HandleFunc("POST /api/triage/items/{eventId}/decision", s.handleTriageDecision)
	mux.HandleFunc("POST /api/triage/items/{eventId}/send", s.handleTriageSend)

	// 平台集成（integrations）API：探测 dws / 钉钉登录态，网页上发起下载与登录。
	mux.HandleFunc("GET /api/integrations", s.handleIntegrationsList)
	mux.HandleFunc("GET /api/integrations/{id}", s.handleIntegrationGet)
	mux.HandleFunc("POST /api/integrations/{id}/install", s.handleIntegrationInstall)
	mux.HandleFunc("POST /api/integrations/{id}/login", s.handleIntegrationLogin)
	mux.HandleFunc("POST /api/integrations/{id}/login/cancel", s.handleIntegrationLoginCancel)
	mux.HandleFunc("POST /api/integrations/{id}/logout", s.handleIntegrationLogout)

	// Projects (「项目」 page) API: read-only GET. The method-less patterns
	// answer every other verb with 405 instead of falling through to "/".
	mux.HandleFunc("GET /api/repo/projects", s.handleRepoProjects)
	mux.HandleFunc("GET /api/repo/projects/summary", s.handleRepoProjectsSummary)
	mux.HandleFunc("GET /api/repo/projects/map", s.handleRepoProjectsMap)
	mux.HandleFunc("GET /api/repo/projects/search", s.handleRepoProjectsSearch)
	for _, p := range []string{
		"/api/repo/projects", "/api/repo/projects/summary",
		"/api/repo/projects/map", "/api/repo/projects/search",
	} {
		mux.HandleFunc(p, handleRepoProjectsMethodNotAllowed)
	}

	// Access broker API.
	mux.HandleFunc("GET /api/access/databases", s.handleAccessDatabases)
	mux.HandleFunc("GET /api/access/targets", s.handleAccessTargets)
	mux.HandleFunc("POST /api/access/targets", s.handleAccessTargets)
	mux.HandleFunc("GET /api/access/gateways", s.handleAccessGateways)
	mux.HandleFunc("POST /api/access/gateways", s.handleAccessGateways)
	mux.HandleFunc("GET /api/access/accounts", s.handleAccessAccounts)
	mux.HandleFunc("POST /api/access/accounts", s.handleAccessAccounts)
	mux.HandleFunc("GET /api/access/grants", s.handleAccessGrants)
	mux.HandleFunc("POST /api/access/grants", s.handleAccessGrants)
	mux.HandleFunc("POST /api/access/exec", s.handleAccessExec)
	mux.HandleFunc("GET /api/access/sessions", s.handleAccessSessions)
	mux.HandleFunc("GET /api/access/sessions/{key}", s.handleAccessSession)
	mux.HandleFunc("GET /api/access/sessions/{key}/events", s.handleAccessSessionEvents)
	mux.HandleFunc("GET /api/access/sessions/{key}/recording", s.handleAccessSessionRecording)
	mux.HandleFunc("POST /api/access/sessions/{key}/cancel", s.handleAccessSessionCancel)
	mux.HandleFunc("POST /api/access/sessions/{key}/approve", s.handleAccessSessionApprove)
	mux.HandleFunc("POST /api/access/sessions/{key}/reject", s.handleAccessSessionReject)
	mux.HandleFunc("POST /api/access/sessions/{key}/trust-host-key", s.handleAccessSessionTrustHostKey)

	// Bare root serves the dashboard; other unmatched paths 404 instead of
	// silently returning HTML 200 to an API client with a wrong endpoint.
	mux.HandleFunc("/", s.handleRoot)

	// OpenAI-compatible proxy routes.
	mux.HandleFunc("GET /v1/models", s.handleModels)

	// Device Authorization Grant (RFC 8628) login endpoints.
	mux.HandleFunc("/auth/status", s.authStatus)
	mux.HandleFunc("/auth/device/code", s.handleDeviceCode)
	mux.HandleFunc("/auth/device/token", s.handleDeviceToken)
	mux.HandleFunc("/auth/device", s.handleDevicePage)
	mux.HandleFunc("/auth/device/approve", s.handleDeviceApprove)

	// Proxy endpoints: OpenAI Chat, Anthropic Messages, OpenAI Responses.
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/v1/messages", s.handleAnthropicMessages)
	mux.HandleFunc("/v1/responses", s.handleResponses)
	return mux
}

// Start starts the HTTP server.
func (s *Server) Start(ctx context.Context) error {
	addr := s.config.ListenAddr()
	s.httpServer = &http.Server{
		Addr:    addr,
		Handler: s.guard(s.routes()),
		// Bound idle/slow-header clients without capping response writes:
		// WriteTimeout must stay 0 or it would truncate long SSE streams.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	fmt.Printf("Gateway listening on %s\n", addr)
	fmt.Printf("Dashboard: %s/ui\n", s.config.LocalBaseURL())
	if names := s.config.ProviderNames(); len(names) > 0 {
		fmt.Printf("Providers: %s\n", strings.Join(names, ", "))
	} else {
		fmt.Printf("Providers: none configured (add one in %s or run `silphium gateway providers set`)\n", service.ConfigPath())
	}
	if s.config.DefaultModel != "" {
		fmt.Printf("Default model: %s\n", s.config.DefaultModel)
	}
	fmt.Printf("Compression: %v (min: %d, keep: %d)\n",
		s.config.Compress, s.config.CompressMin, s.config.CompressKeep)
	if s.config.AuthRequired() {
		if strings.EqualFold(strings.TrimSpace(s.config.Auth), "device") && strings.TrimSpace(s.config.Token) == "" {
			fmt.Printf("Auth: token required (device_code login enabled)\n")
		} else {
			fmt.Printf("Auth: token required (device_code login available)\n")
		}
	} else {
		fmt.Printf("Auth: disabled (device_code login available)\n")
	}
	if !service.IsLoopbackHost(s.config.Host) && !s.config.AuthRequired() {
		fmt.Printf("WARNING: gateway is reachable beyond this machine without auth; " +
			"anyone who can connect can use the API (set gateway.token, --gateway-token <token>, " +
			"or --gateway-auth device for device_code login)\n")
	}

	if s.currentUsageStore() != nil || s.currentRouteEventStore() != nil || s.debugStore != nil {
		go s.usageRetentionLoop(ctx)
	}
	// 事件收件箱：随 gateway 拉起 dws 监听子进程，ctx 取消时向子进程发 SIGTERM 并等待退出。
	var eventsDone chan struct{}
	if s.events != nil {
		eventsDone = make(chan struct{})
		go func() {
			defer close(eventsDone)
			s.events.Run(ctx)
		}()
	}
	// 事件研判：后台 worker 随 gateway 起停；启动时把上次中断的 running 标为失败。
	var triageDone chan struct{}
	if s.triage != nil {
		triageDone = make(chan struct{})
		go func() {
			defer close(triageDone)
			s.triage.Run(ctx)
		}()
	}

	// Serve in the background so both a listen failure and a shutdown request
	// can finish Start. Shutdown waits up to 5s for in-flight requests; any
	// connection still streaming after that is closed forcibly.
	errCh := make(chan error, 1)
	go func() {
		errCh <- s.httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			_ = s.httpServer.Close()
		}
		if err := <-errCh; err != nil && err != http.ErrServerClosed {
			return err
		}
		if eventsDone != nil {
			select {
			case <-eventsDone:
			case <-time.After(6 * time.Second):
			}
		}
		if triageDone != nil {
			select {
			case <-triageDone:
			case <-time.After(2 * time.Second):
			}
		}
		if s.integrations != nil {
			s.integrations.Stop()
		}
		return nil
	}
}

// handleHealth handles health check requests.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	requests, compressed := s.requests, s.compressed
	s.mu.RUnlock()

	uptime := time.Since(s.startTime)
	health := map[string]interface{}{
		"status":     "ok",
		"uptime":     uptime.String(),
		"requests":   requests,
		"compressed": compressed,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(health); err != nil {
		fmt.Printf("encode health response: %v\n", err)
	}
}

// handleStats serves the full metrics snapshot as JSON.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	snap := s.metrics.Snapshot()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(snap); err != nil {
		fmt.Printf("encode stats response: %v\n", err)
	}
}

// handleChatCompletions handles OpenAI Chat completion requests.
func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	s.proxy(w, r, "/v1/chat/completions", (*compress.Compressor).CompressRequest)
}

// handleAnthropicMessages handles Anthropic Messages API requests
// (used by Claude Code and other Anthropic-compatible agents).
func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	s.proxy(w, r, "/v1/messages", (*compress.Compressor).CompressAnthropicRequest)
}

// handleResponses handles OpenAI Responses API requests (used by Codex).
func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	s.proxy(w, r, "/v1/responses", (*compress.Compressor).CompressResponsesRequest)
}

// proxy compresses a request body and forwards it to the selected provider,
// then streams the response back. The path is appended to the provider base
// and compressFn is the format-specific compressor for the request body.
//
// The whole outcome — including stream duration and response bytes — is
// recorded once at return, so a failed or cut-short stream shows up in the
// metrics instead of looking like a clean request.
func (s *Server) proxy(
	w http.ResponseWriter,
	r *http.Request,
	path string,
	compressFn func(*compress.Compressor, map[string]interface{}) (map[string]interface{}, bool),
) {
	s.mu.Lock()
	s.requests++
	s.mu.Unlock()

	start := time.Now()
	rt := s.rt.Load()

	var (
		inBytes     int64
		outBytes    int64
		respBytes   int64
		compressed  bool
		status      = http.StatusOK
		errMsg      string
		upstreamErr bool
		vendorName  string
		modelName   string
		usage       protocol.Usage

		identity     = callerIdentityFrom(r)
		callerName   = identity.Caller
		featureName  = requestFeature(r)
		providerName string
		accountName  string

		routeEvent        *RouteEvent
		healthProvider    string
		healthModel       string
		upstreamAttempted bool
		upstreamStart     time.Time
		retryAfterHeader  string
	)
	defer func() {
		rec := RequestRecord{
			Endpoint:    path,
			Status:      status,
			InBytes:     inBytes,
			OutBytes:    outBytes,
			RespBytes:   respBytes,
			Compressed:  compressed,
			Latency:     time.Since(start),
			ErrMsg:      errMsg,
			UpstreamErr: upstreamErr,
			Vendor:      vendorName,
			Model:       modelName,
			Provider:    providerName,
			Account:     accountName,
			Caller:      callerName,
			Feature:     featureName,
			Usage:       usage,
		}
		s.metrics.RecordRequest(rec)
		s.persistUsage(rec)
		if upstreamAttempted {
			latency := time.Since(upstreamStart)
			if s.routeHealth != nil {
				s.routeHealth.Record(healthProvider, healthModel, status, latency, upstreamErr, parseRetryAfter(retryAfterHeader, time.Now()))
			}
			if routeEvent != nil {
				routeEvent.LatencyMs = durationMillis(latency)
			}
		}
		if routeEvent != nil {
			routeEvent.Status = status
			routeEvent.UpstreamError = upstreamErr
			s.routeLog.publish(routeEvent)
		}
	}()

	// Read request body with a cap so a runaway client cannot exhaust memory.
	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.maxBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			status = http.StatusRequestEntityTooLarge
			errMsg = "request body too large"
		} else {
			status = http.StatusBadRequest
			errMsg = "read body failed"
		}
		http.Error(w, errMsg, status)
		return
	}
	inBytes = int64(len(body))

	// Parse request
	var req map[string]interface{}
	if err := json.Unmarshal(body, &req); err != nil {
		status = http.StatusBadRequest
		errMsg = "invalid JSON"
		http.Error(w, errMsg, status)
		return
	}

	// Pick the provider for this request's model. Auto-routing is opt-in and
	// only applies to the virtual model.
	model, _ := req["model"].(string)
	target, forwardedModel, decision, routeErr := rt.resolveRequestTarget(model, identity.DefaultProvider, body, req, s.routeHealth)
	if routeErr != nil {
		status = http.StatusBadRequest
		var unavailable *routeUnavailableError
		if len(rt.providers) == 0 || errors.As(routeErr, &unavailable) {
			status = http.StatusServiceUnavailable
		}
		errMsg = routeErr.Error()
		http.Error(w, errMsg, status)
		return
	}
	if decision != nil {
		routeEvent = s.routeLog.begin(path, model, *decision)
	}
	healthProvider = target.provider
	healthModel = forwardedModel
	providerName = target.provider
	accountName = target.account
	if healthModel == "" {
		healthModel = model
	}
	if forwardedModel != model {
		req["model"] = forwardedModel
	}
	effectiveVendor := target.effectiveVendor()
	vendorName = string(effectiveVendor)
	modelName = forwardedModel
	if modelName == "" {
		modelName = model
	}

	// Compress if enabled. Bailian, DeepSeek, Volcengine, MiniMax, and Moonshot
	// rely on prefix caching, so use a quantized boundary that keeps cached
	// history byte-identical across turns instead of rewriting one old result
	// each turn.
	if rt.compress {
		compressor := rt.compressor
		if effectiveVendor == vendor.Bailian || effectiveVendor == vendor.DeepSeek || effectiveVendor == vendor.Volcengine || effectiveVendor == vendor.MiniMax || effectiveVendor == vendor.Moonshot || effectiveVendor == vendor.Gemini {
			compressor = compressor.Stable()
		}
		if compressedReq, ok := compressFn(compressor, req); ok {
			s.mu.Lock()
			s.compressed++
			s.mu.Unlock()
			req = compressedReq
			compressed = true
		}
	}

	clientProto := protocol.InboundProtocol(path)
	upstreamProto := protocol.UpstreamProtocol(target.apiType)
	bridge := protocol.NeedsBridge(clientProto, upstreamProto)
	clientStream, _ := req["stream"].(bool)
	forwardPath := path
	if bridge {
		converted, convErr := protocol.ConvertRequest(clientProto, upstreamProto, req)
		if convErr != nil {
			status = http.StatusBadRequest
			errMsg = "convert request failed: " + convErr.Error()
			http.Error(w, "invalid request", status)
			return
		}
		req = converted
		forwardPath = protocol.UpstreamPath(upstreamProto)
	}
	switch effectiveVendor {
	case vendor.Bailian:
		bailian.AdaptRequest(upstreamProto, forwardedModel, req)
	case vendor.DeepSeek:
		deepseek.AdaptRequest(upstreamProto, forwardedModel, req)
	case vendor.Volcengine:
		volcengine.AdaptRequest(upstreamProto, forwardedModel, req)
	case vendor.MiniMax:
		minimax.AdaptRequest(upstreamProto, forwardedModel, req)
	case vendor.Moonshot:
		moonshot.AdaptRequest(upstreamProto, forwardedModel, req)
	case vendor.Gemini:
		gemini.AdaptRequest(upstreamProto, forwardedModel, req)
	}

	// Forward to the selected provider; strip trailing /v1 to avoid double /v1/v1 path.
	upstreamURL := upstreamTarget(target.upstream, forwardPath)
	// Tie the upstream request to the inbound request: when the downstream
	// client disconnects, r.Context() cancels the upstream stream.
	proxyReq, err := http.NewRequestWithContext(r.Context(), "POST", upstreamURL, nil)
	if err != nil {
		status = http.StatusInternalServerError
		errMsg = "create proxy request failed"
		http.Error(w, errMsg, status)
		return
	}

	// Copy end-to-end headers only. Content-Length and Host are recomputed from
	// the new body and target; the hop-by-hop headers are connection-specific.
	// Bridged requests also drop Accept-Encoding so Go's transport decompresses
	// the upstream body before the protocol bridge parses it.
	skipHeaders := map[string]bool{"Content-Length": true, "Host": true}
	if bridge {
		skipHeaders["Accept-Encoding"] = true
		skipHeaders["Content-Encoding"] = true
	}
	copyHeaders(proxyReq.Header, r.Header, skipHeaders)
	applyProviderAuth(proxyReq.Header, target)

	// Marshal compressed request
	newBody, err := json.Marshal(req)
	if err != nil {
		status = http.StatusInternalServerError
		errMsg = "marshal request failed"
		http.Error(w, errMsg, status)
		return
	}
	outBytes = int64(len(newBody))
	proxyReq.Body = io.NopCloser(bytes.NewReader(newBody))
	proxyReq.ContentLength = outBytes

	// Send request using shared client (reuses connections)
	upstreamAttempted = true
	upstreamStart = time.Now()
	resp, err := s.client.Do(proxyReq)
	if err != nil {
		fmt.Printf("upstream request failed: %v\n", err)
		status = http.StatusBadGateway
		errMsg = "upstream request failed"
		upstreamErr = true
		http.Error(w, errMsg, status)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	retryAfterHeader = resp.Header.Get("Retry-After")

	// Decide how to forward before writing headers: an SSE response needs a
	// Flusher, and http.Error cannot fix the status after WriteHeader.
	isSSE := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
	if bridge {
		outcome := s.writeBridgedResponse(w, r, resp, clientProto, upstreamProto, clientStream, isSSE, forwardedModel)
		status = outcome.status
		respBytes = outcome.respBytes
		errMsg = outcome.errMsg
		upstreamErr = outcome.upstreamErr
		usage = outcome.usage
		return
	}

	var flusher http.Flusher
	if isSSE {
		var ok bool
		flusher, ok = w.(http.Flusher)
		if !ok {
			status = http.StatusInternalServerError
			errMsg = "streaming not supported"
			http.Error(w, errMsg, status)
			return
		}
	}

	// Copy response headers, dropping connection-level ones.
	status = resp.StatusCode
	copyHeaders(w.Header(), resp.Header, nil)
	w.WriteHeader(resp.StatusCode)

	if isSSE {
		sniffer := newSSEUsageSniffer(upstreamProto)
		defer func() {
			usage = sniffer.Usage()
		}()
		buf := make([]byte, 32*1024)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				_, _ = sniffer.Write(buf[:n])
				written, writeErr := w.Write(buf[:n])
				respBytes += int64(written)
				if writeErr != nil {
					// A downstream disconnect is normal, not a gateway failure.
					if r.Context().Err() == nil {
						fmt.Printf("write SSE chunk: %v\n", writeErr)
						errMsg = "write SSE chunk: " + writeErr.Error()
					}
					return
				}
				flusher.Flush()
			}
			if readErr != nil {
				if readErr != io.EOF && r.Context().Err() == nil {
					fmt.Printf("read SSE stream: %v\n", readErr)
					errMsg = "read SSE stream: " + readErr.Error()
					upstreamErr = true
				}
				return
			}
		}
	}

	// Stream non-SSE response while retaining a bounded copy for usage parsing.
	capture := &usageBuffer{}
	n, err := io.Copy(w, io.TeeReader(resp.Body, capture))
	respBytes = n
	usage = extractResponseUsage(upstreamProto, capture.Bytes())
	if err != nil {
		if r.Context().Err() == nil {
			fmt.Printf("copy response body: %v\n", err)
			errMsg = "copy response body: " + err.Error()
			upstreamErr = true
		}
	}
}

type bridgedOutcome struct {
	status      int
	respBytes   int64
	errMsg      string
	upstreamErr bool
	usage       protocol.Usage
}

type countingResponseWriter struct {
	http.ResponseWriter
	flusher http.Flusher
	written int64
}

func (c *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := c.ResponseWriter.Write(p)
	c.written += int64(n)
	return n, err
}

func (c *countingResponseWriter) Flush() {
	if c.flusher != nil {
		c.flusher.Flush()
	}
}

func (s *Server) writeBridgedResponse(
	w http.ResponseWriter,
	r *http.Request,
	resp *http.Response,
	clientProto, upstreamProto string,
	clientStream, isSSE bool,
	forwardedModel string,
) bridgedOutcome {
	outcome := bridgedOutcome{status: resp.StatusCode}
	writeErrorBody := func(status int, body []byte) {
		converted := protocol.ConvertError(clientProto, status, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		n, writeErr := w.Write(converted)
		outcome.status = status
		outcome.respBytes = int64(n)
		if writeErr != nil && r.Context().Err() == nil {
			fmt.Printf("write error response: %v\n", writeErr)
			outcome.errMsg = "write error response: " + writeErr.Error()
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr != nil && r.Context().Err() == nil {
			fmt.Printf("read upstream error body: %v\n", readErr)
			outcome.errMsg = "read upstream error body: " + readErr.Error()
			outcome.upstreamErr = true
		}
		writeErrorBody(resp.StatusCode, body)
		return outcome
	}

	if isSSE || clientStream {
		flusher, ok := w.(http.Flusher)
		if !ok {
			outcome.status = http.StatusInternalServerError
			outcome.errMsg = "streaming not supported"
			http.Error(w, outcome.errMsg, outcome.status)
			return outcome
		}
		cw := &countingResponseWriter{ResponseWriter: w, flusher: flusher}
		writer, err := protocol.NewStreamWriter(clientProto, cw, forwardedModel)
		if err != nil {
			outcome.status = http.StatusInternalServerError
			outcome.errMsg = err.Error()
			fmt.Printf("create stream writer: %v\n", err)
			http.Error(w, "streaming not supported", outcome.status)
			return outcome
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(resp.StatusCode)

		if isSSE {
			var emitErr error
			result, parseErr := protocol.ParseStream(upstreamProto, resp.Body, func(chunk protocol.Chunk) error {
				if err := writer.Write(chunk); err != nil {
					emitErr = err
					return err
				}
				return nil
			})
			if parseErr != nil {
				if emitErr != nil {
					if r.Context().Err() == nil {
						fmt.Printf("write SSE stream: %v\n", emitErr)
						outcome.errMsg = "write SSE stream: " + emitErr.Error()
					}
				} else if r.Context().Err() == nil {
					fmt.Printf("read SSE stream: %v\n", parseErr)
					outcome.errMsg = "read SSE stream: " + parseErr.Error()
					outcome.upstreamErr = true
					if writeErr := writer.Error("upstream stream error"); writeErr != nil {
						fmt.Printf("write SSE error event: %v\n", writeErr)
					}
				}
				outcome.respBytes = cw.written
				return outcome
			}
			if result.Usage != nil {
				outcome.usage = *result.Usage
			}
			writer.SetMeta(result.ID, result.Model)
			if err := writer.Finish(result.FinishReason, result.Usage); err != nil {
				if r.Context().Err() == nil {
					fmt.Printf("write SSE stream: %v\n", err)
					outcome.errMsg = "write SSE stream: " + err.Error()
				}
			}
			outcome.respBytes = cw.written
			return outcome
		}

		// The client asked for SSE but the upstream replied with a JSON body.
		upstreamBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			if r.Context().Err() == nil {
				fmt.Printf("read upstream response: %v\n", readErr)
				outcome.errMsg = "read upstream response: " + readErr.Error()
				outcome.upstreamErr = true
				if writeErr := writer.Error("upstream response read failed"); writeErr != nil {
					fmt.Printf("write SSE error event: %v\n", writeErr)
				}
			}
			outcome.respBytes = cw.written
			return outcome
		}
		decoded, decErr := protocol.DecodeResponse(upstreamProto, upstreamBody)
		if decErr != nil {
			if r.Context().Err() == nil {
				fmt.Printf("decode upstream response: %v\n", decErr)
				outcome.errMsg = "decode upstream response: " + decErr.Error()
				outcome.upstreamErr = true
				if writeErr := writer.Error("upstream response invalid"); writeErr != nil {
					fmt.Printf("write SSE error event: %v\n", writeErr)
				}
			}
			outcome.respBytes = cw.written
			return outcome
		}
		outcome.usage = decoded.Usage
		writer.SetMeta(decoded.ID, decoded.Model)
		chunk := protocol.Chunk{ID: decoded.ID, Model: decoded.Model, Content: decoded.Content, Reasoning: decoded.Reasoning}
		for i, tc := range decoded.ToolCalls {
			chunk.ToolCalls = append(chunk.ToolCalls, protocol.ToolCallDelta{
				Index:     i,
				ID:        tc.ID,
				Type:      "function",
				Name:      tc.Name,
				Arguments: tc.Arguments,
			})
		}
		if err := writer.Write(chunk); err != nil {
			if r.Context().Err() == nil {
				fmt.Printf("write SSE stream: %v\n", err)
				outcome.errMsg = "write SSE stream: " + err.Error()
			}
			outcome.respBytes = cw.written
			return outcome
		}
		if err := writer.Finish(decoded.Finish, &decoded.Usage); err != nil {
			if r.Context().Err() == nil {
				fmt.Printf("write SSE stream: %v\n", err)
				outcome.errMsg = "write SSE stream: " + err.Error()
			}
		}
		outcome.respBytes = cw.written
		return outcome
	}

	upstreamBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		if r.Context().Err() == nil {
			fmt.Printf("read upstream response: %v\n", readErr)
			outcome.errMsg = "read upstream response: " + readErr.Error()
			outcome.upstreamErr = true
		}
		writeErrorBody(http.StatusBadGateway, []byte("upstream response read failed"))
		if outcome.errMsg != "" {
			outcome.upstreamErr = true
		}
		return outcome
	}
	outcome.usage = extractResponseUsage(upstreamProto, upstreamBody)
	converted, convErr := protocol.ConvertResponse(clientProto, upstreamProto, upstreamBody)
	if convErr != nil {
		if r.Context().Err() == nil {
			fmt.Printf("convert response: %v\n", convErr)
			outcome.errMsg = "convert response failed: " + convErr.Error()
			outcome.upstreamErr = true
		}
		writeErrorBody(http.StatusBadGateway, []byte("upstream response conversion failed"))
		if outcome.errMsg != "" {
			outcome.upstreamErr = true
		}
		return outcome
	}
	outcome.status = resp.StatusCode
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	n, writeErr := w.Write(converted)
	outcome.respBytes = int64(n)
	if writeErr != nil && r.Context().Err() == nil {
		fmt.Printf("write response: %v\n", writeErr)
		outcome.errMsg = "write response: " + writeErr.Error()
	}
	return outcome
}

// upstreamTarget joins the upstream base with an API path. It tolerates a
// trailing slash and the usual "/v1" suffix on the configured base so the
// forwarded path is never doubled.
func upstreamTarget(upstream, path string) string {
	base := strings.TrimRight(upstream, "/")
	base = strings.TrimSuffix(base, "/v1")
	path = volcengine.NormalizePath(base, path)
	path = gemini.NormalizePath(base, path)
	return base + path
}

// hopByHopHeaders are connection-level headers that must not be forwarded by
// a proxy (RFC 7230 §6.1).
var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// copyHeaders copies src into dst, skipping hop-by-hop headers, the headers
// listed in any Connection header, and the names in extraSkip (canonicalized
// by the caller). Values are appended so multi-valued headers survive.
func copyHeaders(dst, src http.Header, extraSkip map[string]bool) {
	skip := make(map[string]bool, len(hopByHopHeaders)+len(extraSkip))
	for k := range hopByHopHeaders {
		skip[k] = true
	}
	for k := range extraSkip {
		skip[http.CanonicalHeaderKey(k)] = true
	}
	for _, conn := range src.Values("Connection") {
		for _, name := range strings.Split(conn, ",") {
			if name = strings.TrimSpace(name); name != "" {
				skip[http.CanonicalHeaderKey(name)] = true
			}
		}
	}
	for k, vs := range src {
		if skip[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}
