package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/sdlc"
)

func TestSDLCStoreRoundTrip(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}
	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	botKey := "test-bot-" + suffix
	profileKey := "test-profile-" + suffix
	workflowKey := "test-wf-" + suffix
	workflow := sdlc.Workflow{
		Key: workflowKey, Name: "测试流程", Description: "roundtrip", Type: sdlc.TypeBugfix, Version: 1, Start: sdlc.StageRequirement,
		Stages: []sdlc.StageDefinition{{
			Stage: sdlc.StageRequirement, Name: "需求", Instructions: "do it", Role: sdlc.RoleCoordinator,
			TaskTitle: "需求分析", Transitions: map[sdlc.StageOutcome]sdlc.StageName{sdlc.OutcomePass: sdlc.StageDone},
		}},
	}
	seedBot := sdlc.Bot{
		Key: botKey, Name: "测试 Bot", Role: sdlc.RoleCoordinator, Description: "bot",
		SystemPrompt: "prompt", DriverProfileKey: profileKey, AllowedTools: []string{"Read", "Bash"}, Enabled: true,
	}
	seedProfile := sdlc.DriverProfile{
		Key: profileKey, Name: "测试 Profile", Driver: "qodercn", Model: "m1",
		PermissionMode: "accept_edits", TimeoutSeconds: 60,
	}
	if err := s.EnsureSDLCSeeds(ctx, []sdlc.Bot{seedBot}, seedProfile, []sdlc.Workflow{workflow}); err != nil {
		t.Fatalf("EnsureSDLCSeeds: %v", err)
	}
	// Re-seeding must be idempotent and must not duplicate keys.
	if err := s.EnsureSDLCSeeds(ctx, []sdlc.Bot{seedBot}, seedProfile, []sdlc.Workflow{workflow}); err != nil {
		t.Fatalf("EnsureSDLCSeeds second: %v", err)
	}
	bots, err := s.SDLCBots(ctx)
	if err != nil {
		t.Fatalf("SDLCBots: %v", err)
	}
	var bot sdlc.Bot
	for _, b := range bots {
		if b.Key == botKey {
			bot = b
		}
	}
	if bot.ID == "" || bot.Role != sdlc.RoleCoordinator || len(bot.AllowedTools) != 2 || !bot.Enabled {
		t.Fatalf("seed bot = %+v", bot)
	}
	customKey := "custom-bot-" + suffix
	custom, err := s.CreateBot(ctx, sdlc.Bot{
		Key: customKey, Name: "自定义 Bot", Role: sdlc.RoleReviewer, Description: "custom",
		SystemPrompt: "review", DriverProfileKey: profileKey, AllowedTools: []string{"Read"}, Enabled: true,
	})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if custom.ID == "" || custom.CreatedAt.IsZero() || len(custom.AllowedTools) != 1 {
		t.Fatalf("created bot = %+v", custom)
	}
	if _, err := s.CreateBot(ctx, sdlc.Bot{Key: customKey, Name: "dup", Role: sdlc.RoleReviewer}); !errors.Is(err, ErrSDLCExists) {
		t.Fatalf("duplicate CreateBot err = %v, want ErrSDLCExists", err)
	}
	custom.Name = "改名 Bot"
	custom.AllowedTools = []string{"Read", "Bash"}
	custom.Enabled = false
	updatedBot, err := s.UpdateBot(ctx, custom)
	if err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}
	if updatedBot.Name != "改名 Bot" || updatedBot.Enabled || len(updatedBot.AllowedTools) != 2 || !updatedBot.CreatedAt.Equal(custom.CreatedAt) {
		t.Fatalf("updated bot = %+v", updatedBot)
	}
	loadedBot, err := s.SDLCBot(ctx, customKey)
	if err != nil || loadedBot.Name != "改名 Bot" || len(loadedBot.AllowedTools) != 2 {
		t.Fatalf("SDLCBot = %+v, %v", loadedBot, err)
	}
	if err := s.DeleteBot(ctx, customKey); err != nil {
		t.Fatalf("DeleteBot: %v", err)
	}
	if _, err := s.SDLCBot(ctx, customKey); !errors.Is(err, ErrSDLCNotFound) {
		t.Fatalf("SDLCBot after delete err = %v, want ErrSDLCNotFound", err)
	}
	if _, err := s.UpdateBot(ctx, custom); !errors.Is(err, ErrSDLCNotFound) {
		t.Fatalf("UpdateBot missing err = %v, want ErrSDLCNotFound", err)
	}
	profile, err := s.SDLCDriverProfile(ctx, profileKey)
	if err != nil {
		t.Fatalf("SDLCDriverProfile: %v", err)
	}
	if profile.Driver != "qodercn" || profile.Model != "m1" || profile.PermissionMode != "accept_edits" || profile.TimeoutSeconds != 60 {
		t.Fatalf("profile = %+v", profile)
	}
	profiles, err := s.SDLCDriverProfiles(ctx)
	if err != nil || len(profiles) == 0 {
		t.Fatalf("SDLCDriverProfiles = %v, %v", profiles, err)
	}
	templates, err := s.SDLCWorkflowTemplates(ctx)
	if err != nil {
		t.Fatalf("SDLCWorkflowTemplates: %v", err)
	}
	foundWorkflow := false
	for _, tmpl := range templates {
		if tmpl.Key == workflowKey {
			foundWorkflow = true
			if tmpl.Workflow.Start != sdlc.StageRequirement || len(tmpl.Workflow.Stages) != 1 {
				t.Fatalf("workflow template = %+v", tmpl)
			}
		}
	}
	if !foundWorkflow {
		t.Fatalf("workflow %s not seeded", workflowKey)
	}

	item, err := s.CreateWorkItem(ctx, sdlc.WorkItem{
		Title: "修复存储往返", Description: "roundtrip", Type: sdlc.TypeBugfix,
		WorkflowKey: workflowKey, Workspace: "/tmp/work", Status: sdlc.StatusOpen,
		CurrentStage: sdlc.StageRequirement, Intent: workflowKey, IntentConfidence: 0.9,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if item.ID == "" || item.CreatedAt.IsZero() {
		t.Fatalf("created item = %+v", item)
	}
	loaded, err := s.SDLCWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatalf("SDLCWorkItem: %v", err)
	}
	if loaded.Title != item.Title || loaded.Workspace != "/tmp/work" || loaded.IntentConfidence != 0.9 {
		t.Fatalf("loaded item = %+v", loaded)
	}
	loaded.Status = sdlc.StatusInProgress
	loaded.CurrentStage = sdlc.StageImplementation
	loaded.Summary = "进行中"
	loaded.Error = ""
	updated, err := s.UpdateWorkItem(ctx, loaded)
	if err != nil {
		t.Fatalf("UpdateWorkItem: %v", err)
	}
	if updated.Status != sdlc.StatusInProgress || updated.CurrentStage != sdlc.StageImplementation || updated.Summary != "进行中" {
		t.Fatalf("updated item = %+v", updated)
	}
	items, err := s.SDLCWorkItems(ctx)
	if err != nil || len(items) == 0 {
		t.Fatalf("SDLCWorkItems = %d, %v", len(items), err)
	}
	if _, err := s.SDLCWorkItem(ctx, "work_item:missing-"+suffix); err == nil {
		t.Fatalf("SDLCWorkItem missing should error")
	}

	now := time.Now().UTC()
	run, err := s.CreateStageRun(ctx, sdlc.StageRun{
		WorkItemID: item.ID, Stage: sdlc.StageRequirement, Attempt: 1, Role: sdlc.RoleCoordinator,
		Status: sdlc.StageRunning, StartedAt: &now,
	})
	if err != nil {
		t.Fatalf("CreateStageRun: %v", err)
	}
	output := map[string]any{"status": "pass", "summary": "完成", "nested": map[string]any{"n": 2}}
	run.Status = sdlc.StageCompleted
	run.Outcome = string(sdlc.OutcomePass)
	run.Summary = "完成"
	run.Output = output
	run.CompletedAt = &now
	run, err = s.UpdateStageRun(ctx, run)
	if err != nil {
		t.Fatalf("UpdateStageRun: %v", err)
	}
	if run.Output["summary"] != "完成" {
		t.Fatalf("stage run output = %+v", run.Output)
	}
	runs, err := s.SDLCStageRuns(ctx, item.ID)
	if err != nil || len(runs) != 1 || runs[0].Stage != sdlc.StageRequirement || runs[0].Outcome != string(sdlc.OutcomePass) {
		t.Fatalf("SDLCStageRuns = %+v, %v", runs, err)
	}

	task, err := s.CreateTask(ctx, sdlc.Task{
		WorkItemID: item.ID, StageRunID: run.ID, Title: "需求分析", Role: sdlc.RoleCoordinator, Status: sdlc.TaskPending,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	task.Status = sdlc.TaskDone
	task.Summary = "完成"
	if task, err = s.UpdateTask(ctx, task); err != nil || task.Status != sdlc.TaskDone {
		t.Fatalf("UpdateTask = %+v, %v", task, err)
	}
	tasks, err := s.SDLCTasks(ctx, item.ID)
	if err != nil || len(tasks) != 1 || tasks[0].Title != "需求分析" {
		t.Fatalf("SDLCTasks = %+v, %v", tasks, err)
	}

	gate, err := s.CreateGate(ctx, sdlc.Gate{
		WorkItemID: item.ID, StageRunID: run.ID, Stage: sdlc.StageRelease,
		Title: "确认发布", Description: "请核对", Status: sdlc.GatePending,
	})
	if err != nil {
		t.Fatalf("CreateGate: %v", err)
	}
	gate.Status = sdlc.GateApproved
	gate.DecisionNote = "ok"
	gate.DecidedBy = "tester"
	gate.DecidedAt = &now
	if gate, err = s.UpdateGate(ctx, gate); err != nil || gate.Status != sdlc.GateApproved || gate.DecidedAt == nil {
		t.Fatalf("UpdateGate = %+v, %v", gate, err)
	}
	if loadedGate, gerr := s.SDLCGate(ctx, gate.ID); gerr != nil || loadedGate.DecisionNote != "ok" {
		t.Fatalf("SDLCGate = %+v, %v", loadedGate, gerr)
	}
	gates, err := s.SDLCGates(ctx, item.ID)
	if err != nil || len(gates) != 1 {
		t.Fatalf("SDLCGates = %+v, %v", gates, err)
	}

	artifact, err := s.CreateArtifact(ctx, sdlc.Artifact{
		WorkItemID: item.ID, StageRunID: run.ID, Kind: "stage_output", Name: "需求",
		Content: "完成", Data: output,
	})
	if err != nil {
		t.Fatalf("CreateArtifact: %v", err)
	}
	if artifact.Data["status"] != "pass" {
		t.Fatalf("artifact = %+v", artifact)
	}
	arts, err := s.SDLCArtifacts(ctx, item.ID)
	if err != nil || len(arts) != 1 {
		t.Fatalf("SDLCArtifacts = %+v, %v", arts, err)
	}

	pv1, err := s.SavePromptVersion(ctx, "sdlc/"+workflowKey+"/requirement", "需求模板", "desc", sdlc.PromptVersion{
		Hash: "hash-1-" + suffix, Text: "prompt text 1", Layers: map[string]any{"system_policy": "p", "task_contract": map[string]any{"a": 1}},
	})
	if err != nil {
		t.Fatalf("SavePromptVersion: %v", err)
	}
	if pv1.Version != 1 || pv1.ID == "" || pv1.Layers["system_policy"] != "p" {
		t.Fatalf("pv1 = %+v", pv1)
	}
	same, err := s.SavePromptVersion(ctx, "sdlc/"+workflowKey+"/requirement", "需求模板", "desc", sdlc.PromptVersion{
		Hash: "hash-1-" + suffix, Text: "prompt text 1",
	})
	if err != nil || same.ID != pv1.ID || same.Version != 1 {
		t.Fatalf("same hash = %+v, %v (want %s)", same, err, pv1.ID)
	}
	pv2, err := s.SavePromptVersion(ctx, "sdlc/"+workflowKey+"/requirement", "需求模板", "desc", sdlc.PromptVersion{
		Hash: "hash-2-" + suffix, Text: "prompt text 2",
	})
	if err != nil || pv2.Version != 2 {
		t.Fatalf("pv2 = %+v, %v", pv2, err)
	}
	versions, err := s.SDLCPromptVersions(ctx, "sdlc/"+workflowKey+"/requirement")
	if err != nil || len(versions) != 2 || versions[0].Version != 2 {
		t.Fatalf("SDLCPromptVersions = %+v, %v", versions, err)
	}
	loadedPV, err := s.SDLCPromptVersion(ctx, pv1.ID)
	if err != nil || loadedPV.Text != "prompt text 1" {
		t.Fatalf("SDLCPromptVersion = %+v, %v", loadedPV, err)
	}

	dispatch, err := s.CreateDispatch(ctx, sdlc.Dispatch{
		WorkItemID: item.ID, StageRunID: run.ID, TaskID: task.ID, BotID: bot.ID,
		BotKey: bot.Key, BotRole: bot.Role, DriverKey: "qodercn", WorkflowKey: workflowKey,
		Stage: sdlc.StageRequirement, Status: sdlc.DispatchRunning, SessionID: "sess-1",
		Model: "m1", PermissionMode: "accept_edits", Cwd: "/tmp/work",
		PromptVersionID: pv1.ID, PromptHash: pv1.Hash, PromptText: "full prompt",
	})
	if err != nil {
		t.Fatalf("CreateDispatch: %v", err)
	}
	if dispatch.TaskID != task.ID || dispatch.BotID != bot.ID || dispatch.PromptVersionID != pv1.ID || dispatch.PromptText != "full prompt" {
		t.Fatalf("dispatch = %+v", dispatch)
	}
	dispatch.Status = sdlc.DispatchCompleted
	dispatch.SessionID = "sess-2"
	dispatch.Error = ""
	dispatch.Usage = map[string]any{"input_tokens": 10}
	dispatch.CompletedAt = &now
	dispatch, err = s.UpdateDispatch(ctx, dispatch)
	if err != nil || dispatch.Status != sdlc.DispatchCompleted || dispatch.SessionID != "sess-2" {
		t.Fatalf("UpdateDispatch = %+v, %v", dispatch, err)
	}
	if fmt.Sprint(dispatch.Usage["input_tokens"]) != "10" {
		t.Fatalf("dispatch usage = %+v", dispatch.Usage)
	}
	loadedDispatch, err := s.SDLCDispatch(ctx, dispatch.ID)
	if err != nil || loadedDispatch.PromptVersionID != pv1.ID || loadedDispatch.PromptText != "full prompt" {
		t.Fatalf("SDLCDispatch = %+v, %v", loadedDispatch, err)
	}
	dispatches, err := s.SDLCDispatches(ctx, item.ID)
	if err != nil || len(dispatches) != 1 {
		t.Fatalf("SDLCDispatches = %+v, %v", dispatches, err)
	}

	e1, err := s.AppendDispatchEvent(ctx, sdlc.DispatchEvent{
		DispatchID: dispatch.ID, WorkItemID: item.ID, Type: "text", Payload: json.RawMessage(`{"text":"hi"}`),
	})
	if err != nil || e1.Seq != 1 {
		t.Fatalf("AppendDispatchEvent 1 = %+v, %v", e1, err)
	}
	e2, err := s.AppendDispatchEvent(ctx, sdlc.DispatchEvent{
		DispatchID: dispatch.ID, WorkItemID: item.ID, Type: "result", Payload: json.RawMessage(`{"status":"completed"}`),
	})
	if err != nil || e2.Seq != 2 {
		t.Fatalf("AppendDispatchEvent 2 = %+v, %v", e2, err)
	}
	events, err := s.SDLCDispatchEvents(ctx, dispatch.ID)
	if err != nil || len(events) != 2 || events[0].Seq != 1 || events[1].Type != "result" {
		t.Fatalf("SDLCDispatchEvents = %+v, %v", events, err)
	}
	var eventPayload map[string]any
	if err := json.Unmarshal(events[0].Payload, &eventPayload); err != nil || eventPayload["text"] != "hi" {
		t.Fatalf("event payload = %s, %v", events[0].Payload, err)
	}

	msg, err := s.CreateInboxMessage(ctx, sdlc.InboxMessage{
		WorkItemID: item.ID, From: "human", To: "developer", Kind: "note",
		Content: "请补充测试", Data: map[string]any{"gate_id": "g1"},
	})
	if err != nil || msg.From != "human" || msg.To != "developer" || msg.Data["gate_id"] != "g1" {
		t.Fatalf("CreateInboxMessage = %+v, %v", msg, err)
	}
	inbox, err := s.SDLCInboxMessages(ctx, item.ID)
	if err != nil || len(inbox) != 1 || inbox[0].Content != "请补充测试" {
		t.Fatalf("SDLCInboxMessages = %+v, %v", inbox, err)
	}

	// Recovery marks another running work item interrupted and retryable.
	recoverItem, err := s.CreateWorkItem(ctx, sdlc.WorkItem{
		Title: "中断恢复", Type: sdlc.TypeBugfix, WorkflowKey: workflowKey, Workspace: "/tmp/work",
		Status: sdlc.StatusInProgress, CurrentStage: sdlc.StageRequirement,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem recover: %v", err)
	}
	recoverRun, err := s.CreateStageRun(ctx, sdlc.StageRun{
		WorkItemID: recoverItem.ID, Stage: sdlc.StageRequirement, Attempt: 1,
		Role: sdlc.RoleCoordinator, Status: sdlc.StageRunning,
	})
	if err != nil {
		t.Fatalf("CreateStageRun recover: %v", err)
	}
	recoverTask, err := s.CreateTask(ctx, sdlc.Task{
		WorkItemID: recoverItem.ID, StageRunID: recoverRun.ID, Title: "需求分析",
		Role: sdlc.RoleCoordinator, Status: sdlc.TaskInProgress,
	})
	if err != nil {
		t.Fatalf("CreateTask recover: %v", err)
	}
	recoverDispatch, err := s.CreateDispatch(ctx, sdlc.Dispatch{
		WorkItemID: recoverItem.ID, StageRunID: recoverRun.ID, TaskID: recoverTask.ID,
		BotKey: botKey, BotRole: bot.Role, DriverKey: "qodercn", WorkflowKey: workflowKey,
		Stage: sdlc.StageRequirement, Status: sdlc.DispatchRunning,
	})
	if err != nil {
		t.Fatalf("CreateDispatch recover: %v", err)
	}
	if _, err := s.RecoverInterruptedSDLC(ctx); err != nil {
		t.Fatalf("RecoverInterruptedSDLC: %v", err)
	}
	recoveredItem, err := s.SDLCWorkItem(ctx, recoverItem.ID)
	if err != nil || recoveredItem.Status != sdlc.StatusBlocked || recoveredItem.Error == "" {
		t.Fatalf("recovered item = %+v, %v", recoveredItem, err)
	}
	recoveredRun, err := s.SDLCStageRun(ctx, recoverRun.ID)
	if err != nil || recoveredRun.Status != sdlc.StageInterrupted {
		t.Fatalf("recovered run = %+v, %v", recoveredRun, err)
	}
	recoveredTask, err := s.SDLCTask(ctx, recoverTask.ID)
	if err != nil || recoveredTask.Status != sdlc.TaskFailed {
		t.Fatalf("recovered task = %+v, %v", recoveredTask, err)
	}
	recoveredDispatch, err := s.SDLCDispatch(ctx, recoverDispatch.ID)
	if err != nil || recoveredDispatch.Status != sdlc.DispatchInterrupted {
		t.Fatalf("recovered dispatch = %+v, %v", recoveredDispatch, err)
	}
	recoverEvents, err := s.SDLCDispatchEvents(ctx, recoverDispatch.ID)
	if err != nil || len(recoverEvents) != 1 || recoverEvents[0].Type != "error" {
		t.Fatalf("recover events = %+v, %v", recoverEvents, err)
	}
}

func TestEnsureBuiltinRepoRegistrations(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}
	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if err := s.EnsureBuiltinRepoMCPServer(ctx, "/abs/silphium"); err != nil {
		t.Fatalf("EnsureBuiltinRepoMCPServer: %v", err)
	}
	// Second call is a no-op and preserves the existing row.
	if err := s.EnsureBuiltinRepoMCPServer(ctx, "/other/path"); err != nil {
		t.Fatalf("EnsureBuiltinRepoMCPServer second: %v", err)
	}
	servers, err := s.MCPServers(ctx)
	if err != nil {
		t.Fatalf("MCPServers: %v", err)
	}
	found := false
	for _, sv := range servers {
		if sv.Key == "silphium-repo" {
			found = true
			if sv.Name != "Silphium Repo Map" || sv.Transport != "stdio" || sv.Command != "/abs/silphium" ||
				len(sv.Args) != 2 || sv.Args[0] != "mcp" || sv.Args[1] != "repo" || !sv.Enabled {
				t.Errorf("silphium-repo row = %+v", sv)
			}
		}
	}
	if !found {
		t.Fatalf("silphium-repo MCP server row missing")
	}
	if err := s.EnsureBuiltinRepoSkill(ctx, "/skills/silphium-repo"); err != nil {
		t.Fatalf("EnsureBuiltinRepoSkill: %v", err)
	}
	if err := s.EnsureBuiltinRepoSkill(ctx, "/skills/other"); err != nil {
		t.Fatalf("EnsureBuiltinRepoSkill second: %v", err)
	}
	sk, err := s.SDLCSkill(ctx, "silphium-repo")
	if err != nil {
		t.Fatalf("SDLCSkill: %v", err)
	}
	if sk.Name != "Silphium Repo Map" || sk.Path != "/skills/silphium-repo" {
		t.Errorf("silphium-repo skill row = %+v", sk)
	}
}

func TestEnsureBuiltinDBRegistrations(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}
	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	if err := s.EnsureBuiltinDBMCPServer(ctx, "/abs/silphium"); err != nil {
		t.Fatalf("EnsureBuiltinDBMCPServer: %v", err)
	}
	// Second call is a no-op and preserves the existing row.
	if err := s.EnsureBuiltinDBMCPServer(ctx, "/other/path"); err != nil {
		t.Fatalf("EnsureBuiltinDBMCPServer second: %v", err)
	}
	servers, err := s.MCPServers(ctx)
	if err != nil {
		t.Fatalf("MCPServers: %v", err)
	}
	found := false
	for _, sv := range servers {
		if sv.Key == "silphium-db" {
			found = true
			if sv.Name != "Silphium DB" || sv.Transport != "stdio" || sv.Command != "/abs/silphium" ||
				len(sv.Args) != 2 || sv.Args[0] != "mcp" || sv.Args[1] != "db" || !sv.Enabled {
				t.Errorf("silphium-db row = %+v", sv)
			}
		}
	}
	if !found {
		t.Fatalf("silphium-db MCP server row missing")
	}
	if err := s.EnsureBuiltinDBSkill(ctx, "/skills/silphium-db"); err != nil {
		t.Fatalf("EnsureBuiltinDBSkill: %v", err)
	}
	if err := s.EnsureBuiltinDBSkill(ctx, "/skills/other"); err != nil {
		t.Fatalf("EnsureBuiltinDBSkill second: %v", err)
	}
	sk, err := s.SDLCSkill(ctx, "silphium-db")
	if err != nil {
		t.Fatalf("SDLCSkill: %v", err)
	}
	if sk.Name != "Silphium DB" || sk.Path != "/skills/silphium-db" {
		t.Errorf("silphium-db skill row = %+v", sk)
	}
}
