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

	"github.com/eomecon/silphium/internal/compress"
	"github.com/eomecon/silphium/internal/service"
)

// maxRequestBodyBytes caps the request body the gateway will read into memory.
// Model requests with long histories can be several MiB; 64 MiB is generous
// for a single turn while keeping a runaway or hostile client bounded.
const maxRequestBodyBytes = 64 << 20

// Server represents the gateway HTTP server.
type Server struct {
	config     *service.GatewayConfig
	httpServer *http.Server
	rt         atomic.Pointer[runtimeConfig]
	client     *http.Client
	startTime  time.Time
	mu         sync.RWMutex
	requests   int64
	compressed int64
	metrics    *Metrics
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
}

// runtimeConfig holds the settings that can change while the gateway runs.
// It is swapped atomically by Reload, so an in-flight request keeps using the
// snapshot it started with.
type runtimeConfig struct {
	upstream     string
	compress     bool
	compressor   *compress.Compressor
	token        string
	authRequired bool
}

func newRuntimeConfig(cfg *service.GatewayConfig) *runtimeConfig {
	return &runtimeConfig{
		upstream:     cfg.Upstream,
		compress:     cfg.Compress,
		compressor:   compress.NewCompressor(cfg.CompressMin, cfg.CompressKeep),
		token:        cfg.Token,
		authRequired: cfg.AuthRequired(),
	}
}

// gatewayTokenHeader is the preferred way for clients to present the gateway
// token: unlike Authorization/x-api-key it never collides with an upstream
// provider key.
const gatewayTokenHeader = "X-Silphium-Token"

// guard enforces the gateway's access policy:
//   - /health and the /auth/* login endpoints never require a token.
//   - local (loopback) requests never require a token: this is a single-user
//     machine, so processes on the gateway host are already trusted.
//   - when auth is enabled (gateway.token set, or gateway.auth = "device"),
//     remote requests to every other route — including /stats and /ui —
//     require either the static token or a token issued by device_code login.
//   - when auth is disabled (trusted LAN), remote requests are allowed.
//
// Whenever a request carries a matching gateway credential, that header is
// removed before proxying so the secret is never forwarded upstream.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAuthEndpoint(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		rt := s.rt.Load()
		authenticated := s.consumeGatewayCredential(r, rt.token)
		if !rt.authRequired || r.URL.Path == "/health" || isLoopbackRequest(r) || authenticated {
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

// consumeGatewayCredential checks X-Silphium-Token, Authorization: Bearer and
// x-api-key against the static gateway token and device-issued tokens. Every
// header that carries a valid gateway credential is deleted (so it is not
// forwarded upstream) and true is returned. A present-but-invalid
// X-Silphium-Token fails outright, since it is a dedicated gateway header.
func (s *Server) consumeGatewayCredential(r *http.Request, staticToken string) bool {
	matched := false
	if v := strings.TrimSpace(r.Header.Get(gatewayTokenHeader)); v != "" {
		if !s.credentialValid(v, staticToken) {
			return false
		}
		r.Header.Del(gatewayTokenHeader)
		matched = true
	}
	if v := strings.TrimSpace(r.Header.Get("Authorization")); v != "" {
		if scheme, credential, ok := strings.Cut(v, " "); ok && strings.EqualFold(scheme, "Bearer") {
			if s.credentialValid(strings.TrimSpace(credential), staticToken) {
				r.Header.Del("Authorization")
				matched = true
			}
		}
	}
	if v := strings.TrimSpace(r.Header.Get("x-api-key")); v != "" {
		if s.credentialValid(v, staticToken) {
			r.Header.Del("x-api-key")
			matched = true
		}
	}
	return matched
}

func (s *Server) credentialValid(candidate, staticToken string) bool {
	if candidate == "" {
		return false
	}
	if staticToken != "" && secretEqual(candidate, staticToken) {
		return true
	}
	if strings.HasPrefix(candidate, issuedTokenPrefix) && s.tokens != nil {
		return s.tokens.Valid(candidate)
	}
	return false
}

func secretEqual(got, want string) bool {
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// Reload applies the hot-reloadable settings (upstream URL and compression)
// to a running server. Listener settings (host, port) cannot change in place:
// when they differ, the reloadable settings are still applied and the error
// says a restart is required.
func (s *Server) Reload(cfg *service.GatewayConfig) error {
	if cfg == nil {
		return errors.New("gateway: nil config")
	}
	if strings.TrimSpace(cfg.Upstream) == "" {
		return errors.New("gateway: upstream is empty")
	}
	s.rt.Store(newRuntimeConfig(cfg))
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
		maxBodyBytes:  maxRequestBodyBytes,
		tokens:        newTokenStore(tokenFile),
		devices:       map[string]*deviceSession{},
		approvalFails: map[string]*deviceFailWindow{},
	}
	s.rt.Store(newRuntimeConfig(cfg))
	return s
}

// routes registers all plain HTTP endpoints without access control.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()

	// Health endpoint
	mux.HandleFunc("/health", s.handleHealth)

	// Observability endpoints
	mux.HandleFunc("/stats", s.handleStats)
	mux.HandleFunc("/ui", s.handleUI)
	// Bare root serves the dashboard; other unmatched paths 404 instead of
	// silently returning HTML 200 to an API client with a wrong endpoint.
	mux.HandleFunc("/", s.handleRoot)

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
	fmt.Printf("Upstream: %s\n", s.config.Upstream)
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

// handleRoot serves the dashboard for "/" and 404s anything else that fell
// through the exact API routes.
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	s.handleUI(w, r)
}

// handleUI serves the self-contained observability dashboard. It polls /stats.
func (s *Server) handleUI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := io.WriteString(w, dashboardHTML); err != nil {
		fmt.Printf("write ui: %v\n", err)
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

// proxy compresses a request body and forwards it to the upstream, then
// streams the response back. The path is appended to the upstream base and
// compressFn is the format-specific compressor for the request body.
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
	)
	defer func() {
		s.metrics.RecordRequest(RequestRecord{
			Endpoint:    path,
			Status:      status,
			InBytes:     inBytes,
			OutBytes:    outBytes,
			RespBytes:   respBytes,
			Compressed:  compressed,
			Latency:     time.Since(start),
			ErrMsg:      errMsg,
			UpstreamErr: upstreamErr,
		})
	}()

	// Read request body with a cap so a runaway client cannot exhaust memory.
	defer r.Body.Close()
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

	// Compress if enabled
	if rt.compress {
		if compressedReq, ok := compressFn(rt.compressor, req); ok {
			s.mu.Lock()
			s.compressed++
			s.mu.Unlock()
			req = compressedReq
			compressed = true
		}
	}

	// Forward to upstream; strip trailing /v1 to avoid double /v1/v1 path.
	upstreamURL := upstreamTarget(rt.upstream, path)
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
	copyHeaders(proxyReq.Header, r.Header, map[string]bool{"Content-Length": true, "Host": true})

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
	resp, err := s.client.Do(proxyReq)
	if err != nil {
		fmt.Printf("upstream request failed: %v\n", err)
		status = http.StatusBadGateway
		errMsg = "upstream request failed"
		upstreamErr = true
		http.Error(w, errMsg, status)
		return
	}
	defer resp.Body.Close()

	// Decide how to forward before writing headers: an SSE response needs a
	// Flusher, and http.Error cannot fix the status after WriteHeader.
	isSSE := strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream")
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
		buf := make([]byte, 32*1024)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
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

	// Stream non-SSE response
	n, err := io.Copy(w, resp.Body)
	respBytes = n
	if err != nil {
		if r.Context().Err() == nil {
			fmt.Printf("copy response body: %v\n", err)
			errMsg = "copy response body: " + err.Error()
			upstreamErr = true
		}
	}
}

// upstreamTarget joins the upstream base with an API path. It tolerates a
// trailing slash and the usual "/v1" suffix on the configured base so the
// forwarded path is never doubled.
func upstreamTarget(upstream, path string) string {
	base := strings.TrimRight(upstream, "/")
	base = strings.TrimSuffix(base, "/v1")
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
