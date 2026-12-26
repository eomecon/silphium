package gateway

import (
	"net/http"
	"strings"

	"github.com/eomecon/silphium/internal/service"
)

type modelListResponse struct {
	Object string      `json:"object"`
	Data   []modelCard `json:"data"`
}

type modelCard struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	ids := s.rt.Load().modelIDs()
	created := s.startTime.Unix()
	data := make([]modelCard, 0, len(ids))
	for _, id := range ids {
		data = append(data, modelCard{
			ID:      id,
			Object:  "model",
			Created: created,
			OwnedBy: "silphium",
		})
	}
	writeAPIJSON(w, http.StatusOK, modelListResponse{Object: "list", Data: data})
}

func (rt *runtimeConfig) modelIDs() []string {
	ids := make([]string, 0)
	seen := make(map[string]struct{})
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if rt.virtualModelAvailable() {
		add(service.GatewayVirtualModel)
	}
	if rt.defaultModel != "" {
		if _, _, err := rt.resolveTarget(rt.defaultModel); err == nil {
			add(rt.defaultModel)
		}
	}
	for _, p := range rt.providers {
		if p.config.Disabled {
			continue
		}
		for _, id := range p.config.Models {
			if p.modelDisabled(id) {
				continue
			}
			add(id)
		}
	}
	return ids
}
