package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
)

func dbInputKindAndStatus(t *testing.T, err error) (string, int) {
	t.Helper()
	var de *dbInputError
	if !errors.As(err, &de) {
		t.Fatalf("err = %v (%T), want *dbInputError", err, err)
	}
	return de.Kind, de.Status
}

func TestParseDatabaseCI(t *testing.T) {
	ci := func(attrs map[string]any) cmdb.CI {
		return cmdb.CI{Key: "db:orders-prod", Type: cmdb.TypeDatabase, Status: cmdb.StatusActive, Attrs: attrs}
	}
	cases := []struct {
		name       string
		ci         cmdb.CI
		wantKind   string // "" means valid
		check      func(t *testing.T, spec derivedSpec)
		wantStatus int
	}{
		{
			name: "postgres full attrs with numeric port",
			ci: ci(map[string]any{
				"engine": "postgres", "address": "10.0.0.5", "port": float64(5432),
				"database": "orders", "username": "app", "tls": "skip-verify",
				"tls_name": "orders.example.com", "gateway_key": "bastion",
				"password_secret": "cmdb://db:orders-prod/orders_pw",
			}),
			check: func(t *testing.T, spec derivedSpec) {
				if spec.Engine != "postgres" || spec.Address != "10.0.0.5" || spec.Port != 5432 ||
					spec.Database != "orders" || spec.Username != "app" || spec.TLSMode != "skip-verify" ||
					spec.TLSName != "orders.example.com" || spec.GatewayKey != "bastion" ||
					spec.SecretName != "orders_pw" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{
			name: "string port and aliases",
			ci:   ci(map[string]any{"engine": "mariadb", "address": "10.0.0.6", "port": "3307", "database": "app"}),
			check: func(t *testing.T, spec derivedSpec) {
				if spec.Engine != "mysql" || spec.Port != 3307 || spec.TLSMode != "disable" || spec.SecretName != "" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{name: "alias pg", ci: ci(map[string]any{"engine": "pg", "address": "h"}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "postgres" || spec.Port != 5432 {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "alias postgresql", ci: ci(map[string]any{"engine": "postgresql", "address": "h"}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "postgres" || spec.Port != 5432 {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "alias sqlserver", ci: ci(map[string]any{"engine": "sqlserver", "address": "h"}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "mssql" || spec.Port != 1433 {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "clickhouse default port", ci: ci(map[string]any{"engine": "clickhouse", "address": "h", "port": float64(0)}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "clickhouse" || spec.Port != 9000 {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "redis default port and db number", ci: ci(map[string]any{"engine": "redis", "address": "h", "database": float64(3)}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "redis" || spec.Port != 6379 || spec.Database != "3" {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "surrealdb default port", ci: ci(map[string]any{"engine": "surrealdb", "address": "h", "database": "test/app"}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "surrealdb" || spec.Port != 8000 || spec.Database != "test/app" {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "trino default port", ci: ci(map[string]any{"engine": "trino", "address": "h", "database": "hive/default"}), check: func(t *testing.T, spec derivedSpec) {
			if spec.Engine != "trino" || spec.Port != 8080 {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{
			name: "sqlite alias needs no address",
			ci:   ci(map[string]any{"engine": "sqlite3", "database": "/var/lib/orders.db"}),
			check: func(t *testing.T, spec derivedSpec) {
				if spec.Engine != "sqlite" || spec.Port != 0 || spec.Address != "" || spec.Database != "/var/lib/orders.db" {
					t.Fatalf("spec = %+v", spec)
				}
			},
		},
		{name: "missing engine", ci: ci(map[string]any{"address": "h"}), wantKind: "invalid_attr"},
		{name: "unsupported engine", ci: ci(map[string]any{"engine": "oracle", "address": "h"}), wantKind: "unsupported_engine"},
		{name: "missing address", ci: ci(map[string]any{"engine": "postgres", "database": "app"}), wantKind: "invalid_attr"},
		{name: "bad address", ci: ci(map[string]any{"engine": "postgres", "address": "a b"}), wantKind: "invalid_attr"},
		{name: "sqlite missing database", ci: ci(map[string]any{"engine": "sqlite"}), wantKind: "invalid_attr"},
		{name: "port not a number", ci: ci(map[string]any{"engine": "postgres", "address": "h", "port": "abc"}), wantKind: "invalid_attr"},
		{name: "port out of range", ci: ci(map[string]any{"engine": "postgres", "address": "h", "port": float64(70000)}), wantKind: "invalid_attr"},
		{name: "port negative", ci: ci(map[string]any{"engine": "postgres", "address": "h", "port": "-1"}), wantKind: "invalid_attr"},
		{name: "tls invalid", ci: ci(map[string]any{"engine": "postgres", "address": "h", "tls": "off"}), wantKind: "invalid_attr"},
		{name: "tls bool rejected", ci: ci(map[string]any{"engine": "postgres", "address": "h", "tls": true}), wantKind: "invalid_attr"},
		{name: "tls_name invalid", ci: ci(map[string]any{"engine": "postgres", "address": "h", "tls_name": "a b"}), wantKind: "invalid_attr"},
		{name: "password_secret external credential CI syntax", ci: ci(map[string]any{"engine": "postgres", "address": "h", "password_secret": "cmdb://credential:shared/password"}), check: func(t *testing.T, spec derivedSpec) {
			if spec.SecretCIKey != "credential:shared" || spec.SecretName != "password" {
				t.Fatalf("spec = %+v", spec)
			}
		}},
		{name: "password_secret bad ci key", ci: ci(map[string]any{"engine": "postgres", "address": "h", "password_secret": "cmdb://Bad Key/password"}), wantKind: "invalid_attr"},
		{name: "password_secret not cmdb", ci: ci(map[string]any{"engine": "postgres", "address": "h", "password_secret": "env://PW"}), wantKind: "invalid_attr"},
		{name: "password_secret bad name", ci: ci(map[string]any{"engine": "postgres", "address": "h", "password_secret": "cmdb://db:orders-prod/Bad-Name"}), wantKind: "invalid_attr"},
		{name: "attr non scalar", ci: ci(map[string]any{"engine": "postgres", "address": "h", "username": []any{"a"}}), wantKind: "invalid_attr"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec, err := parseDatabaseCI(tc.ci)
			if tc.wantKind != "" {
				if err == nil {
					t.Fatalf("parseDatabaseCI succeeded with %+v, want kind %s", spec, tc.wantKind)
				}
				kind, status := dbInputKindAndStatus(t, err)
				if kind != tc.wantKind || status != http.StatusBadRequest {
					t.Fatalf("kind=%s status=%d, want %s/400 (err=%v)", kind, status, tc.wantKind, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseDatabaseCI: %v", err)
			}
			tc.check(t, spec)
		})
	}
}

func dbTestCI(key string) cmdb.CI {
	return cmdb.CI{
		Key: key, Type: cmdb.TypeDatabase, Status: cmdb.StatusActive,
		Name: "订单库", Project: "shop", Env: "prod", Labels: map[string]string{"team": "core"},
		Attrs: map[string]any{
			"engine": "postgres", "address": "10.0.0.5", "port": float64(5432),
			"database": "orders", "username": "app",
		},
	}
}

func TestEnsureDerivedDBTarget(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh derive writes target account grants and link", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{}}
		cmdbStub := &stubCMDBService{ci: dbTestCI("db:orders-prod"), secrets: []cmdb.SecretMeta{{Name: "password", Kind: "password"}}}
		srv := NewServer(newTestConfig("http://127.0.0.1:1"))
		srv.SetAccess(accessStub)
		srv.SetCMDB(cmdbStub)

		spec, err := srv.ensureDerivedDBTarget(ctx, "db:orders-prod")
		if err != nil {
			t.Fatalf("ensureDerivedDBTarget: %v", err)
		}
		if spec.SecretRef != "cmdb://db:orders-prod/password" {
			t.Fatalf("secret ref = %q", spec.SecretRef)
		}
		if len(accessStub.putTargets) != 1 {
			t.Fatalf("putTargets = %d, want 1", len(accessStub.putTargets))
		}
		target := accessStub.putTargets[0]
		if target.Key != "db:orders-prod" || target.Kind != access.TargetKindDB || target.Engine != "postgres" ||
			target.Address != "10.0.0.5" || target.Port != 5432 || target.Database != "orders" ||
			target.Name != "订单库" || target.Project != "shop" || target.Env != "prod" ||
			target.TLSMode != "disable" || target.TLS || !target.Enabled ||
			target.Labels["cmdb_derived"] != "1" || target.Labels["team"] != "core" {
			t.Fatalf("target = %+v", target)
		}
		if accessStub.lastActor != "cmdb-sync" {
			t.Fatalf("actor = %q", accessStub.lastActor)
		}
		if len(accessStub.putAccounts) != 1 {
			t.Fatalf("putAccounts = %d, want 1", len(accessStub.putAccounts))
		}
		account := accessStub.putAccounts[0]
		if account.Key != "db:orders-prod:default" || account.TargetKey != "db:orders-prod" ||
			account.AuthType != access.AuthDBPassword || account.Username != "app" ||
			account.SecretRef != "cmdb://db:orders-prod/password" || !account.Default || !account.Enabled {
			t.Fatalf("account = %+v", account)
		}
		if len(accessStub.putGrants) != 3 {
			t.Fatalf("putGrants = %+v", accessStub.putGrants)
		}
		wantEffects := map[string]string{
			"db:orders-prod:read":        access.EffectRead,
			"db:orders-prod:write":       access.EffectWrite,
			"db:orders-prod:destructive": access.EffectDestructive,
		}
		for _, g := range accessStub.putGrants {
			if wantEffects[g.Key] != g.Effect || !g.Enabled || g.TargetKey != "db:orders-prod" ||
				len(g.QueryAllow) != 1 || g.QueryAllow[0] != "(?s).*" {
				t.Fatalf("grant = %+v", g)
			}
			wantApproval := g.Effect != access.EffectRead
			if g.RequireApproval != wantApproval {
				t.Fatalf("grant %s require_approval = %v, want %v", g.Key, g.RequireApproval, wantApproval)
			}
		}
		if cmdbStub.lastIn.CIKey != "db:orders-prod" || cmdbStub.lastIn.RefKind != cmdb.RefAccessTarget ||
			cmdbStub.lastIn.RefKey != "db:orders-prod" || cmdbStub.lastIn.Role != "access" || cmdbStub.actor != "cmdb-sync" {
			t.Fatalf("link = %+v actor=%q", cmdbStub.lastIn, cmdbStub.actor)
		}
	})

	t.Run("idempotent and preserves operator grants", func(t *testing.T) {
		ci := dbTestCI("db:orders-prod")
		accessStub := &stubAccessService{
			targets: []access.Target{{Key: "db:orders-prod", Kind: access.TargetKindDB, Labels: map[string]string{"cmdb_derived": "1"}}},
			grants: []access.Grant{
				{Key: "db:orders-prod:read", TargetKey: "db:orders-prod", Effect: access.EffectRead, QueryAllow: []string{"(?s).*"}},
				{Key: "db:orders-prod:write", TargetKey: "db:orders-prod", Effect: access.EffectWrite, QueryAllow: []string{"(?s).*"}, QueryDeny: []string{"^update users"}, RequireApproval: true},
				{Key: "db:orders-prod:destructive", TargetKey: "db:orders-prod", Effect: access.EffectDestructive, QueryAllow: []string{"(?s).*"}, RequireApproval: true},
			},
		}
		cmdbStub := &stubCMDBService{ci: ci, keys: []string{"db:orders-prod"}, addLinkErr: errors.New("link must not be re-added")}
		srv := NewServer(newTestConfig("http://127.0.0.1:1"))
		srv.SetAccess(accessStub)
		srv.SetCMDB(cmdbStub)

		if _, err := srv.ensureDerivedDBTarget(ctx, "db:orders-prod"); err != nil {
			t.Fatalf("second derive: %v", err)
		}
		if len(accessStub.putGrants) != 0 {
			t.Fatalf("existing grants were overwritten: %+v", accessStub.putGrants)
		}
		if len(accessStub.putTargets) != 1 {
			t.Fatalf("target was not refreshed")
		}
		// No registered secret and no password_secret attr: empty-password account.
		if got := accessStub.putAccounts[0].SecretRef; got != "" {
			t.Fatalf("secret ref = %q, want empty", got)
		}
	})

	t.Run("CI attr change refreshes target on next call", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{}}
		ci := dbTestCI("db:orders-prod")
		cmdbStub := &stubCMDBService{ci: ci}
		srv := NewServer(newTestConfig("http://127.0.0.1:1"))
		srv.SetAccess(accessStub)
		srv.SetCMDB(cmdbStub)
		if _, err := srv.ensureDerivedDBTarget(ctx, "db:orders-prod"); err != nil {
			t.Fatal(err)
		}
		accessStub.targets = []access.Target{{Key: "db:orders-prod", Kind: access.TargetKindDB, Labels: map[string]string{"cmdb_derived": "1"}}}
		accessStub.grants = accessStub.putGrants
		cmdbStub.keys = []string{"db:orders-prod"}
		changed := dbTestCI("db:orders-prod")
		changed.Attrs["address"] = "10.0.0.99"
		changed.Attrs["tls"] = "verify-full"
		changed.Attrs["port"] = "6543"
		cmdbStub.ci = changed
		if _, err := srv.ensureDerivedDBTarget(ctx, "db:orders-prod"); err != nil {
			t.Fatal(err)
		}
		last := accessStub.putTargets[len(accessStub.putTargets)-1]
		if last.Address != "10.0.0.99" || last.Port != 6543 || last.TLSMode != "verify-full" || !last.TLS {
			t.Fatalf("refreshed target = %+v", last)
		}
	})

	t.Run("explicit password_secret attr wins", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{}}
		ci := dbTestCI("db:orders-prod")
		ci.Attrs["password_secret"] = "cmdb://db:orders-prod/orders_pw"
		cmdbStub := &stubCMDBService{ci: ci, secrets: []cmdb.SecretMeta{{Name: "password"}}}
		srv := NewServer(newTestConfig("http://127.0.0.1:1"))
		srv.SetAccess(accessStub)
		srv.SetCMDB(cmdbStub)
		if _, err := srv.ensureDerivedDBTarget(ctx, "db:orders-prod"); err != nil {
			t.Fatal(err)
		}
		if got := accessStub.putAccounts[0].SecretRef; got != "cmdb://db:orders-prod/orders_pw" {
			t.Fatalf("secret ref = %q", got)
		}
	})

	t.Run("conflict with manual target", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{{Key: "db:orders-prod", Kind: access.TargetKindDB, Labels: map[string]string{"owner": "dba"}}}}
		cmdbStub := &stubCMDBService{ci: dbTestCI("db:orders-prod")}
		srv := NewServer(newTestConfig("http://127.0.0.1:1"))
		srv.SetAccess(accessStub)
		srv.SetCMDB(cmdbStub)
		_, err := srv.ensureDerivedDBTarget(ctx, "db:orders-prod")
		kind, status := dbInputKindAndStatus(t, err)
		if kind != "target_conflict" || status != http.StatusConflict || len(accessStub.putTargets) != 0 {
			t.Fatalf("kind=%s status=%d err=%v puts=%d", kind, status, err, len(accessStub.putTargets))
		}
	})

	t.Run("CI validation failures", func(t *testing.T) {
		cases := []struct {
			name     string
			ci       cmdb.CI
			getErr   error
			wantKind string
			wantCode int
		}{
			{name: "not found", getErr: cmdb.ErrNotFound, wantKind: "not_found", wantCode: http.StatusNotFound},
			{name: "not database", ci: cmdb.CI{Key: "svc:a", Type: cmdb.TypeService, Status: cmdb.StatusActive}, wantKind: "not_database", wantCode: http.StatusBadRequest},
			{name: "retired", ci: cmdb.CI{Key: "db:x", Type: cmdb.TypeDatabase, Status: cmdb.StatusRetired}, wantKind: "retired", wantCode: http.StatusBadRequest},
			{name: "bad attrs", ci: cmdb.CI{Key: "db:x", Type: cmdb.TypeDatabase, Status: cmdb.StatusActive, Attrs: map[string]any{"engine": "oracle"}}, wantKind: "unsupported_engine", wantCode: http.StatusBadRequest},
		}
		for _, tc := range cases {
			accessStub := &stubAccessService{targets: []access.Target{}}
			cmdbStub := &stubCMDBService{ci: tc.ci, getCIErr: tc.getErr}
			srv := NewServer(newTestConfig("http://127.0.0.1:1"))
			srv.SetAccess(accessStub)
			srv.SetCMDB(cmdbStub)
			_, err := srv.ensureDerivedDBTarget(ctx, "db:x")
			kind, status := dbInputKindAndStatus(t, err)
			if kind != tc.wantKind || status != tc.wantCode || len(accessStub.putTargets) != 0 {
				t.Fatalf("%s: kind=%s status=%d err=%v", tc.name, kind, status, err)
			}
		}
	})
}

func TestAccessExecWithCI(t *testing.T) {
	accessStub := &stubAccessService{targets: []access.Target{}, execResult: access.ExecResult{Session: access.Session{Key: "as_1", Status: access.StatusClosed}}}
	cmdbStub := &stubCMDBService{ci: dbTestCI("db:orders-prod")}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(accessStub)
	srv.SetCMDB(cmdbStub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodPost, "/api/access/exec",
		`{"ci":"db:orders-prod","query":"select 1"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if accessStub.lastReq.TargetKey != "db:orders-prod" || accessStub.lastReq.CI != "" || accessStub.lastReq.Query != "select 1" {
		t.Fatalf("exec req = %+v", accessStub.lastReq)
	}
	if len(accessStub.putTargets) != 1 || accessStub.lastTarget.Key != "db:orders-prod" {
		t.Fatalf("derivation did not run: %+v", accessStub.putTargets)
	}

	w = doChatRequest(h, http.MethodPost, "/api/access/exec",
		`{"ci":"db:orders-prod","target":"db:orders-prod","query":"select 1"}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("ci+target status = %d body=%s", w.Code, w.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["kind"] != "validation" {
		t.Fatalf("payload = %v", payload)
	}

	cmdbStub.getCIErr = cmdb.ErrNotFound
	w = doChatRequest(h, http.MethodPost, "/api/access/exec", `{"ci":"db:missing","query":"select 1"}`, nil)
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `"kind":"not_found"`) {
		t.Fatalf("missing CI status = %d body=%s", w.Code, w.Body.String())
	}
}

func TestAccessDatabasesRoute(t *testing.T) {
	pg := dbTestCI("db:orders-prod")
	sqlite := cmdb.CI{
		Key: "db:local", Type: cmdb.TypeDatabase, Status: cmdb.StatusActive, Name: "本地库",
		Attrs: map[string]any{"engine": "sqlite", "database": "/tmp/local.db"},
	}
	broken := cmdb.CI{
		Key: "db:broken", Type: cmdb.TypeDatabase, Status: cmdb.StatusActive, Name: "坏配置",
		Attrs: map[string]any{"engine": "postgres", "database": "app"},
	}
	accessStub := &stubAccessService{targets: []access.Target{}}
	cmdbStub := &stubCMDBService{
		items:     []cmdb.CISummary{{Key: pg.Key}, {Key: sqlite.Key}, {Key: broken.Key}},
		truncated: false,
		cis: map[string]cmdb.CI{
			pg.Key: pg, sqlite.Key: sqlite, broken.Key: broken,
		},
		secrets: []cmdb.SecretMeta{{Name: "password"}},
	}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(accessStub)
	srv.SetCMDB(cmdbStub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodGet, "/api/access/databases", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var list accessDatabaseList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 3 || list.Truncated {
		t.Fatalf("list = %+v", list)
	}
	if cmdbStub.lastFilter.Type != cmdb.TypeDatabase || cmdbStub.lastFilter.Status != "" {
		t.Fatalf("filter = %+v", cmdbStub.lastFilter)
	}
	pgItem := list.Items[0]
	if pgItem.CIKey != "db:orders-prod" || pgItem.Engine != "postgres" || pgItem.Target != "10.0.0.5:5432" ||
		pgItem.Database != "orders" || pgItem.Username != "app" || !pgItem.SecretConfigured ||
		pgItem.SecretName != "password" || pgItem.TargetKey != "db:orders-prod" || !pgItem.Ready || pgItem.Problem != "" {
		t.Fatalf("pg item = %+v", pgItem)
	}
	sqliteItem := list.Items[1]
	if sqliteItem.Engine != "sqlite" || sqliteItem.Target != "/tmp/local.db" || !sqliteItem.Ready {
		t.Fatalf("sqlite item = %+v", sqliteItem)
	}
	brokenItem := list.Items[2]
	if brokenItem.Ready || brokenItem.Problem == "" || brokenItem.Target != "" || brokenItem.Engine != "postgres" {
		t.Fatalf("broken item = %+v", brokenItem)
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/databases?q=sqlite", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("q status = %d body=%s", w.Code, w.Body.String())
	}
	list = accessDatabaseList{}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].CIKey != "db:local" {
		t.Fatalf("q filtered = %+v", list.Items)
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/databases?limit=1", "", nil)
	list = accessDatabaseList{}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || !list.Truncated {
		t.Fatalf("limit list = %+v", list)
	}

	w = doChatRequest(h, http.MethodGet, "/api/access/databases?limit=abc", "", nil)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"kind":"validation"`) {
		t.Fatalf("bad limit status = %d body=%s", w.Code, w.Body.String())
	}

	noCMDB := NewServer(newTestConfig("http://127.0.0.1:1"))
	noCMDB.SetAccess(accessStub)
	w = doChatRequest(noCMDB.routes(), http.MethodGet, "/api/access/databases", "", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no cmdb status = %d", w.Code)
	}
}

func TestSharedCredentialCI(t *testing.T) {
	ctx := context.Background()
	credCI := func() cmdb.CI {
		return cmdb.CI{
			Key: "credential:haochang-db", Type: cmdb.TypeCredential, Status: cmdb.StatusActive,
			Name: "haochang 共用库账号",
			Attrs: map[string]any{
				"username": "readonly", "host_pattern": "db-*.haochang.tv",
			},
		}
	}
	logstarCI := func(extra map[string]any) cmdb.CI {
		attrs := map[string]any{
			"engine": "clickhouse", "address": "db-aws.haochang.tv", "port": float64(19179),
			"password_secret": "cmdb://credential:haochang-db/password",
		}
		for k, v := range extra {
			attrs[k] = v
		}
		return cmdb.CI{
			Key: "db:logstar", Type: cmdb.TypeDatabase, Status: cmdb.StatusActive,
			Name: "logstar", Attrs: attrs,
		}
	}
	newSrv := func(accessStub *stubAccessService, cmdbStub *stubCMDBService) *Server {
		srv := NewServer(newTestConfig("http://127.0.0.1:1"))
		srv.SetAccess(accessStub)
		srv.SetCMDB(cmdbStub)
		return srv
	}

	t.Run("derive uses shared credential secret and links credential CI to target", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{}}
		cmdbStub := &stubCMDBService{
			cis:      map[string]cmdb.CI{"db:logstar": logstarCI(nil), "credential:haochang-db": credCI()},
			secrets:  []cmdb.SecretMeta{{Name: "password", Kind: "password"}},
			keysByCI: map[string][]string{"db:logstar": {"db:logstar"}},
		}
		srv := newSrv(accessStub, cmdbStub)

		spec, err := srv.ensureDerivedDBTarget(ctx, "db:logstar")
		if err != nil {
			t.Fatalf("ensureDerivedDBTarget: %v", err)
		}
		if spec.SecretRef != "cmdb://credential:haochang-db/password" || spec.Username != "readonly" ||
			spec.SecretCIKey != "credential:haochang-db" {
			t.Fatalf("spec = %+v", spec)
		}
		if cmdbStub.lastSecretCI != "credential:haochang-db" {
			t.Fatalf("ListSecrets ci = %q", cmdbStub.lastSecretCI)
		}
		if len(accessStub.putAccounts) != 1 {
			t.Fatalf("putAccounts = %d", len(accessStub.putAccounts))
		}
		acct := accessStub.putAccounts[0]
		if acct.Username != "readonly" || acct.SecretRef != "cmdb://credential:haochang-db/password" {
			t.Fatalf("account = %+v", acct)
		}
		// Own-CI link already exists; only the credential -> target link is added.
		if len(cmdbStub.linksAdded) != 1 {
			t.Fatalf("linksAdded = %+v", cmdbStub.linksAdded)
		}
		got := cmdbStub.linksAdded[0]
		if got.CIKey != "credential:haochang-db" || got.RefKind != cmdb.RefAccessTarget ||
			got.RefKey != "db:logstar" || got.Role != "credential" {
			t.Fatalf("credential link = %+v", got)
		}
	})

	t.Run("database username overrides inherited and credential link is idempotent", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{}}
		cmdbStub := &stubCMDBService{
			cis: map[string]cmdb.CI{
				"db:logstar":             logstarCI(map[string]any{"username": "explicit", "address": "DB-AWS.haochang.tv"}),
				"credential:haochang-db": credCI(),
			},
			secrets: []cmdb.SecretMeta{{Name: "password"}},
			keysByCI: map[string][]string{
				"db:logstar":             {"db:logstar"},
				"credential:haochang-db": {"db:logstar"},
			},
		}
		srv := newSrv(accessStub, cmdbStub)

		spec, err := srv.ensureDerivedDBTarget(ctx, "db:logstar")
		if err != nil {
			t.Fatalf("ensureDerivedDBTarget: %v", err)
		}
		if spec.Username != "explicit" || spec.SecretRef != "cmdb://credential:haochang-db/password" {
			t.Fatalf("spec = %+v", spec)
		}
		if len(cmdbStub.linksAdded) != 0 {
			t.Fatalf("linksAdded = %+v, want none", cmdbStub.linksAdded)
		}
	})

	t.Run("invalid credential reference is rejected", func(t *testing.T) {
		service := cmdb.CI{Key: "service:other", Type: cmdb.TypeService, Status: cmdb.StatusActive}
		retired := credCI()
		retired.Status = cmdb.StatusRetired
		cases := []struct {
			name  string
			cis   map[string]cmdb.CI
			dbCI  cmdb.CI
			debug string
		}{
			{name: "missing credential CI", cis: map[string]cmdb.CI{}, dbCI: logstarCI(nil)},
			{name: "referenced CI is not credential", cis: map[string]cmdb.CI{"credential:haochang-db": service}, dbCI: logstarCI(nil)},
			{name: "credential CI retired", cis: map[string]cmdb.CI{"credential:haochang-db": retired}, dbCI: logstarCI(nil)},
			{name: "host_pattern mismatch", cis: map[string]cmdb.CI{"credential:haochang-db": credCI()}, dbCI: logstarCI(map[string]any{"address": "db-other.example.com"})},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				accessStub := &stubAccessService{targets: []access.Target{}}
				tc.cis["db:logstar"] = tc.dbCI
				cmdbStub := &stubCMDBService{cis: tc.cis, secrets: []cmdb.SecretMeta{{Name: "password"}}}
				srv := newSrv(accessStub, cmdbStub)
				_, err := srv.ensureDerivedDBTarget(ctx, "db:logstar")
				if err == nil {
					t.Fatalf("ensureDerivedDBTarget succeeded, want invalid_attr")
				}
				kind, status := dbInputKindAndStatus(t, err)
				if kind != "invalid_attr" || status != http.StatusBadRequest {
					t.Fatalf("kind=%s status=%d err=%v", kind, status, err)
				}
				if len(accessStub.putTargets) != 0 || len(cmdbStub.linksAdded) != 0 {
					t.Fatalf("derived state written despite invalid credential: targets=%d links=%d",
						len(accessStub.putTargets), len(cmdbStub.linksAdded))
				}
			})
		}
	})

	t.Run("list shows credential reference, inherited username and credential secret", func(t *testing.T) {
		accessStub := &stubAccessService{targets: []access.Target{}}
		cmdbStub := &stubCMDBService{
			items:    []cmdb.CISummary{{Key: "db:logstar"}},
			cis:      map[string]cmdb.CI{"db:logstar": logstarCI(nil), "credential:haochang-db": credCI()},
			secrets:  []cmdb.SecretMeta{{Name: "password", Kind: "password"}},
			keysByCI: map[string][]string{},
		}
		srv := newSrv(accessStub, cmdbStub)

		list, err := srv.listDatabases(ctx, "", "", 50)
		if err != nil {
			t.Fatalf("listDatabases: %v", err)
		}
		if len(list.Items) != 1 {
			t.Fatalf("items = %+v", list.Items)
		}
		item := list.Items[0]
		if !item.Ready || item.Problem != "" || item.Username != "readonly" ||
			item.Credential != "credential:haochang-db" || !item.SecretConfigured ||
			item.SecretName != "password" {
			t.Fatalf("item = %+v", item)
		}
		if cmdbStub.lastSecretCI != "credential:haochang-db" {
			t.Fatalf("ListSecrets ci = %q", cmdbStub.lastSecretCI)
		}
	})
}

var _ = httptest.NewRecorder
