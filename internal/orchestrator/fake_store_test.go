package orchestrator

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/sdlc"
)

// fakeStore is an in-memory Store used by orchestrator tests.
type fakeStore struct {
	mu             sync.Mutex
	seq            int
	items          []sdlc.WorkItem
	runs           []sdlc.StageRun
	tasks          []sdlc.Task
	gates          []sdlc.Gate
	artifacts      []sdlc.Artifact
	dispatches     []sdlc.Dispatch
	events         []sdlc.DispatchEvent
	inbox          []sdlc.InboxMessage
	bots           []sdlc.Bot
	skills         []sdlc.Skill
	mcpServers     []sdlc.MCPServer
	profiles       []sdlc.DriverProfile
	templates      []sdlc.WorkflowTemplate
	promptVersions []sdlc.PromptVersion
}

func newFakeStore() *fakeStore { return &fakeStore{} }

func (s *fakeStore) next(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s:%d", prefix, s.seq)
}

func (s *fakeStore) EnsureSDLCSeeds(_ context.Context, bots []sdlc.Bot, profile sdlc.DriverProfile, workflows []sdlc.Workflow) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range bots {
		found := false
		for i := range s.bots {
			if s.bots[i].Key == b.Key {
				found = true
			}
		}
		if !found {
			b.ID = "bot:" + b.Key
			s.bots = append(s.bots, b)
		}
	}
	found := false
	for _, p := range s.profiles {
		if p.Key == profile.Key {
			found = true
		}
	}
	if !found {
		profile.ID = "agent_driver_profile:" + profile.Key
		s.profiles = append(s.profiles, profile)
	}
	for _, wf := range workflows {
		found := false
		for _, t := range s.templates {
			if t.Key == wf.Key {
				found = true
			}
		}
		if !found {
			s.templates = append(s.templates, sdlc.WorkflowTemplate{
				ID: "workflow_template:" + wf.Key, Key: wf.Key, Name: wf.Name,
				Description: wf.Description, Type: wf.Type, Version: wf.Version, Workflow: wf,
				CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
			})
		}
	}
	return nil
}

func (s *fakeStore) SDLCBots(context.Context) ([]sdlc.Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdlc.Bot(nil), s.bots...), nil
}

func (s *fakeStore) SDLCBot(_ context.Context, key string) (sdlc.Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.bots {
		if b.Key == key {
			return b, nil
		}
	}
	return sdlc.Bot{}, ErrNotFound
}

func (s *fakeStore) CreateBot(_ context.Context, b sdlc.Bot) (sdlc.Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.bots {
		if existing.Key == b.Key {
			return sdlc.Bot{}, ErrAlreadyExists
		}
	}
	now := time.Now().UTC()
	b.ID = "bot:" + b.Key
	b.CreatedAt = now
	b.UpdatedAt = now
	s.bots = append(s.bots, b)
	return b, nil
}

func (s *fakeStore) UpdateBot(_ context.Context, b sdlc.Bot) (sdlc.Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.bots {
		if s.bots[i].Key == b.Key {
			b.ID = s.bots[i].ID
			b.CreatedAt = s.bots[i].CreatedAt
			b.UpdatedAt = time.Now().UTC()
			s.bots[i] = b
			return b, nil
		}
	}
	return sdlc.Bot{}, ErrNotFound
}

func (s *fakeStore) DeleteBot(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.bots {
		if s.bots[i].Key == key {
			s.bots = append(s.bots[:i], s.bots[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (s *fakeStore) SDLCSkills(context.Context) ([]sdlc.Skill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdlc.Skill(nil), s.skills...), nil
}

func (s *fakeStore) SDLCSkill(_ context.Context, key string) (sdlc.Skill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sk := range s.skills {
		if sk.Key == key {
			return sk, nil
		}
	}
	return sdlc.Skill{}, ErrNotFound
}

func (s *fakeStore) MCPServers(context.Context) ([]sdlc.MCPServer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdlc.MCPServer(nil), s.mcpServers...), nil
}

func (s *fakeStore) MCPServer(_ context.Context, key string) (sdlc.MCPServer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mcpServers {
		if m.Key == key {
			return m, nil
		}
	}
	return sdlc.MCPServer{}, ErrNotFound
}

func (s *fakeStore) UpsertMCPServer(_ context.Context, m sdlc.MCPServer) (sdlc.MCPServer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i := range s.mcpServers {
		if s.mcpServers[i].Key == m.Key {
			m.ID = s.mcpServers[i].ID
			m.CreatedAt = s.mcpServers[i].CreatedAt
			m.UpdatedAt = now
			s.mcpServers[i] = m
			return m, nil
		}
	}
	m.ID = "mcp_server:" + m.Key
	m.CreatedAt = now
	m.UpdatedAt = now
	s.mcpServers = append(s.mcpServers, m)
	return m, nil
}

func (s *fakeStore) DeleteMCPServer(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.mcpServers {
		if s.mcpServers[i].Key == key {
			s.mcpServers = append(s.mcpServers[:i], s.mcpServers[i+1:]...)
			return nil
		}
	}
	return ErrNotFound
}

func (s *fakeStore) SDLCDriverProfiles(context.Context) ([]sdlc.DriverProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdlc.DriverProfile(nil), s.profiles...), nil
}

func (s *fakeStore) SDLCDriverProfile(_ context.Context, key string) (sdlc.DriverProfile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.profiles {
		if p.Key == key {
			return p, nil
		}
	}
	return sdlc.DriverProfile{}, ErrNotFound
}

func (s *fakeStore) SDLCWorkflowTemplates(context.Context) ([]sdlc.WorkflowTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdlc.WorkflowTemplate(nil), s.templates...), nil
}

func (s *fakeStore) CreateWorkItem(_ context.Context, item sdlc.WorkItem) (sdlc.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	item.ID = s.next("work_item")
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	item.UpdatedAt = now
	s.items = append(s.items, item)
	return item, nil
}

func (s *fakeStore) SDLCWorkItem(_ context.Context, id string) (sdlc.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.items {
		if item.ID == id {
			return item, nil
		}
	}
	return sdlc.WorkItem{}, ErrNotFound
}

func (s *fakeStore) SDLCWorkItems(context.Context) ([]sdlc.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdlc.WorkItem(nil), s.items...), nil
}

func (s *fakeStore) UpdateWorkItem(_ context.Context, item sdlc.WorkItem) (sdlc.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == item.ID {
			item.UpdatedAt = time.Now().UTC()
			s.items[i] = item
			return item, nil
		}
	}
	return sdlc.WorkItem{}, ErrNotFound
}

func (s *fakeStore) CreateStageRun(_ context.Context, run sdlc.StageRun) (sdlc.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run.ID = s.next("stage_run")
	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	s.runs = append(s.runs, run)
	return run, nil
}

func (s *fakeStore) UpdateStageRun(_ context.Context, run sdlc.StageRun) (sdlc.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.runs {
		if s.runs[i].ID == run.ID {
			s.runs[i] = run
			return run, nil
		}
	}
	return sdlc.StageRun{}, ErrNotFound
}

func (s *fakeStore) SDLCStageRuns(_ context.Context, workItemID string) ([]sdlc.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.StageRun{}
	for _, run := range s.runs {
		if run.WorkItemID == workItemID {
			out = append(out, run)
		}
	}
	return out, nil
}

func (s *fakeStore) CreateTask(_ context.Context, task sdlc.Task) (sdlc.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task.ID = s.next("task")
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	task.UpdatedAt = now
	s.tasks = append(s.tasks, task)
	return task, nil
}

func (s *fakeStore) UpdateTask(_ context.Context, task sdlc.Task) (sdlc.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.tasks {
		if s.tasks[i].ID == task.ID {
			task.UpdatedAt = time.Now().UTC()
			s.tasks[i] = task
			return task, nil
		}
	}
	return sdlc.Task{}, ErrNotFound
}

func (s *fakeStore) SDLCTasks(_ context.Context, workItemID string) ([]sdlc.Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.Task{}
	for _, task := range s.tasks {
		if task.WorkItemID == workItemID {
			out = append(out, task)
		}
	}
	return out, nil
}

func (s *fakeStore) CreateGate(_ context.Context, gate sdlc.Gate) (sdlc.Gate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gate.ID = s.next("gate")
	if gate.CreatedAt.IsZero() {
		gate.CreatedAt = time.Now().UTC()
	}
	s.gates = append(s.gates, gate)
	return gate, nil
}

func (s *fakeStore) UpdateGate(_ context.Context, gate sdlc.Gate) (sdlc.Gate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.gates {
		if s.gates[i].ID == gate.ID {
			s.gates[i] = gate
			return gate, nil
		}
	}
	return sdlc.Gate{}, ErrNotFound
}

func (s *fakeStore) SDLCGate(_ context.Context, id string) (sdlc.Gate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.gates {
		if g.ID == id {
			return g, nil
		}
	}
	return sdlc.Gate{}, ErrNotFound
}

func (s *fakeStore) SDLCGates(_ context.Context, workItemID string) ([]sdlc.Gate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.Gate{}
	for _, g := range s.gates {
		if g.WorkItemID == workItemID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *fakeStore) CreateArtifact(_ context.Context, art sdlc.Artifact) (sdlc.Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	art.ID = s.next("artifact")
	if art.CreatedAt.IsZero() {
		art.CreatedAt = time.Now().UTC()
	}
	s.artifacts = append(s.artifacts, art)
	return art, nil
}

func (s *fakeStore) SDLCArtifacts(_ context.Context, workItemID string) ([]sdlc.Artifact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.Artifact{}
	for _, a := range s.artifacts {
		if a.WorkItemID == workItemID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *fakeStore) CreateDispatch(_ context.Context, d sdlc.Dispatch) (sdlc.Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d.ID = s.next("dispatch")
	now := time.Now().UTC()
	if d.CreatedAt.IsZero() {
		d.CreatedAt = now
	}
	if d.StartedAt.IsZero() {
		d.StartedAt = now
	}
	s.dispatches = append(s.dispatches, d)
	return d, nil
}

func (s *fakeStore) UpdateDispatch(_ context.Context, d sdlc.Dispatch) (sdlc.Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.dispatches {
		if s.dispatches[i].ID == d.ID {
			s.dispatches[i] = d
			return d, nil
		}
	}
	return sdlc.Dispatch{}, ErrNotFound
}

func (s *fakeStore) SDLCDispatches(_ context.Context, workItemID string) ([]sdlc.Dispatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.Dispatch{}
	for _, d := range s.dispatches {
		if d.WorkItemID == workItemID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *fakeStore) AppendDispatchEvent(_ context.Context, ev sdlc.DispatchEvent) (sdlc.DispatchEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev.ID = s.next("dispatch_event")
	seq := 0
	for _, e := range s.events {
		if e.DispatchID == ev.DispatchID && e.Seq > seq {
			seq = e.Seq
		}
	}
	ev.Seq = seq + 1
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	s.events = append(s.events, ev)
	return ev, nil
}

func (s *fakeStore) SDLCDispatchEvents(_ context.Context, dispatchID string) ([]sdlc.DispatchEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.DispatchEvent{}
	for _, e := range s.events {
		if e.DispatchID == dispatchID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *fakeStore) CreateInboxMessage(_ context.Context, msg sdlc.InboxMessage) (sdlc.InboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg.ID = s.next("inbox_message")
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	s.inbox = append(s.inbox, msg)
	return msg, nil
}

func (s *fakeStore) SDLCInboxMessages(_ context.Context, workItemID string) ([]sdlc.InboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.InboxMessage{}
	for _, m := range s.inbox {
		if m.WorkItemID == workItemID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *fakeStore) SavePromptVersion(_ context.Context, templateKey, _, _ string, ver sdlc.PromptVersion) (sdlc.PromptVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nextVersion := 1
	for _, existing := range s.promptVersions {
		if existing.TemplateKey != templateKey {
			continue
		}
		if existing.Hash == ver.Hash {
			return existing, nil
		}
		if existing.Version >= nextVersion {
			nextVersion = existing.Version + 1
		}
	}
	ver.ID = s.next("prompt_version")
	ver.TemplateID = "prompt_template:" + templateKey
	ver.TemplateKey = templateKey
	ver.Version = nextVersion
	ver.CreatedAt = time.Now().UTC()
	s.promptVersions = append(s.promptVersions, ver)
	return ver, nil
}

func (s *fakeStore) SDLCPromptVersion(_ context.Context, id string) (sdlc.PromptVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pv := range s.promptVersions {
		if pv.ID == id {
			return pv, nil
		}
	}
	return sdlc.PromptVersion{}, ErrNotFound
}

func (s *fakeStore) SDLCPromptVersions(_ context.Context, templateKey string) ([]sdlc.PromptVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []sdlc.PromptVersion{}
	for _, pv := range s.promptVersions {
		if pv.TemplateKey == templateKey {
			out = append(out, pv)
		}
	}
	return out, nil
}

func (s *fakeStore) RecoverInterruptedSDLC(_ context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i := range s.dispatches {
		if s.dispatches[i].Status == sdlc.DispatchRunning {
			s.dispatches[i].Status = sdlc.DispatchInterrupted
			s.dispatches[i].Error = "服务重启，派发中断"
			s.dispatches[i].CompletedAt = &now
		}
	}
	for i := range s.runs {
		if s.runs[i].Status == sdlc.StageRunning {
			s.runs[i].Status = sdlc.StageInterrupted
			s.runs[i].CompletedAt = &now
		}
	}
	for i := range s.tasks {
		if s.tasks[i].Status == sdlc.TaskInProgress {
			s.tasks[i].Status = sdlc.TaskFailed
		}
	}
	count := 0
	for i := range s.items {
		if s.items[i].Status == sdlc.StatusInProgress {
			s.items[i].Status = sdlc.StatusBlocked
			s.items[i].Error = "服务重启，任务中断，可重试"
			count++
		}
	}
	return count, nil
}
