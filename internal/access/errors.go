package access

import (
	"errors"
	"fmt"
)

var (
	ErrNotFound            = errors.New("access 记录不存在")
	ErrValidation          = errors.New("access 参数无效")
	ErrExists              = errors.New("access 记录已存在")
	ErrDenied              = errors.New("access 被策略拒绝")
	ErrApprovalRequired    = errors.New("access 需要人工审批")
	ErrApprovalRejected    = errors.New("access 审批被拒绝")
	ErrHostKeyUntrusted    = errors.New("SSH 主机密钥尚未信任")
	ErrHostKeyMismatch     = errors.New("SSH 主机密钥与已信任记录不匹配")
	ErrHostKeyRejected     = errors.New("SSH 主机密钥已被拒绝")
	ErrSecretUnavailable   = errors.New("access 密钥无法解析")
	ErrConnectFailed       = errors.New("连接失败")
	ErrExecFailed          = errors.New("执行失败")
	ErrRecordingFailed     = errors.New("access 录像写入失败")
	ErrTimeout             = errors.New("access 会话超时")
	ErrOutputLimit         = errors.New("access 输出超过模型摘要上限")
	ErrRecordingLimit      = errors.New("access 会话超过录像上限")
	ErrSessionClosed       = errors.New("access 会话已结束")
	ErrUnsupportedProtocol = errors.New("access 协议或模式尚未支持")
	ErrConflict            = errors.New("access 状态冲突")
)

type HostKeyError struct {
	Err                error
	Address            string
	Algorithm          string
	Fingerprint        string
	TrustedFingerprint string
}

func (e *HostKeyError) Error() string {
	if e == nil || e.Err == nil {
		return "SSH 主机密钥校验失败"
	}
	if e.TrustedFingerprint != "" {
		return fmt.Sprintf("%s: %s (%s), trusted %s", e.Err.Error(), e.Address, e.Fingerprint, e.TrustedFingerprint)
	}
	if e.Address != "" && e.Fingerprint != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Err.Error(), e.Address, e.Fingerprint)
	}
	return e.Err.Error()
}

func (e *HostKeyError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ErrorKind maps a sentinel error to the stable kind stored in sessions and
// returned over HTTP/MCP. Unknown errors stay generic so secret values from
// lower layers never leak through diagnostics.
func ErrorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrValidation):
		return "validation"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrExists):
		return "exists"
	case errors.Is(err, ErrApprovalRejected):
		return "approval_rejected"
	case errors.Is(err, ErrApprovalRequired):
		return "approval_required"
	case errors.Is(err, ErrHostKeyUntrusted):
		return "host_key_untrusted"
	case errors.Is(err, ErrHostKeyMismatch):
		return "host_key_mismatch"
	case errors.Is(err, ErrHostKeyRejected):
		return "host_key_rejected"
	case errors.Is(err, ErrSecretUnavailable):
		return "secret_unavailable"
	case errors.Is(err, ErrDenied):
		return "denied"
	case errors.Is(err, ErrTimeout):
		return "timeout"
	case errors.Is(err, ErrRecordingLimit):
		return "recording_limit"
	case errors.Is(err, ErrRecordingFailed):
		return "recording_failed"
	case errors.Is(err, ErrExecFailed):
		return "exec_failed"
	case errors.Is(err, ErrOutputLimit):
		return "output_limit"
	case errors.Is(err, ErrSessionClosed):
		return "session_closed"
	case errors.Is(err, ErrUnsupportedProtocol):
		return "unsupported_protocol"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrConnectFailed):
		return "connect_failed"
	default:
		return "internal"
	}
}
