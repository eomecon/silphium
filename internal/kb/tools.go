package kb

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

// Call dispatches one tool invocation. Tool names may be given with or without
// the kb_ prefix. memory_search is an alias of kb_search for MCP hosts that
// look up their memory tool by a memory-style name.
func (s *Service) Call(ctx context.Context, tool string, actor driver.Actor, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	name := strings.ToLower(strings.TrimSpace(tool))
	if name == "memory_search" {
		name = "kb_search"
	}
	name = strings.TrimPrefix(name, "kb_")
	switch name {
	case "search":
		return s.search(ctx, actor, args)
	case "get":
		return s.get(ctx, actor, args)
	case "list":
		return s.list(ctx, actor, args)
	case "propose":
		return s.propose(ctx, actor, args)
	case "adopt":
		return s.adopt(ctx, actor, args)
	case "drop":
		return s.drop(ctx, actor, args)
	case "edit":
		return s.edit(ctx, actor, args)
	case "merge":
		return s.merge(ctx, actor, args)
	case "pin":
		return s.pin(ctx, actor, args)
	case "unpin":
		return s.unpin(ctx, actor, args)
	case "forget":
		return s.forget(ctx, actor, args)
	case "restore":
		return s.restore(ctx, actor, args)
	case "tidy":
		return s.tidy(ctx, actor, args)
	case "record":
		return s.record(ctx, actor, args)
	case "stale":
		return s.stale(ctx, actor, args)
	case "doc_save":
		return s.docSave(ctx, actor, args)
	case "doc_search":
		return s.docSearch(ctx, actor, args)
	case "doc_get":
		return s.docGet(ctx, actor, args)
	case "doc_list":
		return s.docList(ctx, actor, args)
	case "doc_forget":
		return s.docForget(ctx, actor, args)
	case "doc_restore":
		return s.docRestore(ctx, actor, args)
	case "attach_import":
		return s.attachImport(ctx, actor, args)
	case "attach_get":
		return s.attachGet(ctx, actor, args)
	case "attach_list":
		return s.attachList(ctx, actor, args)
	case "project_save":
		return s.projectSave(ctx, actor, args)
	case "project_get":
		return s.projectGet(ctx, actor, args)
	case "project_list":
		return s.projectList(ctx, actor, args)
	case "conflicts":
		return s.conflicts(ctx, actor, args)
	case "stats":
		return s.stats(ctx, actor, args)
	case "events":
		return s.events(ctx, actor, args)
	default:
		return nil, fmt.Errorf("未知知识库工具：%s", tool)
	}
}

// ---- list ---------------------------------------------------------------

func (s *Service) list(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	status := strArg(args, "status")
	switch status {
	case "", "candidate", "adopted", "stale", "deleted":
	default:
		return nil, fmt.Errorf("未知 status：%s", status)
	}
	scope := strArg(args, "scope")
	if scope != "" && !validScope(scope) {
		return nil, fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
	}
	typ := strArg(args, "type")
	limit := intArg(args, "limit")
	if limit <= 0 {
		limit = 50
	}
	if limit > maxListLimit {
		limit = maxListLimit
	}
	offset := intArg(args, "offset")
	items, err := s.mem.ListItems(ctx, memory.ListFilter{
		Status: status, Scope: scope, Type: typ, Limit: limit, Offset: offset,
	})
	ev := s.baseEvent(actor, "list")
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	hits := make([]string, 0, len(items))
	for _, it := range items {
		hits = append(hits, it.ID)
	}
	ev.HitIDs = hits
	ev.Payload = map[string]any{"status": status, "scope": scope, "type": typ, "limit": limit, "offset": offset}
	s.logRead(ctx, ev, start)
	return map[string]any{"count": len(items), "items": itemViews(items)}, nil
}

// ---- propose ------------------------------------------------------------

func (s *Service) propose(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	content := strArg(args, "content")
	if content == "" {
		return nil, errors.New("缺少 content")
	}
	if utf8.RuneCountInString(content) > maxContentRunes {
		return nil, fmt.Errorf("候选正文超过 %d 字符上限", maxContentRunes)
	}
	scope := strArg(args, "scope")
	if scope == "" {
		scope = "person"
	}
	if !validScope(scope) {
		return nil, fmt.Errorf("未知 scope：%s（支持 person / project）", scope)
	}
	typ := strArg(args, "type")
	if typ == "" {
		typ = "fact"
	}
	if utf8.RuneCountInString(typ) > 32 {
		return nil, errors.New("type 过长")
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	if err := ScanContent(content); err != nil {
		return nil, err
	}

	ev := s.baseEvent(actor, "propose")
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	ev.TargetIDs = []string{}
	ev.Payload = mutationPayload(args, reason, nil)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}

	cand := core.Candidate{Scope: scope, Type: typ, Content: content, Origin: "agent"}
	if src := strArg(args, "origin"); src == "agent" || src == "extractor" || src == "human" {
		cand.Origin = src
	}
	if actor.SessionID != "" && actor.TurnID != "" {
		turnRef := actor.TurnID
		if !strings.Contains(turnRef, ":") {
			turnRef = "turn:" + turnRef
		}
		cand.SourceTurn = turnRef
		cand.CreatedByTurn = turnRef
	}
	id, err := s.mem.Propose(ctx, cand)
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	return s.itemMap(ctx, id), nil
}

// ---- single-row mutations ----------------------------------------------

// mutateOne runs the shared parse → rev-check → cap-check → gate → mutate
// sequence for tools that touch exactly one row.
func (s *Service) mutateOne(ctx context.Context, actor driver.Actor, kind string, args map[string]any, undo map[string]any, fn func(ctx context.Context, id string) error) (any, error) {
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, kind)
	ev.TargetIDs = []string{id}
	if err := s.checkRev(ctx, id, intArg(args, "rev")); err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	ev.Payload = mutationPayload(args, reason, undo)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	if err := fn(ctx, id); err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	return s.itemMap(ctx, id), nil
}

func (s *Service) adopt(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	return s.mutateOne(ctx, actor, "adopt", args, nil, func(ctx context.Context, id string) error {
		return s.mem.AdoptBy(ctx, id, actorLabel(actor))
	})
}

func (s *Service) drop(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	return s.mutateOne(ctx, actor, "drop", args, nil, func(ctx context.Context, id string) error {
		cur, err := s.mem.Get(ctx, id)
		if err != nil {
			return err
		}
		if cur.Status == "adopted" {
			return errors.New("已入册记忆不能 drop；请用 kb_forget 软删除，或用 kb_edit 改写")
		}
		return s.mem.Drop(ctx, id)
	})
}

func (s *Service) pin(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	undo := map[string]any{"tool": "kb_unpin", "args": map[string]any{"id": id}}
	return s.mutateOne(ctx, actor, "pin", args, undo, s.mem.Pin)
}

func (s *Service) unpin(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	undo := map[string]any{"tool": "kb_pin", "args": map[string]any{"id": id}}
	return s.mutateOne(ctx, actor, "unpin", args, undo, s.mem.Unpin)
}

func (s *Service) forget(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	undo := map[string]any{"tool": "kb_restore", "args": map[string]any{"id": id}}
	return s.mutateOne(ctx, actor, "forget", args, undo, s.mem.Forget)
}

func (s *Service) restore(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	undo := map[string]any{"tool": "kb_forget", "args": map[string]any{"id": id}}
	return s.mutateOne(ctx, actor, "restore", args, undo, s.mem.Restore)
}

// ---- edit / merge -------------------------------------------------------

func (s *Service) edit(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	content := strArg(args, "content")
	if content == "" {
		return nil, errors.New("缺少 content")
	}
	if utf8.RuneCountInString(content) > maxContentRunes {
		return nil, fmt.Errorf("新正文超过 %d 字符上限", maxContentRunes)
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	if err := ScanContent(content); err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "edit")
	ev.TargetIDs = []string{id}
	if err := s.checkRev(ctx, id, intArg(args, "rev")); err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	ev.Payload = mutationPayload(args, reason, nil)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	newID, err := s.mem.EditBy(ctx, id, content, actorLabel(actor))
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	out := s.itemMap(ctx, newID)
	out["previous_id"] = id
	return out, nil
}

func (s *Service) merge(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	ids := stringsArg(args, "ids")
	if len(ids) < 2 {
		return nil, errors.New("ids 至少需要两条记忆")
	}
	content := strArg(args, "content")
	if content == "" {
		return nil, errors.New("缺少 content")
	}
	if utf8.RuneCountInString(content) > maxContentRunes {
		return nil, fmt.Errorf("合并正文超过 %d 字符上限", maxContentRunes)
	}
	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	if err := ScanContent(content); err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "merge")
	ev.TargetIDs = ids
	revs := revsArg(args)
	for _, id := range ids {
		if err := s.checkRev(ctx, id, revs[id]); err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, err
		}
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	ev.Payload = mutationPayload(args, reason, nil)
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	newID, err := s.mem.MergeBy(ctx, ids, content, actorLabel(actor))
	if err != nil {
		s.logError(ctx, ev, args, reason, err)
		return nil, err
	}
	out := s.itemMap(ctx, newID)
	out["old_ids"] = ids
	return out, nil
}

// ---- tidy ---------------------------------------------------------------

type clusterView struct {
	Status string   `json:"status"`
	Scope  string   `json:"scope"`
	Type   string   `json:"type"`
	IDs    []string `json:"ids"`
	Runes  int      `json:"runes"`
}

func (s *Service) loadForTidy(ctx context.Context) ([]memory.Cluster, error) {
	cands, err := s.mem.ListItems(ctx, memory.ListFilter{Status: "candidate", Limit: maxListLimit})
	if err != nil {
		return nil, err
	}
	adopted, err := s.mem.ListItems(ctx, memory.ListFilter{Status: "adopted", Limit: maxListLimit})
	if err != nil {
		return nil, err
	}
	return memory.Clusters(append(cands, adopted...)), nil
}

func (s *Service) tidy(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	apply := boolArg(args, "apply")
	clusters, err := s.loadForTidy(ctx)
	ev := s.baseEvent(actor, "tidy")
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	views := make([]clusterView, 0, len(clusters))
	for _, c := range clusters {
		views = append(views, clusterView{Status: c.Status, Scope: c.Scope, Type: c.Type, IDs: c.Ids(), Runes: c.Runes()})
	}

	if !apply {
		payload := map[string]any{"apply": false, "cluster_count": len(views)}
		ev.Payload = payload
		s.logRead(ctx, ev, start)
		return map[string]any{"apply": false, "clusters": views}, nil
	}

	reason, err := requireReason(args)
	if err != nil {
		return nil, err
	}
	if err := s.checkMutationCap(ctx, actor); err != nil {
		return nil, err
	}
	allIDs := make([]string, 0)
	for _, c := range clusters {
		allIDs = append(allIDs, c.Ids()...)
	}
	ev.TargetIDs = allIDs
	ev.Payload = map[string]any{
		"apply":    true,
		"args":     auditArgs(args),
		"reason":   truncateRunes(reason, 500),
		"clusters": views,
	}
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}

	merged := make([]map[string]any, 0, len(clusters))
	for _, c := range clusters {
		parts := make([]string, 0, len(c.Items))
		for _, it := range c.Items {
			parts = append(parts, strings.TrimSpace(it.Content))
		}
		content := strings.Join(parts, "\n")
		newID, err := s.mem.Tidy(ctx, c.Ids(), c.Scope, c.Type, content)
		if err != nil {
			s.logError(ctx, ev, args, reason, err)
			return nil, fmt.Errorf("合并 %v 失败: %w", c.Ids(), err)
		}
		merged = append(merged, map[string]any{"id": newID, "old_ids": c.Ids(), "status": c.Status})
	}
	return map[string]any{"apply": true, "clusters": views, "merged": merged}, nil
}

// ---- record -------------------------------------------------------------

func (s *Service) record(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	id := strArg(args, "id")
	if id == "" {
		return nil, errors.New("缺少 id")
	}
	outcome := strArg(args, "outcome")
	if outcome != "ok" && outcome != "fail" {
		return nil, errors.New("outcome 只支持 ok 或 fail")
	}
	if _, err := s.mem.Get(ctx, id); err != nil {
		return nil, err
	}
	ev := s.baseEvent(actor, "record")
	ev.TargetIDs = []string{id}
	ev.Payload = map[string]any{
		"outcome": outcome,
		"note":    truncateRunes(strArg(args, "note"), auditStringMaxRunes),
	}
	if source := strArg(args, "source"); source != "" {
		ev.Payload["source"] = truncateRunes(source, 64)
	}
	if who := strArg(args, "who"); who != "" {
		ev.Payload["who"] = truncateRunes(who, 64)
	}
	if err := s.gate(ctx, ev); err != nil {
		return nil, err
	}
	if err := s.mem.RecordOutcome(ctx, id, outcome == "ok"); err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	return s.itemMap(ctx, id), nil
}

// ---- stale / conflicts --------------------------------------------------

func (s *Service) stale(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	ageDays := intArg(args, "age_days")
	if ageDays <= 0 {
		ageDays = defaultStaleAgeDays
	}
	if ageDays > 365 {
		ageDays = 365
	}
	items, err := s.mem.StaleSuggest(ctx, time.Duration(ageDays)*24*time.Hour)
	ev := s.baseEvent(actor, "stale")
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	hits := make([]string, 0, len(items))
	for _, it := range items {
		hits = append(hits, it.ID)
	}
	ev.HitIDs = hits
	ev.Payload = map[string]any{"age_days": ageDays}
	s.logRead(ctx, ev, start)
	return map[string]any{"age_days": ageDays, "count": len(items), "items": itemViews(items)}, nil
}

type conflictView struct {
	Kind    string `json:"kind"`
	AID     string `json:"a_id"`
	BID     string `json:"b_id"`
	AStatus string `json:"a_status"`
	BStatus string `json:"b_status"`
	Scope   string `json:"scope"`
	Type    string `json:"type"`
	Match   string `json:"match"`
}

func docComparable(d store.KBDoc) string {
	return truncateRunes(strings.TrimSpace(d.Title+"\n"+d.Body), 1500)
}

func conflictMatch(a, b string) string {
	if memory.Restated(a, b) {
		return "restated"
	}
	if memory.Similar(a, b) {
		return "similar"
	}
	return ""
}

func (s *Service) conflicts(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	cands, err := s.mem.ListItems(ctx, memory.ListFilter{Status: "candidate", Limit: 200})
	if err != nil {
		return nil, err
	}
	adopted, err := s.mem.ListItems(ctx, memory.ListFilter{Status: "adopted", Limit: 200})
	if err != nil {
		return nil, err
	}
	out := make([]conflictView, 0)
	for _, cand := range cands {
		for _, ad := range adopted {
			if cand.Scope != ad.Scope || cand.Type != ad.Type {
				continue
			}
			if m := conflictMatch(cand.Content, ad.Content); m != "" {
				out = append(out, conflictView{
					Kind: "memory", AID: cand.ID, BID: ad.ID,
					AStatus: cand.Status, BStatus: ad.Status,
					Scope: cand.Scope, Type: cand.Type, Match: m,
				})
			}
		}
	}
	for i := 0; i < len(adopted); i++ {
		for j := i + 1; j < len(adopted); j++ {
			a, b := adopted[i], adopted[j]
			if a.Scope != b.Scope || a.Type != b.Type {
				continue
			}
			if m := conflictMatch(a.Content, b.Content); m != "" {
				out = append(out, conflictView{
					Kind: "memory", AID: a.ID, BID: b.ID,
					AStatus: a.Status, BStatus: b.Status,
					Scope: a.Scope, Type: a.Type, Match: m,
				})
			}
		}
	}
	docs, err := s.store.ListKBDocs(ctx, store.KBDocFilter{Status: "adopted", Limit: 200})
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(docs); i++ {
		for j := i + 1; j < len(docs); j++ {
			a, b := docs[i], docs[j]
			if a.Scope != b.Scope {
				continue
			}
			if a.ProjectID != "" && b.ProjectID != "" && a.ProjectID != b.ProjectID {
				continue
			}
			if m := conflictMatch(docComparable(a), docComparable(b)); m != "" {
				out = append(out, conflictView{
					Kind: "doc", AID: a.ID, BID: b.ID,
					AStatus: a.Status, BStatus: b.Status,
					Scope: a.Scope, Type: "doc", Match: m,
				})
			}
		}
	}
	byKind := map[string]int{}
	for _, c := range out {
		byKind[c.Kind]++
	}
	ev := s.baseEvent(actor, "conflicts")
	ev.Payload = map[string]any{"count": len(out), "by_kind": byKind}
	s.logRead(ctx, ev, start)
	return map[string]any{"count": len(out), "by_kind": byKind, "conflicts": out}, nil
}

// ---- stats / events -----------------------------------------------------

type idCount struct {
	ID    string `json:"id"`
	Count int    `json:"count"`
}

type eventSummary struct {
	WindowDays int            `json:"window_days"`
	Total      int            `json:"total"`
	Truncated  bool           `json:"truncated"`
	ByKind     map[string]int `json:"by_kind"`
	ByTool     map[string]int `json:"by_tool"`
	ByOrigin   map[string]int `json:"by_origin"`
	ByOutcome  map[string]int `json:"by_outcome"`
	TopTargets []idCount      `json:"top_targets"`
	TopHits    []idCount      `json:"top_hits"`
}

func topCounts(counts map[string]int, limit int) []idCount {
	out := make([]idCount, 0, len(counts))
	for id, n := range counts {
		out = append(out, idCount{ID: id, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count == out[j].Count {
			return out[i].ID < out[j].ID
		}
		return out[i].Count > out[j].Count
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Service) stats(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	days := intArg(args, "days")
	if days <= 0 {
		days = defaultStatsDays
	}
	if days > maxStatsDays {
		days = maxStatsDays
	}
	memStats, err := s.mem.GovernanceStats(ctx)
	if err != nil {
		return nil, err
	}
	govStats, err := s.store.GovernanceStats(ctx)
	if err != nil {
		return nil, err
	}
	since := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	evs, err := s.store.ListKBEvents(ctx, store.KBEventFilter{Since: since, Limit: 5000})
	if err != nil {
		return nil, err
	}
	summary := eventSummary{
		WindowDays: days, Total: len(evs), Truncated: len(evs) >= 5000,
		ByKind: map[string]int{}, ByTool: map[string]int{},
		ByOrigin: map[string]int{}, ByOutcome: map[string]int{},
	}
	targets := map[string]int{}
	hits := map[string]int{}
	for _, ev := range evs {
		summary.ByKind[ev.Kind]++
		summary.ByTool[ev.Tool]++
		summary.ByOrigin[ev.Origin]++
		summary.ByOutcome[ev.Outcome]++
		for _, id := range ev.TargetIDs {
			targets[id]++
		}
		for _, id := range ev.HitIDs {
			hits[id]++
		}
	}
	summary.TopTargets = topCounts(targets, 10)
	summary.TopHits = topCounts(hits, 10)

	ev := s.baseEvent(actor, "stats")
	ev.Payload = map[string]any{"days": days}
	s.logRead(ctx, ev, start)
	return map[string]any{
		"memory": memStats, "docs": govStats.Docs,
		"attachments": govStats.Attachments, "projects": govStats.Projects,
		"events": summary,
	}, nil
}

func (s *Service) events(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	days := intArg(args, "since_days")
	if days <= 0 {
		days = defaultStatsDays
	}
	if days > maxStatsDays {
		days = maxStatsDays
	}
	limit := intArg(args, "limit")
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	filter := store.KBEventFilter{
		Kind:      strArg(args, "kind"),
		Tool:      strArg(args, "tool"),
		Origin:    strArg(args, "origin"),
		SessionID: strArg(args, "session_id"),
		TurnID:    strArg(args, "turn_id"),
		TargetID:  strArg(args, "target_id"),
		Since:     time.Now().Add(-time.Duration(days) * 24 * time.Hour),
		Limit:     limit,
	}
	evs, err := s.store.ListKBEvents(ctx, filter)
	ev := s.baseEvent(actor, "events")
	if err != nil {
		s.logError(ctx, ev, args, "", err)
		return nil, err
	}
	views := make([]EventView, 0, len(evs))
	for _, e := range evs {
		views = append(views, eventView(e))
	}
	ev.Payload = map[string]any{"since_days": days, "limit": limit, "count": len(views)}
	s.logRead(ctx, ev, start)
	return map[string]any{"count": len(views), "events": views}, nil
}
