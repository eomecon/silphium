package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/eomecon/silphium/internal/integrations"
)

type stubIntegrationsService struct {
	item       integrations.Integration
	items      []integrations.Integration
	err        error
	lastAction string
	lastID     string
	stopped    bool
}

func (s *stubIntegrationsService) List(_ context.Context) []integrations.Integration {
	return s.items
}

func (s *stubIntegrationsService) Get(_ context.Context, id string) (integrations.Integration, error) {
	s.lastAction, s.lastID = "get", id
	if s.err != nil {
		return integrations.Integration{}, s.err
	}
	return s.item, nil
}

func (s *stubIntegrationsService) StartInstall(_ context.Context, id string) (integrations.Integration, error) {
	s.lastAction, s.lastID = "install", id
	if s.err != nil {
		return integrations.Integration{}, s.err
	}
	return s.item, nil
}

func (s *stubIntegrationsService) StartLogin(_ context.Context, id string) (integrations.Integration, error) {
	s.lastAction, s.lastID = "login", id
	if s.err != nil {
		return integrations.Integration{}, s.err
	}
	return s.item, nil
}

func (s *stubIntegrationsService) CancelLogin(_ context.Context, id string) (integrations.Integration, error) {
	s.lastAction, s.lastID = "cancel", id
	if s.err != nil {
		return integrations.Integration{}, s.err
	}
	return s.item, nil
}

func (s *stubIntegrationsService) Logout(_ context.Context, id string) (integrations.Integration, error) {
	s.lastAction, s.lastID = "logout", id
	if s.err != nil {
		return integrations.Integration{}, s.err
	}
	return s.item, nil
}

func (s *stubIntegrationsService) Stop() { s.stopped = true }

func newIntegrationsTestHandler(stub *stubIntegrationsService) http.Handler {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	if stub != nil {
		srv.SetIntegrations(stub)
	}
	return srv.routes()
}

func TestIntegrationsRoutesDisabledWithoutService(t *testing.T) {
	h := newIntegrationsTestHandler(nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/integrations"},
		{http.MethodGet, "/api/integrations/dingtalk"},
		{http.MethodPost, "/api/integrations/dingtalk/install"},
		{http.MethodPost, "/api/integrations/dingtalk/login"},
		{http.MethodPost, "/api/integrations/dingtalk/login/cancel"},
		{http.MethodPost, "/api/integrations/dingtalk/logout"},
	} {
		rec := doEventsRequest(t, h, tc.method, tc.path, "")
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s %s status = %d, want 503", tc.method, tc.path, rec.Code)
		}
		if got := decodeBody(t, rec.Body.Bytes())["error"]; got != "平台集成服务未启用" {
			t.Fatalf("%s %s error = %v", tc.method, tc.path, got)
		}
	}
}

func TestIntegrationsListAndGet(t *testing.T) {
	item := integrations.Integration{ID: integrations.DingTalkID, Name: "钉钉", Version: "v1.0.74"}
	stub := &stubIntegrationsService{item: item, items: []integrations.Integration{item}}
	h := newIntegrationsTestHandler(stub)

	rec := doEventsRequest(t, h, http.MethodGet, "/api/integrations", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d", rec.Code)
	}
	body := decodeBody(t, rec.Body.Bytes())
	items, ok := body["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("list body = %v", body)
	}

	rec = doEventsRequest(t, h, http.MethodGet, "/api/integrations/dingtalk", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d", rec.Code)
	}
	got, ok := decodeBody(t, rec.Body.Bytes())["item"].(map[string]any)
	if !ok || got["id"] != "dingtalk" || got["version"] != "v1.0.74" {
		t.Fatalf("get body = %v", got)
	}
	if stub.lastAction != "get" || stub.lastID != "dingtalk" {
		t.Errorf("forwarded = %s %s", stub.lastAction, stub.lastID)
	}
}

func TestIntegrationsActionForwarding(t *testing.T) {
	stub := &stubIntegrationsService{item: integrations.Integration{ID: integrations.DingTalkID}}
	h := newIntegrationsTestHandler(stub)
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/integrations/dingtalk/install", "install"},
		{"/api/integrations/dingtalk/login", "login"},
		{"/api/integrations/dingtalk/login/cancel", "cancel"},
		{"/api/integrations/dingtalk/logout", "logout"},
	} {
		rec := doEventsRequest(t, h, http.MethodPost, tc.path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.path, rec.Code)
		}
		if stub.lastAction != tc.want || stub.lastID != "dingtalk" {
			t.Errorf("%s forwarded = %s %s", tc.path, stub.lastAction, stub.lastID)
		}
	}
}

func TestIntegrationsErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		path     string
		method   string
		wantCode int
		wantMsg  string
	}{
		{"unknown get", integrations.ErrNotFound, "/api/integrations/nope", http.MethodGet, http.StatusNotFound, "未知集成"},
		{"unknown install", integrations.ErrNotFound, "/api/integrations/nope/install", http.MethodPost, http.StatusNotFound, "未知集成"},
		{"unknown login", integrations.ErrNotFound, "/api/integrations/nope/login", http.MethodPost, http.StatusNotFound, "未知集成"},
		{"login without dws", integrations.ErrDWSMissing, "/api/integrations/dingtalk/login", http.MethodPost, http.StatusBadRequest, "未找到 dws，请先下载"},
		{"cancel without login", integrations.ErrNoPendingLogin, "/api/integrations/dingtalk/login/cancel", http.MethodPost, http.StatusBadRequest, "没有等待中的登录"},
		{"unknown logout", integrations.ErrNotFound, "/api/integrations/nope/logout", http.MethodPost, http.StatusNotFound, "未知集成"},
		{"logout failed", fmt.Errorf("%w：dws auth logout 退出：exit status 1", integrations.ErrLogoutFailed), "/api/integrations/dingtalk/logout", http.MethodPost, http.StatusBadGateway, "退出登录失败：dws auth logout 退出：exit status 1"},
		{"other", errors.New("boom"), "/api/integrations/dingtalk", http.MethodGet, http.StatusInternalServerError, "boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubIntegrationsService{err: tc.err}
			h := newIntegrationsTestHandler(stub)
			rec := doEventsRequest(t, h, tc.method, tc.path, "")
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantCode)
			}
			if got := decodeBody(t, rec.Body.Bytes())["error"]; got != tc.wantMsg {
				t.Fatalf("error = %v, want %q", got, tc.wantMsg)
			}
		})
	}
}
