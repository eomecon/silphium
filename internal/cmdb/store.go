package cmdb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"

	"github.com/eomecon/silphium/internal/store"
)

// Store owns every SurrealQL statement of the cmdb ledger and the row
// decoding. It mirrors internal/access.Store: one *store.Store, QueryMany for
// single-statement reads and writes. All writes are single statements (CAS /
// UNIQUE indexes / INSERT IGNORE) so they never depend on an explicit
// transaction.
type Store struct {
	db *store.Store
}

func NewStore(db *store.Store) *Store {
	return &Store{db: db}
}

type ciRow struct {
	ID        *models.RecordID  `json:"id,omitempty"`
	Key       string            `json:"key"`
	Type      string            `json:"type"`
	Name      string            `json:"name"`
	Project   string            `json:"project"`
	Env       string            `json:"env"`
	Owner     string            `json:"owner"`
	Status    string            `json:"status"`
	Labels    map[string]string `json:"labels"`
	Attrs     map[string]any    `json:"attrs"`
	Source    string            `json:"source"`
	Rev       int               `json:"rev"`
	CreatedAt time.Time         `json:"created_at"`
	CreatedBy string            `json:"created_by"`
	UpdatedAt time.Time         `json:"updated_at"`
	UpdatedBy string            `json:"updated_by"`
}

func (r ciRow) ci() CI {
	labels := r.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	attrs := r.Attrs
	if attrs == nil {
		attrs = map[string]any{}
	}
	return CI{
		ID: recordID(r.ID), Key: r.Key, Type: r.Type, Name: r.Name,
		Project: r.Project, Env: r.Env, Owner: r.Owner, Status: r.Status,
		Labels: labels, Attrs: attrs, Source: r.Source, Rev: r.Rev,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

type relRow struct {
	ID         *models.RecordID `json:"id,omitempty"`
	FromKey    string           `json:"from_key"`
	Rel        string           `json:"rel"`
	ToKey      string           `json:"to_key"`
	Confidence float64          `json:"confidence"`
	Source     string           `json:"source"`
	Attrs      map[string]any   `json:"attrs"`
	CreatedAt  time.Time        `json:"created_at"`
	CreatedBy  string           `json:"created_by"`
	UpdatedAt  time.Time        `json:"updated_at"`
	UpdatedBy  string           `json:"updated_by"`
}

func (r relRow) rel() Rel {
	attrs := r.Attrs
	if attrs == nil {
		attrs = map[string]any{}
	}
	return Rel{
		ID: recordID(r.ID), FromKey: r.FromKey, Rel: r.Rel, ToKey: r.ToKey,
		Confidence: r.Confidence, Source: r.Source, Attrs: attrs,
		CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy, UpdatedAt: r.UpdatedAt, UpdatedBy: r.UpdatedBy,
	}
}

type linkRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	CIKey     string           `json:"ci_key"`
	RefKind   string           `json:"ref_kind"`
	RefKey    string           `json:"ref_key"`
	Role      string           `json:"role"`
	Source    string           `json:"source"`
	CreatedAt time.Time        `json:"created_at"`
	CreatedBy string           `json:"created_by"`
}

func (r linkRow) link() Link {
	return Link{
		ID: recordID(r.ID), CIKey: r.CIKey, RefKind: r.RefKind, RefKey: r.RefKey,
		Role: r.Role, Source: r.Source, CreatedAt: r.CreatedAt, CreatedBy: r.CreatedBy,
	}
}

type eventRow struct {
	ID     *models.RecordID `json:"id,omitempty"`
	CIKey  string           `json:"ci_key"`
	Kind   string           `json:"kind"`
	Actor  string           `json:"actor"`
	Detail map[string]any   `json:"detail"`
	At     time.Time        `json:"at"`
}

func (r eventRow) event() Event {
	detail := r.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	return Event{ID: recordID(r.ID), CIKey: r.CIKey, Kind: r.Kind, Actor: r.Actor, Detail: detail, At: r.At}
}

type ciSearchRow struct {
	CISummary
	Miss bool `json:"miss"`
}

func recordID(id *models.RecordID) string {
	if id == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

// isUniqueViolation reports whether err is a SurrealDB unique-index rejection.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already contains") || strings.Contains(msg, "already exists")
}

func nonNilLabels(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func nonNilAttrs(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func nonNilDetail(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// CreateCI inserts a new CI. A unique-index violation maps to ErrConflict.
func (s *Store) CreateCI(ctx context.Context, ci CI) (CI, error) {
	vars := map[string]any{
		"key": ci.Key, "type": ci.Type, "name": ci.Name, "project": ci.Project,
		"env": ci.Env, "owner": ci.Owner, "status": ci.Status,
		"labels": nonNilLabels(ci.Labels), "attrs": nonNilAttrs(ci.Attrs),
		"source": ci.Source, "rev": ci.Rev,
		"createdAt": ci.CreatedAt, "createdBy": ci.CreatedBy,
		"updatedAt": ci.UpdatedAt, "updatedBy": ci.UpdatedBy,
	}
	rows, err := store.QueryMany[ciRow](ctx, s.db,
		`CREATE cmdb_ci CONTENT { key: $key, type: $type, name: $name, project: $project,
			env: $env, owner: $owner, status: $status, labels: $labels, attrs: $attrs,
			source: $source, rev: $rev, created_at: $createdAt, created_by: $createdBy,
			updated_at: $updatedAt, updated_by: $updatedBy };`, vars)
	if err != nil {
		if isUniqueViolation(err) {
			return CI{}, fmt.Errorf("%w: ci %s 已存在: %v", ErrConflict, ci.Key, err)
		}
		return CI{}, err
	}
	if len(rows) == 0 {
		return CI{}, fmt.Errorf("创建 ci %s 后未返回行", ci.Key)
	}
	return rows[0].ci(), nil
}

// InsertImportedCI inserts a CI only if its key is free (seed backfill, R5).
// The second result reports whether a row was actually created.
func (s *Store) InsertImportedCI(ctx context.Context, ci CI) (CI, bool, error) {
	vars := map[string]any{
		"key": ci.Key, "type": ci.Type, "name": ci.Name, "project": ci.Project,
		"env": ci.Env, "owner": ci.Owner, "status": ci.Status,
		"labels": nonNilLabels(ci.Labels), "attrs": nonNilAttrs(ci.Attrs),
		"source": ci.Source, "rev": ci.Rev,
		"createdAt": ci.CreatedAt, "createdBy": ci.CreatedBy,
		"updatedAt": ci.UpdatedAt, "updatedBy": ci.UpdatedBy,
	}
	rows, err := store.QueryMany[ciRow](ctx, s.db,
		`INSERT IGNORE INTO cmdb_ci { key: $key, type: $type, name: $name, project: $project,
			env: $env, owner: $owner, status: $status, labels: $labels, attrs: $attrs,
			source: $source, rev: $rev, created_at: $createdAt, created_by: $createdBy,
			updated_at: $updatedAt, updated_by: $updatedBy };`, vars)
	if err != nil {
		if isUniqueViolation(err) {
			return CI{}, false, nil
		}
		return CI{}, false, err
	}
	if len(rows) == 0 {
		return CI{}, false, nil
	}
	return rows[0].ci(), true, nil
}

// GetCI loads one CI by key; missing → ErrNotFound.
func (s *Store) GetCI(ctx context.Context, key string) (CI, error) {
	rows, err := store.QueryMany[ciRow](ctx, s.db,
		`SELECT * FROM cmdb_ci WHERE key = $key LIMIT 1;`, map[string]any{"key": key})
	if err != nil {
		return CI{}, err
	}
	if len(rows) == 0 {
		return CI{}, fmt.Errorf("%w: ci %s", ErrNotFound, key)
	}
	return rows[0].ci(), nil
}

// CISummariesByKeys returns summaries for the given keys (missing keys are
// simply absent from the result). Order is unspecified; callers sort.
func (s *Store) CISummariesByKeys(ctx context.Context, keys []string) ([]CISummary, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := store.QueryMany[CISummary](ctx, s.db,
		`SELECT key, type, name, project, env, owner, status, labels, updated_at
		 FROM cmdb_ci WHERE key IN $keys;`, map[string]any{"keys": keys})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// UpdateCI is the single-statement CAS update. It writes every mutable field
// from set and bumps rev only when the stored rev equals expected. An empty
// result yields the bare ErrRevConflict sentinel; Service resolves the current
// rev.
func (s *Store) UpdateCI(ctx context.Context, key string, expectedRev int, set CI, actor string, now time.Time) (CI, error) {
	vars := map[string]any{
		"key": key, "rev": expectedRev,
		"name": set.Name, "project": set.Project, "env": set.Env, "owner": set.Owner,
		"labels": nonNilLabels(set.Labels), "attrs": nonNilAttrs(set.Attrs),
		"now": now, "actor": actor,
	}
	rows, err := store.QueryMany[ciRow](ctx, s.db,
		`UPDATE cmdb_ci SET name = $name, project = $project, env = $env, owner = $owner,
			labels = $labels, attrs = $attrs, rev = rev + 1, updated_at = $now, updated_by = $actor
		 WHERE key = $key AND rev = $rev RETURN AFTER;`, vars)
	if err != nil {
		return CI{}, err
	}
	if len(rows) == 0 {
		return CI{}, ErrRevConflict
	}
	return rows[0].ci(), nil
}

// SetCIStatus is the single-statement CAS status change (retire / restore).
func (s *Store) SetCIStatus(ctx context.Context, key string, expectedRev int, status, actor string, now time.Time) (CI, error) {
	vars := map[string]any{"key": key, "rev": expectedRev, "status": status, "now": now, "actor": actor}
	rows, err := store.QueryMany[ciRow](ctx, s.db,
		`UPDATE cmdb_ci SET status = $status, rev = rev + 1, updated_at = $now, updated_by = $actor
		 WHERE key = $key AND rev = $rev RETURN AFTER;`, vars)
	if err != nil {
		return CI{}, err
	}
	if len(rows) == 0 {
		return CI{}, ErrRevConflict
	}
	return rows[0].ci(), nil
}

// SearchCIs runs the verified CONTAINS search. f must be normalised; the
// caller may pass limit+1 to detect truncation. "all" status drops the status
// predicate entirely.
func (s *Store) SearchCIs(ctx context.Context, f Filter) ([]CISummary, error) {
	vars := map[string]any{
		"q": f.Q, "type": f.Type, "project": f.Project, "env": f.Env, "owner": f.Owner,
		"lk": f.LabelKey, "lv": f.LabelValue, "limit": f.Limit,
	}
	where := []string{
		"($type = '' OR type = $type)",
		"($project = '' OR project = $project)",
		"($env = '' OR env = $env)",
		"($owner = '' OR owner = $owner)",
		"($lk = '' OR labels[$lk] = $lv)",
		"($q = '' OR string::lowercase(key) CONTAINS $q" +
			" OR string::lowercase(name) CONTAINS $q" +
			" OR string::lowercase(owner) CONTAINS $q" +
			" OR string::lowercase(project) CONTAINS $q)",
	}
	if f.Status != "all" {
		vars["status"] = f.Status
		where = append([]string{"status = $status"}, where...)
	}
	query := `SELECT key, type, name, project, env, owner, status, labels, updated_at, key != $q AS miss
		FROM cmdb_ci
		WHERE ` + strings.Join(where, "\n  AND ") + `
		ORDER BY miss ASC, key ASC
		LIMIT $limit;`
	rows, err := store.QueryMany[ciSearchRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, err
	}
	out := make([]CISummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.CISummary)
	}
	return out, nil
}

// ListRels lists edges touching any of keys (both directions). With empty
// keys it lists all edges, optionally filtered by rel.
func (s *Store) ListRels(ctx context.Context, keys []string, rel string, limit int) ([]Rel, error) {
	if limit <= 0 {
		limit = DefaultRelLimit
	}
	vars := map[string]any{"rel": rel, "limit": limit}
	var query string
	if len(keys) == 0 {
		query = `SELECT * FROM cmdb_rel WHERE ($rel = '' OR rel = $rel)
			ORDER BY from_key ASC, rel ASC, to_key ASC LIMIT $limit;`
	} else {
		vars["keys"] = keys
		query = `SELECT * FROM cmdb_rel WHERE (from_key IN $keys OR to_key IN $keys) AND ($rel = '' OR rel = $rel)
			ORDER BY from_key ASC, rel ASC, to_key ASC LIMIT $limit;`
	}
	rows, err := store.QueryMany[relRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, err
	}
	out := make([]Rel, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.rel())
	}
	return out, nil
}

// CreateRel inserts an edge. Unique violation → ErrConflict.
func (s *Store) CreateRel(ctx context.Context, rel Rel) (Rel, error) {
	vars := map[string]any{
		"from": rel.FromKey, "rel": rel.Rel, "to": rel.ToKey,
		"confidence": rel.Confidence, "source": rel.Source, "attrs": nonNilAttrs(rel.Attrs),
		"createdAt": rel.CreatedAt, "createdBy": rel.CreatedBy,
		"updatedAt": rel.UpdatedAt, "updatedBy": rel.UpdatedBy,
	}
	rows, err := store.QueryMany[relRow](ctx, s.db,
		`CREATE cmdb_rel CONTENT { from_key: $from, rel: $rel, to_key: $to,
			confidence: $confidence, source: $source, attrs: $attrs,
			created_at: $createdAt, created_by: $createdBy,
			updated_at: $updatedAt, updated_by: $updatedBy };`, vars)
	if err != nil {
		if isUniqueViolation(err) {
			return Rel{}, fmt.Errorf("%w: 关系 %s -%s-> %s 已存在", ErrConflict, rel.FromKey, rel.Rel, rel.ToKey)
		}
		return Rel{}, err
	}
	if len(rows) == 0 {
		return Rel{}, fmt.Errorf("创建关系后未返回行")
	}
	return rows[0].rel(), nil
}

// DeleteRel removes one edge and returns the deleted row; missing → ErrNotFound.
func (s *Store) DeleteRel(ctx context.Context, from, rel, to string) (Rel, error) {
	vars := map[string]any{"from": from, "rel": rel, "to": to}
	rows, err := store.QueryMany[relRow](ctx, s.db,
		`DELETE cmdb_rel WHERE from_key = $from AND rel = $rel AND to_key = $to RETURN BEFORE;`, vars)
	if err != nil {
		return Rel{}, err
	}
	if len(rows) == 0 {
		return Rel{}, fmt.Errorf("%w: 关系 %s -%s-> %s", ErrNotFound, from, rel, to)
	}
	return rows[0].rel(), nil
}

// ListLinks lists links filtered by any combination of ci / ref_kind / ref_key.
func (s *Store) ListLinks(ctx context.Context, ci, refKind, refKey string, limit int) ([]Link, error) {
	if limit <= 0 || limit > MaxListLinks {
		limit = MaxListLinks
	}
	vars := map[string]any{"ci": ci, "kind": refKind, "ref": refKey, "limit": limit}
	rows, err := store.QueryMany[linkRow](ctx, s.db,
		`SELECT * FROM cmdb_link
		 WHERE ($ci = '' OR ci_key = $ci) AND ($kind = '' OR ref_kind = $kind) AND ($ref = '' OR ref_key = $ref)
		 ORDER BY ci_key ASC, ref_kind ASC, ref_key ASC LIMIT $limit;`, vars)
	if err != nil {
		return nil, err
	}
	out := make([]Link, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.link())
	}
	return out, nil
}

// CreateLink inserts a link. Unique violations are classified:
// "target_already_linked" when the target is bound to another CI,
// "link_exists" when this CI already has this exact link.
func (s *Store) CreateLink(ctx context.Context, link Link) (Link, error) {
	vars := map[string]any{
		"ci": link.CIKey, "kind": link.RefKind, "ref": link.RefKey, "role": link.Role,
		"source": link.Source, "createdAt": link.CreatedAt, "createdBy": link.CreatedBy,
	}
	rows, err := store.QueryMany[linkRow](ctx, s.db,
		`CREATE cmdb_link CONTENT { ci_key: $ci, ref_kind: $kind, ref_key: $ref, role: $role,
			source: $source, created_at: $createdAt, created_by: $createdBy };`, vars)
	if err != nil {
		if isUniqueViolation(err) {
			return Link{}, s.classifyLinkConflict(ctx, link, err)
		}
		return Link{}, err
	}
	if len(rows) == 0 {
		return Link{}, fmt.Errorf("创建绑定后未返回行")
	}
	return rows[0].link(), nil
}

func (s *Store) classifyLinkConflict(ctx context.Context, link Link, cause error) error {
	msg := strings.ToLower(cause.Error())
	if strings.Contains(msg, "cmdb_link_single") || strings.Contains(msg, "single_ref") {
		return fmt.Errorf("%w: target_already_linked: %v", ErrConflict, cause)
	}
	if strings.Contains(msg, "cmdb_link_edge") {
		return fmt.Errorf("%w: link_exists: %v", ErrConflict, cause)
	}
	// The index name was not in the message; fall back to a lookup.
	if link.RefKind != RefDoc {
		rows, err := store.QueryMany[linkRow](ctx, s.db,
			`SELECT * FROM cmdb_link WHERE ref_kind = $kind AND ref_key = $ref LIMIT 1;`,
			map[string]any{"kind": link.RefKind, "ref": link.RefKey})
		if err == nil && len(rows) > 0 {
			if rows[0].CIKey != link.CIKey {
				return fmt.Errorf("%w: target_already_linked: %v", ErrConflict, cause)
			}
			return fmt.Errorf("%w: link_exists: %v", ErrConflict, cause)
		}
	}
	return fmt.Errorf("%w: link_exists: %v", ErrConflict, cause)
}

// DeleteLink removes one link and returns the deleted row; missing → ErrNotFound.
func (s *Store) DeleteLink(ctx context.Context, ci, refKind, refKey string) (Link, error) {
	vars := map[string]any{"ci": ci, "kind": refKind, "ref": refKey}
	rows, err := store.QueryMany[linkRow](ctx, s.db,
		`DELETE cmdb_link WHERE ci_key = $ci AND ref_kind = $kind AND ref_key = $ref RETURN BEFORE;`, vars)
	if err != nil {
		return Link{}, err
	}
	if len(rows) == 0 {
		return Link{}, fmt.Errorf("%w: 绑定 %s -> %s:%s", ErrNotFound, ci, refKind, refKey)
	}
	return rows[0].link(), nil
}

// LinksByCI returns every link of one CI (ordered by ref_kind, ref_key).
func (s *Store) LinksByCI(ctx context.Context, ci string) ([]Link, error) {
	rows, err := store.QueryMany[linkRow](ctx, s.db,
		`SELECT * FROM cmdb_link WHERE ci_key = $ci ORDER BY ref_kind ASC, ref_key ASC LIMIT 200;`,
		map[string]any{"ci": ci})
	if err != nil {
		return nil, err
	}
	out := make([]Link, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.link())
	}
	return out, nil
}

// LinkedTargetKeys returns the access_target keys bound to one CI.
func (s *Store) LinkedTargetKeys(ctx context.Context, ci string) ([]string, error) {
	keys, err := store.QueryMany[string](ctx, s.db,
		`SELECT VALUE ref_key FROM cmdb_link WHERE ci_key = $ci AND ref_kind = 'access_target' ORDER BY ref_key ASC;`,
		map[string]any{"ci": ci})
	if err != nil {
		return nil, err
	}
	if keys == nil {
		keys = []string{}
	}
	return keys, nil
}

// LinkExists reports which CI (if any) currently holds a link to refKind:refKey.
func (s *Store) LinkExists(ctx context.Context, refKind, refKey string) (string, bool, error) {
	keys, err := store.QueryMany[string](ctx, s.db,
		`SELECT VALUE ci_key FROM cmdb_link WHERE ref_kind = $kind AND ref_key = $ref LIMIT 1;`,
		map[string]any{"kind": refKind, "ref": refKey})
	if err != nil {
		return "", false, err
	}
	if len(keys) == 0 {
		return "", false, nil
	}
	return keys[0], true, nil
}

// AppendEvent writes one audit row. Events are never updated or deleted.
func (s *Store) AppendEvent(ctx context.Context, ev Event) error {
	vars := map[string]any{
		"ci": ev.CIKey, "kind": ev.Kind, "actor": ev.Actor,
		"detail": nonNilDetail(ev.Detail), "at": ev.At,
	}
	_, err := store.QueryMany[eventRow](ctx, s.db,
		`CREATE cmdb_event CONTENT { ci_key: $ci, kind: $kind, actor: $actor, detail: $detail, at: $at };`, vars)
	return err
}

// ExportAll returns every CI (retired included), rel and link in a stable
// order for backup / migration (F13). Unlike Search / ListRels / ListLinks it
// applies no limit and no status filter.
func (s *Store) ExportAll(ctx context.Context) (Export, error) {
	ciRows, err := store.QueryMany[ciRow](ctx, s.db,
		`SELECT * FROM cmdb_ci ORDER BY key ASC;`, map[string]any{})
	if err != nil {
		return Export{}, err
	}
	relRows, err := store.QueryMany[relRow](ctx, s.db,
		`SELECT * FROM cmdb_rel ORDER BY from_key ASC, rel ASC, to_key ASC;`, map[string]any{})
	if err != nil {
		return Export{}, err
	}
	linkRows, err := store.QueryMany[linkRow](ctx, s.db,
		`SELECT * FROM cmdb_link ORDER BY ci_key ASC, ref_kind ASC, ref_key ASC;`, map[string]any{})
	if err != nil {
		return Export{}, err
	}
	out := Export{
		CIs:   make([]CI, 0, len(ciRows)),
		Rels:  make([]Rel, 0, len(relRows)),
		Links: make([]Link, 0, len(linkRows)),
	}
	for _, r := range ciRows {
		out.CIs = append(out.CIs, r.ci())
	}
	for _, r := range relRows {
		out.Rels = append(out.Rels, r.rel())
	}
	for _, r := range linkRows {
		out.Links = append(out.Links, r.link())
	}
	return out, nil
}

// ListEvents returns the newest events of one CI first.
func (s *Store) ListEvents(ctx context.Context, ci string, limit int) ([]Event, error) {
	rows, err := store.QueryMany[eventRow](ctx, s.db,
		`SELECT * FROM cmdb_event WHERE ci_key = $ci ORDER BY at DESC LIMIT $limit;`,
		map[string]any{"ci": ci, "limit": limit})
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.event())
	}
	return out, nil
}
