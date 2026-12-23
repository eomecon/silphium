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
	startTime  time.Time
	mu         sync.RWMutex
	requests   int64
	compressed int64
}

// NewServer creates a new gateway server.
func NewServer(cfg *service.GatewayConfig) *Server {
	return &Server{
		config:     cfg,
		compressor: compress.NewCompressor(cfg.CompressMin, cfg.CompressKeep),
		startTime:  time.Now(),
	}
}

// Start starts the HTTP server.
func (s *Server) Start(ctx context.Context) error {
	mux := http.NewServeMux()

	// Health endpoint
	mux.HandleFunc("/health", s.handleHealth)

	// Proxy endpoint
	mux.HandleFunc("/v1/chat/completions", s.handleChatCompletions)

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
	json.NewEncoder(w).Encode(health)
}

// handleChatCompletions handles chat completion requests.
func (s *Server) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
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
		if compressed, ok := s.compressor.CompressRequest(req); ok {
			s.mu.Lock()
			s.compressed++
			s.mu.Unlock()
			req = compressed
		}
	}

	// Forward to upstream
	// Strip trailing /v1 from upstream to avoid double /v1/v1 path
	upstreamBase := strings.TrimSuffix(s.config.Upstream, "/v1")
	upstreamURL := upstreamBase + "/v1/chat/completions"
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

	// Send request
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(proxyReq)
	if err != nil {
		http.Error(w, "upstream request failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	// Copy response headers
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)

	// Stream response
	io.Copy(w, resp.Body)
}
