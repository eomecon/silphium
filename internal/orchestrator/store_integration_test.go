package orchestrator

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/store"
)

// TestEngineWithRealStore runs the full bugfix lifecycle through the real
// SurrealDB store with a fake driver. Gated like other store integration tests.
func TestEngineWithRealStore(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint: endpoint, Username: envOrTest("SILPHIUM_TEST_USER", "root"),
		Password: envOrTest("SILPHIUM_TEST_PASS", "root"), Namespace: "silphium_test", Database: "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := db.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	workspace := t.TempDir()
	initGitRepo(t, workspace)
	fd := &fakeDriver{responses: []fakeResponse{
		{output: `{"status":"pass","summary":"需求明确","acceptance_criteria":["登录不崩溃"]}`},
		{output: `{"status":"pass","summary":"实现修复","changes":["app.txt"]}`, touchFile: "app.txt", content: "real store fix"},
		{output: `{"status":"pass","summary":"审查通过","findings":[]}`},
		{output: `{"status":"pass","summary":"测试通过","checks":[{"name":"go test","passed":true}]}`},
		{output: `{"status":"pass","summary":"准备发布","notes":["修复"],"checklist":["已核对"]}`},
	}}
	reg := driver.NewRegistry()
	if err := reg.Register(fd); err != nil {
		t.Fatalf("Register: %v", err)
	}
	eng := New(db, reg)
	if _, err := eng.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = eng.Shutdown(sctx)
	}()

	item, err := eng.CreateWorkItem(ctx, CreateInput{
		Title: "真实存储流程", Description: "修复登录崩溃", Workspace: workspace, Type: sdlc.TypeBugfix,
	})
	if err != nil {
		t.Fatalf("CreateWorkItem: %v", err)
	}
	if _, err := eng.Start(ctx, item.ID); err != nil {
		t.Fatalf("Start: %v", err)
	}
	waitFor(t, func() bool {
		detail, derr := eng.GetDetail(ctx, item.ID)
		return derr == nil && detail.WorkItem.Status == sdlc.StatusWaitingApproval
	}, "waiting approval (real store)")
	detail, err := eng.GetDetail(ctx, item.ID)
	if err != nil {
		t.Fatalf("GetDetail: %v", err)
	}
	if len(detail.Gates) != 1 || detail.Gates[0].Status != sdlc.GatePending {
		t.Fatalf("gates = %+v", detail.Gates)
	}
	if len(detail.PromptVersions) != 5 {
		t.Fatalf("prompt versions = %d, want 5", len(detail.PromptVersions))
	}
	hasDiff := false
	for _, art := range detail.Artifacts {
		if art.Kind == "git_diff" && len(art.Content) > 0 {
			hasDiff = true
		}
	}
	if !hasDiff {
		t.Fatalf("missing git diff artifact: %+v", detail.Artifacts)
	}
	events, err := eng.DispatchEvents(ctx, detail.Dispatches[0].ID)
	if err != nil || len(events) == 0 {
		t.Fatalf("DispatchEvents = %d, %v", len(events), err)
	}
	for i, ev := range events {
		if ev.Seq != i+1 {
			t.Fatalf("event %d seq = %d", i, ev.Seq)
		}
	}
	if _, err := eng.DecideGate(ctx, detail.Gates[0].ID, true, "可以发布", "tester"); err != nil {
		t.Fatalf("DecideGate: %v", err)
	}
	detail, err = eng.GetDetail(ctx, item.ID)
	if err != nil || detail.WorkItem.Status != sdlc.StatusDone {
		t.Fatalf("final item = %+v, %v", detail.WorkItem, err)
	}
}

func envOrTest(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
