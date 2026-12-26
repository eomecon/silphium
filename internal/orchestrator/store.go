package orchestrator

import (
	"context"

	"github.com/eomecon/silphium/internal/sdlc"
)

// Store is the persistence contract the orchestrator needs. *store.Store
// implements it; tests use an in-memory fake.
type Store interface {
	EnsureSDLCSeeds(ctx context.Context, bots []sdlc.Bot, profile sdlc.DriverProfile, workflows []sdlc.Workflow) error
	SDLCBots(ctx context.Context) ([]sdlc.Bot, error)
	SDLCBot(ctx context.Context, key string) (sdlc.Bot, error)
	CreateBot(ctx context.Context, bot sdlc.Bot) (sdlc.Bot, error)
	UpdateBot(ctx context.Context, bot sdlc.Bot) (sdlc.Bot, error)
	DeleteBot(ctx context.Context, key string) error
	SDLCSkills(ctx context.Context) ([]sdlc.Skill, error)
	SDLCSkill(ctx context.Context, key string) (sdlc.Skill, error)
	MCPServers(ctx context.Context) ([]sdlc.MCPServer, error)
	MCPServer(ctx context.Context, key string) (sdlc.MCPServer, error)
	UpsertMCPServer(ctx context.Context, server sdlc.MCPServer) (sdlc.MCPServer, error)
	DeleteMCPServer(ctx context.Context, key string) error
	SDLCDriverProfiles(ctx context.Context) ([]sdlc.DriverProfile, error)
	SDLCDriverProfile(ctx context.Context, key string) (sdlc.DriverProfile, error)
	SDLCWorkflowTemplates(ctx context.Context) ([]sdlc.WorkflowTemplate, error)

	CreateWorkItem(ctx context.Context, item sdlc.WorkItem) (sdlc.WorkItem, error)
	SDLCWorkItem(ctx context.Context, id string) (sdlc.WorkItem, error)
	SDLCWorkItems(ctx context.Context) ([]sdlc.WorkItem, error)
	UpdateWorkItem(ctx context.Context, item sdlc.WorkItem) (sdlc.WorkItem, error)

	CreateStageRun(ctx context.Context, run sdlc.StageRun) (sdlc.StageRun, error)
	UpdateStageRun(ctx context.Context, run sdlc.StageRun) (sdlc.StageRun, error)
	SDLCStageRuns(ctx context.Context, workItemID string) ([]sdlc.StageRun, error)

	CreateTask(ctx context.Context, task sdlc.Task) (sdlc.Task, error)
	UpdateTask(ctx context.Context, task sdlc.Task) (sdlc.Task, error)
	SDLCTasks(ctx context.Context, workItemID string) ([]sdlc.Task, error)

	CreateGate(ctx context.Context, gate sdlc.Gate) (sdlc.Gate, error)
	UpdateGate(ctx context.Context, gate sdlc.Gate) (sdlc.Gate, error)
	SDLCGate(ctx context.Context, id string) (sdlc.Gate, error)
	SDLCGates(ctx context.Context, workItemID string) ([]sdlc.Gate, error)

	CreateArtifact(ctx context.Context, artifact sdlc.Artifact) (sdlc.Artifact, error)
	SDLCArtifacts(ctx context.Context, workItemID string) ([]sdlc.Artifact, error)

	CreateDispatch(ctx context.Context, dispatch sdlc.Dispatch) (sdlc.Dispatch, error)
	UpdateDispatch(ctx context.Context, dispatch sdlc.Dispatch) (sdlc.Dispatch, error)
	SDLCDispatches(ctx context.Context, workItemID string) ([]sdlc.Dispatch, error)
	AppendDispatchEvent(ctx context.Context, event sdlc.DispatchEvent) (sdlc.DispatchEvent, error)
	SDLCDispatchEvents(ctx context.Context, dispatchID string) ([]sdlc.DispatchEvent, error)

	CreateInboxMessage(ctx context.Context, message sdlc.InboxMessage) (sdlc.InboxMessage, error)
	SDLCInboxMessages(ctx context.Context, workItemID string) ([]sdlc.InboxMessage, error)

	SavePromptVersion(ctx context.Context, templateKey, name, description string, version sdlc.PromptVersion) (sdlc.PromptVersion, error)
	SDLCPromptVersion(ctx context.Context, id string) (sdlc.PromptVersion, error)
	SDLCPromptVersions(ctx context.Context, templateKey string) ([]sdlc.PromptVersion, error)

	RecoverInterruptedSDLC(ctx context.Context) (int, error)
}
