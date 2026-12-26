package store

import (
	"context"
	"fmt"
	"time"
)

// GatewayRouteEventTTL is how long route switch/decision rows are retained.
const GatewayRouteEventTTL = 90 * 24 * time.Hour

// GatewayRouteEvent is one persisted auto-route decision/switch event. Nested
// scoring details are stored as JSON strings so the table stays easy to query
// in SurrealQL.
type GatewayRouteEvent struct {
	CreatedAt            time.Time
	EventID              string
	Endpoint             string
	RequestedModel       string
	Intent               string
	IntentReason         string
	EstimatedTokens      int
	HasTools             bool
	Provider             string
	Model                string
	Billing              string
	BillingClass         string
	BillingFallback      bool
	Switched             bool
	SwitchKind           string
	PreviousProvider     string
	PreviousModel        string
	PreviousBillingClass string
	Score                int
	LatencyMs            int
	Status               int
	UpstreamError        bool
	BreakdownJSON        string
	RejectedJSON         string
}

type gatewayRouteEventRow struct {
	CreatedAt            time.Time `json:"created_at"`
	EventID              string    `json:"event_id"`
	Endpoint             string    `json:"endpoint"`
	RequestedModel       string    `json:"requested_model"`
	Intent               string    `json:"intent"`
	IntentReason         string    `json:"intent_reason"`
	EstimatedTokens      int       `json:"estimated_tokens"`
	HasTools             bool      `json:"has_tools"`
	Provider             string    `json:"provider"`
	Model                string    `json:"model"`
	Billing              string    `json:"billing"`
	BillingClass         string    `json:"billing_class"`
	BillingFallback      bool      `json:"billing_fallback"`
	Switched             bool      `json:"switched"`
	SwitchKind           string    `json:"switch_kind"`
	PreviousProvider     string    `json:"previous_provider"`
	PreviousModel        string    `json:"previous_model"`
	PreviousBillingClass string    `json:"previous_billing_class"`
	Score                int       `json:"score"`
	LatencyMs            int       `json:"latency_ms"`
	Status               int       `json:"status"`
	UpstreamError        bool      `json:"upstream_error"`
	BreakdownJSON        string    `json:"breakdown_json"`
	RejectedJSON         string    `json:"rejected_json"`
}

// RecordGatewayRouteEvent appends one route event. A zero CreatedAt lets the
// database stamp time::now().
func (s *Store) RecordGatewayRouteEvent(ctx context.Context, e GatewayRouteEvent) error {
	query := `CREATE gateway_route_event SET event_id = $eventID, endpoint = $endpoint,
		requested_model = $requestedModel, intent = $intent, intent_reason = $intentReason,
		estimated_tokens = $estimatedTokens, has_tools = $hasTools, provider = $provider,
		model = $model, billing = $billing, billing_class = $billingClass,
		billing_fallback = $billingFallback, switched = $switched, switch_kind = $switchKind,
		previous_provider = $previousProvider, previous_model = $previousModel,
		previous_billing_class = $previousBillingClass, score = $score, latency_ms = $latencyMs,
		status = $status, upstream_error = $upstreamError, breakdown_json = $breakdownJSON,
		rejected_json = $rejectedJSON`
	vars := map[string]any{
		"eventID":              e.EventID,
		"endpoint":             e.Endpoint,
		"requestedModel":       e.RequestedModel,
		"intent":               e.Intent,
		"intentReason":         e.IntentReason,
		"estimatedTokens":      e.EstimatedTokens,
		"hasTools":             e.HasTools,
		"provider":             e.Provider,
		"model":                e.Model,
		"billing":              e.Billing,
		"billingClass":         e.BillingClass,
		"billingFallback":      e.BillingFallback,
		"switched":             e.Switched,
		"switchKind":           e.SwitchKind,
		"previousProvider":     e.PreviousProvider,
		"previousModel":        e.PreviousModel,
		"previousBillingClass": e.PreviousBillingClass,
		"score":                e.Score,
		"latencyMs":            e.LatencyMs,
		"status":               e.Status,
		"upstreamError":        e.UpstreamError,
		"breakdownJSON":        e.BreakdownJSON,
		"rejectedJSON":         e.RejectedJSON,
	}
	if e.CreatedAt.IsZero() {
		query += ", created_at = time::now();"
	} else {
		query += ", created_at = $createdAt;"
		vars["createdAt"] = e.CreatedAt
	}
	if _, err := list[gatewayRouteEventRow](ctx, s.db, query, vars); err != nil {
		return fmt.Errorf("写入 gateway_route_event 失败: %w", err)
	}
	return nil
}

// GatewayRouteEventsSince returns route events at or after since in
// chronological order.
func (s *Store) GatewayRouteEventsSince(ctx context.Context, since time.Time) ([]GatewayRouteEvent, error) {
	rows, err := list[gatewayRouteEventRow](ctx, s.db, `
		SELECT created_at, event_id, endpoint, requested_model, intent, intent_reason,
		       estimated_tokens, has_tools, provider, model, billing, billing_class,
		       billing_fallback, switched, switch_kind, previous_provider, previous_model,
		       previous_billing_class, score, latency_ms, status, upstream_error,
		       breakdown_json, rejected_json
		FROM gateway_route_event WHERE created_at >= $since ORDER BY created_at ASC;`,
		map[string]any{"since": since})
	if err != nil {
		return nil, fmt.Errorf("读取 gateway_route_event 失败: %w", err)
	}
	out := make([]GatewayRouteEvent, 0, len(rows))
	for _, row := range rows {
		out = append(out, GatewayRouteEvent{
			CreatedAt:            row.CreatedAt,
			EventID:              row.EventID,
			Endpoint:             row.Endpoint,
			RequestedModel:       row.RequestedModel,
			Intent:               row.Intent,
			IntentReason:         row.IntentReason,
			EstimatedTokens:      row.EstimatedTokens,
			HasTools:             row.HasTools,
			Provider:             row.Provider,
			Model:                row.Model,
			Billing:              row.Billing,
			BillingClass:         row.BillingClass,
			BillingFallback:      row.BillingFallback,
			Switched:             row.Switched,
			SwitchKind:           row.SwitchKind,
			PreviousProvider:     row.PreviousProvider,
			PreviousModel:        row.PreviousModel,
			PreviousBillingClass: row.PreviousBillingClass,
			Score:                row.Score,
			LatencyMs:            row.LatencyMs,
			Status:               row.Status,
			UpstreamError:        row.UpstreamError,
			BreakdownJSON:        row.BreakdownJSON,
			RejectedJSON:         row.RejectedJSON,
		})
	}
	return out, nil
}

// PruneGatewayRouteEvents deletes route events created before before.
func (s *Store) PruneGatewayRouteEvents(ctx context.Context, before time.Time) error {
	if _, err := list[gatewayRouteEventRow](ctx, s.db, `
		DELETE gateway_route_event WHERE created_at < $before;`,
		map[string]any{"before": before}); err != nil {
		return fmt.Errorf("清理 gateway_route_event 失败: %w", err)
	}
	return nil
}
