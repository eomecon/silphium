// Package cmdb is the configuration-item ledger: CIs, typed relations between
// them, links to external objects (access targets, kb docs), and an
// append-only event stream. It deliberately does not import access / ops / kb:
// cross-domain reads arrive through the narrow TargetSource / DocLookup
// interfaces injected by the gateway.
package cmdb

import (
	"context"
	"time"
)

// CI types (R2). The same list is enforced by the schema.
const (
	TypeService       = "service"
	TypeHost          = "host"
	TypeDatabase      = "database"
	TypeKubeCluster   = "kube_cluster"
	TypeKubeNamespace = "kube_namespace"
	TypeWorkload      = "workload"
	TypeDomain        = "domain"
	TypeCredential    = "credential"
)

// Relation predicates (R7).
const (
	RelRunsOn     = "runs_on"
	RelConnectsTo = "connects_to"
	RelDependsOn  = "depends_on"
	RelMemberOf   = "member_of"
	RelExposes    = "exposes"
)

// Link reference kinds (R8). ops_profile / ops_playbook are reserved for M2.
const (
	RefAccessTarget = "access_target"
	RefDoc          = "doc"
	RefOpsProfile   = "ops_profile"
	RefOpsPlaybook  = "ops_playbook"
)

// Sources.
const (
	SourceManual     = "manual"
	SourceDiscovered = "discovered"
	SourceImported   = "imported"
)

// CI statuses.
const (
	StatusActive  = "active"
	StatusRetired = "retired"
)

// Event kinds.
const (
	EventCICreated    = "ci_created"
	EventCIUpdated    = "ci_updated"
	EventCIRetired    = "ci_retired"
	EventCIRestored   = "ci_restored"
	EventRelAdded     = "rel_added"
	EventRelRemoved   = "rel_removed"
	EventLinkAdded    = "link_added"
	EventLinkRemoved  = "link_removed"
	ActorUnattributed = "unattributed"
)

// Defaults and ceilings (R12).
const (
	DefaultSearchLimit = 20
	MaxSearchLimit     = 100
	DefaultRelLimit    = 200
	MaxRelLimit        = 500
	MaxListLinks       = 200
	DefaultEventLimit  = 20
	MaxEventLimit      = 200
	ContextEventLimit  = 10
	DefaultMaxNodes    = 200
	DefaultMaxEdges    = 500
	MaxNeighborDepth   = 2
)

// CITypes is the closed whitelist of CI types.
var CITypes = []string{TypeService, TypeHost, TypeDatabase, TypeKubeCluster, TypeKubeNamespace, TypeWorkload, TypeDomain, TypeCredential}

// Rels is the closed whitelist of relation predicates.
var Rels = []string{RelRunsOn, RelConnectsTo, RelDependsOn, RelMemberOf, RelExposes}

// CI is one configuration item.
type CI struct {
	ID        string            `json:"id,omitempty"`
	Key       string            `json:"key"`
	Type      string            `json:"type"`
	Name      string            `json:"name,omitempty"`
	Project   string            `json:"project,omitempty"`
	Env       string            `json:"env,omitempty"`
	Owner     string            `json:"owner,omitempty"`
	Status    string            `json:"status"`
	Labels    map[string]string `json:"labels,omitempty"`
	Attrs     map[string]any    `json:"attrs,omitempty"`
	Source    string            `json:"source"`
	Rev       int               `json:"rev"`
	CreatedAt time.Time         `json:"created_at"`
	CreatedBy string            `json:"created_by,omitempty"`
	UpdatedAt time.Time         `json:"updated_at"`
	UpdatedBy string            `json:"updated_by,omitempty"`
}

// CISummary is the search / neighbours projection: no attrs, labels kept.
type CISummary struct {
	Key       string            `json:"key"`
	Type      string            `json:"type"`
	Name      string            `json:"name,omitempty"`
	Project   string            `json:"project,omitempty"`
	Env       string            `json:"env,omitempty"`
	Owner     string            `json:"owner,omitempty"`
	Status    string            `json:"status"`
	Labels    map[string]string `json:"labels,omitempty"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Rel is one directed typed edge between two CIs.
type Rel struct {
	ID         string         `json:"id,omitempty"`
	FromKey    string         `json:"from_key"`
	Rel        string         `json:"rel"`
	ToKey      string         `json:"to_key"`
	Confidence float64        `json:"confidence"`
	Source     string         `json:"source"`
	Attrs      map[string]any `json:"attrs,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	CreatedBy  string         `json:"created_by,omitempty"`
	UpdatedAt  time.Time      `json:"updated_at"`
	UpdatedBy  string         `json:"updated_by,omitempty"`
}

// Link binds a CI to an external object.
type Link struct {
	ID        string    `json:"id,omitempty"`
	CIKey     string    `json:"ci_key"`
	RefKind   string    `json:"ref_kind"`
	RefKey    string    `json:"ref_key"`
	Role      string    `json:"role,omitempty"`
	Source    string    `json:"source"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// Event is one row of the append-only audit stream.
type Event struct {
	ID     string         `json:"id,omitempty"`
	CIKey  string         `json:"ci_key"`
	Kind   string         `json:"kind"`
	Actor  string         `json:"actor"`
	Detail map[string]any `json:"detail,omitempty"`
	At     time.Time      `json:"at"`
}

// Filter is a CI search request. LabelKey/LabelValue are both empty or both set.
type Filter struct {
	Q          string
	Type       string
	Project    string
	Env        string
	Owner      string
	LabelKey   string
	LabelValue string
	Status     string // "" or "active"; "retired"; "all"
	Limit      int
}

// CIPatch is a partial CI update. Nil pointers mean "leave unchanged";
// Labels / Attrs replace the whole map. Key, Type and Source are accepted by
// the JSON decoder only so validatePatch can reject them explicitly.
type CIPatch struct {
	Name    *string            `json:"name,omitempty"`
	Project *string            `json:"project,omitempty"`
	Env     *string            `json:"env,omitempty"`
	Owner   *string            `json:"owner,omitempty"`
	Labels  *map[string]string `json:"labels,omitempty"`
	Attrs   *map[string]any    `json:"attrs,omitempty"`

	Key    *string `json:"key,omitempty"`
	Type   *string `json:"type,omitempty"`
	Source *string `json:"source,omitempty"`
}

// RelInput is the payload of AddRel.
type RelInput struct {
	From       string         `json:"from"`
	Rel        string         `json:"rel"`
	To         string         `json:"to"`
	Confidence *float64       `json:"confidence,omitempty"`
	Attrs      map[string]any `json:"attrs,omitempty"`
}

// LinkInput is the payload of AddLink.
type LinkInput struct {
	CIKey   string `json:"ci_key"`
	RefKind string `json:"ref_kind"`
	RefKey  string `json:"ref_key"`
	Role    string `json:"role,omitempty"`
}

// NeighborOpts controls the BFS neighbourhood query.
type NeighborOpts struct {
	Depth    int
	Rel      string
	MaxNodes int
	MaxEdges int
}

// Graph is the BFS result around Root.
type Graph struct {
	Root      string      `json:"root"`
	Nodes     []CISummary `json:"nodes"`
	Edges     []Rel       `json:"edges"`
	Truncated bool        `json:"truncated"`
}

// TargetInfo is the cmdb-side projection of an access target: no gateway key,
// accounts or secret refs (R11).
type TargetInfo struct {
	Key         string            `json:"key"`
	Kind        string            `json:"kind"`
	Name        string            `json:"name,omitempty"`
	Project     string            `json:"project,omitempty"`
	Env         string            `json:"env,omitempty"`
	Address     string            `json:"address,omitempty"`
	Port        int               `json:"port,omitempty"`
	Engine      string            `json:"engine,omitempty"`
	Database    string            `json:"database,omitempty"`
	KubeContext string            `json:"kube_context,omitempty"`
	Enabled     bool              `json:"enabled"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// TargetRef is a target summary inside a ContextPack.
type TargetRef struct {
	Key      string `json:"key"`
	Kind     string `json:"kind,omitempty"`
	Address  string `json:"address,omitempty"`
	Port     int    `json:"port,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Database string `json:"database,omitempty"`
	Enabled  bool   `json:"enabled"`
	Missing  bool   `json:"missing,omitempty"`
}

// DocInfo is what Context needs to know about a kb document.
type DocInfo struct {
	Title string `json:"title"`
	Scope string `json:"scope,omitempty"`
}

// DocRef is a bound document inside a ContextPack.
type DocRef struct {
	DocID   string `json:"doc_id"`
	Title   string `json:"title,omitempty"`
	Scope   string `json:"scope,omitempty"`
	Role    string `json:"role,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// ContextPack is everything an AI session needs about one CI in one call.
type ContextPack struct {
	CI           CI          `json:"ci"`
	Neighbors    Graph       `json:"neighbors"`
	Targets      []TargetRef `json:"targets"`
	Docs         []DocRef    `json:"docs"`
	RecentEvents []Event     `json:"recent_events"`
}

// TargetSource is the access-side dependency, adapted by the gateway.
type TargetSource interface {
	ListTargets(ctx context.Context) ([]TargetInfo, error)
}

// DocLookup resolves "doc:<id>" keys to titles, adapted by the gateway over
// store.GetKBDoc.
type DocLookup interface {
	DocTitles(ctx context.Context, ids []string) (map[string]DocInfo, error)
}

// SeedProposal is one row of the seed plan.
type SeedProposal struct {
	TargetKey    string `json:"target_key"`
	CIKey        string `json:"ci_key"`
	Type         string `json:"type"`
	ExistingCI   bool   `json:"existing_ci,omitempty"`
	ExistingLink bool   `json:"existing_link,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// SeedResult is returned by Seed for both dry-run and apply.
type SeedResult struct {
	Applied      bool           `json:"applied"`
	Proposed     []SeedProposal `json:"proposed"`
	Skipped      []string       `json:"skipped,omitempty"`
	SkippedCount int            `json:"skipped_count"`
	CreatedCIs   int            `json:"created_ci"`
	CreatedLinks int            `json:"created_link"`
}

// Export is the full dump of the ledger for backup and migration assessment
// (F13): every CI (retired ones included), every rel and every link, each
// list ordered deterministically. Events are not part of the export.
type Export struct {
	CIs   []CI   `json:"cis"`
	Rels  []Rel  `json:"rels"`
	Links []Link `json:"links"`
}
