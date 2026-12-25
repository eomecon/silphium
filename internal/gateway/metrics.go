package gateway

import (
	"sync"
	"time"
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

	// Per-endpoint breakdown
	ByEndpoint map[string]*EndpointStats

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
		startTime:  time.Now(),
		ByEndpoint: make(map[string]*EndpointStats),
		Recent:     make([]RecentRequest, 0, maxRecent),
		maxRecent:  maxRecent,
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

// Snapshot is a point-in-time view for the /stats JSON and the UI.
type Snapshot struct {
	Uptime         string                    `json:"uptime"`
	Requests       int64                     `json:"requests"`
	Compressed     int64                     `json:"compressed"`
	Errors         int64                     `json:"errors"`
	UpstreamErrors int64                     `json:"upstream_errors"`
	BytesIn        int64                     `json:"bytes_in"`
	BytesOut       int64                     `json:"bytes_out"`
	RespBytes      int64                     `json:"resp_bytes"`
	BytesSaved     int64                     `json:"bytes_saved"`
	SaveRate       float64                   `json:"save_rate"`
	AvgLatMs       int64                     `json:"avg_latency_ms"`
	ByEndpoint     map[string]*EndpointStats `json:"by_endpoint"`
	Recent         []RecentRequest           `json:"recent"`
}

// Snapshot returns a copy of the current metrics.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()

	saved := m.BytesIn - m.BytesOut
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
	recent := make([]RecentRequest, len(m.Recent))
	copy(recent, m.Recent)

	return Snapshot{
		Uptime:         time.Since(m.startTime).Truncate(time.Second).String(),
		Requests:       m.Requests,
		Compressed:     m.Compressed,
		Errors:         m.Errors,
		UpstreamErrors: m.UpstreamErrors,
		BytesIn:        m.BytesIn,
		BytesOut:       m.BytesOut,
		RespBytes:      m.RespBytes,
		BytesSaved:     saved,
		SaveRate:       rate,
		AvgLatMs:       avgLat,
		ByEndpoint:     byEp,
		Recent:         recent,
	}
}
