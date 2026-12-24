package store

import (
	"context"
	"os"
	"strings"
	"testing"

	root "github.com/eomecon/silphium"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// freshTestStore opens the integration test database (silphium_test/main,
// the same one TestStoreRoundTrip uses) and applies the schema.
func freshTestStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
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
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	return s, ctx
}

// applyStatements executes one statement at a time, naming the statement on
// failure, like ApplySchema.
func applyStatements(ctx context.Context, db *surrealdb.DB, statements []string) error {
	for i, stmt := range statements {
		if _, err := surrealdb.Query[any](ctx, db, stmt, nil); err != nil {
			return &applyError{Index: i, Stmt: stmt, Err: err}
		}
	}
	return nil
}

type applyError struct {
	Index int
	Stmt  string
	Err   error
}

func (e *applyError) Error() string { return e.Err.Error() }

// TestLockedSummaryReadsLockedAndLegacyTail covers LockedSummary/LegacyTail/
// SessionVersion read behaviour against a real database (B2).
func TestLockedSummaryReadsLockedAndLegacyTail(t *testing.T) {
	s, ctx := freshTestStore(t)
	session, err := s.CreateSession(ctx, "锁定读取")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// No summary yet: not found, version 0.
	if got, found, err := s.LockedSummary(ctx, session.ID); err != nil || found {
		t.Fatalf("LockedSummary(empty) = %+v, %v, %v; want zero, false, nil", got, found, err)
	}
	sv, err := s.SessionVersion(ctx, session.ID)
	if err != nil || sv.CompactVersion != 0 || sv.CompactVersionReason != "" || sv.LastSentVersion != nil {
		t.Fatalf("SessionVersion(new) = %+v, %v", sv, err)
	}

	// Insert a locked row (the only one) and a legacy tail with a larger to_seq.
	if _, err := surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 1, to_seq = 10,
			content = 'locked summary', turns = 2, model = 'm', created_at = time::now(),
			version = 1, locked = true, locked_slot = $sid, locked_at = time::now(), kind = 'summary',
			stub_map = [], input_hash = 'h', prompt_version = 'summary-v1', watermark_pct = 60;`,
		map[string]any{"sid": session.ID}); err != nil {
		t.Fatalf("insert locked row: %v", err)
	}
	if _, err := surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 11, to_seq = 30,
			content = 'legacy tail', turns = 3, model = 'm', created_at = time::now(), locked = false;`,
		map[string]any{"sid": session.ID}); err != nil {
		t.Fatalf("insert legacy tail: %v", err)
	}

	got, found, err := s.LockedSummary(ctx, session.ID)
	if err != nil || !found {
		t.Fatalf("LockedSummary = %+v, %v, %v", got, found, err)
	}
	if !got.LegacyTailPending || got.ToSeq != 30 || got.Content != "legacy tail" {
		t.Fatalf("LockedSummary did not prefer the legacy tail: %+v", got)
	}
	if got.Version != 0 {
		t.Fatalf("legacy tail version = %d, want 0 (NONE)", got.Version)
	}
	if got.Locked {
		t.Fatalf("legacy tail marked locked")
	}

	tail, found, err := s.LegacyTail(ctx, session.ID)
	if err != nil || !found || tail.ToSeq != 30 || tail.ID != got.ID {
		t.Fatalf("LegacyTail = %+v, %v, %v", tail, found, err)
	}

	// Without a legacy tail, LockedSummary returns the locked row.
	if _, err := surrealdb.Query[any](ctx, s.db,
		`DELETE type::record($id);`, map[string]any{"id": tail.ID}); err != nil {
		t.Fatalf("delete tail: %v", err)
	}
	got, found, err = s.LockedSummary(ctx, session.ID)
	if err != nil || !found {
		t.Fatalf("LockedSummary(after delete) = %+v, %v, %v", got, found, err)
	}
	if got.LegacyTailPending || got.ToSeq != 10 || got.Content != "locked summary" || !got.Locked || got.Version != 1 {
		t.Fatalf("LockedSummary(locked only) = %+v", got)
	}
	if got.Kind != "summary" || got.PromptVersion != "summary-v1" || got.WatermarkPct != 60 || got.InputHash != "h" {
		t.Fatalf("locked fields not decoded: %+v", got)
	}
	if got.StubMap == nil || len(got.StubMap) != 0 {
		t.Fatalf("stub_map [] should decode to an empty slice, got %#v", got.StubMap)
	}
}

// TestLockedSummaryUnique: the unique index on locked_slot rejects a second
// locked row for the same session.
func TestLockedSummaryUnique(t *testing.T) {
	s, ctx := freshTestStore(t)
	session, err := s.CreateSession(ctx, "唯一锁定")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 1, to_seq = 5,
			content = 'one', turns = 1, model = 'm', version = 1, locked = true, locked_slot = $sid, kind = 'summary';`,
		map[string]any{"sid": session.ID}); err != nil {
		t.Fatalf("insert locked row: %v", err)
	}
	_, err = surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 6, to_seq = 9,
			content = 'two', turns = 1, model = 'm', version = 2, locked = true, locked_slot = $sid, kind = 'summary';`,
		map[string]any{"sid": session.ID})
	if err == nil || !strings.Contains(err.Error(), "conversation_summary_locked_slot") {
		t.Fatalf("second locked row error = %v, want unique index rejection", err)
	}
}

// TestMigration0012BackfillAndReplay: apply 0012 to a database that already
// holds pre-0012 conversation_summary rows and sessions; check the backfill,
// then replay 0012 and require zero affected rows.
func TestMigration0012BackfillAndReplay(t *testing.T) {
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
		Database:  "migration_0012_test",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() {
		// Leave no state behind: drop the throwaway namespace.
		_, _ = surrealdb.Query[any](context.Background(), s.db, "REMOVE NAMESPACE silphium_test;", nil)
		_ = s.Close(context.Background())
	})

	// Fresh database: apply every migration BEFORE 0012.
	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("Migrations: %v", err)
	}
	var pre, m0012 []string
	for _, m := range migrations {
		switch {
		case strings.HasSuffix(m.Name, "0012_context_lock.surql"):
			m0012 = SplitStatements(m.SQL)
		case strings.Contains(m.Name, "0012"):
			t.Fatalf("unexpected 0012 file name %s", m.Name)
		case len(m0012) == 0:
			pre = append(pre, SplitStatements(m.SQL)...)
		}
	}
	if len(m0012) == 0 {
		t.Fatal("0012_context_lock.surql not embedded")
	}
	if err := applyStatements(ctx, s.db, pre); err != nil {
		t.Fatalf("apply pre-0012 schema: %v", err)
	}

	// Three sessions: x (3 summary rows, newest is row 3), y (two rows with the
	// same to_seq and created_at, larger id wins), c (no summary at all).
	exec := func(stmt string, vars map[string]any) {
		t.Helper()
		if _, err := surrealdb.Query[any](ctx, s.db, stmt, vars); err != nil {
			t.Fatalf("%v\n%s", err, stmt)
		}
	}
	exec(`CREATE session:x SET title = 'x', created_at = time::now(), archived = false;`, nil)
	exec(`CREATE session:y SET title = 'y', created_at = time::now(), archived = false;`, nil)
	exec(`CREATE session:c SET title = 'c', created_at = time::now(), archived = false;`, nil)

	exec(`CREATE conversation_summary:s1 SET session = session:x, from_seq = 1, to_seq = 5, content = 'a', turns = 2, model = 'm', created_at = time::now();`, nil)
	exec(`CREATE conversation_summary:s2 SET session = session:x, from_seq = 6, to_seq = 10, content = 'b', turns = 2, model = 'm', created_at = time::now();`, nil)
	exec(`CREATE conversation_summary:s3 SET session = session:x, from_seq = 11, to_seq = 15, content = 'c', turns = 2, model = 'm', created_at = time::now();`, nil)
	exec(`CREATE conversation_summary:s4 SET session = session:y, from_seq = 1, to_seq = 5, content = 'd', turns = 2, model = 'm', created_at = type::datetime('2026-01-01T00:00:00Z');`, nil)
	exec(`CREATE conversation_summary:s5 SET session = session:y, from_seq = 1, to_seq = 5, content = 'e', turns = 2, model = 'm', created_at = type::datetime('2026-01-01T00:00:00Z');`, nil)

	// Apply 0012. SplitStatements keeps USE NS silphium DB main; drop it so
	// this test's throwaway database stays isolated.
	seq := 0
	for _, stmt := range m0012 {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "USE ") {
			continue
		}
		seq++
		if _, err := surrealdb.Query[any](ctx, s.db, stmt, nil); err != nil {
			t.Fatalf("0012 statement %d failed: %v\n%s", seq, err, stmt)
		}
	}

	// Check backfill state.
	type row struct {
		Version    *int    `json:"version"`
		Locked     *bool   `json:"locked"`
		Kind       *string `json:"kind"`
		LockedSlot *string `json:"locked_slot"`
		ToSeq      int     `json:"to_seq"`
	}
	read := func(id string) row {
		t.Helper()
		rows, err := list[row](ctx, s.db, `SELECT version, locked, kind, locked_slot, to_seq FROM type::record($id);`, map[string]any{"id": id})
		if err != nil || len(rows) != 1 {
			t.Fatalf("read %s: %v (%d rows)", id, err, len(rows))
		}
		return rows[0]
	}
	if r := read("conversation_summary:s3"); r.Version == nil || *r.Version != 1 || r.Locked == nil || !*r.Locked || r.Kind == nil || *r.Kind != "legacy" || r.LockedSlot == nil || *r.LockedSlot != "session:x" {
		t.Fatalf("s3 (newest of x) = %+v", r)
	}
	for _, id := range []string{"conversation_summary:s1", "conversation_summary:s2"} {
		if r := read(id); r.Version == nil || *r.Version != 1 || r.Locked == nil || *r.Locked || r.LockedSlot != nil {
			t.Fatalf("%s (older of x) = %+v", id, r)
		}
	}
	// y: same to_seq and created_at; id DESC picks s5.
	if r := read("conversation_summary:s5"); r.Locked == nil || !*r.Locked || r.LockedSlot == nil || *r.LockedSlot != "session:y" {
		t.Fatalf("s5 (id tie-break) = %+v", r)
	}
	if r := read("conversation_summary:s4"); r.Locked == nil || *r.Locked {
		t.Fatalf("s4 (id tie-break loser) = %+v", r)
	}

	sess := func(id string) (int, *string) {
		t.Helper()
		rows, err := list[sessionRow](ctx, s.db, `SELECT id, title, created_at, compact_version, compact_version_at, compact_version_reason, last_sent_version FROM type::record($id);`, map[string]any{"id": id})
		if err != nil || len(rows) != 1 {
			t.Fatalf("read session %s: %v", id, err)
		}
		return rows[0].CompactVersion, rows[0].CompactVersionReason
	}
	if v, reason := sess("session:x"); v != 1 || reason == nil || *reason != "legacy" {
		t.Fatalf("session:x compact_version=%d reason=%v", v, reason)
	}
	if v, reason := sess("session:y"); v != 1 || reason == nil || *reason != "legacy" {
		t.Fatalf("session:y compact_version=%d reason=%v", v, reason)
	}
	if v, reason := sess("session:c"); v != 0 || reason != nil {
		t.Fatalf("session:c compact_version=%d reason=%v, want 0/nil", v, reason)
	}

	// Replay 0012: every UPDATE must affect zero rows.
	for _, stmt := range m0012 {
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "USE ") {
			continue
		}
		if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "UPDATE ") {
			continue
		}
		res, err := surrealdb.Query[[]any](ctx, s.db, stmt, nil)
		if err != nil {
			t.Fatalf("replay failed: %v\n%s", err, stmt)
		}
		for _, q := range *res {
			if q.Status != "OK" {
				t.Fatalf("replay status = %s", q.Status)
			}
			if len(q.Result) != 0 {
				t.Fatalf("replay affected %d rows, want 0:\n%s", len(q.Result), stmt)
			}
		}
	}
}
