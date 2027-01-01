package gateway

import (
	"context"
	"errors"
	"net/http"

	"github.com/eomecon/silphium/internal/integrations"
)

// IntegrationsService is the subset of *integrations.Service the gateway needs.
type IntegrationsService interface {
	List(ctx context.Context) []integrations.Integration
	Get(ctx context.Context, id string) (integrations.Integration, error)
	StartInstall(ctx context.Context, id string) (integrations.Integration, error)
	StartLogin(ctx context.Context, id string) (integrations.Integration, error)
	CancelLogin(ctx context.Context, id string) (integrations.Integration, error)
	Logout(ctx context.Context, id string) (integrations.Integration, error)
	Stop()
}

// SetIntegrations mounts the 平台集成 service on the server.
func (s *Server) SetIntegrations(svc IntegrationsService) {
	s.integrations = svc
}

func writeIntegrationResult(w http.ResponseWriter, item integrations.Integration, err error) {
	switch {
	case err == nil:
		writeAPIJSON(w, http.StatusOK, map[string]any{"item": item})
	case errors.Is(err, integrations.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, integrations.ErrDWSMissing), errors.Is(err, integrations.ErrNoPendingLogin):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, integrations.ErrLogoutFailed):
		writeAPIError(w, http.StatusBadGateway, err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleIntegrationsList(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "平台集成服务未启用")
		return
	}
	items := s.integrations.List(r.Context())
	if items == nil {
		items = []integrations.Integration{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleIntegrationGet(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "平台集成服务未启用")
		return
	}
	item, err := s.integrations.Get(r.Context(), r.PathValue("id"))
	writeIntegrationResult(w, item, err)
}

func (s *Server) handleIntegrationInstall(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "平台集成服务未启用")
		return
	}
	item, err := s.integrations.StartInstall(r.Context(), r.PathValue("id"))
	writeIntegrationResult(w, item, err)
}

func (s *Server) handleIntegrationLogin(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "平台集成服务未启用")
		return
	}
	item, err := s.integrations.StartLogin(r.Context(), r.PathValue("id"))
	writeIntegrationResult(w, item, err)
}

func (s *Server) handleIntegrationLoginCancel(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "平台集成服务未启用")
		return
	}
	item, err := s.integrations.CancelLogin(r.Context(), r.PathValue("id"))
	writeIntegrationResult(w, item, err)
}

func (s *Server) handleIntegrationLogout(w http.ResponseWriter, r *http.Request) {
	if s.integrations == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "平台集成服务未启用")
		return
	}
	item, err := s.integrations.Logout(r.Context(), r.PathValue("id"))
	writeIntegrationResult(w, item, err)
}
