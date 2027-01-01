package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/service"
)

const (
	bailianOpenAPITokenURL         = "https://modelstudio.cn-beijing.aliyuncs.com/modelstudio/cli/generateAccessToken"
	bailianConsoleGatewayURL       = "https://bailian-cs.console.aliyun.com/cli/api.json"
	bailianOpenAPIAction           = "GenerateCLIAccessToken"
	bailianOpenAPIVersion          = "2026-02-10"
	bailianTokenPlanUsageAPI       = "zeldaHttp.apikeyMgr./tokenplan/personal/api/v2/usage"
	bailianCodingPlanUsageAPI      = "zeldaEasy.broadscope-bailian.codingPlan.queryCodingPlanInstanceInfoV2"
	bailianCodingPlanCommodityCode = "sfm_codingplan_public_cn"
	bailianConsoleRegion           = "cn-beijing"
	bailianUsageTimeout            = 20 * time.Second
	maxBailianResponseBytes        = 1 << 20
	// bailianUsageSecretFeature names the gateway feature in CMDB secret_used
	// audit events (target "gateway:bailian_usage").
	bailianUsageSecretFeature = "bailian_usage"
)

var (
	bailianWindowFieldPattern = regexp.MustCompile(`^per(\d+)(Hour|Day|Week|Month)(Percentage|ResetTime)$`)
	bailianUnitHours          = map[string]int{"Hour": 1, "Day": 24, "Week": 168, "Month": 720}
)

type usageWindow struct {
	Key         string   `json:"key"`
	Count       int      `json:"count"`
	Unit        string   `json:"unit"`
	UsedPercent *float64 `json:"used_percent,omitempty"`
	ResetAt     int64    `json:"reset_at,omitempty"`
}

type providerUsageAPIResponse struct {
	Provider     string        `json:"provider"`
	HasQuotaData bool          `json:"has_quota_data"`
	Windows      []usageWindow `json:"windows"`
	CheckedAt    int64         `json:"checked_at"`
}

type bailianUsageKind string

const (
	bailianUsageKindTokenPlan  bailianUsageKind = "token_plan"
	bailianUsageKindCodingPlan bailianUsageKind = "coding_plan"
)

func bailianUsageKindForProvider(provider service.ProviderConfig) bailianUsageKind {
	p := provider.Normalized()
	if service.IsBailianCodingPlanProvider(p) {
		return bailianUsageKindCodingPlan
	}
	if service.IsBailianTokenPlanProvider(p) {
		return bailianUsageKindTokenPlan
	}
	return ""
}

type bailianUsageFetcher struct {
	client     *http.Client
	tokenURL   string
	consoleURL string
	now        func() time.Time
	// secretRef is the effective cmdb://<ci-key>/<name> reference for one
	// query: the provider's own usage_secret_ref when set, otherwise
	// gateway.bailian_usage_secret_ref. When non-empty, the AK/SK sealed there
	// is the only credential source: each query resolves it through
	// resolveSecret and mints a fresh console token via GenerateCLIAccessToken,
	// so no cached bl / OAuth token can expire.
	secretRef     string
	resolveSecret func(ctx context.Context, ciKey, name, feature string) (string, error)
}

func newBailianUsageFetcher() *bailianUsageFetcher {
	return &bailianUsageFetcher{
		client:     &http.Client{Timeout: bailianUsageTimeout},
		tokenURL:   bailianOpenAPITokenURL,
		consoleURL: bailianConsoleGatewayURL,
		now:        time.Now,
	}
}

func (f *bailianUsageFetcher) currentTime() time.Time {
	if f != nil && f.now != nil {
		return f.now()
	}
	return time.Now()
}

func (f *bailianUsageFetcher) httpClient() *http.Client {
	if f != nil && f.client != nil {
		return f.client
	}
	return &http.Client{Timeout: bailianUsageTimeout}
}

func (f *bailianUsageFetcher) fetch(ctx context.Context, provider service.ProviderConfig) (*providerUsageAPIResponse, error) {
	kind := bailianUsageKindForProvider(provider)
	if kind == "" {
		return nil, errors.New("用量查询仅支持百炼 Token Plan / Coding Plan 厂商")
	}
	creds, err := f.loadCredentials(ctx)
	if err != nil {
		return nil, err
	}
	token := creds.accessToken
	if token == "" {
		token, err = f.generateAccessToken(ctx, creds)
		if err != nil {
			return nil, err
		}
	}
	data, err := f.callConsoleUsage(ctx, token, kind)
	if err != nil {
		var consoleErr *bailianConsoleError
		if errors.As(err, &consoleErr) && consoleErr.notLoggedIn() &&
			creds.accessToken != "" && creds.accessKeyID != "" && creds.accessKeySecret != "" {
			token, tokenErr := f.generateAccessToken(ctx, creds)
			if tokenErr != nil {
				return nil, tokenErr
			}
			data, err = f.callConsoleUsage(ctx, token, kind)
		}
		if err != nil {
			return nil, err
		}
	}
	return buildProviderUsage(provider.Name, kind, data, f.currentTime()), nil
}

// loadCredentials picks the credential source for one usage query. A
// configured CMDB secret ref wins over everything else (env, ~/.bailian,
// ~/.aliyun); without one the legacy lookup order is unchanged.
func (f *bailianUsageFetcher) loadCredentials(ctx context.Context) (bailianCredentials, error) {
	ref := strings.TrimSpace(f.secretRef)
	if ref == "" {
		return loadBailianCredentials()
	}
	return f.credentialsFromSecretRef(ctx, ref)
}

func (f *bailianUsageFetcher) credentialsFromSecretRef(ctx context.Context, ref string) (bailianCredentials, error) {
	ciKey, name, ok := cmdb.ParseSecretRef(ref)
	if !ok {
		return bailianCredentials{}, errors.New("百炼用量密钥引用无效：需要 cmdb://<ci-key>/<name>")
	}
	if f.resolveSecret == nil {
		return bailianCredentials{}, errors.New("已配置百炼用量密钥引用，但 gateway 未启用 CMDB 密钥解析")
	}
	value, err := f.resolveSecret(ctx, ciKey, name, bailianUsageSecretFeature)
	if err != nil {
		return bailianCredentials{}, fmt.Errorf("读取百炼用量密钥 %s/%s 失败：%w", ciKey, name, err)
	}
	accessKeyID, accessKeySecret, err := parseAliyunAccessKeyPair(value)
	if err != nil {
		return bailianCredentials{}, fmt.Errorf("百炼用量密钥 %s/%s 格式无效：%w", ciKey, name, err)
	}
	// accessToken is deliberately empty: fetch always calls
	// generateAccessToken, so the console token is fresh on every query.
	return bailianCredentials{accessKeyID: accessKeyID, accessKeySecret: accessKeySecret}, nil
}

// parseAliyunAccessKeyPair extracts an AccessKey ID / secret pair from a
// sealed secret value. Accepted shapes: "AccessKeyId,AccessKeySecret" (the
// format stored in cmdb_secret), two values separated by whitespace/newline,
// or a JSON object with access_key_id / access_key_secret (also the PascalCase
// AccessKeyId / AccessKeySecret spellings). Errors never echo the value.
func parseAliyunAccessKeyPair(value string) (string, string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", "", errors.New("密钥值为空")
	}
	if strings.HasPrefix(trimmed, "{") {
		var doc struct {
			AccessKeyID          string `json:"access_key_id"`
			AccessKeySecret      string `json:"access_key_secret"`
			AccessKeyIDCamel     string `json:"AccessKeyId"`
			AccessKeySecretCamel string `json:"AccessKeySecret"`
		}
		if err := json.Unmarshal([]byte(trimmed), &doc); err != nil {
			return "", "", errors.New("JSON 解析失败")
		}
		id := strings.TrimSpace(doc.AccessKeyID)
		if id == "" {
			id = strings.TrimSpace(doc.AccessKeyIDCamel)
		}
		secret := strings.TrimSpace(doc.AccessKeySecret)
		if secret == "" {
			secret = strings.TrimSpace(doc.AccessKeySecretCamel)
		}
		if id == "" || secret == "" {
			return "", "", errors.New("JSON 缺少 access_key_id / access_key_secret")
		}
		return id, secret, nil
	}
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		switch r {
		case ',', ' ', '\t', '\r', '\n':
			return true
		}
		return false
	})
	if len(fields) != 2 {
		return "", "", errors.New(`需要 "AccessKeyId,AccessKeySecret" 两段`)
	}
	return fields[0], fields[1], nil
}

type bailianCredentials struct {
	accessKeyID     string
	accessKeySecret string
	securityToken   string
	accessToken     string
}

func loadBailianCredentials() (bailianCredentials, error) {
	var creds bailianCredentials
	creds.accessKeyID = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_ID"))
	creds.accessKeySecret = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_ACCESS_KEY_SECRET"))
	creds.securityToken = strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_SECURITY_TOKEN"))

	loadBailianCLIConfig(&creds)
	if creds.accessKeyID == "" || creds.accessKeySecret == "" {
		loadAliyunCLIProfile(&creds)
	}
	if creds.accessToken == "" && (creds.accessKeyID == "" || creds.accessKeySecret == "") {
		return creds, errors.New("未配置百炼用量凭据：请在 ~/.silphium/config.toml 的 [gateway] 写 bailian_usage_secret_ref = \"cmdb://<ci-key>/<name>\"（或为该厂商写 usage_secret_ref）指向 CMDB 封存的 AK/SK；也可临时用 ALIBABA_CLOUD_ACCESS_KEY_ID / ALIBABA_CLOUD_ACCESS_KEY_SECRET，或运行 bl auth login --oauth")
	}
	return creds, nil
}

func loadBailianCLIConfig(creds *bailianCredentials) {
	dir := strings.TrimSpace(os.Getenv("BAILIAN_CONFIG_DIR"))
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		dir = filepath.Join(home, ".bailian")
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		return
	}
	var cfg struct {
		AccessToken      string `json:"access_token"`
		AccessTokenCamel string `json:"accessToken"`
		AccessKeyID      string `json:"access_key_id"`
		AccessKeySecret  string `json:"access_key_secret"`
		SecurityToken    string `json:"security_token"`
		ConsoleSite      string `json:"console_site"`
		ConsoleRegion    string `json:"console_region"`
		AliyunOAuth      *struct {
			ConsoleGateway string `json:"console_gateway"`
			ConsoleRegion  string `json:"console_region"`
			SessionRef     string `json:"session_ref"`
		} `json:"aliyun_oauth"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return
	}
	if creds.accessToken == "" {
		creds.accessToken = strings.TrimSpace(cfg.AccessToken)
		if creds.accessToken == "" {
			creds.accessToken = strings.TrimSpace(cfg.AccessTokenCamel)
		}
	}
	if creds.accessToken == "" && cfg.AliyunOAuth != nil {
		// bl ≥ 2.33 (`bl auth login --oauth`) keeps the console session in
		// oauth/<session_ref>.json instead of a top-level access_token.
		region := strings.TrimSpace(cfg.AliyunOAuth.ConsoleRegion)
		if region == "" {
			region = strings.TrimSpace(cfg.ConsoleRegion)
		}
		creds.accessToken = loadBailianOAuthConsoleToken(dir, cfg.AliyunOAuth.SessionRef,
			region, strings.TrimSpace(cfg.ConsoleSite), strings.TrimSpace(cfg.AliyunOAuth.ConsoleGateway))
	}
	if creds.accessKeyID == "" {
		creds.accessKeyID = strings.TrimSpace(cfg.AccessKeyID)
	}
	if creds.accessKeySecret == "" {
		creds.accessKeySecret = strings.TrimSpace(cfg.AccessKeySecret)
	}
	if creds.securityToken == "" {
		creds.securityToken = strings.TrimSpace(cfg.SecurityToken)
	}
}

// loadBailianOAuthConsoleToken reads the console token cached by `bl auth
// login --oauth` (bl ≥ 2.33): <dir>/oauth/<session_ref>.json →
// session.consoleTokens["[region,site,null,gateway]"].token. It only reads the
// file; refreshing an expired OAuth session stays bl's job. An entry matching
// the configured region/site/gateway wins, otherwise the first non-empty token
// in key order is used. Missing/malformed files return "".
func loadBailianOAuthConsoleToken(dir, sessionRef, region, site, gateway string) string {
	sessionRef = strings.TrimSpace(sessionRef)
	if sessionRef == "" || sessionRef == "." || sessionRef == ".." ||
		strings.ContainsAny(sessionRef, `/\`) {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(dir, "oauth", sessionRef+".json"))
	if err != nil {
		return ""
	}
	var file struct {
		Session struct {
			ConsoleTokens map[string]struct {
				Token string `json:"token"`
			} `json:"consoleTokens"`
		} `json:"session"`
	}
	if json.Unmarshal(data, &file) != nil {
		return ""
	}
	if region != "" && gateway != "" {
		if key, err := json.Marshal([]any{region, site, nil, gateway}); err == nil {
			if entry, ok := file.Session.ConsoleTokens[string(key)]; ok {
				if tok := strings.TrimSpace(entry.Token); tok != "" {
					return tok
				}
			}
		}
	}
	keys := make([]string, 0, len(file.Session.ConsoleTokens))
	for k := range file.Session.ConsoleTokens {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if tok := strings.TrimSpace(file.Session.ConsoleTokens[k].Token); tok != "" {
			return tok
		}
	}
	return ""
}

func loadAliyunCLIProfile(creds *bailianCredentials) {
	path := strings.TrimSpace(os.Getenv("ALIBABA_CLOUD_CONFIG_PATH"))
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return
		}
		path = filepath.Join(home, ".aliyun", "config.json")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var cfg struct {
		Current  string `json:"current"`
		Profiles []struct {
			Name            string `json:"name"`
			AccessKeyID     string `json:"access_key_id"`
			AccessKeySecret string `json:"access_key_secret"`
			SecurityToken   string `json:"security_token"`
			STSToken        string `json:"sts_token"`
		} `json:"profiles"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return
	}
	var chosen *struct {
		Name            string `json:"name"`
		AccessKeyID     string `json:"access_key_id"`
		AccessKeySecret string `json:"access_key_secret"`
		SecurityToken   string `json:"security_token"`
		STSToken        string `json:"sts_token"`
	}
	for i := range cfg.Profiles {
		p := &cfg.Profiles[i]
		if p.AccessKeyID == "" || p.AccessKeySecret == "" {
			continue
		}
		if chosen == nil {
			chosen = p
		}
		if p.Name == cfg.Current {
			chosen = p
			break
		}
	}
	if chosen == nil {
		return
	}
	creds.accessKeyID = strings.TrimSpace(chosen.AccessKeyID)
	creds.accessKeySecret = strings.TrimSpace(chosen.AccessKeySecret)
	if creds.securityToken == "" {
		creds.securityToken = strings.TrimSpace(chosen.SecurityToken)
		if creds.securityToken == "" {
			creds.securityToken = strings.TrimSpace(chosen.STSToken)
		}
	}
}

type bailianConsoleError struct {
	code    string
	message string
}

func (e *bailianConsoleError) notLoggedIn() bool {
	return strings.Contains(e.code, "NotLogined")
}

func (e *bailianConsoleError) Error() string {
	code := strings.TrimSpace(e.code)
	message := strings.TrimSpace(e.message)
	if code == "" {
		if message == "" {
			return "百炼控制台请求失败"
		}
		return truncateRunes(message, maxProviderErrorRunes)
	}
	if strings.Contains(code, "NotAuthorised") {
		return "百炼后台拒绝访问（" + code + "）：当前凭据尚未在百炼业务空间获得授权（AK/SK 对应的控制台用户未初始化，或 RAM 子账号尚未加入百炼业务空间）。请用主账号执行 bl workspace init --yes（或在百炼控制台「账号管理」中授权该子账号），也可运行 bl auth login --oauth 后重试"
	}
	if strings.Contains(code, "NoPermission") {
		return "阿里云 AccessKey 缺少百炼权限（" + code + "）：请在 RAM 控制台为该账号授予 AliyunTokenPlanReadOnlyAccess（或 AliyunTokenPlanFullAccess）并确认已加入百炼业务空间，然后重试"
	}
	if strings.Contains(code, "NotLogined") {
		return "百炼控制台登录已失效（" + code + "）：请运行 bl auth login --oauth 后重试"
	}
	if message != "" {
		return code + " - " + truncateRunes(message, maxProviderErrorRunes)
	}
	return code
}

func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func (f *bailianUsageFetcher) generateAccessToken(ctx context.Context, creds bailianCredentials) (string, error) {
	if creds.accessKeyID == "" || creds.accessKeySecret == "" {
		return "", errors.New("未配置百炼用量凭据：请配置 bailian_usage_secret_ref（或该厂商的 usage_secret_ref）指向 CMDB 封存的 AK/SK，或临时用 ALIBABA_CLOUD_ACCESS_KEY_ID / ALIBABA_CLOUD_ACCESS_KEY_SECRET，或运行 bl auth login --oauth")
	}
	endpoint := f.tokenURL
	if endpoint == "" {
		endpoint = bailianOpenAPITokenURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return "", fmt.Errorf("构造百炼令牌请求失败：%w", err)
	}
	req.Host = req.URL.Host
	signBailianOpenAPIRequest(req, nil, bailianOpenAPIAction, bailianOpenAPIVersion,
		creds.accessKeyID, creds.accessKeySecret, creds.securityToken, f.currentTime())

	resp, err := f.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("获取百炼控制台令牌失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBailianResponseBytes))
	if err != nil {
		return "", fmt.Errorf("读取百炼令牌响应失败：%w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		code, message := parseBailianErrorBody(body)
		if code != "" || message != "" {
			return "", &bailianConsoleError{code: code, message: message}
		}
		return "", fmt.Errorf("获取百炼控制台令牌失败：HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		AccessToken string `json:"cliAccessToken"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", errors.New("解析百炼控制台令牌响应失败")
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return "", errors.New("百炼控制台令牌响应缺少 cliAccessToken")
	}
	return parsed.AccessToken, nil
}

func (f *bailianUsageFetcher) callConsoleUsage(ctx context.Context, token string, kind bailianUsageKind) (map[string]any, error) {
	api := bailianTokenPlanUsageAPI
	data := map[string]any{}
	switch kind {
	case bailianUsageKindTokenPlan:
	case bailianUsageKindCodingPlan:
		api = bailianCodingPlanUsageAPI
		data["queryCodingPlanInstanceInfoRequest"] = map[string]any{
			"commodityCode": bailianCodingPlanCommodityCode,
			"onlyLatestOne": true,
		}
	default:
		return nil, errors.New("不支持的百炼用量类型")
	}
	data["cornerstoneParam"] = map[string]any{
		"protocol":       "V2",
		"console":        "ONE_CONSOLE",
		"productCode":    "p_efm",
		"switchUserType": 3,
		"consoleSite":    "BAILIAN_ALIYUN",
	}
	endpoint := f.consoleURL
	if endpoint == "" {
		endpoint = bailianConsoleGatewayURL
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("解析百炼控制台地址失败：%w", err)
	}
	params, err := json.Marshal(map[string]any{
		"Api":  api,
		"V":    "1.0",
		"Data": data,
	})
	if err != nil {
		return nil, errors.New("构造百炼用量请求失败")
	}
	q := u.Query()
	q.Set("action", "BroadScopeAspnGateway")
	q.Set("product", "sfm_bailian")
	q.Set("api", api)
	u.RawQuery = q.Encode()

	form := url.Values{}
	form.Set("params", string(params))
	form.Set("region", bailianConsoleRegion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("构造百炼用量请求失败：%w", err)
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := f.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("获取百炼用量失败：%w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBailianResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("读取百炼用量响应失败：%w", err)
	}
	var root map[string]any
	if err := json.Unmarshal(body, &root); err != nil {
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, fmt.Errorf("获取百炼用量失败：HTTP %d", resp.StatusCode)
		}
		return nil, errors.New("解析百炼用量响应失败")
	}
	if data, ok := root["data"].(map[string]any); ok {
		if code, message, failed := bailianErrorFields(data); failed {
			return nil, &bailianConsoleError{code: code, message: message}
		}
	}
	if code, message, failed := bailianErrorFields(root); failed {
		return nil, &bailianConsoleError{code: code, message: message}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("获取百炼用量失败：HTTP %d", resp.StatusCode)
	}
	return unwrapBailianUsageData(root), nil
}

func bailianErrorFields(value map[string]any) (string, string, bool) {
	code := stringValue(value["errorCode"])
	message := stringValue(value["errorMessage"])
	if message == "" {
		message = stringValue(value["message"])
	}
	if success, ok := value["success"].(bool); ok && !success {
		return code, message, true
	}
	if code != "" {
		return code, message, true
	}
	return "", "", false
}

func parseBailianErrorBody(body []byte) (string, string) {
	var root map[string]any
	if json.Unmarshal(body, &root) != nil {
		return "", ""
	}
	code := stringValue(root["Code"])
	if code == "" {
		code = stringValue(root["code"])
	}
	message := stringValue(root["Message"])
	if message == "" {
		message = stringValue(root["message"])
	}
	return code, message
}

func stringValue(raw any) string {
	value, _ := raw.(string)
	return strings.TrimSpace(value)
}

func unwrapBailianUsageData(root map[string]any) map[string]any {
	data, ok := root["data"].(map[string]any)
	if !ok {
		return root
	}
	if dataV2, ok := data["DataV2"].(map[string]any); ok {
		inner, _ := dataV2["data"].(map[string]any)
		if inner == nil {
			return dataV2
		}
		if nested, ok := inner["data"].(map[string]any); ok {
			return nested
		}
		return inner
	}
	if inner, ok := data["data"].(map[string]any); ok {
		return inner
	}
	return data
}

func buildProviderUsage(provider string, kind bailianUsageKind, data map[string]any, now time.Time) *providerUsageAPIResponse {
	var windows []usageWindow
	var hasQuotaData bool
	if kind == bailianUsageKindCodingPlan {
		windows, hasQuotaData = parseCodingPlanUsageWindows(data)
	} else {
		windows, hasQuotaData = parseUsageWindows(data)
	}
	return &providerUsageAPIResponse{
		Provider:     provider,
		HasQuotaData: hasQuotaData,
		Windows:      windows,
		CheckedAt:    now.UnixMilli(),
	}
}

type rawUsageWindow struct {
	count      int
	unit       string
	percentage *float64
	resetTime  int64
}

func parseUsageWindows(data map[string]any) ([]usageWindow, bool) {
	keys := make([]string, 0, len(data))
	for key := range data {
		if bailianWindowFieldPattern.MatchString(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	found := map[string]*rawUsageWindow{}
	order := make([]string, 0)
	for _, field := range keys {
		matches := bailianWindowFieldPattern.FindStringSubmatch(field)
		count, err := strconv.Atoi(matches[1])
		if err != nil || count <= 0 {
			continue
		}
		value, ok := readBailianNumber(data[field])
		if !ok {
			continue
		}
		unit := matches[2]
		kind := matches[3]
		prefix := "per" + matches[1] + unit
		window := found[prefix]
		if window == nil {
			window = &rawUsageWindow{count: count, unit: unit}
			found[prefix] = window
			order = append(order, prefix)
		}
		if kind == "Percentage" {
			percent := math.Round(value*1000) / 10
			window.percentage = &percent
		} else if value > 0 {
			window.resetTime = int64(value)
		}
	}

	windows := make([]usageWindow, 0, len(order))
	hasQuotaData := false
	for _, prefix := range order {
		raw := found[prefix]
		window := usageWindow{
			Key:         prefix,
			Count:       raw.count,
			Unit:        raw.unit,
			UsedPercent: raw.percentage,
			ResetAt:     raw.resetTime,
		}
		if raw.percentage != nil {
			hasQuotaData = true
		}
		windows = append(windows, window)
	}
	sort.SliceStable(windows, func(i, j int) bool {
		hi := windows[i].Count * bailianUnitHours[windows[i].Unit]
		hj := windows[j].Count * bailianUnitHours[windows[j].Unit]
		if hi != hj {
			return hi < hj
		}
		return windows[i].Key < windows[j].Key
	})
	return windows, hasQuotaData
}

func parseCodingPlanUsageWindows(data map[string]any) ([]usageWindow, bool) {
	instances, _ := data["codingPlanInstanceInfos"].([]any)
	var quotaInfo map[string]any
	for _, raw := range instances {
		instance, ok := raw.(map[string]any)
		if !ok || stringValue(instance["status"]) != "VALID" {
			continue
		}
		quotaInfo, _ = instance["codingPlanQuotaInfo"].(map[string]any)
		break
	}
	if quotaInfo == nil {
		return nil, false
	}
	specs := []struct {
		key    string
		prefix string
		count  int
		unit   string
	}{
		{key: "per1Month", prefix: "perBillMonth", count: 1, unit: "Month"},
		{key: "per1Week", prefix: "perWeek", count: 1, unit: "Week"},
		{key: "per5Hour", prefix: "per5Hour", count: 5, unit: "Hour"},
	}
	windows := make([]usageWindow, 0, len(specs))
	hasQuotaData := false
	for _, spec := range specs {
		used, usedOK := readBailianNumber(quotaInfo[spec.prefix+"UsedQuota"])
		total, totalOK := readBailianNumber(quotaInfo[spec.prefix+"TotalQuota"])
		reset, resetOK := readBailianNumber(quotaInfo[spec.prefix+"QuotaNextRefreshTime"])
		window := usageWindow{Key: spec.key, Count: spec.count, Unit: spec.unit}
		if resetOK && reset > 0 {
			window.ResetAt = int64(reset)
		}
		if usedOK && totalOK && total > 0 {
			percent := math.Round(used/total*1000) / 10
			window.UsedPercent = &percent
			hasQuotaData = true
		}
		if window.UsedPercent != nil || window.ResetAt != 0 {
			windows = append(windows, window)
		}
	}
	return windows, hasQuotaData
}

func readBailianNumber(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case json.Number:
		n, err := v.Float64()
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func signBailianOpenAPIRequest(req *http.Request, body []byte, action, version, accessKeyID, accessKeySecret, securityToken string, now time.Time) {
	bodyHash := sha256Hex(body)
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	date := now.UTC().Format("2006-01-02T15:04:05Z")
	headers := map[string]string{
		"content-type":          "application/json",
		"host":                  host,
		"x-acs-action":          action,
		"x-acs-content-sha256":  bodyHash,
		"x-acs-date":            date,
		"x-acs-signature-nonce": randomNonce(),
		"x-acs-version":         version,
	}
	if securityToken != "" {
		headers["x-acs-security-token"] = securityToken
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-acs-action", action)
	req.Header.Set("x-acs-content-sha256", bodyHash)
	req.Header.Set("x-acs-date", date)
	req.Header.Set("x-acs-signature-nonce", headers["x-acs-signature-nonce"])
	req.Header.Set("x-acs-version", version)
	if securityToken != "" {
		req.Header.Set("x-acs-security-token", securityToken)
	}

	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var canonicalHeaders strings.Builder
	for _, key := range keys {
		canonicalHeaders.WriteString(key)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.TrimSpace(headers[key]))
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")
	path := req.URL.EscapedPath()
	if path == "" {
		path = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method,
		path,
		req.URL.Query().Encode(),
		canonicalHeaders.String(),
		signedHeaders,
		bodyHash,
	}, "\n")
	stringToSign := "ACS3-HMAC-SHA256\n" + sha256Hex([]byte(canonicalRequest))
	mac := hmac.New(sha256.New, []byte(accessKeySecret))
	mac.Write([]byte(stringToSign))
	signature := hex.EncodeToString(mac.Sum(nil))
	req.Header.Set("Authorization", fmt.Sprintf("ACS3-HMAC-SHA256 Credential=%s,SignedHeaders=%s,Signature=%s",
		accessKeyID, signedHeaders, signature))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func randomNonce() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return hex.EncodeToString(buf[:])
}
