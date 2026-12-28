package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/surrealdb/surrealdb.go/v2/surrealcbor"
)

func TestRemoteDBProxyForwardsWithHostAuthAndPinnedScope(t *testing.T) {
	var (
		gotAuth    string
		gotNS      string
		gotDB      string
		gotCT      string
		gotAccept  string
		gotBody    []byte
		gotGateway string
	)
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rpc" {
			t.Errorf("path = %q, want /rpc", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		gotNS = r.Header.Get("Surreal-NS")
		gotDB = r.Header.Get("Surreal-DB")
		gotCT = r.Header.Get("Content-Type")
		gotAccept = r.Header.Get("Accept")
		gotGateway = r.Header.Get("X-Silphium-Token")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/cbor")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte{0x01, 0x02})
	}))
	defer db.Close()

	srv := NewServer(newTestConfig(""))
	srv.SetDBProxy(DBProxyConfig{
		Endpoint:  db.URL,
		Username:  "root",
		Password:  "root",
		Namespace: "silphium",
		Database:  "main",
	})
	// Pretend the cached host session is already signed in.
	srv.dbProxy.token = "host-db-token"

	req := httptest.NewRequest(http.MethodPost, "/api/remote/db/rpc", bytes.NewReader([]byte("rpc-body")))
	req.Header.Set("Content-Type", "application/cbor")
	req.Header.Set("Accept", "application/cbor; v=2")
	req.Header.Set("Authorization", "Bearer client-should-not-pass")
	req.Header.Set("Surreal-NS", "client-ns")
	req.Header.Set("Surreal-DB", "client-db")
	req.Header.Set("X-Silphium-Token", "already-consumed")
	rec := httptest.NewRecorder()
	srv.handleRemoteDBRPC(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, http.StatusAccepted, rec.Body.String())
	}
	if got := rec.Body.Bytes(); !bytes.Equal(got, []byte{0x01, 0x02}) {
		t.Errorf("body = %v, want [1 2]", got)
	}
	if rec.Header().Get("Content-Type") != "application/cbor" {
		t.Errorf("Content-Type = %q, want application/cbor", rec.Header().Get("Content-Type"))
	}
	if gotAuth != "Bearer host-db-token" {
		t.Errorf("Authorization = %q, want host token", gotAuth)
	}
	if gotNS != "silphium" || gotDB != "main" {
		t.Errorf("scope = %s/%s, want silphium/main", gotNS, gotDB)
	}
	if gotCT != "application/cbor" || gotAccept != "application/cbor; v=2" {
		t.Errorf("cbor headers = %q / %q", gotCT, gotAccept)
	}
	if gotGateway != "" {
		t.Errorf("gateway token leaked to db: %q", gotGateway)
	}
	if string(gotBody) != "rpc-body" {
		t.Errorf("body = %q, want rpc-body", gotBody)
	}
}

func TestRemoteDBProxyRefreshesExpiredHostToken(t *testing.T) {
	codec := surrealcbor.New()
	var (
		mu      sync.Mutex
		signins int
	)
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case "/rpc":
			body, _ := io.ReadAll(r.Body)
			var req struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			}
			// Only signin requests carry valid CBOR here; other calls in this
			// test use an opaque body and are decided by their auth header.
			_ = codec.Unmarshal(body, &req)
			w.Header().Set("Content-Type", "application/cbor")
			if req.Method == "signin" {
				mu.Lock()
				signins++
				mu.Unlock()
				raw, _ := codec.Marshal(map[string]any{"id": req.ID, "result": "fresh-db-token"})
				_, _ = w.Write(raw)
				return
			}
			if r.Header.Get("Authorization") != "Bearer fresh-db-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			raw, _ := codec.Marshal(map[string]any{"result": "ok"})
			_, _ = w.Write(raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer db.Close()

	srv := NewServer(newTestConfig(""))
	srv.SetDBProxy(DBProxyConfig{Endpoint: db.URL, Username: "root", Password: "root", Namespace: "silphium", Database: "main"})
	srv.dbProxy.token = "expired-db-token"

	req := httptest.NewRequest(http.MethodPost, "/api/remote/db/rpc", bytes.NewReader([]byte("rpc-body")))
	rec := httptest.NewRecorder()
	srv.handleRemoteDBRPC(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	gotSignins := signins
	mu.Unlock()
	if gotSignins != 1 {
		t.Errorf("signins = %d, want 1", gotSignins)
	}
	if srv.dbProxy.token != "fresh-db-token" {
		t.Errorf("cached token = %q, want fresh-db-token", srv.dbProxy.token)
	}
}

func TestRemoteDBProxyHealthForwards(t *testing.T) {
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path = %q, want /health", r.URL.Path)
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("healthy"))
	}))
	defer db.Close()

	srv := NewServer(newTestConfig(""))
	srv.SetDBProxy(DBProxyConfig{Endpoint: db.URL})
	req := httptest.NewRequest(http.MethodGet, "/api/remote/db/health", nil)
	rec := httptest.NewRecorder()
	srv.handleRemoteDBHealth(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != "healthy" {
		t.Fatalf("health = %d %q, want 200 healthy", rec.Code, rec.Body.String())
	}
}

func TestRemoteDBProxyRoutesRequireGatewayToken(t *testing.T) {
	cfg := newTestConfig("")
	cfg.Token = "gw-secret"
	cfg.TokenFile = filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	srv.SetDBProxy(DBProxyConfig{Endpoint: "http://127.0.0.1:1"})
	h := srv.guard(srv.routes())

	for _, tc := range []struct {
		name   string
		method string
		path   string
		token  string
		want   int
	}{
		{name: "health without token", method: http.MethodGet, path: "/api/remote/db/health", want: http.StatusUnauthorized},
		{name: "rpc without token", method: http.MethodPost, path: "/api/remote/db/rpc", want: http.StatusUnauthorized},
		{name: "rpc with token reaches handler", method: http.MethodPost, path: "/api/remote/db/rpc", token: "gw-secret", want: http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte("body")))
			if tc.token != "" {
				req.Header.Set("X-Silphium-Token", tc.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d, body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
