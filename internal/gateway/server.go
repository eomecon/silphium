package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/compress"
	"github.com/eomecon/silphium/internal/service"
)

// Server represents the gateway HTTP server.
type Server struct {
	config     *service.GatewayConfig
	httpServer *http.Server
	compressor *compress.Compressor
	client     *http.Client
	startTime  time.Time
	mu         sync.RWMutex
	requests   int64
	compressed int64
}

// NewServer creates a new gateway server.
func NewServer(cfg *service.GatewayConfig) *Server {
	// Shared HTTP client with connection pooling so requests reuse TCP connections
	transport := &http.Transport{
		MaxIdleConns:        100,
		MaxIdleConnsPerHost: 20,
		IdleConnTimeout:     90 * time.Second,
	}
	return &Server{
		config:     cfg,
		compressor: compress.NewCompressor(cfg.CompressMin, cfg.CompressKeep),
		client:     &http.Client{Timeout: 30 * time.Second, Transport: transport},
		startTime:  time.Now(),
	}
}

// Start starts the HTTP server.
func (s *Server) Start(ctx context.Context) error {
	mux := http.NewServeMux()

	// Health endpoint
	mux.HandleFunc("/health", s.handleHealth)

	// Proxy endpoints: OpenAI Chat, Anthropic Messages, OpenAI Responses.
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("/v1/messages", s.handleAnthropicMessages)
	mux.HandleFunc("/v1/responses", s.handleResponses)

	addr := fmt.Sprintf("%s:%d", s.config.Host, s.config.Port)
	s.httpServer = &http.Server{
		Addr:    addr,
		Handler: mux,
	}

	fmt.Printf("Gateway listening on %s\n", addr)
	fmt.Printf("Upstream: %s\n", s.config.Upstream)
	fmt.Printf("Compression: %v (min: %d, keep: %d)\n",
		s.config.Compress, s.config.CompressMin, s.config.CompressKeep)

	// Handle shutdown
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.httpServer.Shutdown(shutdownCtx)
	}()

	if err := s.httpServer.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

// handleHealth handles health check requests.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	uptime := time.Since(s.startTime)
	health := map[string]interface{}{
		"status":     "ok",
		"uptime":     uptime.String(),
		"requests":   s.requests,
		"compressed": s.compressed,
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(health); err != nil {
		fmt.Printf("encode health response: %v\n", err)
	}
}

// handleChatCompletions handles OpenAI Chat completion requests.
func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	s.proxy(w, r, "/v1/chat/completions", s.compressor.CompressRequest)
}

// handleAnthropicMessages handles Anthropic Messages API requests
// (used by Claude Code and other Anthropic-compatible agents).
func (s *Server) handleAnthropicMessages(w http.ResponseWriter, r *http.Request) {
	s.proxy(w, r, "/v1/messages", s.compressor.CompressAnthropicRequest)
}

// handleResponses handles OpenAI Responses API requests (used by Codex).
func (s *Server) handleResponses(w http.ResponseWriter, r *http.Request) {
	s.proxy(w, r, "/v1/responses", s.compressor.CompressResponsesRequest)
}

// proxy compresses a request body and forwards it to the upstream, then
// streams the response back. The path is appended to the upstream base and
// compress is the format-specific compressor for the request body.
func (s *Server) proxy(
	w http.ResponseWriter,
	r *http.Request,
	path string,
	compress func(map[string]interface{}) (map[string]interface{}, bool),
) {
	s.mu.Lock()
	s.requests++
	s.mu.Unlock()

	// Read request body
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// Parse request
	var req map[string]interface{}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	// Compress if enabled
	if s.config.Compress {
		if compressed, ok := compress(req); ok {
			s.mu.Lock()
			s.compressed++
			s.mu.Unlock()
			req = compressed
		}
	}

	// Forward to upstream; strip trailing /v1 to avoid double /v1/v1 path
	upstreamBase := strings.TrimSuffix(s.config.Upstream, "/v1")
	upstreamURL := upstreamBase + path
	proxyReq, err := http.NewRequest("POST", upstreamURL, nil)
	if err != nil {
		http.Error(w, "create proxy request failed", http.StatusInternalServerError)
		return
	}

	// Copy headers
	for k, v := range r.Header {
		if k != "Content-Length" && k != "Host" {
			proxyReq.Header[k] = v
		}
	}

	// Marshal compressed request
	newBody, err := json.Marshal(req)
	if err != nil {
		http.Error(w, "marshal request failed", http.StatusInternalServerError)
		return
	}
	proxyReq.Body = io.NopCloser(bytes.NewReader(newBody))
	proxyReq.ContentLength = int64(len(newBody))

	// Send request using shared client (reuses connections)
	resp, err := s.client.Do(proxyReq)
	if err != nil {
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// Copy response headers
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	// Detect SSE streaming response
	contentType := resp.Header.Get("Content-Type")
	if strings.HasPrefix(contentType, "text/event-stream") {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}

		buf := make([]byte, 4096)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if _, writeErr := w.Write(buf[:n]); writeErr != nil {
					fmt.Printf("write SSE chunk: %v\n", writeErr)
					return
				}
				flusher.Flush()
			}
			if readErr != nil {
				if readErr != io.EOF {
					fmt.Printf("read SSE stream: %v\n", readErr)
				}
				return
			}
		}
	}

	// Stream non-SSE response
	if _, err := io.Copy(w, resp.Body); err != nil {
		fmt.Printf("copy response body: %v\n", err)
	}
}
