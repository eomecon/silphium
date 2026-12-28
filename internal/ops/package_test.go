package ops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadFixtureOpsPackage(t *testing.T) CapabilityPackage {
	t.Helper()
	pkgPath := filepath.Join(t.TempDir(), "skills", "aws-cli-kit")
	pkg, found, err := LoadPackage(fixturePackageDir, "aws-cli-kit", pkgPath)
	if err != nil {
		t.Fatalf("LoadPackage: %v", err)
	}
	if !found {
		t.Fatal("fixture package has no ops.toml")
	}
	return pkg
}

func TestRegisterPackageAWSFixture(t *testing.T) {
	env := openOpsTestEnv(t)
	pkg := loadFixtureOpsPackage(t)
	actor := Actor{SessionID: "session-pkg", TurnID: "turn-pkg", BotKey: "ops-bot"}

	reg, err := env.ops.RegisterPackage(env.ctx, pkg, actor)
	if err != nil {
		t.Fatalf("RegisterPackage: %v", err)
	}
	if reg.Package != "aws-cli-kit" || reg.SourceSkill != "aws-cli-kit" || reg.PackageHash != pkg.PackageHash || reg.PackagePath != pkg.PackagePath {
		t.Fatalf("unexpected registration: %+v", reg)
	}
	if reg.CapabilitiesCreated != 4 || reg.CapabilitiesExisting != 0 || reg.AdaptersCreated != 4 || reg.AdaptersExisting != 0 {
		t.Fatalf("unexpected counts: %+v", reg)
	}
	if len(reg.Capabilities) != 4 || len(reg.Adapters) != 4 {
		t.Fatalf("registration payload: caps=%d adapters=%d", len(reg.Capabilities), len(reg.Adapters))
	}

	caps, err := env.ops.ListCapabilities(env.ctx)
	if err != nil {
		t.Fatalf("ListCapabilities: %v", err)
	}
	if len(caps) != 4 {
		t.Fatalf("capability catalogue size = %d, want 4", len(caps))
	}
	storedCap, err := env.ops.GetCapability(env.ctx, "aws.ecs.update_service", 1)
	if err != nil {
		t.Fatalf("GetCapability: %v", err)
	}
	if storedCap.Effect != EffectWrite || storedCap.Risk != "medium" || storedCap.SourceSkill != "aws-cli-kit" || storedCap.PackageHash != pkg.PackageHash {
		t.Fatalf("stored capability mismatch: %+v", storedCap)
	}
	if storedCap.CreatedBy != "ops-bot" {
		t.Fatalf("created_by = %q, want ops-bot", storedCap.CreatedBy)
	}

	adapters, err := env.ops.ListAdapters(env.ctx)
	if err != nil {
		t.Fatalf("ListAdapters: %v", err)
	}
	if len(adapters) != 4 {
		t.Fatalf("adapter catalogue size = %d, want 4", len(adapters))
	}
	storedAdapter, err := env.ops.GetAdapter(env.ctx, "aws-cli.ecs.update_service", 1)
	if err != nil {
		t.Fatalf("GetAdapter: %v", err)
	}
	if storedAdapter.Capability != "aws.ecs.update_service" || storedAdapter.Command != "aws" {
		t.Fatalf("stored adapter mismatch: %+v", storedAdapter)
	}
	if storedAdapter.SourceSkill != "aws-cli-kit" || storedAdapter.PackagePath != pkg.PackagePath || storedAdapter.PackageHash != pkg.PackageHash {
		t.Fatalf("stored adapter package binding mismatch: %+v", storedAdapter)
	}
	if storedAdapter.CreatedBy != "ops-bot" {
		t.Fatalf("adapter created_by = %q, want ops-bot", storedAdapter.CreatedBy)
	}

	all := countEvents(t, env, EventFilter{})
	if len(all) != 8 {
		t.Fatalf("event count = %d, want 8", len(all))
	}
	capEvents := countEvents(t, env, EventFilter{Kind: EventCapabilityRegistered})
	adapterEvents := countEvents(t, env, EventFilter{Kind: EventAdapterRegistered})
	if len(capEvents) != 4 || len(adapterEvents) != 4 {
		t.Fatalf("event kinds: cap=%d adapter=%d", len(capEvents), len(adapterEvents))
	}
	for _, ev := range all {
		if ev.Actor.SessionID != actor.SessionID || ev.Actor.TurnID != actor.TurnID || ev.Actor.BotKey != actor.BotKey {
			t.Fatalf("event missing actor: %+v", ev)
		}
		if ev.Payload["package"] != "aws-cli-kit" || ev.Payload["package_hash"] != pkg.PackageHash {
			t.Fatalf("event payload missing package identity: %+v", ev.Payload)
		}
	}

	again, err := env.ops.RegisterPackage(env.ctx, pkg, actor)
	if err != nil {
		t.Fatalf("idempotent RegisterPackage: %v", err)
	}
	if again.CapabilitiesCreated != 0 || again.CapabilitiesExisting != 4 || again.AdaptersCreated != 0 || again.AdaptersExisting != 4 {
		t.Fatalf("idempotent counts: %+v", again)
	}
	if len(again.Capabilities) != 4 || len(again.Adapters) != 4 {
		t.Fatalf("idempotent payload: caps=%d adapters=%d", len(again.Capabilities), len(again.Adapters))
	}
	if got := len(countEvents(t, env, EventFilter{})); got != 8 {
		t.Fatalf("idempotent re-register wrote events: total=%d", got)
	}
}

func TestRegisterPackageConflictDoesNotPolluteCatalogue(t *testing.T) {
	env := openOpsTestEnv(t)
	actor := Actor{SessionID: "session-conflict", BotKey: "ops-bot"}
	_, err := env.ops.RegisterCapability(env.ctx, Capability{
		Key: "aws.ecs.update_service", Version: 1, Name: "已存在的手工能力",
		Description: "内容与能力包不同", Effect: EffectRead, Risk: "low",
	}, actor)
	if err != nil {
		t.Fatalf("seed RegisterCapability: %v", err)
	}

	pkg := loadFixtureOpsPackage(t)
	_, err = env.ops.RegisterPackage(env.ctx, pkg, actor)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("RegisterPackage conflict error = %v, want ErrExists", err)
	}
	if !strings.Contains(err.Error(), "aws.ecs.update_service@1") {
		t.Fatalf("conflict error should name the capability: %v", err)
	}

	caps, err := env.ops.ListCapabilities(env.ctx)
	if err != nil {
		t.Fatalf("ListCapabilities: %v", err)
	}
	if len(caps) != 1 {
		t.Fatalf("catalogue polluted: capabilities=%d, want only seed", len(caps))
	}
	if caps[0].Name != "已存在的手工能力" {
		t.Fatalf("seed capability was overwritten: %+v", caps[0])
	}
	adapters, err := env.ops.ListAdapters(env.ctx)
	if err != nil {
		t.Fatalf("ListAdapters: %v", err)
	}
	if len(adapters) != 0 {
		t.Fatalf("catalogue polluted: adapters=%d", len(adapters))
	}
	events := countEvents(t, env, EventFilter{})
	if len(events) != 1 || events[0].Kind != EventCapabilityRegistered {
		t.Fatalf("unexpected events after conflict: %+v", events)
	}
}

func TestRegisterPackageRejectsAdapterWithMissingCapability(t *testing.T) {
	env := openOpsTestEnv(t)
	dir := t.TempDir()
	manifest := `api_version = "ops.silphium/v1"
package = "bad-adapter-kit"

[[capabilities]]
key = "demo.read"
version = 1
name = "Demo Read"
effect = "read"

[[adapters]]
key = "demo.read.cli"
version = 1
capability = "demo.missing"
capability_version = 1
kind = "cli"
command = "echo"
`
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: bad-adapter-kit\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, found, err := LoadPackage(dir, "bad-adapter-kit", filepath.Join(t.TempDir(), "skills", "bad-adapter-kit"))
	if err != nil || !found {
		t.Fatalf("LoadPackage: found=%v err=%v", found, err)
	}

	_, err = env.ops.RegisterPackage(env.ctx, pkg, Actor{SessionID: "session-bad"})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("RegisterPackage error = %v, want ErrValidation", err)
	}
	if !strings.Contains(err.Error(), "demo.missing@1") || !strings.Contains(err.Error(), "不存在") {
		t.Fatalf("error should explain missing capability: %v", err)
	}
	caps, err := env.ops.ListCapabilities(env.ctx)
	if err != nil {
		t.Fatalf("ListCapabilities: %v", err)
	}
	if len(caps) != 0 {
		t.Fatalf("catalogue polluted: capabilities=%+v", caps)
	}
	adapters, err := env.ops.ListAdapters(env.ctx)
	if err != nil {
		t.Fatalf("ListAdapters: %v", err)
	}
	if len(adapters) != 0 {
		t.Fatalf("catalogue polluted: adapters=%+v", adapters)
	}
	if events := countEvents(t, env, EventFilter{}); len(events) != 0 {
		t.Fatalf("unexpected events after validation failure: %+v", events)
	}
}

func TestResolveProfileBindingsToAdapters(t *testing.T) {
	env := openOpsTestEnv(t)
	pkg := loadFixtureOpsPackage(t)
	actor := Actor{SessionID: "session-profile", TurnID: "turn-profile", BotKey: "ops-bot"}
	if _, err := env.ops.RegisterPackage(env.ctx, pkg, actor); err != nil {
		t.Fatalf("RegisterPackage: %v", err)
	}

	profileKey := env.prefix + "aws-prod"
	profile, err := env.ops.CreateProfile(env.ctx, Profile{
		Key: profileKey, Project: env.prefix + "project", Env: "prod",
		Bindings: []Binding{
			{
				Capability: "aws.identity.caller", CapabilityVersion: 1,
				Adapter: "aws-cli.identity.caller", AdapterVersion: 1,
				Config: map[string]any{"region": "ap-east-1"},
			},
			{
				Capability: "aws.ecs.update_service", CapabilityVersion: 1,
				Adapter: "aws-cli.ecs.update_service", AdapterVersion: 1,
				Config: map[string]any{"cluster": "prod-cluster", "service": "api"},
			},
		},
		Vars:       map[string]any{"account_alias": "prod"},
		SecretRefs: map[string]string{"AWS_PROFILE": "env:AWS_PROFILE", "AWS_REGION": "env:AWS_REGION"},
		Policy:     map[string]any{"require_confirm": true},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	if profile.Rev != 1 || profile.Project != env.prefix+"project" || profile.Env != "prod" {
		t.Fatalf("unexpected profile: %+v", profile)
	}
	if len(profile.Bindings) != 2 || profile.SecretRefs["AWS_PROFILE"] != "env:AWS_PROFILE" {
		t.Fatalf("profile bindings/refs not stored: %+v", profile)
	}

	resolved, err := env.ops.ResolveBinding(env.ctx, profileKey, "aws.ecs.update_service")
	if err != nil {
		t.Fatalf("ResolveBinding: %v", err)
	}
	if resolved.ProfileKey != profileKey || resolved.ProfileRev != 1 || resolved.Project != profile.Project || resolved.Env != "prod" {
		t.Fatalf("resolved profile metadata mismatch: %+v", resolved)
	}
	if resolved.Binding.Config["cluster"] != "prod-cluster" || resolved.Binding.Config["service"] != "api" {
		t.Fatalf("binding config lost: %+v", resolved.Binding)
	}
	if resolved.Capability.Key != "aws.ecs.update_service" || resolved.Capability.Version != 1 || resolved.Capability.Effect != EffectWrite {
		t.Fatalf("resolved capability mismatch: %+v", resolved.Capability)
	}
	if resolved.Adapter.Key != "aws-cli.ecs.update_service" || resolved.Adapter.Version != 1 || resolved.Adapter.Command != "aws" {
		t.Fatalf("resolved adapter mismatch: %+v", resolved.Adapter)
	}
	if resolved.Adapter.Capability != resolved.Capability.Key || resolved.Adapter.PackageHash != pkg.PackageHash {
		t.Fatalf("resolved adapter does not implement binding capability: %+v", resolved.Adapter)
	}

	all, err := env.ops.ResolveBindings(env.ctx, profileKey)
	if err != nil {
		t.Fatalf("ResolveBindings: %v", err)
	}
	if len(all) != 2 || all[0].Capability.Key != "aws.identity.caller" || all[1].Capability.Key != "aws.ecs.update_service" {
		t.Fatalf("ResolveBindings order/content mismatch: %+v", all)
	}

	_, err = env.ops.ResolveBinding(env.ctx, profileKey, "aws.s3.list_buckets")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing binding error = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "未绑定") || !strings.Contains(err.Error(), "bindings") {
		t.Fatalf("missing binding error lacks remediation: %v", err)
	}
	_, err = env.ops.ResolveBinding(env.ctx, env.prefix+"missing-profile", "aws.identity.caller")
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "请先创建") {
		t.Fatalf("missing profile error = %v", err)
	}
	_, err = env.ops.ResolveBindings(env.ctx, env.prefix+"missing-profile")
	if !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "请先创建") {
		t.Fatalf("ResolveBindings missing profile error = %v", err)
	}
}

func TestResolveBindingRejectsAmbiguousBindings(t *testing.T) {
	env := openOpsTestEnv(t)
	pkg := loadFixtureOpsPackage(t)
	actor := Actor{SessionID: "session-ambiguous"}
	if _, err := env.ops.RegisterPackage(env.ctx, pkg, actor); err != nil {
		t.Fatalf("RegisterPackage: %v", err)
	}
	_, err := env.ops.RegisterAdapter(env.ctx, Adapter{
		Key: "aws-cli.identity.caller", Version: 2,
		Capability: "aws.identity.caller", CapabilityVersion: 1,
		Kind: AdapterKindCLI, Command: "aws", ArgsTemplate: []string{"sts", "get-caller-identity"},
	}, actor)
	if err != nil {
		t.Fatalf("RegisterAdapter v2: %v", err)
	}
	profileKey := env.prefix + "ambiguous"
	_, err = env.ops.CreateProfile(env.ctx, Profile{
		Key: profileKey, Project: env.prefix + "project", Env: "staging",
		Bindings: []Binding{
			{Capability: "aws.identity.caller", CapabilityVersion: 1, Adapter: "aws-cli.identity.caller", AdapterVersion: 1},
			{Capability: "aws.identity.caller", CapabilityVersion: 1, Adapter: "aws-cli.identity.caller", AdapterVersion: 2},
		},
	}, actor)
	if err != nil {
		t.Fatalf("CreateProfile: %v", err)
	}
	_, err = env.ops.ResolveBinding(env.ctx, profileKey, "aws.identity.caller")
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("ambiguous binding error = %v, want ErrValidation", err)
	}
	if !strings.Contains(err.Error(), "多个绑定") || !strings.Contains(err.Error(), "只保留一个") {
		t.Fatalf("ambiguous binding error lacks remediation: %v", err)
	}
}
