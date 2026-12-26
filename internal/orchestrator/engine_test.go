package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/sdlc"
)

type fakeResponse struct {
	output    string
	status    driver.RunStatus
	errText   string
	block     bool
	touchFile string
	content   string
}

type fakeDriver struct {
	mu        sync.Mutex
	responses []fakeResponse
	requests  []driver.Request
	call      int
}

func (d *fakeDriver) Name() string { return "qodercn" }
func (d *fakeDriver) Capabilities() driver.Capabilities {
	return driver.Capabilities{Streaming: true, Resume: true, ToolEvents: true, Sessions: true, Models: true}
}

func (d *fakeDriver) Run(ctx context.Context, req driver.Request) (<-chan driver.Event, error) {
	d.mu.Lock()
	idx := d.call
	d.call++
	d.requests = append(d.requests, req)
	resp := fakeResponse{output: `{"status":"blocked","summary":"no fake response"}`}
	if idx < len(d.responses) {
		resp = d.responses[idx]
	}
	d.mu.Unlock()

	ch := make(chan driver.Event, 12)
	go func() {
		defer close(ch)
		send := func(ev driver.Event) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if !send(driver.Event{Type: driver.EventRunStarted}) {
			return
		}
		sessionID := req.SessionID
		if sessionID == "" {
			sessionID = fmt.Sprintf("sess-%d", idx+1)
		}
		if !send(driver.Event{Type: driver.EventSession, SessionID: sessionID}) {
			return
		}
		if resp.block {
			<-ctx.Done()
			ch <- driver.Event{Type: driver.EventResult, Status: driver.RunCanceled, Error: "取消", SessionID: sessionID}
			ch <- driver.Event{Type: driver.EventRunFinished, Status: driver.RunCanceled, Error: context.Cause(ctx).Error(), SessionID: sessionID}
			return
		}
		if resp.touchFile != "" {
			path := filepath.Join(req.Cwd, resp.touchFile)
			if data, err := os.ReadFile(path); err == nil {
				_ = os.WriteFile(path, []byte(string(data)+"\n"+resp.content+"\n"), 0o644)
			} else {
				_ = os.WriteFile(path, []byte(resp.content+"\n"), 0o644)
			}
		}
		if resp.output != "" {
			if !send(driver.Event{Type: driver.EventText, Text: resp.output}) {
				return
			}
		}
		status := resp.status
		if status == "" {
			status = driver.RunCompleted
		}
		send(driver.Event{Type: driver.EventResult, Text: resp.output, Status: status, Error: resp.errText, SessionID: sessionID})
		send(driver.Event{Type: driver.EventRunFinished, Status: status, Error: resp.errText, SessionID: sessionID})
	}()
	return ch, nil
}

func (d *fakeDriver) Requests() []driver.Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]driver.Request(nil), d.requests...)
}

func newTestEngine(t *testing.T, store Store, responses ...fakeResponse) (*Engine, *fakeDriver) {
	t.Helper()
	fd := &fakeDriver{responses: responses}
	reg := driver.NewRegistry()
	if err := reg.Register(fd); err != nil {
		t.Fatalf("register fake driver: %v", err)
	}
	eng := New(store, reg)
	if _, err := eng.Init(context.Background()); err != nil {
		t.Fatalf("Init: %v", err)
	}
	return eng, fd
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "app.txt"), []byte("line one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.txt")
	run("commit", "-m", "init")
}

func detailOf(t *testing.T, eng *Engine, id string) WorkItemDetail {
	t.Helper()
	detail, err := eng.GetDetail(context.Background(), id)
	if err != nil {
		t.Fatalf("GetDetail: %v", err)
	}
	return detail
}

func TestBugfixWorkflowReviewLoopAndGateApproval(t *testing.T) {
	workspace := t.TempDir()
	initGitRepo(t, workspace)
	store := newFakeStore()
	eng, fd := newTestEngine(t, store,
		fakeResponse{output: `{"status":"pass","summary":"需求明确","acceptance_criteria":["登录不崩溃"],"scope":["登录流程"]}`},
		fakeResponse{output: `{"status":"pass","summary":"已修复空值问题","changes":["app.txt"],"verification":["go test ./..."]}`, touchFile: "app.txt", content: "fix v2"},
		fakeResponse{output: `{"status":"changes_requested","summary":"补充边界处理","findings":[{"severity":"warning","file":"app.txt","line":1,"message":"缺少空值检查"}]}`},
		fakeResponse{output: `{"status":"pass","summary":"补充边界处理完成","changes":["app.txt"]}`, touchFile: "app.txt", content: "fix v3"},
		fakeResponse{output: `{"status":"pass","summary":"审查通过","findings":[]}`},
		fakeResponse{output: `{"status":"pass","summary":"测试通过","checks":[{"name":"go test","passed":true,"command":"go test ./..."}]}`},
		fakeResponse{output: `{"status":"pass","summary":"准备发布","notes":["修复登录崩溃"],"checklist":["变更已核对"]}`},
	)

	item, err := eng.CreateWorkItem(context.Background(), CreateInput{
		Title: "修复登录崩溃", Description: "登录时遇到空值会崩溃", Workspace: workspace, Type: sdlc.TypeBugfix,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if item.Type != sdlc.TypeBugfix || item.WorkflowKey != "bugfix" || item.CurrentStage != sdlc.StageRequirement {
		t.Fatalf("unexpected created item: %+v", item)
	}
	if _, err := eng.Start(context.Background(), item.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}

	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return d.WorkItem.Status == sdlc.StatusWaitingApproval
	}, "waiting approval")

	detail := detailOf(t, eng, item.ID)
	wantStages := []sdlc.StageName{
		sdlc.StageRequirement, sdlc.StageImplementation, sdlc.StageReview,
		sdlc.StageImplementation, sdlc.StageReview, sdlc.StageTest, sdlc.StageRelease,
	}
	if len(detail.StageRuns) != len(wantStages) {
		t.Fatalf("stage runs = %d, want %d: %+v", len(detail.StageRuns), len(wantStages), detail.StageRuns)
	}
	implAttempts := []int{}
	reviewAttempts := []int{}
	for i, sr := range detail.StageRuns {
		if sr.Stage != wantStages[i] {
			t.Fatalf("stage run %d = %s, want %s", i, sr.Stage, wantStages[i])
		}
		if sr.Stage == sdlc.StageImplementation {
			implAttempts = append(implAttempts, sr.Attempt)
		}
		if sr.Stage == sdlc.StageReview {
			reviewAttempts = append(reviewAttempts, sr.Attempt)
		}
	}
	if fmt.Sprint(implAttempts) != "[1 2]" || fmt.Sprint(reviewAttempts) != "[1 2]" {
		t.Fatalf("attempts impl=%v review=%v", implAttempts, reviewAttempts)
	}

	if len(detail.Gates) != 1 || detail.Gates[0].Status != sdlc.GatePending {
		t.Fatalf("gates = %+v", detail.Gates)
	}
	if len(detail.Dispatches) != 7 {
		t.Fatalf("dispatches = %d, want 7", len(detail.Dispatches))
	}
	if len(detail.PromptVersions) != 7 {
		t.Fatalf("prompt versions = %d, want 7", len(detail.PromptVersions))
	}
	for _, pv := range detail.PromptVersions {
		if !strings.Contains(pv.Text, "<system_policy>") || !strings.Contains(pv.Text, "<output_contract>") {
			t.Fatalf("prompt snapshot missing sections: %s", pv.Text)
		}
		if pv.Layers == nil {
			t.Fatalf("prompt version missing layers")
		}
	}

	diffCount := 0
	rawCount := 0
	for _, art := range detail.Artifacts {
		if art.Kind == "git_diff" && strings.Contains(art.Content, "fix v3") {
			diffCount++
		}
		if art.Kind == "output_raw" {
			rawCount++
		}
	}
	if diffCount == 0 {
		t.Fatalf("expected git diff artifact with implementation change, got %+v", detail.Artifacts)
	}
	if rawCount != 7 {
		t.Fatalf("raw output artifacts = %d, want 7", rawCount)
	}

	reqs := fd.Requests()
	if len(reqs) != 7 {
		t.Fatalf("driver requests = %d, want 7", len(reqs))
	}
	if reqs[3].SessionID != "sess-2" {
		t.Fatalf("implementation retry session = %q, want sess-2", reqs[3].SessionID)
	}
	if reqs[4].SessionID != "sess-3" {
		t.Fatalf("review retry session = %q, want sess-3", reqs[4].SessionID)
	}
	if !strings.Contains(reqs[0].Prompt, "需求澄清") || !strings.Contains(reqs[0].Prompt, "登录时遇到空值会崩溃") {
		t.Fatalf("prompt missing stage/untrusted content:\n%s", reqs[0].Prompt)
	}
	if !strings.Contains(reqs[4].Prompt, "补充边界处理") {
		t.Fatalf("second review prompt should include prior implementation artifact:\n%s", reqs[4].Prompt)
	}
	if len(reqs[0].AllowedTools) == 0 {
		t.Fatalf("expected bot allowed tools in driver request")
	}

	gateID := detail.Gates[0].ID
	gate, err := eng.DecideGate(context.Background(), gateID, true, "核对无误", "tester")
	if err != nil {
		t.Fatalf("DecideGate: %v", err)
	}
	if gate.Status != sdlc.GateApproved {
		t.Fatalf("gate status = %s", gate.Status)
	}
	detail = detailOf(t, eng, item.ID)
	if detail.WorkItem.Status != sdlc.StatusDone || detail.WorkItem.CurrentStage != sdlc.StageDone {
		t.Fatalf("work item after approval = %+v", detail.WorkItem)
	}
	last := detail.StageRuns[len(detail.StageRuns)-1]
	if last.Status != sdlc.StageCompleted || last.Outcome != string(sdlc.OutcomePass) {
		t.Fatalf("release stage after approval = %+v", last)
	}
	foundDecision := false
	for _, msg := range detail.Inbox {
		if msg.Kind == "gate_decision" && strings.Contains(msg.Content, "发布审批通过") {
			foundDecision = true
		}
	}
	if !foundDecision {
		t.Fatalf("missing gate decision inbox message: %+v", detail.Inbox)
	}
}

func TestInvalidOutputBlocksAndRetry(t *testing.T) {
	workspace := t.TempDir()
	store := newFakeStore()
	eng, _ := newTestEngine(t, store,
		fakeResponse{output: "这不是 JSON 对象"},
		fakeResponse{output: `{"status":"pass","summary":"需求明确","acceptance_criteria":["a"]}`},
		fakeResponse{output: `{"status":"blocked","summary":"缺少信息"}`},
	)
	item, err := eng.CreateWorkItem(context.Background(), CreateInput{
		Title: "修复崩溃", Description: "描述", Workspace: workspace, Type: sdlc.TypeBugfix,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if _, err := eng.Start(context.Background(), item.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return d.WorkItem.Status == sdlc.StatusBlocked
	}, "blocked by invalid output")

	detail := detailOf(t, eng, item.ID)
	if !strings.Contains(detail.WorkItem.Error, "阶段输出不符合契约") {
		t.Fatalf("error = %q", detail.WorkItem.Error)
	}
	if detail.WorkItem.CurrentStage != sdlc.StageRequirement {
		t.Fatalf("current stage = %s", detail.WorkItem.CurrentStage)
	}
	if len(detail.StageRuns) != 1 || detail.StageRuns[0].Status != sdlc.StageFailed {
		t.Fatalf("stage runs = %+v", detail.StageRuns)
	}
	if detail.Dispatches[0].Status != sdlc.DispatchCompleted {
		t.Fatalf("dispatch status = %s, want completed with invalid output trace", detail.Dispatches[0].Status)
	}
	hasRaw := false
	for _, art := range detail.Artifacts {
		if art.Kind == "output_raw" && art.Content == "这不是 JSON 对象" {
			hasRaw = true
		}
	}
	if !hasRaw {
		t.Fatalf("raw output artifact missing: %+v", detail.Artifacts)
	}

	if _, err := eng.Retry(context.Background(), item.ID); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return d.WorkItem.Status == sdlc.StatusBlocked && d.WorkItem.CurrentStage == sdlc.StageImplementation
	}, "retry reaches implementation blocked")

	detail = detailOf(t, eng, item.ID)
	if len(detail.StageRuns) != 3 {
		t.Fatalf("stage runs after retry = %d: %+v", len(detail.StageRuns), detail.StageRuns)
	}
	if detail.StageRuns[1].Stage != sdlc.StageRequirement || detail.StageRuns[1].Attempt != 2 {
		t.Fatalf("retried requirement run = %+v", detail.StageRuns[1])
	}
	if detail.StageRuns[2].Stage != sdlc.StageImplementation || detail.StageRuns[2].Outcome != string(sdlc.OutcomeBlocked) {
		t.Fatalf("blocked implementation run = %+v", detail.StageRuns[2])
	}
	if !strings.Contains(detail.WorkItem.Error, "缺少信息") {
		t.Fatalf("blocked error = %q", detail.WorkItem.Error)
	}
}

func TestCancelStopsActiveDispatch(t *testing.T) {
	workspace := t.TempDir()
	store := newFakeStore()
	eng, _ := newTestEngine(t, store, fakeResponse{block: true})
	item, err := eng.CreateWorkItem(context.Background(), CreateInput{
		Title: "修复崩溃", Description: "描述", Workspace: workspace, Type: sdlc.TypeBugfix,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if _, err := eng.Start(context.Background(), item.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return len(d.Dispatches) == 1 && d.Dispatches[0].Status == sdlc.DispatchRunning
	}, "running dispatch")

	start := time.Now()
	canceled, err := eng.Cancel(context.Background(), item.ID)
	if err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("Cancel took too long: %v", time.Since(start))
	}
	if canceled.Status != sdlc.StatusCanceled {
		t.Fatalf("canceled status = %s", canceled.Status)
	}
	detail := detailOf(t, eng, item.ID)
	if detail.StageRuns[0].Status != sdlc.StageCanceled {
		t.Fatalf("stage run = %+v", detail.StageRuns[0])
	}
	if detail.Tasks[0].Status != sdlc.TaskCanceled {
		t.Fatalf("task = %+v", detail.Tasks[0])
	}
	if detail.Dispatches[0].Status != sdlc.DispatchCanceled {
		t.Fatalf("dispatch = %+v", detail.Dispatches[0])
	}
	if _, err := eng.Retry(context.Background(), item.ID); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("Retry canceled error = %v, want ErrInvalidState", err)
	}
}

func TestShutdownMarksInterruptedAndRestartCanRetry(t *testing.T) {
	workspace := t.TempDir()
	store := newFakeStore()
	eng, _ := newTestEngine(t, store, fakeResponse{block: true})
	item, err := eng.CreateWorkItem(context.Background(), CreateInput{
		Title: "修复崩溃", Description: "描述", Workspace: workspace, Type: sdlc.TypeBugfix,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if _, err := eng.Start(context.Background(), item.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return len(d.Dispatches) == 1 && d.Dispatches[0].Status == sdlc.DispatchRunning
	}, "running dispatch before shutdown")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := eng.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if _, err := eng.Retry(context.Background(), item.ID); !errors.Is(err, ErrClosed) {
		t.Fatalf("Retry on closed engine = %v, want ErrClosed", err)
	}
	detail := detailOf(t, eng, item.ID)
	if detail.WorkItem.Status != sdlc.StatusBlocked || !strings.Contains(detail.WorkItem.Error, "服务停止") {
		t.Fatalf("work item after shutdown = %+v", detail.WorkItem)
	}
	if detail.Dispatches[0].Status != sdlc.DispatchInterrupted {
		t.Fatalf("dispatch = %+v", detail.Dispatches[0])
	}
	if detail.StageRuns[0].Status != sdlc.StageInterrupted {
		t.Fatalf("stage run = %+v", detail.StageRuns[0])
	}
	if detail.Tasks[0].Status != sdlc.TaskFailed {
		t.Fatalf("task = %+v", detail.Tasks[0])
	}

	eng2, _ := newTestEngine(t, store,
		fakeResponse{output: `{"status":"pass","summary":"需求明确","acceptance_criteria":["a"]}`},
		fakeResponse{output: `{"status":"blocked","summary":"重试后继续"}`},
	)
	if _, err := eng2.Retry(context.Background(), item.ID); err != nil {
		t.Fatalf("Retry after restart: %v", err)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng2, item.ID)
		return d.WorkItem.Status == sdlc.StatusBlocked && d.WorkItem.CurrentStage == sdlc.StageImplementation
	}, "restart retry progresses")
	detail = detailOf(t, eng2, item.ID)
	if len(detail.StageRuns) != 3 {
		t.Fatalf("stage runs after restart retry = %d", len(detail.StageRuns))
	}
	if detail.StageRuns[1].Stage != sdlc.StageRequirement || detail.StageRuns[1].Attempt != 2 || detail.StageRuns[1].Status != sdlc.StageCompleted {
		t.Fatalf("new requirement run = %+v", detail.StageRuns[1])
	}
}

func TestReleaseGateRejectLoopsToImplementation(t *testing.T) {
	workspace := t.TempDir()
	store := newFakeStore()
	eng, _ := newTestEngine(t, store,
		fakeResponse{output: `{"status":"pass","summary":"需求明确","acceptance_criteria":["a"]}`},
		fakeResponse{output: `{"status":"pass","summary":"实现完成","changes":["app.txt"]}`},
		fakeResponse{output: `{"status":"pass","summary":"审查通过","findings":[]}`},
		fakeResponse{output: `{"status":"pass","summary":"测试通过","checks":[{"name":"go test","passed":true}]}`},
		fakeResponse{output: `{"status":"pass","summary":"首次发布说明","notes":["v1"],"checklist":["a"]}`},
		fakeResponse{output: `{"status":"pass","summary":"重新实现","changes":["app.txt"]}`},
		fakeResponse{output: `{"status":"pass","summary":"再次审查通过","findings":[]}`},
		fakeResponse{output: `{"status":"pass","summary":"再次测试通过","checks":[{"name":"go test","passed":true}]}`},
		fakeResponse{output: `{"status":"pass","summary":"修订发布说明","notes":["v2"],"checklist":["a","b"]}`},
	)
	item, err := eng.CreateWorkItem(context.Background(), CreateInput{
		Title: "修复崩溃", Description: "描述", Workspace: workspace, Type: sdlc.TypeBugfix,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if _, err := eng.Start(context.Background(), item.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return d.WorkItem.Status == sdlc.StatusWaitingApproval
	}, "first waiting approval")

	first := detailOf(t, eng, item.ID)
	gate, err := eng.DecideGate(context.Background(), first.Gates[0].ID, false, "缺少回滚说明", "reviewer")
	if err != nil {
		t.Fatalf("DecideGate reject: %v", err)
	}
	if gate.Status != sdlc.GateRejected || gate.DecisionNote != "缺少回滚说明" {
		t.Fatalf("gate = %+v", gate)
	}
	waitFor(t, func() bool {
		d := detailOf(t, eng, item.ID)
		return d.WorkItem.Status == sdlc.StatusWaitingApproval && len(d.Gates) == 2
	}, "second waiting approval")

	detail := detailOf(t, eng, item.ID)
	implAttempts := 0
	for _, sr := range detail.StageRuns {
		if sr.Stage == sdlc.StageImplementation {
			implAttempts++
		}
	}
	if implAttempts != 2 {
		t.Fatalf("implementation attempts = %d, want 2", implAttempts)
	}
	if detail.Gates[0].Status != sdlc.GateRejected {
		t.Fatalf("first gate = %+v", detail.Gates[0])
	}
	if detail.Gates[1].Status != sdlc.GatePending {
		t.Fatalf("second gate = %+v", detail.Gates[1])
	}
	hasRejectInbox := false
	for _, msg := range detail.Inbox {
		if msg.Kind == "gate_decision" && strings.Contains(msg.Content, "缺少回滚说明") {
			hasRejectInbox = true
		}
	}
	if !hasRejectInbox {
		t.Fatalf("missing rejection inbox: %+v", detail.Inbox)
	}

	if _, err := eng.DecideGate(context.Background(), detail.Gates[1].ID, true, "", "user"); err != nil {
		t.Fatalf("DecideGate approve: %v", err)
	}
	detail = detailOf(t, eng, item.ID)
	if detail.WorkItem.Status != sdlc.StatusDone {
		t.Fatalf("work item after second approve = %+v", detail.WorkItem)
	}
	// Old gate cannot be decided twice.
	if _, err := eng.DecideGate(context.Background(), detail.Gates[0].ID, true, "", "user"); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("double DecideGate error = %v, want ErrInvalidState", err)
	}
}

func TestCreateWorkItemValidatesWorkspaceAndClassifies(t *testing.T) {
	store := newFakeStore()
	eng, _ := newTestEngine(t, store)
	if _, err := eng.CreateWorkItem(context.Background(), CreateInput{Title: "x", Workspace: filepath.Join(t.TempDir(), "missing")}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing workspace error = %v", err)
	}
	if _, err := eng.CreateWorkItem(context.Background(), CreateInput{Title: "", Workspace: t.TempDir()}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing title error = %v", err)
	}
	item, err := eng.CreateWorkItem(context.Background(), CreateInput{
		Title: "新增导出功能", Description: "希望支持导出 markdown", Workspace: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("CreateWorkItem classify: %v", err)
	}
	if item.WorkflowKey != "feature" || item.Type != sdlc.TypeFeature {
		t.Fatalf("classified item = %+v", item)
	}
	if item.IntentConfidence <= 0 || item.IntentConfidence > 1 {
		t.Fatalf("confidence = %v", item.IntentConfidence)
	}
}

func TestEngineBotCRUDAndValidation(t *testing.T) {
	store := newFakeStore()
	eng, _ := newTestEngine(t, store)
	ctx := context.Background()

	created, err := eng.CreateBot(ctx, BotInput{
		Key:          " custom-reviewer ",
		Name:         " 自定义审查 ",
		Role:         sdlc.RoleReviewer,
		Description:  " 只查安全问题 ",
		SystemPrompt: " 输出 JSON ",
		AllowedTools: []string{" git ", "go test", "git", ""},
	})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if created.ID == "" || created.Key != "custom-reviewer" || created.Name != "自定义审查" {
		t.Fatalf("created = %+v", created)
	}
	if created.Role != sdlc.RoleReviewer || created.DriverProfileKey != "qodercn" || !created.Enabled {
		t.Fatalf("created defaults = %+v", created)
	}
	if len(created.AllowedTools) != 2 || created.AllowedTools[0] != "git" || created.AllowedTools[1] != "go test" {
		t.Fatalf("created tools = %+v", created.AllowedTools)
	}

	if _, err := eng.CreateBot(ctx, BotInput{Key: "custom-reviewer", Name: "dup", Role: sdlc.RoleReviewer}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate create err = %v, want ErrAlreadyExists", err)
	}

	for _, tc := range []BotInput{
		{Key: "", Name: "x", Role: sdlc.RoleDeveloper},
		{Key: "BadKey", Name: "x", Role: sdlc.RoleDeveloper},
		{Key: "-bad", Name: "x", Role: sdlc.RoleDeveloper},
		{Key: "ok-key", Name: " ", Role: sdlc.RoleDeveloper},
		{Key: "ok-key", Name: "x", Role: "unknown"},
		{Key: "ok-key", Name: "x", Role: sdlc.RoleDeveloper, DriverProfileKey: "missing-profile"},
	} {
		if _, err := eng.CreateBot(ctx, tc); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("CreateBot(%+v) err = %v, want ErrInvalidInput", tc, err)
		}
	}

	disabled := false
	updated, err := eng.UpdateBot(ctx, "custom-reviewer", BotInput{
		Name:         "改名审查",
		Description:  "只查安全问题",
		SystemPrompt: "输出 JSON",
		Enabled:      &disabled,
	})
	if err != nil {
		t.Fatalf("UpdateBot: %v", err)
	}
	if updated.Name != "改名审查" || updated.Enabled || updated.Role != sdlc.RoleReviewer || updated.Description != "只查安全问题" {
		t.Fatalf("updated = %+v", updated)
	}
	if len(updated.AllowedTools) != 2 {
		t.Fatalf("updated tools should be preserved, got %+v", updated.AllowedTools)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("CreatedAt changed: %v -> %v", created.CreatedAt, updated.CreatedAt)
	}

	updated, err = eng.UpdateBot(ctx, "custom-reviewer", BotInput{
		Name:             "改名审查",
		Role:             sdlc.RoleTester,
		AllowedTools:     []string{"go test"},
		DriverProfileKey: "qodercn",
	})
	if err != nil {
		t.Fatalf("UpdateBot second: %v", err)
	}
	if updated.Role != sdlc.RoleTester || updated.Enabled || len(updated.AllowedTools) != 1 {
		t.Fatalf("updated second = %+v", updated)
	}
	if _, err := eng.UpdateBot(ctx, "missing-key", BotInput{Name: "x", Role: sdlc.RoleTester}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing err = %v, want ErrNotFound", err)
	}

	if err := eng.DeleteBot(ctx, "developer"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("delete builtin err = %v, want ErrInvalidInput", err)
	}
	if err := eng.DeleteBot(ctx, "custom-reviewer"); err != nil {
		t.Fatalf("DeleteBot custom: %v", err)
	}
	if err := eng.DeleteBot(ctx, "custom-reviewer"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing err = %v, want ErrNotFound", err)
	}
}

func TestEngineResolveBotSkipsDisabled(t *testing.T) {
	store := newFakeStore()
	eng, _ := newTestEngine(t, store)
	ctx := context.Background()

	dev, err := eng.resolveBot(ctx, sdlc.RoleDeveloper)
	if err != nil || !dev.Enabled {
		t.Fatalf("resolveBot default = %+v, %v", dev, err)
	}
	disabled := false
	if _, err := eng.UpdateBot(ctx, dev.Key, BotInput{Name: dev.Name, Enabled: &disabled}); err != nil {
		t.Fatalf("disable developer: %v", err)
	}
	if _, err := eng.resolveBot(ctx, sdlc.RoleDeveloper); err == nil {
		t.Fatal("resolveBot should fail when all developer bots are disabled")
	}
	enabled := true
	if _, err := eng.UpdateBot(ctx, dev.Key, BotInput{Name: dev.Name, Enabled: &enabled}); err != nil {
		t.Fatalf("enable developer: %v", err)
	}
	got, err := eng.resolveBot(ctx, sdlc.RoleDeveloper)
	if err != nil || got.Key != dev.Key {
		t.Fatalf("resolveBot after enable = %+v, %v", got, err)
	}
}

func TestEngineSkillBindingsAndResolution(t *testing.T) {
	store := newFakeStore()
	eng, _ := newTestEngine(t, store)
	ctx := context.Background()

	skillDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: Audit\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store.skills = append(store.skills, sdlc.Skill{
		ID: "skill:audit", Key: "audit", Name: "Audit", Description: "安全审计", Path: skillDir,
	})

	skills, err := eng.Skills(ctx)
	if err != nil || len(skills) != 1 || skills[0].Key != "audit" {
		t.Fatalf("Skills = %+v, %v", skills, err)
	}

	if _, err := eng.CreateBot(ctx, BotInput{
		Key: "bad-skill", Name: "Bad", Role: sdlc.RoleReviewer, SkillKeys: []string{"missing"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected invalid skill error, got %v", err)
	}

	created, err := eng.CreateBot(ctx, BotInput{
		Key: "auditor", Name: "Auditor", Role: sdlc.RoleReviewer, SkillKeys: []string{" audit ", "audit", ""},
	})
	if err != nil {
		t.Fatalf("CreateBot: %v", err)
	}
	if len(created.SkillKeys) != 1 || created.SkillKeys[0] != "audit" {
		t.Fatalf("SkillKeys = %#v", created.SkillKeys)
	}

	updated, err := eng.UpdateBot(ctx, "auditor", BotInput{Name: "Auditor 2"})
	if err != nil {
		t.Fatalf("UpdateBot preserve: %v", err)
	}
	if len(updated.SkillKeys) != 1 || updated.SkillKeys[0] != "audit" {
		t.Fatalf("SkillKeys after preserve = %#v", updated.SkillKeys)
	}
	cleared, err := eng.UpdateBot(ctx, "auditor", BotInput{Name: "Auditor 2", SkillKeys: []string{}})
	if err != nil || len(cleared.SkillKeys) != 0 {
		t.Fatalf("cleared skills = %#v, %v", cleared.SkillKeys, err)
	}

	driverSkills, refs, err := eng.resolveBotSkills(ctx, []string{"audit"})
	if err != nil || len(driverSkills) != 1 || driverSkills[0].Dir != skillDir || len(refs) != 1 || refs[0].Description != "安全审计" {
		t.Fatalf("resolveBotSkills = %+v, %+v, %v", driverSkills, refs, err)
	}
	if _, _, err := eng.resolveBotSkills(ctx, []string{"missing"}); err == nil {
		t.Fatal("expected missing skill error")
	}

	store.skills[0].Path = ""
	if _, _, err := eng.resolveBotSkills(ctx, []string{"audit"}); err == nil {
		t.Fatal("expected empty path error")
	}
	store.skills[0].Path = t.TempDir()
	if _, _, err := eng.resolveBotSkills(ctx, []string{"audit"}); err == nil {
		t.Fatal("expected missing SKILL.md error")
	}
}

func TestEngineMCPCRUDAndResolution(t *testing.T) {
	store := newFakeStore()
	eng, _ := newTestEngine(t, store)
	ctx := context.Background()

	servers, err := eng.MCPServers(ctx)
	if err != nil || len(servers) != 0 {
		t.Fatalf("empty servers = %+v, %v", servers, err)
	}

	for name, in := range map[string]MCPInput{
		"invalid key":   {Key: " Bad Key"},
		"missing cmd":   {Key: "fs", Transport: "stdio"},
		"bad transport": {Key: "fs", Transport: "grpc", URL: "http://x"},
		"bad http url":  {Key: "web", Transport: "http", URL: "ftp://x"},
		"bad ws url":    {Key: "sock", Transport: "ws", URL: "https://x"},
		"empty env key": {Key: "fs", Command: "echo", Env: map[string]string{" ": "x"}},
		"empty hdr key": {Key: "fs", Command: "echo", Headers: map[string]string{" ": "x"}},
	} {
		if _, err := eng.CreateMCPServer(ctx, in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s error = %v, want ErrInvalidInput", name, err)
		}
	}
	if got := buildMCPServerForTest(t, MCPInput{Key: " fs ", Command: " npx ", Args: []string{" -y ", "", "pkg"}, Env: map[string]string{" TOKEN ": " secret "}, Headers: map[string]string{" X-Test ": " 1 "}}); got.Key != "fs" || got.Name != "fs" || got.Transport != "stdio" || got.Command != "npx" || !got.Enabled || len(got.Args) != 2 || got.Args[1] != "pkg" || got.Env["TOKEN"] != "secret" || got.Headers["X-Test"] != "1" {
		t.Fatalf("normalized server = %+v", got)
	}
	if got := buildMCPServerForTest(t, MCPInput{Key: "web", Transport: " SSE ", URL: " HTTPS://example/sse "}); got.Transport != "sse" || got.URL != "HTTPS://example/sse" {
		t.Fatalf("sse server = %+v", got)
	}
	if got := buildMCPServerForTest(t, MCPInput{Key: "sock", Transport: "ws", URL: "wss://example/ws"}); got.URL != "wss://example/ws" {
		t.Fatalf("ws server = %+v", got)
	}

	created, err := eng.CreateMCPServer(ctx, MCPInput{
		Key: "fs", Name: " 文件系统 ", Description: " 本地文件 ",
		Command: "npx", Args: []string{"-y", "server"}, Env: map[string]string{"A": "1"},
	})
	if err != nil {
		t.Fatalf("CreateMCPServer: %v", err)
	}
	if created.ID == "" || created.Key != "fs" || created.Name != "文件系统" || created.Description != "本地文件" || created.Transport != "stdio" || !created.Enabled || created.Env["A"] != "1" || created.CreatedAt.IsZero() {
		t.Fatalf("created = %+v", created)
	}
	if _, err := eng.CreateMCPServer(ctx, MCPInput{Key: "fs", Command: "echo"}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("duplicate error = %v", err)
	}

	disabled := false
	if _, err := eng.CreateMCPServer(ctx, MCPInput{Key: "remote", Transport: "http", URL: "https://mcp.example/api", Enabled: &disabled}); err != nil {
		t.Fatalf("Create remote: %v", err)
	}
	resolved, err := eng.resolveMCP(ctx)
	if err != nil || len(resolved) != 1 || resolved[0].Key != "fs" || len(resolved[0].Args) != 2 || resolved[0].Env["A"] != "1" {
		t.Fatalf("resolveMCP = %+v, %v", resolved, err)
	}
	resolved[0].Args[0] = "changed"
	resolved[0].Env["A"] = "changed"
	again, _ := eng.resolveMCP(ctx)
	if again[0].Args[0] != "-y" || again[0].Env["A"] != "1" {
		t.Fatalf("resolveMCP aliased stored data: %+v", again[0])
	}

	updated, err := eng.UpdateMCPServer(ctx, " fs ", MCPInput{Key: "ignored", Name: "新名字", Command: "node", Headers: map[string]string{"H": "v"}})
	if err != nil {
		t.Fatalf("UpdateMCPServer: %v", err)
	}
	if updated.Key != "fs" || updated.Name != "新名字" || updated.Command != "node" || !updated.Enabled || updated.Headers["H"] != "v" || updated.ID != created.ID || !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Fatalf("updated = %+v", updated)
	}
	if _, err := eng.UpdateMCPServer(ctx, "fs", MCPInput{Key: "fs", Command: "node", Enabled: &disabled}); err != nil {
		t.Fatalf("disable fs: %v", err)
	}
	enabled := true
	if _, err := eng.UpdateMCPServer(ctx, "remote", MCPInput{Key: "remote", Transport: "sse", URL: "https://mcp.example/sse", Enabled: &enabled}); err != nil {
		t.Fatalf("enable remote: %v", err)
	}
	resolved, _ = eng.resolveMCP(ctx)
	if len(resolved) != 1 || resolved[0].Key != "remote" || resolved[0].URL != "https://mcp.example/sse" {
		t.Fatalf("resolve after toggle = %+v", resolved)
	}
	if _, err := eng.UpdateMCPServer(ctx, "", MCPInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("update empty key error = %v", err)
	}
	if _, err := eng.UpdateMCPServer(ctx, "missing", MCPInput{Command: "echo"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing error = %v", err)
	}
	if err := eng.DeleteMCPServer(ctx, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("delete empty key error = %v", err)
	}
	if err := eng.DeleteMCPServer(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing error = %v", err)
	}
	if err := eng.DeleteMCPServer(ctx, "fs"); err != nil {
		t.Fatalf("DeleteMCPServer: %v", err)
	}
	if _, err := eng.UpdateMCPServer(ctx, "fs", MCPInput{Command: "echo"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update deleted error = %v", err)
	}
}

func buildMCPServerForTest(t *testing.T, in MCPInput) sdlc.MCPServer {
	t.Helper()
	server, err := buildMCPServer(in, nil)
	if err != nil {
		t.Fatalf("buildMCPServer(%+v): %v", in, err)
	}
	return server
}
