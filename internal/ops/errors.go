package ops

import (
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound     = errors.New("ops 记录不存在")
	ErrExists       = errors.New("ops 记录已存在")
	ErrConflict     = errors.New("ops 并发版本冲突")
	ErrImmutable    = errors.New("ops 已确认版本不可修改")
	ErrValidation   = errors.New("ops 记录校验失败")
	ErrGateConflict = errors.New("ops 确认点状态冲突")
	ErrLockConflict = errors.New("ops 目标已有运行锁")
)

// LockConflictError carries the active holder so the API can point the caller
// at the existing run instead of just refusing.
type LockConflictError struct {
	TargetKey string
	RunID     string
	ExpiresAt time.Time
}

func (e *LockConflictError) Error() string {
	return fmt.Sprintf("目标 %s 已被运行 %s 锁定到 %s", e.TargetKey, e.RunID, e.ExpiresAt.Format(time.RFC3339))
}

func (e *LockConflictError) Unwrap() error { return ErrLockConflict }

// ActiveWriteRunError reports the exact run that owns the target lock so a
// second write start can return the existing run summary.
type ActiveWriteRunError struct {
	TargetKey string
	Run       Run
}

func (e *ActiveWriteRunError) Error() string {
	return fmt.Sprintf("目标 %s 已有活跃写运行 %s（状态 %s，剧本 %s@%d）",
		e.TargetKey, e.Run.ID, e.Run.Status, e.Run.PlaybookKey, e.Run.PlaybookVersion)
}

func (e *ActiveWriteRunError) Unwrap() error { return ErrLockConflict }
