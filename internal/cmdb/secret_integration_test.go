package cmdb

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestCMDBSecretLifecycleIntegration runs against a real SurrealDB
// (SILPHIUM_TEST_ENDPOINT, namespace silphium_cmdb_test) and checks the whole
// write / read-metadata / resolve / rotate / delete path plus the leaks the
// design forbids (plaintext in metadata, events, export or the stored row).
func TestCMDBSecretLifecycleIntegration(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	const ciKey = "service:order-api"
	const plain = "p@ssw0rd-试验-1"
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: ciKey, Type: TypeService, Name: "Order API"}); err != nil {
		t.Fatalf("CreateCI: %v", err)
	}

	meta, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "", plain)
	if err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	if meta.Rev != 1 || meta.Kind != SecretKindPassword || len(meta.Fingerprint) != secretFingerprint*2 {
		t.Fatalf("meta = %+v", meta)
	}
	fp1 := meta.Fingerprint

	// Metadata list never carries the value; the service resolves it back.
	list, err := env.svc.ListSecrets(ctx, ciKey)
	if err != nil {
		t.Fatalf("ListSecrets: %v", err)
	}
	if len(list) != 1 || list[0].Name != "db_password" || list[0].Fingerprint != fp1 {
		t.Fatalf("list = %+v", list)
	}
	listJSON, _ := json.Marshal(list)
	if strings.Contains(string(listJSON), plain) || strings.Contains(string(listJSON), "sealed") {
		t.Fatalf("metadata JSON leaked: %s", listJSON)
	}
	if got, err := env.svc.ResolveSecret(ctx, ciKey, "db_password"); err != nil || got != plain {
		t.Fatalf("ResolveSecret = %q, %v", got, err)
	}

	// At rest: the stored row has a sealed blob and no plaintext.
	var rows []map[string]any
	qs := env.queryRawReturningRows(t, "SELECT * FROM cmdb_secret WHERE ci_key = $ci;", map[string]any{"ci": ciKey})
	rows = qs
	if len(rows) != 1 {
		t.Fatalf("stored rows = %d", len(rows))
	}
	sealed, _ := rows[0]["sealed"].(string)
	if sealed == "" || strings.Contains(sealed, plain) {
		t.Fatalf("sealed column suspicious: %q", sealed)
	}
	rowJSON, _ := json.Marshal(rows[0])
	if strings.Contains(string(rowJSON), plain) {
		t.Fatalf("stored row contains plaintext: %s", rowJSON)
	}

	// Rotate: rev bumps, fingerprint changes, resolve returns the new value.
	meta2, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "password", "n3w-secret")
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if meta2.Rev != 2 || meta2.Fingerprint == fp1 {
		t.Fatalf("rotate meta = %+v", meta2)
	}
	if got, _ := env.svc.ResolveSecret(ctx, ciKey, "db_password"); got != "n3w-secret" {
		t.Fatalf("resolved after rotate = %q", got)
	}

	// Events carry name / kind / fingerprint / rev only.
	evs, err := env.svc.Events(ctx, ciKey, 20)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	kinds := map[string]int{}
	for _, ev := range evs {
		kinds[ev.Kind]++
		raw, _ := json.Marshal(ev.Detail)
		for _, secret := range []string{plain, "n3w-secret", sealed} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("event %s detail leaked a secret value: %s", ev.Kind, raw)
			}
		}
	}
	if kinds[EventSecretAdded] != 1 || kinds[EventSecretRotated] != 1 {
		t.Fatalf("event kinds = %v", kinds)
	}

	// Export does not contain secrets at all.
	exp, err := env.svc.Export(ctx)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	expJSON, _ := json.Marshal(exp)
	if bytes.Contains(expJSON, []byte(plain)) || bytes.Contains(expJSON, []byte("cmdb_secret")) {
		t.Fatalf("export leaked secrets: %s", expJSON)
	}

	// A row copied to another CI cannot be opened (AAD binds ci_key / name).
	other := "service:billing-api"
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: other, Type: TypeService}); err != nil {
		t.Fatalf("CreateCI other: %v", err)
	}
	env.execRawStatement(t, `UPDATE cmdb_secret SET ci_key = $ci WHERE ci_key = $from AND name = 'db_password';`,
		map[string]any{"ci": other, "from": ciKey})
	if _, err := env.svc.ResolveSecret(ctx, other, "db_password"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("moved row should fail to open, got %v", err)
	}
	env.execRawStatement(t, `UPDATE cmdb_secret SET ci_key = $ci WHERE ci_key = $from AND name = 'db_password';`,
		map[string]any{"ci": ciKey, "from": other})
	if got, err := env.svc.ResolveSecret(ctx, ciKey, "db_password"); err != nil || got != "n3w-secret" {
		t.Fatalf("row moved back should open again: %q, %v", got, err)
	}

	// Validation / missing CI / retired CI.
	if _, err := env.svc.SetSecret(ctx, "alice", "service:nope", "db_password", "", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing CI err = %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "", ""); !errors.Is(err, ErrValidation) {
		t.Errorf("empty value err = %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "Bad-Name", "", "x"); !errors.Is(err, ErrValidation) {
		t.Errorf("bad name err = %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "opaque", "x"); !errors.Is(err, ErrValidation) {
		t.Errorf("bad kind err = %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "", strings.Repeat("a", MaxSecretValueBytes+1)); !errors.Is(err, ErrValidation) {
		t.Errorf("oversize value err = %v", err)
	}
	ci, _ := env.svc.GetCI(ctx, ciKey)
	if _, err := env.svc.SetStatus(ctx, "alice", ciKey, ci.Rev, StatusRetired); err != nil {
		t.Fatalf("retire: %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "", "x"); !errors.Is(err, ErrRetired) {
		t.Errorf("retired CI err = %v", err)
	}
	// Deleting from a retired CI is still allowed (cleanup).
	if err := env.svc.DeleteSecret(ctx, "alice", ciKey, "db_password"); err != nil {
		t.Fatalf("DeleteSecret: %v", err)
	}
	if _, err := env.svc.ResolveSecret(ctx, ciKey, "db_password"); !errors.Is(err, ErrNotFound) {
		t.Errorf("resolve after delete err = %v", err)
	}
	if list, _ := env.svc.ListSecrets(ctx, ciKey); len(list) != 0 {
		t.Errorf("list after delete = %+v", list)
	}
	evs, _ = env.svc.Events(ctx, ciKey, 50)
	deleted := false
	for _, ev := range evs {
		if ev.Kind == EventSecretDeleted {
			deleted = true
		}
	}
	if !deleted {
		t.Errorf("missing %s event", EventSecretDeleted)
	}

	// Without a master key writes fail closed with ErrSecretUnavailable.
	noKey := NewService(env.store, Options{Now: env.clock.now})
	if _, err := noKey.SetSecret(ctx, "alice", ciKey, "db_password", "", "x"); !errors.Is(err, ErrSecretUnavailable) {
		t.Errorf("no-key SetSecret err = %v", err)
	}
}

// queryRawReturningRows runs one raw SurrealQL select and decodes rows.
func (env *cmdbTestEnv) queryRawReturningRows(t *testing.T, sql string, vars map[string]any) []map[string]any {
	t.Helper()
	raw, err := execRaw(env, sql, vars)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal raw: %v", err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatalf("decode rows %s: %v", data, err)
	}
	return rows
}

func (env *cmdbTestEnv) execRawStatement(t *testing.T, sql string, vars map[string]any) {
	t.Helper()
	if _, err := execRaw(env, sql, vars); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

// TestCMDBSecretTargetScopeIntegration checks that runtime resolution
// (ResolveSecretForTarget) only hands a secret to an access target the CI is
// linked to, and that each successful resolve leaves a metadata-only
// secret_used event behind.
func TestCMDBSecretTargetScopeIntegration(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	const ciKey = "service:order-api"
	const plain = "target-scoped-secret"
	env.targets.set(
		TargetInfo{Key: "web-01", Kind: "ssh", Address: "10.0.0.1", Port: 22, Enabled: true},
		TargetInfo{Key: "web-02", Kind: "ssh", Address: "10.0.0.2", Port: 22, Enabled: true},
	)
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: ciKey, Type: TypeService, Name: "Order API"}); err != nil {
		t.Fatalf("CreateCI: %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "db_password", "", plain); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}

	// Unlinked target / empty target: refused and indistinguishable from a missing secret.
	if _, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "db_password", "web-01"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("unlinked target err = %v", err)
	}
	if _, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "db_password", ""); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("empty target err = %v", err)
	}
	if _, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "ghost", "web-01"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("unlinked target missing secret err = %v", err)
	}

	if _, err := env.svc.AddLink(ctx, "alice", LinkInput{CIKey: ciKey, RefKind: RefAccessTarget, RefKey: "web-01", Role: "shell"}); err != nil {
		t.Fatalf("AddLink: %v", err)
	}
	got, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "db_password", "web-01")
	if err != nil || got != plain {
		t.Fatalf("linked resolve = %q, %v", got, err)
	}
	// Another target is still refused; a missing name on the linked target is ErrNotFound.
	if _, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "db_password", "web-02"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("other target err = %v", err)
	}
	if _, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "ghost", "web-01"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("linked target missing secret err = %v", err)
	}

	evs, err := env.svc.Events(ctx, ciKey, 50)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	used := 0
	for _, ev := range evs {
		if ev.Kind != EventSecretUsed {
			continue
		}
		used++
		if ev.Detail["name"] != "db_password" || ev.Detail["target"] != "web-01" {
			t.Errorf("secret_used detail = %+v", ev.Detail)
		}
		evJSON, _ := json.Marshal(ev)
		if bytes.Contains(evJSON, []byte(plain)) || bytes.Contains(evJSON, []byte("sealed")) {
			t.Fatalf("secret_used event leaked: %s", evJSON)
		}
	}
	if used != 1 {
		t.Fatalf("secret_used events = %d, want 1", used)
	}

	// Removing the link closes access again.
	if err := env.svc.RemoveLink(ctx, "alice", ciKey, RefAccessTarget, "web-01"); err != nil {
		t.Fatalf("RemoveLink: %v", err)
	}
	if _, err := env.svc.ResolveSecretForTarget(ctx, ciKey, "db_password", "web-01"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("after RemoveLink err = %v", err)
	}
}

// TestCMDBSecretFeatureScopeIntegration covers the gateway feature path
// (gateway.bailian_usage_secret_ref): no access_target link is needed, the
// caller must name the feature, every resolve leaves a metadata-only
// secret_used event tagged "gateway:<feature>", and failures stay the same
// secret_unavailable / not-found errors as the target-scoped path.
func TestCMDBSecretFeatureScopeIntegration(t *testing.T) {
	env := openCMDBIntegration(t)
	ctx := env.ctx
	const ciKey = "service:aliyun-yitushenghua"
	const plain = "AKFAKE1234567890abcdef,SKFAKE1234567890abcdef1234567890"
	if _, err := env.svc.CreateCI(ctx, "alice", CI{Key: ciKey, Type: TypeService, Name: "Aliyun Account"}); err != nil {
		t.Fatalf("CreateCI: %v", err)
	}
	if _, err := env.svc.SetSecret(ctx, "alice", ciKey, "aliyun_aksk", SecretKindToken, plain); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}

	got, err := env.svc.ResolveSecretForFeature(ctx, ciKey, "aliyun_aksk", "bailian_usage")
	if err != nil || got != plain {
		t.Fatalf("feature resolve = %q, %v", got, err)
	}
	if _, err := env.svc.ResolveSecretForFeature(ctx, ciKey, "aliyun_aksk", "  "); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("empty feature err = %v", err)
	}
	if _, err := env.svc.ResolveSecretForFeature(ctx, ciKey, "ghost", "bailian_usage"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing secret err = %v", err)
	}

	evs, err := env.svc.Events(ctx, ciKey, 50)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	used := 0
	for _, ev := range evs {
		if ev.Kind != EventSecretUsed {
			continue
		}
		used++
		if ev.Detail["name"] != "aliyun_aksk" || ev.Detail["target"] != "gateway:bailian_usage" {
			t.Errorf("secret_used detail = %+v", ev.Detail)
		}
		evJSON, _ := json.Marshal(ev)
		if bytes.Contains(evJSON, []byte(plain)) || bytes.Contains(evJSON, []byte("sealed")) {
			t.Fatalf("secret_used event leaked: %s", evJSON)
		}
	}
	if used != 1 {
		t.Fatalf("secret_used events = %d, want 1", used)
	}
}
