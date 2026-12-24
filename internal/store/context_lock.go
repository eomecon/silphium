package store

import (
	"context"
	"errors"
	"fmt"
	"time"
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
		return tail, true, nil
	}
	if hasLocked {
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
