package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/eomecon/silphium/internal/events"
	"github.com/eomecon/silphium/internal/triage"
)

type stubTriageService struct {
	item      *triage.Triage
	err       error
	lastEvent string
	lastIn    triage.DecisionInput
	calls     int
}

func (s *stubTriageService) Get(_ context.Context, eventID string) (*triage.Triage, error) {
	s.lastEvent = eventID
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return s.item, nil
}

func (s *stubTriageService) Rerun(_ context.Context, eventID string) (triage.Triage, error) {
	s.lastEvent = eventID
	if s.err != nil {
		return triage.Triage{}, s.err
	}
	if s.item == nil {
		return triage.Triage{State: triage.StateRunning, Current: true}, nil
	}
	return *s.item, nil
}

func (s *stubTriageService) Decide(_ context.Context, eventID string, in triage.DecisionInput) (triage.Triage, error) {
	s.lastEvent, s.lastIn = eventID, in
	if s.err != nil {
		return triage.Triage{}, s.err
	}
	if s.item == nil {
		return triage.Triage{}, triage.ErrNoTriage
	}
	return *s.item, nil
}

func (s *stubTriageService) Send(_ context.Context, eventID string) (triage.Triage, error) {
	s.lastEvent = eventID
	if s.err != nil {
		return triage.Triage{}, s.err
	}
	if s.item == nil {
		return triage.Triage{}, triage.ErrNoTriage
	}
	return *s.item, nil
}

func (s *stubTriageService) Run(ctx context.Context) { <-ctx.Done() }

func newTriageTestHandler(stub *stubTriageService) http.Handler {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	if stub != nil {
		srv.SetTriage(stub)
	}
	return srv.routes()
}

func sampleTriage() *triage.Triage {
	return &triage.Triage{
		ID: "triage:tr_x", EventID: "event_item:evt_x", EventKind: "im_private",
		State: triage.StateDone, Current: true, Category: "数据库连接地址",
		CategoryDef: "问某个环境数据库的地址或端口",
		Evidence: []triage.Evidence{{Type: triage.EvidenceCMDB, RefID: "ci:db_prod", Title: "prod mysql",
			Value: "address=10.0.0.8:3306", Version: "2027-01-01T03:00:00Z", Note: "主库地址"}},
		Draft: "生产库地址是 10.0.0.8:3306。",
		Metrics: triage.Metrics{Same7d: 3, Same30d: 3, SameTotal: 3, ConsecutiveDays: 2,
			LastCase:      &triage.LastCase{Decision: triage.DecisionAdopted, Answer: "生产库地址是 10.0.0.8:3306。"},
			SourceCompare: triage.CompareUnchanged},
		Checks:  []triage.Check{{Code: "C1", Pass: true}, {Code: "C4", Pass: true, Detail: "未变"}},
		Verdict: triage.VerdictYes, AIVerdict: triage.VerdictYes, Decision: triage.DecisionOpen,
		Corrections: []triage.Correction{}, SendState: triage.SendNotSent,
	}
}

func TestTriageRoutesDisabledWithoutService(t *testing.T) {
	h := newTriageTestHandler(nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/triage/items/event_item:evt_x"},
		{http.MethodPost, "/api/triage/items/event_item:evt_x/rerun"},
		{http.MethodPost, "/api/triage/items/event_item:evt_x/decision"},
		{http.MethodPost, "/api/triage/items/event_item:evt_x/send"},
	} {
		rec := doEventsRequest(t, h, tc.method, tc.path, "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d, want 503", tc.method, tc.path, rec.Code)
		}
		if got := decodeBody(t, rec.Body.Bytes())["error"]; got != "研判服务未启用" {
			t.Fatalf("%s %s error = %v", tc.method, tc.path, got)
		}
	}
}

func TestTriageGetItemAndNull(t *testing.T) {
	stub := &stubTriageService{item: sampleTriage()}
	h := newTriageTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodGet, "/api/triage/items/event_item:evt_x", "")
	if rec.Code != http.StatusOK || stub.lastEvent != "event_item:evt_x" {
		t.Fatalf("status = %d event = %q", rec.Code, stub.lastEvent)
	}
	body := decodeBody(t, rec.Body.Bytes())
	item, _ := body["item"].(map[string]any)
	if item == nil || item["category"] != "数据库连接地址" || item["verdict"] != "yes" || item["send_state"] != "not_sent" {
		t.Fatalf("item = %v", body["item"])
	}
	if _, ok := item["triage_state"]; ok {
		t.Errorf("triage response must not carry the list-only triage_state")
	}
	evidence, _ := item["evidence"].([]any)
	if len(evidence) != 1 {
		t.Fatalf("evidence = %v", item["evidence"])
	}

	// No triage yet → {"item":null}.
	stub.item = nil
	rec = doEventsRequest(t, h, http.MethodGet, "/api/triage/items/event_item:evt_x", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("null status = %d", rec.Code)
	}
	body = decodeBody(t, rec.Body.Bytes())
	if v, ok := body["item"]; !ok || v != nil {
		t.Fatalf("want item null, got %v", body)
	}
}

func TestTriageErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		code int
		msg  string
	}{
		{triage.ErrEventNotFound, http.StatusNotFound, "事件不存在"},
		{triage.ErrNoTriage, http.StatusConflict, "还没有可决定的研判"},
		{triage.ErrRunning, http.StatusConflict, "研判尚未完成"},
		{triage.ErrNotDone, http.StatusConflict, "研判尚未完成"},
		{triage.ErrFailed, http.StatusConflict, "研判失败，请先重试"},
		{triage.ErrClosed, http.StatusConflict, "事件已结案"},
		{triage.ErrCannotSend, http.StatusConflict, "采纳或纠正后才能发送"},
		{triage.ErrNotInScope, http.StatusConflict, "该类型事件不研判"},
		{triage.ErrNotSendable, http.StatusBadRequest, "该来源本期不发送"},
		{fmt.Errorf("%w: decision 只能是 adopted、corrected 或 ignored", triage.ErrInvalid), http.StatusBadRequest, "decision 只能是 adopted、corrected 或 ignored"},
		{errors.New("数据库炸了"), http.StatusInternalServerError, "数据库炸了"},
	}
	for _, tc := range cases {
		stub := &stubTriageService{err: tc.err}
		h := newTriageTestHandler(stub)
		rec := doEventsRequest(t, h, http.MethodGet, "/api/triage/items/event_item:evt_x", "")
		if rec.Code != tc.code {
			t.Errorf("GET err %v → status %d, want %d", tc.err, rec.Code, tc.code)
			continue
		}
		if got := decodeBody(t, rec.Body.Bytes())["error"]; got != tc.msg {
			t.Errorf("GET err %v → error %v, want %q", tc.err, got, tc.msg)
		}
	}
}

func TestTriageRerunReturns202(t *testing.T) {
	stub := &stubTriageService{item: sampleTriage()}
	stub.item.State = triage.StateRunning
	h := newTriageTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodPost, "/api/triage/items/event_item:evt_y/rerun", "")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if stub.lastEvent != "event_item:evt_y" {
		t.Errorf("event = %q", stub.lastEvent)
	}
	item, _ := decodeBody(t, rec.Body.Bytes())["item"].(map[string]any)
	if item == nil || item["state"] != "running" {
		t.Fatalf("item = %v", item)
	}
}

func TestTriageDecisionForwardsCorrections(t *testing.T) {
	stub := &stubTriageService{item: sampleTriage()}
	stub.item.Decision = triage.DecisionCorrected
	h := newTriageTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodPost, "/api/triage/items/event_item:evt_x/decision",
		`{"decision":"corrected","draft":"改后的答复","category":"新归类","verdict":"unknown"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	in := stub.lastIn
	if in.Decision != triage.DecisionCorrected || in.Draft == nil || *in.Draft != "改后的答复" ||
		in.Category == nil || *in.Category != "新归类" || in.Verdict == nil || *in.Verdict != "unknown" || in.CategoryDef != nil {
		t.Errorf("forwarded input = %+v", in)
	}
	item, _ := decodeBody(t, rec.Body.Bytes())["item"].(map[string]any)
	if item == nil || item["decision"] != "corrected" {
		t.Fatalf("item = %v", item)
	}

	// Bad content type / malformed body → 415 / 400, service untouched.
	rec = doEventsRequest(t, h, http.MethodPost, "/api/triage/items/event_item:evt_x/decision", "")
	if rec.Code == http.StatusOK {
		t.Fatalf("empty body without JSON should not succeed")
	}
	stub.lastIn = triage.DecisionInput{}
	rec = doEventsRequest(t, h, http.MethodPost, "/api/triage/items/event_item:evt_x/decision",
		`{"decision":"adopted","bogus":1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d", rec.Code)
	}
	if stub.lastIn.Decision != "" {
		t.Errorf("service must not be called on bad body")
	}
}

func TestTriageSendReturnsItemWithFailureState(t *testing.T) {
	stub := &stubTriageService{item: sampleTriage()}
	stub.item.Decision = triage.DecisionAdopted
	stub.item.SendState = triage.SendFailed
	stub.item.SendError = "dws 发送失败: exit status 4"
	h := newTriageTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodPost, "/api/triage/items/event_item:evt_x/send", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	item, _ := decodeBody(t, rec.Body.Bytes())["item"].(map[string]any)
	if item == nil || item["send_state"] != "failed" || item["send_error"] != "dws 发送失败: exit status 4" {
		t.Fatalf("item = %v", item)
	}
}

func TestEventsListForwardsTriageFilter(t *testing.T) {
	stub := &stubEventsService{list: events.ListResult{Items: []events.Event{}}}
	h := newEventsTestHandler(stub)
	rec := doEventsRequest(t, h, http.MethodGet, "/api/events/items?triage=deciding", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if stub.last.Triage != events.TriageDeciding {
		t.Errorf("forwarded triage = %q, want deciding", stub.last.Triage)
	}
	rec = doEventsRequest(t, h, http.MethodGet, "/api/events/items?triage=bogus", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid triage status = %d, want 400", rec.Code)
	}
	if got := decodeBody(t, rec.Body.Bytes())["error"]; got != "triage 只能是 deciding、closed 或 none" {
		t.Errorf("invalid triage error = %v", got)
	}
}
