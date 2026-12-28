package sdlc

import (
	"encoding/json"
	"time"
)

type WorkItemType string

const (
	TypeBugfix      WorkItemType = "bugfix"
	TypeFeature     WorkItemType = "feature"
	TypeMaintenance WorkItemType = "maintenance"
)

type WorkItemStatus string

const (
	StatusOpen            WorkItemStatus = "open"
	StatusInProgress      WorkItemStatus = "in_progress"
	StatusWaitingApproval WorkItemStatus = "waiting_approval"
	StatusBlocked         WorkItemStatus = "blocked"
	StatusDone            WorkItemStatus = "done"
	StatusCanceled        WorkItemStatus = "canceled"
)

func (s WorkItemStatus) Terminal() bool {
	return s == StatusDone || s == StatusCanceled
}

type StageName string

const (
	StageRequirement    StageName = "requirement"
	StageDesign         StageName = "design"
	StageImplementation StageName = "implementation"
	StageReview         StageName = "review"
	StageTest           StageName = "test"
	StageRelease        StageName = "release"
	StageDone           StageName = "done"
)

type StageOutcome string

const (
	OutcomePass             StageOutcome = "pass"
	OutcomeChangesRequested StageOutcome = "changes_requested"
	OutcomeFail             StageOutcome = "fail"
	OutcomeRejected         StageOutcome = "rejected"
	OutcomeBlocked          StageOutcome = "blocked"
)

type StageRunStatus string

const (
	StagePending         StageRunStatus = "pending"
	StageRunning         StageRunStatus = "running"
	StageWaitingApproval StageRunStatus = "waiting_approval"
	StageCompleted       StageRunStatus = "completed"
	StageFailed          StageRunStatus = "failed"
	StageInterrupted     StageRunStatus = "interrupted"
	StageCanceled        StageRunStatus = "canceled"
)

type TaskStatus string

const (
	TaskPending    TaskStatus = "pending"
	TaskInProgress TaskStatus = "in_progress"
	TaskDone       TaskStatus = "done"
	TaskFailed     TaskStatus = "failed"
	TaskCanceled   TaskStatus = "canceled"
)

type GateKind string

const (
	GateHuman GateKind = "human"
)

type GateStatus string

const (
	GatePending  GateStatus = "pending"
	GateApproved GateStatus = "approved"
	GateRejected GateStatus = "rejected"
	GateCanceled GateStatus = "canceled"
)

type DispatchStatus string

const (
	DispatchRunning     DispatchStatus = "running"
	DispatchCompleted   DispatchStatus = "completed"
	DispatchFailed      DispatchStatus = "failed"
	DispatchCanceled    DispatchStatus = "canceled"
	DispatchInterrupted DispatchStatus = "interrupted"
	DispatchTimeout     DispatchStatus = "timeout"
)

type BotRole string

const (
	RoleCoordinator BotRole = "coordinator"
	RoleDeveloper   BotRole = "developer"
	RoleReviewer    BotRole = "reviewer"
	RoleTester      BotRole = "tester"
)

// ValidBotRole reports whether role is one the orchestrator can assign.
func ValidBotRole(role BotRole) bool {
	switch role {
	case RoleCoordinator, RoleDeveloper, RoleReviewer, RoleTester:
		return true
	default:
		return false
	}
}

type Project struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	Path      string    `json:"path,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Bot struct {
	ID               string    `json:"id"`
	Key              string    `json:"key"`
	Name             string    `json:"name"`
	Role             BotRole   `json:"role"`
	Description      string    `json:"description"`
	SystemPrompt     string    `json:"system_prompt"`
	DriverProfileKey string    `json:"driver_profile_key"`
	AllowedTools     []string  `json:"allowed_tools"`
	SkillKeys        []string  `json:"skill_keys"`
	Enabled          bool      `json:"enabled"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type Skill struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Path        string    `json:"path"`
	Source      string    `json:"source"`
	SourcePath  string    `json:"source_path"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type MCPServer struct {
	ID          string            `json:"id"`
	Key         string            `json:"key"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Transport   string            `json:"transport"`
	Command     string            `json:"command"`
	Args        []string          `json:"args"`
	URL         string            `json:"url"`
	Env         map[string]string `json:"env"`
	Headers     map[string]string `json:"headers"`
	Enabled     bool              `json:"enabled"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

type DriverProfile struct {
	ID             string    `json:"id"`
	Key            string    `json:"key"`
	Name           string    `json:"name"`
	Driver         string    `json:"driver"`
	Model          string    `json:"model,omitempty"`
	PermissionMode string    `json:"permission_mode,omitempty"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type WorkflowTemplate struct {
	ID          string       `json:"id"`
	Key         string       `json:"key"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Type        WorkItemType `json:"type"`
	Version     int          `json:"version"`
	Workflow    Workflow     `json:"workflow"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}

type WorkItem struct {
	ID               string         `json:"id"`
	ProjectID        string         `json:"project_id,omitempty"`
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Type             WorkItemType   `json:"type"`
	WorkflowKey      string         `json:"workflow_key"`
	Workspace        string         `json:"workspace,omitempty"`
	Status           WorkItemStatus `json:"status"`
	CurrentStage     StageName      `json:"current_stage"`
	Intent           string         `json:"intent,omitempty"`
	IntentConfidence float64        `json:"intent_confidence,omitempty"`
	Summary          string         `json:"summary,omitempty"`
	Error            string         `json:"error,omitempty"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	CompletedAt      *time.Time     `json:"completed_at,omitempty"`
}

type StageRun struct {
	ID          string         `json:"id"`
	WorkItemID  string         `json:"work_item_id"`
	Stage       StageName      `json:"stage"`
	Attempt     int            `json:"attempt"`
	Role        BotRole        `json:"role"`
	Status      StageRunStatus `json:"status"`
	Outcome     string         `json:"outcome,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	Output      map[string]any `json:"output,omitempty"`
	Error       string         `json:"error,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	StartedAt   *time.Time     `json:"started_at,omitempty"`
	CompletedAt *time.Time     `json:"completed_at,omitempty"`
}

type Task struct {
	ID         string     `json:"id"`
	WorkItemID string     `json:"work_item_id"`
	StageRunID string     `json:"stage_run_id"`
	Title      string     `json:"title"`
	Role       BotRole    `json:"role"`
	Status     TaskStatus `json:"status"`
	Summary    string     `json:"summary,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

type Gate struct {
	ID           string     `json:"id"`
	WorkItemID   string     `json:"work_item_id"`
	StageRunID   string     `json:"stage_run_id"`
	Stage        StageName  `json:"stage"`
	Kind         GateKind   `json:"kind"`
	Status       GateStatus `json:"status"`
	Title        string     `json:"title"`
	Description  string     `json:"description,omitempty"`
	DecisionNote string     `json:"decision_note,omitempty"`
	DecidedBy    string     `json:"decided_by,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	DecidedAt    *time.Time `json:"decided_at,omitempty"`
}

type Artifact struct {
	ID         string         `json:"id"`
	WorkItemID string         `json:"work_item_id"`
	StageRunID string         `json:"stage_run_id"`
	Kind       string         `json:"kind"`
	Name       string         `json:"name"`
	Content    string         `json:"content,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

type Dispatch struct {
	ID              string         `json:"id"`
	WorkItemID      string         `json:"work_item_id"`
	StageRunID      string         `json:"stage_run_id"`
	TaskID          string         `json:"task_id,omitempty"`
	BotID           string         `json:"bot_id,omitempty"`
	BotKey          string         `json:"bot_key"`
	BotRole         BotRole        `json:"bot_role"`
	DriverKey       string         `json:"driver_key"`
	WorkflowKey     string         `json:"workflow_key"`
	Stage           StageName      `json:"stage"`
	Status          DispatchStatus `json:"status"`
	SessionID       string         `json:"session_id,omitempty"`
	Model           string         `json:"model,omitempty"`
	PermissionMode  string         `json:"permission_mode,omitempty"`
	Cwd             string         `json:"cwd,omitempty"`
	PromptVersionID string         `json:"prompt_version_id,omitempty"`
	PromptHash      string         `json:"prompt_hash,omitempty"`
	PromptText      string         `json:"-"`
	Error           string         `json:"error,omitempty"`
	Usage           map[string]any `json:"usage,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	StartedAt       time.Time      `json:"started_at"`
	CompletedAt     *time.Time     `json:"completed_at,omitempty"`
}

type DispatchEvent struct {
	ID         string          `json:"id"`
	DispatchID string          `json:"dispatch_id"`
	WorkItemID string          `json:"work_item_id"`
	Seq        int             `json:"seq"`
	Type       string          `json:"type"`
	Payload    json.RawMessage `json:"payload,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

type InboxMessage struct {
	ID         string         `json:"id"`
	WorkItemID string         `json:"work_item_id"`
	From       string         `json:"from"`
	To         string         `json:"to"`
	Kind       string         `json:"kind"`
	Content    string         `json:"content"`
	Data       map[string]any `json:"data,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
}

type PromptTemplate struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type PromptVersion struct {
	ID          string         `json:"id"`
	TemplateID  string         `json:"template_id"`
	TemplateKey string         `json:"template_key"`
	Version     int            `json:"version"`
	Hash        string         `json:"hash"`
	Text        string         `json:"text"`
	Layers      map[string]any `json:"layers,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

// Workflow is the executable stage graph for a work item type.
type Workflow struct {
	Key         string            `json:"key"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        WorkItemType      `json:"type"`
	Version     int               `json:"version"`
	Start       StageName         `json:"start"`
	Stages      []StageDefinition `json:"stages"`
}

// StageDefinition describes one stage's bot, contract and transitions.
type StageDefinition struct {
	Stage        StageName                  `json:"stage"`
	Name         string                     `json:"name"`
	Instructions string                     `json:"instructions"`
	Role         BotRole                    `json:"role"`
	TaskTitle    string                     `json:"task_title"`
	HumanGate    bool                       `json:"human_gate,omitempty"`
	GateTitle    string                     `json:"gate_title,omitempty"`
	GateBody     string                     `json:"gate_body,omitempty"`
	Transitions  map[StageOutcome]StageName `json:"transitions"`
}
