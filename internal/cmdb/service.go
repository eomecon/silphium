package cmdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Options wires the cross-domain adapters and test seams into a Service.
type Options struct {
	Targets   TargetSource                     // may be nil; Seed / link check / context.targets need it
	Docs      DocLookup                        // may be nil; doc titles in Context degrade to Missing
	SecretKey []byte                           // 32-byte access master key for cmdb_secret sealing; nil disables secrets
	Now       func() time.Time                 // defaults to time.Now().UTC
	Logf      func(format string, args ...any) // defaults to log.Printf
}

// Service implements the cmdb business rules: validation, CAS, events, the
// neighbourhood BFS, context assembly and seed backfill.
type Service struct {
	st   *Store
	opts Options
}

func NewService(st *Store, opts Options) *Service {
	return &Service{st: st, opts: opts}
}

func (s *Service) now() time.Time {
	if s.opts.Now != nil {
		return s.opts.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) logf(format string, args ...any) {
	if s.opts.Logf != nil {
		s.opts.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func actorOr(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return ActorUnattributed
	}
	return actor
}

// WarningSink collects non-fatal warnings (currently only
// "event_write_failed") raised during one request. The gateway installs one
// per request through WithWarningSink and copies Any() into the response.
type WarningSink struct {
	mu    sync.Mutex
	kinds []string
}

func (w *WarningSink) Add(kind string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, k := range w.kinds {
		if k == kind {
			return
		}
	}
	w.kinds = append(w.kinds, kind)
}

// Any returns the first warning kind, or "".
func (w *WarningSink) Any() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.kinds) == 0 {
		return ""
	}
	return w.kinds[0]
}

type warningSinkKey struct{}

// WithWarningSink returns a context carrying a fresh WarningSink.
func WithWarningSink(ctx context.Context) (context.Context, *WarningSink) {
	sink := &WarningSink{}
	return context.WithValue(ctx, warningSinkKey{}, sink), sink
}

// appendEvent writes one audit row synchronously. A failed write never fails
// the main operation (retrying would only duplicate it); instead it is logged
// and surfaced as the "event_write_failed" warning.
func (s *Service) appendEvent(ctx context.Context, ev Event) {
	if ev.Actor == "" {
		ev.Actor = ActorUnattributed
	}
	if ev.At.IsZero() {
		ev.At = s.now()
	}
	if err := s.st.AppendEvent(ctx, ev); err != nil {
		s.logf("cmdb: event write failed (%s %s): %v", ev.Kind, ev.CIKey, err)
		if sink, ok := ctx.Value(warningSinkKey{}).(*WarningSink); ok {
			sink.Add("event_write_failed")
		}
	}
}

// CreateCI validates and inserts a new CI. Rev / Status / Source are forced
// to 1 / active / manual.
func (s *Service) CreateCI(ctx context.Context, actor string, ci CI) (CI, error) {
	if err := validateCI(&ci); err != nil {
		return CI{}, err
	}
	now := s.now()
	actor = actorOr(actor)
	ci.CreatedAt, ci.UpdatedAt = now, now
	ci.CreatedBy, ci.UpdatedBy = actor, actor
	out, err := s.st.CreateCI(ctx, ci)
	if err != nil {
		return CI{}, err
	}
	s.appendEvent(ctx, Event{
		CIKey: out.Key, Kind: EventCICreated, Actor: actor,
		Detail: map[string]any{"type": out.Type, "source": out.Source, "rev": 1}, At: now,
	})
	return out, nil
}

// UpdateCI applies a partial update under optimistic locking. When the patch
// changes nothing it returns the current CI without bumping rev or writing an
// event.
func (s *Service) UpdateCI(ctx context.Context, actor, key string, rev int, patch CIPatch) (CI, error) {
	p, err := validatePatch(key, patch, rev)
	if err != nil {
		return CI{}, err
	}
	cur, err := s.st.GetCI(ctx, key)
	if err != nil {
		return CI{}, err
	}
	next := cur
	changed := make([]string, 0, 6)
	if p.Name != nil && *p.Name != cur.Name {
		next.Name = *p.Name
		changed = append(changed, "name")
	}
	if p.Project != nil && *p.Project != cur.Project {
		next.Project = *p.Project
		changed = append(changed, "project")
	}
	if p.Env != nil && *p.Env != cur.Env {
		next.Env = *p.Env
		changed = append(changed, "env")
	}
	if p.Owner != nil && *p.Owner != cur.Owner {
		next.Owner = *p.Owner
		changed = append(changed, "owner")
	}
	if p.Labels != nil && !jsonEqual(cur.Labels, *p.Labels) {
		next.Labels = *p.Labels
		changed = append(changed, "labels")
	}
	if p.Attrs != nil && !jsonEqual(cur.Attrs, *p.Attrs) {
		next.Attrs = *p.Attrs
		changed = append(changed, "attrs")
	}
	if len(changed) == 0 {
		return cur, nil
	}
	now := s.now()
	actor = actorOr(actor)
	updated, err := s.st.UpdateCI(ctx, key, rev, next, actor, now)
	if err != nil {
		if errors.Is(err, ErrRevConflict) {
			return CI{}, s.resolveRevConflict(ctx, key)
		}
		return CI{}, err
	}
	s.appendEvent(ctx, Event{
		CIKey: updated.Key, Kind: EventCIUpdated, Actor: actor,
		Detail: map[string]any{"fields": changed, "rev": updated.Rev}, At: now,
	})
	return updated, nil
}

// SetStatus flips a CI between active and retired under optimistic locking.
// Setting the status it already has is a no-op.
func (s *Service) SetStatus(ctx context.Context, actor, key string, rev int, status string) (CI, error) {
	if err := validateStatus(status); err != nil {
		return CI{}, err
	}
	if rev < 1 {
		return CI{}, fmt.Errorf("%w: rev 必须 ≥ 1", ErrValidation)
	}
	cur, err := s.st.GetCI(ctx, key)
	if err != nil {
		return CI{}, err
	}
	if cur.Status == status {
		return cur, nil
	}
	now := s.now()
	actor = actorOr(actor)
	updated, err := s.st.SetCIStatus(ctx, key, rev, status, actor, now)
	if err != nil {
		if errors.Is(err, ErrRevConflict) {
			return CI{}, s.resolveRevConflict(ctx, key)
		}
		return CI{}, err
	}
	kind := EventCIRetired
	if status == StatusActive {
		kind = EventCIRestored
	}
	s.appendEvent(ctx, Event{
		CIKey: updated.Key, Kind: kind, Actor: actor,
		Detail: map[string]any{"rev": updated.Rev}, At: now,
	})
	return updated, nil
}

// resolveRevConflict reads the stored rev so the error can carry it.
func (s *Service) resolveRevConflict(ctx context.Context, key string) error {
	latest, err := s.st.GetCI(ctx, key)
	if err != nil {
		return err
	}
	return &revConflictError{Key: key, Current: latest.Rev}
}

// GetCI returns one CI by key.
func (s *Service) GetCI(ctx context.Context, key string) (CI, error) {
	return s.st.GetCI(ctx, key)
}

// Search runs the CI search. limit defaults to 20 and is clamped to 100; the
// bool reports whether more rows were dropped.
func (s *Service) Search(ctx context.Context, f Filter) ([]CISummary, bool, error) {
	f.Type = strings.TrimSpace(f.Type)
	if f.Type != "" {
		if err := validateCIType(f.Type); err != nil {
			return nil, false, err
		}
	}
	switch f.Status {
	case "", StatusActive:
		f.Status = StatusActive
	case StatusRetired, "all":
	default:
		return nil, false, fmt.Errorf("%w: status %q 只能是 active / retired / all", ErrValidation, f.Status)
	}
	f.Q = strings.ToLower(strings.TrimSpace(f.Q))
	if f.LabelKey != "" || f.LabelValue != "" {
		if f.LabelKey == "" || f.LabelValue == "" {
			return nil, false, fmt.Errorf("%w: label 过滤需要 k:v 形式", ErrValidation)
		}
		if !labelKeyRe.MatchString(f.LabelKey) {
			return nil, false, fmt.Errorf("%w: label 键 %q 无效", ErrValidation, f.LabelKey)
		}
		if len(f.LabelValue) > 64 {
			return nil, false, fmt.Errorf("%w: label 值超过 64 字符", ErrValidation)
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > MaxSearchLimit {
		limit = MaxSearchLimit
	}
	f.Limit = limit + 1
	rows, err := s.st.SearchCIs(ctx, f)
	if err != nil {
		return nil, false, err
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	if rows == nil {
		rows = []CISummary{}
	}
	return rows, truncated, nil
}

// AddRel creates a typed edge between two active CIs and records rel_added on
// both endpoints.
func (s *Service) AddRel(ctx context.Context, actor string, in RelInput) (Rel, error) {
	if err := validateRel(in.From, in.Rel, in.To); err != nil {
		return Rel{}, err
	}
	conf := 1.0
	if in.Confidence != nil {
		conf = *in.Confidence
	}
	if err := validateConfidence(conf); err != nil {
		return Rel{}, err
	}
	attrs, err := validateAttrs(in.Attrs)
	if err != nil {
		return Rel{}, err
	}
	for _, k := range []string{in.From, in.To} {
		ci, err := s.st.GetCI(ctx, k)
		if err != nil {
			return Rel{}, err
		}
		if ci.Status == StatusRetired {
			return Rel{}, fmt.Errorf("%w: %s 已下线，不能新增关系", ErrRetired, k)
		}
	}
	now := s.now()
	actor = actorOr(actor)
	rel, err := s.st.CreateRel(ctx, Rel{
		FromKey: in.From, Rel: in.Rel, ToKey: in.To, Confidence: conf, Source: SourceManual,
		Attrs: attrs, CreatedAt: now, CreatedBy: actor, UpdatedAt: now, UpdatedBy: actor,
	})
	if err != nil {
		return Rel{}, err
	}
	s.appendEvent(ctx, Event{
		CIKey: in.From, Kind: EventRelAdded, Actor: actor,
		Detail: map[string]any{"rel": in.Rel, "from": in.From, "to": in.To, "other": in.To, "confidence": conf}, At: now,
	})
	s.appendEvent(ctx, Event{
		CIKey: in.To, Kind: EventRelAdded, Actor: actor,
		Detail: map[string]any{"rel": in.Rel, "from": in.From, "to": in.To, "other": in.From, "confidence": conf}, At: now,
	})
	return rel, nil
}

// RemoveRel deletes an edge (retired endpoints are allowed) and records
// rel_removed on both endpoints.
func (s *Service) RemoveRel(ctx context.Context, actor, from, rel, to string) error {
	if err := validateRel(from, rel, to); err != nil {
		return err
	}
	deleted, err := s.st.DeleteRel(ctx, from, rel, to)
	if err != nil {
		return err
	}
	now := s.now()
	actor = actorOr(actor)
	s.appendEvent(ctx, Event{
		CIKey: from, Kind: EventRelRemoved, Actor: actor,
		Detail: map[string]any{"rel": rel, "from": from, "to": to, "other": to, "confidence": deleted.Confidence}, At: now,
	})
	s.appendEvent(ctx, Event{
		CIKey: to, Kind: EventRelRemoved, Actor: actor,
		Detail: map[string]any{"rel": rel, "from": from, "to": to, "other": from, "confidence": deleted.Confidence}, At: now,
	})
	return nil
}

// ListRels lists edges touching ci (or all edges when ci is empty).
func (s *Service) ListRels(ctx context.Context, ci, rel string, limit int) ([]Rel, error) {
	if ci != "" {
		if err := validateKey(ci); err != nil {
			return nil, err
		}
	}
	if rel != "" {
		if err := validateRelName(rel); err != nil {
			return nil, err
		}
	}
	if limit <= 0 {
		limit = DefaultRelLimit
	}
	if limit > MaxRelLimit {
		limit = MaxRelLimit
	}
	var keys []string
	if ci != "" {
		keys = []string{ci}
	}
	rows, err := s.st.ListRels(ctx, keys, rel, limit)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []Rel{}
	}
	return rows, nil
}

// AddLink binds an active CI to an access target or a kb document.
func (s *Service) AddLink(ctx context.Context, actor string, in LinkInput) (Link, error) {
	ciKey, refKind, refKey, role, err := validateLink(in.CIKey, in.RefKind, in.RefKey, in.Role)
	if err != nil {
		return Link{}, err
	}
	ci, err := s.st.GetCI(ctx, ciKey)
	if err != nil {
		return Link{}, err
	}
	if ci.Status == StatusRetired {
		return Link{}, fmt.Errorf("%w: %s 已下线，不能新增绑定", ErrRetired, ciKey)
	}
	if refKind == RefAccessTarget && s.opts.Targets != nil {
		targets, err := s.opts.Targets.ListTargets(ctx)
		if err != nil {
			return Link{}, err
		}
		found := false
		for _, t := range targets {
			if t.Key == refKey {
				found = true
				break
			}
		}
		if !found {
			return Link{}, fmt.Errorf("%w: access target %s", ErrNotFound, refKey)
		}
	}
	now := s.now()
	actor = actorOr(actor)
	link, err := s.st.CreateLink(ctx, Link{
		CIKey: ciKey, RefKind: refKind, RefKey: refKey, Role: role, Source: SourceManual,
		CreatedAt: now, CreatedBy: actor,
	})
	if err != nil {
		return Link{}, err
	}
	s.appendEvent(ctx, Event{
		CIKey: ciKey, Kind: EventLinkAdded, Actor: actor,
		Detail: map[string]any{"ref_kind": refKind, "ref_key": refKey, "role": role}, At: now,
	})
	return link, nil
}

// RemoveLink deletes one link and records link_removed.
func (s *Service) RemoveLink(ctx context.Context, actor, ciKey, refKind, refKey string) error {
	ciKey, refKind, refKey, _, err := validateLink(ciKey, refKind, refKey, "")
	if err != nil {
		return err
	}
	deleted, err := s.st.DeleteLink(ctx, ciKey, refKind, refKey)
	if err != nil {
		return err
	}
	now := s.now()
	s.appendEvent(ctx, Event{
		CIKey: ciKey, Kind: EventLinkRemoved, Actor: actorOr(actor),
		Detail: map[string]any{"ref_kind": refKind, "ref_key": refKey, "role": deleted.Role}, At: now,
	})
	return nil
}

// ListLinks lists links filtered by any combination of ci / ref_kind / ref_key.
func (s *Service) ListLinks(ctx context.Context, ci, refKind, refKey string) ([]Link, error) {
	if ci != "" {
		if err := validateKey(ci); err != nil {
			return nil, err
		}
	}
	if refKind != "" && refKind != RefAccessTarget && refKind != RefDoc && refKind != RefOpsProfile && refKind != RefOpsPlaybook {
		return nil, fmt.Errorf("%w: ref_kind %q 无效", ErrValidation, refKind)
	}
	rows, err := s.st.ListLinks(ctx, ci, refKind, refKey, MaxListLinks)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		rows = []Link{}
	}
	return rows, nil
}

// LinkedTargetKeys returns the access_target keys bound to one CI; the
// gateway uses it to filter /api/access/targets?ci=.
func (s *Service) LinkedTargetKeys(ctx context.Context, ciKey string) ([]string, error) {
	if err := validateKey(ciKey); err != nil {
		return nil, err
	}
	return s.st.LinkedTargetKeys(ctx, ciKey)
}

// relLister is the single store call the BFS needs; tests substitute a fake.
type relLister func(ctx context.Context, keys []string, rel string, limit int) ([]Rel, error)

// walkNeighbors is the pure BFS over edges: directed edges count in both
// directions, edges are de-duplicated by ID, and the node / edge ceilings set
// truncated. It returns the visited set and edges in discovery order.
func walkNeighbors(ctx context.Context, root string, depth int, rel string, maxNodes, maxEdges int, list relLister) (map[string]bool, []Rel, bool, error) {
	visited := map[string]bool{root: true}
	frontier := []string{root}
	edges := make([]Rel, 0)
	seen := make(map[string]bool)
	truncated := false
	for d := 0; d < depth; d++ {
		if len(frontier) == 0 {
			break
		}
		rows, err := list(ctx, frontier, rel, maxEdges+1)
		if err != nil {
			return nil, nil, false, err
		}
		next := make([]string, 0)
		stop := false
		for _, e := range rows {
			id := e.ID
			if id == "" {
				id = e.FromKey + "\x00" + e.Rel + "\x00" + e.ToKey
			}
			if seen[id] {
				continue
			}
			if len(edges) == maxEdges {
				truncated = true
				stop = true
				break
			}
			// Check node capacity before accepting the edge so a truncated
			// graph never contains an edge to a node outside the node set.
			add := make([]string, 0, 2)
			for _, k := range []string{e.FromKey, e.ToKey} {
				if visited[k] || slices.Contains(add, k) {
					continue
				}
				add = append(add, k)
			}
			if len(visited)+len(add) > maxNodes {
				truncated = true
				stop = true
				break
			}
			seen[id] = true
			edges = append(edges, e)
			for _, k := range add {
				visited[k] = true
				next = append(next, k)
			}
		}
		if stop {
			break
		}
		frontier = next
	}
	return visited, edges, truncated, nil
}

// Neighbors returns the neighbourhood of key up to depth 1 or 2 hops.
func (s *Service) Neighbors(ctx context.Context, key string, opts NeighborOpts) (Graph, error) {
	if err := validateKey(key); err != nil {
		return Graph{}, err
	}
	depth := opts.Depth
	if depth < 1 {
		depth = 1
	}
	if depth > MaxNeighborDepth {
		depth = MaxNeighborDepth
	}
	if opts.Rel != "" {
		if err := validateRelName(opts.Rel); err != nil {
			return Graph{}, err
		}
	}
	maxNodes := opts.MaxNodes
	if maxNodes <= 0 || maxNodes > DefaultMaxNodes {
		maxNodes = DefaultMaxNodes
	}
	maxEdges := opts.MaxEdges
	if maxEdges <= 0 || maxEdges > DefaultMaxEdges {
		maxEdges = DefaultMaxEdges
	}
	if _, err := s.st.GetCI(ctx, key); err != nil {
		return Graph{}, err
	}
	visited, edges, truncated, err := walkNeighbors(ctx, key, depth, opts.Rel, maxNodes, maxEdges, s.st.ListRels)
	if err != nil {
		return Graph{}, err
	}
	keys := make([]string, 0, len(visited))
	for k := range visited {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	summaries, err := s.st.CISummariesByKeys(ctx, keys)
	if err != nil {
		return Graph{}, err
	}
	have := make(map[string]bool, len(summaries))
	nodes := make([]CISummary, 0, len(keys))
	for _, c := range summaries {
		have[c.Key] = true
		nodes = append(nodes, c)
	}
	for _, k := range keys {
		if !have[k] {
			// R6: CIs are never physically deleted; if a row is missing anyway
			// (manual DB edit), keep a placeholder node instead of failing.
			nodes = append(nodes, CISummary{Key: k, Status: "missing"})
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Key < nodes[j].Key })
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].FromKey != edges[j].FromKey {
			return edges[i].FromKey < edges[j].FromKey
		}
		if edges[i].Rel != edges[j].Rel {
			return edges[i].Rel < edges[j].Rel
		}
		return edges[i].ToKey < edges[j].ToKey
	})
	return Graph{Root: key, Nodes: nodes, Edges: edges, Truncated: truncated}, nil
}

// Context assembles the one-call context pack for an AI session: CI, 1-hop
// neighbours, bound targets (credential-free projection), bound documents and
// the most recent events. Retired CIs are allowed.
func (s *Service) Context(ctx context.Context, key string) (ContextPack, error) {
	ci, err := s.st.GetCI(ctx, key)
	if err != nil {
		return ContextPack{}, err
	}
	neighbors, err := s.Neighbors(ctx, key, NeighborOpts{Depth: 1})
	if err != nil {
		return ContextPack{}, err
	}
	links, err := s.st.LinksByCI(ctx, key)
	if err != nil {
		return ContextPack{}, err
	}
	var targetLinks, docLinks []Link
	for _, l := range links {
		switch l.RefKind {
		case RefAccessTarget:
			targetLinks = append(targetLinks, l)
		case RefDoc:
			docLinks = append(docLinks, l)
		}
	}
	targets := make([]TargetRef, 0, len(targetLinks))
	if len(targetLinks) > 0 {
		byKey := map[string]TargetInfo{}
		if s.opts.Targets != nil {
			list, lerr := s.opts.Targets.ListTargets(ctx)
			if lerr != nil {
				s.logf("cmdb: context %s: list targets: %v", key, lerr)
			} else {
				for _, t := range list {
					byKey[t.Key] = t
				}
			}
		}
		for _, l := range targetLinks {
			ref := TargetRef{Key: l.RefKey}
			if info, ok := byKey[l.RefKey]; ok {
				ref.Kind, ref.Address, ref.Port = info.Kind, info.Address, info.Port
				ref.Engine, ref.Database, ref.Enabled = info.Engine, info.Database, info.Enabled
			} else {
				ref.Missing = true
			}
			targets = append(targets, ref)
		}
	}
	docs := make([]DocRef, 0, len(docLinks))
	ids := make([]string, 0, len(docLinks))
	for _, l := range docLinks {
		docs = append(docs, DocRef{DocID: l.RefKey, Role: l.Role})
		ids = append(ids, l.RefKey)
	}
	if len(docs) > 0 {
		var infos map[string]DocInfo
		if s.opts.Docs != nil {
			var derr error
			infos, derr = s.opts.Docs.DocTitles(ctx, ids)
			if derr != nil {
				s.logf("cmdb: context %s: doc titles: %v", key, derr)
				infos = nil
			}
		}
		for i := range docs {
			if info, ok := infos[docs[i].DocID]; ok {
				docs[i].Title, docs[i].Scope = info.Title, info.Scope
			} else {
				docs[i].Missing = true
			}
		}
	}
	events, err := s.st.ListEvents(ctx, key, ContextEventLimit)
	if err != nil {
		return ContextPack{}, err
	}
	if events == nil {
		events = []Event{}
	}
	return ContextPack{CI: ci, Neighbors: neighbors, Targets: targets, Docs: docs, RecentEvents: events}, nil
}

// Events returns the newest events of one CI.
func (s *Service) Events(ctx context.Context, key string, limit int) ([]Event, error) {
	if _, err := s.st.GetCI(ctx, key); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultEventLimit
	}
	if limit > MaxEventLimit {
		limit = MaxEventLimit
	}
	events, err := s.st.ListEvents(ctx, key, limit)
	if err != nil {
		return nil, err
	}
	if events == nil {
		events = []Event{}
	}
	return events, nil
}

// Export dumps every CI (retired included), rel and link (F13). Read-only and
// independent of TargetSource / DocLookup.
func (s *Service) Export(ctx context.Context) (Export, error) {
	return s.st.ExportAll(ctx)
}

// jsonEqual compares two values by their canonical JSON encoding; it is used
// for the no-op detection of labels / attrs patches so int 1 and float64 1
// compare equal the way JSON does.
func jsonEqual(a, b any) bool {
	ba, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(ba, bb)
}
