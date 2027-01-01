package gateway

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/events"
)

// EventsService is the subset of *events.Service the gateway needs.
type EventsService interface {
	ListEvents(ctx context.Context, f events.ListFilter) (events.ListResult, error)
	GetEvent(ctx context.Context, id string) (events.Event, error)
	SetStatus(ctx context.Context, id, status string) (events.Event, error)
	Sources() []events.SourceStatus
	SetPaused(ctx context.Context, source string, paused bool) (events.SourceStatus, error)
	Run(ctx context.Context)
}

// SetEvents wires the event inbox service. nil keeps /api/events/* answering
// 503 (the page then shows 「事件服务未启用」).
func (s *Server) SetEvents(svc EventsService) {
	s.events = svc
}

func eventsServiceUnavailable(w http.ResponseWriter) {
	writeAPIError(w, http.StatusServiceUnavailable, "事件服务未启用")
}

// handleEventsItems lists events (GET /api/events/items).
func (s *Server) handleEventsItems(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		eventsServiceUnavailable(w)
		return
	}
	q := r.URL.Query()
	status := strings.TrimSpace(q.Get("status"))
	switch status {
	case "", events.StatusActive, events.StatusUnread, events.StatusRead, events.StatusIgnored:
	default:
		writeAPIError(w, http.StatusBadRequest, "status 只能是 active、unread、read 或 ignored")
		return
	}
	triageFilter := strings.TrimSpace(q.Get("triage"))
	if !events.ValidTriageFilter(triageFilter) {
		writeAPIError(w, http.StatusBadRequest, "triage 只能是 deciding、closed 或 none")
		return
	}
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeAPIError(w, http.StatusBadRequest, "limit 必须是正整数")
			return
		}
		limit = n
	}
	res, err := s.events.ListEvents(r.Context(), events.ListFilter{
		Status: status, Source: strings.TrimSpace(q.Get("source")), Kind: strings.TrimSpace(q.Get("kind")),
		Q: strings.TrimSpace(q.Get("q")), Triage: triageFilter,
		Before: strings.TrimSpace(q.Get("before")), Limit: limit,
	})
	if err != nil {
		if errors.Is(err, events.ErrBadCursor) {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, res)
}

// handleEventsItem returns one event (GET /api/events/items/{id}).
func (s *Server) handleEventsItem(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		eventsServiceUnavailable(w)
		return
	}
	ev, err := s.events.GetEvent(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, events.ErrNotFound) {
			writeAPIError(w, http.StatusNotFound, "事件不存在")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"item": ev})
}

type eventStatusInput struct {
	Status string `json:"status"`
}

// handleEventsItemStatus changes an event's status (POST /api/events/items/{id}/status).
func (s *Server) handleEventsItemStatus(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		eventsServiceUnavailable(w)
		return
	}
	var in eventStatusInput
	if !decodeAPIJSON(w, r, &in) {
		return
	}
	if !events.ValidStatus(in.Status) {
		writeAPIError(w, http.StatusBadRequest, "status 只能是 unread、read 或 ignored")
		return
	}
	ev, err := s.events.SetStatus(r.Context(), r.PathValue("id"), in.Status)
	if err != nil {
		if errors.Is(err, events.ErrNotFound) {
			writeAPIError(w, http.StatusNotFound, "事件不存在")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"item": ev})
}

// handleEventsSources lists the three sources with runtime state
// (GET /api/events/sources).
func (s *Server) handleEventsSources(w http.ResponseWriter, r *http.Request) {
	if s.events == nil {
		eventsServiceUnavailable(w)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"items": s.events.Sources()})
}

// handleEventsSourcePause pauses a source (POST /api/events/sources/{source}/pause).
func (s *Server) handleEventsSourcePause(w http.ResponseWriter, r *http.Request) {
	s.setEventsSourcePaused(w, r, true)
}

// handleEventsSourceResume resumes a source (POST /api/events/sources/{source}/resume).
func (s *Server) handleEventsSourceResume(w http.ResponseWriter, r *http.Request) {
	s.setEventsSourcePaused(w, r, false)
}

func (s *Server) setEventsSourcePaused(w http.ResponseWriter, r *http.Request, paused bool) {
	if s.events == nil {
		eventsServiceUnavailable(w)
		return
	}
	source := strings.TrimSpace(r.PathValue("source"))
	if !events.ValidSource(source) {
		writeAPIError(w, http.StatusBadRequest, "未知来源: "+source)
		return
	}
	st, err := s.events.SetPaused(r.Context(), source, paused)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"source": st})
}
