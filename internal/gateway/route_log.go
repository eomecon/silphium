package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/router"
	"github.com/eomecon/silphium/internal/store"
)

const (
	routePersistTimeout = 2 * time.Second
	routeSwitchInitial  = "initial"
	routeSwitchNone     = "none"
)

// RouteEvent is one auto-route decision with its outcome, persisted to
// gateway_route_event for later analysis.
type RouteEvent struct {
	CreatedAt            time.Time          `json:"created_at"`
	EventID              string             `json:"event_id"`
	Endpoint             string             `json:"endpoint"`
	RequestedModel       string             `json:"requested_model"`
	Intent               string             `json:"intent"`
	IntentReason         string             `json:"intent_reason"`
	EstimatedTokens      int                `json:"estimated_tokens"`
	HasTools             bool               `json:"has_tools"`
	Provider             string             `json:"provider"`
	Model                string             `json:"model"`
	Billing              string             `json:"billing"`
	BillingClass         string             `json:"billing_class"`
	BillingFallback      bool               `json:"billing_fallback"`
	Switched             bool               `json:"switched"`
	SwitchKind           string             `json:"switch_kind"`
	PreviousProvider     string             `json:"previous_provider"`
	PreviousModel        string             `json:"previous_model"`
	PreviousBillingClass string             `json:"previous_billing_class"`
	Score                int                `json:"score"`
	Breakdown            []router.ScoreLine `json:"breakdown,omitempty"`
	Rejected             []router.Rejection `json:"rejected,omitempty"`
	LatencyMs            int                `json:"latency_ms"`
	Status               int                `json:"status"`
	UpstreamError        bool               `json:"upstream_error"`
}

// RouteEventStore persists route events. *store.Store implements it.
type RouteEventStore interface {
	RecordGatewayRouteEvent(ctx context.Context, e store.GatewayRouteEvent) error
	PruneGatewayRouteEvents(ctx context.Context, before time.Time) error
}

type routeEndpoint struct {
	valid        bool
	provider     string
	model        string
	billingClass string
}

type routeRecorder struct {
	stateMu sync.Mutex
	last    routeEndpoint

	storeMu sync.RWMutex
	store   RouteEventStore
}

func newRouteRecorder() *routeRecorder {
	return &routeRecorder{}
}

func (r *routeRecorder) setStore(rs RouteEventStore) {
	if r == nil {
		return
	}
	r.storeMu.Lock()
	r.store = rs
	r.storeMu.Unlock()
}

func (r *routeRecorder) currentStore() RouteEventStore {
	if r == nil {
		return nil
	}
	r.storeMu.RLock()
	defer r.storeMu.RUnlock()
	return r.store
}

// begin builds the route event for a chosen auto-route decision and records
// the switch relative to the previous auto-routed request.
func (r *routeRecorder) begin(endpoint, requestedModel string, d router.Decision) *RouteEvent {
	if r == nil || d.Chosen.Provider == "" {
		return nil
	}
	now := time.Now().UTC()
	event := &RouteEvent{
		CreatedAt:       now,
		EventID:         newRouteEventID(now),
		Endpoint:        endpoint,
		RequestedModel:  requestedModel,
		Intent:          string(d.Intent),
		IntentReason:    d.IntentReason,
		EstimatedTokens: d.EstimatedTokens,
		HasTools:        d.HasTools,
		Provider:        d.Chosen.Provider,
		Model:           d.Chosen.Model,
		Billing:         d.Billing,
		BillingClass:    d.BillingClass,
		BillingFallback: d.BillingFallback,
		Score:           d.Score,
		Breakdown:       d.Breakdown,
		Rejected:        d.Rejected,
	}

	r.stateMu.Lock()
	prev := r.last
	current := routeEndpoint{
		valid:        true,
		provider:     event.Provider,
		model:        event.Model,
		billingClass: event.BillingClass,
	}
	r.last = current
	r.stateMu.Unlock()

	event.SwitchKind, event.Switched = classifyRouteSwitch(prev, current, d.BillingFallback)
	if prev.valid {
		event.PreviousProvider = prev.provider
		event.PreviousModel = prev.model
		event.PreviousBillingClass = prev.billingClass
	}
	return event
}

func classifyRouteSwitch(prev, current routeEndpoint, billingFallback bool) (string, bool) {
	if !prev.valid {
		return routeSwitchInitial, false
	}
	if prev.provider == current.provider && prev.model == current.model &&
		prev.billingClass == current.billingClass {
		return routeSwitchNone, false
	}
	switch {
	case prev.billingClass == "coding_plan" && current.billingClass == "postpaid" && billingFallback:
		return "coding_plan_fallback", true
	case prev.billingClass == "postpaid" && current.billingClass == "coding_plan":
		return "coding_plan_recovery", true
	case prev.billingClass != current.billingClass:
		return "billing_switch", true
	default:
		return "model_switch", true
	}
}

func newRouteEventID(now time.Time) string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "re_" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("re_%d", now.UnixNano())
}

// publish persists the event to the database. Persistence is best-effort so
// logging failures never affect the client.
func (r *routeRecorder) publish(ev *RouteEvent) {
	if r == nil || ev == nil {
		return
	}
	if rs := r.currentStore(); rs != nil {
		ctx, cancel := context.WithTimeout(context.Background(), routePersistTimeout)
		defer cancel()
		if err := rs.RecordGatewayRouteEvent(ctx, routeEventToStore(*ev)); err != nil {
			fmt.Printf("gateway: persist route event: %v\n", err)
		}
	}
}

// SetRouteEventStore attaches the database sink for route events and prunes
// events older than the retention window.
func (s *Server) SetRouteEventStore(ctx context.Context, rs RouteEventStore) error {
	if rs == nil {
		return nil
	}
	if s.routeLog == nil {
		return fmt.Errorf("route recorder is not initialized")
	}
	if err := rs.PruneGatewayRouteEvents(ctx, time.Now().Add(-store.GatewayRouteEventTTL)); err != nil {
		return err
	}
	s.routeLog.setStore(rs)
	return nil
}

func (s *Server) currentRouteEventStore() RouteEventStore {
	if s.routeLog == nil {
		return nil
	}
	return s.routeLog.currentStore()
}

func (s *Server) pruneRouteEventHistory(ctx context.Context) {
	if s.routeLog == nil {
		return
	}
	s.routeLog.prune(ctx, time.Now().Add(-store.GatewayRouteEventTTL))
}

func (r *routeRecorder) prune(ctx context.Context, before time.Time) {
	rs := r.currentStore()
	if rs == nil {
		return
	}
	pctx, cancel := context.WithTimeout(ctx, usagePruneTimeout)
	defer cancel()
	if err := rs.PruneGatewayRouteEvents(pctx, before); err != nil {
		fmt.Printf("gateway: prune route events: %v\n", err)
	}
}

func routeEventToStore(ev RouteEvent) store.GatewayRouteEvent {
	return store.GatewayRouteEvent{
		CreatedAt:            ev.CreatedAt,
		EventID:              ev.EventID,
		Endpoint:             ev.Endpoint,
		RequestedModel:       ev.RequestedModel,
		Intent:               ev.Intent,
		IntentReason:         ev.IntentReason,
		EstimatedTokens:      ev.EstimatedTokens,
		HasTools:             ev.HasTools,
		Provider:             ev.Provider,
		Model:                ev.Model,
		Billing:              ev.Billing,
		BillingClass:         ev.BillingClass,
		BillingFallback:      ev.BillingFallback,
		Switched:             ev.Switched,
		SwitchKind:           ev.SwitchKind,
		PreviousProvider:     ev.PreviousProvider,
		PreviousModel:        ev.PreviousModel,
		PreviousBillingClass: ev.PreviousBillingClass,
		Score:                ev.Score,
		LatencyMs:            ev.LatencyMs,
		Status:               ev.Status,
		UpstreamError:        ev.UpstreamError,
		BreakdownJSON:        marshalRouteDetail(ev.Breakdown),
		RejectedJSON:         marshalRouteDetail(ev.Rejected),
	}
}

func marshalRouteDetail(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	switch string(raw) {
	case "null", "[]":
		return ""
	}
	return string(raw)
}
