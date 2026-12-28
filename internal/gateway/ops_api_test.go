package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/ops"
)

type fakeOpsService struct {
	OpsService

	capabilities []ops.Capability
	adapters     []ops.Adapter
	profiles     []ops.Profile
	available    []ops.AvailablePlaybook
	playbooks    map[string]ops.Playbook
	versions     map[string][]ops.PlaybookVersion
	runs         []ops.Run
	gates        map[string][]ops.Gate
	evidences    []ops.Evidence
	events       []ops.Event
	validation   ops.PlaybookValidation

	lastProfileActor ops.Actor
	lastProfileRev   int
	lastRawDef       []byte
	lastDraftKey     string
	lastDraftVersion int
	lastDraftRev     int
	lastDraftProfile string
	lastConfirmedBy  string
	lastConfirmActor ops.Actor
	confirmErr       error
	startReq         ops.StartRunRequest
	startCalled      bool
	startErr         error
	resumeCalled     bool
	resumeActor      ops.Actor
	cancelCalled     bool
	cancelReason     string
	cancelActor      ops.Actor
	decideCalled     bool
	decideDecision   string
	decideReason     string
	decideBy         string
	decideActor      ops.Actor
	decideErr        error
	listRunsFilter   ops.RunFilter
}

func (f *fakeOpsService) Capabilities(context.Context) ([]ops.Capability, []ops.Adapter, error) {
	return append([]ops.Capability(nil), f.capabilities...), append([]ops.Adapter(nil), f.adapters...), nil
}

func (f *fakeOpsService) Capability(_ context.Context, key string, version int) (ops.Capability, []ops.Adapter, error) {
	var found *ops.Capability
	for i := range f.capabilities {
		c := f.capabilities[i]
		if c.Key != key {
			continue
		}
		if version > 0 && c.Version != version {
			continue
		}
		if found == nil || c.Version > found.Version {
			cp := c
			found = &cp
		}
	}
	if found == nil {
		return ops.Capability{}, nil, fmt.Errorf("%w: capability %s", ops.ErrNotFound, key)
	}
	var adapters []ops.Adapter
	for _, a := range f.adapters {
		if a.Capability == found.Key && a.CapabilityVersion == found.Version {
			adapters = append(adapters, a)
		}
	}
	return *found, adapters, nil
}

func (f *fakeOpsService) Profiles(context.Context) ([]ops.Profile, error) {
	return append([]ops.Profile(nil), f.profiles...), nil
}

func (f *fakeOpsService) Profile(_ context.Context, key string) (ops.Profile, error) {
	for _, p := range f.profiles {
		if p.Key == key {
			return p, nil
		}
	}
	return ops.Profile{}, fmt.Errorf("%w: profile %s", ops.ErrNotFound, key)
}

func (f *fakeOpsService) CreateProfile(_ context.Context, p ops.Profile, actor ops.Actor) (ops.Profile, error) {
	f.lastProfileActor = actor
	p.Rev = 1
	f.profiles = append(f.profiles, p)
	return p, nil
}

func (f *fakeOpsService) UpdateProfile(_ context.Context, p ops.Profile, expectedRev int, actor ops.Actor) (ops.Profile, error) {
	f.lastProfileActor = actor
	f.lastProfileRev = expectedRev
	for i := range f.profiles {
		if f.profiles[i].Key != p.Key {
			continue
		}
		if f.profiles[i].Rev != expectedRev {
			return ops.Profile{}, fmt.Errorf("%w: profile %s rev=%d, 期望 %d", ops.ErrConflict, p.Key, f.profiles[i].Rev, expectedRev)
		}
		p.Rev = expectedRev + 1
		f.profiles[i] = p
		return p, nil
	}
	return ops.Profile{}, fmt.Errorf("%w: profile %s", ops.ErrNotFound, p.Key)
}

func (f *fakeOpsService) AvailablePlaybooks(context.Context, string) ([]ops.AvailablePlaybook, error) {
	return append([]ops.AvailablePlaybook(nil), f.available...), nil
}

func (f *fakeOpsService) Playbook(_ context.Context, key string) (ops.Playbook, error) {
	pb, ok := f.playbooks[key]
	if !ok {
		return ops.Playbook{}, fmt.Errorf("%w: playbook %s", ops.ErrNotFound, key)
	}
	return pb, nil
}

func (f *fakeOpsService) PlaybookVersions(_ context.Context, key string) ([]ops.PlaybookVersion, error) {
	return append([]ops.PlaybookVersion(nil), f.versions[key]...), nil
}

func (f *fakeOpsService) PlaybookVersion(_ context.Context, key string, version int) (ops.PlaybookVersion, error) {
	for _, v := range f.versions[key] {
		if v.Version == version {
			return v, nil
		}
	}
	return ops.PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ops.ErrNotFound, key, version)
}

func (f *fakeOpsService) CreatePlaybookDraft(_ context.Context, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error) {
	f.lastRawDef = append([]byte(nil), raw...)
	f.lastProfileActor = actor
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ops.PlaybookVersion{}, err
	}
	key, _ := doc["key"].(string)
	name, _ := doc["name"].(string)
	desc, _ := doc["description"].(string)
	if f.playbooks == nil {
		f.playbooks = map[string]ops.Playbook{}
	}
	f.playbooks[key] = ops.Playbook{Key: key, Name: name, Description: desc, Rev: 1}
	v := ops.PlaybookVersion{PlaybookKey: key, Version: 1, Status: ops.PlaybookDraft, Definition: doc, Rev: 1}
	if f.versions == nil {
		f.versions = map[string][]ops.PlaybookVersion{}
	}
	f.versions[key] = []ops.PlaybookVersion{v}
	return v, nil
}

func (f *fakeOpsService) DraftNextPlaybookVersion(_ context.Context, key string, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error) {
	f.lastRawDef = append([]byte(nil), raw...)
	f.lastDraftKey = key
	f.lastProfileActor = actor
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ops.PlaybookVersion{}, err
	}
	if _, ok := f.playbooks[key]; !ok {
		return ops.PlaybookVersion{}, fmt.Errorf("%w: playbook %s", ops.ErrNotFound, key)
	}
	next := len(f.versions[key]) + 1
	v := ops.PlaybookVersion{PlaybookKey: key, Version: next, Status: ops.PlaybookDraft, Definition: doc, Rev: 1}
	f.versions[key] = append(f.versions[key], v)
	return v, nil
}

func (f *fakeOpsService) UpdatePlaybookDraft(_ context.Context, key string, version, expectedRev int, raw []byte, actor ops.Actor) (ops.PlaybookVersion, error) {
	f.lastRawDef = append([]byte(nil), raw...)
	f.lastDraftKey = key
	f.lastDraftVersion = version
	f.lastDraftRev = expectedRev
	f.lastProfileActor = actor
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ops.PlaybookVersion{}, err
	}
	for i := range f.versions[key] {
		if f.versions[key][i].Version != version {
			continue
		}
		if f.versions[key][i].Status != ops.PlaybookDraft {
			return ops.PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 非 draft", ops.ErrImmutable, key, version)
		}
		if expectedRev != f.versions[key][i].Rev {
			return ops.PlaybookVersion{}, fmt.Errorf("%w: rev 冲突", ops.ErrConflict)
		}
		f.versions[key][i].Definition = doc
		f.versions[key][i].Rev = expectedRev + 1
		return f.versions[key][i], nil
	}
	return ops.PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ops.ErrNotFound, key, version)
}

func (f *fakeOpsService) ValidatePlaybookDraft(_ context.Context, key string, version int, profileKey string) (ops.PlaybookValidation, error) {
	f.lastDraftKey = key
	f.lastDraftVersion = version
	f.lastDraftProfile = profileKey
	out := f.validation
	out.ProfileKey = profileKey
	return out, nil
}

func (f *fakeOpsService) ConfirmPlaybookDraft(_ context.Context, key string, version, expectedRev int, profileKey, confirmedBy string, actor ops.Actor) (ops.PlaybookVersion, error) {
	f.lastDraftKey = key
	f.lastDraftVersion = version
	f.lastDraftRev = expectedRev
	f.lastDraftProfile = profileKey
	f.lastConfirmedBy = confirmedBy
	f.lastConfirmActor = actor
	if f.confirmErr != nil {
		return ops.PlaybookVersion{}, f.confirmErr
	}
	for i := range f.versions[key] {
		if f.versions[key][i].Version != version {
			continue
		}
		if f.versions[key][i].Status != ops.PlaybookDraft {
			return ops.PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d 已确认", ops.ErrImmutable, key, version)
		}
		now := time.Now().UTC()
		f.versions[key][i].Status = ops.PlaybookConfirmed
		f.versions[key][i].ConfirmedAt = &now
		f.versions[key][i].ConfirmedBy = confirmedBy
		f.versions[key][i].Rev = f.versions[key][i].Rev + 1
		return f.versions[key][i], nil
	}
	return ops.PlaybookVersion{}, fmt.Errorf("%w: playbook %s@%d", ops.ErrNotFound, key, version)
}

func (f *fakeOpsService) StartRun(_ context.Context, req ops.StartRunRequest) (ops.Run, error) {
	f.startCalled = true
	f.startReq = req
	if f.startErr != nil {
		return ops.Run{}, f.startErr
	}
	var run ops.Run
	for _, r := range f.runs {
		if r.PlaybookKey == req.PlaybookKey && r.ProfileKey == req.ProfileKey &&
			req.IdempotencyKey != "" && r.IdempotencyKey == req.IdempotencyKey {
			return r, nil
		}
	}
	if len(f.runs) > 0 && f.runs[0].ID != "" && f.startReq.PlaybookKey == "" {
		run = f.runs[0]
	} else {
		now := time.Now().UTC()
		run = ops.Run{
			ID: "run-new", PlaybookKey: req.PlaybookKey, PlaybookVersion: req.PlaybookVersion,
			ProfileKey: req.ProfileKey, Status: ops.RunRunning, CurrentStep: "step1",
			Summary: "运行已启动", Params: req.Params, IdempotencyKey: req.IdempotencyKey,
			StartedAt: now, UpdatedAt: now,
		}
	}
	if run.PlaybookVersion == 0 {
		run.PlaybookVersion = 1
	}
	f.runs = append([]ops.Run{run}, f.runs...)
	return run, nil
}

func (f *fakeOpsService) GetRun(_ context.Context, id string) (ops.Run, error) {
	for _, r := range f.runs {
		if r.ID == id {
			return r, nil
		}
	}
	return ops.Run{}, fmt.Errorf("%w: run %s", ops.ErrNotFound, id)
}

func (f *fakeOpsService) ListRuns(_ context.Context, filter ops.RunFilter) ([]ops.Run, error) {
	f.listRunsFilter = filter
	out := make([]ops.Run, 0, len(f.runs))
	for _, r := range f.runs {
		if filter.ProfileKey != "" && r.ProfileKey != filter.ProfileKey {
			continue
		}
		if filter.Status != "" && r.Status != filter.Status {
			continue
		}
		out = append(out, r)
	}
	offset := 0
	if filter.Cursor != "" {
		offset, _ = strconv.Atoi(filter.Cursor)
	}
	if offset > len(out) {
		offset = len(out)
	}
	out = out[offset:]
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (f *fakeOpsService) ResumeRun(_ context.Context, id string, actor ops.Actor) (ops.Run, error) {
	f.resumeCalled = true
	f.resumeActor = actor
	for i := range f.runs {
		if f.runs[i].ID == id {
			f.runs[i].Status = ops.RunRunning
			return f.runs[i], nil
		}
	}
	return ops.Run{}, fmt.Errorf("%w: run %s", ops.ErrNotFound, id)
}

func (f *fakeOpsService) CancelRun(_ context.Context, id, reason string, actor ops.Actor) (ops.Run, error) {
	f.cancelCalled = true
	f.cancelReason = reason
	f.cancelActor = actor
	for i := range f.runs {
		if f.runs[i].ID == id {
			f.runs[i].Status = ops.RunCancelled
			f.runs[i].CancelReason = reason
			f.runs[i].Summary = "运行已取消：" + reason
			return f.runs[i], nil
		}
	}
	return ops.Run{}, fmt.Errorf("%w: run %s", ops.ErrNotFound, id)
}

func (f *fakeOpsService) DecideGate(_ context.Context, gateID, decision, comment, decidedBy string, actor ops.Actor) (ops.Gate, error) {
	f.decideCalled = true
	f.decideDecision = decision
	f.decideReason = comment
	f.decideBy = decidedBy
	f.decideActor = actor
	if f.decideErr != nil {
		return ops.Gate{}, f.decideErr
	}
	for runID, list := range f.gates {
		for i := range list {
			if list[i].ID != gateID {
				continue
			}
			if list[i].Status != ops.GatePending {
				return ops.Gate{}, fmt.Errorf("%w: gate %s 已经是 %s", ops.ErrGateConflict, gateID, list[i].Status)
			}
			if strings.HasPrefix(strings.ToLower(decision), "approv") {
				list[i].Status = ops.GateApproved
			} else {
				list[i].Status = ops.GateRejected
			}
			list[i].DecidedBy = decidedBy
			list[i].Comment = comment
			f.gates[runID] = list
			for j := range f.runs {
				if f.runs[j].ID == runID {
					if list[i].Status == ops.GateApproved {
						f.runs[j].Status = ops.RunRunning
					} else {
						f.runs[j].Status = ops.RunCancelled
					}
				}
			}
			return list[i], nil
		}
	}
	return ops.Gate{}, fmt.Errorf("%w: gate %s", ops.ErrNotFound, gateID)
}

func (f *fakeOpsService) ListGatesByRun(_ context.Context, runID string) ([]ops.Gate, error) {
	return append([]ops.Gate(nil), f.gates[runID]...), nil
}

func (f *fakeOpsService) ListEvidence(_ context.Context, runID string, filter ops.EvidenceFilter) ([]ops.Evidence, error) {
	out := make([]ops.Evidence, 0, len(f.evidences))
	for _, ev := range f.evidences {
		if runID != "" && ev.RunID != runID {
			continue
		}
		out = append(out, ev)
	}
	offset := 0
	if filter.Cursor != "" {
		offset, _ = strconv.Atoi(filter.Cursor)
	}
	if offset > len(out) {
		offset = len(out)
	}
	out = out[offset:]
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (f *fakeOpsService) GetEvidence(_ context.Context, id string) (ops.Evidence, error) {
	for _, ev := range f.evidences {
		if ev.ID == id {
			return ev, nil
		}
	}
	return ops.Evidence{}, fmt.Errorf("%w: evidence %s", ops.ErrNotFound, id)
}

func (f *fakeOpsService) ListEvents(_ context.Context, filter ops.EventFilter) ([]ops.Event, error) {
	out := make([]ops.Event, 0, len(f.events))
	for _, ev := range f.events {
		if filter.RunID != "" && ev.RunID != filter.RunID {
			continue
		}
		if filter.Kind != "" && ev.Kind != filter.Kind {
			continue
		}
		out = append(out, ev)
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > len(out) {
		offset = len(out)
	}
	out = out[offset:]
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func newFakeOps() *fakeOpsService {
	return &fakeOpsService{
		capabilities: []ops.Capability{{
			Key: "aws.identity.caller", Version: 1, Name: "读取 AWS 调用身份",
			Effect: ops.EffectRead, Idempotent: true, TimeoutSec: 30,
		}},
		adapters: []ops.Adapter{{
			Key: "aws-cli", Version: 1, Capability: "aws.identity.caller",
			CapabilityVersion: 1, Kind: ops.AdapterKindCLI, TimeoutSec: 30,
		}},
		playbooks: map[string]ops.Playbook{},
		versions:  map[string][]ops.PlaybookVersion{},
		gates:     map[string][]ops.Gate{},
		validation: ops.PlaybookValidation{
			OK: true, Issues: []ops.PlaybookIssue{}, Capabilities: []string{"aws.identity.caller@1"},
			Gates: []string{}, RollbackSteps: []string{},
		},
	}
}

func opsTestServer(f *fakeOpsService) *Server {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	s.SetOps(f)
	return s
}

func opsTestRequest(t *testing.T, s *Server, method, path string, body any, actor ops.Actor) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if actor != (ops.Actor{}) {
		raw, err := json.Marshal(actor)
		if err != nil {
			t.Fatalf("marshal actor: %v", err)
		}
		req.Header.Set(opsActorHeader, string(raw))
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	return w
}

func opsDecodeMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode JSON %s: %v", string(data), err)
	}
	return out
}

func TestOpsCapabilitiesAndProfilesAPI(t *testing.T) {
	fake := newFakeOps()
	s := opsTestServer(fake)

	w := opsTestRequest(t, s, http.MethodGet, "/api/ops/capabilities?limit=1", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("capabilities status = %d body=%s", w.Code, w.Body.String())
	}
	body := opsDecodeMap(t, w.Body.Bytes())
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("capabilities items = %#v", body["items"])
	}
	first := items[0].(map[string]any)
	adapters, _ := first["adapters"].([]any)
	if len(adapters) != 1 || adapters[0].(map[string]any)["key"] != "aws-cli" {
		t.Fatalf("capability adapters = %#v", first["adapters"])
	}
	if _, ok := body["next_cursor"]; !ok {
		t.Fatalf("missing next_cursor: %#v", body)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/capabilities/aws.identity.caller?version=1", nil, ops.Actor{}); w.Code != http.StatusOK {
		t.Fatalf("capability show status = %d body=%s", w.Code, w.Body.String())
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/capabilities/missing", nil, ops.Actor{}); w.Code != http.StatusNotFound {
		t.Fatalf("missing capability status = %d", w.Code)
	}

	actor := ops.Actor{SessionID: "session-p", TurnID: "turn-p", BotKey: "qodercn"}
	profileBody := map[string]any{
		"project": "proj", "env": "dev",
		"bindings": []map[string]any{{"capability": "aws.identity.caller", "capability_version": 1, "adapter": "aws-cli", "adapter_version": 1}},
		"vars":     map[string]any{"region": "us-east-1"}, "secret_refs": map[string]string{"aws": "env://AWS_PROFILE"},
		"policy": map[string]any{"allow_write": false},
	}
	w = opsTestRequest(t, s, http.MethodPut, "/api/ops/profiles/dev", profileBody, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("create profile status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.lastProfileActor != actor {
		t.Fatalf("profile actor = %+v, want %+v", fake.lastProfileActor, actor)
	}
	created := opsDecodeMap(t, w.Body.Bytes())
	if created["rev"].(float64) != 1 {
		t.Fatalf("created rev = %v", created["rev"])
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/profiles", nil, ops.Actor{}); w.Code != http.StatusOK {
		t.Fatalf("profiles list status = %d", w.Code)
	} else {
		list := opsDecodeMap(t, w.Body.Bytes())
		if len(list["items"].([]any)) != 1 {
			t.Fatalf("profiles list = %#v", list)
		}
	}
	updateBody := map[string]any{
		"project": "proj", "env": "dev", "bindings": profileBody["bindings"],
		"rev": 99,
	}
	if w := opsTestRequest(t, s, http.MethodPut, "/api/ops/profiles/dev", updateBody, actor); w.Code != http.StatusConflict {
		t.Fatalf("stale profile rev status = %d body=%s", w.Code, w.Body.String())
	}
	updateBody["rev"] = 1
	w = opsTestRequest(t, s, http.MethodPut, "/api/ops/profiles/dev", updateBody, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("update profile status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.lastProfileRev != 1 {
		t.Fatalf("update expected rev = %d", fake.lastProfileRev)
	}
	if got := opsDecodeMap(t, w.Body.Bytes())["rev"].(float64); got != 2 {
		t.Fatalf("updated rev = %v", got)
	}
}

func TestOpsPlaybookLifecycleAPI(t *testing.T) {
	fake := newFakeOps()
	s := opsTestServer(fake)
	actor := ops.Actor{SessionID: "session-pb", TurnID: "turn-pb", BotKey: "qodercn"}
	definition := map[string]any{
		"api_version": ops.PlaybookAPIVersion,
		"steps": []map[string]any{{
			"id": "caller", "capability": "aws.identity.caller", "version": 1,
		}},
	}
	w := opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks", map[string]any{
		"key": "preflight", "name": "只读预检", "description": "desc", "definition": definition,
	}, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("create playbook status = %d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(string(fake.lastRawDef), `"key":"preflight"`) ||
		!strings.Contains(string(fake.lastRawDef), `"name":"只读预检"`) {
		t.Fatalf("normalized definition = %s", string(fake.lastRawDef))
	}
	if fake.lastProfileActor != actor {
		t.Fatalf("playbook actor = %+v, want %+v", fake.lastProfileActor, actor)
	}
	if got := opsDecodeMap(t, w.Body.Bytes())["status"]; got != ops.PlaybookDraft {
		t.Fatalf("draft status = %v", got)
	}

	// Definition key mismatch is rejected before touching storage.
	badDef := map[string]any{"api_version": ops.PlaybookAPIVersion, "key": "other", "name": "x"}
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks", map[string]any{
		"key": "preflight", "name": "x", "definition": badDef,
	}, actor); w.Code != http.StatusBadRequest {
		t.Fatalf("mismatched definition key status = %d body=%s", w.Code, w.Body.String())
	}

	newDef := map[string]any{"api_version": ops.PlaybookAPIVersion, "key": "preflight", "name": "只读预检 v2"}
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks/preflight/versions", map[string]any{"definition": newDef}, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("draft next version status = %d body=%s", w.Code, w.Body.String())
	}
	if got := opsDecodeMap(t, w.Body.Bytes())["version"].(float64); got != 2 {
		t.Fatalf("next version = %v", got)
	}
	w = opsTestRequest(t, s, http.MethodPut, "/api/ops/playbooks/preflight/versions/2", map[string]any{
		"definition": newDef, "rev": 1,
	}, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("update draft status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.lastDraftVersion != 2 || fake.lastDraftRev != 1 {
		t.Fatalf("update draft captured version=%d rev=%d", fake.lastDraftVersion, fake.lastDraftRev)
	}

	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks/preflight/versions/2/validate?profile=dev", nil, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("validate status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.lastDraftProfile != "dev" {
		t.Fatalf("validate profile = %q", fake.lastDraftProfile)
	}
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks/preflight/versions/2/validate", map[string]any{"profile": "dev2"}, actor)
	if w.Code != http.StatusOK || fake.lastDraftProfile != "dev2" {
		t.Fatalf("validate body profile status=%d profile=%q", w.Code, fake.lastDraftProfile)
	}

	// Validation failure blocks confirmation and lists issues in error.
	fake.confirmErr = &ops.PlaybookValidationError{Validation: ops.PlaybookValidation{
		OK: false,
		Issues: []ops.PlaybookIssue{{
			Code: "missing_capability", Message: "capability aws.identity.caller@1 未安装",
		}},
	}}
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks/preflight/versions/2/confirm", map[string]any{
		"profile": "dev", "rev": 1,
	}, actor)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "missing_capability") {
		t.Fatalf("failed confirm status=%d body=%s", w.Code, w.Body.String())
	}
	fake.confirmErr = nil
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/playbooks/preflight/versions/2/confirm", map[string]any{
		"profile": "dev", "rev": 1,
	}, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("confirm status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.lastConfirmedBy != "qodercn" || fake.lastConfirmActor != actor || fake.lastDraftRev != 1 {
		t.Fatalf("confirm captured by=%q actor=%+v rev=%d", fake.lastConfirmedBy, fake.lastConfirmActor, fake.lastDraftRev)
	}

	// Confirmed version can no longer be changed.
	w = opsTestRequest(t, s, http.MethodPut, "/api/ops/playbooks/preflight/versions/2", map[string]any{
		"definition": newDef, "rev": 2,
	}, actor)
	if w.Code != http.StatusConflict {
		t.Fatalf("modify confirmed status = %d body=%s", w.Code, w.Body.String())
	}

	fake.available = []ops.AvailablePlaybook{{
		Key: "preflight", Name: "只读预检", Description: "desc", Version: 2,
		Capabilities: []string{"aws.identity.caller@1"}, Gates: []string{}, RollbackSteps: []string{},
	}}
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/playbooks?profile=dev", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("list playbooks status = %d body=%s", w.Code, w.Body.String())
	}
	list := opsDecodeMap(t, w.Body.Bytes())
	items := list["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["version"].(float64) != 2 {
		t.Fatalf("available playbooks = %#v", list)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/playbooks/preflight", nil, ops.Actor{}); w.Code != http.StatusOK {
		t.Fatalf("playbook show status = %d", w.Code)
	} else {
		detail := opsDecodeMap(t, w.Body.Bytes())
		if len(detail["versions"].([]any)) != 2 {
			t.Fatalf("playbook versions = %#v", detail["versions"])
		}
	}
}

func TestOpsRunEnvelopeGateAndConstraints(t *testing.T) {
	now := time.Now().UTC()
	fake := newFakeOps()
	fake.runs = []ops.Run{{
		ID: "run-gate", PlaybookKey: "preflight", PlaybookVersion: 2, ProfileKey: "prod",
		Status: ops.RunWaitingGate, CurrentStep: "apply", Summary: "等待人工确认",
		StartedAt: now.Add(-time.Minute), UpdatedAt: now,
	}}
	gateRun := fake.runs[0]
	fake.gates["run-gate"] = []ops.Gate{{
		ID: "gate-1", RunID: "run-gate", StepID: "apply", Status: ops.GatePending,
		Prompt: "确认执行写入", RiskSummary: "修改 ECS 服务", RequestedAt: now,
	}}
	fake.evidences = []ops.Evidence{{
		ID: "ev-1", RunID: "run-gate", StepID: "plan", Kind: ops.EvidencePlan,
		Content: "SECRET_RAW_LOG_SHOULD_NOT_APPEAR", CreatedAt: now,
	}}
	s := opsTestServer(fake)
	actor := ops.Actor{SessionID: "session-a", TurnID: "turn-a", BotKey: "qodercn"}

	// Start request only accepts the fixed whitelist; raw command/adapter are rejected.
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/runs", map[string]any{
		"playbook": "preflight", "profile": "prod", "command": "aws s3 rm",
	}, actor); w.Code != http.StatusBadRequest {
		t.Fatalf("start with raw command status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.startCalled {
		t.Fatal("StartRun called for rejected raw command request")
	}
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/runs", map[string]any{
		"playbook": "preflight", "profile": "prod", "adapter": "aws-cli",
	}, actor); w.Code != http.StatusBadRequest {
		t.Fatalf("start with adapter status = %d", w.Code)
	}

	w := opsTestRequest(t, s, http.MethodPost, "/api/ops/runs", map[string]any{
		"playbook": "preflight", "version": 2, "profile": "prod",
		"params": map[string]any{"expected": "123"}, "idempotency_key": "idem-1",
	}, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("start run status = %d body=%s", w.Code, w.Body.String())
	}
	if !fake.startCalled || fake.startReq.PlaybookKey != "preflight" || fake.startReq.PlaybookVersion != 2 ||
		fake.startReq.ProfileKey != "prod" || fake.startReq.IdempotencyKey != "idem-1" ||
		fake.startReq.Actor != actor || fake.startReq.Params["expected"] != "123" {
		t.Fatalf("StartRun captured = %+v", fake.startReq)
	}
	env := opsDecodeMap(t, w.Body.Bytes())
	expectedFields := []string{
		"run_id", "status", "playbook", "profile", "current_step", "summary",
		"pending_gate", "evidence_refs", "next_actions", "updated_at",
	}
	for _, field := range expectedFields {
		if _, ok := env[field]; !ok {
			t.Fatalf("envelope missing %q: %#v", field, env)
		}
	}
	if len(env) != len(expectedFields) {
		t.Fatalf("envelope has extra fields: %#v", env)
	}
	if strings.Contains(w.Body.String(), "SECRET_RAW_LOG_SHOULD_NOT_APPEAR") ||
		strings.Contains(w.Body.String(), `"params"`) || strings.Contains(w.Body.String(), `"env"`) {
		t.Fatalf("envelope leaked raw data: %s", w.Body.String())
	}

	// Active write conflict returns 409 plus existing run summary.
	fake.startCalled = false
	fake.startErr = &ops.ActiveWriteRunError{TargetKey: "proj/prod", Run: gateRun}
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/runs", map[string]any{
		"playbook": "preflight", "profile": "prod",
	}, actor)
	if w.Code != http.StatusConflict {
		t.Fatalf("active write conflict status = %d body=%s", w.Code, w.Body.String())
	}
	conflict := opsDecodeMap(t, w.Body.Bytes())
	if !strings.Contains(conflict["error"].(string), "run-gate") {
		t.Fatalf("conflict error = %v", conflict["error"])
	}
	if existing, ok := conflict["existing_run"].(map[string]any); !ok || existing["run_id"] != "run-gate" {
		t.Fatalf("conflict existing_run = %#v", conflict["existing_run"])
	}

	// Preflight gap list stays in error text and no run is returned.
	fake.startErr = &ops.PreflightError{Result: ops.PreflightResult{Gaps: []ops.PlaybookIssue{{
		Code: "missing_binding", Message: "profile 缺少 aws.identity.caller@1 绑定",
	}}}}
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/runs", map[string]any{
		"playbook": "preflight", "profile": "prod",
	}, actor)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "missing_binding") {
		t.Fatalf("preflight error status=%d body=%s", w.Code, w.Body.String())
	}
	fake.startErr = nil

	// Status envelope exposes pending gate and evidence refs without raw content.
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/runs/run-gate", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("run status = %d body=%s", w.Code, w.Body.String())
	}
	statusEnv := opsDecodeMap(t, w.Body.Bytes())
	pending, _ := statusEnv["pending_gate"].(map[string]any)
	if pending == nil || pending["id"] != "gate-1" || pending["risk_summary"] != "修改 ECS 服务" {
		t.Fatalf("pending_gate = %#v", statusEnv["pending_gate"])
	}
	refs, _ := statusEnv["evidence_refs"].([]any)
	if len(refs) != 1 || refs[0] != "ev-1" {
		t.Fatalf("evidence_refs = %#v", statusEnv["evidence_refs"])
	}
	nextActions, _ := statusEnv["next_actions"].([]any)
	if len(nextActions) != 1 || nextActions[0] != "decide_gate:gate-1" {
		t.Fatalf("next_actions = %#v", statusEnv["next_actions"])
	}
	if strings.Contains(w.Body.String(), "SECRET_RAW_LOG_SHOULD_NOT_APPEAR") {
		t.Fatalf("run status leaked raw evidence: %s", w.Body.String())
	}

	// Gate decision must be explicit and records actor.
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/gates/gate-1/decide", map[string]any{"reason": "ok"}, actor); w.Code != http.StatusBadRequest {
		t.Fatalf("implicit gate decision status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.decideCalled {
		t.Fatal("DecideGate called without explicit decision")
	}
	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/gates/gate-1/decide", map[string]any{
		"decision": "approve", "reason": "已核对",
	}, actor)
	if w.Code != http.StatusOK {
		t.Fatalf("approve gate status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.decideDecision != "approve" || fake.decideReason != "已核对" ||
		fake.decideActor != actor || fake.decideBy != "qodercn" {
		t.Fatalf("DecideGate captured decision=%q reason=%q by=%q actor=%+v",
			fake.decideDecision, fake.decideReason, fake.decideBy, fake.decideActor)
	}
	approved := opsDecodeMap(t, w.Body.Bytes())
	if approved["run_id"] != "run-gate" || approved["status"] != ops.RunRunning || approved["pending_gate"] != nil {
		t.Fatalf("approved envelope = %#v", approved)
	}
	// Repeated decision returns conflict.
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/gates/gate-1/decide", map[string]any{"decision": "reject"}, actor); w.Code != http.StatusConflict {
		t.Fatalf("duplicate gate decision status = %d body=%s", w.Code, w.Body.String())
	}
	fake.decideErr = fmt.Errorf("%w: gate busy", ops.ErrGateConflict)
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/gates/gate-1/decide", map[string]any{"decision": "reject"}, actor); w.Code != http.StatusConflict {
		t.Fatalf("gate conflict status = %d", w.Code)
	}
	fake.decideErr = nil
}

func TestOpsRunsPaginationResumeCancel(t *testing.T) {
	now := time.Now().UTC()
	fake := newFakeOps()
	for i := 0; i < 3; i++ {
		fake.runs = append(fake.runs, ops.Run{
			ID: fmt.Sprintf("run-%d", i), PlaybookKey: "preflight", PlaybookVersion: 1,
			ProfileKey: "dev", Status: ops.RunInterrupted, StartedAt: now.Add(-time.Duration(i) * time.Minute),
			UpdatedAt: now,
		})
	}
	s := opsTestServer(fake)
	actor := ops.Actor{SessionID: "session-r", BotKey: "codex"}

	w := opsTestRequest(t, s, http.MethodGet, "/api/ops/runs?profile=dev&status=interrupted&limit=2", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("list runs status = %d body=%s", w.Code, w.Body.String())
	}
	if fake.listRunsFilter.ProfileKey != "dev" || fake.listRunsFilter.Status != ops.RunInterrupted ||
		fake.listRunsFilter.Limit != 3 || fake.listRunsFilter.Cursor != "0" {
		t.Fatalf("ListRuns filter = %+v", fake.listRunsFilter)
	}
	page := opsDecodeMap(t, w.Body.Bytes())
	items := page["items"].([]any)
	if len(items) != 2 || page["next_cursor"] != "2" {
		t.Fatalf("first page = %#v", page)
	}
	if len(items[0].(map[string]any)) != 10 {
		t.Fatalf("run envelope item fields = %#v", items[0])
	}
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/runs?profile=dev&status=interrupted&limit=2&cursor=2", nil, ops.Actor{})
	page = opsDecodeMap(t, w.Body.Bytes())
	if len(page["items"].([]any)) != 1 || page["next_cursor"] != "" {
		t.Fatalf("second page = %#v", page)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/runs?limit=999", nil, ops.Actor{}); w.Code != http.StatusOK {
		t.Fatalf("limit clamp status = %d", w.Code)
	}
	if fake.listRunsFilter.Limit != 201 {
		t.Fatalf("clamped limit passed as %d, want 201", fake.listRunsFilter.Limit)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/runs?limit=abc", nil, ops.Actor{}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad limit status = %d", w.Code)
	}

	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/runs/run-0/resume", nil, actor)
	if w.Code != http.StatusOK || !fake.resumeCalled || fake.resumeActor != actor {
		t.Fatalf("resume status=%d called=%v actor=%+v body=%s", w.Code, fake.resumeCalled, fake.resumeActor, w.Body.String())
	}
	if got := opsDecodeMap(t, w.Body.Bytes())["status"]; got != ops.RunRunning {
		t.Fatalf("resume status field = %v", got)
	}

	w = opsTestRequest(t, s, http.MethodPost, "/api/ops/runs/run-1/cancel", map[string]any{"reason": "operator stop"}, actor)
	if w.Code != http.StatusOK || !fake.cancelCalled || fake.cancelReason != "operator stop" || fake.cancelActor != actor {
		t.Fatalf("cancel status=%d called=%v reason=%q actor=%+v body=%s",
			w.Code, fake.cancelCalled, fake.cancelReason, fake.cancelActor, w.Body.String())
	}
	cancelled := opsDecodeMap(t, w.Body.Bytes())
	if cancelled["status"] != ops.RunCancelled {
		t.Fatalf("cancelled envelope = %#v", cancelled)
	}
	if len(cancelled["evidence_refs"].([]any)) != 0 {
		t.Fatalf("cancelled evidence_refs = %#v", cancelled["evidence_refs"])
	}
}

func TestOpsEvidencePaginationAndSummary(t *testing.T) {
	now := time.Now().UTC()
	full := strings.Repeat("a", opsEvidenceViewMax+1024)
	sum := sha256.Sum256([]byte(full))
	fake := newFakeOps()
	fake.evidences = []ops.Evidence{{
		ID: "ev-big", RunID: "run-1", StepID: "step1", Kind: ops.EvidenceStdout,
		MediaType: "text/plain", Content: full, ContentSHA256: hex.EncodeToString(sum[:]),
		OriginalBytes: len(full), CreatedAt: now,
	}}
	fake.runs = []ops.Run{{ID: "run-1", Status: ops.RunWaitingGate, StartedAt: now, UpdatedAt: now}}
	s := opsTestServer(fake)

	w := opsTestRequest(t, s, http.MethodGet, "/api/ops/evidence/ev-big", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("evidence default status = %d body=%s", w.Code, w.Body.String())
	}
	ev := opsDecodeMap(t, w.Body.Bytes())
	if len(ev["content"].(string)) != opsEvidenceViewMax {
		t.Fatalf("default content bytes = %d", len(ev["content"].(string)))
	}
	if ev["truncated"] != true || ev["sha256"] != hex.EncodeToString(sum[:]) || ev["next_cursor"] != strconv.Itoa(opsEvidenceViewMax) {
		t.Fatalf("default evidence view = %#v", ev)
	}
	// Cursor pagination returns the rest of the redacted content.
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/evidence/ev-big?cursor="+strconv.Itoa(opsEvidenceViewMax), nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("evidence next page status = %d", w.Code)
	}
	next := opsDecodeMap(t, w.Body.Bytes())
	if len(next["content"].(string)) != 1024 || next["next_cursor"] != "" || next["truncated"] != false {
		t.Fatalf("evidence next page = %#v", next)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/evidence/ev-big?limit=bad", nil, ops.Actor{}); w.Code != http.StatusBadRequest {
		t.Fatalf("bad evidence limit status = %d", w.Code)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/evidence/missing", nil, ops.Actor{}); w.Code != http.StatusNotFound {
		t.Fatalf("missing evidence status = %d", w.Code)
	}

	fake.evidences = append(fake.evidences, ops.Evidence{
		ID: "ev-redacted", RunID: "run-1", StepID: "step2", Kind: ops.EvidencePlan,
		Content: "visible [REDACTED]", CreatedAt: now.Add(time.Second),
	})
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/runs/run-1/evidence?limit=1", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("evidence list status = %d body=%s", w.Code, w.Body.String())
	}
	list := opsDecodeMap(t, w.Body.Bytes())
	items := list["items"].([]any)
	if len(items) != 1 || list["next_cursor"] != "1" {
		t.Fatalf("evidence list = %#v", list)
	}
	item := items[0].(map[string]any)
	if _, hasContent := item["content"]; hasContent {
		t.Fatalf("evidence list must not inline full content: %#v", item)
	}
	if item["sha256"] == "" || item["truncated"] != false {
		t.Fatalf("evidence list metadata = %#v", item)
	}
	// Read page 2 returns redacted placeholder, never resolved secret.
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/evidence/ev-redacted", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("redacted evidence status = %d", w.Code)
	}
	redacted := opsDecodeMap(t, w.Body.Bytes())
	if redacted["content"] != "visible [REDACTED]" {
		t.Fatalf("redacted evidence content = %#v", redacted["content"])
	}

	// Events list pagination.
	fake.events = []ops.Event{
		{ID: "e1", TS: now, Kind: "run_started", RunID: "run-1", Actor: ops.Actor{SessionID: "s1"}},
		{ID: "e2", TS: now, Kind: "gate_requested", RunID: "run-1", GateID: "g1", Actor: ops.Actor{SessionID: "s1"}},
	}
	w = opsTestRequest(t, s, http.MethodGet, "/api/ops/runs/run-1/events?limit=1", nil, ops.Actor{})
	if w.Code != http.StatusOK {
		t.Fatalf("events status = %d body=%s", w.Code, w.Body.String())
	}
	events := opsDecodeMap(t, w.Body.Bytes())
	if len(events["items"].([]any)) != 1 || events["next_cursor"] != "1" {
		t.Fatalf("events page = %#v", events)
	}
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/runs/unknown/events", nil, ops.Actor{}); w.Code != http.StatusNotFound {
		t.Fatalf("unknown run events status = %d", w.Code)
	}
}

func TestOpsAPIErrorsActorAndGuard(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/playbooks", nil, ops.Actor{}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing ops service status = %d", w.Code)
	}

	fake := newFakeOps()
	s = opsTestServer(fake)
	// Cross-origin write is rejected before decoding.
	raw := []byte(`{"project":"p","env":"dev"}`)
	req := httptest.NewRequest(http.MethodPut, "/api/ops/profiles/dev", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://evil.example")
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d body=%s", w.Code, w.Body.String())
	}
	// Malformed actor header is rejected.
	req = httptest.NewRequest(http.MethodPut, "/api/ops/profiles/dev", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(opsActorHeader, "{bad")
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad actor status = %d body=%s", w.Code, w.Body.String())
	}
	// Unknown fields are rejected for strict request bodies.
	req = httptest.NewRequest(http.MethodPost, "/api/ops/runs", bytes.NewReader([]byte(`{"playbook":"p","profile":"d","shell":"rm -rf"}`)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("strict run body status = %d body=%s", w.Code, w.Body.String())
	}
	// Missing run / gate errors map to 404 and validation to 400.
	if w := opsTestRequest(t, s, http.MethodGet, "/api/ops/runs/missing", nil, ops.Actor{}); w.Code != http.StatusNotFound {
		t.Fatalf("missing run status = %d", w.Code)
	}
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/gates/missing/decide", map[string]any{"decision": "approve"}, ops.Actor{}); w.Code != http.StatusNotFound {
		t.Fatalf("missing gate status = %d", w.Code)
	}
	fake.decideErr = fmt.Errorf("%w: bad", ops.ErrValidation)
	if w := opsTestRequest(t, s, http.MethodPost, "/api/ops/gates/g1/decide", map[string]any{"decision": "approve"}, ops.Actor{}); w.Code != http.StatusBadRequest {
		t.Fatalf("validation status = %d", w.Code)
	}
}
