package ops

import "time"

const (
	EffectRead        = "read"
	EffectWrite       = "write"
	EffectDestructive = "destructive"
)

const (
	AdapterKindCLI  = "cli"
	AdapterKindHTTP = "http"
)

const (
	PlaybookDraft     = "draft"
	PlaybookConfirmed = "confirmed"
	PlaybookRetired   = "retired"
)

const (
	RunRunning     = "running"
	RunWaitingGate = "waiting_gate"
	RunInterrupted = "interrupted"
	RunSucceeded   = "succeeded"
	RunFailed      = "failed"
	RunRolledBack  = "rolled_back"
	RunCancelled   = "cancelled"
)

const (
	StepPending        = "pending"
	StepRunning        = "running"
	StepSucceeded      = "succeeded"
	StepFailed         = "failed"
	StepSkipped        = "skipped"
	StepRolledBack     = "rolled_back"
	StepRollbackFailed = "rollback_failed"
	StepCancelled      = "cancelled"
)

const (
	GatePending   = "pending"
	GateApproved  = "approved"
	GateRejected  = "rejected"
	GateCancelled = "cancelled"
)

const (
	EvidencePlan         = "plan"
	EvidenceStdout       = "stdout"
	EvidenceStderr       = "stderr"
	EvidenceSnapshot     = "snapshot"
	EvidenceHTTPResponse = "http_response"
)

// Actor mirrors driver.Actor so the ops ledger stays usable without pulling the
// driver package into the persistence layer.
type Actor struct {
	SessionID  string `json:"session_id,omitempty"`
	TurnID     string `json:"turn_id,omitempty"`
	BotKey     string `json:"bot_key,omitempty"`
	WorkItemID string `json:"work_item_id,omitempty"`
	StageRunID string `json:"stage_run_id,omitempty"`
	DispatchID string `json:"dispatch_id,omitempty"`
}

type Capability struct {
	ID           string         `json:"id,omitempty"`
	Key          string         `json:"key"`
	Version      int            `json:"version"`
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"input_schema,omitempty"`
	OutputSchema map[string]any `json:"output_schema,omitempty"`
	Effect       string         `json:"effect"`
	Risk         string         `json:"risk"`
	Idempotent   bool           `json:"idempotent"`
	TimeoutSec   int            `json:"timeout_sec"`
	Docs         string         `json:"docs"`
	SourceSkill  string         `json:"source_skill"`
	PackageHash  string         `json:"package_hash"`
	CreatedAt    time.Time      `json:"created_at"`
	CreatedBy    string         `json:"created_by"`
}

type Adapter struct {
	ID                string            `json:"id,omitempty"`
	Key               string            `json:"key"`
	Version           int               `json:"version"`
	Capability        string            `json:"capability"`
	CapabilityVersion int               `json:"capability_version"`
	Kind              string            `json:"kind"`
	Command           string            `json:"command"`
	ArgsTemplate      []string          `json:"args_template"`
	URL               string            `json:"url"`
	Method            string            `json:"method"`
	HeadersRef        map[string]string `json:"headers_ref,omitempty"`
	EnvAllowlist      []string          `json:"env_allowlist"`
	Workdir           string            `json:"workdir"`
	Mounts            []map[string]any  `json:"mounts,omitempty"`
	Network           string            `json:"network"`
	Image             string            `json:"image"`
	TimeoutSec        int               `json:"timeout_sec"`
	MaxOutputBytes    int               `json:"max_output_bytes"`
	SourceSkill       string            `json:"source_skill"`
	PackagePath       string            `json:"package_path"`
	PackageHash       string            `json:"package_hash"`
	CreatedAt         time.Time         `json:"created_at"`
	CreatedBy         string            `json:"created_by"`
}

type Binding struct {
	Capability        string         `json:"capability"`
	CapabilityVersion int            `json:"capability_version"`
	Adapter           string         `json:"adapter"`
	AdapterVersion    int            `json:"adapter_version"`
	Config            map[string]any `json:"config,omitempty"`
}

type Profile struct {
	ID         string            `json:"id,omitempty"`
	Key        string            `json:"key"`
	Project    string            `json:"project"`
	Env        string            `json:"env"`
	Bindings   []Binding         `json:"bindings"`
	Vars       map[string]any    `json:"vars,omitempty"`
	SecretRefs map[string]string `json:"secret_refs,omitempty"`
	Policy     map[string]any    `json:"policy,omitempty"`
	Rev        int               `json:"rev"`
	CreatedAt  time.Time         `json:"created_at"`
	CreatedBy  string            `json:"created_by"`
	UpdatedAt  time.Time         `json:"updated_at"`
	UpdatedBy  string            `json:"updated_by"`
}

type Playbook struct {
	ID          string    `json:"id,omitempty"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Rev         int       `json:"rev"`
	CreatedAt   time.Time `json:"created_at"`
	CreatedBy   string    `json:"created_by"`
	UpdatedAt   time.Time `json:"updated_at"`
	UpdatedBy   string    `json:"updated_by"`
}

type PlaybookVersion struct {
	ID                string         `json:"id,omitempty"`
	PlaybookKey       string         `json:"playbook_key"`
	Version           int            `json:"version"`
	Status            string         `json:"status"`
	Definition        map[string]any `json:"definition"`
	ContentHash       string         `json:"content_hash"`
	ValidationSummary map[string]any `json:"validation_summary,omitempty"`
	ConfirmedAt       *time.Time     `json:"confirmed_at,omitempty"`
	ConfirmedBy       string         `json:"confirmed_by"`
	Rev               int            `json:"rev"`
	CreatedAt         time.Time      `json:"created_at"`
	CreatedBy         string         `json:"created_by"`
}

type Run struct {
	ID              string         `json:"id,omitempty"`
	PlaybookKey     string         `json:"playbook_key"`
	PlaybookVersion int            `json:"playbook_version"`
	ProfileKey      string         `json:"profile_key"`
	ProfileSnapshot map[string]any `json:"profile_snapshot,omitempty"`
	Params          map[string]any `json:"params,omitempty"`
	Status          string         `json:"status"`
	IdempotencyKey  string         `json:"idempotency_key"`
	TargetKey       string         `json:"target_key"`
	CurrentStep     string         `json:"current_step"`
	FailureStep     string         `json:"failure_step"`
	CancelReason    string         `json:"cancel_reason"`
	Summary         string         `json:"summary"`
	StartedAt       time.Time      `json:"started_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
	EndedAt         *time.Time     `json:"ended_at,omitempty"`
	Actor           Actor          `json:"actor"`
	Rev             int            `json:"rev"`
}

type StepRun struct {
	ID                string         `json:"id,omitempty"`
	RunID             string         `json:"run_id"`
	StepID            string         `json:"step_id"`
	Capability        string         `json:"capability"`
	CapabilityVersion int            `json:"capability_version"`
	Adapter           string         `json:"adapter"`
	AdapterVersion    int            `json:"adapter_version"`
	Attempt           int            `json:"attempt"`
	Status            string         `json:"status"`
	InputDigest       string         `json:"input_digest"`
	OutputSummary     string         `json:"output_summary"`
	ErrorKind         string         `json:"error_kind"`
	Retryable         bool           `json:"retryable"`
	Checkpoint        map[string]any `json:"checkpoint,omitempty"`
	EvidenceRefs      []string       `json:"evidence_refs"`
	StartedAt         time.Time      `json:"started_at"`
	EndedAt           *time.Time     `json:"ended_at,omitempty"`
}

type Gate struct {
	ID          string     `json:"id,omitempty"`
	RunID       string     `json:"run_id"`
	StepID      string     `json:"step_id"`
	Status      string     `json:"status"`
	Prompt      string     `json:"prompt"`
	RiskSummary string     `json:"risk_summary"`
	RequestedAt time.Time  `json:"requested_at"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
	DecidedBy   string     `json:"decided_by"`
	Comment     string     `json:"comment"`
	Actor       Actor      `json:"actor"`
}

type Evidence struct {
	ID            string    `json:"id,omitempty"`
	RunID         string    `json:"run_id"`
	StepID        string    `json:"step_id"`
	Kind          string    `json:"kind"`
	MediaType     string    `json:"media_type"`
	Content       string    `json:"content"`
	OriginalBytes int       `json:"original_bytes"`
	Truncated     bool      `json:"truncated"`
	ContentSHA256 string    `json:"content_sha256"`
	CreatedAt     time.Time `json:"created_at"`
}

type Event struct {
	ID              string         `json:"id,omitempty"`
	TS              time.Time      `json:"ts"`
	Kind            string         `json:"kind"`
	RunID           string         `json:"run_id,omitempty"`
	StepID          string         `json:"step_id,omitempty"`
	GateID          string         `json:"gate_id,omitempty"`
	PlaybookKey     string         `json:"playbook_key,omitempty"`
	PlaybookVersion int            `json:"playbook_version,omitempty"`
	ProfileKey      string         `json:"profile_key,omitempty"`
	Actor           Actor          `json:"actor"`
	Reason          string         `json:"reason,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
}

type Lock struct {
	ID          string    `json:"id,omitempty"`
	TargetKey   string    `json:"target_key"`
	RunID       string    `json:"run_id"`
	AcquiredAt  time.Time `json:"acquired_at"`
	HeartbeatAt time.Time `json:"heartbeat_at"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type RunFilter struct {
	ProfileKey string
	Status     string
	Limit      int
	Cursor     string
}

type EvidenceFilter struct {
	Limit  int
	Cursor string
}

type EventFilter struct {
	RunID  string
	Kind   string
	Limit  int
	Offset int
}
