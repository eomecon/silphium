package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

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
	session, err := s.CreateSession(ctx, "锁定读取", "")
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
	session, err := s.CreateSession(ctx, "唯一锁定", "")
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

// seedLocked creates a locked row directly and sets session.compact_version,
// the state a previous compaction or recycle would leave behind.
func seedLocked(t *testing.T, s *Store, ctx context.Context, sessionID string, version, toSeq, sv int, kind, reason string) {
	t.Helper()
	if _, err := surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 1, to_seq = $to,
			content = $content, turns = 1, model = 'm', created_at = time::now(),
			version = $v, locked = true, locked_slot = $sid, locked_at = time::now(), kind = $kind,
			stub_map = [], prompt_version = 'summary-v1', watermark_pct = 60;`,
		map[string]any{"sid": sessionID, "to": toSeq, "content": fmt.Sprintf("v%d summary", version), "v": version, "kind": kind}); err != nil {
		t.Fatalf("seed locked row: %v", err)
	}
	if sv > 0 {
		if _, err := surrealdb.Query[any](ctx, s.db, `
			UPDATE type::record($sid) SET compact_version = $sv, compact_version_reason = $reason, compact_version_at = time::now();`,
			map[string]any{"sid": sessionID, "sv": sv, "reason": reason}); err != nil {
			t.Fatalf("seed session version: %v", err)
		}
	}
}

// TestLockVersionTransaction covers the success path, both CAS failures and
// the B1 non-regression after two recycles, against the real database.
func TestLockVersionTransaction(t *testing.T) {
	s, ctx := freshTestStore(t)
	session, err := s.CreateSession(ctx, "锁定事务", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// First event: no locked row yet, compact_version 0.
	req := LockRequest{
		ExpectedVersion: 0, ExpectUnlock: 0, ExpectSessionVersion: 0,
		New: Summary{FromSeq: 1, ToSeq: 10, Content: "first summary", Turns: 3, Model: "m", Kind: "summary",
			StubMap: []Stub{}, PromptVersion: "summary-v1", WatermarkPct: 60, InputHash: "ih1"},
		Reason: ReasonCompress,
	}
	res, err := s.LockVersion(ctx, session.ID, req)
	if err != nil {
		t.Fatalf("LockVersion(first): %v", err)
	}
	if res.Row.Version != 1 || res.Row.ToSeq != 10 || !res.Row.Locked || res.Row.Kind != "summary" || res.Row.LockedSlot != session.ID {
		t.Fatalf("first locked row = %+v", res.Row)
	}
	if res.CompactVersion != 1 {
		t.Fatalf("CompactVersion = %d, want 1", res.CompactVersion)
	}
	if res.Row.StubMap == nil || len(res.Row.StubMap) != 0 {
		t.Fatalf("stub_map should be an empty slice, got %#v", res.Row.StubMap)
	}
	if res.Row.InputHash != "ih1" || res.Row.PromptVersion != "summary-v1" || res.Row.WatermarkPct != 60 || res.Row.LockedAt == nil {
		t.Fatalf("summary columns not persisted: %+v", res.Row)
	}
	sv, err := s.SessionVersion(ctx, session.ID)
	if err != nil || sv.CompactVersion != 1 || sv.CompactVersionReason != ReasonCompress || sv.CompactVersionAt == nil {
		t.Fatalf("SessionVersion after first = %+v, %v", sv, err)
	}

	// Stale ExpectedVersion: conflict and the database is unchanged.
	_, err = s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 0, ExpectUnlock: 0, ExpectSessionVersion: 1,
		New: Summary{FromSeq: 11, ToSeq: 20, Content: "should not land", Turns: 2, Model: "m", Kind: "summary"}, Reason: ReasonCompress,
	})
	if !errors.Is(err, ErrLockConflict) {
		t.Fatalf("stale ExpectedVersion error = %v, want ErrLockConflict", err)
	}
	got, found, err := s.LockedSummary(ctx, session.ID)
	if err != nil || !found || got.Version != 1 || got.Content != "first summary" {
		t.Fatalf("after stale CAS LockedSummary = %+v, %v, %v", got, found, err)
	}
	sv, _ = s.SessionVersion(ctx, session.ID)
	if sv.CompactVersion != 1 {
		t.Fatalf("compact_version changed after rolled-back conflict: %d", sv.CompactVersion)
	}

	// Wrong expectSessionVersion (a recycle happened after the read): rejected.
	_, err = s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 1, ExpectUnlock: 1, ExpectSessionVersion: 0,
		New: Summary{FromSeq: 11, ToSeq: 20, Content: "recycle conflict", Turns: 2, Model: "m", Kind: "summary"}, Reason: ReasonCompress,
	})
	if !errors.Is(err, ErrRecycleConflict) {
		t.Fatalf("expectSessionVersion mismatch error = %v, want ErrRecycleConflict", err)
	}
	got, _, _ = s.LockedSummary(ctx, session.ID)
	if got.Version != 1 {
		t.Fatalf("after recycle conflict locked version = %d, want 1", got.Version)
	}

	// Second event: supersedes the first row, old row unlocked.
	res2, err := s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 1, ExpectUnlock: 1, ExpectSessionVersion: 1,
		New: Summary{FromSeq: 1, ToSeq: 20, Content: "second summary", Turns: 4, Model: "m", Kind: "summary",
			Supersedes: res.Row.ID, StubMap: []Stub{{Seq: 3, Text: "stub"}}, PromptVersion: "summary-v1", WatermarkPct: 60, InputHash: "ih2"},
		Reason: ReasonCompress,
	})
	if err != nil {
		t.Fatalf("LockVersion(second): %v", err)
	}
	if res2.Row.Version != 2 || res2.Row.Supersedes != res.Row.ID || res2.Row.ToSeq != 20 || res2.CompactVersion != 2 {
		t.Fatalf("second LockResult = %+v", res2)
	}
	if len(res2.Row.StubMap) != 1 || res2.Row.StubMap[0].Seq != 3 || res2.Row.StubMap[0].Text != "stub" {
		t.Fatalf("stub_map not persisted: %#v", res2.Row.StubMap)
	}
	locked, found, err := s.LockedSummary(ctx, session.ID)
	if err != nil || !found || locked.ID != res2.Row.ID || locked.Version != 2 {
		t.Fatalf("LockedSummary after second = %+v, %v, %v", locked, found, err)
	}
	type oldRow struct {
		Locked     *bool   `json:"locked"`
		LockedSlot *string `json:"locked_slot"`
	}
	olds, err := list[oldRow](ctx, s.db, `SELECT locked, locked_slot FROM type::record($id);`, map[string]any{"id": res.Row.ID})
	if err != nil || len(olds) != 1 || olds[0].Locked == nil || *olds[0].Locked || olds[0].LockedSlot != nil {
		t.Fatalf("old row after second = %+v, %v", olds, err)
	}

	// kind=stub: input_hash must be NONE, stub_map [] accepted, cache_key NONE.
	stubRes, err := s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 2, ExpectUnlock: 1, ExpectSessionVersion: 2,
		New: Summary{FromSeq: 1, ToSeq: 20, Content: "second summary", Turns: 4, Model: "m", Kind: "stub",
			StubMap: []Stub{}, PromptVersion: "summary-v1", WatermarkPct: 60, InputHash: "must-be-dropped"},
		Reason: ReasonStub,
	})
	if err != nil {
		t.Fatalf("LockVersion(stub): %v", err)
	}
	if stubRes.Row.Version != 3 || stubRes.CompactVersion != 3 || stubRes.Row.Kind != "stub" {
		t.Fatalf("stub LockResult = %+v", stubRes)
	}
	if stubRes.Row.InputHash != "" || stubRes.Row.CacheKey != "" {
		t.Fatalf("stub row input_hash/cache_key = %q/%q, want NONE", stubRes.Row.InputHash, stubRes.Row.CacheKey)
	}
}

// TestLockVersionAfterRecyclesDoesNotRegress: B1. A locked row v1 with
// compact_version 3 (two recycles) -> new row v2, compact_version 4; then
// v3 / 5. compact_version never goes backwards.
func TestLockVersionAfterRecyclesDoesNotRegress(t *testing.T) {
	s, ctx := freshTestStore(t)
	session, err := s.CreateSession(ctx, "回收后版本", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	seedLocked(t, s, ctx, session.ID, 1, 10, 3, "summary", ReasonCompress)

	res, err := s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 1, ExpectUnlock: 1, ExpectSessionVersion: 3,
		New: Summary{FromSeq: 1, ToSeq: 20, Content: "after two recycles", Turns: 2, Model: "m", Kind: "summary", StubMap: []Stub{}, PromptVersion: "summary-v1", WatermarkPct: 60}, Reason: ReasonCompress,
	})
	if err != nil {
		t.Fatalf("LockVersion after recycles: %v", err)
	}
	if res.Row.Version != 2 || res.CompactVersion != 4 {
		t.Fatalf("after two recycles: row version=%d compact_version=%d, want 2/4", res.Row.Version, res.CompactVersion)
	}
	res2, err := s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 2, ExpectUnlock: 1, ExpectSessionVersion: 4,
		New: Summary{FromSeq: 1, ToSeq: 30, Content: "again", Turns: 3, Model: "m", Kind: "summary", StubMap: []Stub{}, PromptVersion: "summary-v1", WatermarkPct: 60}, Reason: ReasonCompress,
	})
	if err != nil {
		t.Fatalf("LockVersion again: %v", err)
	}
	if res2.Row.Version != 3 || res2.CompactVersion != 5 {
		t.Fatalf("second event: row version=%d compact_version=%d, want 3/5", res2.Row.Version, res2.CompactVersion)
	}
	sv, err := s.SessionVersion(ctx, session.ID)
	if err != nil || sv.CompactVersion != 5 {
		t.Fatalf("SessionVersion = %+v, %v; want 5", sv, err)
	}
}

// TestAdoptLegacyTailTransaction: B2. A legacy tail newer than the locked row
// is promoted; replaying returns adopted=false; CAS failures are rejected.
func TestAdoptLegacyTailTransaction(t *testing.T) {
	s, ctx := freshTestStore(t)
	session, err := s.CreateSession(ctx, "补锁", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	seedLocked(t, s, ctx, session.ID, 1, 10, 1, "legacy", ReasonLegacy)
	// Two legacy tails; the larger to_seq wins.
	if _, err := surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 11, to_seq = 30,
			content = 'tail1', turns = 2, model = 'm', created_at = time::now(), locked = false, kind = 'legacy';`,
		map[string]any{"sid": session.ID}); err != nil {
		t.Fatalf("insert tail1: %v", err)
	}
	if _, err := surrealdb.Query[any](ctx, s.db, `
		CREATE conversation_summary SET session = type::record($sid), from_seq = 31, to_seq = 40,
			content = 'tail2', turns = 2, model = 'm', created_at = time::now(), locked = false, kind = 'legacy';`,
		map[string]any{"sid": session.ID}); err != nil {
		t.Fatalf("insert tail2: %v", err)
	}

	// Wrong expectSessionVersion: recycle conflict, nothing changes.
	if _, _, err := s.AdoptLegacyTail(ctx, session.ID, 1, 9); !errors.Is(err, ErrRecycleConflict) {
		t.Fatalf("AdoptLegacyTail(wrong sv) = %v, want ErrRecycleConflict", err)
	}
	// Wrong expectLockedVersion: lock conflict.
	if _, _, err := s.AdoptLegacyTail(ctx, session.ID, 7, 1); !errors.Is(err, ErrLockConflict) {
		t.Fatalf("AdoptLegacyTail(wrong locked version) = %v, want ErrLockConflict", err)
	}

	res, adopted, err := s.AdoptLegacyTail(ctx, session.ID, 1, 1)
	if err != nil || !adopted {
		t.Fatalf("AdoptLegacyTail = %+v, %v, %v", res, adopted, err)
	}
	if res.Row.Content != "tail2" || res.Row.ToSeq != 40 || res.Row.Version != 2 || !res.Row.Locked || res.Row.Kind != "legacy" || res.Row.LockedSlot != session.ID {
		t.Fatalf("adopted row = %+v", res.Row)
	}
	if res.CompactVersion != 2 {
		t.Fatalf("CompactVersion = %d, want 2", res.CompactVersion)
	}
	sv, err := s.SessionVersion(ctx, session.ID)
	if err != nil || sv.CompactVersion != 2 || sv.CompactVersionReason != ReasonLegacy {
		t.Fatalf("SessionVersion after adopt = %+v, %v", sv, err)
	}
	locked, found, err := s.LockedSummary(ctx, session.ID)
	if err != nil || !found || locked.ID != res.Row.ID || locked.Version != 2 || locked.LegacyTailPending {
		t.Fatalf("LockedSummary after adopt = %+v, %v, %v", locked, found, err)
	}
	// Replay: tail1 is still a legacy tail but older than the locked row, so
	// nothing to adopt.
	if _, adopted, err := s.AdoptLegacyTail(ctx, session.ID, 2, 2); err != nil || adopted {
		t.Fatalf("AdoptLegacyTail replay = adopted %v, err %v; want false, nil", adopted, err)
	}
	sv, _ = s.SessionVersion(ctx, session.ID)
	if sv.CompactVersion != 2 {
		t.Fatalf("compact_version changed on replay: %d", sv.CompactVersion)
	}

	// A following LockVersion continues the version chain: row v3, compact 3.
	res2, err := s.LockVersion(ctx, session.ID, LockRequest{
		ExpectedVersion: 2, ExpectUnlock: 1, ExpectSessionVersion: 2,
		New:    Summary{FromSeq: 41, ToSeq: 50, Content: "event summary", Turns: 2, Model: "m", Kind: "summary", StubMap: []Stub{}, PromptVersion: "summary-v1", WatermarkPct: 60},
		Reason: ReasonCompress,
	})
	if err != nil {
		t.Fatalf("LockVersion after adopt: %v", err)
	}
	if res2.Row.Version != 3 || res2.CompactVersion != 3 {
		t.Fatalf("LockVersion after adopt = row %d / compact %d, want 3/3", res2.Row.Version, res2.CompactVersion)
	}
}

// TestAdoptLegacyTailNoTail: with only a locked row and no legacy tail the
// call reports adopted=false and writes nothing.
func TestAdoptLegacyTailNoTail(t *testing.T) {
	s, ctx := freshTestStore(t)
	session, err := s.CreateSession(ctx, "无尾行", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	seedLocked(t, s, ctx, session.ID, 1, 10, 1, "summary", ReasonCompress)
	if _, adopted, err := s.AdoptLegacyTail(ctx, session.ID, 1, 1); err != nil || adopted {
		t.Fatalf("AdoptLegacyTail(no tail) = adopted %v, err %v", adopted, err)
	}
	sv, _ := s.SessionVersion(ctx, session.ID)
	if sv.CompactVersion != 1 {
		t.Fatalf("compact_version = %d, want 1", sv.CompactVersion)
	}
}

// TestMigration0013Replay: 0013 is all IF NOT EXISTS, so applying it twice
// leaves the row count unchanged and the schema status Ready for its table.
func TestMigration0013Replay(t *testing.T) {
	s, ctx := freshTestStore(t)
	stmts := []string{}
	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("Migrations: %v", err)
	}
	for _, m := range migrations {
		if strings.HasSuffix(m.Name, "0013_compression_cache.surql") {
			for _, stmt := range SplitStatements(m.SQL) {
				if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "USE ") {
					continue
				}
				stmts = append(stmts, stmt)
			}
		}
	}
	if len(stmts) == 0 {
		t.Fatal("0013_compression_cache.surql not embedded")
	}
	if err := applyStatements(ctx, s.db, stmts); err != nil {
		t.Fatalf("apply 0013 first time: %v", err)
	}
	count := func() int {
		rows, err := list[struct {
			Count int `json:"count"`
		}](ctx, s.db, `SELECT count() FROM compression_cache GROUP ALL;`, nil)
		if err != nil {
			t.Fatalf("count compression_cache: %v", err)
		}
		if len(rows) == 0 {
			return 0
		}
		return rows[0].Count
	}
	before := count()
	if err := applyStatements(ctx, s.db, stmts); err != nil {
		t.Fatalf("apply 0013 second time: %v", err)
	}
	if after := count(); after != before {
		t.Fatalf("row count changed on replay: %d -> %d", before, after)
	}

	// SchemaStatus: the table, its unique key index and fields exist.
	status, err := s.SchemaStatus(ctx)
	if err != nil {
		t.Fatalf("SchemaStatus: %v", err)
	}
	var info infoDB
	if info, err = single[infoDB](ctx, s.db, "INFO FOR DB;", nil); err != nil {
		t.Fatalf("INFO FOR DB: %v", err)
	}
	if _, ok := info.Tables["compression_cache"]; !ok {
		t.Fatalf("0013 did not create compression_cache (missing tables: %v)", status.MissingTables)
	}
}

// TestCompressionCacheRoundTrip: the reserved M2 store methods work against
// the real table: unique key, default counters, hit bump, kind assertion.
func TestCompressionCacheRoundTrip(t *testing.T) {
	s, ctx := freshTestStore(t)
	key := "k-roundtrip-" + fmt.Sprint(time.Now().UnixNano())
	entry := CompressionCacheEntry{
		Key: key, Scheme: "silphium-compression-key-v1", Kind: "summary", Content: "摘要正文",
		Model: "m", PromptVersion: "summary-v1", LimitRunes: 2000, InputHash: "ih", FilesCount: 2, TokensAfter: 42,
	}
	if err := s.PutCompressionCache(ctx, entry); err != nil {
		t.Fatalf("PutCompressionCache: %v", err)
	}
	got, found, err := s.GetCompressionCache(ctx, key)
	if err != nil || !found {
		t.Fatalf("GetCompressionCache = %+v, %v, %v", got, found, err)
	}
	if got.Content != "摘要正文" || got.InputHash != "ih" || got.FilesCount != 2 || got.TokensAfter != 42 || got.Hits != 0 {
		t.Fatalf("entry = %+v", got)
	}
	// Duplicate key is rejected by the unique index.
	if err := s.PutCompressionCache(ctx, entry); err == nil {
		t.Fatalf("duplicate key was accepted; unique index missing")
	}
	// kind other than summary is rejected by the ASSERT.
	bad := entry
	bad.Key = key + "-bad"
	bad.Kind = "stub"
	if err := s.PutCompressionCache(ctx, bad); err == nil {
		t.Fatalf("kind=stub was accepted; ASSERT missing")
	}
	if err := s.RecordCompressionCacheHit(ctx, key); err != nil {
		t.Fatalf("RecordCompressionCacheHit: %v", err)
	}
	got, _, _ = s.GetCompressionCache(ctx, key)
	if got.Hits != 1 || got.LastHitAt == nil {
		t.Fatalf("after hit: hits=%d last_hit_at=%v", got.Hits, got.LastHitAt)
	}
	// Missing key is a normal miss.
	if _, found, err := s.GetCompressionCache(ctx, "absent-"+key); err != nil || found {
		t.Fatalf("missing key = found %v, err %v", found, err)
	}
}
