package store

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/connection"
	httpconn "github.com/surrealdb/surrealdb.go/v2/pkg/connection/http"
)

const (
	// RemoteDBProxyPath is the Gateway route prefix that forwards SurrealDB RPC
	// requests to the Gateway host's local database.
	RemoteDBProxyPath = "/api/remote/db"

	gatewayTokenHeader = "X-Silphium-Token"

	remoteDBTimeout = 2 * time.Minute
)

// RemoteDBProxyURL returns the Gateway database proxy base URL for a gateway
// address such as https://example.com or http://192.168.1.10:20188.
func RemoteDBProxyURL(gatewayURL string) string {
	return strings.TrimRight(strings.TrimSpace(gatewayURL), "/") + RemoteDBProxyPath
}

// gatewayTokenTransport authenticates every database RPC with the gateway
// token. The Gateway strips it after validating and signs in to SurrealDB with
// its own credentials.
type gatewayTokenTransport struct {
	token string
	base  http.RoundTripper
}

func (t *gatewayTokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if t.token != "" {
		clone.Header.Set(gatewayTokenHeader, t.token)
	}
	rt := t.base
	if rt == nil {
		rt = http.DefaultTransport
	}
	return rt.RoundTrip(clone)
}

// openViaGateway connects to the Gateway's authenticated database proxy using
// the HTTP RPC engine. The client never sees the host's database password:
// authentication and namespace/database selection happen on the Gateway host.
func openViaGateway(ctx context.Context, cfg Config) (*surrealdb.DB, error) {
	base := RemoteDBProxyURL(cfg.GatewayURL)
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("远程数据库代理地址无效: %q", base)
	}
	conf := connection.NewConfig(u)
	// connection.NewConfig drops the URL path into scheme://host; the gateway
	// proxy lives under /api/remote/db, so keep the full base URL.
	conf.BaseURL = base
	con := httpconn.New(conf)
	con.SetHTTPClient(&http.Client{
		Timeout: remoteDBTimeout,
		Transport: &gatewayTokenTransport{
			token: strings.TrimSpace(cfg.GatewayToken),
			base:  http.DefaultTransport,
		},
	})
	db, err := surrealdb.FromConnection(ctx, con)
	if err != nil {
		return nil, fmt.Errorf("连接远程数据库代理 %s 失败: %w", base, err)
	}
	return db, nil
}
