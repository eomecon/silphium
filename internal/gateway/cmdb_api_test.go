package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/access"
	"github.com/eomecon/silphium/internal/cmdb"
)

type stubCMDBService struct {
	ci         cmdb.CI
	err        error
	actor      string
	lastKey    string
	lastRev    int
	lastPatch  cmdb.CIPatch
	lastIn     cmdb.LinkInput
	lastRelIn  cmdb.RelInput
	lastFrom   string
	lastRel    string
	lastTo     string
	lastFilter cmdb.Filter
	lastOpts   cmdb.NeighborOpts
	lastLimit  int
	lastApply  bool
	truncated  bool
	items      []cmdb.CISummary
	rels       []cmdb.Rel
	links      []cmdb.Link
	events     []cmdb.Event
	keys       []string
	graph      cmdb.Graph
	pack       cmdb.ContextPack
	seed       cmdb.SeedResult
	export     cmdb.Export

	// cmdb_secret (pilot)
	secrets         []cmdb.SecretMeta
	secretErr       error
	lastSecretCI    string
	lastSecretActor string
	lastSecret      cmdb.SecretInput

	// per-method hooks for behaviour tests
	getCIErr   error
	addLinkErr error
	cis        map[string]cmdb.CI
	keysByCI   map[string][]string
	linksAdded []cmdb.LinkInput
}

func (s *stubCMDBService) CreateCI(_ context.Context, actor string, ci cmdb.CI) (cmdb.CI, error) {
	s.actor = actor
	if s.err != nil {
		return cmdb.CI{}, s.err
	}
	ci.Rev = 1
	ci.Status = cmdb.StatusActive
	ci.Source = cmdb.SourceManual
	return ci, nil
}

func (s *stubCMDBService) UpdateCI(_ context.Context, actor, key string, rev int, patch cmdb.CIPatch) (cmdb.CI, error) {
	s.actor, s.lastKey, s.lastRev, s.lastPatch = actor, key, rev, patch
	if s.err != nil {
		return cmdb.CI{}, s.err
	}
	return cmdb.CI{Key: key, Rev: rev + 1}, nil
}

func (s *stubCMDBService) SetStatus(_ context.Context, actor, key string, rev int, status string) (cmdb.CI, error) {
	s.actor, s.lastKey, s.lastRev = actor, key, rev
	if s.err != nil {
		return cmdb.CI{}, s.err
	}
	return cmdb.CI{Key: key, Status: status, Rev: rev + 1}, nil
}

func (s *stubCMDBService) GetCI(_ context.Context, key string) (cmdb.CI, error) {
	s.lastKey = key
	if s.getCIErr != nil {
		return cmdb.CI{}, s.getCIErr
	}
	if s.err != nil {
		return cmdb.CI{}, s.err
	}
	if s.cis != nil {
		ci, ok := s.cis[key]
		if !ok {
			return cmdb.CI{}, cmdb.ErrNotFound
		}
		return ci, nil
	}
	return s.ci, nil
}

func (s *stubCMDBService) Search(_ context.Context, f cmdb.Filter) ([]cmdb.CISummary, bool, error) {
	s.lastFilter = f
	if s.err != nil {
		return nil, false, s.err
	}
	return s.items, s.truncated, nil
}

func (s *stubCMDBService) AddRel(_ context.Context, actor string, in cmdb.RelInput) (cmdb.Rel, error) {
	s.actor, s.lastRelIn = actor, in
	if s.err != nil {
		return cmdb.Rel{}, s.err
	}
	return cmdb.Rel{FromKey: in.From, Rel: in.Rel, ToKey: in.To}, nil
}

func (s *stubCMDBService) RemoveRel(_ context.Context, actor, from, rel, to string) error {
	s.actor, s.lastFrom, s.lastRel, s.lastTo = actor, from, rel, to
	return s.err
}

func (s *stubCMDBService) ListRels(_ context.Context, ci, rel string, limit int) ([]cmdb.Rel, error) {
	s.lastKey, s.lastRel, s.lastLimit = ci, rel, limit
	return s.rels, s.err
}

func (s *stubCMDBService) AddLink(_ context.Context, actor string, in cmdb.LinkInput) (cmdb.Link, error) {
	s.actor, s.lastIn = actor, in
	s.linksAdded = append(s.linksAdded, in)
	if s.addLinkErr != nil {
		return cmdb.Link{}, s.addLinkErr
	}
	if s.err != nil {
		return cmdb.Link{}, s.err
	}
	return cmdb.Link{CIKey: in.CIKey, RefKind: in.RefKind, RefKey: in.RefKey, Role: in.Role}, nil
}

func (s *stubCMDBService) RemoveLink(_ context.Context, actor, ciKey, refKind, refKey string) error {
	s.actor, s.lastKey, s.lastFrom, s.lastTo = actor, ciKey, refKind, refKey
	return s.err
}

func (s *stubCMDBService) ListLinks(_ context.Context, ci, refKind, refKey string) ([]cmdb.Link, error) {
	s.lastKey, s.lastFrom, s.lastTo = ci, refKind, refKey
	return s.links, s.err
}

func (s *stubCMDBService) LinkedTargetKeys(_ context.Context, ciKey string) ([]string, error) {
	s.lastKey = ciKey
	if s.err != nil {
		return nil, s.err
	}
	if s.keysByCI != nil {
		return s.keysByCI[ciKey], nil
	}
	return s.keys, nil
}

func (s *stubCMDBService) Neighbors(_ context.Context, key string, opts cmdb.NeighborOpts) (cmdb.Graph, error) {
	s.lastKey, s.lastOpts = key, opts
	if s.err != nil {
		return cmdb.Graph{}, s.err
	}
	return s.graph, nil
}

func (s *stubCMDBService) Context(_ context.Context, key string) (cmdb.ContextPack, error) {
	s.lastKey = key
	if s.err != nil {
		return cmdb.ContextPack{}, s.err
	}
	return s.pack, nil
}

func (s *stubCMDBService) Events(_ context.Context, key string, limit int) ([]cmdb.Event, error) {
	s.lastKey, s.lastLimit = key, limit
	return s.events, s.err
}

func (s *stubCMDBService) Seed(_ context.Context, actor string, apply bool) (cmdb.SeedResult, error) {
	s.actor, s.lastApply = actor, apply
	if s.err != nil {
		return cmdb.SeedResult{}, s.err
	}
	return s.seed, nil
}

func (s *stubCMDBService) Export(_ context.Context) (cmdb.Export, error) {
	if s.err != nil {
		return cmdb.Export{}, s.err
	}
	return s.export, nil
}

func newCMDBTestHandler(stub *stubCMDBService) http.Handler {
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	if stub != nil {
		srv.SetCMDB(stub)
	}
	return srv.routes()
}

func decodeBody(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("invalid JSON %s: %v", body, err)
	}
	return out
}

func TestCMDBRoutesDisabledWithoutService(t *testing.T) {
	h := newCMDBTestHandler(nil)
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/cmdb/cis"},
		{http.MethodPost, "/api/cmdb/cis"},
		{http.MethodGet, "/api/cmdb/cis/service:x"},
		{http.MethodGet, "/api/cmdb/cis/service:x/context"},
		{http.MethodPost, "/api/cmdb/seed"},
		{http.MethodGet, "/api/cmdb/export"},
	} {
		w := doChatRequest(h, tc.method, tc.path, "", nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s = %d, want 503", tc.method, tc.path, w.Code)
		}
	}
}

func TestCMDBCreateCIActorAndBody(t *testing.T) {
	stub := &stubCMDBService{}
	h := newCMDBTestHandler(stub)

	w := doChatRequest(h, http.MethodPost, "/api/cmdb/cis",
		`{"key":"service:payment-api","type":"service","name":"Payment","labels":{"tier":"core"},"attrs":{"port":8080}}`,
		func(r *http.Request) { r.Header.Set("X-Silphium-Actor", "alice") })
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if stub.actor != "alice" {
		t.Errorf("actor = %q, want alice", stub.actor)
	}
	body := decodeBody(t, w.Body.Bytes())
	ci := body["ci"].(map[string]any)
	if ci["key"] != "service:payment-api" || ci["type"] != "service" || ci["rev"] != float64(1) {
		t.Errorf("ci = %v", ci)
	}

	// JSON envelope actor and default actor.
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis", `{"key":"host:a","type":"host"}`, func(r *http.Request) {
		r.Header.Set("X-Silphium-Actor", `{"actor":"bot-1","bot_key":"ignored"}`)
	})
	if w.Code != http.StatusCreated || stub.actor != "bot-1" {
		t.Errorf("json actor: status=%d actor=%q", w.Code, stub.actor)
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis", `{"key":"host:a","type":"host"}`, nil)
	if w.Code != http.StatusCreated || stub.actor != cmdb.ActorUnattributed {
		t.Errorf("default actor: status=%d actor=%q", w.Code, stub.actor)
	}
	// unknown field rejected
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis", `{"key":"host:a","type":"host","bogus":1}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("unknown field status = %d, want 400", w.Code)
	}
}

func TestCMDBErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("%w: bad", cmdb.ErrValidation), http.StatusBadRequest},
		{fmt.Errorf("%w: service:x", cmdb.ErrNotFound), http.StatusNotFound},
		{fmt.Errorf("%w: service:x", cmdb.ErrRetired), http.StatusConflict},
		{fmt.Errorf("%w: dup", cmdb.ErrConflict), http.StatusConflict},
		{fmt.Errorf("%w: stale", cmdb.ErrRevConflict), http.StatusConflict},
		{fmt.Errorf("boom"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		stub := &stubCMDBService{err: tc.err}
		h := newCMDBTestHandler(stub)
		w := doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:x", "", nil)
		if w.Code != tc.want {
			t.Errorf("err %v → status %d, want %d (body %s)", tc.err, w.Code, tc.want, w.Body.String())
		}
		if tc.err == cmdb.ErrRevConflict || w.Code == http.StatusConflict {
			if _, ok := decodeBody(t, w.Body.Bytes())["kind"]; !ok {
				t.Errorf("error body missing kind: %s", w.Body.String())
			}
		}
	}
	// rev conflict body carries rev.
	stub := &stubCMDBService{err: fmt.Errorf("%w: stale", cmdb.ErrRevConflict)}
	h := newCMDBTestHandler(stub)
	w := doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:x", `{"rev":1,"patch":{"owner":"o"}}`, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("rev conflict status = %d", w.Code)
	}
	if _, ok := decodeBody(t, w.Body.Bytes())["rev"]; !ok {
		t.Errorf("rev conflict body missing rev: %s", w.Body.String())
	}
}

func TestCMDBGetCIIncludesLinks(t *testing.T) {
	stub := &stubCMDBService{
		ci:    cmdb.CI{Key: "service:pay", Type: cmdb.TypeService, Status: cmdb.StatusActive},
		links: []cmdb.Link{{CIKey: "service:pay", RefKind: cmdb.RefAccessTarget, RefKey: "web-01", Role: "access"}},
	}
	h := newCMDBTestHandler(stub)
	w := doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:pay", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w.Body.Bytes())
	if body["ci"].(map[string]any)["key"] != "service:pay" {
		t.Errorf("ci = %v", body["ci"])
	}
	if links := body["links"].([]any); len(links) != 1 || links[0].(map[string]any)["ref_key"] != "web-01" {
		t.Errorf("links = %v", body["links"])
	}
}

func TestCMDBUpdateRetireRestore(t *testing.T) {
	stub := &stubCMDBService{}
	h := newCMDBTestHandler(stub)

	w := doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:pay", `{"rev":3,"patch":{"owner":"team-a","labels":{"tier":"core"}}}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("update status = %d body=%s", w.Code, w.Body.String())
	}
	if stub.lastKey != "service:pay" || stub.lastRev != 3 || stub.lastPatch.Owner == nil || *stub.lastPatch.Owner != "team-a" {
		t.Errorf("update captured key=%q rev=%d patch=%+v", stub.lastKey, stub.lastRev, stub.lastPatch)
	}
	if stub.actor != cmdb.ActorUnattributed {
		t.Errorf("default actor = %q", stub.actor)
	}

	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:pay/retire", `{"rev":4}`, nil)
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)["status"] != cmdb.StatusRetired {
		t.Errorf("retire: status=%d body=%s", w.Code, w.Body.String())
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:pay/restore", `{"rev":5}`, nil)
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ci"].(map[string]any)["status"] != cmdb.StatusActive {
		t.Errorf("restore: status=%d body=%s", w.Code, w.Body.String())
	}
	// empty patch is valid JSON; rev 0 is passed through for the service to reject.
	stub.err = fmt.Errorf("%w: rev 必须 ≥ 1", cmdb.ErrValidation)
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/cis/service:pay", `{"patch":{}}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("rev 0 update status = %d, want 400", w.Code)
	}
}

func TestCMDBSearchQueryParsing(t *testing.T) {
	stub := &stubCMDBService{
		items:     []cmdb.CISummary{{Key: "service:pay"}},
		truncated: true,
	}
	h := newCMDBTestHandler(stub)
	w := doChatRequest(h, http.MethodGet, "/api/cmdb/cis?q=pay&type=service&project=pay&env=prod&owner=team-a&label=tier:core&status=all&limit=5", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	want := cmdb.Filter{Q: "pay", Type: "service", Project: "pay", Env: "prod", Owner: "team-a", LabelKey: "tier", LabelValue: "core", Status: "all", Limit: 5}
	if stub.lastFilter != want {
		t.Errorf("filter = %+v, want %+v", stub.lastFilter, want)
	}
	body := decodeBody(t, w.Body.Bytes())
	if body["truncated"] != true || len(body["items"].([]any)) != 1 {
		t.Errorf("body = %v", body)
	}
	// empty result still serialises items as []
	stub.items = nil
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis", "", nil)
	if items, ok := decodeBody(t, w.Body.Bytes())["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty items = %s", w.Body.String())
	}
	for _, bad := range []string{"/api/cmdb/cis?label=novalue", "/api/cmdb/cis?label=:v", "/api/cmdb/cis?limit=abc", "/api/cmdb/cis?limit=-1"} {
		w = doChatRequest(h, http.MethodGet, bad, "", nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s → %d, want 400", bad, w.Code)
		}
	}
}

func TestCMDBNeighborsContextEvents(t *testing.T) {
	stub := &stubCMDBService{
		graph:  cmdb.Graph{Root: "service:pay", Nodes: []cmdb.CISummary{{Key: "service:pay"}}, Edges: []cmdb.Rel{}, Truncated: false},
		pack:   cmdb.ContextPack{CI: cmdb.CI{Key: "service:pay"}},
		events: []cmdb.Event{{CIKey: "service:pay", Kind: cmdb.EventCICreated, Actor: "alice"}},
	}
	h := newCMDBTestHandler(stub)

	w := doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:pay/neighbors?depth=2&rel=depends_on&limit=50", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("neighbors status = %d body=%s", w.Code, w.Body.String())
	}
	if stub.lastKey != "service:pay" || stub.lastOpts.Depth != 2 || stub.lastOpts.Rel != cmdb.RelDependsOn || stub.lastOpts.MaxNodes != 50 {
		t.Errorf("neighbor opts = key=%q %+v", stub.lastKey, stub.lastOpts)
	}
	body := decodeBody(t, w.Body.Bytes())
	if body["root"] != "service:pay" || body["truncated"] != false {
		t.Errorf("neighbor body = %v", body)
	}
	if w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:pay/neighbors?depth=x", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("bad depth status = %d", w.Code)
	}
	if w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:pay/neighbors?limit=x", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("bad limit status = %d", w.Code)
	}

	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:pay/context", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("context status = %d body=%s", w.Code, w.Body.String())
	}
	body = decodeBody(t, w.Body.Bytes())
	for _, field := range []string{"targets", "docs", "recent_events"} {
		if arr, ok := body[field].([]any); !ok || len(arr) != 0 {
			t.Errorf("context %s should be []: %s", field, w.Body.String())
		}
	}
	if body["ci"].(map[string]any)["key"] != "service:pay" {
		t.Errorf("context ci = %v", body["ci"])
	}

	w = doChatRequest(h, http.MethodGet, "/api/cmdb/cis/service:pay/events?limit=5", "", nil)
	if w.Code != http.StatusOK || stub.lastLimit != 5 {
		t.Errorf("events status=%d limit=%d", w.Code, stub.lastLimit)
	}
	if items := decodeBody(t, w.Body.Bytes())["items"].([]any); len(items) != 1 {
		t.Errorf("events items = %v", items)
	}
}

func TestCMDBRelationsAndLinksHandlers(t *testing.T) {
	stub := &stubCMDBService{
		rels:  []cmdb.Rel{{FromKey: "service:pay", Rel: cmdb.RelRunsOn, ToKey: "host:h1"}},
		links: []cmdb.Link{{CIKey: "service:pay", RefKind: cmdb.RefAccessTarget, RefKey: "web-01"}},
	}
	h := newCMDBTestHandler(stub)

	w := doChatRequest(h, http.MethodPost, "/api/cmdb/rels", `{"from":"service:pay","rel":"runs_on","to":"host:h1","confidence":0.8}`, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add rel status = %d body=%s", w.Code, w.Body.String())
	}
	if stub.lastRelIn.From != "service:pay" || stub.lastRelIn.Rel != cmdb.RelRunsOn || stub.lastRelIn.Confidence == nil || *stub.lastRelIn.Confidence != 0.8 {
		t.Errorf("rel input = %+v", stub.lastRelIn)
	}
	if rel := decodeBody(t, w.Body.Bytes())["rel"].(map[string]any); rel["rel"] != cmdb.RelRunsOn {
		t.Errorf("rel = %v", rel)
	}

	w = doChatRequest(h, http.MethodGet, "/api/cmdb/rels?ci=service:pay&rel=runs_on&limit=10", "", nil)
	if w.Code != http.StatusOK || stub.lastKey != "service:pay" || stub.lastRel != cmdb.RelRunsOn || stub.lastLimit != 10 {
		t.Errorf("list rels: status=%d key=%q rel=%q limit=%d", w.Code, stub.lastKey, stub.lastRel, stub.lastLimit)
	}
	if items := decodeBody(t, w.Body.Bytes())["items"].([]any); len(items) != 1 {
		t.Errorf("rels items = %v", items)
	}

	w = doChatRequest(h, http.MethodDelete, "/api/cmdb/rels?from=service:pay&rel=runs_on&to=host:h1", "", nil)
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ok"] != true {
		t.Errorf("remove rel: status=%d body=%s", w.Code, w.Body.String())
	}
	if stub.lastFrom != "service:pay" || stub.lastRel != cmdb.RelRunsOn || stub.lastTo != "host:h1" {
		t.Errorf("remove rel captured = %q %q %q", stub.lastFrom, stub.lastRel, stub.lastTo)
	}
	if w = doChatRequest(h, http.MethodDelete, "/api/cmdb/rels?from=service:pay&rel=runs_on", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("remove rel missing to = %d, want 400", w.Code)
	}

	w = doChatRequest(h, http.MethodPost, "/api/cmdb/links", `{"ci_key":"service:pay","ref_kind":"access_target","ref_key":"web-01","role":"access"}`, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("add link status = %d body=%s", w.Code, w.Body.String())
	}
	if stub.lastIn.CIKey != "service:pay" || stub.lastIn.RefKind != cmdb.RefAccessTarget || stub.lastIn.RefKey != "web-01" {
		t.Errorf("link input = %+v", stub.lastIn)
	}
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/links?ci=service:pay&ref_kind=access_target&ref_key=web-01", "", nil)
	if w.Code != http.StatusOK || stub.lastKey != "service:pay" || stub.lastFrom != cmdb.RefAccessTarget || stub.lastTo != "web-01" {
		t.Errorf("list links: status=%d key=%q kind=%q ref=%q", w.Code, stub.lastKey, stub.lastFrom, stub.lastTo)
	}
	w = doChatRequest(h, http.MethodDelete, "/api/cmdb/links?ci_key=service:pay&ref_kind=access_target&ref_key=web-01", "", nil)
	if w.Code != http.StatusOK || decodeBody(t, w.Body.Bytes())["ok"] != true {
		t.Errorf("remove link: status=%d body=%s", w.Code, w.Body.String())
	}
	if stub.lastKey != "service:pay" || stub.lastFrom != cmdb.RefAccessTarget || stub.lastTo != "web-01" {
		t.Errorf("remove link captured = %q %q %q", stub.lastKey, stub.lastFrom, stub.lastTo)
	}
	if w = doChatRequest(h, http.MethodDelete, "/api/cmdb/links?ci_key=service:pay&ref_kind=access_target", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("remove link missing ref_key = %d, want 400", w.Code)
	}
}

func TestCMDBSeedHandler(t *testing.T) {
	stub := &stubCMDBService{seed: cmdb.SeedResult{Applied: false, Proposed: []cmdb.SeedProposal{{TargetKey: "web-01", CIKey: "host:web-01", Type: cmdb.TypeHost}}}}
	h := newCMDBTestHandler(stub)
	w := doChatRequest(h, http.MethodPost, "/api/cmdb/seed", `{}`, nil)
	if w.Code != http.StatusOK || stub.lastApply {
		t.Errorf("seed dry-run: status=%d apply=%v body=%s", w.Code, stub.lastApply, w.Body.String())
	}
	if stub.actor != cmdb.ActorUnattributed {
		t.Errorf("seed actor = %q", stub.actor)
	}
	w = doChatRequest(h, http.MethodPost, "/api/cmdb/seed", `{"apply":true}`, func(r *http.Request) {
		r.Header.Set("X-Silphium-Actor", "ops")
	})
	if w.Code != http.StatusOK || !stub.lastApply || stub.actor != "ops" {
		t.Errorf("seed apply: status=%d apply=%v actor=%q", w.Code, stub.lastApply, stub.actor)
	}
	if proposed := decodeBody(t, w.Body.Bytes())["proposed"].([]any); len(proposed) != 1 {
		t.Errorf("seed body = %s", w.Body.String())
	}
}

// --- access targets integration at the gateway layer ---

func TestCMDBExportHandler(t *testing.T) {
	stub := &stubCMDBService{}
	h := newCMDBTestHandler(stub)
	// empty export still renders all three arrays.
	w := doChatRequest(h, http.MethodGet, "/api/cmdb/export", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export status=%d body=%s", w.Code, w.Body.String())
	}
	for _, field := range []string{"cis", "rels", "links"} {
		if _, ok := decodeBody(t, w.Body.Bytes())[field].([]any); !ok {
			t.Errorf("empty export missing array %q: %s", field, w.Body.String())
		}
	}

	stub.export = cmdb.Export{
		CIs:   []cmdb.CI{{Key: "service:pay", Type: cmdb.TypeService, Status: cmdb.StatusActive, Rev: 1}, {Key: "service:old", Type: cmdb.TypeService, Status: cmdb.StatusRetired, Rev: 3}},
		Rels:  []cmdb.Rel{{FromKey: "service:pay", Rel: cmdb.RelDependsOn, ToKey: "db:main"}},
		Links: []cmdb.Link{{CIKey: "service:pay", RefKind: cmdb.RefAccessTarget, RefKey: "web-01"}},
	}
	w = doChatRequest(h, http.MethodGet, "/api/cmdb/export", "", nil)
	body := decodeBody(t, w.Body.Bytes())
	if body["cis"].([]any)[1].(map[string]any)["status"] != cmdb.StatusRetired {
		t.Errorf("export should include retired CI: %s", w.Body.String())
	}
	if len(body["rels"].([]any)) != 1 || len(body["links"].([]any)) != 1 {
		t.Errorf("export body = %s", w.Body.String())
	}

	stub.err = cmdb.ErrValidation
	if w := doChatRequest(h, http.MethodGet, "/api/cmdb/export", "", nil); w.Code != http.StatusBadRequest {
		t.Errorf("export error status=%d", w.Code)
	}
}

func TestAccessTargetsCIFilter(t *testing.T) {
	accessStub := &stubAccessService{
		targets: []access.Target{
			{Key: "web-01", Kind: access.TargetKindSSH, Name: "Web 01", Project: "pay", Env: "prod", Address: "10.0.0.1", Enabled: true},
			{Key: "pg-main", Kind: access.TargetKindDB, Name: "PG", Project: "pay", Env: "prod", Address: "10.0.0.2", Engine: "postgres", Enabled: true},
			{Key: "other", Kind: access.TargetKindSSH, Name: "Other", Project: "other", Env: "dev", Address: "10.0.0.3", Enabled: true},
		},
	}
	cmdbStub := &stubCMDBService{keys: []string{"web-01"}}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(accessStub)
	srv.SetCMDB(cmdbStub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodGet, "/api/access/targets?ci=service:pay", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if cmdbStub.lastKey != "service:pay" {
		t.Errorf("LinkedTargetKeys key = %q", cmdbStub.lastKey)
	}
	items := decodeBody(t, w.Body.Bytes())["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["key"] != "web-01" {
		t.Errorf("ci filter items = %v", items)
	}

	// unknown CI / no links → empty list, not an error
	cmdbStub.keys = nil
	w = doChatRequest(h, http.MethodGet, "/api/access/targets?ci=service:unknown", "", nil)
	if w.Code != http.StatusOK || len(decodeBody(t, w.Body.Bytes())["items"].([]any)) != 0 {
		t.Errorf("unknown ci: status=%d body=%s", w.Code, w.Body.String())
	}

	// without CMDB the ci parameter is ignored and the full list comes back
	srvNoCMDB := NewServer(newTestConfig("http://127.0.0.1:1"))
	srvNoCMDB.SetAccess(accessStub)
	w = doChatRequest(srvNoCMDB.routes(), http.MethodGet, "/api/access/targets?ci=service:pay", "", nil)
	if len(decodeBody(t, w.Body.Bytes())["items"].([]any)) != 3 {
		t.Errorf("nil cmdb should ignore ci: %s", w.Body.String())
	}

	// project / env / kind / q filters
	for query, want := range map[string]int{
		"?project=pay":                2,
		"?env=dev":                    1,
		"?kind=db":                    1,
		"?q=10.0.0.2":                 1,
		"?q=OTHER":                    1,
		"?project=pay&kind=ssh":       1,
		"?ci=service:pay&project=dev": 0,
	} {
		w = doChatRequest(h, http.MethodGet, "/api/access/targets"+query, "", nil)
		if w.Code != http.StatusOK {
			t.Errorf("%s status = %d", query, w.Code)
			continue
		}
		if got := len(decodeBody(t, w.Body.Bytes())["items"].([]any)); got != want {
			t.Errorf("%s → %d items, want %d", query, got, want)
		}
	}

	// invalid CI key bubbles up as 400 from LinkedTargetKeys
	cmdbStub.err = fmt.Errorf("%w: key 无效", cmdb.ErrValidation)
	w = doChatRequest(h, http.MethodGet, "/api/access/targets?ci=BAD", "", nil)
	if w.Code != http.StatusBadRequest {
		t.Errorf("invalid ci status = %d, want 400", w.Code)
	}
}

func TestAccessTargetPostWithCIKey(t *testing.T) {
	accessStub := &stubAccessService{}
	cmdbStub := &stubCMDBService{ci: cmdb.CI{Key: "service:pay", Status: cmdb.StatusActive}}
	srv := NewServer(newTestConfig("http://127.0.0.1:1"))
	srv.SetAccess(accessStub)
	srv.SetCMDB(cmdbStub)
	h := srv.routes()

	w := doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"web-01","kind":"ssh","address":"10.0.0.1","ci_key":"service:pay"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	if cmdbStub.lastIn.CIKey != "service:pay" || cmdbStub.lastIn.RefKind != cmdb.RefAccessTarget || cmdbStub.lastIn.RefKey != "web-01" || cmdbStub.lastIn.Role != "access" {
		t.Errorf("AddLink input = %+v", cmdbStub.lastIn)
	}
	if accessStub.lastTarget.Key != "web-01" || cmdbStub.lastKey != "service:pay" {
		t.Errorf("target/ci captured: target=%q ci=%q", accessStub.lastTarget.Key, cmdbStub.lastKey)
	}

	// unknown CI → 404 and the target is NOT written
	accessStub.lastTarget = access.Target{}
	cmdbStub.getCIErr = fmt.Errorf("%w: service:nope", cmdb.ErrNotFound)
	w = doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"web-02","kind":"ssh","address":"10.0.0.2","ci_key":"service:nope"}`, nil)
	if w.Code != http.StatusNotFound || accessStub.lastTarget.Key != "" {
		t.Errorf("unknown ci: status=%d targetWritten=%q", w.Code, accessStub.lastTarget.Key)
	}

	// retired CI → 409 and not written
	cmdbStub.getCIErr = nil
	cmdbStub.ci = cmdb.CI{Key: "service:old", Status: cmdb.StatusRetired}
	w = doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"web-03","kind":"ssh","address":"10.0.0.3","ci_key":"service:old"}`, nil)
	if w.Code != http.StatusConflict || accessStub.lastTarget.Key != "" {
		t.Errorf("retired ci: status=%d targetWritten=%q", w.Code, accessStub.lastTarget.Key)
	}

	// link failure after target write names the target key for manual repair
	cmdbStub.ci = cmdb.CI{Key: "service:pay", Status: cmdb.StatusActive}
	cmdbStub.addLinkErr = fmt.Errorf("%w: target_already_linked", cmdb.ErrConflict)
	w = doChatRequest(h, http.MethodPost, "/api/access/targets",
		`{"key":"web-04","kind":"ssh","address":"10.0.0.4","ci_key":"service:pay"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("link failure status = %d body=%s", w.Code, w.Body.String())
	}
	if msg := decodeBody(t, w.Body.Bytes())["error"].(string); !containsAll(msg, "web-04", "service:pay", "target_already_linked") {
		t.Errorf("link failure message = %q", msg)
	}
	if accessStub.lastTarget.Key != "web-04" {
		t.Errorf("target should have been written before the link attempt")
	}

	// CMDB disabled → 503 and nothing written
	cmdbStub.addLinkErr = nil
	srvNoCMDB := NewServer(newTestConfig("http://127.0.0.1:1"))
	srvNoCMDB.SetAccess(accessStub)
	accessStub.lastTarget = access.Target{}
	w = doChatRequest(srvNoCMDB.routes(), http.MethodPost, "/api/access/targets",
		`{"key":"web-05","kind":"ssh","address":"10.0.0.5","ci_key":"service:pay"}`, nil)
	if w.Code != http.StatusServiceUnavailable || accessStub.lastTarget.Key != "" {
		t.Errorf("cmdb disabled: status=%d targetWritten=%q", w.Code, accessStub.lastTarget.Key)
	}

	// without ci_key behaviour is unchanged
	w = doChatRequest(srvNoCMDB.routes(), http.MethodPost, "/api/access/targets",
		`{"key":"web-06","kind":"ssh","address":"10.0.0.6"}`, nil)
	if w.Code != http.StatusOK || accessStub.lastTarget.Key != "web-06" {
		t.Errorf("plain post: status=%d target=%q", w.Code, accessStub.lastTarget.Key)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}
