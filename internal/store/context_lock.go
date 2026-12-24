package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// Context version reasons written to session.compact_version_reason.
const (
	ReasonCompress = "compress"
	ReasonStub     = "stub"
	ReasonManual   = "manual"
	ReasonRecycle  = "recycle"
	ReasonLegacy   = "legacy"
)

// ErrLockConflict is returned when a locked write loses the CAS: the locked
// row changed since it was read, the expected unlock count did not match, or
// the legacy tail was adopted by another writer first.
var ErrLockConflict = errors.New("compact: lock conflict")

// ErrRecycleConflict is returned when session.compact_version changed since
// it was read (a recycle, or another writer), so the write is abandoned.
var ErrRecycleConflict = errors.New("compact: recycle conflict")

// SessionVersion is the compact_version view of a session.
type SessionVersion struct {
	CompactVersion       int
	CompactVersionAt     *time.Time
	CompactVersionReason string
	LastSentVersion      *int
}

// LockRequest is the input of LockVersion. It mirrors compact.LockRequest;
// the CLI adapter maps one to the other.
type LockRequest struct {
	// ExpectedVersion is the version of the locked row read before this
	// write; 0 when there was none.
	ExpectedVersion int
	// ExpectUnlock is the number of rows expected to be unlocked: 1 when a
	// locked row existed, 0 otherwise.
	ExpectUnlock int
	// ExpectSessionVersion is session.compact_version read before this write
	// (0 when absent). Always checked (M1).
	ExpectSessionVersion int
	// New carries the row fields; Version is assigned by the store as
	// MaxVersion+1.
	New Summary
	// Reason is the session.compact_version_reason to write.
	Reason string
}

// LockResult is what LockVersion and AdoptLegacyTail return: the row written
// and the session context version after the write.
type LockResult struct {
	Row            Summary
	CompactVersion int
}

// LockedSummary returns the locked version of a session with the largest
// to_seq (B2). If a legacy tail row (locked=false and version IS NONE) has a
// larger to_seq than the locked row, or there is no locked row, the tail is
// returned with Summary.LegacyTailPending=true so the caller sends it as-is
// within budget and adopts it before the next event. found is false when
// there is neither a locked row nor a legacy tail.
func (s *Store) LockedSummary(ctx context.Context, sessionID string) (Summary, bool, error) {
	locked, hasLocked, err := s.lockedRow(ctx, sessionID)
	if err != nil {
		return Summary{}, false, err
	}
	tail, hasTail, err := s.LegacyTail(ctx, sessionID)
	if err != nil {
		return Summary{}, false, err
	}
	if hasTail && (!hasLocked || tail.ToSeq > locked.ToSeq) {
		tail.LegacyTailPending = true
		if hasLocked {
			tail.LockedBaseVersion = locked.Version
		}
		return tail, true, nil
	}
	if hasLocked {
		locked.LockedBaseVersion = locked.Version
		return locked, true, nil
	}
	return Summary{}, false, nil
}

// lockedRow reads the single locked row of a session (the unique index
// conversation_summary_locked_slot guarantees at most one).
func (s *Store) lockedRow(ctx context.Context, sessionID string) (Summary, bool, error) {
	rows, err := list[summaryRow](ctx, s.db, `
		SELECT `+summaryColumns+`
		FROM conversation_summary
		WHERE session = type::record($sid) AND locked = true
		ORDER BY to_seq DESC, version DESC LIMIT 1;`,
		map[string]any{"sid": sessionID})
	if err != nil {
		return Summary{}, false, fmt.Errorf("读取锁定版本失败: %w", err)
	}
	if len(rows) == 0 {
		return Summary{}, false, nil
	}
	return rows[0].summary(), true, nil
}

// LegacyTail returns the newest legacy tail row: locked=false, version NONE,
// written by legacy mode after 0012. found is false when there is none. The
// comparison against the locked row happens in LockedSummary; this function
// only finds the newest candidate for AdoptLegacyTail and the B2 check.
func (s *Store) LegacyTail(ctx context.Context, sessionID string) (Summary, bool, error) {
	rows, err := list[summaryRow](ctx, s.db, `
		SELECT `+summaryColumns+`
		FROM conversation_summary
		WHERE session = type::record($sid) AND locked = false AND version IS NONE
		ORDER BY to_seq DESC, created_at DESC, id DESC LIMIT 1;`,
		map[string]any{"sid": sessionID})
	if err != nil {
		return Summary{}, false, fmt.Errorf("读取 legacy 尾行失败: %w", err)
	}
	if len(rows) == 0 {
		return Summary{}, false, nil
	}
	return rows[0].summary(), true, nil
}

// SessionVersion returns the context version fields of a session. A missing
// session reads as zero values (compact_version 0) rather than an error, so a
// caller can treat "no version yet" and "session row absent" the same way.
func (s *Store) SessionVersion(ctx context.Context, sessionID string) (SessionVersion, error) {
	rows, err := list[sessionRow](ctx, s.db, `
		SELECT id, title, created_at, last_active_at, archived, archived_at, archived_summary,
		       compact_version, compact_version_at, compact_version_reason, last_sent_version
		FROM type::record($sid) LIMIT 1;`,
		map[string]any{"sid": sessionID})
	if err != nil {
		return SessionVersion{}, fmt.Errorf("读取会话版本失败: %w", err)
	}
	if len(rows) == 0 {
		return SessionVersion{}, nil
	}
	r := rows[0]
	out := SessionVersion{
		CompactVersion:   r.CompactVersion,
		CompactVersionAt: r.CompactVersionAt,
		LastSentVersion:  r.LastSentVersion,
	}
	if r.CompactVersionReason != nil {
		out.CompactVersionReason = *r.CompactVersionReason
	}
	return out, nil
}

// txFailure inspects a QueryRaw result for the first statement that did not
// succeed, and maps the server text to the sentinel errors the compactor
// switches on. transport errors are returned as-is by QueryRaw before this.
func txFailure(queries []surrealdb.QueryStmt) error {
	for i := range queries {
		q := &queries[i]
		if q.Result.Status == "OK" {
			continue
		}
		var msg string
		if err := q.GetResult(&msg); err != nil || msg == "" {
			msg = fmt.Sprintf("status %s", q.Result.Status)
		}
		switch {
		case strings.Contains(msg, "lock_conflict"), strings.Contains(msg, "version_conflict"):
			return fmt.Errorf("%w: %s", ErrLockConflict, msg)
		case strings.Contains(msg, "recycle_conflict"):
			return fmt.Errorf("%w: %s", ErrRecycleConflict, msg)
		}
	}
	// No known conflict marker: report the first statement that actually
	// carries an error message. In a failed transaction the server answers
	// "The query was not executed due to a failed transaction" for every
	// statement, so the real message is the one that differs from that.
	fallback := ""
	for i := range queries {
		q := &queries[i]
		if q.Result.Status == "OK" {
			continue
		}
		var msg string
		if err := q.GetResult(&msg); err != nil || msg == "" {
			msg = fmt.Sprintf("status %s", q.Result.Status)
		}
		if strings.Contains(msg, "not executed due to a failed transaction") {
			if fallback == "" {
				fallback = msg
			}
			continue
		}
		return fmt.Errorf("锁定写入失败（第 %d 条语句）: %s", i+1, msg)
	}
	if fallback != "" {
		return fmt.Errorf("锁定写入失败: %s", fallback)
	}
	return nil
}

// decodeLockResult reads the RETURN $row result of a successful transaction.
func decodeLockResult(queries []surrealdb.QueryStmt) (summaryRow, error) {
	var rows []summaryRow
	if err := queries[len(queries)-1].GetResult(&rows); err != nil {
		return summaryRow{}, err
	}
	if len(rows) == 0 {
		return summaryRow{}, fmt.Errorf("锁定写入没有返回行")
	}
	return rows[0], nil
}

// LockVersion atomically unlocks the current locked row, inserts the new
// locked row and bumps session.compact_version (design 4.5). The new row's
// version is MaxVersion+1 (row sequence), while compact_version becomes the
// previously read SV+1 (context version, B1) - the two are different numbers
// after a recycle. Returns ErrLockConflict when the CAS on the locked row
// fails, ErrRecycleConflict when compact_version changed under it.
func (s *Store) LockVersion(ctx context.Context, sessionID string, req LockRequest) (LockResult, error) {
	newRow := req.New
	reason := req.Reason
	if reason == "" {
		reason = ReasonCompress
	}
	if newRow.Kind == "" {
		newRow.Kind = "summary"
	}
	// Nested IF does not parse inside an object literal on SurrealDB 4.0.2
	// (probed), so the stub kind forces the NONE input hash on the Go side
	// and the SQL keeps one IF level (the design's documented fallback).
	inputHash := noneIfEmpty(newRow.InputHash)
	if newRow.Kind == "stub" {
		inputHash = "NONE"
	}
	stubMap := newRow.StubMap
	if stubMap == nil {
		stubMap = []Stub{}
	}
	vars := map[string]any{
		"sid":                  sessionID,
		"prev":                 req.ExpectedVersion,
		"expectUnlock":         req.ExpectUnlock,
		"expectSessionVersion": req.ExpectSessionVersion,
		"from":                 newRow.FromSeq,
		"to":                   newRow.ToSeq,
		"content":              newRow.Content,
		"turns":                newRow.Turns,
		"focus":                noneIfEmpty(newRow.Focus),
		"model":                newRow.Model,
		"supersedes":           noneIfEmpty(newRow.Supersedes),
		"kind":                 newRow.Kind,
		"stubMap":              stubMap,
		"inputHash":            inputHash,
		"cacheKey":             noneIfEmpty(newRow.CacheKey),
		"promptVersion":        newRow.PromptVersion,
		"watermark":            newRow.WatermarkPct,
		"filesHash":            noneIfEmpty(newRow.FilesHash),
		"reason":               reason,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION`, Vars: vars},
		{SQL: `LET $old = (UPDATE conversation_summary SET locked = false, locked_slot = NONE
			WHERE session = type::record($sid) AND locked = true AND version = $prev RETURN BEFORE)`, Vars: vars},
		{SQL: `IF array::len($old) != $expectUnlock { THROW 'lock_conflict' }`, Vars: vars},
		{SQL: `IF array::len((SELECT VALUE id FROM conversation_summary WHERE session = type::record($sid) AND locked = true)) != 0 { THROW 'lock_conflict' }`, Vars: vars},
		{SQL: `LET $sv = (SELECT VALUE compact_version FROM type::record($sid))[0] ?? 0`, Vars: vars},
		{SQL: `IF $sv != $expectSessionVersion { THROW 'recycle_conflict' }`, Vars: vars},
		{SQL: `LET $mx = array::max((SELECT VALUE version FROM conversation_summary WHERE session = type::record($sid) AND version != NONE) ?? []) ?? 0`, Vars: vars},
		{SQL: `IF $mx > $sv { THROW 'version_conflict' }`, Vars: vars},
		{SQL: `LET $newVersion = $mx + 1`, Vars: vars},
		{SQL: `LET $newCompact = $sv + 1`, Vars: vars},
		{SQL: `LET $row = (INSERT INTO conversation_summary {
			session: type::record($sid), from_seq: $from, to_seq: $to, content: $content, turns: $turns,
			focus: IF $focus = 'NONE' THEN NONE ELSE $focus END, model: $model,
			supersedes: IF $supersedes = 'NONE' THEN NONE ELSE type::record($supersedes) END,
			created_at: time::now(), version: $newVersion, locked: true, locked_at: time::now(),
			locked_slot: $sid, kind: $kind, stub_map: $stubMap,
			input_hash: IF $inputHash = 'NONE' THEN NONE ELSE $inputHash END,
			cache_key: IF $cacheKey = 'NONE' THEN NONE ELSE $cacheKey END,
			prompt_version: $promptVersion, watermark_pct: $watermark,
			files_hash: IF $filesHash = 'NONE' THEN NONE ELSE $filesHash END
		} RETURN AFTER)`, Vars: vars},
		{SQL: `UPDATE type::record($sid) SET compact_version = $newCompact, compact_version_reason = $reason, compact_version_at = time::now()`, Vars: vars},
		{SQL: `COMMIT TRANSACTION`, Vars: vars},
		{SQL: `RETURN $row`, Vars: vars},
	}
	if err := surrealdb.QueryRaw(ctx, s.db, &queries); err != nil {
		return LockResult{}, fmt.Errorf("锁定写入事务失败: %w", err)
	}
	if err := txFailure(queries); err != nil {
		return LockResult{}, err
	}
	row, err := decodeLockResult(queries)
	if err != nil {
		// Fallback: read the locked row back (design 4.5).
		got, found, rerr := s.lockedRow(ctx, sessionID)
		if rerr != nil || !found {
			return LockResult{}, fmt.Errorf("锁定写入已提交但读取新行失败: %v (%v)", err, rerr)
		}
		sv, verr := s.SessionVersion(ctx, sessionID)
		if verr != nil {
			return LockResult{}, verr
		}
		return LockResult{Row: got, CompactVersion: sv.CompactVersion}, nil
	}
	rowSummary := row.summary()
	rowSummary.LegacyTailPending = false
	return LockResult{
		Row:            rowSummary,
		CompactVersion: req.ExpectSessionVersion + 1,
	}, nil
}

// AdoptLegacyTail atomically promotes the newest legacy tail row to the
// locked row (design 3.4, B2): version = MaxVersion+1, locked_slot = session,
// kind stays 'legacy', the old locked row is unlocked, and compact_version is
// bumped with reason 'legacy'. expectLockedVersion (0 when there is no locked
// row) and expectSessionVersion are CAS guards. adopted=false means there is
// no legacy tail left to adopt; nothing is written then. ErrLockConflict /
// ErrRecycleConflict are returned on a CAS mismatch.
func (s *Store) AdoptLegacyTail(ctx context.Context, sessionID string, expectLockedVersion, expectSessionVersion int) (LockResult, bool, error) {
	// Find the candidate first: the transaction needs its id. LegacyTail is
	// the exported read used for this, consistent with the design note.
	tail, found, err := s.LegacyTail(ctx, sessionID)
	if err != nil {
		return LockResult{}, false, err
	}
	if !found {
		return LockResult{}, false, nil
	}
	// B2: only adopt when the tail is actually newer than the locked row (or
	// there is no locked row). Otherwise there is nothing to adopt.
	locked, hasLocked, err := s.lockedRow(ctx, sessionID)
	if err != nil {
		return LockResult{}, false, err
	}
	if hasLocked && tail.ToSeq <= locked.ToSeq {
		return LockResult{}, false, nil
	}
	expectUnlock := 0
	if hasLocked {
		expectUnlock = 1
	}
	if hasLocked && locked.Version != expectLockedVersion {
		return LockResult{}, false, fmt.Errorf("%w: 锁定行 version=%d, 期望 %d", ErrLockConflict, locked.Version, expectLockedVersion)
	}
	if !hasLocked && expectLockedVersion != 0 {
		return LockResult{}, false, fmt.Errorf("%w: 无锁定行, 期望 version %d", ErrLockConflict, expectLockedVersion)
	}
	vars := map[string]any{
		"sid":                  sessionID,
		"adoptID":              tail.ID,
		"prev":                 expectLockedVersion,
		"expectUnlock":         expectUnlock,
		"expectSessionVersion": expectSessionVersion,
	}
	queries := []surrealdb.QueryStmt{
		{SQL: `BEGIN TRANSACTION`, Vars: vars},
		{SQL: `LET $old = (UPDATE conversation_summary SET locked = false, locked_slot = NONE
			WHERE session = type::record($sid) AND locked = true AND version = $prev RETURN BEFORE)`, Vars: vars},
		{SQL: `IF array::len($old) != $expectUnlock { THROW 'lock_conflict' }`, Vars: vars},
		{SQL: `LET $sv = (SELECT VALUE compact_version FROM type::record($sid))[0] ?? 0`, Vars: vars},
		{SQL: `IF $sv != $expectSessionVersion { THROW 'recycle_conflict' }`, Vars: vars},
		{SQL: `LET $mx = array::max((SELECT VALUE version FROM conversation_summary WHERE session = type::record($sid) AND version != NONE) ?? []) ?? 0`, Vars: vars},
		{SQL: `LET $newVersion = $mx + 1`, Vars: vars},
		{SQL: `LET $adopted = (UPDATE type::record($adoptID) SET locked = true, locked_slot = $sid, version = $newVersion, locked_at = time::now()
			WHERE locked = false AND version IS NONE RETURN AFTER)`, Vars: vars},
		{SQL: `IF array::len($adopted) != 1 { THROW 'lock_conflict' }`, Vars: vars},
		{SQL: `UPDATE type::record($sid) SET compact_version = $sv + 1, compact_version_reason = 'legacy', compact_version_at = time::now()`, Vars: vars},
		{SQL: `COMMIT TRANSACTION`, Vars: vars},
		{SQL: `RETURN $adopted`, Vars: vars},
	}
	if err := surrealdb.QueryRaw(ctx, s.db, &queries); err != nil {
		return LockResult{}, false, fmt.Errorf("legacy 补锁事务失败: %w", err)
	}
	if err := txFailure(queries); err != nil {
		return LockResult{}, false, err
	}
	var rows []summaryRow
	if err := queries[len(queries)-1].GetResult(&rows); err != nil || len(rows) == 0 {
		// Fallback: read the locked row and session version back.
		got, ok, rerr := s.lockedRow(ctx, sessionID)
		if rerr != nil || !ok {
			return LockResult{}, false, fmt.Errorf("legacy 补锁已提交但读取新行失败: %v (%v)", err, rerr)
		}
		sv, verr := s.SessionVersion(ctx, sessionID)
		if verr != nil {
			return LockResult{}, false, verr
		}
		return LockResult{Row: got, CompactVersion: sv.CompactVersion}, true, nil
	}
	row := rows[0].summary()
	row.LegacyTailPending = false
	sv, err := s.SessionVersion(ctx, sessionID)
	if err != nil {
		return LockResult{}, false, err
	}
	return LockResult{Row: row, CompactVersion: sv.CompactVersion}, true, nil
}

// noneIfEmpty maps an empty string to the "NONE" sentinel the transaction
// SQL recognises for nullable option fields (Go nil cannot be sent for those
// in a SCHEMAFULL transaction).
func noneIfEmpty(s string) string {
	if s == "" {
		return "NONE"
	}
	return s
}
