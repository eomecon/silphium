package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eomecon/silphium/internal/cmdb"
)

// CMDBService is the subset of cmdb.Service the HTTP handlers need; it lets
// handler tests inject a fake.
type CMDBService interface {
	CreateCI(ctx context.Context, actor string, ci cmdb.CI) (cmdb.CI, error)
	UpdateCI(ctx context.Context, actor, key string, rev int, patch cmdb.CIPatch) (cmdb.CI, error)
	SetStatus(ctx context.Context, actor, key string, rev int, status string) (cmdb.CI, error)
	GetCI(ctx context.Context, key string) (cmdb.CI, error)
	Search(ctx context.Context, f cmdb.Filter) ([]cmdb.CISummary, bool, error)
	AddRel(ctx context.Context, actor string, in cmdb.RelInput) (cmdb.Rel, error)
	RemoveRel(ctx context.Context, actor, from, rel, to string) error
	ListRels(ctx context.Context, ci, rel string, limit int) ([]cmdb.Rel, error)
	AddLink(ctx context.Context, actor string, in cmdb.LinkInput) (cmdb.Link, error)
	RemoveLink(ctx context.Context, actor, ciKey, refKind, refKey string) error
	ListLinks(ctx context.Context, ci, refKind, refKey string) ([]cmdb.Link, error)
	LinkedTargetKeys(ctx context.Context, ciKey string) ([]string, error)
	Neighbors(ctx context.Context, key string, opts cmdb.NeighborOpts) (cmdb.Graph, error)
	Context(ctx context.Context, key string) (cmdb.ContextPack, error)
	Events(ctx context.Context, key string, limit int) ([]cmdb.Event, error)
	Seed(ctx context.Context, actor string, apply bool) (cmdb.SeedResult, error)
	Export(ctx context.Context) (cmdb.Export, error)
	SetSecret(ctx context.Context, actor, ciKey, name, kind, value string) (cmdb.SecretMeta, error)
	ListSecrets(ctx context.Context, ciKey string) ([]cmdb.SecretMeta, error)
	DeleteSecret(ctx context.Context, actor, ciKey, name string) error
}

// SetCMDB attaches the configuration-item ledger service.
func (s *Server) SetCMDB(svc CMDBService) {
	s.cmdb = svc
}

// SetBailianUsageSecretReader installs the CMDB secret reader used when
// gateway.bailian_usage_secret_ref is configured. Wire it with
// (*cmdb.Service).ResolveSecretForFeature; nil keeps a configured ref failing
// closed with a clear error.
func (s *Server) SetBailianUsageSecretReader(reader func(ctx context.Context, ciKey, name, feature string) (string, error)) {
	s.bailianUsageSecretReader = reader
}

// cmdbActorFromRequest reads the actor the same way access does
// (X-Silphium-Actor: plain string or a JSON envelope), defaulting to
// "unattributed" (R9).
func cmdbActorFromRequest(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get(accessActorHeader))
	if raw == "" {
		return cmdb.ActorUnattributed
	}
	if strings.HasPrefix(raw, "{") {
		var env struct {
			Actor  string `json:"actor"`
			BotKey string `json:"bot_key"`
		}
		if json.Unmarshal([]byte(raw), &env) == nil {
			if a := strings.TrimSpace(env.Actor); a != "" {
				return a
			}
			if b := strings.TrimSpace(env.BotKey); b != "" {
				return b
			}
			return cmdb.ActorUnattributed
		}
	}
	return raw
}

func cmdbHTTPStatus(err error) int {
	switch {
	case err == nil:
		return http.StatusOK
	case errors.Is(err, cmdb.ErrValidation):
		return http.StatusBadRequest
	case errors.Is(err, cmdb.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, cmdb.ErrRetired):
		return http.StatusConflict
	case errors.Is(err, cmdb.ErrRevConflict):
		return http.StatusConflict
	case errors.Is(err, cmdb.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, cmdb.ErrSecretUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func writeCMDBError(w http.ResponseWriter, err error) {
	status := cmdbHTTPStatus(err)
	body := map[string]any{"error": err.Error()}
	if errors.Is(err, cmdb.ErrRevConflict) {
		body["rev"] = cmdb.RevConflictCurrent(err)
	}
	switch {
	case errors.Is(err, cmdb.ErrValidation):
		body["kind"] = "validation"
	case errors.Is(err, cmdb.ErrNotFound):
		body["kind"] = "not_found"
	case errors.Is(err, cmdb.ErrRetired):
		body["kind"] = "retired"
	case errors.Is(err, cmdb.ErrRevConflict):
		body["kind"] = "rev_conflict"
	case errors.Is(err, cmdb.ErrConflict):
		body["kind"] = "conflict"
	case errors.Is(err, cmdb.ErrSecretUnavailable):
		body["kind"] = "secret_unavailable"
	}
	writeAPIJSON(w, status, body)
}

func cmdbServiceUnavailable(w http.ResponseWriter) bool {
	writeAPIError(w, http.StatusServiceUnavailable, "CMDB 服务未启用")
	return true
}

// withCMDBWarning runs fn with a per-request warning sink and returns the
// warning kind ("" when none).
func withCMDBWarning(ctx context.Context, fn func(context.Context) error) (string, error) {
	wctx, sink := cmdb.WithWarningSink(ctx)
	err := fn(wctx)
	return sink.Any(), err
}

func cmdbOK(w http.ResponseWriter, status int, fields map[string]any, warning string) {
	if warning != "" {
		fields["warning"] = warning
	}
	writeAPIJSON(w, status, fields)
}

func parseCMDBLimit(q string) (int, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(q)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("limit 无效: %q", q)
	}
	return n, nil
}

// GET /api/cmdb/cis?q=&type=&project=&env=&owner=&label=k:v&status=&limit=
func (s *Server) handleCMDBSearchCIs(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	q := r.URL.Query()
	limit, err := parseCMDBLimit(q.Get("limit"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	f := cmdb.Filter{
		Q: q.Get("q"), Type: q.Get("type"), Project: q.Get("project"),
		Env: q.Get("env"), Owner: q.Get("owner"), Status: q.Get("status"), Limit: limit,
	}
	if raw := strings.TrimSpace(q.Get("label")); raw != "" {
		k, v, ok := strings.Cut(raw, ":")
		if !ok || k == "" || v == "" {
			writeAPIError(w, http.StatusBadRequest, "label 需要 k:v 形式")
			return
		}
		f.LabelKey, f.LabelValue = k, v
	}
	items, truncated, err := s.cmdb.Search(r.Context(), f)
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if items == nil {
		items = []cmdb.CISummary{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": truncated})
}

type cmdbCreateCIInput struct {
	Key     string            `json:"key"`
	Type    string            `json:"type"`
	Name    string            `json:"name,omitempty"`
	Project string            `json:"project,omitempty"`
	Env     string            `json:"env,omitempty"`
	Owner   string            `json:"owner,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
	Attrs   map[string]any    `json:"attrs,omitempty"`
}

// POST /api/cmdb/cis
func (s *Server) handleCMDBCreateCI(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	var in cmdbCreateCIInput
	if err := decodeAccessBody(r, &in, true); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	actor := cmdbActorFromRequest(r)
	var ci cmdb.CI
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var cerr error
		ci, cerr = s.cmdb.CreateCI(ctx, actor, cmdb.CI{
			Key: in.Key, Type: in.Type, Name: in.Name, Project: in.Project, Env: in.Env,
			Owner: in.Owner, Labels: in.Labels, Attrs: in.Attrs,
		})
		return cerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusCreated, map[string]any{"ci": ci}, warning)
}

// GET /api/cmdb/cis/{key}
func (s *Server) handleCMDBGetCI(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	key := r.PathValue("key")
	ci, err := s.cmdb.GetCI(r.Context(), key)
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	links, err := s.cmdb.ListLinks(r.Context(), key, "", "")
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"ci": ci, "links": links})
}

type cmdbUpdateCIInput struct {
	Rev   int          `json:"rev"`
	Patch cmdb.CIPatch `json:"patch"`
}

// POST /api/cmdb/cis/{key}
func (s *Server) handleCMDBUpdateCI(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	var in cmdbUpdateCIInput
	if err := decodeAccessBody(r, &in, true); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	key := r.PathValue("key")
	actor := cmdbActorFromRequest(r)
	var ci cmdb.CI
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var cerr error
		ci, cerr = s.cmdb.UpdateCI(ctx, actor, key, in.Rev, in.Patch)
		return cerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusOK, map[string]any{"ci": ci}, warning)
}

type cmdbRevInput struct {
	Rev int `json:"rev"`
}

func (s *Server) handleCMDBSetStatus(w http.ResponseWriter, r *http.Request, status string) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	var in cmdbRevInput
	if err := decodeAccessBody(r, &in, true); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	key := r.PathValue("key")
	actor := cmdbActorFromRequest(r)
	var ci cmdb.CI
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var cerr error
		ci, cerr = s.cmdb.SetStatus(ctx, actor, key, in.Rev, status)
		return cerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusOK, map[string]any{"ci": ci}, warning)
}

// POST /api/cmdb/cis/{key}/retire
func (s *Server) handleCMDBRetireCI(w http.ResponseWriter, r *http.Request) {
	s.handleCMDBSetStatus(w, r, cmdb.StatusRetired)
}

// POST /api/cmdb/cis/{key}/restore
func (s *Server) handleCMDBRestoreCI(w http.ResponseWriter, r *http.Request) {
	s.handleCMDBSetStatus(w, r, cmdb.StatusActive)
}

// GET /api/cmdb/cis/{key}/neighbors?depth=&rel=&limit=
func (s *Server) handleCMDBNeighbors(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	q := r.URL.Query()
	opts := cmdb.NeighborOpts{Rel: q.Get("rel")}
	if raw := strings.TrimSpace(q.Get("depth")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "depth 无效: "+raw)
			return
		}
		opts.Depth = n
	}
	limit, err := parseCMDBLimit(q.Get("limit"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	opts.MaxNodes = limit
	var g cmdb.Graph
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var gerr error
		g, gerr = s.cmdb.Neighbors(ctx, r.PathValue("key"), opts)
		return gerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	body := map[string]any{
		"root": g.Root, "nodes": g.Nodes, "edges": g.Edges, "truncated": g.Truncated,
	}
	cmdbOK(w, http.StatusOK, body, warning)
}

// GET /api/cmdb/cis/{key}/context
func (s *Server) handleCMDBContext(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	pack, err := s.cmdb.Context(r.Context(), r.PathValue("key"))
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if pack.Targets == nil {
		pack.Targets = []cmdb.TargetRef{}
	}
	if pack.Docs == nil {
		pack.Docs = []cmdb.DocRef{}
	}
	if pack.RecentEvents == nil {
		pack.RecentEvents = []cmdb.Event{}
	}
	if pack.Neighbors.Nodes == nil {
		pack.Neighbors.Nodes = []cmdb.CISummary{}
	}
	if pack.Neighbors.Edges == nil {
		pack.Neighbors.Edges = []cmdb.Rel{}
	}
	writeAPIJSON(w, http.StatusOK, pack)
}

// GET /api/cmdb/cis/{key}/events?limit=
func (s *Server) handleCMDBEvents(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	limit, err := parseCMDBLimit(r.URL.Query().Get("limit"))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.cmdb.Events(r.Context(), r.PathValue("key"), limit)
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if items == nil {
		items = []cmdb.Event{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GET /api/cmdb/export — full dump for backup / migration (F13).
func (s *Server) handleCMDBExport(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	exp, err := s.cmdb.Export(r.Context())
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if exp.CIs == nil {
		exp.CIs = []cmdb.CI{}
	}
	if exp.Rels == nil {
		exp.Rels = []cmdb.Rel{}
	}
	if exp.Links == nil {
		exp.Links = []cmdb.Link{}
	}
	writeAPIJSON(w, http.StatusOK, exp)
}

func cmdbListQuery(r *http.Request, keys ...string) map[string]string {
	q := r.URL.Query()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		out[k] = strings.TrimSpace(q.Get(k))
	}
	return out
}

// GET /api/cmdb/rels?ci=&rel=&limit=
func (s *Server) handleCMDBListRels(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	v := cmdbListQuery(r, "ci", "rel", "limit")
	limit, err := parseCMDBLimit(v["limit"])
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.cmdb.ListRels(r.Context(), v["ci"], v["rel"], limit)
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if items == nil {
		items = []cmdb.Rel{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"items": items})
}

// POST /api/cmdb/rels
func (s *Server) handleCMDBAddRel(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	var in cmdb.RelInput
	if err := decodeAccessBody(r, &in, true); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	actor := cmdbActorFromRequest(r)
	var rel cmdb.Rel
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var cerr error
		rel, cerr = s.cmdb.AddRel(ctx, actor, in)
		return cerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusCreated, map[string]any{"rel": rel}, warning)
}

// DELETE /api/cmdb/rels?from=&rel=&to=
func (s *Server) handleCMDBRemoveRel(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	v := cmdbListQuery(r, "from", "rel", "to")
	if v["from"] == "" || v["rel"] == "" || v["to"] == "" {
		writeAPIError(w, http.StatusBadRequest, "from、rel、to 均不能为空")
		return
	}
	actor := cmdbActorFromRequest(r)
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		return s.cmdb.RemoveRel(ctx, actor, v["from"], v["rel"], v["to"])
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusOK, map[string]any{"ok": true}, warning)
}

// GET /api/cmdb/links?ci=&ref_kind=&ref_key=
func (s *Server) handleCMDBListLinks(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	v := cmdbListQuery(r, "ci", "ref_kind", "ref_key")
	items, err := s.cmdb.ListLinks(r.Context(), v["ci"], v["ref_kind"], v["ref_key"])
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if items == nil {
		items = []cmdb.Link{}
	}
	writeAPIJSON(w, http.StatusOK, map[string]any{"items": items})
}

// POST /api/cmdb/links
func (s *Server) handleCMDBAddLink(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	var in cmdb.LinkInput
	if err := decodeAccessBody(r, &in, true); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	actor := cmdbActorFromRequest(r)
	var link cmdb.Link
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var cerr error
		link, cerr = s.cmdb.AddLink(ctx, actor, in)
		return cerr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusCreated, map[string]any{"link": link}, warning)
}

// DELETE /api/cmdb/links?ci_key=&ref_kind=&ref_key=
func (s *Server) handleCMDBRemoveLink(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	v := cmdbListQuery(r, "ci_key", "ref_kind", "ref_key")
	if v["ci_key"] == "" || v["ref_kind"] == "" || v["ref_key"] == "" {
		writeAPIError(w, http.StatusBadRequest, "ci_key、ref_kind、ref_key 均不能为空")
		return
	}
	actor := cmdbActorFromRequest(r)
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		return s.cmdb.RemoveLink(ctx, actor, v["ci_key"], v["ref_kind"], v["ref_key"])
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	cmdbOK(w, http.StatusOK, map[string]any{"ok": true}, warning)
}

type cmdbSeedInput struct {
	Apply bool `json:"apply"`
}

// POST /api/cmdb/seed
func (s *Server) handleCMDBSeed(w http.ResponseWriter, r *http.Request) {
	if s.cmdb == nil {
		cmdbServiceUnavailable(w)
		return
	}
	var in cmdbSeedInput
	if err := decodeAccessBody(r, &in, false); err != nil {
		writeAPIError(w, http.StatusBadRequest, "请求体无效: "+err.Error())
		return
	}
	actor := cmdbActorFromRequest(r)
	var res cmdb.SeedResult
	warning, err := withCMDBWarning(r.Context(), func(ctx context.Context) error {
		var serr error
		res, serr = s.cmdb.Seed(ctx, actor, in.Apply)
		return serr
	})
	if err != nil {
		writeCMDBError(w, err)
		return
	}
	if res.Proposed == nil {
		res.Proposed = []cmdb.SeedProposal{}
	}
	_ = warning // event_write_failed is logged by the service; SeedResult stays unchanged
	writeAPIJSON(w, http.StatusOK, res)
}
