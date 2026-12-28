package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/ops"
)

const (
	opsActorHeader = "X-Silphium-Actor"

	opsListDefaultLimit = 50
	opsListMaxLimit     = 200
	opsEvidenceViewMax  = 16 << 10
	opsEvidenceChunkMax = 256 << 10
)

// OpsService is the ops orchestration surface exposed over HTTP. The concrete
// implementation is *LocalOpsService; tests use a stub.
type OpsService interface {
	Capabilities(ctx context.Context) ([]ops.Capability, []ops.Adapter, error)
	Capability(ctx context.Context, key string, version int) (ops.Capability, []ops.Adapter, error)
	Profiles(ctx context.Context) ([]ops.Profile, error)
	Profile(ctx context.Context, key string) (ops.Profile, error)
	CreateProfile(ctx context.Context, p ops.Profile, actor ops.Actor) (ops.Profile, error)
	UpdateProfile(ctx context.Context, p ops.Profile, expectedRev int, actor ops.Actor) (ops.Profile, error)
	AvailablePlaybooks(ctx context.Context, profileKey string) ([]ops.AvailablePlaybook, error)
	Playbook(ctx context.Context, key string) (ops.Playbook, error)
	PlaybookVersions(ctx context.Context, key string) ([]ops.PlaybookVersion, error)
	PlaybookVersion(ctx context.Context, key string, version int) (ops.PlaybookVersion, error)
	CreatePlaybookDraft(ctx context.Context, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error)
	DraftNextPlaybookVersion(ctx context.Context, key string, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error)
	UpdatePlaybookDraft(ctx context.Context, key string, version, expectedRev int, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error)
	ValidatePlaybookDraft(ctx context.Context, key string, version int, profileKey string) (ops.PlaybookValidation, error)
	ConfirmPlaybookDraft(ctx context.Context, key string, version, expectedRev int, profileKey, confirmedBy string, actor ops.Actor) (ops.PlaybookVersion, error)
	StartRun(ctx context.Context, req ops.StartRunRequest) (ops.Run, error)
	ListRuns(ctx context.Context, filter ops.RunFilter) ([]ops.Run, error)
	GetRun(ctx context.Context, id string) (ops.Run, error)
	ResumeRun(ctx context.Context, id string, actor ops.Actor) (ops.Run, error)
	CancelRun(ctx context.Context, id, reason string, actor ops.Actor) (ops.Run, error)
	DecideGate(ctx context.Context, gateID, decision, comment, decidedBy string, actor ops.Actor) (ops.Gate, error)
	ListGatesByRun(ctx context.Context, runID string) ([]ops.Gate, error)
	ListEvidence(ctx context.Context, runID string, filter ops.EvidenceFilter) ([]ops.Evidence, error)
	GetEvidence(ctx context.Context, id string) (ops.Evidence, error)
	ListEvents(ctx context.Context, filter ops.EventFilter) ([]ops.Event, error)
}

// LocalOpsService adapts the in-process ops store and engine to OpsService.
type LocalOpsService struct {
	store  *ops.Store
	engine *ops.Engine
}

func NewLocalOpsService(st *ops.Store, engine *ops.Engine) *LocalOpsService {
	return &LocalOpsService{store: st, engine: engine}
}

func (l *LocalOpsService) Capabilities(ctx context.Context) ([]ops.Capability, []ops.Adapter, error) {
	caps, err := l.store.ListCapabilities(ctx)
	if err != nil {
		return nil, nil, err
	}
	adapters, err := l.store.ListAdapters(ctx)
	if err != nil {
		return nil, nil, err
	}
	return caps, adapters, nil
}

func (l *LocalOpsService) Capability(ctx context.Context, key string, version int) (ops.Capability, []ops.Adapter, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return ops.Capability{}, nil, fmt.Errorf("%w: capability key 不能为空", ops.ErrValidation)
	}
	adapters, err := l.store.ListAdapters(ctx)
	if err != nil {
		return ops.Capability{}, nil, err
	}
	if version > 0 {
		capability, err := l.store.GetCapability(ctx, key, version)
		if err != nil {
			return ops.Capability{}, nil, err
		}
		return capability, filterAdapters(adapters, capability.Key, capability.Version), nil
	}
	caps, err := l.store.ListCapabilities(ctx)
	if err != nil {
		return ops.Capability{}, nil, err
	}
	for _, capability := range caps {
		if capability.Key == key {
			return capability, filterAdapters(adapters, capability.Key, capability.Version), nil
		}
	}
	return ops.Capability{}, nil, fmt.Errorf("%w: capability %s", ops.ErrNotFound, key)
}

func filterAdapters(adapters []ops.Adapter, key string, version int) []ops.Adapter {
	out := make([]ops.Adapter, 0)
	for _, adapter := range adapters {
		if adapter.Capability == key && adapter.CapabilityVersion == version {
			out = append(out, adapter)
		}
	}
	return out
}

func (l *LocalOpsService) Profiles(ctx context.Context) ([]ops.Profile, error) {
	return l.store.ListProfiles(ctx)
}

func (l *LocalOpsService) Profile(ctx context.Context, key string) (ops.Profile, error) {
	return l.store.GetProfile(ctx, key)
}

func (l *LocalOpsService) CreateProfile(ctx context.Context, p ops.Profile, actor ops.Actor) (ops.Profile, error) {
	return l.store.CreateProfile(ctx, p, actor)
}

func (l *LocalOpsService) UpdateProfile(ctx context.Context, p ops.Profile, expectedRev int, actor ops.Actor) (ops.Profile, error) {
	return l.store.UpdateProfile(ctx, p, expectedRev, actor)
}

func (l *LocalOpsService) AvailablePlaybooks(ctx context.Context, profileKey string) ([]ops.AvailablePlaybook, error) {
	return l.store.ListAvailablePlaybooks(ctx, profileKey)
}

func (l *LocalOpsService) Playbook(ctx context.Context, key string) (ops.Playbook, error) {
	return l.store.GetPlaybook(ctx, key)
}

func (l *LocalOpsService) PlaybookVersions(ctx context.Context, key string) ([]ops.PlaybookVersion, error) {
	return l.store.ListPlaybookVersions(ctx, key)
}

func (l *LocalOpsService) PlaybookVersion(ctx context.Context, key string, version int) (ops.PlaybookVersion, error) {
	return l.store.GetPlaybookVersion(ctx, key, version)
}

func (l *LocalOpsService) CreatePlaybookDraft(ctx context.Context, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error) {
	return l.store.CreatePlaybookDraft(ctx, raw, actor)
}

func (l *LocalOpsService) DraftNextPlaybookVersion(ctx context.Context, key string, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error) {
	return l.store.DraftNextPlaybookVersion(ctx, key, raw, actor)
}

func (l *LocalOpsService) UpdatePlaybookDraft(ctx context.Context, key string, version, expectedRev int, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error) {
	if expectedRev <= 0 {
		pv, err := l.store.GetPlaybookVersion(ctx, key, version)
		if err != nil {
			return ops.PlaybookVersion{}, err
		}
		expectedRev = pv.Rev
	}
	return l.store.UpdatePlaybookDraft(ctx, key, version, expectedRev, raw, actor)
}

func (l *LocalOpsService) ValidatePlaybookDraft(ctx context.Context, key string, version int, profileKey string) (ops.PlaybookValidation, error) {
	return l.store.ValidatePlaybookDraft(ctx, key, version, profileKey)
}

func (l *LocalOpsService) ConfirmPlaybookDraft(ctx context.Context, key string, version, expectedRev int, profileKey, confirmedBy string, actor ops.Actor) (ops.PlaybookVersion, error) {
	if expectedRev <= 0 {
		pv, err := l.store.GetPlaybookVersion(ctx, key, version)
		if err != nil {
			return ops.PlaybookVersion{}, err
		}
		expectedRev = pv.Rev
	}
	return l.store.ConfirmPlaybookDraft(ctx, key, version, expectedRev, profileKey, confirmedBy, actor)
}

func (l *LocalOpsService) StartRun(ctx context.Context, req ops.StartRunRequest) (ops.Run, error) {
	return l.engine.StartRun(ctx, req)
}

func (l *LocalOpsService) ListRuns(ctx context.Context, filter ops.RunFilter) ([]ops.Run, error) {
	return l.store.ListRuns(ctx, filter)
}

func (l *LocalOpsService) GetRun(ctx context.Context, id string) (ops.Run, error) {
	return l.store.GetRun(ctx, id)
}

func (l *LocalOpsService) ResumeRun(ctx context.Context, id string, actor ops.Actor) (ops.Run, error) {
	return l.engine.ResumeRun(ctx, id, actor)
}

func (l *LocalOpsService) CancelRun(ctx context.Context, id, reason string, actor ops.Actor) (ops.Run, error) {
	return l.engine.CancelRun(ctx, id, reason, actor)
}

func (l *LocalOpsService) DecideGate(ctx context.Context, gateID, decision, comment, decidedBy string, actor ops.Actor) (ops.Gate, error) {
	return l.engine.DecideGate(ctx, gateID, decision, comment, decidedBy, actor)
}

func (l *LocalOpsService) ListGatesByRun(ctx context.Context, runID string) ([]ops.Gate, error) {
	return l.store.ListGatesByRun(ctx, runID)
}

func (l *LocalOpsService) ListEvidence(ctx context.Context, runID string, filter ops.EvidenceFilter) ([]ops.Evidence, error) {
	return l.store.ListEvidence(ctx, runID, filter)
}

func (l *LocalOpsService) GetEvidence(ctx context.Context, id string) (ops.Evidence, error) {
	return l.store.GetEvidence(ctx, id)
}

func (l *LocalOpsService) ListEvents(ctx context.Context, filter ops.EventFilter) ([]ops.Event, error) {
	return l.store.ListEvents(ctx, filter)
}

func (s *Server) SetOps(svc OpsService) {
	s.ops = svc
}

type opsPlaybookRef struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
}

type opsPendingGate struct {
	ID          string    `json:"id"`
	StepID      string    `json:"step_id"`
	Prompt      string    `json:"prompt"`
	RiskSummary string    `json:"risk_summary"`
	RequestedAt time.Time `json:"requested_at"`
}

type opsRunEnvelope struct {
	RunID        string          `json:"run_id"`
	Status       string          `json:"status"`
	Playbook     opsPlaybookRef  `json:"playbook"`
	Profile      string          `json:"profile"`
	CurrentStep  string          `json:"current_step"`
	Summary      string          `json:"summary"`
	PendingGate  *opsPendingGate `json:"pending_gate"`
	EvidenceRefs []string        `json:"evidence_refs"`
	NextActions  []string        `json:"next_actions"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type opsListResponse[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

type opsAdapterSummary struct {
	Key               string `json:"key"`
	Version           int    `json:"version"`
	Kind              string `json:"kind"`
	Capability        string `json:"capability"`
	CapabilityVersion int    `json:"capability_version"`
	TimeoutSec        int    `json:"timeout_sec,omitempty"`
}

type opsCapabilityView struct {
	ops.Capability
	Adapters []opsAdapterSummary `json:"adapters"`
}

type opsBindingSummary struct {
	Capability        string `json:"capability"`
	CapabilityVersion int    `json:"capability_version"`
	Adapter           string `json:"adapter"`
	AdapterVersion    int    `json:"adapter_version"`
}

type opsProfileSummary struct {
	Key       string              `json:"key"`
	Project   string              `json:"project"`
	Env       string              `json:"env"`
	Bindings  []opsBindingSummary `json:"bindings"`
	Rev       int                 `json:"rev"`
	UpdatedAt time.Time           `json:"updated_at,omitempty"`
}

type opsPlaybookDetail struct {
	ops.Playbook
	Versions []ops.PlaybookVersion `json:"versions"`
}

type opsEvidenceListItem struct {
	ID            string    `json:"id"`
	RunID         string    `json:"run_id"`
	StepID        string    `json:"step_id"`
	Kind          string    `json:"kind"`
	MediaType     string    `json:"media_type"`
	OriginalBytes int       `json:"original_bytes"`
	Truncated     bool      `json:"truncated"`
	SHA256        string    `json:"sha256"`
	Summary       string    `json:"summary"`
	CreatedAt     time.Time `json:"created_at"`
}

type opsEvidenceView struct {
	ID            string    `json:"id"`
	RunID         string    `json:"run_id"`
	StepID        string    `json:"step_id"`
	Kind          string    `json:"kind"`
	MediaType     string    `json:"media_type"`
	Content       string    `json:"content"`
	Truncated     bool      `json:"truncated"`
	SHA256        string    `json:"sha256"`
	OriginalBytes int       `json:"original_bytes"`
	Offset        int       `json:"offset"`
	NextCursor    string    `json:"next_cursor"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *Server) handleOpsCapabilities(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	limit, offset, ok := s.opsPageParams(w, r)
	if !ok {
		return
	}
	caps, adapters, err := s.ops.Capabilities(r.Context())
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	items := make([]opsCapabilityView, 0, len(caps))
	for _, capability := range caps {
		view := opsCapabilityView{Capability: capability, Adapters: []opsAdapterSummary{}}
		for _, adapter := range filterAdapters(adapters, capability.Key, capability.Version) {
			view.Adapters = append(view.Adapters, summarizeAdapter(adapter))
		}
		items = append(items, view)
	}
	page, next := opsPageSlice(items, limit, offset)
	writeAPIJSON(w, http.StatusOK, opsListResponse[opsCapabilityView]{Items: page, NextCursor: next})
}

func (s *Server) handleOpsCapability(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "capability key 不能为空")
		return
	}
	version := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("version")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeAPIError(w, http.StatusBadRequest, "version 必须是正整数")
			return
		}
		version = n
	}
	capability, adapters, err := s.ops.Capability(r.Context(), key, version)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	view := opsCapabilityView{Capability: capability, Adapters: []opsAdapterSummary{}}
	for _, adapter := range adapters {
		view.Adapters = append(view.Adapters, summarizeAdapter(adapter))
	}
	writeAPIJSON(w, http.StatusOK, view)
}

func summarizeAdapter(adapter ops.Adapter) opsAdapterSummary {
	return opsAdapterSummary{
		Key: adapter.Key, Version: adapter.Version, Kind: adapter.Kind,
		Capability: adapter.Capability, CapabilityVersion: adapter.CapabilityVersion,
		TimeoutSec: adapter.TimeoutSec,
	}
}

func (s *Server) handleOpsProfiles(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	limit, offset, ok := s.opsPageParams(w, r)
	if !ok {
		return
	}
	profiles, err := s.ops.Profiles(r.Context())
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	items := make([]opsProfileSummary, 0, len(profiles))
	for _, p := range profiles {
		summary := opsProfileSummary{
			Key: p.Key, Project: p.Project, Env: p.Env, Rev: p.Rev,
			UpdatedAt: p.UpdatedAt, Bindings: []opsBindingSummary{},
		}
		for _, binding := range p.Bindings {
			summary.Bindings = append(summary.Bindings, opsBindingSummary{
				Capability: binding.Capability, CapabilityVersion: binding.CapabilityVersion,
				Adapter: binding.Adapter, AdapterVersion: binding.AdapterVersion,
			})
		}
		items = append(items, summary)
	}
	page, next := opsPageSlice(items, limit, offset)
	writeAPIJSON(w, http.StatusOK, opsListResponse[opsProfileSummary]{Items: page, NextCursor: next})
}

func (s *Server) handleOpsProfile(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "profile key 不能为空")
		return
	}
	switch r.Method {
	case http.MethodGet:
		profile, err := s.ops.Profile(r.Context(), key)
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		if profile.Bindings == nil {
			profile.Bindings = []ops.Binding{}
		}
		writeAPIJSON(w, http.StatusOK, profile)
	case http.MethodPut:
		if !requireSameOrigin(w, r) {
			return
		}
		actor, ok := s.opsActor(w, r)
		if !ok {
			return
		}
		var req struct {
			Project    string            `json:"project"`
			Env        string            `json:"env"`
			Bindings   []ops.Binding     `json:"bindings"`
			Vars       map[string]any    `json:"vars"`
			SecretRefs map[string]string `json:"secret_refs"`
			Policy     map[string]any    `json:"policy"`
			Rev        int               `json:"rev"`
		}
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		profile := ops.Profile{
			Key: key, Project: req.Project, Env: req.Env, Bindings: req.Bindings,
			Vars: req.Vars, SecretRefs: req.SecretRefs, Policy: req.Policy,
		}
		_, err := s.ops.Profile(r.Context(), key)
		if err != nil && !errors.Is(err, ops.ErrNotFound) {
			s.writeOpsError(w, r, err)
			return
		}
		if errors.Is(err, ops.ErrNotFound) {
			created, createErr := s.ops.CreateProfile(r.Context(), profile, actor)
			if createErr != nil {
				s.writeOpsError(w, r, createErr)
				return
			}
			if created.Bindings == nil {
				created.Bindings = []ops.Binding{}
			}
			writeAPIJSON(w, http.StatusOK, created)
			return
		}
		updated, updateErr := s.ops.UpdateProfile(r.Context(), profile, req.Rev, actor)
		if updateErr != nil {
			s.writeOpsError(w, r, updateErr)
			return
		}
		if updated.Bindings == nil {
			updated.Bindings = []ops.Binding{}
		}
		writeAPIJSON(w, http.StatusOK, updated)
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleOpsPlaybooks(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit, offset, ok := s.opsPageParams(w, r)
		if !ok {
			return
		}
		profileKey := strings.TrimSpace(r.URL.Query().Get("profile"))
		available, err := s.ops.AvailablePlaybooks(r.Context(), profileKey)
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		page, next := opsPageSlice(available, limit, offset)
		writeAPIJSON(w, http.StatusOK, opsListResponse[ops.AvailablePlaybook]{Items: page, NextCursor: next})
	case http.MethodPost:
		if !requireSameOrigin(w, r) {
			return
		}
		actor, ok := s.opsActor(w, r)
		if !ok {
			return
		}
		var req struct {
			Key         string          `json:"key"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Definition  json.RawMessage `json:"definition"`
		}
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		raw, err := normalizeOpsPlaybookDefinition(req.Definition, strings.TrimSpace(req.Key), strings.TrimSpace(req.Name), strings.TrimSpace(req.Description))
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		version, err := s.ops.CreatePlaybookDraft(r.Context(), raw, actor)
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, version)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleOpsPlaybook(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "playbook key 不能为空")
		return
	}
	playbook, err := s.ops.Playbook(r.Context(), key)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	versions, err := s.ops.PlaybookVersions(r.Context(), key)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	if versions == nil {
		versions = []ops.PlaybookVersion{}
	}
	writeAPIJSON(w, http.StatusOK, opsPlaybookDetail{Playbook: playbook, Versions: versions})
}

func (s *Server) handleOpsPlaybookVersions(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	actor, ok := s.opsActor(w, r)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	if key == "" {
		writeAPIError(w, http.StatusBadRequest, "playbook key 不能为空")
		return
	}
	var req struct {
		Definition json.RawMessage `json:"definition"`
	}
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	raw, err := normalizeOpsPlaybookDefinition(req.Definition, key, "", "")
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	version, err := s.ops.DraftNextPlaybookVersion(r.Context(), key, raw, actor)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, version)
}

func (s *Server) handleOpsPlaybookVersion(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	actor, ok := s.opsActor(w, r)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	version, ok := parseOpsVersionParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Definition json.RawMessage `json:"definition"`
		Rev        int             `json:"rev"`
	}
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	raw, err := normalizeOpsPlaybookDefinition(req.Definition, key, "", "")
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	updated, err := s.ops.UpdatePlaybookDraft(r.Context(), key, version, req.Rev, raw, actor)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, updated)
}

func (s *Server) handleOpsPlaybookValidate(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	version, ok := parseOpsVersionParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Profile string `json:"profile"`
	}
	if !decodeOptionalAPIJSON(w, r, &req) {
		return
	}
	profileKey := strings.TrimSpace(req.Profile)
	if profileKey == "" {
		profileKey = strings.TrimSpace(r.URL.Query().Get("profile"))
	}
	validation, err := s.ops.ValidatePlaybookDraft(r.Context(), key, version, profileKey)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, validation)
}

func (s *Server) handleOpsPlaybookConfirm(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	actor, ok := s.opsActor(w, r)
	if !ok {
		return
	}
	key := strings.TrimSpace(r.PathValue("key"))
	version, ok := parseOpsVersionParam(w, r)
	if !ok {
		return
	}
	var req struct {
		Rev         int    `json:"rev"`
		Profile     string `json:"profile"`
		ConfirmedBy string `json:"confirmed_by"`
	}
	if !decodeOptionalAPIJSON(w, r, &req) {
		return
	}
	profileKey := strings.TrimSpace(req.Profile)
	if profileKey == "" {
		profileKey = strings.TrimSpace(r.URL.Query().Get("profile"))
	}
	confirmedBy := strings.TrimSpace(req.ConfirmedBy)
	if confirmedBy == "" {
		confirmedBy = opsActorLabel(actor)
	}
	confirmed, err := s.ops.ConfirmPlaybookDraft(r.Context(), key, version, req.Rev, profileKey, confirmedBy, actor)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, confirmed)
}

func (s *Server) handleOpsRuns(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit, offset, ok := s.opsPageParams(w, r)
		if !ok {
			return
		}
		filter := ops.RunFilter{
			ProfileKey: strings.TrimSpace(r.URL.Query().Get("profile")),
			Status:     strings.TrimSpace(r.URL.Query().Get("status")),
			Limit:      limit + 1,
			Cursor:     strconv.Itoa(offset),
		}
		runs, err := s.ops.ListRuns(r.Context(), filter)
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		next := ""
		if len(runs) > limit {
			runs = runs[:limit]
			next = strconv.Itoa(offset + limit)
		}
		items := make([]opsRunEnvelope, 0, len(runs))
		for _, run := range runs {
			env, err := s.opsRunEnvelope(r.Context(), run)
			if err != nil {
				s.writeOpsError(w, r, err)
				return
			}
			items = append(items, env)
		}
		writeAPIJSON(w, http.StatusOK, opsListResponse[opsRunEnvelope]{Items: items, NextCursor: next})
	case http.MethodPost:
		if !requireSameOrigin(w, r) {
			return
		}
		actor, ok := s.opsActor(w, r)
		if !ok {
			return
		}
		var req struct {
			Playbook       string         `json:"playbook"`
			Version        int            `json:"version,omitempty"`
			Profile        string         `json:"profile"`
			Params         map[string]any `json:"params,omitempty"`
			IdempotencyKey string         `json:"idempotency_key,omitempty"`
		}
		if !decodeAPIJSON(w, r, &req) {
			return
		}
		run, err := s.ops.StartRun(r.Context(), ops.StartRunRequest{
			PlaybookKey: strings.TrimSpace(req.Playbook), PlaybookVersion: req.Version,
			ProfileKey: strings.TrimSpace(req.Profile), Params: req.Params,
			IdempotencyKey: strings.TrimSpace(req.IdempotencyKey), Actor: actor,
		})
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		env, err := s.opsRunEnvelope(r.Context(), run)
		if err != nil {
			s.writeOpsError(w, r, err)
			return
		}
		writeAPIJSON(w, http.StatusOK, env)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleOpsRun(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeAPIError(w, http.StatusBadRequest, "run id 不能为空")
		return
	}
	run, err := s.ops.GetRun(r.Context(), runID)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	env, err := s.opsRunEnvelope(r.Context(), run)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, env)
}

func (s *Server) handleOpsRunResume(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	actor, ok := s.opsActor(w, r)
	if !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeAPIError(w, http.StatusBadRequest, "run id 不能为空")
		return
	}
	run, err := s.ops.ResumeRun(r.Context(), runID, actor)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	env, err := s.opsRunEnvelope(r.Context(), run)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, env)
}

func (s *Server) handleOpsRunCancel(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	actor, ok := s.opsActor(w, r)
	if !ok {
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeAPIError(w, http.StatusBadRequest, "run id 不能为空")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if !decodeOptionalAPIJSON(w, r, &req) {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "操作者取消运行"
	}
	run, err := s.ops.CancelRun(r.Context(), runID, reason, actor)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	env, err := s.opsRunEnvelope(r.Context(), run)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, env)
}

func (s *Server) handleOpsGateDecide(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}
	actor, ok := s.opsActor(w, r)
	if !ok {
		return
	}
	gateID := strings.TrimSpace(r.PathValue("id"))
	if gateID == "" {
		writeAPIError(w, http.StatusBadRequest, "gate id 不能为空")
		return
	}
	var req struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}
	if !decodeAPIJSON(w, r, &req) {
		return
	}
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	if decision == "" {
		writeAPIError(w, http.StatusBadRequest, "必须显式指定 decision=approve 或 reject")
		return
	}
	if decision != "approve" && decision != "approved" && decision != "reject" && decision != "rejected" {
		writeAPIError(w, http.StatusBadRequest, "decision 必须是 approve 或 reject")
		return
	}
	gate, err := s.ops.DecideGate(r.Context(), gateID, decision, strings.TrimSpace(req.Reason), opsActorLabel(actor), actor)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	run, err := s.ops.GetRun(r.Context(), gate.RunID)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	env, err := s.opsRunEnvelope(r.Context(), run)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, env)
}

func (s *Server) handleOpsRunEvidence(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeAPIError(w, http.StatusBadRequest, "run id 不能为空")
		return
	}
	if _, err := s.ops.GetRun(r.Context(), runID); err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	limit, offset, ok := s.opsPageParams(w, r)
	if !ok {
		return
	}
	rows, err := s.ops.ListEvidence(r.Context(), runID, ops.EvidenceFilter{Limit: limit + 1, Cursor: strconv.Itoa(offset)})
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = strconv.Itoa(offset + limit)
	}
	items := make([]opsEvidenceListItem, 0, len(rows))
	for _, ev := range rows {
		items = append(items, opsEvidenceListEntry(ev))
	}
	writeAPIJSON(w, http.StatusOK, opsListResponse[opsEvidenceListItem]{Items: items, NextCursor: next})
}

func (s *Server) handleOpsEvidence(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	evidenceID := strings.TrimSpace(r.PathValue("id"))
	if evidenceID == "" {
		writeAPIError(w, http.StatusBadRequest, "evidence id 不能为空")
		return
	}
	ev, err := s.ops.GetEvidence(r.Context(), evidenceID)
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	limit := opsEvidenceViewMax
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeAPIError(w, http.StatusBadRequest, "limit 必须是正整数")
			return
		}
		limit = n
		if limit > opsEvidenceChunkMax {
			limit = opsEvidenceChunkMax
		}
	}
	offset := 0
	cursorRaw := strings.TrimSpace(r.URL.Query().Get("cursor"))
	if cursorRaw == "" {
		cursorRaw = strings.TrimSpace(r.URL.Query().Get("offset"))
	}
	if cursorRaw != "" {
		n, err := strconv.Atoi(cursorRaw)
		if err != nil || n < 0 {
			writeAPIError(w, http.StatusBadRequest, "cursor 必须是非负整数")
			return
		}
		offset = n
	}
	content := ev.Content
	start, end := sliceOpsUTF8(content, offset, limit)
	chunk := content[start:end]
	next := ""
	if end < len(content) {
		next = strconv.Itoa(end)
	}
	sha := strings.TrimSpace(ev.ContentSHA256)
	if sha == "" {
		sum := sha256.Sum256([]byte(content))
		sha = hex.EncodeToString(sum[:])
	}
	writeAPIJSON(w, http.StatusOK, opsEvidenceView{
		ID: ev.ID, RunID: ev.RunID, StepID: ev.StepID, Kind: ev.Kind, MediaType: ev.MediaType,
		Content: chunk, Truncated: ev.Truncated || end < len(content),
		SHA256: sha, OriginalBytes: ev.OriginalBytes, Offset: start, NextCursor: next,
		CreatedAt: ev.CreatedAt,
	})
}

func (s *Server) handleOpsRunEvents(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeAPIError(w, http.StatusBadRequest, "run id 不能为空")
		return
	}
	if _, err := s.ops.GetRun(r.Context(), runID); err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	s.opsWriteEvents(w, r, runID)
}

func (s *Server) handleOpsEvents(w http.ResponseWriter, r *http.Request) {
	if s.ops == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "运维编排服务未启用")
		return
	}
	s.opsWriteEvents(w, r, strings.TrimSpace(r.URL.Query().Get("run_id")))
}

func (s *Server) opsWriteEvents(w http.ResponseWriter, r *http.Request, runID string) {
	limit, offset, ok := s.opsPageParams(w, r)
	if !ok {
		return
	}
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	events, err := s.ops.ListEvents(r.Context(), ops.EventFilter{
		RunID: runID, Kind: kind, Limit: limit + 1, Offset: offset,
	})
	if err != nil {
		s.writeOpsError(w, r, err)
		return
	}
	next := ""
	if len(events) > limit {
		events = events[:limit]
		next = strconv.Itoa(offset + limit)
	}
	if events == nil {
		events = []ops.Event{}
	}
	writeAPIJSON(w, http.StatusOK, opsListResponse[ops.Event]{Items: events, NextCursor: next})
}

func (s *Server) opsRunEnvelope(ctx context.Context, run ops.Run) (opsRunEnvelope, error) {
	env := opsRunEnvelope{
		RunID: run.ID, Status: run.Status,
		Playbook:     opsPlaybookRef{Key: run.PlaybookKey, Version: run.PlaybookVersion},
		Profile:      run.ProfileKey,
		CurrentStep:  run.CurrentStep,
		Summary:      run.Summary,
		EvidenceRefs: []string{},
		NextActions:  []string{},
		UpdatedAt:    run.UpdatedAt,
	}
	if env.UpdatedAt.IsZero() {
		env.UpdatedAt = run.StartedAt
	}
	gates, err := s.ops.ListGatesByRun(ctx, run.ID)
	if err != nil {
		return opsRunEnvelope{}, err
	}
	for i := len(gates) - 1; i >= 0; i-- {
		if gates[i].Status == ops.GatePending {
			g := gates[i]
			env.PendingGate = &opsPendingGate{
				ID: g.ID, StepID: g.StepID, Prompt: g.Prompt,
				RiskSummary: g.RiskSummary, RequestedAt: g.RequestedAt,
			}
			break
		}
	}
	evidence, err := s.ops.ListEvidence(ctx, run.ID, ops.EvidenceFilter{Limit: 500})
	if err != nil {
		return opsRunEnvelope{}, err
	}
	for _, ev := range evidence {
		env.EvidenceRefs = append(env.EvidenceRefs, ev.ID)
	}
	env.NextActions = opsNextActions(run.Status, env.PendingGate)
	return env, nil
}

func opsNextActions(status string, pending *opsPendingGate) []string {
	switch status {
	case ops.RunWaitingGate:
		if pending != nil && pending.ID != "" {
			return []string{"decide_gate:" + pending.ID}
		}
		return []string{"check_pending_gate"}
	case ops.RunInterrupted:
		return []string{"resume_run"}
	case ops.RunRunning:
		return []string{"wait"}
	case ops.RunFailed, ops.RunRolledBack:
		return []string{"read_evidence"}
	default:
		return []string{}
	}
}

func opsEvidenceListEntry(ev ops.Evidence) opsEvidenceListItem {
	sha := strings.TrimSpace(ev.ContentSHA256)
	if sha == "" {
		sum := sha256.Sum256([]byte(ev.Content))
		sha = hex.EncodeToString(sum[:])
	}
	summaryBytes := 512
	if len(ev.Content) < summaryBytes {
		summaryBytes = len(ev.Content)
	}
	summary := ev.Content[:summaryBytes]
	if !utf8.ValidString(summary) {
		summary = strings.ToValidUTF8(summary, "")
	}
	return opsEvidenceListItem{
		ID: ev.ID, RunID: ev.RunID, StepID: ev.StepID, Kind: ev.Kind, MediaType: ev.MediaType,
		OriginalBytes: ev.OriginalBytes, Truncated: ev.Truncated,
		SHA256: sha, Summary: summary, CreatedAt: ev.CreatedAt,
	}
}

func sliceOpsUTF8(content string, offset, limit int) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(content) {
		offset = len(content)
	}
	for offset > 0 && offset < len(content) && !utf8.RuneStart(content[offset]) {
		offset++
	}
	if limit < 0 {
		limit = 0
	}
	end := offset + limit
	if end > len(content) {
		end = len(content)
	}
	for end > offset && end < len(content) && !utf8.RuneStart(content[end]) {
		end--
	}
	return offset, end
}

func (s *Server) opsPageParams(w http.ResponseWriter, r *http.Request) (limit, offset int, ok bool) {
	limit = opsListDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeAPIError(w, http.StatusBadRequest, "limit 必须是正整数")
			return 0, 0, false
		}
		if n > opsListMaxLimit {
			n = opsListMaxLimit
		}
		limit = n
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("cursor")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeAPIError(w, http.StatusBadRequest, "cursor 必须是非负整数")
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

func opsPageSlice[T any](items []T, limit, offset int) ([]T, string) {
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	page := append([]T(nil), items[offset:end]...)
	if page == nil {
		page = []T{}
	}
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return page, next
}

func (s *Server) opsActor(w http.ResponseWriter, r *http.Request) (ops.Actor, bool) {
	raw := strings.TrimSpace(r.Header.Get(opsActorHeader))
	if raw == "" {
		return ops.Actor{}, true
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var actor ops.Actor
	if err := dec.Decode(&actor); err != nil {
		writeAPIError(w, http.StatusBadRequest, "X-Silphium-Actor 无效: "+err.Error())
		return ops.Actor{}, false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeAPIError(w, http.StatusBadRequest, "X-Silphium-Actor 必须是单个 JSON 对象")
		return ops.Actor{}, false
	}
	return actor, true
}

func opsActorLabel(actor ops.Actor) string {
	if v := strings.TrimSpace(actor.BotKey); v != "" {
		return v
	}
	if v := strings.TrimSpace(actor.SessionID); v != "" {
		return v
	}
	return "local-operator"
}

func (s *Server) writeOpsError(w http.ResponseWriter, r *http.Request, err error) {
	var active *ops.ActiveWriteRunError
	if errors.As(err, &active) {
		payload := map[string]any{"error": active.Error()}
		if env, envErr := s.opsRunEnvelope(r.Context(), active.Run); envErr == nil {
			payload["existing_run"] = env
		}
		writeAPIJSON(w, http.StatusConflict, payload)
		return
	}
	switch {
	case errors.Is(err, ops.ErrNotFound):
		writeAPIError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ops.ErrExists), errors.Is(err, ops.ErrConflict), errors.Is(err, ops.ErrImmutable),
		errors.Is(err, ops.ErrGateConflict), errors.Is(err, ops.ErrLockConflict):
		writeAPIError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ops.ErrValidation):
		writeAPIError(w, http.StatusBadRequest, err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, err.Error())
	}
}

func parseOpsVersionParam(w http.ResponseWriter, r *http.Request) (int, bool) {
	version, err := strconv.Atoi(strings.TrimSpace(r.PathValue("version")))
	if err != nil || version <= 0 {
		writeAPIError(w, http.StatusBadRequest, "version 必须是正整数")
		return 0, false
	}
	return version, true
}

func decodeOptionalAPIJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil || r.ContentLength == 0 {
		return true
	}
	if strings.TrimSpace(r.Header.Get("Content-Type")) == "" {
		return true
	}
	return decodeAPIJSON(w, r, dst)
}

func normalizeOpsPlaybookDefinition(raw json.RawMessage, key, name, description string) ([]byte, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, fmt.Errorf("%w: 缺少 definition", ops.ErrValidation)
	}
	var body []byte
	if strings.HasPrefix(trimmed, "\"") {
		var encoded string
		if err := json.Unmarshal(raw, &encoded); err != nil {
			return nil, fmt.Errorf("%w: definition 无效: %v", ops.ErrValidation, err)
		}
		body = []byte(encoded)
	} else {
		body = []byte(trimmed)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("%w: definition 必须是 JSON 对象: %v", ops.ErrValidation, err)
	}
	if key != "" {
		if existing, _ := doc["key"].(string); strings.TrimSpace(existing) != "" && strings.TrimSpace(existing) != key {
			return nil, fmt.Errorf("%w: definition.key %q 与请求 key %q 不一致", ops.ErrValidation, existing, key)
		}
		if existing, _ := doc["key"].(string); strings.TrimSpace(existing) == "" {
			doc["key"] = key
		}
	}
	if name != "" {
		if existing, _ := doc["name"].(string); strings.TrimSpace(existing) == "" {
			doc["name"] = name
		}
	}
	if description != "" {
		if existing, _ := doc["description"].(string); strings.TrimSpace(existing) == "" {
			doc["description"] = description
		}
	}
	merged, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: 序列化 definition 失败: %v", ops.ErrValidation, err)
	}
	return merged, nil
}
