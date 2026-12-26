package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/orchestrator"
	"github.com/eomecon/silphium/internal/sdlc"
)

type fakeSDLC struct {
	mu sync.Mutex

	items     []sdlc.WorkItem
	detail    orchestrator.WorkItemDetail
	item      sdlc.WorkItem
	gate      sdlc.Gate
	events    []sdlc.DispatchEvent
	templates []sdlc.WorkflowTemplate
	bots      []sdlc.Bot
	bot       sdlc.Bot
	skills    []sdlc.Skill
	skillsErr error
	servers   []sdlc.MCPServer
	server    sdlc.MCPServer
	mcpErr    error
	profiles  []sdlc.DriverProfile
	drivers   []driver.Descriptor
	prompt    sdlc.PromptVersion
	versions  []sdlc.PromptVersion
	hub       *orchestrator.Hub

	listErr, createErr, detailErr, startErr, retryErr, cancelErr, gateErr error
	dispatchEventsErr, templatesErr, botsErr, profilesErr                 error
	botErr, promptErr, promptVersionsErr                                  error

	lastCreate   orchestrator.CreateInput
	lastBotInput orchestrator.BotInput
	lastMCPInput orchestrator.MCPInput
	lastMCPKey   string
	lastBotKey   string
	lastAction   string
	lastGateID   string
	lastApprove  bool
	lastNote     string
	lastBy       string
}

func newFakeSDLC() *fakeSDLC {
	return &fakeSDLC{hub: orchestrator.NewHub()}
}

func (f *fakeSDLC) ListWorkItems(context.Context) ([]sdlc.WorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.items, f.listErr
}

func (f *fakeSDLC) CreateWorkItem(_ context.Context, in orchestrator.CreateInput) (sdlc.WorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastCreate = in
	return f.item, f.createErr
}

func (f *fakeSDLC) GetDetail(context.Context, string) (orchestrator.WorkItemDetail, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.detail, f.detailErr
}

func (f *fakeSDLC) Start(_ context.Context, id string) (sdlc.WorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAction = "start:" + id
	return f.item, f.startErr
}

func (f *fakeSDLC) Retry(_ context.Context, id string) (sdlc.WorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAction = "retry:" + id
	return f.item, f.retryErr
}

func (f *fakeSDLC) Cancel(_ context.Context, id string) (sdlc.WorkItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAction = "cancel:" + id
	return f.item, f.cancelErr
}

func (f *fakeSDLC) DecideGate(_ context.Context, gateID string, approve bool, note, by string) (sdlc.Gate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastGateID = gateID
	f.lastApprove = approve
	f.lastNote = note
	f.lastBy = by
	return f.gate, f.gateErr
}

func (f *fakeSDLC) DispatchEvents(context.Context, string) ([]sdlc.DispatchEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.events, f.dispatchEventsErr
}

func (f *fakeSDLC) WorkflowTemplates(context.Context) ([]sdlc.WorkflowTemplate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.templates, f.templatesErr
}

func (f *fakeSDLC) Bots(context.Context) ([]sdlc.Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bots, f.botsErr
}

func (f *fakeSDLC) CreateBot(_ context.Context, in orchestrator.BotInput) (sdlc.Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastBotInput = in
	return f.bot, f.botErr
}

func (f *fakeSDLC) UpdateBot(_ context.Context, key string, in orchestrator.BotInput) (sdlc.Bot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastBotKey = key
	f.lastBotInput = in
	return f.bot, f.botErr
}

func (f *fakeSDLC) DeleteBot(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastBotKey = key
	return f.botErr
}

func (f *fakeSDLC) Skills(context.Context) ([]sdlc.Skill, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.skills, f.skillsErr
}

func (f *fakeSDLC) MCPServers(context.Context) ([]sdlc.MCPServer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.servers, f.mcpErr
}

func (f *fakeSDLC) CreateMCPServer(_ context.Context, in orchestrator.MCPInput) (sdlc.MCPServer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastMCPInput = in
	return f.server, f.mcpErr
}

func (f *fakeSDLC) UpdateMCPServer(_ context.Context, key string, in orchestrator.MCPInput) (sdlc.MCPServer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastMCPKey = key
	f.lastMCPInput = in
	return f.server, f.mcpErr
}

func (f *fakeSDLC) DeleteMCPServer(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastMCPKey = key
	return f.mcpErr
}

func (f *fakeSDLC) DriverProfiles(context.Context) ([]sdlc.DriverProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.profiles, f.profilesErr
}

func (f *fakeSDLC) Drivers() []driver.Descriptor { return f.drivers }

func (f *fakeSDLC) PromptVersion(context.Context, string) (sdlc.PromptVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prompt, f.promptErr
}

func (f *fakeSDLC) PromptVersions(context.Context, string) ([]sdlc.PromptVersion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.versions, f.promptVersionsErr
}

func (f *fakeSDLC) Hub() *orchestrator.Hub { return f.hub }

func newSDLCTestServer(svc SDLCService) *Server {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	s.SetSDLCEngine(svc)
	return s
}

func TestSDLCRequiresEngine(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	h := s.routes()
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/sdlc/work-items"},
		{http.MethodPost, "/api/sdlc/work-items"},
		{http.MethodGet, "/api/sdlc/work-items/wi1"},
		{http.MethodPost, "/api/sdlc/work-items/wi1/start"},
		{http.MethodPost, "/api/sdlc/gates/g1/decide"},
		{http.MethodGet, "/api/sdlc/events"},
		{http.MethodGet, "/api/sdlc/dispatches/d1/events"},
		{http.MethodGet, "/api/sdlc/templates"},
		{http.MethodGet, "/api/sdlc/bots"},
		{http.MethodPost, "/api/sdlc/bots"},
		{http.MethodPut, "/api/sdlc/bots/developer"},
		{http.MethodDelete, "/api/sdlc/bots/developer"},
		{http.MethodGet, "/api/sdlc/skills"},
		{http.MethodGet, "/api/sdlc/mcp"},
		{http.MethodPost, "/api/sdlc/mcp"},
		{http.MethodPut, "/api/sdlc/mcp/fs"},
		{http.MethodDelete, "/api/sdlc/mcp/fs"},
		{http.MethodGet, "/api/sdlc/drivers"},
		{http.MethodGet, "/api/sdlc/prompts"},
		{http.MethodGet, "/api/sdlc/prompts/p1"},
	} {
		w := doChatRequest(h, tc.method, tc.path, `{}`, nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s status = %d, want 503", tc.method, tc.path, w.Code)
		}
	}
}

func TestSDLCWorkItemsAPI(t *testing.T) {
	svc := newFakeSDLC()
	s := newSDLCTestServer(svc)
	h := s.routes()

	svc.items = []sdlc.WorkItem{{ID: "wi1", Title: "修复"}}
	w := doChatRequest(h, http.MethodGet, "/api/sdlc/work-items", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"work_items"`) || !strings.Contains(w.Body.String(), "wi1") {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	svc.items = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/work-items", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"work_items":[]`) {
		t.Fatalf("empty list body=%s", w.Body.String())
	}
	svc.listErr = errors.New("boom")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/work-items", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("list error status=%d", w.Code)
	}
	svc.listErr = nil

	svc.item = sdlc.WorkItem{ID: "wi2", Title: "新任务", Status: sdlc.StatusOpen, Type: sdlc.TypeBugfix, WorkflowKey: "bugfix"}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":"新任务","description":"d","workspace":"/tmp","type":"bugfix","workflow_key":"bugfix"}`, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	if svc.lastCreate.Title != "新任务" || svc.lastCreate.Workspace != "/tmp" || svc.lastCreate.Type != sdlc.TypeBugfix || svc.lastCreate.WorkflowKey != "bugfix" {
		t.Fatalf("create input = %+v", svc.lastCreate)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON status=%d", w.Code)
	}
	svc.createErr = orchestrator.ErrInvalidInput
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":""}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid create status=%d", w.Code)
	}
	svc.createErr = orchestrator.ErrInvalidState
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":"x"}`, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("conflict status=%d", w.Code)
	}
	svc.createErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":"x"}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("not found status=%d", w.Code)
	}
	svc.createErr = orchestrator.ErrClosed
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":"x"}`, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed status=%d", w.Code)
	}
	svc.createErr = errors.New("db down")
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":"x"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("generic error status=%d", w.Code)
	}
	svc.createErr = nil
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items", `{"title":"x"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross origin status=%d", w.Code)
	}
}

func TestSDLCWorkItemDetailAndActions(t *testing.T) {
	svc := newFakeSDLC()
	svc.detail = orchestrator.WorkItemDetail{WorkItem: sdlc.WorkItem{ID: "wi1"}, StageRuns: []sdlc.StageRun{{ID: "sr1"}}}
	svc.item = sdlc.WorkItem{ID: "wi1", Status: sdlc.StatusInProgress}
	s := newSDLCTestServer(svc)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/sdlc/work-items/wi1", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"work_item"`) || !strings.Contains(w.Body.String(), "sr1") {
		t.Fatalf("detail status=%d body=%s", w.Code, w.Body.String())
	}
	svc.detailErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/work-items/missing", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("detail missing status=%d", w.Code)
	}
	svc.detailErr = nil

	for _, tc := range []struct {
		path   string
		expect string
	}{
		{"/api/sdlc/work-items/wi1/start", "start:wi1"},
		{"/api/sdlc/work-items/wi1/retry", "retry:wi1"},
		{"/api/sdlc/work-items/wi1/cancel", "cancel:wi1"},
	} {
		w = doChatRequest(h, http.MethodPost, tc.path, "", nil)
		if w.Code != http.StatusOK || svc.lastAction != tc.expect || !strings.Contains(w.Body.String(), `"work_item"`) {
			t.Fatalf("action %s status=%d body=%s last=%s", tc.path, w.Code, w.Body.String(), svc.lastAction)
		}
	}
	svc.startErr = orchestrator.ErrInvalidState
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items/wi1/start", "", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("start conflict status=%d", w.Code)
	}
	svc.startErr = nil
	svc.retryErr = orchestrator.ErrActiveRun
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items/wi1/retry", "", nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("retry active status=%d", w.Code)
	}
	svc.retryErr = nil
	svc.cancelErr = errors.New("cancel failed")
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items/wi1/cancel", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("cancel error status=%d", w.Code)
	}
	svc.cancelErr = nil
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items/wi1/explode", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown action status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/work-items/wi1/start", "", func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross origin action status=%d", w.Code)
	}
}

func TestSDLCGateDecideAPI(t *testing.T) {
	svc := newFakeSDLC()
	svc.gate = sdlc.Gate{ID: "g1", Status: sdlc.GateApproved, DecisionNote: "ok", DecidedBy: "u"}
	s := newSDLCTestServer(svc)
	h := s.routes()

	w := doChatRequest(h, http.MethodPost, "/api/sdlc/gates/g1/decide", `{"approve":true,"note":"ok","by":"u"}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"gate"`) {
		t.Fatalf("decide status=%d body=%s", w.Code, w.Body.String())
	}
	if svc.lastGateID != "g1" || !svc.lastApprove || svc.lastNote != "ok" || svc.lastBy != "u" {
		t.Fatalf("decide args = %s %v %q %q", svc.lastGateID, svc.lastApprove, svc.lastNote, svc.lastBy)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/gates/g1/decide", `{"note":"no approve"}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing approve status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/gates/g1/decide", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad JSON status=%d", w.Code)
	}
	svc.gateErr = orchestrator.ErrInvalidState
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/gates/g1/decide", `{"approve":false}`, nil)
	if w.Code != http.StatusConflict || svc.lastApprove {
		t.Fatalf("reject conflict status=%d approve=%v", w.Code, svc.lastApprove)
	}
	svc.gateErr = nil
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/gates/g1/decide", `{"approve":true}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross origin decide status=%d", w.Code)
	}
}

func TestSDLCEventAndMetadataAPIs(t *testing.T) {
	svc := newFakeSDLC()
	svc.events = []sdlc.DispatchEvent{{ID: "e1", DispatchID: "d1", Seq: 1, Type: "text", Payload: json.RawMessage(`{"text":"hi"}`)}}
	svc.templates = []sdlc.WorkflowTemplate{{Key: "bugfix", Name: "Bug 修复"}}
	svc.bots = []sdlc.Bot{{Key: "developer", Role: sdlc.RoleDeveloper}}
	svc.profiles = []sdlc.DriverProfile{{Key: "qodercn", Driver: "qodercn"}}
	svc.drivers = []driver.Descriptor{{Name: "qodercn"}}
	svc.prompt = sdlc.PromptVersion{ID: "p1", Version: 1, Text: "prompt"}
	svc.versions = []sdlc.PromptVersion{{ID: "p1"}}
	s := newSDLCTestServer(svc)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/sdlc/dispatches/d1/events", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"events"`) || !strings.Contains(w.Body.String(), "e1") {
		t.Fatalf("dispatch events status=%d body=%s", w.Code, w.Body.String())
	}
	svc.events = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/dispatches/d1/events", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"events":[]`) {
		t.Fatalf("empty dispatch events body=%s", w.Body.String())
	}
	svc.dispatchEventsErr = errors.New("events fail")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/dispatches/d1/events", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("dispatch events error status=%d", w.Code)
	}
	svc.dispatchEventsErr = nil

	w = doChatRequest(h, http.MethodGet, "/api/sdlc/templates", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Bug 修复") {
		t.Fatalf("templates status=%d body=%s", w.Code, w.Body.String())
	}
	svc.templates = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/templates", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"templates":[]`) {
		t.Fatalf("empty templates body=%s", w.Body.String())
	}
	svc.templatesErr = errors.New("templates fail")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/templates", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("templates error status=%d", w.Code)
	}
	svc.templatesErr = nil

	w = doChatRequest(h, http.MethodGet, "/api/sdlc/bots", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "developer") {
		t.Fatalf("bots status=%d body=%s", w.Code, w.Body.String())
	}
	svc.bots = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/bots", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"bots":[]`) {
		t.Fatalf("empty bots body=%s", w.Body.String())
	}
	svc.botsErr = errors.New("bots fail")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/bots", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("bots error status=%d", w.Code)
	}
	svc.botsErr = nil

	svc.skills = []sdlc.Skill{{Key: "security-audit", Name: "Security Audit"}}
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/skills", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "security-audit") {
		t.Fatalf("skills status=%d body=%s", w.Code, w.Body.String())
	}
	svc.skills = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/skills", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"skills":[]`) {
		t.Fatalf("empty skills body=%s", w.Body.String())
	}
	svc.skillsErr = errors.New("skills fail")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/skills", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("skills error status=%d", w.Code)
	}
	svc.skillsErr = nil

	w = doChatRequest(h, http.MethodGet, "/api/sdlc/drivers", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "qodercn") || !strings.Contains(w.Body.String(), `"profiles"`) {
		t.Fatalf("drivers status=%d body=%s", w.Code, w.Body.String())
	}
	svc.profiles = nil
	svc.drivers = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/drivers", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"profiles":[]`) || !strings.Contains(w.Body.String(), `"drivers":[]`) {
		t.Fatalf("empty drivers body=%s", w.Body.String())
	}
	svc.profilesErr = errors.New("profiles fail")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/drivers", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("drivers error status=%d", w.Code)
	}
	svc.profilesErr = nil

	w = doChatRequest(h, http.MethodGet, "/api/sdlc/prompts/p1", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"text":"prompt"`) {
		t.Fatalf("prompt status=%d body=%s", w.Code, w.Body.String())
	}
	svc.promptErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/prompts/missing", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("prompt missing status=%d", w.Code)
	}
	svc.promptErr = nil

	w = doChatRequest(h, http.MethodGet, "/api/sdlc/prompts?template=sdlc/bugfix/review", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"versions"`) {
		t.Fatalf("prompt versions status=%d body=%s", w.Code, w.Body.String())
	}
	svc.versions = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/prompts?template=x", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"versions":[]`) {
		t.Fatalf("empty prompt versions body=%s", w.Body.String())
	}
	svc.promptVersionsErr = errors.New("versions fail")
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/prompts?template=x", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("prompt versions error status=%d", w.Code)
	}
	svc.promptVersionsErr = nil
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/prompts", "", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing template status=%d", w.Code)
	}

	w = doChatRequest(h, http.MethodPost, "/api/sdlc/intent", `{"text":"修复登录崩溃"}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"workflow":"bugfix"`) {
		t.Fatalf("intent status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/intent", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("intent bad JSON status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/intent", `{"text":"x"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("intent cross origin status=%d", w.Code)
	}
}

func TestSDLCStreamEvents(t *testing.T) {
	svc := newFakeSDLC()
	s := newSDLCTestServer(svc)
	ts := httptest.NewServer(s.routes())
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/sdlc/events?work_item=wi1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events status=%d content-type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(resp.Body)
	readData := func() string {
		t.Helper()
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				return strings.TrimPrefix(line, "data: ")
			}
		}
		t.Fatalf("stream ended without data line: %v", scanner.Err())
		return ""
	}
	first := readData()
	if !strings.Contains(first, `"type":"ready"`) || !strings.Contains(first, `"work_item_id":"wi1"`) {
		t.Fatalf("first event = %s", first)
	}
	// Events for another work item are filtered out; target events arrive.
	svc.hub.Publish(orchestrator.Event{Type: "work_item", WorkItemID: "other", Data: map[string]any{"id": "other"}})
	svc.hub.Publish(orchestrator.Event{Type: "work_item", WorkItemID: "wi1", Data: map[string]any{"id": "wi1"}})
	second := readData()
	if !strings.Contains(second, `"type":"work_item"`) || !strings.Contains(second, `"wi1"`) {
		t.Fatalf("second event = %s", second)
	}
	cancel()
	_ = resp.Body.Close()

	// A writer without http.Flusher is rejected before streaming.
	s2 := newSDLCTestServer(newFakeSDLC())
	rec := &noFlushWriter{header: http.Header{}}
	s2.handleSDLCEvents(rec, httptest.NewRequest(http.MethodGet, "/api/sdlc/events", nil))
	if rec.status != http.StatusInternalServerError {
		t.Fatalf("no flusher status = %d", rec.status)
	}
}

type noFlushWriter struct {
	header http.Header
	status int
}

func (w *noFlushWriter) Header() http.Header         { return w.header }
func (w *noFlushWriter) WriteHeader(status int)      { w.status = status }
func (w *noFlushWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestSDLCHandlerMethodsAndBadInputsDirect(t *testing.T) {
	svc := newFakeSDLC()
	s := newSDLCTestServer(svc)

	call := func(handler http.HandlerFunc, method, target string, setID bool, id string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		if setID {
			req.SetPathValue("id", id)
		}
		w := httptest.NewRecorder()
		handler(w, req)
		return w
	}
	for name, tc := range map[string]struct {
		h      http.HandlerFunc
		method string
		path   string
	}{
		"workitems":      {s.handleSDLCWorkItems, http.MethodPut, "/api/sdlc/work-items"},
		"workitem":       {s.handleSDLCWorkItem, http.MethodPost, "/api/sdlc/work-items/wi1"},
		"action":         {s.handleSDLCWorkItemAction, http.MethodGet, "/api/sdlc/work-items/wi1/start"},
		"gate":           {s.handleSDLCGateDecide, http.MethodGet, "/api/sdlc/gates/g1/decide"},
		"events":         {s.handleSDLCEvents, http.MethodPost, "/api/sdlc/events"},
		"dispatchEvents": {s.handleSDLCDispatchEvents, http.MethodPost, "/api/sdlc/dispatches/d1/events"},
		"templates":      {s.handleSDLCTemplates, http.MethodPost, "/api/sdlc/templates"},
		"bots":           {s.handleSDLCBots, http.MethodPut, "/api/sdlc/bots"},
		"bot":            {s.handleSDLCBot, http.MethodGet, "/api/sdlc/bots/developer"},
		"skills":         {s.handleSDLCSkills, http.MethodPost, "/api/sdlc/skills"},
		"drivers":        {s.handleSDLCDrivers, http.MethodPost, "/api/sdlc/drivers"},
		"intent":         {s.handleSDLCIntent, http.MethodGet, "/api/sdlc/intent"},
		"prompt":         {s.handleSDLCPromptVersions, http.MethodPost, "/api/sdlc/prompts/p1"},
		"prompts":        {s.handleSDLCPromptList, http.MethodPost, "/api/sdlc/prompts"},
	} {
		w := call(tc.h, tc.method, tc.path, true, "wi1")
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s method status = %d, want 405", name, w.Code)
		}
	}
	if w := call(s.handleSDLCWorkItem, http.MethodGet, "/api/sdlc/work-items/", false, ""); w.Code != http.StatusBadRequest {
		t.Errorf("missing work item id status = %d, want 400", w.Code)
	}
	if w := call(s.handleSDLCGateDecide, http.MethodPost, "/api/sdlc/gates//decide", false, ""); w.Code != http.StatusBadRequest {
		t.Errorf("missing gate id status = %d, want 400", w.Code)
	}
	if w := call(s.handleSDLCPromptVersions, http.MethodGet, "/api/sdlc/prompts/", false, ""); w.Code != http.StatusBadRequest {
		t.Errorf("missing prompt id status = %d, want 400", w.Code)
	}
	if w := call(s.handleSDLCBot, http.MethodDelete, "/api/sdlc/bots/", false, ""); w.Code != http.StatusBadRequest {
		t.Errorf("missing bot key status = %d, want 400", w.Code)
	}
	if w := call(s.handleSDLCServers, http.MethodPut, "/api/sdlc/mcp", false, ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("servers put status = %d, want 405", w.Code)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/sdlc/mcp/", nil)
	w := httptest.NewRecorder()
	s.handleSDLCMCPServer(w, req)
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing mcp key status = %d, want 400", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/sdlc/mcp/fs", nil)
	req.SetPathValue("key", "fs")
	w = httptest.NewRecorder()
	s.handleSDLCMCPServer(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("mcp server get status = %d, want 405", w.Code)
	}
}

func TestSDLCBotCRUDAPI(t *testing.T) {
	svc := newFakeSDLC()
	svc.bot = sdlc.Bot{
		Key: "custom", Name: "自定义", Role: sdlc.RoleReviewer, Enabled: true,
		AllowedTools: []string{"git"},
	}
	s := newSDLCTestServer(svc)
	h := s.routes()

	body := `{"key":" custom ","name":" 自定义 ","role":"reviewer","description":"desc","system_prompt":"sys","driver_profile_key":" qodercn ","allowed_tools":["git","go test"],"skill_keys":["security-audit"],"enabled":false}`
	w := doChatRequest(h, http.MethodPost, "/api/sdlc/bots", body, nil)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"bot"`) || !strings.Contains(w.Body.String(), `"custom"`) {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	in := svc.lastBotInput
	if in.Key != "custom" || in.Name != "自定义" || in.Role != sdlc.RoleReviewer || in.DriverProfileKey != "qodercn" {
		t.Fatalf("create input = %+v", in)
	}
	if in.Description != "desc" || in.SystemPrompt != "sys" || in.Enabled == nil || *in.Enabled {
		t.Fatalf("create input details = %+v", in)
	}
	if len(in.AllowedTools) != 2 || in.AllowedTools[1] != "go test" {
		t.Fatalf("create tools = %+v", in.AllowedTools)
	}
	if len(in.SkillKeys) != 1 || in.SkillKeys[0] != "security-audit" {
		t.Fatalf("create skills = %+v", in.SkillKeys)
	}

	svc.bot.AllowedTools = nil
	svc.bot.SkillKeys = nil
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/bots", `{"key":"custom","name":"自定义","role":"reviewer"}`, nil)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"allowed_tools":[]`) || !strings.Contains(w.Body.String(), `"skill_keys":[]`) {
		t.Fatalf("create nil tools status=%d body=%s", w.Code, w.Body.String())
	}
	if svc.lastBotInput.Enabled != nil {
		t.Fatalf("omitted enabled should stay nil, got %v", *svc.lastBotInput.Enabled)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/bots", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("create bad JSON status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/bots", `{"key":"custom"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("create cross origin status=%d", w.Code)
	}
	svc.botErr = orchestrator.ErrAlreadyExists
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/bots", `{"key":"custom"}`, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("create conflict status=%d", w.Code)
	}
	svc.botErr = orchestrator.ErrInvalidInput
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/bots", `{"key":"bad key"}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("create invalid status=%d", w.Code)
	}
	svc.botErr = errors.New("boom")
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/bots", `{"key":"custom"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("create error status=%d", w.Code)
	}
	svc.botErr = nil

	w = doChatRequest(h, http.MethodPut, "/api/sdlc/bots/custom", `{"name":"改名","role":"tester","allowed_tools":["go test"],"skill_keys":["security-audit"]}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"bot"`) {
		t.Fatalf("update status=%d body=%s", w.Code, w.Body.String())
	}
	if svc.lastBotKey != "custom" || svc.lastBotInput.Name != "改名" || svc.lastBotInput.Role != sdlc.RoleTester || len(svc.lastBotInput.AllowedTools) != 1 || len(svc.lastBotInput.SkillKeys) != 1 {
		t.Fatalf("update args key=%q input=%+v", svc.lastBotKey, svc.lastBotInput)
	}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/bots/custom", `{"key":"other","name":"x"}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("update key mismatch status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/bots/custom", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("update bad JSON status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/bots/custom", `{"name":"x"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("update cross origin status=%d", w.Code)
	}
	svc.botErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/bots/missing", `{"name":"x"}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("update missing status=%d", w.Code)
	}
	svc.botErr = nil

	svc.bot = sdlc.Bot{Key: "custom", AllowedTools: nil, SkillKeys: nil}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/bots/custom", `{"name":"x"}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"allowed_tools":[]`) || !strings.Contains(w.Body.String(), `"skill_keys":[]`) {
		t.Fatalf("update nil tools status=%d body=%s", w.Code, w.Body.String())
	}

	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/bots/custom", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":true`) || svc.lastBotKey != "custom" {
		t.Fatalf("delete status=%d body=%s key=%q", w.Code, w.Body.String(), svc.lastBotKey)
	}
	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/bots/custom", "", func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("delete cross origin status=%d", w.Code)
	}
	svc.botErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/bots/missing", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("delete missing status=%d", w.Code)
	}
	svc.botErr = orchestrator.ErrInvalidInput
	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/bots/developer", "", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("delete builtin status=%d", w.Code)
	}
}

func TestSDLCMCPCRUDAPI(t *testing.T) {
	svc := newFakeSDLC()
	svc.server = sdlc.MCPServer{
		ID: "mcp_server:fs", Key: "fs", Name: "文件系统", Transport: "stdio",
		Command: "npx", Args: []string{"-y", "server"}, Enabled: true,
	}
	s := newSDLCTestServer(svc)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/sdlc/mcp", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"servers":[]`) {
		t.Fatalf("empty list status=%d body=%s", w.Code, w.Body.String())
	}
	svc.servers = []sdlc.MCPServer{svc.server}
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/mcp", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"key":"fs"`) {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	svc.mcpErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodGet, "/api/sdlc/mcp", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("list error status=%d body=%s", w.Code, w.Body.String())
	}
	svc.mcpErr = nil

	body := `{"key":"fs","name":"文件系统","description":"本地","transport":"stdio","command":"npx","args":["-y","server"],"env":{"TOKEN":"x"},"headers":{"H":"v"},"enabled":false}`
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/mcp", body, nil)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"server"`) || !strings.Contains(w.Body.String(), `"key":"fs"`) {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	in := svc.lastMCPInput
	if in.Key != "fs" || in.Name != "文件系统" || in.Description != "本地" || in.Transport != "stdio" || in.Command != "npx" || len(in.Args) != 2 || in.Args[1] != "server" || in.Env["TOKEN"] != "x" || in.Headers["H"] != "v" || in.Enabled == nil || *in.Enabled {
		t.Fatalf("create input = %+v", in)
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/mcp", body, func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin create status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/sdlc/mcp", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad json create status=%d", w.Code)
	}

	w = doChatRequest(h, http.MethodPut, "/api/sdlc/mcp/fs", `{"key":"other","enabled":true}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("key mismatch status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/mcp/fs", `{}`, func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin update status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/mcp/fs", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad json update status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/mcp/fs", `{"key":"fs","name":"新名字","enabled":true}`, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"key":"fs"`) {
		t.Fatalf("update status=%d body=%s", w.Code, w.Body.String())
	}
	if svc.lastMCPKey != "fs" || svc.lastMCPInput.Key != "fs" || svc.lastMCPInput.Name != "新名字" || svc.lastMCPInput.Enabled == nil || !*svc.lastMCPInput.Enabled {
		t.Fatalf("update key=%q input=%+v", svc.lastMCPKey, svc.lastMCPInput)
	}
	svc.mcpErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodPut, "/api/sdlc/mcp/missing", `{}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("update missing status=%d", w.Code)
	}
	svc.mcpErr = nil

	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/mcp/fs", "", func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin delete status=%d", w.Code)
	}
	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/mcp/fs", "", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deleted":true`) {
		t.Fatalf("delete status=%d body=%s", w.Code, w.Body.String())
	}
	if svc.lastMCPKey != "fs" {
		t.Fatalf("delete key = %q", svc.lastMCPKey)
	}
	svc.mcpErr = orchestrator.ErrNotFound
	w = doChatRequest(h, http.MethodDelete, "/api/sdlc/mcp/missing", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("delete missing status=%d", w.Code)
	}
}
