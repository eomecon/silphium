package ops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/store"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

const (
	opsTestNamespace = "silphium_ops_test"
	opsTestDatabase  = "main"
)

type opsTestEnv struct {
	ops    *Store
	db     *store.Store
	ctx    context.Context
	prefix string
}

func openOpsTestEnv(t *testing.T) *opsTestEnv {
	t.Helper()
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过 ops 集成测试（需要真库）")
	}
	ctx := context.Background()
	db, err := store.Open(ctx, store.Config{
		Endpoint:  endpoint,
		Username:  envOr("SILPHIUM_TEST_USER", "root"),
		Password:  envOr("SILPHIUM_TEST_PASS", "root"),
		Namespace: opsTestNamespace,
		Database:  opsTestDatabase,
	})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })

	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("读取迁移失败: %v", err)
	}
	for _, m := range migrations {
		if err := applyOpsTestSQL(ctx, db, m.SQL); err != nil {
			t.Fatalf("应用迁移 %s 失败: %v", m.Name, err)
		}
	}

	env := &opsTestEnv{
		ops:    NewStore(db),
		db:     db,
		ctx:    ctx,
		prefix: fmt.Sprintf("ops_test_%d_", time.Now().UnixNano()),
	}
	if err := wipeOpsTestTables(ctx, db); err != nil {
		t.Fatalf("清理 ops 测试表失败: %v", err)
	}
	t.Cleanup(func() {
		if err := wipeOpsTestTables(context.Background(), db); err != nil {
			t.Logf("清理 ops 测试表失败: %v", err)
		}
	})
	return env
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func applyOpsTestSQL(ctx context.Context, db *store.Store, src string) error {
	for i, stmt := range store.SplitStatements(src) {
		upper := strings.ToUpper(strings.TrimSpace(stmt))
		if strings.HasPrefix(upper, "USE ") {
			continue
		}
		qs := []surrealdb.QueryStmt{{SQL: stmt}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			return fmt.Errorf("第 %d 条语句失败: %w", i+1, err)
		}
		if len(qs) == 0 {
			continue
		}
		if qs[0].Result.Status != "OK" {
			var msg any
			_ = qs[0].GetResult(&msg)
			return fmt.Errorf("第 %d 条语句状态 %s: %v", i+1, qs[0].Result.Status, msg)
		}
	}
	return nil
}

func wipeOpsTestTables(ctx context.Context, db *store.Store) error {
	for _, table := range []string{
		"ops_lock", "ops_event", "ops_evidence", "ops_gate",
		"ops_step_run", "ops_run", "ops_playbook_version", "ops_playbook",
		"ops_profile", "ops_adapter", "ops_capability",
	} {
		qs := []surrealdb.QueryStmt{{SQL: "DELETE " + table + ";"}}
		if err := store.QueryRaw(ctx, db, &qs); err != nil {
			return fmt.Errorf("DELETE %s: %w", table, err)
		}
		if len(qs) > 0 && qs[0].Result.Status != "OK" {
			return fmt.Errorf("DELETE %s 状态 %s", table, qs[0].Result.Status)
		}
	}
	return nil
}

func opsMigration(t *testing.T, suffix string) root.Migration {
	t.Helper()
	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("读取迁移失败: %v", err)
	}
	for _, m := range migrations {
		if strings.HasSuffix(m.Name, suffix) {
			return m
		}
	}
	t.Fatalf("未找到迁移 %s", suffix)
	return root.Migration{}
}

func countEvents(t *testing.T, env *opsTestEnv, filter EventFilter) []Event {
	t.Helper()
	if filter.Limit == 0 {
		filter.Limit = 500
	}
	events, err := env.ops.ListEvents(env.ctx, filter)
	if err != nil {
		t.Fatalf("查询 ops_event 失败: %v", err)
	}
	return events
}

type opsSeed struct {
	actor    Actor
	cap      Capability
	adapter  Adapter
	profile  Profile
	playbook Playbook
	version  PlaybookVersion
}

func seedOpsBase(t *testing.T, env *opsTestEnv) opsSeed {
	t.Helper()
	actor := Actor{SessionID: "session-seed", TurnID: "turn-seed", BotKey: "codex"}
	cap, err := env.ops.RegisterCapability(env.ctx, Capability{
		Key: env.prefix + "cap", Version: 1, Name: "AWS CLI",
		Description: "封装的 aws cli 能力", Effect: EffectWrite, Risk: "medium",
		Idempotent: false, TimeoutSec: 60, CreatedBy: "alice",
		InputSchema: map[string]any{"type": "object"},
	}, actor)
	if err != nil {
		t.Fatalf("RegisterCapability: %v", err)
	}
	adapter, err := env.ops.RegisterAdapter(env.ctx, Adapter{
		Key: env.prefix + "adapter", Version: 1,
		Capability: cap.Key, CapabilityVersion: cap.Version,
		Kind: AdapterKindCLI, Command: "aws",
		ArgsTemplate: []string{"s3", "ls"}, EnvAllowlist: []string{"AWS_PROFILE"},
		TimeoutSec: 60, MaxOutputBytes: 4096,
	}, actor)
	if err != nil {
		t.Fatalf("RegisterAdapter: %v", err)
	}
	profile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "profile", Project: "demo", Env: "prod",
		CreatedBy: "alice",
		Bindings: []Binding{{
			Capability: cap.Key, CapabilityVersion: cap.Version,
			Adapter: adapter.Key, AdapterVersion: adapter.Version,
			Config: map[string]any{"region": "us-east-1"},
		}},
		Vars: map[string]any{"bucket": "demo-bucket"},
		SecretRefs: map[string]string{
			"aws_profile": "env://AWS_PROFILE",
		},
		Policy: map[string]any{"require_confirm_for_write": true},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	pb, err := env.ops.CreatePlaybook(env.ctx, Playbook{
		Key: env.prefix + "pb", Name: "S3 巡检", Description: "检查 bucket",
	}, actor)
	if err != nil {
		t.Fatalf("CreatePlaybook: %v", err)
	}
	pv, err := env.ops.CreatePlaybookVersion(env.ctx, PlaybookVersion{
		PlaybookKey: pb.Key, Version: 1, Definition: map[string]any{
			"steps": []any{map[string]any{"id": "check", "capability": cap.Key}},
		},
	}, actor)
	if err != nil {
		t.Fatalf("CreatePlaybookVersion: %v", err)
	}
	pv, err = env.ops.ConfirmPlaybookVersion(env.ctx, pb.Key, 1, pv.Rev, "alice",
		map[string]any{"ok": true}, actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookVersion: %v", err)
	}
	return opsSeed{actor: actor, cap: cap, adapter: adapter, profile: profile, playbook: pb, version: pv}
}

func TestOpsSchemaMigrationIdempotent(t *testing.T) {
	env := openOpsTestEnv(t)

	status, err := env.db.SchemaStatus(env.ctx)
	if err != nil {
		t.Fatalf("SchemaStatus: %v", err)
	}
	if !status.Ready() {
		t.Fatalf("应用全部迁移后 schema 未就绪: tables=%v indexes=%v fields=%v analyzers=%v",
			status.MissingTables, status.MissingIndexes, status.MissingFields, status.MissingAnalyzers)
	}

	// Repeat 0025_ops.surql against the already migrated database.
	opsSQL := opsMigration(t, "0025_ops.surql").SQL
	if err := applyOpsTestSQL(env.ctx, env.db, opsSQL); err != nil {
		t.Fatalf("重复应用 ops 迁移失败: %v", err)
	}
	status, err = env.db.SchemaStatus(env.ctx)
	if err != nil {
		t.Fatalf("SchemaStatus after repeat: %v", err)
	}
	if !status.Ready() {
		t.Fatalf("重复迁移后 schema 未就绪: tables=%v indexes=%v fields=%v analyzers=%v",
			status.MissingTables, status.MissingIndexes, status.MissingFields, status.MissingAnalyzers)
	}
}

func TestCapabilityAndAdapterLedger(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := Actor{SessionID: "session-cap", TurnID: "turn-cap", BotKey: "codex", WorkItemID: "wi-1"}

	cap := Capability{
		Key: env.prefix + "aws.cli", Version: 1, Name: "AWS CLI",
		Description: "管理 S3 与 EC2", Effect: EffectDestructive, Risk: "high",
		Idempotent: false, TimeoutSec: 120, CreatedBy: "ops-test",
		InputSchema: map[string]any{"type": "object"}, SourceSkill: "aws-cli",
		PackageHash: "sha256:abc",
	}
	first, err := env.ops.RegisterCapability(env.ctx, cap, actor)
	if err != nil {
		t.Fatalf("RegisterCapability: %v", err)
	}
	if !strings.HasPrefix(first.ID, "ops_capability:") || first.CreatedAt.IsZero() {
		t.Fatalf("capability 未返回 ID/created_at: %+v", first)
	}
	if first.CreatedBy != "ops-test" {
		t.Fatalf("capability 未记录 created_by: %q", first.CreatedBy)
	}

	same, err := env.ops.RegisterCapability(env.ctx, cap, actor)
	if err != nil {
		t.Fatalf("重复注册相同 capability 应幂等: %v", err)
	}
	if same.ID != first.ID {
		t.Fatalf("幂等注册返回了不同 ID: %s vs %s", same.ID, first.ID)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventCapabilityRegistered}); len(got) != 1 {
		t.Fatalf("幂等注册不应新增事件，got %d", len(got))
	}

	mismatch := cap
	mismatch.Effect = EffectRead
	if _, err := env.ops.RegisterCapability(env.ctx, mismatch, actor); !errors.Is(err, ErrExists) {
		t.Fatalf("同 key/version 不同内容应返回 ErrExists，got %v", err)
	}
	bad := cap
	bad.Key = env.prefix + "bad"
	bad.Effect = "unknown"
	if _, err := env.ops.RegisterCapability(env.ctx, bad, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("非法 effect 应返回 ErrValidation，got %v", err)
	}

	if _, err := env.ops.RegisterAdapter(env.ctx, Adapter{
		Key: env.prefix + "adapter", Version: 1, Capability: "missing", CapabilityVersion: 1,
		Kind: AdapterKindCLI, Command: "aws",
	}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("adapter 指向缺失 capability 应返回 ErrValidation，got %v", err)
	}

	adapter := Adapter{
		Key: env.prefix + "aws.adapter", Version: 1,
		Capability: cap.Key, CapabilityVersion: cap.Version,
		Kind: AdapterKindCLI, Command: "aws",
		ArgsTemplate: []string{"s3", "ls"}, EnvAllowlist: []string{"AWS_PROFILE"},
		Mounts:  []map[string]any{{"source": "/tmp/aws", "target": "/home/worker/.aws"}},
		Network: "none", Image: "aws-cli:2.15", TimeoutSec: 120, MaxOutputBytes: 8192,
		SourceSkill: "aws-cli", PackagePath: "skills/aws-cli", PackageHash: "sha256:def",
	}
	regAdapter, err := env.ops.RegisterAdapter(env.ctx, adapter, actor)
	if err != nil {
		t.Fatalf("RegisterAdapter: %v", err)
	}
	if !strings.HasPrefix(regAdapter.ID, "ops_adapter:") {
		t.Fatalf("adapter 未返回 ID: %+v", regAdapter)
	}
	againAdapter, err := env.ops.RegisterAdapter(env.ctx, adapter, actor)
	if err != nil || againAdapter.ID != regAdapter.ID {
		t.Fatalf("幂等注册 adapter 失败: id=%s err=%v", againAdapter.ID, err)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventAdapterRegistered}); len(got) != 1 {
		t.Fatalf("幂等注册 adapter 不应新增事件，got %d", len(got))
	}
	badAdapter := adapter
	badAdapter.Command = "terraform"
	if _, err := env.ops.RegisterAdapter(env.ctx, badAdapter, actor); !errors.Is(err, ErrExists) {
		t.Fatalf("同 key/version 不同 adapter 应返回 ErrExists，got %v", err)
	}

	caps, err := env.ops.ListCapabilities(env.ctx)
	if err != nil || len(caps) != 1 {
		t.Fatalf("ListCapabilities: len=%d err=%v", len(caps), err)
	}
	adapters, err := env.ops.ListAdapters(env.ctx)
	if err != nil || len(adapters) != 1 {
		t.Fatalf("ListAdapters: len=%d err=%v", len(adapters), err)
	}

	events := countEvents(t, env, EventFilter{Kind: EventCapabilityRegistered})
	if len(events) != 1 {
		t.Fatalf("capability 事件数量错误: %d", len(events))
	}
	if ev := events[0]; ev.Actor.SessionID != actor.SessionID || ev.Actor.BotKey != "codex" {
		t.Fatalf("capability 事件未记录 actor: %+v", ev.Actor)
	}
}

func TestProfileRevCASAndAudit(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-prof", TurnID: "turn-prof", BotKey: "claude"}

	p := seed.profile
	eventsBefore := countEvents(t, env, EventFilter{Kind: EventProfileCreated})
	if len(eventsBefore) != 1 {
		t.Fatalf("seed 应产生 1 条 profile.created，got %d", len(eventsBefore))
	}
	if p.Rev != 1 {
		t.Fatalf("新建 profile rev 应为 1，got %d", p.Rev)
	}
	if p.SecretRefs["aws_profile"] != "env://AWS_PROFILE" {
		t.Fatalf("secret_refs 未保存引用: %+v", p.SecretRefs)
	}

	if _, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: p.Key, Project: "demo", Env: "dev",
	}, actor); !errors.Is(err, ErrExists) {
		t.Fatalf("重复 key 应返回 ErrExists，got %v", err)
	}
	if _, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: env.prefix + "bad-profile", Project: "demo", Env: "dev",
		SecretRefs: map[string]string{"token": ""},
	}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("空 secret ref 应返回 ErrValidation，got %v", err)
	}
	invalidBinding := Profile{
		Key: env.prefix + "bad-binding", Project: "demo", Env: "dev",
		Bindings: []Binding{{Capability: "missing", CapabilityVersion: 1, Adapter: "missing", AdapterVersion: 1}},
	}
	if _, err := env.ops.CreateProfile(env.ctx, invalidBinding, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("无效 binding 应返回 ErrValidation，got %v", err)
	}

	update := p
	update.Vars = map[string]any{"bucket": "new-bucket"}
	update.Policy = map[string]any{"require_confirm_for_write": true, "max_parallel": 1}
	if _, err := env.ops.UpdateProfile(env.ctx, update, p.Rev+1, actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("错误 expected rev 应返回 ErrConflict，got %v", err)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventProfileUpdated}); len(got) != 0 {
		t.Fatalf("冲突更新不应产生 profile.updated，got %d", len(got))
	}
	updated, err := env.ops.UpdateProfile(env.ctx, update, p.Rev, actor)
	if err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if updated.Rev != 2 {
		t.Fatalf("profile rev 应原子递增为 2，got %d", updated.Rev)
	}
	if updated.Vars["bucket"] != "new-bucket" {
		t.Fatalf("profile vars 未更新: %+v", updated.Vars)
	}
	updatedEvents := countEvents(t, env, EventFilter{Kind: EventProfileUpdated})
	if len(updatedEvents) != 1 {
		t.Fatalf("profile.updated 事件数量应为 1，got %d", len(updatedEvents))
	}
	if ev := updatedEvents[0]; ev.Actor.SessionID != actor.SessionID || ev.ProfileKey != p.Key {
		t.Fatalf("profile.updated 审计字段缺失: %+v", ev)
	}

	raw, err := json.Marshal(updatedEvents)
	if err != nil {
		t.Fatalf("Marshal events: %v", err)
	}
	if strings.Contains(string(raw), "AWS_SECRET") || strings.Contains(string(raw), "env://") {
		t.Fatalf("审计事件不应包含明文或 secret ref 值: %s", raw)
	}
}

func TestPlaybookVersionImmutabilityAndRunPinning(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-pb", TurnID: "turn-pb", BotKey: "codex"}

	// Draft updates use CAS.
	draft, err := env.ops.CreatePlaybookVersion(env.ctx, PlaybookVersion{
		PlaybookKey: seed.playbook.Key, Version: 2,
		Definition: map[string]any{"steps": []any{map[string]any{"id": "v2"}}},
	}, actor)
	if err != nil {
		t.Fatalf("CreatePlaybookVersion v2: %v", err)
	}
	if draft.Status != PlaybookDraft || draft.Rev != 1 {
		t.Fatalf("新版本应为 draft rev=1: %+v", draft)
	}
	if _, err := env.ops.CreatePlaybookVersion(env.ctx, PlaybookVersion{
		PlaybookKey: seed.playbook.Key, Version: 2,
		Definition: map[string]any{"steps": []any{}},
	}, actor); !errors.Is(err, ErrExists) {
		t.Fatalf("重复版本应返回 ErrExists，got %v", err)
	}
	draft2 := draft
	draft2.Definition = map[string]any{"steps": []any{map[string]any{"id": "v2-edited"}}}
	if _, err := env.ops.UpdatePlaybookVersion(env.ctx, draft2, draft.Rev+5, actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("错误 rev 更新 draft 应返回 ErrConflict，got %v", err)
	}
	draft2, err = env.ops.UpdatePlaybookVersion(env.ctx, draft2, draft.Rev, actor)
	if err != nil {
		t.Fatalf("UpdatePlaybookVersion: %v", err)
	}
	if draft2.Rev != 2 || draft2.ContentHash == draft.ContentHash {
		t.Fatalf("draft 更新未生效: rev=%d hashSame=%v", draft2.Rev, draft2.ContentHash == draft.ContentHash)
	}

	confirmed, err := env.ops.ConfirmPlaybookVersion(env.ctx, seed.playbook.Key, 2, draft2.Rev,
		"bob", map[string]any{"steps": 1}, actor)
	if err != nil {
		t.Fatalf("ConfirmPlaybookVersion v2: %v", err)
	}
	if confirmed.Status != PlaybookConfirmed || confirmed.ConfirmedBy != "bob" || confirmed.Rev != 3 {
		t.Fatalf("确认结果错误: %+v", confirmed)
	}
	if _, err := env.ops.UpdatePlaybookVersion(env.ctx, confirmed, confirmed.Rev, actor); !errors.Is(err, ErrImmutable) {
		t.Fatalf("已确认版本更新应返回 ErrImmutable，got %v", err)
	}
	if _, err := env.ops.ConfirmPlaybookVersion(env.ctx, seed.playbook.Key, 2, confirmed.Rev, "bob", nil, actor); !errors.Is(err, ErrImmutable) {
		t.Fatalf("重复确认应返回 ErrImmutable，got %v", err)
	}

	// Runs pin the version that was confirmed when they started.
	runV1, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1,
		ProfileKey: seed.profile.Key, ProfileSnapshot: map[string]any{"env": "prod"},
		Params: map[string]any{"bucket": "a"}, IdempotencyKey: env.prefix + "idem-1",
		TargetKey: "aws://bucket/a",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun v1: %v", err)
	}
	runV2, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 2,
		ProfileKey: seed.profile.Key, IdempotencyKey: env.prefix + "idem-2",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun v2: %v", err)
	}
	if runV1.PlaybookVersion != 1 || runV2.PlaybookVersion != 2 {
		t.Fatalf("run 未固定版本: v1=%d v2=%d", runV1.PlaybookVersion, runV2.PlaybookVersion)
	}

	again, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1,
		ProfileKey: seed.profile.Key, IdempotencyKey: env.prefix + "idem-1",
		Params: map[string]any{"bucket": "different"},
	}, actor)
	if err != nil {
		t.Fatalf("幂等 CreateRun: %v", err)
	}
	if again.ID != runV1.ID {
		t.Fatalf("相同幂等键应返回同一 run: %s vs %s", again.ID, runV1.ID)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventRunStarted}); len(got) != 2 {
		t.Fatalf("幂等创建不应新增 run.started，got %d", len(got))
	}

	// Retire v1; old run still references the retired immutable version.
	retired, err := env.ops.RetirePlaybookVersion(env.ctx, seed.playbook.Key, 1, seed.version.Rev, actor, "被 v2 取代")
	if err != nil {
		t.Fatalf("RetirePlaybookVersion: %v", err)
	}
	if retired.Status != PlaybookRetired {
		t.Fatalf("退役后状态错误: %s", retired.Status)
	}
	oldVersion, err := env.ops.GetPlaybookVersion(env.ctx, seed.playbook.Key, 1)
	if err != nil {
		t.Fatalf("GetPlaybookVersion retired: %v", err)
	}
	if oldVersion.Status != PlaybookRetired || oldVersion.ContentHash != seed.version.ContentHash {
		t.Fatalf("退役版本内容发生变化: %+v", oldVersion)
	}
	oldRun, err := env.ops.GetRun(env.ctx, runV1.ID)
	if err != nil {
		t.Fatalf("GetRun old: %v", err)
	}
	if oldRun.PlaybookVersion != 1 {
		t.Fatalf("旧 run 未继续固定原版本: %d", oldRun.PlaybookVersion)
	}
	if _, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1,
		ProfileKey: seed.profile.Key,
	}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("退役版本不应允许启动新 run，got %v", err)
	}

	// Draft version cannot start a run.
	if _, err := env.ops.CreatePlaybookVersion(env.ctx, PlaybookVersion{
		PlaybookKey: seed.playbook.Key, Version: 3,
		Definition: map[string]any{"steps": []any{}},
	}, actor); err != nil {
		t.Fatalf("CreatePlaybookVersion v3: %v", err)
	}
	if _, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 3,
		ProfileKey: seed.profile.Key,
	}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("draft 版本不应允许启动 run，got %v", err)
	}
}

func TestRunUpdateAtomicRevAndEvents(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-run", TurnID: "turn-run", BotKey: "codex"}

	run, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1,
		ProfileKey: seed.profile.Key, IdempotencyKey: env.prefix + "run",
		TargetKey: "target-a",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if run.Status != RunRunning || run.Rev != 1 {
		t.Fatalf("新 run 状态/rev 错误: %+v", run)
	}
	if run.Actor.SessionID != actor.SessionID {
		t.Fatalf("run 未记录 actor: %+v", run.Actor)
	}

	started := countEvents(t, env, EventFilter{Kind: EventRunStarted})
	if len(started) != 1 {
		t.Fatalf("run.started 数量错误: %d", len(started))
	}
	if started[0].RunID != run.ID || started[0].PlaybookKey != seed.playbook.Key {
		t.Fatalf("run.started 关联字段错误: %+v", started[0])
	}

	// Two writers with the same rev: exactly one may win.
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		step := fmt.Sprintf("step-%d", i)
		go func() {
			defer wg.Done()
			<-start
			candidate := run
			candidate.CurrentStep = step
			_, err := env.ops.UpdateRun(env.ctx, candidate, run.Rev, actor)
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	var wins, conflicts int
	for err := range results {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("并发更新返回意外错误: %v", err)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("原子 rev 竞争应 1 胜 1 冲突，got wins=%d conflicts=%d", wins, conflicts)
	}
	latest, err := env.ops.GetRun(env.ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if latest.Rev != 2 {
		t.Fatalf("竞争后 rev 应为 2，got %d", latest.Rev)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventRunUpdated}); len(got) != 1 {
		t.Fatalf("冲突更新不应留下事件，run.updated=%d", len(got))
	}

	// Normal update end to end.
	latest.Status = RunSucceeded
	latest.Summary = "done"
	now := time.Now().UTC()
	latest.EndedAt = &now
	updated, err := env.ops.UpdateRun(env.ctx, latest, latest.Rev, actor)
	if err != nil {
		t.Fatalf("UpdateRun: %v", err)
	}
	if updated.Rev != 3 || updated.Status != RunSucceeded || updated.EndedAt == nil {
		t.Fatalf("run 更新结果错误: %+v", updated)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventRunUpdated}); len(got) != 2 {
		t.Fatalf("run.updated 数量错误: %d", len(got))
	}
	if _, err := env.ops.UpdateRun(env.ctx, updated, 1, actor); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧 rev 更新应返回 ErrConflict，got %v", err)
	}

	// ListRuns filters and idempotency lookup.
	runs, err := env.ops.ListRuns(env.ctx, RunFilter{ProfileKey: seed.profile.Key, Status: RunSucceeded})
	if err != nil || len(runs) != 1 || runs[0].ID != run.ID {
		t.Fatalf("ListRuns filter: len=%d err=%v", len(runs), err)
	}
	found, err := env.ops.FindRunByIdempotencyKey(env.ctx, env.prefix+"run")
	if err != nil || found.ID != run.ID {
		t.Fatalf("FindRunByIdempotencyKey: id=%s err=%v", found.ID, err)
	}
}

func TestStepRunUniquenessAndAudit(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-step", TurnID: "turn-step", BotKey: "codex"}

	run, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		IdempotencyKey: env.prefix + "step-run",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	sr, err := env.ops.CreateStepRun(env.ctx, StepRun{
		RunID: run.ID, StepID: "check", Capability: seed.cap.Key, CapabilityVersion: 1,
		Adapter: seed.adapter.Key, AdapterVersion: 1, Status: StepRunning,
		InputDigest: "sha256:in", OutputSummary: "ok",
		EvidenceRefs: []string{"ops_evidence:placeholder"},
	}, actor)
	if err != nil {
		t.Fatalf("CreateStepRun: %v", err)
	}
	if sr.Attempt != 1 || sr.Status != StepRunning || sr.ID == "" {
		t.Fatalf("step run 默认值错误: %+v", sr)
	}
	if _, err := env.ops.CreateStepRun(env.ctx, StepRun{
		RunID: run.ID, StepID: "check", Attempt: 1,
		Capability: seed.cap.Key, CapabilityVersion: 1,
		Adapter: seed.adapter.Key, AdapterVersion: 1, Status: StepPending,
	}, actor); !errors.Is(err, ErrExists) {
		t.Fatalf("重复 (run, step, attempt) 应被唯一索引拒绝，got %v", err)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventStepCreated}); len(got) != 1 {
		t.Fatalf("step.created 数量错误: %d", len(got))
	}
	createdEvents := countEvents(t, env, EventFilter{Kind: EventStepCreated})
	if createdEvents[0].RunID != run.ID || createdEvents[0].StepID != "check" {
		t.Fatalf("step.created 关联错误: %+v", createdEvents[0])
	}

	sr.Status = StepSucceeded
	sr.OutputSummary = "finished"
	now := time.Now().UTC()
	sr.EndedAt = &now
	updated, err := env.ops.UpdateStepRun(env.ctx, sr, actor)
	if err != nil {
		t.Fatalf("UpdateStepRun: %v", err)
	}
	if updated.Status != StepSucceeded || updated.EndedAt == nil {
		t.Fatalf("UpdateStepRun 结果错误: %+v", updated)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventStepUpdated}); len(got) != 1 {
		t.Fatalf("step.updated 数量错误: %d", len(got))
	}
	list, err := env.ops.ListStepRuns(env.ctx, run.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListStepRuns: len=%d err=%v", len(list), err)
	}
	got, err := env.ops.GetStepRun(env.ctx, run.ID, "check", 1)
	if err != nil || got.Status != StepSucceeded {
		t.Fatalf("GetStepRun: %+v err=%v", got, err)
	}
}

func TestGateLifecycleAndConflict(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-gate", TurnID: "turn-gate", BotKey: "codex"}
	decider := Actor{SessionID: "session-human", BotKey: "web"}

	run, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		IdempotencyKey: env.prefix + "gate-run",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// Caller actor wins over g.Actor for consistency.
	conflicting := Actor{SessionID: "stale-session"}
	gate, err := env.ops.RequestGate(env.ctx, Gate{
		RunID: run.ID, StepID: "apply", Prompt: "即将删除生产资源", RiskSummary: "high",
		Actor: conflicting,
	}, actor)
	if err != nil {
		t.Fatalf("RequestGate: %v", err)
	}
	if gate.Status != GatePending || gate.Actor.SessionID != actor.SessionID {
		t.Fatalf("gate 创建结果错误: %+v", gate)
	}
	reqEvents := countEvents(t, env, EventFilter{Kind: EventGateRequested})
	if len(reqEvents) != 1 {
		t.Fatalf("gate.requested 数量错误: %d", len(reqEvents))
	}
	if reqEvents[0].RunID != run.ID || reqEvents[0].GateID != gate.ID {
		t.Fatalf("gate.requested 关联错误: run=%q gate=%q want run=%q gate=%q",
			reqEvents[0].RunID, reqEvents[0].GateID, run.ID, gate.ID)
	}

	if _, err := env.ops.RequestGate(env.ctx, Gate{
		RunID: run.ID, StepID: "apply", Prompt: "重复请求",
	}, actor); !errors.Is(err, ErrGateConflict) {
		t.Fatalf("同 run/step 已有 pending gate 应返回 ErrGateConflict，got %v", err)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventGateRequested}); len(got) != 1 {
		t.Fatalf("冲突请求不应新增事件，got %d", len(got))
	}

	if _, err := env.ops.DecideGate(env.ctx, gate.ID, "maybe", "", "alice", decider); !errors.Is(err, ErrValidation) {
		t.Fatalf("非法决定应返回 ErrValidation，got %v", err)
	}
	if _, err := env.ops.DecideGate(env.ctx, gate.ID, "approve", "", "", decider); !errors.Is(err, ErrValidation) {
		t.Fatalf("缺少 decided_by 应返回 ErrValidation，got %v", err)
	}

	approved, err := env.ops.DecideGate(env.ctx, gate.ID, "approve", "确认窗口", "alice@example.com", decider)
	if err != nil {
		t.Fatalf("DecideGate: %v", err)
	}
	if approved.Status != GateApproved || approved.DecidedBy != "alice@example.com" ||
		approved.DecidedAt == nil || approved.Comment != "确认窗口" {
		t.Fatalf("gate 决定结果错误: %+v", approved)
	}
	if _, err := env.ops.DecideGate(env.ctx, gate.ID, "reject", "反悔", "bob", decider); !errors.Is(err, ErrGateConflict) {
		t.Fatalf("重复决定应返回 ErrGateConflict，got %v", err)
	}
	if _, err := env.ops.CancelGate(env.ctx, gate.ID, "取消", decider); !errors.Is(err, ErrGateConflict) {
		t.Fatalf("已决定 gate 取消应返回 ErrGateConflict，got %v", err)
	}
	decidedEvents := countEvents(t, env, EventFilter{Kind: EventGateDecided})
	if len(decidedEvents) != 1 {
		t.Fatalf("gate.decided 数量错误: %d", len(decidedEvents))
	}
	if decidedEvents[0].RunID != run.ID || decidedEvents[0].GateID != gate.ID ||
		decidedEvents[0].Reason != "确认窗口" {
		t.Fatalf("gate.decided 审计字段错误: %+v", decidedEvents[0])
	}

	// No pending gate remains: same step can request another gate, then cancel it.
	second, err := env.ops.RequestGate(env.ctx, Gate{
		RunID: run.ID, StepID: "apply", Prompt: "再次确认",
	}, actor)
	if err != nil {
		t.Fatalf("再次 RequestGate: %v", err)
	}
	cancelled, err := env.ops.CancelGate(env.ctx, second.ID, "需求取消", decider)
	if err != nil {
		t.Fatalf("CancelGate: %v", err)
	}
	if cancelled.Status != GateCancelled || cancelled.DecidedAt == nil || cancelled.Comment != "需求取消" {
		t.Fatalf("gate 取消结果错误: %+v", cancelled)
	}
	if got := countEvents(t, env, EventFilter{Kind: EventGateCancelled}); len(got) != 1 {
		t.Fatalf("gate.cancelled 数量错误: %d", len(got))
	}

	// List helpers.
	pending, err := env.ops.ListPendingGates(env.ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("ListPendingGates: len=%d err=%v", len(pending), err)
	}
	byRun, err := env.ops.ListGatesByRun(env.ctx, run.ID)
	if err != nil || len(byRun) != 2 {
		t.Fatalf("ListGatesByRun: len=%d err=%v", len(byRun), err)
	}
	if _, err := env.ops.GetGate(env.ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 gate 应返回 ErrNotFound，got %v", err)
	}
}

func TestEvidenceRedactionAndAudit(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-ev", TurnID: "turn-ev", BotKey: "codex"}

	run, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		IdempotencyKey: env.prefix + "ev-run",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	content := "SECRET_TOKEN_SHOULD_NOT_LEAK"
	sum := sha256.Sum256([]byte(content))
	ev, err := env.ops.CreateEvidence(env.ctx, Evidence{
		RunID: run.ID, StepID: "deploy", Kind: EvidenceStdout, Content: content,
		Truncated: true,
	}, actor)
	if err != nil {
		t.Fatalf("CreateEvidence: %v", err)
	}
	if ev.MediaType != "text/plain" || ev.OriginalBytes != len(content) ||
		ev.ContentSHA256 != hex.EncodeToString(sum[:]) || !ev.Truncated || ev.ID == "" {
		t.Fatalf("evidence 元数据错误: %+v", ev)
	}
	got, err := env.ops.GetEvidence(env.ctx, ev.ID)
	if err != nil || got.Content != content {
		t.Fatalf("GetEvidence: %+v err=%v", got, err)
	}
	if _, err := env.ops.CreateEvidence(env.ctx, Evidence{
		RunID: run.ID, Kind: "bad", Content: "x",
	}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("非法 evidence kind 应返回 ErrValidation，got %v", err)
	}
	if _, err := env.ops.CreateEvidence(env.ctx, Evidence{
		RunID: "ops_run:missing", Kind: EvidencePlan, Content: "x",
	}, actor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 run evidence 应返回 ErrNotFound，got %v", err)
	}

	events := countEvents(t, env, EventFilter{Kind: EventEvidenceRecorded})
	if len(events) != 1 {
		t.Fatalf("evidence.recorded 数量错误: %d", len(events))
	}
	recorded := events[0]
	if recorded.RunID != run.ID || recorded.StepID != "deploy" {
		t.Fatalf("evidence.recorded 关联错误: %+v", recorded)
	}
	raw, err := json.Marshal(recorded)
	if err != nil {
		t.Fatalf("Marshal event: %v", err)
	}
	if strings.Contains(string(raw), content) || strings.Contains(string(raw), `"content"`) {
		t.Fatalf("evidence 审计事件泄露了正文: %s", raw)
	}
	if recorded.Payload["content_sha256"] != ev.ContentSHA256 {
		t.Fatalf("evidence 事件缺失 content_sha256: %+v", recorded.Payload)
	}
	listed, err := env.ops.ListEvidence(env.ctx, run.ID, EvidenceFilter{Limit: 10})
	if err != nil || len(listed) != 1 || listed[0].ID != ev.ID {
		t.Fatalf("ListEvidence: len=%d err=%v", len(listed), err)
	}
}

func TestEventsAppendAndList(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-event", BotKey: "codex"}

	run, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		IdempotencyKey: env.prefix + "event-run",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	custom := Event{
		Kind: "ops.custom.note", RunID: run.ID, StepID: "check",
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		Actor: actor, Reason: "人工备注", Payload: map[string]any{"note": "hello"},
	}
	appended, err := env.ops.AppendEvent(env.ctx, custom)
	if err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if appended.ID == "" || appended.TS.IsZero() || appended.RunID != run.ID {
		t.Fatalf("AppendEvent 返回错误: %+v", appended)
	}
	events := countEvents(t, env, EventFilter{RunID: run.ID, Kind: "ops.custom.note"})
	if len(events) != 1 {
		t.Fatalf("AppendEvent 不应递归产生事件，got %d", len(events))
	}
	if events[0].Actor.SessionID != actor.SessionID || events[0].Reason != "人工备注" {
		t.Fatalf("AppendEvent 审计字段缺失: %+v", events[0])
	}
	if _, err := env.ops.AppendEvent(env.ctx, Event{Kind: ""}); !errors.Is(err, ErrValidation) {
		t.Fatalf("空事件 kind 应返回 ErrValidation，got %v", err)
	}
	all := countEvents(t, env, EventFilter{RunID: run.ID, Limit: 1})
	if len(all) != 1 {
		t.Fatalf("ListEvents limit 未生效: %d", len(all))
	}
	page2 := countEvents(t, env, EventFilter{RunID: run.ID, Limit: 1, Offset: 1})
	if len(page2) != 1 || page2[0].ID == all[0].ID {
		t.Fatalf("ListEvents offset 未生效: %+v vs %+v", all, page2)
	}
}

func TestLockLifecycleAndConflict(t *testing.T) {
	env := openOpsTestEnv(t)
	seed := seedOpsBase(t, env)
	actor := Actor{SessionID: "session-lock", TurnID: "turn-lock", BotKey: "codex"}

	run1, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		IdempotencyKey: env.prefix + "lock-run-1",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun run1: %v", err)
	}
	run2, err := env.ops.CreateRun(env.ctx, Run{
		PlaybookKey: seed.playbook.Key, PlaybookVersion: 1, ProfileKey: seed.profile.Key,
		IdempotencyKey: env.prefix + "lock-run-2",
	}, actor)
	if err != nil {
		t.Fatalf("CreateRun run2: %v", err)
	}

	target := env.prefix + "target"
	lock, err := env.ops.AcquireLock(env.ctx, target, run1.ID, 2*time.Second, actor)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	if lock.TargetKey != target || lock.RunID != run1.ID || lock.ExpiresAt.Before(lock.HeartbeatAt) {
		t.Fatalf("lock 字段错误: %+v", lock)
	}
	if _, err := env.ops.AcquireLock(env.ctx, target, run2.ID, 2*time.Second, actor); !errors.Is(err, ErrLockConflict) {
		t.Fatalf("目标已被锁定时应返回 ErrLockConflict，got %v", err)
	} else {
		var conflict *LockConflictError
		if !errors.As(err, &conflict) || conflict.RunID != run1.ID {
			t.Fatalf("应返回带持有者信息的 LockConflictError: %v", err)
		}
	}
	acquiredEvents := countEvents(t, env, EventFilter{Kind: EventLockAcquired})
	if len(acquiredEvents) != 1 || acquiredEvents[0].RunID != run1.ID {
		t.Fatalf("lock.acquired 事件错误: %+v", acquiredEvents)
	}

	if _, err := env.ops.HeartbeatLock(env.ctx, target, run2.ID, 2*time.Second, actor); !errors.Is(err, ErrLockConflict) {
		t.Fatalf("非持有者续租应返回 ErrLockConflict，got %v", err)
	}
	renewed, err := env.ops.HeartbeatLock(env.ctx, target, run1.ID, 5*time.Second, actor)
	if err != nil {
		t.Fatalf("HeartbeatLock: %v", err)
	}
	if !renewed.ExpiresAt.After(lock.ExpiresAt) {
		t.Fatalf("续租未延长过期时间: before=%v after=%v", lock.ExpiresAt, renewed.ExpiresAt)
	}
	renewEvents := countEvents(t, env, EventFilter{Kind: EventLockRenewed})
	if len(renewEvents) != 1 || renewEvents[0].RunID != run1.ID {
		t.Fatalf("lock.renewed 事件错误: %+v", renewEvents)
	}

	if err := env.ops.ReleaseLock(env.ctx, target, run2.ID, actor); !errors.Is(err, ErrLockConflict) {
		t.Fatalf("非持有者释放应返回 ErrLockConflict，got %v", err)
	}
	if err := env.ops.ReleaseLock(env.ctx, target, run1.ID, actor); err != nil {
		t.Fatalf("ReleaseLock: %v", err)
	}
	if _, err := env.ops.GetLock(env.ctx, target); !errors.Is(err, ErrNotFound) {
		t.Fatalf("释放后 lock 应不存在，got %v", err)
	}
	if err := env.ops.ReleaseLock(env.ctx, target, run1.ID, actor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复释放应返回 ErrNotFound，got %v", err)
	}
	releasedEvents := countEvents(t, env, EventFilter{Kind: EventLockReleased})
	if len(releasedEvents) != 1 || releasedEvents[0].RunID != run1.ID {
		t.Fatalf("lock.released 事件错误: %+v", releasedEvents)
	}

	// Expired locks can be taken over by another run.
	if _, err := env.ops.AcquireLock(env.ctx, target, run1.ID, 30*time.Millisecond, actor); err != nil {
		t.Fatalf("重新 AcquireLock: %v", err)
	}
	time.Sleep(60 * time.Millisecond)
	taken, err := env.ops.AcquireLock(env.ctx, target, run2.ID, 2*time.Second, actor)
	if err != nil {
		t.Fatalf("接管过期锁失败: %v", err)
	}
	if taken.RunID != run2.ID {
		t.Fatalf("接管后的持有者错误: %s", taken.RunID)
	}
	locks, err := env.ops.ListLocks(env.ctx)
	if err != nil || len(locks) != 1 || locks[0].RunID != run2.ID {
		t.Fatalf("ListLocks: %+v err=%v", locks, err)
	}
	if _, err := env.ops.HeartbeatLock(env.ctx, target, run2.ID, 30*time.Millisecond, actor); err != nil {
		t.Fatalf("setup expired lock: %v", err)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := env.ops.HeartbeatLock(env.ctx, target, run2.ID, time.Second, actor); !errors.Is(err, ErrLockConflict) {
		t.Fatalf("过期锁续租应返回 ErrLockConflict，got %v", err)
	}
}

func TestValidationErrors(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := Actor{SessionID: "session-val"}
	if _, err := env.ops.RegisterCapability(env.ctx, Capability{Key: "", Version: 1, Effect: EffectRead}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("空 capability key: %v", err)
	}
	if _, err := env.ops.RegisterAdapter(env.ctx, Adapter{Key: "a", Version: 1, Capability: "c", CapabilityVersion: 1, Kind: "ssh"}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("非法 adapter kind: %v", err)
	}
	if _, err := env.ops.CreateProfile(env.ctx, Profile{Key: "p", Project: "", Env: "prod"}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("缺少 project/env: %v", err)
	}
	if _, err := env.ops.CreatePlaybook(env.ctx, Playbook{Key: ""}, actor); !errors.Is(err, ErrValidation) {
		t.Fatalf("空 playbook key: %v", err)
	}
	if _, err := env.ops.GetCapability(env.ctx, "missing", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 capability: %v", err)
	}
	if _, err := env.ops.GetAdapter(env.ctx, "missing", 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 adapter: %v", err)
	}
	if _, err := env.ops.GetProfile(env.ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 profile: %v", err)
	}
	if _, err := env.ops.GetPlaybook(env.ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 playbook: %v", err)
	}
	if _, err := env.ops.GetRun(env.ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 run: %v", err)
	}
	if _, err := env.ops.LatestConfirmedPlaybookVersion(env.ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("缺失 confirmed playbook: %v", err)
	}
}
