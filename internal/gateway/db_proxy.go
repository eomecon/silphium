package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// maxDBProxyBodyBytes caps one database RPC request body forwarded by the
// gateway. Large tool outputs can make multi-megabyte turn rows, so this is
// far larger than the model proxy limit while still bounding memory.
const maxDBProxyBodyBytes = 64 << 20

// DBProxyConfig describes the host-local SurrealDB that a remote client's
// database RPCs are forwarded to.
//
// Credentials stay on the Gateway host: a client authenticates with its gateway
// token only, and the Gateway signs in to the local database on its behalf.
type DBProxyConfig struct {
	Endpoint  string
	Username  string
	Password  string
	Namespace string
	Database  string
}

type dbProxy struct {
	cfg    DBProxyConfig
	client *http.Client

	mu    sync.Mutex
	token string
}

// SetDBProxy enables the /api/remote/db/* database proxy endpoints. Call it
// before Start. The endpoints stay behind the normal gateway auth guard, so a
// client must present a valid gateway token.
func (s *Server) SetDBProxy(cfg DBProxyConfig) {
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	switch {
	case endpoint == "":
	case strings.HasPrefix(endpoint, "ws://"):
		endpoint = "http://" + strings.TrimPrefix(endpoint, "ws://")
	case strings.HasPrefix(endpoint, "wss://"):
		endpoint = "https://" + strings.TrimPrefix(endpoint, "wss://")
	case !strings.Contains(endpoint, "://"):
		endpoint = "http://" + endpoint
	}
	cfg.Endpoint = endpoint
	s.dbProxy = &dbProxy{
		cfg:    cfg,
		client: &http.Client{Timeout: 2 * time.Minute},
	}
}

// signIn obtains a database session token for the Gateway host's configured
// user. It is called lazily and again when a forwarded request returns 401.
func (p *dbProxy) signIn(ctx context.Context) (string, error) {
	if p.cfg.Username == "" {
		return "", nil
	}
	db, err := surrealdb.FromEndpointURLString(ctx, p.cfg.Endpoint)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close(context.Background()) }()
	return db.SignIn(ctx, &surrealdb.Auth{Username: p.cfg.Username, Password: p.cfg.Password})
}

func (p *dbProxy) currentToken(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token != "" {
		return p.token, nil
	}
	token, err := p.signIn(ctx)
	if err != nil {
		return "", err
	}
	p.token = token
	return token, nil
}

func (p *dbProxy) invalidateToken(token string) {
	p.mu.Lock()
	if p.token == token {
		p.token = ""
	}
	p.mu.Unlock()
}

// forwardRPC sends one RPC request to the local database. The client's
// namespace/database and credential headers are deliberately ignored: the
// proxy pins the session to the Gateway host's own database.
func (p *dbProxy) forwardRPC(ctx context.Context, header http.Header, body []byte) (*http.Response, error) {
	token, err := p.currentToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.Endpoint+"/rpc", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		if ct := header.Get("Content-Type"); ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		if accept := header.Get("Accept"); accept != "" {
			req.Header.Set("Accept", accept)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if p.cfg.Namespace != "" {
			req.Header.Set("Surreal-NS", p.cfg.Namespace)
		}
		if p.cfg.Database != "" {
			req.Header.Set("Surreal-DB", p.cfg.Database)
		}
		resp, err := p.client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized || attempt == 1 {
			return resp, nil
		}
		// The cached token expired; sign in again once and retry the same body.
		_ = resp.Body.Close()
		p.invalidateToken(token)
		if token, err = p.currentToken(ctx); err != nil {
			return nil, fmt.Errorf("重新登录数据库失败: %w", err)
		}
	}
	return nil, fmt.Errorf("数据库鉴权失败")
}

func (s *Server) handleRemoteDBHealth(w http.ResponseWriter, r *http.Request) {
	p := s.dbProxy
	if p == nil || p.cfg.Endpoint == "" {
		http.Error(w, "数据库代理未启用", http.StatusServiceUnavailable)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, p.cfg.Endpoint+"/health", nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resp, err := p.client.Do(req)
	if err != nil {
		http.Error(w, fmt.Sprintf("数据库不可达: %v", err), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) handleRemoteDBRPC(w http.ResponseWriter, r *http.Request) {
	p := s.dbProxy
	if p == nil || p.cfg.Endpoint == "" {
		http.Error(w, "数据库代理未启用", http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxDBProxyBodyBytes+1))
	if err != nil {
		http.Error(w, "读取数据库请求失败", http.StatusBadRequest)
		return
	}
	if len(body) > maxDBProxyBodyBytes {
		http.Error(w, "数据库请求过大", http.StatusRequestEntityTooLarge)
		return
	}
	resp, err := p.forwardRPC(r.Context(), r.Header, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
