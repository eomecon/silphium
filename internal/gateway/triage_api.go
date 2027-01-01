package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/eomecon/silphium/internal/triage"
)

// TriageService is the subset of *triage.Service the gateway needs.
type TriageService interface {
	Get(ctx context.Context, eventID string) (*triage.Triage, error)
	Rerun(ctx context.Context, eventID string) (triage.Triage, error)
	Decide(ctx context.Context, eventID string, in triage.DecisionInput) (triage.Triage, error)
	Send(ctx context.Context, eventID string) (triage.Triage, error)
	Run(ctx context.Context)
}

// SetTriage wires the triage service. nil keeps /api/triage/* answering 503
// (「研判服务未启用」).
func (s *Server) SetTriage(svc TriageService) {
	s.triage = svc
}

func triageServiceUnavailable(w http.ResponseWriter) {
	writeAPIError(w, http.StatusServiceUnavailable, "研判服务未启用")
}

// writeTriageError maps triage errors to HTTP statuses: validation → 400,
// missing event → 404, state conflicts → 409, everything else → 500.
func writeTriageError(w http.ResponseWriter, err error) {
	msg := err.Error()
	switch {
	case errors.Is(err, triage.ErrInvalid):
		writeAPIError(w, http.StatusBadRequest, strings.TrimPrefix(msg, triage.ErrInvalid.Error()+": "))
	case errors.Is(err, triage.ErrNotSendable):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, triage.ErrEventNotFound):
		writeAPIError(w, http.StatusNotFound, "事件不存在")
	case errors.Is(err, triage.ErrNoTriage), errors.Is(err, triage.ErrNotDone), errors.Is(err, triage.ErrFailed),
		errors.Is(err, triage.ErrRunning), errors.Is(err, triage.ErrClosed), errors.Is(err, triage.ErrChanged),
		errors.Is(err, triage.ErrCannotSend), errors.Is(err, triage.ErrSendState), errors.Is(err, triage.ErrNotInScope),
		errors.Is(err, triage.ErrConflict):
		writeAPIError(w, http.StatusConflict, msg)
	default:
		writeAPIError(w, http.StatusInternalServerError, msg)
	}
}

// handleTriageGet returns the current triage of an event, or {"item":null}
// when it has none (GET /api/triage/items/{eventId}).
func (s *Server) handleTriageGet(w http.ResponseWriter, r *http.Request) {
	if s.triage == nil {
		triageServiceUnavailable(w)
		return
	}
	item, err := s.triage.Get(r.Context(), r.PathValue("eventId"))
	if err != nil {
		writeTriageError(w, err)
		return
	}
	if item == nil {
		writeAPIJSON(w, http.StatusOK, map[string]any{"item": nil})
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"item": item})
}

// handleTriageRerun starts a fresh triage run for a not-closed event
// (POST /api/triage/items/{eventId}/rerun) → 202 {"item": Triage}.
func (s *Server) handleTriageRerun(w http.ResponseWriter, r *http.Request) {
	if s.triage == nil {
		triageServiceUnavailable(w)
		return
	}
	item, err := s.triage.Rerun(r.Context(), r.PathValue("eventId"))
	if err != nil {
		writeTriageError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusAccepted, map[string]any{"item": item})
}

type triageDecisionInput struct {
	Decision    string  `json:"decision"`
	Draft       *string `json:"draft"`
	Category    *string `json:"category"`
	CategoryDef *string `json:"category_def"`
	Verdict     *string `json:"verdict"`
}

// handleTriageDecision records the human decision — adopted, corrected or
// ignored — and closes the triage (POST /api/triage/items/{eventId}/decision).
func (s *Server) handleTriageDecision(w http.ResponseWriter, r *http.Request) {
	if s.triage == nil {
		triageServiceUnavailable(w)
		return
	}
	var in triageDecisionInput
	if !decodeAPIJSON(w, r, &in) {
		return
	}
	item, err := s.triage.Decide(r.Context(), r.PathValue("eventId"), triage.DecisionInput{
		Decision: in.Decision, Draft: in.Draft, Category: in.Category,
		CategoryDef: in.CategoryDef, Verdict: in.Verdict,
	})
	if err != nil {
		writeTriageError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"item": item})
}

// handleTriageSend sends the final answer back to the event's own
// conversation (POST /api/triage/items/{eventId}/send). A send failure is not
// an HTTP error: the item comes back with send_state=failed and send_error.
func (s *Server) handleTriageSend(w http.ResponseWriter, r *http.Request) {
	if s.triage == nil {
		triageServiceUnavailable(w)
		return
	}
	item, err := s.triage.Send(r.Context(), r.PathValue("eventId"))
	if err != nil {
		writeTriageError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"item": item})
}
