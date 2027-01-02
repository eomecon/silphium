package gateway

import (
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/protocol"
)

// Metrics collects gateway observability data: request counts, byte savings,
// per-endpoint breakdown, and a ring of recent requests for the UI.
type Metrics struct {
	mu sync.RWMutex

	startTime time.Time

	// Totals
	Requests       int64 // all proxied requests
	Compressed     int64 // requests where at least one tool result was compressed
	Errors         int64 // requests that ended with an error (client or upstream)
	UpstreamErrors int64 // subset of Errors caused by the upstream/stream

	// Bytes
	BytesIn   int64 // request bytes received from clients
	BytesOut  int64 // request bytes forwarded to upstream (after compression)
	RespBytes int64 // response bytes returned to clients

	// Latency (ms) of the whole proxied request, including stream duration
	LatencySumMs int64
	LatencyN     int64

	// Token usage and cache hit totals
	PromptTokens     int64
	CompletionTokens int64
	CachedTokens     int64
	CacheWriteTokens int64

	// Per-endpoint breakdown
	ByEndpoint map[string]*EndpointStats

	// Per-vendor/model token/cache breakdown, keyed by "<vendor>/<model>".
	ByVendorModel map[string]*TokenStats

	// Ring buffer of recent requests (newest last)
	Recent    []RecentRequest
	maxRecent int
	RecentSeq int64
}

// EndpointStats is the per-endpoint counters.
type EndpointStats struct {
	Requests   int64 `json:"requests"`
	Compressed int64 `json:"compressed"`
	BytesIn    int64 `json:"bytes_in"`
	BytesOut   int64 `json:"bytes_out"`
}

// TokenStats is the per-route (<vendor>/<model>) token usage breakdown.
type TokenStats struct {
	Requests         int64   `json:"requests"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	CachedTokens     int64   `json:"cached_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CacheHitRate     float64 `json:"cache_hit_rate"`
}

// RequestRecord is the outcome of one proxied request. It is a struct rather
// than positional arguments so new counters cannot be silently misordered.
type RequestRecord struct {
	Endpoint    string
	Status      int
	InBytes     int64
	OutBytes    int64
	RespBytes   int64
	Compressed  bool
	Latency     time.Duration
	ErrMsg      string
	UpstreamErr bool
	Vendor      string
	Model       string
	// Source attribution for usage rows: caller (device token name / local),
	// feature label, provider name and the provider's billing account.
	Provider string
	Account  string
	Caller   string
	Feature  string
	Usage    protocol.Usage
}

// RecentRequest is one entry in the recent-requests ring shown in the UI.
type RecentRequest struct {
	Seq        int64     `json:"seq"`
	Time       time.Time `json:"time"`
	Endpoint   string    `json:"endpoint"`
	Status     int       `json:"status"`
	InBytes    int64     `json:"in_bytes"`
	OutBytes   int64     `json:"out_bytes"`
	RespBytes  int64     `json:"resp_bytes"`
	Compressed bool      `json:"compressed"`
	LatencyMs  int64     `json:"latency_ms"`
	Error      string    `json:"error,omitempty"`
}

// NewMetrics creates a Metrics with an empty ring buffer.
func NewMetrics(maxRecent int) *Metrics {
	if maxRecent <= 0 {
		maxRecent = 100
	}
	return &Metrics{
		startTime:     time.Now(),
		ByEndpoint:    make(map[string]*EndpointStats),
		ByVendorModel: make(map[string]*TokenStats),
		Recent:        make([]RecentRequest, 0, maxRecent),
		maxRecent:     maxRecent,
	}
}

// RecordRequest records the outcome of a proxied request.
func (m *Metrics) RecordRequest(rec RequestRecord) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.Requests++
	m.BytesIn += rec.InBytes
	m.BytesOut += rec.OutBytes
	m.RespBytes += rec.RespBytes
	m.LatencySumMs += rec.Latency.Milliseconds()
	m.LatencyN++
	if rec.Compressed {
		m.Compressed++
	}
	if rec.ErrMsg != "" {
		m.Errors++
		if rec.UpstreamErr {
			m.UpstreamErrors++
		}
	}

	es := m.ByEndpoint[rec.Endpoint]
	if es == nil {
		es = &EndpointStats{}
		m.ByEndpoint[rec.Endpoint] = es
	}
	es.Requests++
	es.BytesIn += rec.InBytes
	es.BytesOut += rec.OutBytes
	if rec.Compressed {
		es.Compressed++
	}

	m.recordUsageLocked(rec.Vendor, rec.Model, rec.Usage)

	m.RecentSeq++
	entry := RecentRequest{
		Seq:        m.RecentSeq,
		Time:       time.Now(),
		Endpoint:   rec.Endpoint,
		Status:     rec.Status,
		InBytes:    rec.InBytes,
		OutBytes:   rec.OutBytes,
		RespBytes:  rec.RespBytes,
		Compressed: rec.Compressed,
		LatencyMs:  rec.Latency.Milliseconds(),
		Error:      rec.ErrMsg,
	}
	if len(m.Recent) < m.maxRecent {
		m.Recent = append(m.Recent, entry)
	} else {
		copy(m.Recent, m.Recent[1:])
		m.Recent[len(m.Recent)-1] = entry
	}
}

// AddUsage seeds token/cache totals from persisted history, without touching
// process-level request, byte, or latency counters.
func (m *Metrics) AddUsage(vendor, model string, u protocol.Usage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recordUsageLocked(vendor, model, u)
}

func (m *Metrics) recordUsageLocked(vendor, model string, u protocol.Usage) {
	m.PromptTokens += int64(nonNegative(u.PromptTokens))
	m.CompletionTokens += int64(nonNegative(u.CompletionTokens))
	m.CachedTokens += int64(nonNegative(u.CachedTokens))
	m.CacheWriteTokens += int64(nonNegative(u.CacheWriteTokens))

	if vendor == "" && model == "" {
		return
	}
	if vendor == "" {
		vendor = "unknown"
	}
	if model == "" {
		model = "unknown"
	}
	addTokenStats(m.ByVendorModel, vendor+"/"+model, u)
}

// Snapshot is a point-in-time view for the /stats JSON and the UI.
type Snapshot struct {
	Uptime           string                    `json:"uptime"`
	Requests         int64                     `json:"requests"`
	Compressed       int64                     `json:"compressed"`
	Errors           int64                     `json:"errors"`
	UpstreamErrors   int64                     `json:"upstream_errors"`
	BytesIn          int64                     `json:"bytes_in"`
	BytesOut         int64                     `json:"bytes_out"`
	RespBytes        int64                     `json:"resp_bytes"`
	BytesSaved       int64                     `json:"bytes_saved"`
	SaveRate         float64                   `json:"save_rate"`
	AvgLatMs         int64                     `json:"avg_latency_ms"`
	PromptTokens     int64                     `json:"prompt_tokens"`
	CompletionTokens int64                     `json:"completion_tokens"`
	CachedTokens     int64                     `json:"cached_tokens"`
	CacheWriteTokens int64                     `json:"cache_write_tokens"`
	CacheHitRate     float64                   `json:"cache_hit_rate"`
	ByEndpoint       map[string]*EndpointStats `json:"by_endpoint"`
	ByVendorModel    map[string]*TokenStats    `json:"by_vendor_model"`
	Recent           []RecentRequest           `json:"recent"`
}

// Snapshot returns a copy of the current metrics.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

	saved := m.BytesIn - m.BytesOut
	if saved < 0 {
		saved = 0
	}
	var rate float64
	if m.BytesIn > 0 {
		rate = float64(saved) / float64(m.BytesIn)
	}
	var avgLat int64
	if m.LatencyN > 0 {
		avgLat = m.LatencySumMs / m.LatencyN
	}
	byEp := make(map[string]*EndpointStats, len(m.ByEndpoint))
	for k, v := range m.ByEndpoint {
		cp := *v
		byEp[k] = &cp
	}
	byVendorModel := copyTokenStats(m.ByVendorModel)
	recent := make([]RecentRequest, len(m.Recent))
	copy(recent, m.Recent)

	return Snapshot{
		Uptime:           time.Since(m.startTime).Truncate(time.Second).String(),
		Requests:         m.Requests,
		Compressed:       m.Compressed,
		Errors:           m.Errors,
		UpstreamErrors:   m.UpstreamErrors,
		BytesIn:          m.BytesIn,
		BytesOut:         m.BytesOut,
		RespBytes:        m.RespBytes,
		BytesSaved:       saved,
		SaveRate:         rate,
		AvgLatMs:         avgLat,
		PromptTokens:     m.PromptTokens,
		CompletionTokens: m.CompletionTokens,
		CachedTokens:     m.CachedTokens,
		CacheWriteTokens: m.CacheWriteTokens,
		CacheHitRate:     cacheHitRate(m.CachedTokens, m.PromptTokens),
		ByEndpoint:       byEp,
		ByVendorModel:    byVendorModel,
		Recent:           recent,
	}
}

func nonNegative(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func cacheHitRate(cached, prompt int64) float64 {
	if prompt <= 0 || cached <= 0 {
		return 0
	}
	return float64(cached) / float64(prompt)
}

func addTokenStats(dst map[string]*TokenStats, key string, u protocol.Usage) {
	stats := dst[key]
	if stats == nil {
		stats = &TokenStats{}
		dst[key] = stats
	}
	stats.Requests++
	stats.PromptTokens += int64(nonNegative(u.PromptTokens))
	stats.CompletionTokens += int64(nonNegative(u.CompletionTokens))
	stats.CachedTokens += int64(nonNegative(u.CachedTokens))
	stats.CacheWriteTokens += int64(nonNegative(u.CacheWriteTokens))
}

func copyTokenStats(src map[string]*TokenStats) map[string]*TokenStats {
	dst := make(map[string]*TokenStats, len(src))
	for k, v := range src {
		cp := *v
		cp.CacheHitRate = cacheHitRate(cp.CachedTokens, cp.PromptTokens)
		dst[k] = &cp
	}
	return dst
}
