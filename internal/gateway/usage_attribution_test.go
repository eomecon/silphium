package gateway

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

// attributionTestConfig builds two providers: a personal Bailian entry and a
// company gateway, both with account labels and their own default models.
func attributionTestConfig() *service.GatewayConfig {
	cfg := newProviderTestConfig(
		service.ProviderConfig{
			Name:         "personal-bailian",
			BaseURL:      "https://personal.example/v1",
			APIKey:       "pk",
			APIType:      "openai",
			Vendor:       "bailian",
			Account:      "personal",
			Models:       []string{"pa-model"},
			DefaultModel: "pa-model",
		},
		service.ProviderConfig{
			Name:         "company-gw",
			BaseURL:      "https://company.example/v1",
			APIKey:       "ck",
			APIType:      "openai",
			Vendor:       "generic",
			Account:      "company",
			Models:       []string{"ca-model", "cb-model"},
			DefaultModel: "cb-model",
		},
	)
	cfg.DefaultModel = "personal-bailian/pa-model"
	cfg.Auth = "device"
	return cfg
}

// chatCompletionClient answers every upstream call with a JSON completion
// carrying usage, remembering which upstream host and model were called.
func chatCompletionClient(t *testing.T, calls *[]attributedCall, mu *sync.Mutex) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		*calls = append(*calls, attributedCall{Host: r.URL.Host, Path: r.URL.Path, Model: stringField(body, "model")})
		mu.Unlock()
		h := make(http.Header)
		h.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     h,
			Body:       io.NopCloser(strings.NewReader(`{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_tokens_details":{"cached_tokens":60}}}`)),
			Request:    r,
		}, nil
	})}
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

type attributedCall struct {
	Host  string
	Path  string
	Model string
}

func newBoundTokenServer(t *testing.T, cfg *service.GatewayConfig) (*Server, *fakeUsageStore, string, func(name, provider string) string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tokens.json")
	srv := NewServer(cfg)
	srv.tokens = newTokenStore(path)
	us := &fakeUsageStore{}
	if err := srv.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore: %v", err)
	}
	issue := func(name, provider string) string {
		raw, rec, err := srv.tokens.Issue(name)
		if err != nil {
			t.Fatalf("Issue(%s): %v", name, err)
		}
		if provider != "" {
			if _, err := BindTokenProvider(path, rec.ID, provider); err != nil {
				t.Fatalf("BindTokenProvider(%s): %v", name, err)
			}
		}
		return raw
	}
	return srv, us, path, issue
}

func proxyChatRequest(srv *Server, token, model string, headers map[string]string) *httptest.ResponseRecorder {
	body := `{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.RemoteAddr = "10.0.0.5:4321"
	req.Host = "10.0.0.5:20188"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	srv.guard(srv.routes()).ServeHTTP(w, req)
	return w
}

func TestProxyAttributesUsageToDeviceTokenAndBoundProvider(t *testing.T) {
	prevLocal := time.Local
	time.Local = time.UTC
	defer func() { time.Local = prevLocal }()

	srv, us, path, issue := newBoundTokenServer(t, attributionTestConfig())
	home := issue("家里 Mac", "personal-bailian")
	office := issue("办公室 Mac", "company-gw")
	unbound := issue("临时脚本", "")
	var calls []attributedCall
	var mu sync.Mutex
	srv.client = chatCompletionClient(t, &calls, &mu)

	// 1. Home device: virtual model → bound personal provider default model.
	if w := proxyChatRequest(srv, home, "silphium", nil); w.Code != http.StatusOK {
		t.Fatalf("home request status = %d body=%s", w.Code, w.Body.String())
	}
	// 2. Office device: virtual model → bound company provider default model.
	if w := proxyChatRequest(srv, office, "silphium", nil); w.Code != http.StatusOK {
		t.Fatalf("office request status = %d body=%s", w.Code, w.Body.String())
	}
	// 3. Office device explicit model overrides the binding.
	if w := proxyChatRequest(srv, office, "personal-bailian/pa-model", nil); w.Code != http.StatusOK {
		t.Fatalf("explicit request status = %d body=%s", w.Code, w.Body.String())
	}
	// 4. Unbound token: virtual model → gateway default_model.
	if w := proxyChatRequest(srv, unbound, "silphium", nil); w.Code != http.StatusOK {
		t.Fatalf("unbound request status = %d body=%s", w.Code, w.Body.String())
	}
	// 5. Feature header is honoured; unknown values fall back to chat.
	if w := proxyChatRequest(srv, home, "silphium", map[string]string{"X-Silphium-Feature": "report"}); w.Code != http.StatusOK {
		t.Fatalf("report request status = %d body=%s", w.Code, w.Body.String())
	}
	if w := proxyChatRequest(srv, home, "silphium", map[string]string{"X-Silphium-Feature": "bogus"}); w.Code != http.StatusOK {
		t.Fatalf("bogus feature request status = %d body=%s", w.Code, w.Body.String())
	}

	wantCalls := []attributedCall{
		{Host: "personal.example", Model: "pa-model"},
		{Host: "company.example", Model: "cb-model"},
		{Host: "personal.example", Model: "pa-model"},
		{Host: "personal.example", Model: "pa-model"},
		{Host: "personal.example", Model: "pa-model"},
		{Host: "personal.example", Model: "pa-model"},
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("upstream calls = %+v, want %d", calls, len(wantCalls))
	}
	for i, want := range wantCalls {
		if calls[i].Host != want.Host || calls[i].Model != want.Model {
			t.Errorf("call %d = %+v, want %+v", i, calls[i], want)
		}
	}

	rows := us.snapshotRows()
	if len(rows) != 6 {
		t.Fatalf("usage rows = %d, want 6: %+v", len(rows), rows)
	}
	type want struct {
		caller, feature, provider, account, vendor, model string
	}
	wants := []want{
		{"家里 Mac", "chat", "personal-bailian", "personal", "bailian", "pa-model"},
		{"办公室 Mac", "chat", "company-gw", "company", "generic", "cb-model"},
		{"办公室 Mac", "chat", "personal-bailian", "personal", "bailian", "pa-model"},
		{"临时脚本", "chat", "personal-bailian", "personal", "bailian", "pa-model"},
		{"家里 Mac", "report", "personal-bailian", "personal", "bailian", "pa-model"},
		{"家里 Mac", "chat", "personal-bailian", "personal", "bailian", "pa-model"},
	}
	for i, w := range wants {
		row := rows[i]
		if row.Caller != w.caller || row.Feature != w.feature || row.Provider != w.provider ||
			row.Account != w.account || row.Vendor != w.vendor || row.Model != w.model {
			t.Errorf("row %d = {caller:%q feature:%q provider:%q account:%q vendor:%q model:%q}, want %+v",
				i, row.Caller, row.Feature, row.Provider, row.Account, row.Vendor, row.Model, w)
		}
		if row.PromptTokens != 100 || row.CompletionTokens != 20 || row.TotalTokens != 120 || row.CachedTokens != 60 {
			t.Errorf("row %d tokens = %+v", i, row)
		}
	}

	// Rename changes the next row's caller without touching the hash.
	if _, err := RenameToken(path, "办公室", "办公室 Mac（改名）"); err == nil {
		t.Fatal("ambiguous prefix rename should fail")
	}
	if w := proxyChatRequest(srv, office, "silphium", nil); w.Code != http.StatusOK {
		t.Fatalf("after rename request status = %d", w.Code)
	}
	rows = us.snapshotRows()
	if got := rows[len(rows)-1].Caller; got != "办公室 Mac" {
		t.Fatalf("caller after ambiguous rename = %q, want unchanged", got)
	}
}

func TestBoundProviderUnavailableIsAnErrorNotAFallback(t *testing.T) {
	srv, us, path, issue := newBoundTokenServer(t, attributionTestConfig())
	ghost := issue("幽灵设备", "")
	if _, err := BindTokenProvider(path, ghostID(srv, ghost), "vanished-provider"); err != nil {
		t.Fatalf("BindTokenProvider: %v", err)
	}
	var calls []attributedCall
	var mu sync.Mutex
	srv.client = chatCompletionClient(t, &calls, &mu)

	w := proxyChatRequest(srv, ghost, "silphium", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "bound provider") {
		t.Fatalf("body = %q, want mention of bound provider", w.Body.String())
	}
	if len(calls) != 0 {
		t.Fatalf("upstream was called %d times, want 0", len(calls))
	}
	if rows := us.snapshotRows(); len(rows) != 0 {
		t.Fatalf("usage rows = %+v, want none", rows)
	}

	// A bound provider that is disabled fails the same way.
	cfg := attributionTestConfig()
	cfg.Providers[1].Disabled = true
	disabledSrv, _, path2, issue2 := newBoundTokenServer(t, cfg)
	office := issue2("办公室 Mac", "")
	if _, err := BindTokenProvider(path2, ghostID(disabledSrv, office), "company-gw"); err != nil {
		t.Fatalf("BindTokenProvider: %v", err)
	}
	w = proxyChatRequest(disabledSrv, office, "silphium", nil)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "disabled") {
		t.Fatalf("disabled bound provider status = %d body=%s", w.Code, w.Body.String())
	}
}

// ghostID returns the id of the token whose raw value is raw.
func ghostID(srv *Server, raw string) string {
	rec, ok := srv.tokens.Identify(raw)
	if !ok {
		panic("token not found")
	}
	return rec.ID
}

func TestBuildFeatureCompleterCarriesAttribution(t *testing.T) {
	srv, us, _, _ := newBoundTokenServer(t, attributionTestConfig())
	client, model := srv.BuildFeatureCompleter(FeatureReport, "company-gw/cb-model", time.Second)
	if client == nil || model != "cb-model" {
		t.Fatalf("BuildFeatureCompleter = %v, %q", client, model)
	}
	fc, ok := client.(featureCompleter)
	if !ok {
		t.Fatalf("client type = %T, want featureCompleter", client)
	}
	if fc.feature != FeatureReport || fc.provider != "company-gw" || fc.account != "company" || fc.vendor != "generic" || fc.model != "cb-model" {
		t.Fatalf("completer attribution = %+v", fc)
	}

	// Triage keeps its feature through the old entry point.
	triage, _ := srv.BuildCompleter("personal-bailian/pa-model", time.Second)
	tc, ok := triage.(featureCompleter)
	if !ok || tc.feature != FeatureTriage || tc.account != "personal" || tc.vendor != "bailian" {
		t.Fatalf("BuildCompleter attribution = %+v", triage)
	}

	// A successful Complete with usage records one attributed row.
	wrapped := featureCompleter{
		s: srv, inner: stubCompleter{reply: llm.Reply{Text: "ok", Usage: llm.Usage{
			PromptTokens: 2000, CompletionTokens: 300, TotalTokens: 2300, CachedTokens: 500, CacheWriteTokens: 40,
		}}},
		feature: FeatureTriage, provider: "company-gw", account: "company", vendor: "generic", model: "cb-model",
	}
	if _, err := wrapped.Complete(context.Background(), llm.Request{Messages: []llm.Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	rows := us.snapshotRows()
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Caller != "local" || row.Feature != "triage" || row.Provider != "company-gw" || row.Account != "company" ||
		row.Vendor != "generic" || row.Model != "cb-model" || row.Endpoint != "background/triage" {
		t.Fatalf("row = %+v", row)
	}
	if row.PromptTokens != 2000 || row.CompletionTokens != 300 || row.TotalTokens != 2300 || row.CachedTokens != 500 || row.CacheWriteTokens != 40 {
		t.Fatalf("row tokens = %+v", row)
	}

	// Errors and empty usage record nothing.
	failing := wrapped
	failing.inner = stubCompleter{reply: llm.Reply{Code: llm.CodeBadResponse, Message: "bad"}}
	if _, err := failing.Complete(context.Background(), llm.Request{}); err != nil {
		t.Fatalf("failing Complete: %v", err)
	}
	empty := wrapped
	empty.inner = stubCompleter{reply: llm.Reply{Text: "ok"}}
	if _, err := empty.Complete(context.Background(), llm.Request{}); err != nil {
		t.Fatalf("empty Complete: %v", err)
	}
	if rows := us.snapshotRows(); len(rows) != 1 {
		t.Fatalf("rows after failing/empty calls = %d, want 1", len(rows))
	}
}

type stubCompleter struct {
	reply llm.Reply
	err   error
}

func (s stubCompleter) Complete(context.Context, llm.Request) (llm.Reply, error) {
	return s.reply, s.err
}

func sampleUsageAggregates() []store.GatewayUsageAggregate {
	return []store.GatewayUsageAggregate{
		{Day: "2027-01-01", Account: "personal", Provider: "token-bailian", Vendor: "bailian", Model: "deepseek-v4.1-flash-1214", Caller: "家里 Mac", Feature: "chat", Requests: 90, PromptTokens: 8000, CompletionTokens: 1000, TotalTokens: 9000, CachedTokens: 3000},
		{Day: "2027-01-02", Account: "personal", Provider: "token-bailian", Vendor: "bailian", Model: "deepseek-v4.1-flash-1214", Caller: "办公室 Mac", Feature: "chat", Requests: 5, PromptTokens: 300, CompletionTokens: 100, TotalTokens: 400},
		{Day: "2027-01-02", Account: "company", Provider: "ha-gateway", Vendor: "generic", Model: "qwen/deepseek-v4.1-flash", Caller: "local", Feature: "triage", Requests: 4, PromptTokens: 500, CompletionTokens: 100, TotalTokens: 600},
		{Day: "2027-01-02", Account: "", Provider: "", Vendor: "bailian", Model: "deepseek-v4.1-flash-1214", Caller: "", Feature: "", Requests: 1, PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		// Same dimensions on another day merge into one report row.
		{Day: "2027-01-03", Account: "personal", Provider: "token-bailian", Vendor: "bailian", Model: "deepseek-v4.1-flash-1214", Caller: "家里 Mac", Feature: "chat", Requests: 10, PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000},
	}
}

func TestBuildUsageReportAggregatesAndConcludes(t *testing.T) {
	now := time.Date(2027, 1, 31, 12, 0, 0, 0, time.UTC)
	report := buildUsageReport("2027-01", sampleUsageAggregates(), now)

	if report.Month != "2027-01" || !report.GeneratedAt.Equal(now) {
		t.Fatalf("report header = %q %v", report.Month, report.GeneratedAt)
	}
	if report.Totals.Requests != 110 || report.Totals.PromptTokens != 9710 || report.Totals.CompletionTokens != 1305 || report.Totals.TotalTokens != 11015 {
		t.Fatalf("totals = %+v", report.Totals)
	}
	if len(report.Rows) != 4 {
		t.Fatalf("rows = %d, want 4 (home merged across days): %+v", len(report.Rows), report.Rows)
	}
	// Rows come in account order personal → company → unlabeled, biggest first.
	if report.Rows[0].Account != "personal" || report.Rows[0].Caller != "家里 Mac" || report.Rows[0].Requests != 100 || report.Rows[0].TotalTokens != 10000 {
		t.Fatalf("row 0 = %+v", report.Rows[0])
	}
	if report.Rows[1].Account != "personal" || report.Rows[1].Caller != "办公室 Mac" {
		t.Fatalf("row 1 = %+v", report.Rows[1])
	}
	if report.Rows[2].Account != "company" || report.Rows[2].Feature != "triage" || report.Rows[2].Caller != "local" {
		t.Fatalf("row 2 = %+v", report.Rows[2])
	}
	if report.Rows[3].Account != "" {
		t.Fatalf("row 3 = %+v", report.Rows[3])
	}

	if len(report.Accounts) != 3 {
		t.Fatalf("accounts = %+v, want personal/company/unlabeled", report.Accounts)
	}
	personal, company, unlabeled := report.Accounts[0], report.Accounts[1], report.Accounts[2]
	if personal.Label != "个人账号" || personal.TotalTokens != 10400 || personal.Share != 0.944 {
		t.Fatalf("personal = %+v", personal)
	}
	if company.Label != "公司账号" || company.TotalTokens != 600 || company.Share != 0.054 {
		t.Fatalf("company = %+v", company)
	}
	if unlabeled.Label != "未标注" || unlabeled.TotalTokens != 15 || unlabeled.Share != 0.001 {
		t.Fatalf("unlabeled = %+v", unlabeled)
	}
	wantConclusion := "个人账号占全部 tokens 的 94.4%；公司账号占 5.4%，去向：研判 100.0%。未标注占全部 tokens 的 0.1%（0.17.0 之前的历史记录，无来源字段）。"
	if report.Conclusion != wantConclusion {
		t.Fatalf("conclusion = %q, want %q", report.Conclusion, wantConclusion)
	}
}

func TestUsageConclusionEmptyMonth(t *testing.T) {
	report := buildUsageReport("2027-02", nil, time.Now())
	if report.Conclusion != "本月暂无用量记录。" {
		t.Fatalf("conclusion = %q", report.Conclusion)
	}
	if len(report.Rows) != 0 || len(report.Accounts) != 3 || report.Totals.TotalTokens != 0 {
		t.Fatalf("empty report = %+v", report)
	}
	for _, acc := range report.Accounts {
		if acc.Share != 0 {
			t.Fatalf("empty share = %+v", acc)
		}
	}
}

func TestRenderUsageExport(t *testing.T) {
	report := buildUsageReport("2027-01", sampleUsageAggregates(), time.Date(2027, 1, 31, 12, 0, 0, 0, time.UTC))
	report.Timezone = "Asia/Shanghai"

	csvBytes := renderUsageCSV(report)
	if !strings.HasPrefix(string(csvBytes), "\xef\xbb\xbf") {
		t.Fatal("CSV should start with UTF-8 BOM")
	}
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(csvBytes), "\xef\xbb\xbf"))).ReadAll()
	if err != nil {
		t.Fatalf("CSV parse: %v", err)
	}
	wantHeader := []string{"月份", "账号", "账号标签", "来源", "功能", "厂商", "模型", "供应商", "请求数", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "cache_write_tokens"}
	if len(records) != 1+len(report.Rows) {
		t.Fatalf("CSV lines = %d, want %d", len(records), 1+len(report.Rows))
	}
	for i, col := range wantHeader {
		if records[0][i] != col {
			t.Fatalf("CSV header[%d] = %q, want %q", i, records[0][i], col)
		}
	}
	first := records[1]
	if first[0] != "2027-01" || first[1] != "personal" || first[2] != "个人账号" || first[3] != "家里 Mac" || first[4] != "对话" ||
		first[5] != "token-bailian" || first[6] != "deepseek-v4.1-flash-1214" || first[8] != "100" || first[11] != "10000" {
		t.Fatalf("CSV first row = %v", first)
	}

	md := renderUsageMarkdown(report)
	for _, piece := range []string{
		"# Silphium 月度用量报表 — 2027-01",
		"## 账号汇总",
		"| 个人账号 | 105 | 9200 | 1200 | 10400 | 94.4% |",
		"| 公司账号 | 4 | 500 | 100 | 600 | 5.4% |",
		"| 未标注 | 1 | 10 | 5 | 15 | 0.1% |",
		"个人账号占全部 tokens 的 94.4%；公司账号占 5.4%，去向：研判 100.0%。",
		"| 个人账号 | 家里 Mac | 对话 | token-bailian | deepseek-v4.1-flash-1214 | 100 | 8900 | 1100 | 10000 | 3000 |",
		"| 公司账号 | 本机 | 研判 | ha-gateway | qwen/deepseek-v4.1-flash | 4 | 500 | 100 | 600 | 0 |",
		"## 脚注",
		"0.17.0 之前写入的记录没有来源字段，归入「未标注」",
	} {
		if !strings.Contains(md, piece) {
			t.Errorf("markdown missing %q\n%s", piece, md)
		}
	}
}

func TestParseUsageMonth(t *testing.T) {
	now := time.Date(2027, 1, 15, 8, 0, 0, 0, time.Local)
	month, start, end, err := parseUsageMonth("", now)
	if err != nil || month != "2027-01" || start.Day() != 1 || start.Hour() != 0 || end.Month() != 2 || end.Day() != 1 {
		t.Fatalf("empty month = %q %v %v %v", month, start, end, err)
	}
	month, start, end, err = parseUsageMonth("2026-12", now)
	if err != nil || month != "2026-12" || start.Month() != time.December || end.Year() != 2027 || end.Month() != time.January {
		t.Fatalf("explicit month = %q %v %v %v", month, start, end, err)
	}
	for _, bad := range []string{"2027-13", "2027-1", "2027-00", "abc", "2027-01-01"} {
		if _, _, _, err := parseUsageMonth(bad, now); err == nil {
			t.Errorf("parseUsageMonth(%q) = nil error, want error", bad)
		}
	}
}

// fakeRollupUsageStore adds the rollup/report half to fakeUsageStore.
type fakeRollupUsageStore struct {
	fakeUsageStore
	rollupCalls []time.Time
	month       []store.GatewayUsageAggregate
	monthStart  time.Time
	monthEnd    time.Time
}

func (f *fakeRollupUsageStore) RollupGatewayUsage(_ context.Context, cutoff time.Time) (int, error) {
	f.rollupCalls = append(f.rollupCalls, cutoff)
	return 0, nil
}

func (f *fakeRollupUsageStore) GatewayUsageMonth(_ context.Context, start, end time.Time) ([]store.GatewayUsageAggregate, error) {
	f.monthStart, f.monthEnd = start, end
	return f.month, nil
}

func TestUsageReportAndExportEndpoints(t *testing.T) {
	srv := NewServer(attributionTestConfig())
	us := &fakeRollupUsageStore{month: sampleUsageAggregates()}
	if err := srv.SetUsageStore(context.Background(), us); err != nil {
		t.Fatalf("SetUsageStore: %v", err)
	}
	if len(us.rollupCalls) != 1 {
		t.Fatalf("SetUsageStore rollup calls = %d, want 1", len(us.rollupCalls))
	}
	h := srv.guard(srv.routes())
	localGet := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = "127.0.0.1:5555"
		req.Host = "127.0.0.1:20188"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// JSON report for an explicit month.
	rec := localGet("/api/usage/report?month=2027-01")
	if rec.Code != http.StatusOK {
		t.Fatalf("report status = %d body=%s", rec.Code, rec.Body.String())
	}
	var report usageReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.Month != "2027-01" || report.Totals.TotalTokens != 11015 || len(report.Rows) != 4 {
		t.Fatalf("report = %+v", report)
	}
	if us.monthStart.Format("2006-01-02") != "2027-01-01" || us.monthEnd.Format("2006-01-02") != "2027-02-01" {
		t.Fatalf("store month bounds = %v..%v", us.monthStart, us.monthEnd)
	}

	// Default month = current month.
	rec = localGet("/api/usage/report")
	if rec.Code != http.StatusOK {
		t.Fatalf("default report status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"month":"`+time.Now().In(time.Local).Format("2006-01")+`"`) {
		t.Fatalf("default month body = %s", rec.Body.String())
	}

	// Invalid month → 400.
	rec = localGet("/api/usage/report?month=2027-13")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad month status = %d body=%s", rec.Code, rec.Body.String())
	}

	// CSV export → attachment.
	rec = localGet("/api/usage/export?month=2027-01&format=csv")
	if rec.Code != http.StatusOK {
		t.Fatalf("csv export status = %d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
		t.Fatalf("csv content-type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="silphium-usage-2027-01.csv"` {
		t.Fatalf("csv disposition = %q", cd)
	}
	if !strings.Contains(rec.Body.String(), "账号标签") || !strings.Contains(rec.Body.String(), "家里 Mac") {
		t.Fatalf("csv body = %s", rec.Body.String())
	}

	// Markdown export (default format).
	rec = localGet("/api/usage/export?month=2027-01")
	if rec.Code != http.StatusOK {
		t.Fatalf("md export status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("md content-type = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); cd != `attachment; filename="silphium-usage-2027-01.md"` {
		t.Fatalf("md disposition = %q", cd)
	}
	if !strings.Contains(rec.Body.String(), "## 结论") {
		t.Fatalf("md body = %s", rec.Body.String())
	}

	// Unknown format → 400.
	rec = localGet("/api/usage/export?month=2027-01&format=pdf")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad format status = %d", rec.Code)
	}

	// No usage store → 503.
	empty := NewServer(attributionTestConfig())
	ereq := httptest.NewRequest("GET", "/api/usage/report", nil)
	ereq.RemoteAddr = "127.0.0.1:5555"
	ereq.Host = "127.0.0.1:20188"
	rec = httptest.NewRecorder()
	empty.guard(empty.routes()).ServeHTTP(rec, ereq)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no-store report status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTokenRenameBindAndCallerFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	ts := newTokenStore(path)
	raw, rec, err := ts.Issue("设备")
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	got, ok := ts.Identify(raw)
	if !ok || got.Name != "设备" || got.DefaultProvider != "" || got.Caller() != "设备" {
		t.Fatalf("Identify = %+v ok=%v", got, ok)
	}
	if _, err := BindTokenProvider(path, rec.ID[:3], "personal-bailian"); err != nil {
		t.Fatalf("BindTokenProvider: %v", err)
	}
	got, ok = ts.Identify(raw)
	if !ok || got.DefaultProvider != "personal-bailian" {
		t.Fatalf("after bind Identify = %+v ok=%v", got, ok)
	}
	renamed, err := RenameToken(path, rec.ID, "家里 Mac")
	if err != nil || renamed.Name != "家里 Mac" || renamed.DefaultProvider != "personal-bailian" {
		t.Fatalf("RenameToken = %+v err=%v", renamed, err)
	}
	got, _ = ts.Identify(raw)
	if got.Caller() != "家里 Mac" || got.DefaultProvider != "personal-bailian" {
		t.Fatalf("after rename Identify = %+v", got)
	}
	if _, err := RenameToken(path, "zzzz", "x"); err == nil {
		t.Fatal("RenameToken on unknown id should fail")
	}
	if _, err := BindTokenProvider(path, "zzzz", "x"); err == nil {
		t.Fatal("BindTokenProvider on unknown id should fail")
	}
	cleared, err := BindTokenProvider(path, rec.ID, "")
	if err != nil || cleared.DefaultProvider != "" {
		t.Fatalf("clear binding = %+v err=%v", cleared, err)
	}
	if !ts.Valid(raw) {
		t.Fatal("token should remain valid through rename/bind")
	}
	if (TokenRecord{ID: "ab12"}).Caller() != "token-ab12" || (TokenRecord{}).Caller() != "token" {
		t.Fatal("Caller fallback mismatch")
	}
}
