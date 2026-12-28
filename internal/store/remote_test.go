package store

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/surrealdb/surrealdb.go/v2/surrealcbor"
)

func TestRemoteDBProxyURL(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"http://192.168.1.10:20188", "http://192.168.1.10:20188/api/remote/db"},
		{"https://example.com/", "https://example.com/api/remote/db"},
	} {
		if got := RemoteDBProxyURL(tc.in); got != tc.want {
			t.Errorf("RemoteDBProxyURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOpenViaGatewayUsesTokenAndProxyRPC(t *testing.T) {
	codec := surrealcbor.New()
	var (
		mu            sync.Mutex
		healthToken   string
		rpcToken      string
		rpcAuth       string
		rpcNS         string
		rpcDB         string
		rpcMethods    []string
		gatewayHeader = "X-Silphium-Token"
	)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case RemoteDBProxyPath + "/health":
			mu.Lock()
			healthToken = r.Header.Get(gatewayHeader)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case RemoteDBProxyPath + "/rpc":
			mu.Lock()
			rpcToken = r.Header.Get(gatewayHeader)
			rpcAuth = r.Header.Get("Authorization")
			rpcNS = r.Header.Get("Surreal-NS")
			rpcDB = r.Header.Get("Surreal-DB")
			mu.Unlock()
			body, _ := io.ReadAll(r.Body)
			var req struct {
				ID     any    `json:"id"`
				Method string `json:"method"`
			}
			if err := codec.Unmarshal(body, &req); err != nil {
				t.Errorf("unmarshal rpc request: %v", err)
				http.Error(w, "bad cbor", http.StatusBadRequest)
				return
			}
			mu.Lock()
			rpcMethods = append(rpcMethods, req.Method)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/cbor")
			raw, _ := codec.Marshal(map[string]any{"id": req.ID, "result": "4.0.0"})
			_, _ = w.Write(raw)
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()

	s, err := Open(context.Background(), Config{
		GatewayURL:   fake.URL,
		GatewayToken: "gw-token",
		Namespace:    "silphium",
		Database:     "main",
	})
	if err != nil {
		t.Fatalf("Open via gateway: %v", err)
	}
	defer func() { _ = s.Close(context.Background()) }()

	version, err := s.Version(context.Background())
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if version != "4.0.0" {
		t.Errorf("version = %q, want 4.0.0", version)
	}
	if s.Config().Endpoint != fake.URL+RemoteDBProxyPath {
		t.Errorf("Config().Endpoint = %q, want proxy URL", s.Config().Endpoint)
	}

	mu.Lock()
	defer mu.Unlock()
	if healthToken != "gw-token" {
		t.Errorf("health token = %q, want gw-token", healthToken)
	}
	if rpcToken != "gw-token" {
		t.Errorf("rpc token = %q, want gw-token", rpcToken)
	}
	if rpcAuth != "" {
		t.Errorf("rpc Authorization = %q, want empty (proxy signs in on host)", rpcAuth)
	}
	if rpcNS != "silphium" || rpcDB != "main" {
		t.Errorf("rpc scope = %s/%s, want silphium/main", rpcNS, rpcDB)
	}
	if len(rpcMethods) == 0 || rpcMethods[0] != "version" {
		t.Errorf("rpc methods = %v, want version first", rpcMethods)
	}
}

func TestOpenViaGatewayRejectsBadURL(t *testing.T) {
	if _, err := Open(context.Background(), Config{GatewayURL: "ftp://example.com"}); err == nil {
		t.Fatal("Open with non-http gateway URL succeeded, want error")
	}
}
