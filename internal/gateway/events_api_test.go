package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/events"
)

type stubEventsService struct {
	list   events.ListResult
	item   events.Event
	srcs   []events.SourceStatus
	err    error
	last   events.ListFilter
	lastID string
	lastSt string
	lastSv string
	lastP  bool
}

func (s *stubEventsService) ListEvents(_ context.Context, f events.ListFilter) (events.ListResult, error) {
	s.last = f
	if s.err != nil {
		return events.ListResult{}, s.err
	}
	return s.list, nil
}

func (s *stubEventsService) GetEvent(_ context.Context, id string) (events.Event, error) {
	s.lastID = id
	if s.err != nil {
		return events.Event{}, s.err
	}
	return s.item, nil
}

func (s *stubEventsService) SetStatus(_ context.Context, id, status string) (events.Event, error) {
	s.lastID, s.lastSt = id, status
	if s.err != nil {
		return events.Event{}, s.err
	}
	ev := s.item
	ev.Status = status
	return ev, nil
}

func (s *stubEventsService) Sources() []events.SourceStatus { return s.srcs }

func (s *stubEventsService) SetPaused(_ context.Context, source string, paused bool) (events.SourceStatus, error) {
	s.lastSv, s.lastP = source, paused
	if s.err != nil {
		return events.SourceStatus{}, s.err
	}
	return events.SourceStatus{Source: source, State: events.StatePaused, Paused: paused}, nil
}

func (s *stubEventsService) Run(ctx context.Context) { <-ctx.Done() }

func newEventsTestHandler(stub *stubEventsService) http.Handler {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	if stub != nil {
		srv.SetEvents(stub)
	}
	return srv.routes()
}

func doEventsRequest(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestEventsRoutesDisabledWithoutService(t *testing.T) {
	h := newEventsTestHandler(nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/events/items"},
		{http.MethodGet, "/api/events/items/event_item:x"},
		{http.MethodPost, "/api/events/items/event_item:x/status"},
		{http.MethodGet, "/api/events/sources"},
		{http.MethodPost, "/api/events/sources/im/pause"},
		{http.MethodPost, "/api/events/sources/im/resume"},
	} {
		rec := doEventsRequest(t, h, tc.method, tc.path, "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d, want 503", tc.method, tc.path, rec.Code)
		}
		if got := decodeBody(t, rec.Body.Bytes())["error"]; got != "事件服务未启用" {
			t.Fatalf("%s %s error = %v", tc.method, tc.path, got)
		}
	}
}

func TestEventsListForwardsFilters(t *testing.T) {
	stub := &stubEventsService{list: events.ListResult{
		Items:      []events.Event{{ID: "event_item:a", Source: "im", Kind: events.KindIMGroupAt, Title: "hi"}},
		NextBefore: "cursor-1",
		Unread:     3,
	}}
	h := newEventsTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodGet,
		"/api/events/items?status=unread&source=im&kind=im_group_at&q=%20DB%20&before=c1&limit=20", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if stub.last.Status != "unread" || stub.last.Source != "im" || stub.last.Kind != "im_group_at" ||
		stub.last.Q != "DB" || stub.last.Before != "c1" || stub.last.Limit != 20 {
		t.Fatalf("filter not forwarded: %+v", stub.last)
	}
	body := decodeBody(t, rec.Body.Bytes())
	if body["next_before"] != "cursor-1" || body["unread"].(float64) != 3 {
		t.Fatalf("unexpected list body: %v", body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items = %v", body["items"])
	}
}

func TestEventsListValidation(t *testing.T) {
	h := newEventsTestHandler(&stubEventsService{})
	for _, path := range []string{
		"/api/events/items?status=bogus",
		"/api/events/items?limit=0",
		"/api/events/items?limit=abc",
	} {
		rec := doEventsRequest(t, h, http.MethodGet, path, "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", path, rec.Code)
		}
	}
	badCursor := newEventsTestHandler(&stubEventsService{err: events.ErrBadCursor})
	rec := doEventsRequest(t, badCursor, http.MethodGet, "/api/events/items?before=zzz", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d, want 400", rec.Code)
	}
	broken := newEventsTestHandler(&stubEventsService{err: errors.New("db down")})
	rec = doEventsRequest(t, broken, http.MethodGet, "/api/events/items", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("internal error status = %d, want 500", rec.Code)
	}
}

func TestEventsItemGet(t *testing.T) {
	stub := &stubEventsService{item: events.Event{ID: "event_item:a", Title: "t"}}
	h := newEventsTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodGet, "/api/events/items/event_item:a", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if stub.lastID != "event_item:a" {
		t.Fatalf("id = %q", stub.lastID)
	}
	if item, ok := decodeBody(t, rec.Body.Bytes())["item"].(map[string]any); !ok || item["title"] != "t" {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}

	missing := newEventsTestHandler(&stubEventsService{err: events.ErrNotFound})
	rec = doEventsRequest(t, missing, http.MethodGet, "/api/events/items/event_item:nope", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d, want 404", rec.Code)
	}
	if got := decodeBody(t, rec.Body.Bytes())["error"]; got != "事件不存在" {
		t.Fatalf("error = %v", got)
	}
}

func TestEventsItemStatus(t *testing.T) {
	stub := &stubEventsService{item: events.Event{ID: "event_item:a", Status: events.StatusUnread}}
	h := newEventsTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodPost, "/api/events/items/event_item:a/status", `{"status":"read"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if stub.lastID != "event_item:a" || stub.lastSt != "read" {
		t.Fatalf("not forwarded: %q %q", stub.lastID, stub.lastSt)
	}
	item, _ := decodeBody(t, rec.Body.Bytes())["item"].(map[string]any)
	if item["status"] != "read" {
		t.Fatalf("item status = %v", item)
	}

	rec = doEventsRequest(t, h, http.MethodPost, "/api/events/items/event_item:a/status", `{"status":"deleted"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status code = %d, want 400", rec.Code)
	}

	missing := newEventsTestHandler(&stubEventsService{err: events.ErrNotFound})
	rec = doEventsRequest(t, missing, http.MethodPost, "/api/events/items/event_item:x/status", `{"status":"ignored"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing status code = %d, want 404", rec.Code)
	}
}

func TestEventsSourcesAndPauseResume(t *testing.T) {
	stub := &stubEventsService{srcs: []events.SourceStatus{{Source: "im", State: events.StateConnected}}}
	h := newEventsTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodGet, "/api/events/sources", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Items []events.SourceStatus `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Items) != 1 || body.Items[0].Source != "im" || body.Items[0].State != events.StateConnected {
		t.Fatalf("unexpected sources: %+v", body.Items)
	}

	rec = doEventsRequest(t, h, http.MethodPost, "/api/events/sources/im/pause", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("pause status = %d body=%s", rec.Code, rec.Body.String())
	}
	if stub.lastSv != "im" || !stub.lastP {
		t.Fatalf("pause not forwarded: %q %v", stub.lastSv, stub.lastP)
	}
	rec = doEventsRequest(t, h, http.MethodPost, "/api/events/sources/oa/resume", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("resume status = %d", rec.Code)
	}
	if stub.lastSv != "oa" || stub.lastP {
		t.Fatalf("resume not forwarded: %q %v", stub.lastSv, stub.lastP)
	}
	rec = doEventsRequest(t, h, http.MethodPost, "/api/events/sources/twitter/pause", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown source status = %d, want 400", rec.Code)
	}
}
