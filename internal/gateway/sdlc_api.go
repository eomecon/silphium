package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/bot"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/orchestrator"
	"github.com/eomecon/silphium/internal/sdlc"
)

// SDLCService is the orchestrator surface the gateway exposes. The concrete
// implementation is *orchestrator.Engine; tests use a stub.
type SDLCService interface {
	ListWorkItems(ctx context.Context) ([]sdlc.WorkItem, error)
	CreateWorkItem(ctx context.Context, in orchestrator.CreateInput) (sdlc.WorkItem, error)
	GetDetail(ctx context.Context, id string) (orchestrator.WorkItemDetail, error)
	Start(ctx context.Context, id string) (sdlc.WorkItem, error)
	Retry(ctx context.Context, id string) (sdlc.WorkItem, error)
	Cancel(ctx context.Context, id string) (sdlc.WorkItem, error)
	DecideGate(ctx context.Context, gateID string, approve bool, note, by string) (sdlc.Gate, error)
	DispatchEvents(ctx context.Context, dispatchID string) ([]sdlc.DispatchEvent, error)
	WorkflowTemplates(ctx context.Context) ([]sdlc.WorkflowTemplate, error)
	Bots(ctx context.Context) ([]sdlc.Bot, error)
	CreateBot(ctx context.Context, in orchestrator.BotInput) (sdlc.Bot, error)
	UpdateBot(ctx context.Context, key string, in orchestrator.BotInput) (sdlc.Bot, error)
	DeleteBot(ctx context.Context, key string) error
	Skills(ctx context.Context) ([]sdlc.Skill, error)
	MCPServers(ctx context.Context) ([]sdlc.MCPServer, error)
	CreateMCPServer(ctx context.Context, in orchestrator.MCPInput) (sdlc.MCPServer, error)
	UpdateMCPServer(ctx context.Context, key string, in orchestrator.MCPInput) (sdlc.MCPServer, error)
	DeleteMCPServer(ctx context.Context, key string) error
	DriverProfiles(ctx context.Context) ([]sdlc.DriverProfile, error)
	Drivers() []driver.Descriptor
	PromptVersion(ctx context.Context, id string) (sdlc.PromptVersion, error)
	PromptVersions(ctx context.Context, templateKey string) ([]sdlc.PromptVersion, error)
	Hub() *orchestrator.Hub
}

// SetSDLCEngine attaches the orchestration engine. Call before Start.
func (s *Server) SetSDLCEngine(svc SDLCService) {
	s.sdlc = svc
}

func (s *Server) handleSDLCWorkItems(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := s.sdlc.ListWorkItems(r.Context())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		if items == nil {
			items = []sdlc.WorkItem{}
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"work_items": items})
	case http.MethodPost:
		if !requireSameOrigin(w, r) {
			return
		}
		var req struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			Workspace   string `json:"workspace"`
			Type        string `json:"type,omitempty"`
			WorkflowKey string `json:"workflow_key,omitempty"`
		}
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		item, err := s.sdlc.CreateWorkItem(r.Context(), orchestrator.CreateInput{
			Title: req.Title, Description: req.Description, Workspace: req.Workspace,
			Type: sdlc.WorkItemType(strings.TrimSpace(req.Type)), WorkflowKey: strings.TrimSpace(req.WorkflowKey),
		})
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusCreated, item)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSDLCWorkItem(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "missing work item id")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	detail, err := s.sdlc.GetDetail(r.Context(), id)
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, detail)
}

func (s *Server) handleSDLCWorkItemAction(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := r.PathValue("id")
	action := r.PathValue("action")
	var (
		item sdlc.WorkItem
		err  error
	)
	switch action {
	case "start":
		item, err = s.sdlc.Start(r.Context(), id)
	case "retry":
		item, err = s.sdlc.Retry(r.Context(), id)
	case "cancel":
		item, err = s.sdlc.Cancel(r.Context(), id)
	default:
		writeAPIError(w, http.StatusNotFound, "unknown action")
		return
	}
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"work_item": item})
}

func (s *Server) handleSDLCGateDecide(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	gateID := r.PathValue("id")
	if gateID == "" {
		writeAPIError(w, http.StatusBadRequest, "missing gate id")
		return
	}
	var req struct {
		Approve *bool  `json:"approve"`
		Note    string `json:"note,omitempty"`
		By      string `json:"by,omitempty"`
	}
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	if req.Approve == nil {
		writeAPIError(w, http.StatusBadRequest, "approve is required")
		return
	}
	gate, err := s.sdlc.DecideGate(r.Context(), gateID, *req.Approve, req.Note, req.By)
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"gate": gate})
}

func (s *Server) handleSDLCEvents(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	workItemID := strings.TrimSpace(r.URL.Query().Get("work_item"))
	ch, cancel := s.sdlc.Hub().Subscribe(workItemID)
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	writeEvent := func(v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if !writeEvent(map[string]any{"type": "ready", "work_item_id": workItemID}) {
		return
	}
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !writeEvent(ev) {
				return
			}
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleSDLCDispatchEvents(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := r.PathValue("id")
	events, err := s.sdlc.DispatchEvents(r.Context(), id)
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	if events == nil {
		events = []sdlc.DispatchEvent{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Server) handleSDLCTemplates(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	templates, err := s.sdlc.WorkflowTemplates(r.Context())
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	if templates == nil {
		templates = []sdlc.WorkflowTemplate{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"templates": templates})
}

func (s *Server) handleSDLCBots(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		bots, err := s.sdlc.Bots(r.Context())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		if bots == nil {
			bots = []sdlc.Bot{}
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"bots": bots})
	case http.MethodPost:
		if !requireSameOrigin(w, r) {
			return
		}
		var req sdlcBotRequest
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		created, err := s.sdlc.CreateBot(r.Context(), req.input())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		if created.AllowedTools == nil {
			created.AllowedTools = []string{}
		}
		if created.SkillKeys == nil {
			created.SkillKeys = []string{}
		}
		writeAPIJSON(w, http.StatusCreated, map[string]any{"bot": created})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

type sdlcBotRequest struct {
	Key              string   `json:"key"`
	Name             string   `json:"name"`
	Role             string   `json:"role"`
	Description      string   `json:"description"`
	SystemPrompt     string   `json:"system_prompt"`
	DriverProfileKey string   `json:"driver_profile_key"`
	AllowedTools     []string `json:"allowed_tools"`
	SkillKeys        []string `json:"skill_keys"`
	Enabled          *bool    `json:"enabled"`
}

func (req sdlcBotRequest) input() orchestrator.BotInput {
	return orchestrator.BotInput{
		Key:              strings.TrimSpace(req.Key),
		Name:             strings.TrimSpace(req.Name),
		Role:             sdlc.BotRole(strings.TrimSpace(req.Role)),
		Description:      req.Description,
		SystemPrompt:     req.SystemPrompt,
		DriverProfileKey: strings.TrimSpace(req.DriverProfileKey),
		AllowedTools:     req.AllowedTools,
		SkillKeys:        req.SkillKeys,
		Enabled:          req.Enabled,
	}
}

func (s *Server) handleSDLCBot(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	switch r.Method {
	case http.MethodPut:
		if key == "" {
			writeAPIError(w, http.StatusBadRequest, "bot key is required")
			return
		}
		if !requireSameOrigin(w, r) {
			return
		}
		var req sdlcBotRequest
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		if strings.TrimSpace(req.Key) != "" && strings.TrimSpace(req.Key) != key {
			writeAPIError(w, http.StatusBadRequest, "bot key does not match path")
			return
		}
		updated, err := s.sdlc.UpdateBot(r.Context(), key, req.input())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		if updated.AllowedTools == nil {
			updated.AllowedTools = []string{}
		}
		if updated.SkillKeys == nil {
			updated.SkillKeys = []string{}
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"bot": updated})
	case http.MethodDelete:
		if key == "" {
			writeAPIError(w, http.StatusBadRequest, "bot key is required")
			return
		}
		if !requireSameOrigin(w, r) {
			return
		}
		if err := s.sdlc.DeleteBot(r.Context(), key); err != nil {
			s.writeSDLCError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"deleted": true})
	default:
		w.Header().Set("Allow", "PUT, DELETE")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSDLCSkills(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	skills, err := s.sdlc.Skills(r.Context())
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	if skills == nil {
		skills = []sdlc.Skill{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"skills": skills})
}

type sdlcMCPRequest struct {
	Key         string            `json:"key"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Transport   string            `json:"transport"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	URL         string            `json:"url"`
	Env         map[string]string `json:"env"`
	Headers     map[string]string `json:"headers"`
	Enabled     *bool             `json:"enabled"`
}

func (req sdlcMCPRequest) input() orchestrator.MCPInput {
	return orchestrator.MCPInput{
		Key: req.Key, Name: req.Name, Description: req.Description,
		Transport: req.Transport, Command: req.Command, Args: req.Args,
		URL: req.URL, Env: req.Env, Headers: req.Headers, Enabled: req.Enabled,
	}
}

func (s *Server) handleSDLCServers(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		servers, err := s.sdlc.MCPServers(r.Context())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		if servers == nil {
			servers = []sdlc.MCPServer{}
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"servers": servers})
	case http.MethodPost:
		if !requireSameOrigin(w, r) {
			return
		}
		var req sdlcMCPRequest
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		created, err := s.sdlc.CreateMCPServer(r.Context(), req.input())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusCreated, map[string]any{"server": created})
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSDLCMCPServer(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "MCP server key is required")
		return
	}
	switch r.Method {
	case http.MethodPut:
		if !requireSameOrigin(w, r) {
			return
		}
		var req sdlcMCPRequest
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		if strings.TrimSpace(req.Key) != "" && strings.TrimSpace(req.Key) != key {
			writeAPIError(w, http.StatusBadRequest, "MCP server key does not match path")
			return
		}
		updated, err := s.sdlc.UpdateMCPServer(r.Context(), key, req.input())
		if err != nil {
			s.writeSDLCError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"server": updated})
	case http.MethodDelete:
		if !requireSameOrigin(w, r) {
			return
		}
		if err := s.sdlc.DeleteMCPServer(r.Context(), key); err != nil {
			s.writeSDLCError(w, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, map[string]any{"deleted": true})
	default:
		w.Header().Set("Allow", "PUT, DELETE")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleSDLCDrivers(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	profiles, err := s.sdlc.DriverProfiles(r.Context())
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	if profiles == nil {
		profiles = []sdlc.DriverProfile{}
	}
	drivers := s.sdlc.Drivers()
	if drivers == nil {
		drivers = []driver.Descriptor{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"profiles": profiles, "drivers": drivers})
}

func (s *Server) handleSDLCIntent(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Text string `json:"text"`
	}
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"intent": bot.ClassifyIntent(req.Text)})
}

func (s *Server) handleSDLCPromptVersions(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "missing prompt version id")
		return
	}
	pv, err := s.sdlc.PromptVersion(r.Context(), id)
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, pv)
}

func (s *Server) handleSDLCPromptList(w http.ResponseWriter, r *http.Request) {
	if s.sdlc == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SDLC orchestrator not configured")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	templateKey := strings.TrimSpace(r.URL.Query().Get("template"))
	if templateKey == "" {
		writeAPIError(w, http.StatusBadRequest, "template query parameter is required")
		return
	}
	versions, err := s.sdlc.PromptVersions(r.Context(), templateKey)
	if err != nil {
		s.writeSDLCError(w, err)
		return
	}
	if versions == nil {
		versions = []sdlc.PromptVersion{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (s *Server) writeSDLCError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, orchestrator.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, orchestrator.ErrInvalidInput):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, orchestrator.ErrAlreadyExists):
		writeAPIError(w, http.StatusConflict, err.Error())
	case errors.Is(err, orchestrator.ErrInvalidState), errors.Is(err, orchestrator.ErrActiveRun):
		writeAPIError(w, http.StatusConflict, err.Error())
	case errors.Is(err, orchestrator.ErrClosed):
		writeAPIError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	}
}
