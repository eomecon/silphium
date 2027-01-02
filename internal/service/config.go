package service

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/eomecon/silphium/internal/cmdb"
	"github.com/eomecon/silphium/internal/vendor"
)

// GatewayVirtualModel is the stable model id clients send to the gateway.
// Requests for it are routed to gateway.default_model, so the upstream target
// can change without reconfiguring clients.
const GatewayVirtualModel = "silphium"

// Config represents the service configuration.
type Config struct {
	// Database configuration
	DB DBConfig `toml:"db"`

	// Gateway configuration
	Gateway GatewayConfig `toml:"gateway"`

	// Embedding configuration (semantic recall). Zero value = BM25 only.
	Embedding EmbeddingConfig `toml:"embedding"`
	KB        KBConfig        `toml:"kb"`

	// Repo configures the 「项目」 page's local project discovery.
	Repo RepoConfig `toml:"repo"`

	// Events configures the 事件收件箱（events）: DingTalk events via dws.
	Events EventsConfig `toml:"events"`

	// Triage configures 事件研判（triage）: the background triage of in-scope events.
	Triage TriageConfig `toml:"triage"`
}

// TriageConfig configures 事件研判（triage）. Both keys are optional: an
// existing config.toml without [triage] keeps working (enabled by default, the
// gateway's default chat model).
type TriageConfig struct {
	// Enabled turns automatic triage of new in-scope events on (default true).
	// false leaves /api/triage/* answering 503 and the page shows 「研判未启用」.
	Enabled bool `toml:"enabled"`
	// Model is the chat model used for triage; empty → the gateway's default
	// chat model.
	Model string `toml:"model"`
}

// EventsConfig configures the 事件收件箱（events）— DingTalk IM / OA / new-mail
// events ingested through the external `dws` CLI (dingtalk-workspace-cli).
// Every key has a usable default, so an existing config.toml without [events]
// keeps working unchanged.
type EventsConfig struct {
	// Enabled turns the dws listeners on (default true). false leaves
	// /api/events/* answering 503 and the page shows 「事件服务未启用」.
	Enabled bool `toml:"enabled"`
	// DwsBin is the dws executable (PATH name or absolute path); empty → "dws".
	DwsBin string `toml:"dws_bin"`
	// MailEmailUID pins the mailbox account UID for the new-mail listener;
	// empty resolves it at startup via `dws mail mailbox list --format json`.
	MailEmailUID string `toml:"mail_email_uid"`
	// SelfOpenDingTalkID is the openDingTalkId that receives notifications;
	// empty resolves it at startup via `dws contact user get-self --format json`.
	SelfOpenDingTalkID string `toml:"self_open_dingtalk_id"`
}

// RepoConfig configures local project discovery for the 「项目」 page.
// ScanRoots are directories scanned for git worktrees (up to 10, each
// non-empty, "~" expands to the home directory). ScanDepth is how many levels
// below a root to look: 0 means the default 2, values are clamped to 1..4.
type RepoConfig struct {
	ScanRoots []string `toml:"scan_roots"`
	ScanDepth int      `toml:"scan_depth"`
}

// Validate rejects malformed repo settings at config load time.
func (r RepoConfig) Validate() error {
	if len(r.ScanRoots) > 10 {
		return fmt.Errorf("repo.scan_roots 最多 10 个（当前 %d）", len(r.ScanRoots))
	}
	for i, root := range r.ScanRoots {
		if strings.TrimSpace(root) == "" {
			return fmt.Errorf("repo.scan_roots[%d] 不能为空", i)
		}
	}
	return nil
}

// Normalized returns a copy with roots trimmed and non-empty, and the depth
// defaulted (0 → 2) and clamped to 1..4.
func (r RepoConfig) Normalized() RepoConfig {
	out := RepoConfig{ScanDepth: r.ScanDepth}
	for _, root := range r.ScanRoots {
		if s := strings.TrimSpace(root); s != "" {
			out.ScanRoots = append(out.ScanRoots, s)
		}
	}
	if out.ScanDepth == 0 {
		out.ScanDepth = 2
	}
	if out.ScanDepth < 1 {
		out.ScanDepth = 1
	}
	if out.ScanDepth > 4 {
		out.ScanDepth = 4
	}
	return out
}

// EmbeddingConfig configures the semantic recall route. An empty model, or
// provider "none"/"off"/"disabled", keeps memory on pure BM25. Provider picks
// the wire protocol; only "openai" (OpenAI-compatible POST /embeddings) is
// implemented. When base_url is empty, the gateway provider that serves model
// (else the first enabled provider) is reused, so one provider entry is enough.
type EmbeddingConfig struct {
	Provider      string  `toml:"provider"`
	BaseURL       string  `toml:"base_url"`
	APIKey        string  `toml:"api_key"`
	Model         string  `toml:"model"`
	MinSimilarity float64 `toml:"min_similarity,omitempty"`
}

// EmbeddingEndpoint is the resolved embedding service connection.
type EmbeddingEndpoint struct {
	BaseURL       string
	APIKey        string
	Model         string
	MinSimilarity float64
}

// Validate checks the embedding section for values that would silently do
// nothing or misbehave.
func (e EmbeddingConfig) Validate() error {
	switch strings.ToLower(strings.TrimSpace(e.Provider)) {
	case "", "openai", "openai-compatible", "openai_compatible", "none", "off", "disabled":
	default:
		return fmt.Errorf("embedding.provider %q 不支持（可选 openai / none）", e.Provider)
	}
	if e.MinSimilarity < 0 || e.MinSimilarity > 1 {
		return fmt.Errorf("embedding.min_similarity 必须在 0..1 之间（当前 %v）", e.MinSimilarity)
	}
	return nil
}

// EmbeddingEndpoint resolves the embedding connection from this config. ok is
// false when semantic recall is not configured.
func (c *Config) EmbeddingEndpoint() (EmbeddingEndpoint, bool) {
	ec := c.Embedding
	provider := strings.ToLower(strings.TrimSpace(ec.Provider))
	switch provider {
	case "none", "off", "disabled":
		return EmbeddingEndpoint{}, false
	}
	if provider != "" && provider != "openai" && provider != "openai-compatible" && provider != "openai_compatible" {
		return EmbeddingEndpoint{}, false
	}
	model := strings.TrimSpace(ec.Model)
	if model == "" {
		return EmbeddingEndpoint{}, false
	}
	baseURL := strings.TrimSpace(ec.BaseURL)
	apiKey := strings.TrimSpace(ec.APIKey)
	if baseURL == "" {
		p, ok := embeddingProvider(c.Gateway.Providers, model)
		if !ok {
			return EmbeddingEndpoint{}, false
		}
		baseURL, apiKey = strings.TrimSpace(p.BaseURL), strings.TrimSpace(p.APIKey)
	}
	if baseURL == "" {
		return EmbeddingEndpoint{}, false
	}
	minSim := ec.MinSimilarity
	if minSim <= 0 || minSim > 1 {
		minSim = 0 // let the memory package apply its default
	}
	return EmbeddingEndpoint{BaseURL: baseURL, APIKey: apiKey, Model: model, MinSimilarity: minSim}, true
}

// embeddingProvider finds a gateway provider that can serve the embedding
// model: the one listing it, else the first enabled provider with a base URL.
func embeddingProvider(providers []ProviderConfig, model string) (ProviderConfig, bool) {
	var fallback ProviderConfig
	for _, p := range providers {
		if p.Disabled || strings.TrimSpace(p.BaseURL) == "" {
			continue
		}
		for _, m := range p.Models {
			if strings.TrimSpace(m) == model {
				return p, true
			}
		}
		if fallback.Name == "" {
			fallback = p
		}
	}
	if fallback.Name != "" {
		return fallback, true
	}
	return ProviderConfig{}, false
}

// KBConfig groups knowledge-base maintenance settings.
type KBConfig struct {
	Maintain KBMaintainConfig `toml:"maintain"`
}

// KBMaintainConfig configures the built-in periodic `kb maintain` task that
// runs inside the gateway process. It is disabled by default and, once
// enabled, is dry-run until apply=true is set.
type KBMaintainConfig struct {
	Enabled          bool    `toml:"enabled"`
	Apply            bool    `toml:"apply"`
	Interval         string  `toml:"interval"` // Go duration between runs, e.g. "24h"; ignored when at is set
	At               string  `toml:"at"`       // local time of day "HH:MM"; empty means use interval
	AgeDays          int     `toml:"age_days"`
	CandidateTTLDays int     `toml:"candidate_ttl_days"`
	Expire           bool    `toml:"expire"`
	Decay            bool    `toml:"decay"`
	DecayRatePerDay  float64 `toml:"decay_rate_per_day"`
	DecayFloor       float64 `toml:"decay_floor"`
	DecayMaxStep     float64 `toml:"decay_max_step"`
	Timeout          string  `toml:"timeout"`
}

// Validate rejects malformed maintenance settings at config load time.
func (k KBConfig) Validate() error {
	m := k.Maintain
	if s := strings.TrimSpace(m.Interval); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return fmt.Errorf("kb.maintain.interval must be a positive duration, got %q", m.Interval)
		}
	}
	if s := strings.TrimSpace(m.At); s != "" {
		if _, err := time.Parse("15:04", s); err != nil {
			return fmt.Errorf("kb.maintain.at must be HH:MM, got %q", m.At)
		}
	}
	if s := strings.TrimSpace(m.Timeout); s != "" {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return fmt.Errorf("kb.maintain.timeout must be a positive duration, got %q", m.Timeout)
		}
	}
	if m.AgeDays < 0 || m.AgeDays > 365 {
		return fmt.Errorf("kb.maintain.age_days must be within [1,365], got %d", m.AgeDays)
	}
	if m.CandidateTTLDays < 0 || m.CandidateTTLDays > 3650 {
		return fmt.Errorf("kb.maintain.candidate_ttl_days must be within [1,3650], got %d", m.CandidateTTLDays)
	}
	if m.DecayRatePerDay < 0 || m.DecayRatePerDay > 1 {
		return fmt.Errorf("kb.maintain.decay_rate_per_day must be within [0,1], got %v", m.DecayRatePerDay)
	}
	if m.DecayFloor < 0 || m.DecayFloor >= 1 {
		return fmt.Errorf("kb.maintain.decay_floor must be within [0,1), got %v", m.DecayFloor)
	}
	if m.DecayMaxStep < 0 || m.DecayMaxStep > 1 {
		return fmt.Errorf("kb.maintain.decay_max_step must be within [0,1], got %v", m.DecayMaxStep)
	}
	return nil
}

// DBConfig represents database configuration.
type DBConfig struct {
	Bind    string `toml:"bind"`
	User    string `toml:"user"`
	Pass    string `toml:"pass"`
	NS      string `toml:"namespace"`
	DB      string `toml:"database"`
	DataDir string `toml:"data_dir"`
	LogFile string `toml:"log_file"`
}

// ProviderConfig is one model backend. Requests reach it by an exact match in
// Models or by the "<name>/<model>" prefix; enabling gateway.auto_route lets
// the virtual model pick among configured models by intent and metadata.
type ProviderConfig struct {
	Name           string            `toml:"name"`
	BaseURL        string            `toml:"base_url"`
	APIKey         string            `toml:"api_key"`
	APIType        string            `toml:"api_type"`
	Vendor         string            `toml:"vendor,omitempty"`
	ModelVendors   map[string]string `toml:"model_vendors,omitempty"`
	Models         []string          `toml:"models"`
	Disabled       bool              `toml:"disabled,omitempty"`
	DisabledModels []string          `toml:"disabled_models,omitempty"`
	Billing        string            `toml:"billing,omitempty"`
	// UsageSecretRef optionally overrides gateway.bailian_usage_secret_ref for
	// this provider's Bailian Token Plan / Coding Plan usage queries. Must be a
	// cmdb://<ci-key>/<name> reference. Each Bailian account can seal its own
	// AK/SK and point its provider at it, so adding a new account does not
	// disturb the existing one.
	UsageSecretRef string                   `toml:"usage_secret_ref,omitempty"`
	ModelMeta      map[string]ModelMetadata `toml:"model_meta,omitempty"`
	// Account labels which billing account this provider spends: "personal"
	// or "company". Usage rows snapshot the value at request time so the
	// model page can prove personal development ran on the personal account.
	Account string `toml:"account,omitempty"`
	// DefaultModel is the model this provider serves for clients whose device
	// token is bound to it and that request the virtual model. Empty means
	// the first enabled model in Models.
	DefaultModel string `toml:"default_model,omitempty"`
}

// Provider billing account labels for usage attribution.
const (
	ProviderAccountPersonal = "personal"
	ProviderAccountCompany  = "company"
)

// ValidProviderAccount reports whether a is an accepted provider account label.
func ValidProviderAccount(a string) bool {
	return a == ProviderAccountPersonal || a == ProviderAccountCompany
}

// ResolvedDefaultModel returns the model a token bound to this provider gets
// when it requests the virtual model: DefaultModel when set, otherwise the
// first model in Models that is not disabled. Empty when none is available.
func (p ProviderConfig) ResolvedDefaultModel() string {
	if p.Disabled {
		return ""
	}
	disabled := make(map[string]bool, len(p.DisabledModels))
	for _, m := range p.DisabledModels {
		disabled[m] = true
	}
	if m := strings.TrimSpace(p.DefaultModel); m != "" && !disabled[m] {
		return m
	}
	for _, m := range p.Models {
		if !disabled[m] {
			return m
		}
	}
	return ""
}

// Normalized returns a trimmed copy with defaults applied and empty entries
// dropped.
func (p ProviderConfig) Normalized() ProviderConfig {
	p.Name = strings.TrimSpace(p.Name)
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	p.APIKey = strings.TrimSpace(p.APIKey)
	p.APIType = strings.ToLower(strings.TrimSpace(p.APIType))
	if p.APIType == "" {
		p.APIType = "openai"
	}
	p.Vendor = vendor.Normalize(p.Vendor)
	if len(p.ModelVendors) > 0 {
		modelVendors := make(map[string]string, len(p.ModelVendors))
		for rawModel, rawVendor := range p.ModelVendors {
			model := strings.TrimSpace(rawModel)
			v := vendor.Normalize(rawVendor)
			if model == "" || v == p.Vendor {
				continue
			}
			modelVendors[model] = v
		}
		if len(modelVendors) == 0 {
			p.ModelVendors = nil
		} else {
			p.ModelVendors = modelVendors
		}
	}
	models := make([]string, 0, len(p.Models))
	seen := make(map[string]bool, len(p.Models))
	for _, raw := range p.Models {
		m := strings.TrimSpace(raw)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		models = append(models, m)
	}
	p.Models = models
	disabledModels := make([]string, 0, len(p.DisabledModels))
	disabledSeen := make(map[string]bool, len(p.DisabledModels))
	for _, raw := range p.DisabledModels {
		m := strings.TrimSpace(raw)
		if m == "" || disabledSeen[m] {
			continue
		}
		disabledSeen[m] = true
		disabledModels = append(disabledModels, m)
	}
	p.DisabledModels = disabledModels
	p.Billing = NormalizeBilling(p.Billing)
	p.Account = strings.ToLower(strings.TrimSpace(p.Account))
	p.DefaultModel = strings.TrimSpace(p.DefaultModel)
	p.UsageSecretRef = strings.TrimSpace(p.UsageSecretRef)
	p.ModelMeta = NormalizeModelMeta(p.ModelMeta)
	return p
}

// ModelDisabled reports whether the provider or one of its models is disabled.
func (p ProviderConfig) ModelDisabled(model string) bool {
	if p.Disabled {
		return true
	}
	model = strings.TrimSpace(model)
	for _, disabled := range p.DisabledModels {
		if disabled == model {
			return true
		}
	}
	return false
}

// GatewayConfig represents gateway configuration.
type GatewayConfig struct {
	Port int    `toml:"port"`
	Host string `toml:"host"`
	// URL is an optional externally reachable gateway address, used on machines
	// that share another machine's gateway instead of running their own. When
	// empty, clients use the local listen address (Host:Port).
	URL string `toml:"url"`
	// Token is an optional shared secret. When non-empty, remote API clients
	// must send it (Authorization: Bearer, X-Silphium-Token or x-api-key);
	// when empty the gateway accepts unauthenticated requests for backward
	// compatibility.
	Token string `toml:"token"`
	// Auth selects the authentication mode. Empty or "none" keeps the legacy
	// behavior (a token is required only when gateway.token is set). "device"
	// requires a token for remote requests and lets clients obtain one with
	// the OAuth 2.0 Device Authorization Grant (RFC 8628) endpoints.
	Auth string `toml:"auth"`
	// TokenFile overrides where issued device tokens are stored. Empty uses
	// GatewayTokensPath(); not serialized to config.toml.
	TokenFile    string `toml:"-"`
	Compress     bool   `toml:"compress"`
	CompressMin  int    `toml:"compress_min"`
	CompressKeep int    `toml:"compress_keep"`
	// DefaultModel is the target model that requests for GatewayVirtualModel
	// are routed to. It is also used as the default model when no virtual alias
	// is involved. Empty means the client must choose a model explicitly.
	DefaultModel string `toml:"default_model"`
	// AutoRoute lets requests for the virtual model choose a configured model
	// by intent and model metadata instead of always using DefaultModel.
	AutoRoute bool `toml:"auto_route"`
	// BailianUsageSecretRef optionally points Bailian Token Plan / Coding Plan
	// usage queries at a sealed CMDB secret (cmdb://<ci-key>/<name>) whose
	// value is "AccessKeyId,AccessKeySecret" (or a JSON object with the same
	// pair). When set, every usage query mints a fresh console token from that
	// AK/SK instead of relying on cached bl / OAuth console tokens that expire.
	BailianUsageSecretRef string `toml:"bailian_usage_secret_ref,omitempty"`
	// DocInject adds knowledge-base document snippets to the chat background
	// alongside recalled memories. On by default; set false to keep chat
	// injection memory-only.
	DocInject bool   `toml:"doc_inject"`
	LogFile   string `toml:"log_file"`
	// Providers must stay last so the TOML encoder writes the array of tables
	// after all scalar gateway fields.
	Providers []ProviderConfig `toml:"providers"`
}

// Validate checks that providers are unambiguous and reachable by URL.
func (g GatewayConfig) Validate() error {
	if strings.TrimSpace(g.DefaultModel) == GatewayVirtualModel {
		return fmt.Errorf("gateway.default_model must not be the virtual model %q", GatewayVirtualModel)
	}
	if ref := strings.TrimSpace(g.BailianUsageSecretRef); ref != "" {
		if _, _, ok := cmdb.ParseSecretRef(ref); !ok {
			return fmt.Errorf("gateway.bailian_usage_secret_ref must be a cmdb://<ci-key>/<name> reference")
		}
	}
	names := map[string]bool{}
	modelOwners := map[string]string{}
	for i, raw := range g.Providers {
		p := raw.Normalized()
		if p.Name == "" {
			return fmt.Errorf("gateway.providers[%d]: name is required", i)
		}
		if strings.ContainsAny(p.Name, "/ \t\r\n") {
			return fmt.Errorf("gateway.providers[%d]: name %q must not contain whitespace or '/'", i, p.Name)
		}
		if names[p.Name] {
			return fmt.Errorf("gateway.providers[%d]: duplicate provider name %q", i, p.Name)
		}
		names[p.Name] = true
		u, err := url.Parse(p.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("gateway.providers[%d] (%s): base_url must be an http(s) URL", i, p.Name)
		}
		if p.APIType != "openai" && p.APIType != "anthropic" {
			return fmt.Errorf("gateway.providers[%d] (%s): api_type must be openai or anthropic", i, p.Name)
		}
		if !vendor.Valid(p.Vendor) {
			return fmt.Errorf("gateway.providers[%d] (%s): unsupported vendor %q", i, p.Name, p.Vendor)
		}
		if ref := strings.TrimSpace(p.UsageSecretRef); ref != "" {
			if _, _, ok := cmdb.ParseSecretRef(ref); !ok {
				return fmt.Errorf("gateway.providers[%d] (%s): usage_secret_ref must be a cmdb://<ci-key>/<name> reference", i, p.Name)
			}
		}
		modelSet := make(map[string]bool, len(p.Models))
		for _, model := range p.Models {
			modelSet[model] = true
			if model == GatewayVirtualModel {
				return fmt.Errorf("gateway.providers[%d] (%s): model %q is reserved for the gateway virtual model", i, p.Name, model)
			}
			if owner, ok := modelOwners[model]; ok && owner != p.Name {
				return fmt.Errorf("gateway.providers[%d] (%s): model %q is also configured on provider %q", i, p.Name, model, owner)
			}
			modelOwners[model] = p.Name
		}
		if p.Billing != "" && !ValidBilling(p.Billing) {
			return fmt.Errorf("gateway.providers[%d] (%s): unsupported billing %q", i, p.Name, p.Billing)
		}
		if p.Account != "" && !ValidProviderAccount(p.Account) {
			return fmt.Errorf("gateway.providers[%d] (%s): account must be personal or company, got %q", i, p.Name, p.Account)
		}
		if p.DefaultModel != "" && len(p.Models) > 0 && !modelSet[p.DefaultModel] {
			return fmt.Errorf("gateway.providers[%d] (%s): default_model %q is not in models", i, p.Name, p.DefaultModel)
		}
		for _, model := range SortedModelMetaKeys(p.ModelMeta) {
			if err := p.ModelMeta[model].Validate(); err != nil {
				return fmt.Errorf("gateway.providers[%d] (%s): model_meta %q: %w", i, p.Name, model, err)
			}
			if len(p.Models) > 0 && !modelSet[model] {
				return fmt.Errorf("gateway.providers[%d] (%s): model_meta references unknown model %q", i, p.Name, model)
			}
		}
		for model, v := range p.ModelVendors {
			if !vendor.Valid(v) {
				return fmt.Errorf("gateway.providers[%d] (%s): model %q has unsupported vendor %q", i, p.Name, model, v)
			}
			if len(p.Models) > 0 && !modelSet[model] {
				return fmt.Errorf("gateway.providers[%d] (%s): model_vendors references unknown model %q", i, p.Name, model)
			}
		}
	}
	return nil
}

// ProviderNames returns configured provider names in declaration order.
func (g GatewayConfig) ProviderNames() []string {
	names := make([]string, 0, len(g.Providers))
	for _, p := range g.Providers {
		if name := p.Normalized().Name; name != "" {
			names = append(names, name)
		}
	}
	return names
}

// AuthRequired reports whether remote requests must present a valid gateway
// token. Static token auth and device-code auth both enable it.
func (g GatewayConfig) AuthRequired() bool {
	if strings.TrimSpace(g.Token) != "" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(g.Auth), "device")
}

// IsWildcardHost reports whether host listens on every interface rather than
// one address. Such an address is not reliably dialable, so local clients
// connect through loopback instead.
func IsWildcardHost(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsUnspecified()
}

// IsLoopbackHost reports whether host only accepts local loopback connections.
// A wildcard host (0.0.0.0, ::, or empty, which binds every interface) is not
// loopback.
func IsLoopbackHost(host string) bool {
	if IsWildcardHost(host) {
		return false
	}
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ConnectHost maps a listen host to the host local clients should dial.
func ConnectHost(host string) string {
	if IsWildcardHost(host) {
		return "127.0.0.1"
	}
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

// ListenAddr returns the host:port the gateway binds to.
func (g GatewayConfig) ListenAddr() string {
	return net.JoinHostPort(strings.Trim(strings.TrimSpace(g.Host), "[]"), fmt.Sprintf("%d", g.Port))
}

// LocalBaseURL is the URL of a gateway listening on this machine. Wildcard
// listen hosts (0.0.0.0 / ::) are reached over loopback.
func (g GatewayConfig) LocalBaseURL() string {
	return fmt.Sprintf("http://%s:%d", ConnectHost(g.Host), g.Port)
}

// BaseURL is the gateway address clients should use: the configured shared
// gateway URL when set, otherwise the local listen address.
func (g GatewayConfig) BaseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(g.URL), "/"); u != "" {
		return u
	}
	return g.LocalBaseURL()
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	home := HomeDir()
	return &Config{
		DB: DBConfig{
			Bind:    "127.0.0.1:20180",
			User:    "root",
			Pass:    "root",
			NS:      "silphium",
			DB:      "main",
			DataDir: filepath.Join(home, ".silphium", "db"),
			LogFile: filepath.Join(home, ".silphium", "db", "db.log"),
		},
		Gateway: GatewayConfig{
			Port:         20188,
			Host:         "127.0.0.1",
			Compress:     true,
			CompressMin:  1500,
			CompressKeep: 4,
			DocInject:    true,
			LogFile:      filepath.Join(home, ".silphium", "gateway", "gateway.log"),
		},
		Embedding: EmbeddingConfig{Provider: "openai"},
		Repo:      RepoConfig{ScanDepth: 2},
		Events:    EventsConfig{Enabled: true},
		Triage:    TriageConfig{Enabled: true},
		KB: KBConfig{Maintain: KBMaintainConfig{
			Enabled:          false,
			Apply:            false,
			Interval:         "24h",
			AgeDays:          30,
			CandidateTTLDays: 30,
			Expire:           true,
			Decay:            true,
			DecayRatePerDay:  0.005,
			DecayFloor:       0.05,
			DecayMaxStep:     0.2,
			Timeout:          "5m",
		}},
	}
}

// LoadConfig loads configuration from file. When the file does not exist yet,
// it writes the default configuration there first, so the user has a file to
// edit and the defaults are visible.
func LoadConfig(path string) (*Config, error) {
	cfg := DefaultConfig()

	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := SaveConfig(path, cfg); err != nil {
			return nil, fmt.Errorf("write default config: %w", err)
		}
		return cfg, nil
	}

	if _, err := toml.DecodeFile(path, cfg); err != nil {
		return nil, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.Gateway.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if err := cfg.Embedding.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if err := cfg.KB.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}
	if err := cfg.Repo.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return cfg, nil
}

// SaveConfig saves configuration to file.
func SaveConfig(path string, cfg *Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	// The file carries the DB password and any gateway token, so keep it
	// owner-only even when replacing a world-readable file from an older build.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("create config file: %w", err)
	}
	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return fmt.Errorf("chmod config file: %w", err)
	}
	if err := toml.NewEncoder(f).Encode(cfg); err != nil {
		_ = f.Close()
		return fmt.Errorf("encode config: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close config file: %w", err)
	}

	return nil
}

// HomeDir returns the user's home directory.
func HomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return home
}

// ConfigPath returns the default config file path.
func ConfigPath() string {
	return filepath.Join(HomeDir(), ".silphium", "config.toml")
}

// GatewayTokensPath returns the default file where device-login tokens issued
// by this gateway are stored (hashed, never in plaintext).
func GatewayTokensPath() string {
	return filepath.Join(HomeDir(), ".silphium", "gateway", "tokens.json")
}
