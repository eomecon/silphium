package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/service"
)

func TestSignBailianOpenAPIRequest(t *testing.T) {
	now := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	req, err := http.NewRequest(http.MethodPost, "https://example.com/example/path?b=2&a=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = req.URL.Host
	signBailianOpenAPIRequest(req, nil, "TestAction", "2026-02-10", "AKID", "SECRET", "STS", now)

	if got := req.Header.Get("x-acs-date"); got != "2024-01-02T03:04:05Z" {
		t.Fatalf("x-acs-date = %q", got)
	}
	if got := req.Header.Get("x-acs-action"); got != "TestAction" {
		t.Fatalf("x-acs-action = %q", got)
	}
	if got := req.Header.Get("x-acs-security-token"); got != "STS" {
		t.Fatalf("x-acs-security-token = %q", got)
	}
	nonce := req.Header.Get("x-acs-signature-nonce")
	if nonce == "" {
		t.Fatal("missing signature nonce")
	}
	headers := map[string]string{
		"content-type":          req.Header.Get("Content-Type"),
		"host":                  "example.com",
		"x-acs-action":          "TestAction",
		"x-acs-content-sha256":  sha256Hex(nil),
		"x-acs-date":            "2024-01-02T03:04:05Z",
		"x-acs-signature-nonce": nonce,
		"x-acs-security-token":  "STS",
		"x-acs-version":         "2026-02-10",
	}
	keys := []string{
		"content-type", "host", "x-acs-action", "x-acs-content-sha256",
		"x-acs-date", "x-acs-security-token", "x-acs-signature-nonce", "x-acs-version",
	}
	var canonicalHeaders strings.Builder
	for _, key := range keys {
		canonicalHeaders.WriteString(key + ":" + headers[key] + "\n")
	}
	canonicalRequest := strings.Join([]string{
		http.MethodPost,
		"/example/path",
		"a=1&b=2",
		canonicalHeaders.String(),
		strings.Join(keys, ";"),
		sha256Hex(nil),
	}, "\n")
	sum := sha256.Sum256([]byte(canonicalRequest))
	mac := hmac.New(sha256.New, []byte("SECRET"))
	mac.Write([]byte("ACS3-HMAC-SHA256\n" + hex.EncodeToString(sum[:])))
	want := "ACS3-HMAC-SHA256 Credential=AKID,SignedHeaders=" + strings.Join(keys, ";") +
		",Signature=" + hex.EncodeToString(mac.Sum(nil))
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("Authorization =\n%q\nwant\n%q", got, want)
	}
}

func newBailianUsageTestFetcher(t *testing.T) (*bailianUsageFetcher, *time.Time) {
	t.Helper()
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_ID", "ak")
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET", "sk")
	t.Setenv("ALIBABA_CLOUD_SECURITY_TOKEN", "")
	configDir := t.TempDir()
	t.Setenv("BAILIAN_CONFIG_DIR", configDir)
	now := time.UnixMilli(1700000000000).UTC()
	f := newBailianUsageFetcher()
	f.now = func() time.Time { return now }
	return f, &now
}

func newTokenPlanTestProvider() service.ProviderConfig {
	return service.ProviderConfig{Name: "token-bailian", BaseURL: service.BailianTokenPlanBaseURL}
}

func TestBailianUsageFetchSuccess(t *testing.T) {
	f, now := newBailianUsageTestFetcher(t)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("token method = %s, want POST", r.Method)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "ACS3-HMAC-SHA256 ") {
			t.Errorf("missing ACS signature: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cliAccessToken":"console-token"}`))
	}))
	defer tokenSrv.Close()

	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer console-token" {
			t.Errorf("console Authorization = %q", got)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if got := r.Form.Get("region"); got != "cn-beijing" {
			t.Errorf("region = %q", got)
		}
		var params map[string]any
		if err := json.Unmarshal([]byte(r.Form.Get("params")), &params); err != nil {
			t.Errorf("params JSON: %v", err)
		}
		if params["Api"] != bailianTokenPlanUsageAPI {
			t.Errorf("Api = %v", params["Api"])
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"success": true,
				"DataV2": {
					"data": {
						"data": {
							"per5HourPercentage": 0.1234,
							"per5HourResetTime": 1700003600000,
							"per1WeekPercentage": 0.5,
							"per1WeekResetTime": 1700600000000,
							"per1MonthPercentage": 0.75,
							"per1MonthResetTime": 1701900000000,
							"per1DayPercentage": "0.2",
							"unrelatedField": 42
						}
					}
				}
			}
		}`))
	}))
	defer consoleSrv.Close()

	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	got, err := f.fetch(context.Background(), newTokenPlanTestProvider())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got.Provider != "token-bailian" || got.CheckedAt != now.UnixMilli() || !got.HasQuotaData {
		t.Errorf("usage header = %+v", got)
	}
	want := []struct {
		key     string
		count   int
		unit    string
		percent float64
		resetAt int64
	}{
		{"per5Hour", 5, "Hour", 12.3, 1700003600000},
		{"per1Day", 1, "Day", 20, 0},
		{"per1Week", 1, "Week", 50, 1700600000000},
		{"per1Month", 1, "Month", 75, 1701900000000},
	}
	if len(got.Windows) != len(want) {
		t.Fatalf("windows = %+v, want %d windows", got.Windows, len(want))
	}
	for i, w := range want {
		window := got.Windows[i]
		if window.Key != w.key || window.Count != w.count || window.Unit != w.unit ||
			window.UsedPercent == nil || *window.UsedPercent != w.percent || window.ResetAt != w.resetAt {
			t.Errorf("windows[%d] = %+v, want %+v", i, window, w)
		}
	}
}

func TestBailianUsageFetchCodingPlanSuccess(t *testing.T) {
	f, now := newBailianUsageTestFetcher(t)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cliAccessToken":"console-token"}`))
	}))
	defer tokenSrv.Close()

	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if got := r.Form.Get("api"); got != bailianCodingPlanUsageAPI {
			t.Errorf("api = %q, want %q", got, bailianCodingPlanUsageAPI)
		}
		var params map[string]any
		if err := json.Unmarshal([]byte(r.Form.Get("params")), &params); err != nil {
			t.Errorf("params JSON: %v", err)
		}
		if params["Api"] != bailianCodingPlanUsageAPI {
			t.Errorf("Api = %v", params["Api"])
		}
		data, _ := params["Data"].(map[string]any)
		request, _ := data["queryCodingPlanInstanceInfoRequest"].(map[string]any)
		if request["commodityCode"] != bailianCodingPlanCommodityCode || request["onlyLatestOne"] != true {
			t.Errorf("queryCodingPlanInstanceInfoRequest = %+v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"success": true,
				"DataV2": {
					"data": {
						"data": {
							"codingPlanInstanceInfos": [
								{
									"status": "INVALID",
									"codingPlanQuotaInfo": {
										"perBillMonthUsedQuota": 1,
										"perBillMonthTotalQuota": 100
									}
								},
								{
									"status": "VALID",
									"codingPlanQuotaInfo": {
										"per5HourUsedQuota": 208,
										"per5HourTotalQuota": 6000,
										"per5HourQuotaNextRefreshTime": 1798252894000,
										"perWeekUsedQuota": 921,
										"perWeekTotalQuota": 45000,
										"perWeekQuotaNextRefreshTime": 1798387200000,
										"perBillMonthUsedQuota": 22793,
										"perBillMonthTotalQuota": 90000,
										"perBillMonthQuotaNextRefreshTime": 1798905600000
									}
								}
							]
						}
					}
				}
			}
		}`))
	}))
	defer consoleSrv.Close()

	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	provider := service.ProviderConfig{
		Name:    "coding-plan-bailian",
		BaseURL: service.BailianCodingPlanBaseURL,
		APIKey:  "sk-sp-test",
	}
	got, err := f.fetch(context.Background(), provider)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got.Provider != "coding-plan-bailian" || got.CheckedAt != now.UnixMilli() || !got.HasQuotaData {
		t.Errorf("usage header = %+v", got)
	}
	want := []struct {
		key     string
		count   int
		unit    string
		percent float64
		resetAt int64
	}{
		{"per1Month", 1, "Month", 25.3, 1798905600000},
		{"per1Week", 1, "Week", 2, 1798387200000},
		{"per5Hour", 5, "Hour", 3.5, 1798252894000},
	}
	if len(got.Windows) != len(want) {
		t.Fatalf("windows = %+v, want %d windows", got.Windows, len(want))
	}
	for i, w := range want {
		window := got.Windows[i]
		if window.Key != w.key || window.Count != w.count || window.Unit != w.unit ||
			window.UsedPercent == nil || *window.UsedPercent != w.percent || window.ResetAt != w.resetAt {
			t.Errorf("windows[%d] = %+v, want %+v", i, window, w)
		}
	}
}

func TestParseUsageWindowsWithoutQuotaData(t *testing.T) {
	windows, hasQuotaData := parseUsageWindows(map[string]any{
		"per1MonthResetTime": float64(1701900000000),
		"per5HourPercentage": "not-a-number",
	})
	if hasQuotaData {
		t.Fatal("hasQuotaData = true, want false")
	}
	if len(windows) != 1 || windows[0].Key != "per1Month" || windows[0].UsedPercent != nil || windows[0].ResetAt != 1701900000000 {
		t.Fatalf("windows = %+v, want reset-only monthly window", windows)
	}

	windows, hasQuotaData = parseUsageWindows(map[string]any{})
	if hasQuotaData || len(windows) != 0 {
		t.Fatalf("empty data = %+v, hasQuotaData %v; want no windows", windows, hasQuotaData)
	}
}

func TestBailianUsageFetchMapsNotAuthorised(t *testing.T) {
	f, _ := newBailianUsageTestFetcher(t)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cliAccessToken":"console-token"}`))
	}))
	defer tokenSrv.Close()
	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"success":false,"errorCode":"BailianGateway.Team.NotAuthorised"}}`))
	}))
	defer consoleSrv.Close()

	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	_, err := f.fetch(context.Background(), newTokenPlanTestProvider())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "bl workspace init") || !strings.Contains(err.Error(), "NotAuthorised") || !strings.Contains(err.Error(), "RAM") {
		t.Fatalf("error = %q, want actionable NotAuthorised guidance", err)
	}
}

func TestBailianUsageFetchMapsNoPermission(t *testing.T) {
	f, _ := newBailianUsageTestFetcher(t)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"Code":"NoPermission","Message":"access denied"}`))
	}))
	defer tokenSrv.Close()

	f.tokenURL = tokenSrv.URL
	_, err := f.fetch(context.Background(), newTokenPlanTestProvider())
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "AliyunTokenPlanReadOnlyAccess") || !strings.Contains(err.Error(), "NoPermission") {
		t.Fatalf("error = %q, want actionable NoPermission guidance", err)
	}
}

func TestBailianUsageFetchRetriesExpiredConsoleToken(t *testing.T) {
	f, _ := newBailianUsageTestFetcher(t)
	configDir := os.Getenv("BAILIAN_CONFIG_DIR")
	if err := os.WriteFile(filepath.Join(configDir, "config.json"), []byte(`{"access_token":"stale-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	tokenCalls := 0
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		_, _ = w.Write([]byte(`{"cliAccessToken":"fresh-token"}`))
	}))
	defer tokenSrv.Close()
	consoleCalls := 0
	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		consoleCalls++
		if r.Header.Get("Authorization") == "Bearer stale-token" {
			_, _ = w.Write([]byte(`{"data":{"success":false,"errorCode":"BailianGateway.Login.NotLogined"}}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer fresh-token" {
			t.Errorf("unexpected Authorization %q", r.Header.Get("Authorization"))
		}
		_, _ = w.Write([]byte(`{"data":{"success":true,"DataV2":{"data":{"data":{"per5HourPercentage":0.25,"per5HourResetTime":1700003600000}}}}}`))
	}))
	defer consoleSrv.Close()

	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	got, err := f.fetch(context.Background(), newTokenPlanTestProvider())
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if tokenCalls != 1 || consoleCalls != 2 {
		t.Errorf("token calls = %d, console calls = %d, want 1 and 2", tokenCalls, consoleCalls)
	}
	if len(got.Windows) != 1 || got.Windows[0].Key != "per5Hour" || got.Windows[0].UsedPercent == nil || *got.Windows[0].UsedPercent != 25 || !got.HasQuotaData {
		t.Errorf("usage = %+v", got)
	}
}

func TestLoadBailianCredentialsMissing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BAILIAN_CONFIG_DIR", t.TempDir())
	t.Setenv("ALIBABA_CLOUD_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_ID", "")
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET", "")
	t.Setenv("ALIBABA_CLOUD_SECURITY_TOKEN", "")
	if _, err := loadBailianCredentials(); err == nil {
		t.Fatal("expected missing credentials error")
	}
}

func TestLoadBailianCredentialsFromAliyunCLIProfile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("BAILIAN_CONFIG_DIR", t.TempDir())
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_ID", "")
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET", "")
	t.Setenv("ALIBABA_CLOUD_SECURITY_TOKEN", "")
	configPath := filepath.Join(home, ".aliyun", "config.json")
	if err := os.MkdirAll(filepath.Dir(configPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`{
		"current": "work",
		"profiles": [
			{"name":"default","access_key_id":"default-ak","access_key_secret":"default-sk"},
			{"name":"work","access_key_id":"work-ak","access_key_secret":"work-sk","sts_token":"work-sts"}
		]
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	creds, err := loadBailianCredentials()
	if err != nil {
		t.Fatalf("loadBailianCredentials: %v", err)
	}
	if creds.accessKeyID != "work-ak" || creds.accessKeySecret != "work-sk" || creds.securityToken != "work-sts" {
		t.Errorf("creds = %+v, want current work profile", creds)
	}
}

func TestLoadBailianCredentialsFromOAuthSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BAILIAN_CONFIG_DIR", dir)
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_ID", "")
	t.Setenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET", "")
	t.Setenv("ALIBABA_CLOUD_SECURITY_TOKEN", "")
	t.Setenv("ALIBABA_CLOUD_CONFIG_PATH", filepath.Join(t.TempDir(), "missing.json"))
	if err := os.MkdirAll(filepath.Join(dir, "oauth"), 0700); err != nil {
		t.Fatal(err)
	}
	// Shape written by bl >= 2.33 after `bl auth login --oauth`: no top-level
	// access_token, console session cached under oauth/<session_ref>.json.
	cfg := `{"workspace_id":"ws-1","console_site":"domestic","console_region":"cn-beijing","aliyun_oauth":{"console_gateway":"https://bailian-cs.console.aliyun.com","console_region":"cn-beijing","session_ref":"sess-1"}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	session := `{"reference":"sess-1","session":{"accessToken":"oauth-access-token","refreshToken":"oauth-refresh-token","consoleTokens":{"[\"cn-beijing\",\"domestic\",null,\"https://bailian-cs.console.aliyun.com\"]":{"token":"oauth-console-token"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "oauth", "sess-1.json"), []byte(session), 0600); err != nil {
		t.Fatal(err)
	}
	creds, err := loadBailianCredentials()
	if err != nil {
		t.Fatalf("loadBailianCredentials: %v", err)
	}
	if creds.accessToken != "oauth-console-token" {
		t.Errorf("accessToken = %q, want oauth-console-token", creds.accessToken)
	}

	// A top-level access_token (legacy bl config) still wins over the OAuth file.
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"access_token":"legacy-token","aliyun_oauth":{"console_gateway":"https://bailian-cs.console.aliyun.com","console_region":"cn-beijing","session_ref":"sess-1"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	creds, err = loadBailianCredentials()
	if err != nil || creds.accessToken != "legacy-token" {
		t.Errorf("legacy token: accessToken=%q err=%v", creds.accessToken, err)
	}
}

func TestLoadBailianOAuthConsoleTokenFallbacks(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "oauth"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "oauth", name+".json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// No key matches the configured region/site/gateway -> first non-empty token in key order.
	write("s-multi", `{"session":{"consoleTokens":{"[\"cn-hangzhou\",\"domestic\",null,\"https://other\"]":{"token":"token-b"},"[\"cn-beijing\",\"intl\",null,\"https://x\"]":{"token":""},"[\"a\"]":{"token":"token-a"}}}}`)
	if got := loadBailianOAuthConsoleToken(dir, "s-multi", "cn-beijing", "domestic", "https://bailian-cs.console.aliyun.com"); got != "token-a" {
		t.Errorf("fallback token = %q, want token-a", got)
	}
	// Exact [region,site,null,gateway] key wins even when other entries sort first.
	write("s-exact", `{"session":{"consoleTokens":{"[\"a\"]":{"token":"other"},"[\"cn-beijing\",\"domestic\",null,\"https://bailian-cs.console.aliyun.com\"]":{"token":"exact"}}}}`)
	if got := loadBailianOAuthConsoleToken(dir, "s-exact", "cn-beijing", "domestic", "https://bailian-cs.console.aliyun.com"); got != "exact" {
		t.Errorf("exact token = %q, want exact", got)
	}
	write("s-empty", `{"session":{"consoleTokens":{}}}`)
	write("s-badjson", `{not json`)
	for _, tc := range []struct{ ref, want string }{
		{"s-empty", ""},
		{"s-badjson", ""},
		{"missing", ""},
		{"", ""},
		{".", ""},
		{"..", ""},
		{"../config", ""},
		{"a/b", ""},
		{`a\b`, ""},
	} {
		if got := loadBailianOAuthConsoleToken(dir, tc.ref, "cn-beijing", "domestic", "https://bailian-cs.console.aliyun.com"); got != tc.want {
			t.Errorf("ref %q -> %q, want %q", tc.ref, got, tc.want)
		}
	}
}

func TestBailianUsageFetchUsesCMDBSecretRef(t *testing.T) {
	f, _ := newBailianUsageTestFetcher(t)
	// A cached bl console token (what the OAuth login left behind) must be
	// ignored when a CMDB secret ref is configured: it can expire, the AK/SK
	// path mints a fresh token on every query.
	if err := os.WriteFile(filepath.Join(os.Getenv("BAILIAN_CONFIG_DIR"), "config.json"), []byte(`{"access_token":"stale-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	tokenCalls := 0
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		if got := r.Header.Get("Authorization"); !strings.Contains(got, "Credential=CMDB-AK") {
			t.Errorf("token Authorization = %q, want AK from CMDB secret", got)
		}
		_, _ = w.Write([]byte(`{"cliAccessToken":"fresh-console-token"}`))
	}))
	defer tokenSrv.Close()
	consoleCalls := 0
	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		consoleCalls++
		if got := r.Header.Get("Authorization"); got != "Bearer fresh-console-token" {
			t.Errorf("console Authorization = %q, want freshly minted token", got)
		}
		_, _ = w.Write([]byte(`{"data":{"success":true,"DataV2":{"data":{"data":{"per1MonthPercentage":0.42,"per1MonthResetTime":1701900000000}}}}}`))
	}))
	defer consoleSrv.Close()

	resolveCalls := 0
	var gotCI, gotName, gotFeature string
	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	f.secretRef = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"
	f.resolveSecret = func(_ context.Context, ciKey, name, feature string) (string, error) {
		resolveCalls++
		gotCI, gotName, gotFeature = ciKey, name, feature
		return "CMDB-AK,CMDB-SK", nil
	}
	for i := 0; i < 2; i++ {
		got, err := f.fetch(context.Background(), newTokenPlanTestProvider())
		if err != nil {
			t.Fatalf("fetch %d: %v", i, err)
		}
		if !got.HasQuotaData || len(got.Windows) != 1 || got.Windows[0].Key != "per1Month" ||
			got.Windows[0].UsedPercent == nil || *got.Windows[0].UsedPercent != 42 {
			t.Errorf("fetch %d usage = %+v", i, got)
		}
	}
	if tokenCalls != 2 || consoleCalls != 2 || resolveCalls != 2 {
		t.Errorf("calls token=%d console=%d resolve=%d, want 2/2/2 (fresh token per query)", tokenCalls, consoleCalls, resolveCalls)
	}
	if gotCI != "service:aliyun-yitushenghua" || gotName != "aliyun_aksk" || gotFeature != bailianUsageSecretFeature {
		t.Errorf("resolved %s/%s feature=%s", gotCI, gotName, gotFeature)
	}
}

func TestBailianUsageFetchSecretRefErrors(t *testing.T) {
	f, _ := newBailianUsageTestFetcher(t)
	tokenCalls := 0
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		_, _ = w.Write([]byte(`{"cliAccessToken":"fresh-console-token"}`))
	}))
	defer tokenSrv.Close()
	f.tokenURL = tokenSrv.URL

	f.secretRef = "env://NOT_A_CMDB_REF"
	if _, err := f.fetch(context.Background(), newTokenPlanTestProvider()); err == nil || !strings.Contains(err.Error(), "cmdb://<ci-key>/<name>") {
		t.Errorf("bad ref error = %v", err)
	}

	f.secretRef = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"
	if _, err := f.fetch(context.Background(), newTokenPlanTestProvider()); err == nil || !strings.Contains(err.Error(), "未启用 CMDB 密钥解析") {
		t.Errorf("missing reader error = %v", err)
	}

	f.resolveSecret = func(context.Context, string, string, string) (string, error) {
		return "", errors.New("cmdb: secret unavailable: 未配置主密钥")
	}
	if _, err := f.fetch(context.Background(), newTokenPlanTestProvider()); err == nil || !strings.Contains(err.Error(), "读取百炼用量密钥 service:aliyun-yitushenghua/aliyun_aksk 失败") {
		t.Errorf("resolve error = %v", err)
	}

	f.resolveSecret = func(context.Context, string, string, string) (string, error) {
		return "ONLY-ONE-SECRET-VALUE", nil
	}
	_, err := f.fetch(context.Background(), newTokenPlanTestProvider())
	if err == nil || !strings.Contains(err.Error(), "格式无效") {
		t.Errorf("malformed secret error = %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "ONLY-ONE-SECRET-VALUE") {
		t.Errorf("error leaked secret value: %v", err)
	}
	if tokenCalls != 0 {
		t.Errorf("token endpoint called %d times, want 0 on credential errors", tokenCalls)
	}
}

func TestParseAliyunAccessKeyPair(t *testing.T) {
	good := []struct {
		in, ak, sk string
	}{
		{"AKID0001,SK0001", "AKID0001", "SK0001"},
		{" AKID0001 , SK0001 \n", "AKID0001", "SK0001"},
		{"AKID0001 SK0001", "AKID0001", "SK0001"},
		{"AKID0001\nSK0001", "AKID0001", "SK0001"},
		{`{"access_key_id":"AKID0001","access_key_secret":"SK0001"}`, "AKID0001", "SK0001"},
		{`{"AccessKeyId":"AKID0001","AccessKeySecret":"SK0001"}`, "AKID0001", "SK0001"},
	}
	for _, tc := range good {
		ak, sk, err := parseAliyunAccessKeyPair(tc.in)
		if err != nil || ak != tc.ak || sk != tc.sk {
			t.Errorf("parse(%q) = %q,%q,%v want %q,%q", tc.in, ak, sk, err, tc.ak, tc.sk)
		}
	}
	for _, in := range []string{
		"",
		"   ",
		"ONLY-ONE-VALUE",
		"AK,SK,EXTRA",
		`{bad json`,
		`{"access_key_id":"AK"}`,
		`{"access_key_secret":"SK"}`,
	} {
		if _, _, err := parseAliyunAccessKeyPair(in); err == nil {
			t.Errorf("parse(%q) succeeded, want error", in)
		} else if strings.Contains(err.Error(), "ONLY-ONE-VALUE") {
			t.Errorf("parse(%q) leaked value in error: %v", in, err)
		}
	}
}

func TestBailianUsageHandler(t *testing.T) {
	provider := service.ProviderConfig{
		Name:    "token-bailian",
		BaseURL: service.BailianTokenPlanBaseURL,
		APIKey:  "sk-sp-test",
		APIType: "openai",
		Models:  []string{"m1"},
	}
	codingProvider := service.ProviderConfig{
		Name:    "coding-plan-bailian",
		BaseURL: service.BailianCodingPlanBaseURL,
		APIKey:  "sk-sp-coding-test",
		APIType: "openai",
		Models:  []string{"m3"},
	}
	srv, ts := newProviderAPITestEnv(t, provider, codingProvider, service.ProviderConfig{
		Name:    "other",
		BaseURL: "https://api.example.com/v1",
		APIKey:  "sk-other",
		APIType: "openai",
		Models:  []string{"m2"},
	})
	f, _ := newBailianUsageTestFetcher(t)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"cliAccessToken":"console-token"}`))
	}))
	defer tokenSrv.Close()
	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("api") {
		case bailianCodingPlanUsageAPI:
			_, _ = w.Write([]byte(`{"data":{"success":true,"DataV2":{"data":{"data":{"codingPlanInstanceInfos":[{"status":"VALID","codingPlanQuotaInfo":{"per5HourUsedQuota":208,"per5HourTotalQuota":6000,"perWeekUsedQuota":921,"perWeekTotalQuota":45000,"perBillMonthUsedQuota":22793,"perBillMonthTotalQuota":90000}}]}}}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"success":true,"DataV2":{"data":{"data":{"per5HourPercentage":0.1234,"per5HourResetTime":1700003600000,"per1WeekPercentage":0.5,"per1WeekResetTime":1700600000000}}}}}`))
		}
	}))
	defer consoleSrv.Close()
	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	srv.bailianUsage = f

	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/token-bailian/usage", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var usage providerUsageAPIResponse
	decodeProviderAPIResponse(t, resp, &usage)
	if usage.Provider != "token-bailian" || !usage.HasQuotaData || len(usage.Windows) != 2 ||
		usage.Windows[0].Key != "per5Hour" || usage.Windows[0].UsedPercent == nil || *usage.Windows[0].UsedPercent != 12.3 ||
		usage.Windows[1].Key != "per1Week" || usage.Windows[1].UsedPercent == nil || *usage.Windows[1].UsedPercent != 50 {
		t.Errorf("usage = %+v", usage)
	}

	resp = doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/coding-plan-bailian/usage", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("coding plan status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var codingUsage providerUsageAPIResponse
	decodeProviderAPIResponse(t, resp, &codingUsage)
	if codingUsage.Provider != "coding-plan-bailian" || !codingUsage.HasQuotaData || len(codingUsage.Windows) != 3 ||
		codingUsage.Windows[0].Key != "per1Month" || codingUsage.Windows[0].UsedPercent == nil || *codingUsage.Windows[0].UsedPercent != 25.3 ||
		codingUsage.Windows[1].Key != "per1Week" || codingUsage.Windows[1].UsedPercent == nil || *codingUsage.Windows[1].UsedPercent != 2 ||
		codingUsage.Windows[2].Key != "per5Hour" || codingUsage.Windows[2].UsedPercent == nil || *codingUsage.Windows[2].UsedPercent != 3.5 {
		t.Errorf("coding usage = %+v", codingUsage)
	}

	resp = doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/other/usage", "", "", "", "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-token-plan status = %d, want 400", resp.StatusCode)
	}
	readProviderAPIResponse(t, resp)

	resp = doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/missing/usage", "", "", "", "")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing status = %d, want 404", resp.StatusCode)
	}
	readProviderAPIResponse(t, resp)
}

func TestBailianUsageHandlerUsesCMDBSecretRef(t *testing.T) {
	provider := service.ProviderConfig{
		Name:    "token-bailian",
		BaseURL: service.BailianTokenPlanBaseURL,
		APIKey:  "sk-sp-test",
		APIType: "openai",
		Models:  []string{"m1"},
	}
	srv, ts := newProviderAPITestEnv(t, provider)
	// Configure the gateway-level CMDB ref after the env wrote its config.
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Gateway.BailianUsageSecretRef = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	f, _ := newBailianUsageTestFetcher(t)
	// The cached bl token would work only through the legacy path; the ref
	// must win and mint a fresh console token on every request.
	if err := os.WriteFile(filepath.Join(os.Getenv("BAILIAN_CONFIG_DIR"), "config.json"), []byte(`{"access_token":"stale-token"}`), 0600); err != nil {
		t.Fatal(err)
	}
	tokenCalls := 0
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls++
		if got := r.Header.Get("Authorization"); !strings.Contains(got, "Credential=CMDB-AK") {
			t.Errorf("token Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"cliAccessToken":"fresh-console-token"}`))
	}))
	defer tokenSrv.Close()
	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer fresh-console-token" {
			t.Errorf("console Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"data":{"success":true,"DataV2":{"data":{"data":{"per1MonthPercentage":0.42,"per1MonthResetTime":1701900000000}}}}}`))
	}))
	defer consoleSrv.Close()
	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	srv.bailianUsage = f
	var gotCI, gotName, gotFeature string
	resolveCalls := 0
	srv.SetBailianUsageSecretReader(func(_ context.Context, ciKey, name, feature string) (string, error) {
		resolveCalls++
		gotCI, gotName, gotFeature = ciKey, name, feature
		return "CMDB-AK,CMDB-SK", nil
	})

	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/token-bailian/usage", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	var usage providerUsageAPIResponse
	decodeProviderAPIResponse(t, resp, &usage)
	if usage.Provider != "token-bailian" || !usage.HasQuotaData || len(usage.Windows) != 1 ||
		usage.Windows[0].UsedPercent == nil || *usage.Windows[0].UsedPercent != 42 {
		t.Errorf("usage = %+v", usage)
	}
	if tokenCalls != 1 || resolveCalls != 1 {
		t.Errorf("token calls = %d, resolve calls = %d, want 1/1", tokenCalls, resolveCalls)
	}
	if gotCI != "service:aliyun-yitushenghua" || gotName != "aliyun_aksk" || gotFeature != bailianUsageSecretFeature {
		t.Errorf("resolved %s/%s feature=%s", gotCI, gotName, gotFeature)
	}
}

func TestBailianUsageHandlerProviderSecretRefOverridesGateway(t *testing.T) {
	providerA := service.ProviderConfig{
		Name:           "token-a",
		BaseURL:        service.BailianTokenPlanBaseURL,
		APIKey:         "sk-sp-a",
		APIType:        "openai",
		Models:         []string{"m1"},
		UsageSecretRef: "cmdb://service:aliyun-yitushenghua/aliyun_aksk_b",
	}
	providerB := service.ProviderConfig{
		Name:    "token-b",
		BaseURL: service.BailianTokenPlanBaseURL,
		APIKey:  "sk-sp-b",
		APIType: "openai",
		Models:  []string{"m2"},
	}
	srv, ts := newProviderAPITestEnv(t, providerA, providerB)
	cfg, err := service.LoadConfig(service.ConfigPath())
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Gateway.BailianUsageSecretRef = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	f, _ := newBailianUsageTestFetcher(t)
	var auths []string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"cliAccessToken":"fresh-console-token"}`))
	}))
	defer tokenSrv.Close()
	consoleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"success":true,"DataV2":{"data":{"data":{"per1MonthPercentage":0.5,"per1MonthResetTime":1701900000000}}}}}`))
	}))
	defer consoleSrv.Close()
	f.tokenURL = tokenSrv.URL
	f.consoleURL = consoleSrv.URL
	srv.bailianUsage = f
	var resolved []string
	srv.SetBailianUsageSecretReader(func(_ context.Context, ciKey, name, feature string) (string, error) {
		resolved = append(resolved, ciKey+"/"+name)
		if name == "aliyun_aksk_b" {
			return "CMDB-AK-B,CMDB-SK-B", nil
		}
		return "CMDB-AK,CMDB-SK", nil
	})

	// token-a carries its own usage_secret_ref: it must win over the gateway default.
	resp := doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/token-a/usage", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token-a status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	_ = readProviderAPIResponse(t, resp)
	// token-b has no own ref: it falls back to gateway.bailian_usage_secret_ref.
	resp = doProviderAPITestRequest(t, "GET", ts.URL+"/api/providers/token-b/usage", "", "", "", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token-b status = %d, want 200: %s", resp.StatusCode, readProviderAPIResponse(t, resp))
	}
	_ = readProviderAPIResponse(t, resp)
	want := []string{
		"service:aliyun-yitushenghua/aliyun_aksk_b",
		"service:aliyun-yitushenghua/aliyun_aksk",
	}
	if strings.Join(resolved, ",") != strings.Join(want, ",") {
		t.Errorf("resolved = %v, want %v", resolved, want)
	}
	if len(auths) != 2 ||
		!strings.Contains(auths[0], "Credential=CMDB-AK-B,") ||
		!strings.Contains(auths[1], "Credential=CMDB-AK,") {
		t.Errorf("token Authorization headers = %q, want token-a with CMDB-AK-B then token-b with CMDB-AK", auths)
	}
}
