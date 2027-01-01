package access

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type ServiceOptions struct {
	DataDir          string
	MasterKey        []byte
	Secrets          *SecretProvider
	Recorder         *Recorder
	ModelOutputLimit int
	RecordingLimit   int
	ConnectTimeout   time.Duration
	ExecTimeout      time.Duration
	SessionCap       time.Duration
	ApprovalWait     time.Duration
}

type Service struct {
	store    *Store
	secrets  *SecretProvider
	recorder *Recorder

	modelOutputLimit int
	recordingLimit   int
	connectTimeout   time.Duration
	execTimeout      time.Duration
	sessionCap       time.Duration
	approvalWait     time.Duration

	mu              sync.Mutex
	approvalWaiters map[string]chan approvalDecision
	cancelFuncs     map[string]context.CancelFunc
	shuttingDown    atomic.Bool
}

type approvalDecision struct {
	decision string
	comment  string
}

// SetCMDBSecretResolver installs the cmdb:// backend on the service's secret
// provider. Call it once after wiring the CMDB service; without it cmdb://
// secret_ref values fail closed.
func (s *Service) SetCMDBSecretResolver(fn CMDBSecretResolver) {
	if s == nil || s.secrets == nil {
		return
	}
	s.secrets.SetCMDBResolver(fn)
}

func NewService(st *Store, opts ServiceOptions) (*Service, error) {
	if st == nil {
		return nil, fmt.Errorf("%w: access store 为空", ErrValidation)
	}
	if opts.DataDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("%w: 无法确定 access 数据目录", ErrSecretUnavailable)
		}
		opts.DataDir = filepath.Join(home, ".silphium", "access")
	}
	masterKey := opts.MasterKey
	if len(masterKey) == 0 {
		key, err := LoadMasterKey(opts.DataDir)
		if err != nil {
			return nil, err
		}
		masterKey = key
	}
	secrets := opts.Secrets
	if secrets == nil {
		secrets = NewSecretProvider(masterKey)
	}
	recorder := opts.Recorder
	if recorder == nil {
		var err error
		recorder, err = NewRecorder(filepath.Join(opts.DataDir, "recordings"), masterKey)
		if err != nil {
			return nil, err
		}
	}
	s := &Service{
		store: st, secrets: secrets, recorder: recorder,
		modelOutputLimit: opts.ModelOutputLimit,
		recordingLimit:   opts.RecordingLimit,
		connectTimeout:   opts.ConnectTimeout,
		execTimeout:      opts.ExecTimeout,
		sessionCap:       opts.SessionCap,
		approvalWait:     opts.ApprovalWait,
		approvalWaiters:  map[string]chan approvalDecision{},
		cancelFuncs:      map[string]context.CancelFunc{},
	}
	if s.modelOutputLimit <= 0 {
		s.modelOutputLimit = 16 * 1024
	}
	if s.recordingLimit <= 0 {
		s.recordingLimit = 8 * 1024 * 1024
	}
	if s.connectTimeout <= 0 {
		s.connectTimeout = 10 * time.Second
	}
	if s.execTimeout <= 0 {
		s.execTimeout = 120 * time.Second
	}
	if s.sessionCap <= 0 {
		s.sessionCap = 3600 * time.Second
	}
	if s.approvalWait <= 0 {
		s.approvalWait = 5 * time.Minute
	}
	return s, nil
}

func (s *Service) Init(ctx context.Context) (int, error) {
	return s.store.InterruptStaleSessions(ctx, "system")
}

func (s *Service) Shutdown() {
	s.shuttingDown.Store(true)
	s.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.cancelFuncs))
	for _, cancel := range s.cancelFuncs {
		cancels = append(cancels, cancel)
	}
	waiters := make([]chan approvalDecision, 0, len(s.approvalWaiters))
	for _, ch := range s.approvalWaiters {
		waiters = append(waiters, ch)
	}
	s.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	for _, ch := range waiters {
		select {
		case ch <- approvalDecision{decision: "cancelled", comment: "gateway shutdown"}:
		default:
		}
	}
}

func (s *Service) Targets(ctx context.Context) ([]Target, error) {
	return s.store.ListTargets(ctx)
}

func (s *Service) PutTarget(ctx context.Context, target Target, actor string) (Target, error) {
	return s.store.PutTarget(ctx, target, actor)
}

func (s *Service) Gateways(ctx context.Context) ([]Gateway, error) {
	return s.store.ListGateways(ctx)
}

func (s *Service) PutGateway(ctx context.Context, gateway Gateway, actor string) (Gateway, error) {
	return s.store.PutGateway(ctx, gateway, actor)
}

func (s *Service) Accounts(ctx context.Context, targetKey string) ([]Account, error) {
	return s.store.ListAccounts(ctx, targetKey)
}

func (s *Service) PutAccount(ctx context.Context, account Account, actor string) (Account, error) {
	return s.store.PutAccount(ctx, account, actor)
}

func (s *Service) Grants(ctx context.Context, targetKey string) ([]Grant, error) {
	return s.store.ListGrants(ctx, targetKey)
}

func (s *Service) PutGrant(ctx context.Context, grant Grant, actor string) (Grant, error) {
	return s.store.PutGrant(ctx, grant, actor)
}

func (s *Service) Session(ctx context.Context, key string) (Session, error) {
	return s.store.GetSession(ctx, key)
}

func (s *Service) Sessions(ctx context.Context, filter SessionFilter) ([]Session, error) {
	return s.store.ListSessions(ctx, filter)
}

func (s *Service) Events(ctx context.Context, sessionKey string) ([]Event, error) {
	if _, err := s.store.GetSession(ctx, sessionKey); err != nil {
		return nil, err
	}
	return s.store.ListEvents(ctx, sessionKey)
}

func (s *Service) Recording(ctx context.Context, sessionKey string) (RecordingView, error) {
	if _, err := s.store.GetSession(ctx, sessionKey); err != nil {
		return RecordingView{}, err
	}
	rec, err := s.store.GetRecording(ctx, sessionKey)
	if err != nil {
		return RecordingView{}, err
	}
	plain, err := s.recorder.Read(rec)
	if err != nil {
		return RecordingView{}, fmt.Errorf("读取录像失败: %w", err)
	}
	return RecordingView{
		SessionKey: sessionKey, Format: rec.Format, Content: string(plain),
		SHA256: rec.SHA256, Size: rec.Size, Truncated: rec.Truncated,
	}, nil
}

func (s *Service) TrustHostKey(ctx context.Context, sessionKey, actor string) (HostKey, error) {
	if strings.TrimSpace(sessionKey) == "" {
		return HostKey{}, fmt.Errorf("%w: session key 不能为空", ErrValidation)
	}
	if strings.TrimSpace(actor) == "" {
		actor = "cli"
	}
	return s.store.TrustHostKey(ctx, sessionKey, actor)
}

func (s *Service) Approve(ctx context.Context, sessionKey, actor, comment string) (Session, error) {
	if strings.TrimSpace(sessionKey) == "" {
		return Session{}, fmt.Errorf("%w: session key 不能为空", ErrValidation)
	}
	s.mu.Lock()
	_, waiting := s.approvalWaiters[sessionKey]
	s.mu.Unlock()
	if !waiting {
		return Session{}, fmt.Errorf("%w: 没有等待中的执行请求", ErrConflict)
	}
	updated, err := s.store.ApproveSession(ctx, sessionKey, actor, comment)
	if err != nil {
		return Session{}, err
	}
	s.signalApproval(sessionKey, "approved", comment)
	return updated, nil
}

func (s *Service) Reject(ctx context.Context, sessionKey, actor, reason string) (Session, error) {
	if strings.TrimSpace(sessionKey) == "" {
		return Session{}, fmt.Errorf("%w: session key 不能为空", ErrValidation)
	}
	updated, err := s.store.RejectSession(ctx, sessionKey, actor, reason)
	if err != nil {
		return Session{}, err
	}
	s.signalApproval(sessionKey, "rejected", reason)
	return updated, nil
}

func (s *Service) Cancel(ctx context.Context, sessionKey, actor, reason string) (Session, error) {
	if strings.TrimSpace(sessionKey) == "" {
		return Session{}, fmt.Errorf("%w: session key 不能为空", ErrValidation)
	}
	if strings.TrimSpace(actor) == "" {
		actor = "cli"
	}
	current, err := s.store.GetSession(ctx, sessionKey)
	if err != nil {
		return Session{}, err
	}
	switch current.Status {
	case StatusPending, StatusWaitingApproval, StatusActive:
	default:
		return Session{}, fmt.Errorf("%w: 当前状态 %s", ErrSessionClosed, current.Status)
	}
	updated, err := s.store.CancelSession(ctx, sessionKey, actor, reason)
	if err != nil {
		return Session{}, err
	}
	if current.Status == StatusWaitingApproval {
		s.signalApproval(sessionKey, "cancelled", reason)
	} else {
		s.cancelActive(sessionKey)
	}
	return updated, nil
}

func (s *Service) Exec(ctx context.Context, trace TraceContext, req ExecRequest) (ExecResult, error) {
	trace.Actor = strings.TrimSpace(trace.Actor)
	if trace.Actor == "" {
		trace.Actor = "unattributed"
	}
	req.TargetKey = strings.TrimSpace(req.TargetKey)
	req.AccountKey = strings.TrimSpace(req.AccountKey)
	req.SFTPOp = strings.ToLower(strings.TrimSpace(req.SFTPOp))
	if req.TargetKey == "" {
		return ExecResult{}, fmt.Errorf("%w: target 不能为空", ErrValidation)
	}
	if requested := strings.ToLower(strings.TrimSpace(req.Effect)); requested != "" && !validEffect(requested) {
		return ExecResult{}, fmt.Errorf("%w: effect 无效", ErrValidation)
	}
	if req.TimeoutSec < 0 || time.Duration(req.TimeoutSec)*time.Second > s.sessionCap {
		return ExecResult{}, fmt.Errorf("%w: timeout_sec 超出上限", ErrValidation)
	}
	target, err := s.store.GetTarget(ctx, req.TargetKey)
	if err != nil {
		return ExecResult{}, err
	}

	mode := requestMode(req)
	effect := normalizedRequestEffect(req)
	var protocol string
	var kubeOp *KubeOperation
	normalizedQuery := ""
	if target.Kind != TargetKindK8s && req.K8s != nil {
		return ExecResult{}, fmt.Errorf("%w: 仅 k8s 目标支持 k8s 操作", ErrValidation)
	}
	switch target.Kind {
	case TargetKindK8s:
		if req.K8s == nil {
			return ExecResult{}, fmt.Errorf("%w: k8s 目标需要 k8s 操作", ErrValidation)
		}
		if req.Query != "" || len(req.Argv) > 0 || req.Interactive || req.Shell || req.SFTP ||
			len(req.Input) > 0 || len(req.Content) > 0 || req.SFTPOp != "" ||
			req.RemotePath != "" || req.RemotePathTo != "" {
			return ExecResult{}, fmt.Errorf("%w: k8s 模式不接受 query、argv、shell、sftp 或交互参数", ErrValidation)
		}
		op, opErr := normalizeKubeOperation(req.K8s, target)
		if opErr != nil {
			return ExecResult{}, opErr
		}
		kubeOp = &op
		mode = ModeK8s
		protocol = ProtocolKubernetes
		if strings.TrimSpace(req.Effect) == "" {
			effect = kubeVerbEffect(op.Verb)
		}
	case TargetKindDB:
		if strings.TrimSpace(req.Query) == "" || strings.ContainsRune(req.Query, 0) {
			return ExecResult{}, fmt.Errorf("%w: query 不能为空", ErrValidation)
		}
		if len(req.Query) > dbMaxQueryBytes {
			return ExecResult{}, fmt.Errorf("%w: query 超过上限", ErrValidation)
		}
		if len(req.Argv) > 0 || req.Interactive || req.Shell || req.SFTP || len(req.Input) > 0 ||
			len(req.Content) > 0 || req.SFTPOp != "" || req.RemotePath != "" || req.RemotePathTo != "" {
			return ExecResult{}, fmt.Errorf("%w: query 模式不接受 argv、shell、sftp 或交互参数", ErrValidation)
		}
		analysis, aerr := analyzeSQL(target.Engine, req.Query)
		mode = ModeQuery
		protocol = dbProtocol(target.Engine)
		effect = strings.ToLower(strings.TrimSpace(req.Effect))
		if aerr != nil {
			// A multi-statement or unparseable query is a policy denial
			// (Check reports "SQL 无法识别或包含多条语句"); the denied session
			// below records it rather than rejecting before a session exists.
			normalizedQuery = ""
			if effect == "" {
				effect = EffectRead
			}
		} else {
			normalizedQuery = analysis.Normalized
			if effect == "" {
				effect = analysis.Effect
			}
		}
		if !validEffect(effect) {
			return ExecResult{}, fmt.Errorf("%w: effect 无效", ErrValidation)
		}
	case TargetKindSSH:
		if req.Query != "" {
			return ExecResult{}, fmt.Errorf("%w: SSH 目标不支持 query", ErrValidation)
		}
		if !validEffect(effect) {
			return ExecResult{}, fmt.Errorf("%w: effect 无效", ErrValidation)
		}
		switch mode {
		case ModeSFTP:
			if req.Interactive || req.Shell || len(req.Argv) > 0 || len(req.Input) > 0 {
				return ExecResult{}, fmt.Errorf("%w: sftp 模式不接受 argv、input 或交互参数", ErrValidation)
			}
			if _, ok := sftpOperationEffect(req.SFTPOp); !ok {
				return ExecResult{}, fmt.Errorf("%w: 不支持的 sftp_op", ErrUnsupportedProtocol)
			}
			if req.RemotePath == "" || strings.ContainsRune(req.RemotePath, 0) {
				return ExecResult{}, fmt.Errorf("%w: remote_path 无效", ErrValidation)
			}
			if req.SFTPOp == "rename" {
				if req.RemotePathTo == "" || strings.ContainsRune(req.RemotePathTo, 0) {
					return ExecResult{}, fmt.Errorf("%w: rename 需要有效的 remote_path_to", ErrValidation)
				}
			} else if req.RemotePathTo != "" {
				return ExecResult{}, fmt.Errorf("%w: 仅 rename 支持 remote_path_to", ErrValidation)
			}
			if req.SFTPOp != "upload" && len(req.Content) > 0 {
				return ExecResult{}, fmt.Errorf("%w: 仅 upload 支持 content", ErrValidation)
			}
			if len(req.Content) > s.recordingLimit {
				return ExecResult{}, fmt.Errorf("%w: content 超过传输上限", ErrValidation)
			}
		case ModeShell:
			if len(req.Argv) > 0 {
				return ExecResult{}, fmt.Errorf("%w: shell 模式不接受 argv", ErrValidation)
			}
			if len(req.Content) > 0 || req.SFTPOp != "" || req.RemotePath != "" || req.RemotePathTo != "" {
				return ExecResult{}, fmt.Errorf("%w: shell 模式不接受 sftp 参数", ErrValidation)
			}
			if len(req.Input) > min(s.recordingLimit, 1<<20) {
				return ExecResult{}, fmt.Errorf("%w: input 超过上限", ErrValidation)
			}
		default:
			if len(req.Argv) == 0 {
				return ExecResult{}, fmt.Errorf("%w: argv 不能为空", ErrValidation)
			}
			for _, arg := range req.Argv {
				if strings.ContainsRune(arg, 0) {
					return ExecResult{}, fmt.Errorf("%w: argv 包含 NUL", ErrValidation)
				}
			}
			if len(req.Content) > 0 || req.SFTPOp != "" || req.RemotePath != "" || req.RemotePathTo != "" {
				return ExecResult{}, fmt.Errorf("%w: exec 模式不接受 sftp 参数", ErrValidation)
			}
			if len(req.Input) > min(s.recordingLimit, 1<<20) {
				return ExecResult{}, fmt.Errorf("%w: input 超过上限", ErrValidation)
			}
		}
		protocol = ProtocolSSH
	default:
		return ExecResult{}, fmt.Errorf("%w: 当前仅支持 SSH/DB 目标", ErrUnsupportedProtocol)
	}
	req.Effect = effect
	accounts, err := s.store.ListAccounts(ctx, target.Key)
	if err != nil {
		return ExecResult{}, err
	}
	account, err := selectAccount(accounts, req.AccountKey, target.Key)
	if err != nil {
		return ExecResult{}, err
	}
	grants, err := s.store.ListGrants(ctx, target.Key)
	if err != nil {
		return ExecResult{}, err
	}
	decision := Check(PolicyInput{
		Target: target, Account: account, Grants: grants, Trace: trace, Request: req,
	})

	pattern := NewRedactor()
	redactedArgv := []string{}
	redactedCommand := ""
	switch mode {
	case ModeExec:
		redactedArgv = make([]string, len(req.Argv))
		for i, arg := range req.Argv {
			redactedArgv[i] = pattern.Redact(arg)
		}
		redactedCommand = shellJoin(redactedArgv)
	case ModeShell:
		redactedCommand = "shell"
	case ModeSFTP:
		redactedCommand = "sftp " + req.SFTPOp + " " + pattern.Redact(req.RemotePath)
		if req.RemotePathTo != "" {
			redactedCommand += " -> " + pattern.Redact(req.RemotePathTo)
		}
	case ModeQuery:
		redactedCommand = pattern.Redact(req.Query)
	case ModeK8s:
		if kubeOp != nil {
			redactedCommand = kubeOperationSummary(*kubeOp, pattern)
		}
	}
	snapshot := map[string]any{
		"allow": decision.Allow, "effect": decision.Effect, "reason": decision.Reason,
		"requires_approval": decision.RequiresApproval, "grant_key": decision.GrantKey,
		"matched_rule": decision.MatchedRule, "constraints": decision.Constraints,
		"profile_key": trace.ProfileKey,
	}
	sessionPayload := map[string]any{
		"target_key": target.Key, "account_key": account.Key, "protocol": protocol,
		"mode": mode, "effect": effect, "argv": redactedArgv, "command": redactedCommand,
		"trace": map[string]any{
			"actor": trace.Actor, "session_id": trace.SessionID, "turn_id": trace.TurnID,
			"run_id": trace.RunID, "step_id": trace.StepID, "profile_key": trace.ProfileKey,
		},
	}
	if mode == ModeSFTP {
		sessionPayload["sftp_op"] = req.SFTPOp
		sessionPayload["remote_path"] = pattern.Redact(req.RemotePath)
		if req.RemotePathTo != "" {
			sessionPayload["remote_path_to"] = pattern.Redact(req.RemotePathTo)
		}
	}
	if mode == ModeQuery {
		sessionPayload["engine"] = target.Engine
		sessionPayload["database"] = target.Database
		sessionPayload["normalized_query"] = pattern.Redact(normalizedQuery)
	}
	if mode == ModeK8s && kubeOp != nil {
		sessionPayload["k8s"] = kubeOperationPayload(*kubeOp, pattern)
	}
	if req.Interactive {
		sessionPayload["pty"] = true
	}
	created, err := s.store.CreateSession(ctx, Session{
		TraceSession: trace.SessionID, TraceTurn: trace.TurnID, TraceRun: trace.RunID,
		TraceStep: trace.StepID, Actor: trace.Actor, ProfileKey: trace.ProfileKey,
		TargetKey: target.Key, AccountKey: account.Key, Protocol: protocol,
		Mode: mode, Effect: effect, Command: redactedCommand, PolicySnapshot: snapshot,
	}, trace.Actor, sessionPayload)
	if err != nil {
		return ExecResult{}, err
	}

	if !decision.Allow {
		denied, derr := s.persistDeny(created.Key, decision.Reason, trace.Actor)
		if derr != nil {
			return ExecResult{Session: created}, derr
		}
		return ExecResult{Session: denied}, fmt.Errorf("%w: %s", ErrDenied, decision.Reason)
	}

	current := created
	if decision.RequiresApproval {
		approved, aerr := s.waitForApproval(ctx, created, decision.Reason, trace.Actor)
		if aerr != nil {
			return ExecResult{Session: approved}, aerr
		}
		current = approved
	} else {
		authorized, aerr := s.persistAuthorize(created.Key, trace.Actor, decision.GrantKey)
		if aerr != nil {
			return ExecResult{Session: created}, aerr
		}
		current = authorized
	}

	var gateway *Gateway
	var gatewayMaterial SecretMaterial
	redactionValues := []string{}
	if target.GatewayKey != "" {
		gw, gerr := s.store.GetGateway(ctx, target.GatewayKey)
		if gerr != nil {
			safeErr := fmt.Errorf("%w: 跳板机不可用", ErrConnectFailed)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		if !gw.Enabled {
			safeErr := fmt.Errorf("%w: 跳板机已禁用", ErrConnectFailed)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		gm, rerr := s.secrets.ResolveForTarget(ctx, gw.SecretRef, target.Key)
		if rerr != nil {
			safeErr := fmt.Errorf("%w: 无法解析跳板机密钥", ErrSecretUnavailable)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		if _, aerr := sshAuthMethods(gw.AuthType, gm); aerr != nil {
			safeErr := fmt.Errorf("%w: 跳板机认证材料不可用", ErrSecretUnavailable)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		gateway = &gw
		gatewayMaterial = gm
		redactionValues = append(redactionValues, gm.RedactionValues()...)
	}

	// An empty secret_ref on a DB account means "connect with an empty
	// password" (sqlite, passwordless redis, trust-auth databases); no secret
	// is resolved or required.
	emptyDBPassword := target.Kind == TargetKindDB && strings.TrimSpace(account.SecretRef) == ""
	var material SecretMaterial
	if !emptyDBPassword {
		material, err = s.secrets.ResolveForTarget(ctx, account.SecretRef, target.Key)
		if err != nil {
			safeErr := fmt.Errorf("%w: 无法解析账号密钥", ErrSecretUnavailable)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		redactionValues = append(redactionValues, material.RedactionValues()...)
	}
	redactor := NewRedactor(redactionValues...)

	dbPassword := ""
	var kubeConn *KubeConnection
	if target.Kind == TargetKindDB {
		if !emptyDBPassword {
			pw, perr := dbAuthPassword(account.AuthType, material)
			if perr != nil {
				safeErr := fmt.Errorf("%w: 数据库认证材料不可用", ErrSecretUnavailable)
				failed, ferr := s.failActive(current.Key, FailUpdate{
					ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
				}, nil, trace.Actor)
				if ferr != nil {
					return ExecResult{Session: current}, safeErr
				}
				return ExecResult{Session: failed}, safeErr
			}
			dbPassword = pw
		}
	} else if target.Kind == TargetKindK8s {
		kc, kerr := parseKubeConnection(target, material)
		if kerr != nil {
			safeErr := fmt.Errorf("%w: Kubernetes 认证材料不可用", ErrSecretUnavailable)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		kubeConn = kc
		redactionValues = append(redactionValues, kc.RedactionValues()...)
		redactor = NewRedactor(redactionValues...)
	} else if _, err := sshAuthMethods(account.AuthType, material); err != nil {
		safeErr := fmt.Errorf("%w: SSH 认证材料不可用", ErrSecretUnavailable)
		failed, ferr := s.failActive(current.Key, FailUpdate{
			ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
		}, nil, trace.Actor)
		if ferr != nil {
			return ExecResult{Session: current}, safeErr
		}
		return ExecResult{Session: failed}, safeErr
	}

	fullArgv := redactedArgv
	fullCommand := redactedCommand
	switch mode {
	case ModeExec:
		fullArgv = make([]string, len(req.Argv))
		for i, arg := range req.Argv {
			fullArgv[i] = redactor.Redact(arg)
		}
		fullCommand = shellJoin(fullArgv)
	case ModeShell:
		fullCommand = "shell"
	case ModeSFTP:
		fullCommand = "sftp " + req.SFTPOp + " " + redactor.Redact(req.RemotePath)
		if req.RemotePathTo != "" {
			fullCommand += " -> " + redactor.Redact(req.RemotePathTo)
		}
	case ModeQuery:
		fullCommand = redactor.Redact(req.Query)
	case ModeK8s:
		if kubeOp != nil {
			fullCommand = kubeOperationSummary(*kubeOp, redactor)
		}
	}
	redactedArgv = fullArgv
	redactedCommand = fullCommand
	sessionPayload["command"] = redactedCommand
	if mode == ModeExec {
		sessionPayload["argv"] = redactedArgv
	}
	if mode == ModeSFTP {
		sessionPayload["remote_path"] = redactor.Redact(req.RemotePath)
		if req.RemotePathTo != "" {
			sessionPayload["remote_path_to"] = redactor.Redact(req.RemotePathTo)
		}
	}
	if mode == ModeQuery {
		sessionPayload["normalized_query"] = redactor.Redact(normalizedQuery)
	}
	if mode == ModeK8s && kubeOp != nil {
		sessionPayload["k8s"] = kubeOperationPayload(*kubeOp, redactor)
	}
	if err := s.store.UpdateSessionRedaction(ctx, current.Key, trace.Actor, redactedCommand, sessionPayload); err != nil {
		safeErr := fmt.Errorf("%w: 更新脱敏会话元数据失败", ErrConnectFailed)
		failed, ferr := s.failActive(current.Key, FailUpdate{
			ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
		}, nil, trace.Actor)
		if ferr != nil {
			return ExecResult{Session: current}, safeErr
		}
		return ExecResult{Session: failed}, safeErr
	}

	if token, terr := s.store.IssueTicket(ctx, current.Key, target.Key, account.Key, effect, 2*time.Minute); terr != nil {
		failed, ferr := s.failActive(current.Key, FailUpdate{
			ErrorKind: ErrorKind(ErrConnectFailed), Error: "无法签发会话票据",
		}, nil, trace.Actor)
		if ferr != nil {
			return ExecResult{Session: current}, ErrConnectFailed
		}
		return ExecResult{Session: failed}, ErrConnectFailed
	} else if cerr := s.store.ConsumeTicket(ctx, token, current.Key); cerr != nil {
		failed, ferr := s.failActive(current.Key, FailUpdate{
			ErrorKind: "denied", Error: "会话票据无效",
		}, nil, trace.Actor)
		if ferr != nil {
			return ExecResult{Session: current}, ErrDenied
		}
		return ExecResult{Session: failed}, ErrDenied
	}

	runCtx, cancelRun := context.WithTimeout(ctx, s.sessionCap)
	defer cancelRun()
	s.registerCancel(current.Key, cancelRun)
	defer s.unregisterCancel(current.Key, cancelRun)

	address := targetAddress(target)
	connectCtx, cancelConnect := context.WithTimeout(runCtx, s.connectTimeout)
	var (
		client      *ssh.Client
		dbRun       *minkRun
		kubeClient  *KubeHTTPClient
		fingerprint string
		cleanup     func()
	)
	if target.Kind == TargetKindK8s {
		var dial func(ctx context.Context, network, addr string) (net.Conn, error)
		if gateway != nil {
			gw := *gateway
			gm := gatewayMaterial
			gwAddress := net.JoinHostPort(gw.Address, strconv.Itoa(gw.Port))
			dial = func(dctx context.Context, network, addr string) (net.Conn, error) {
				verifier := newHostKeyVerifier(dctx, s.store, gwAddress)
				conn, tunnelCleanup, derr := dialDBThroughGateway(dctx, gw, gm, verifier, addr, s.connectTimeout)
				if derr != nil {
					return nil, derr
				}
				return &cleanupConn{Conn: conn, cleanup: tunnelCleanup}, nil
			}
		}
		kubeClient, err = newKubeHTTPClient(kubeConn, dial)
		if err == nil {
			err = kubeClient.Probe(connectCtx)
		}
		if err == nil {
			address = kubeConn.Server
			fingerprint = "kubeconfig:" + kubeConn.Context
			cleanup = func() { kubeClient.Close() }
		}
	} else if target.Kind == TargetKindDB {
		var dial minkDialFunc
		if gateway != nil {
			gatewayAddress := net.JoinHostPort(gateway.Address, strconv.Itoa(gateway.Port))
			gw := *gateway
			gm := gatewayMaterial
			dial = func(dctx context.Context, addr string) (net.Conn, func(), error) {
				gatewayVerifier := newHostKeyVerifier(dctx, s.store, gatewayAddress)
				return dialDBThroughGateway(dctx, gw, gm, gatewayVerifier, addr, s.connectTimeout)
			}
		}
		dbRun, err = openMinkRun(connectCtx, target, account.Username, dbPassword, dial, s.connectTimeout)
		if err == nil {
			run := dbRun
			cleanup = func() { run.Close() }
		}
	} else if gateway != nil {
		gatewayAddress := net.JoinHostPort(gateway.Address, strconv.Itoa(gateway.Port))
		gatewayVerifier := newHostKeyVerifier(connectCtx, s.store, gatewayAddress)
		targetVerifier := newHostKeyVerifier(connectCtx, s.store, address)
		client, fingerprint, cleanup, err = dialSSHThroughGateway(connectCtx, *gateway, gatewayMaterial,
			target, account, material, gatewayVerifier, targetVerifier, s.connectTimeout)
	} else {
		verifier := newHostKeyVerifier(connectCtx, s.store, address)
		client, fingerprint, err = dialSSH(connectCtx, target, account, material, verifier, s.connectTimeout)
		if err == nil {
			cleanup = func() { _ = client.Close() }
		}
	}
	cancelConnect()
	if err != nil {
		return s.handleConnectError(current.Key, target, trace.Actor, err, redactor)
	}
	defer cleanup()

	gatewayKey := ""
	if gateway != nil {
		gatewayKey = gateway.Key
	}
	connected, err := s.persistConnected(current.Key, address, fingerprint, gatewayKey, trace.Actor)
	if err != nil {
		return ExecResult{Session: current}, err
	}
	current = connected
	started, err := s.persistCommandStarted(current.Key, redactedCommand, redactedArgv, trace.Actor)
	if err != nil {
		return ExecResult{Session: current}, err
	}
	current = started

	timeout := s.execTimeout
	if req.TimeoutSec > 0 {
		timeout = time.Duration(req.TimeoutSec) * time.Second
	}
	if timeout > s.sessionCap {
		timeout = s.sessionCap
	}
	execCtx, cancelExec := context.WithTimeout(runCtx, timeout)
	startedAt := time.Now()
	var (
		outcome    sshCommandOutcome
		sftpResult *SFTPResult
		dbResult   *DBResult
		k8sResult  *K8sResult
		bytesIn    int
		bytesOut   int
	)
	switch mode {
	case ModeK8s:
		limits := kubeMaxResponseBytes
		if s.recordingLimit > 0 {
			limits = max(1024, s.recordingLimit*3/4)
		}
		for _, cmd := range kubeOp.Command {
			bytesIn += len(cmd)
		}
		bytesIn += len(kubeOp.Body)
		result, kerr := runKubeOperation(execCtx, kubeClient, *kubeOp, limits)
		redactK8sResult(&result, redactor)
		bytesOut = len(result.Body)
		k8sResult = &result
		if kerr != nil {
			errMsg := fmt.Errorf("%w: %s", ErrExecFailed, redactor.Redact(kerr.Error()))
			stderr := []byte(errMsg.Error())
			outcome = sshCommandOutcome{
				Stderr: stderr, StderrBytes: len(stderr), ExitCode: 1, Err: errMsg,
			}
		} else {
			stdout := k8sResultJSON(&result, s.recordingLimit)
			outcome = sshCommandOutcome{
				Stdout: stdout, StdoutBytes: len(stdout),
				RecordingTruncated: result.Truncated,
			}
		}
		payload := map[string]any{
			"verb": kubeOp.Verb, "resource": kubeOp.Resource, "api_group": kubeOp.APIGroup,
			"namespace": kubeOp.policyNamespace(), "name": kubeOp.Name,
			"status_code": result.StatusCode, "effect": effect,
			"exit_code": outcome.ExitCode,
			"bytes_in":  bytesIn, "bytes_out": bytesOut, "truncated": result.Truncated,
		}
		if kubeOp.Container != "" {
			payload["container"] = redactor.Redact(kubeOp.Container)
		}
		if len(kubeOp.Command) > 0 {
			payload["command"] = redactor.Redact(strings.Join(kubeOp.Command, " "))
		}
		if kubeOp.Port > 0 {
			payload["port"] = kubeOp.Port
		}
		if kubeOp.Verb == KubeVerbPortForward {
			payload["path"] = redactor.Redact(kubeOp.Path)
		}
		if kerr != nil {
			payload["error"] = redactor.Redact(kerr.Error())
		}
		if _, eventErr := s.persistK8sExecuted(current.Key, payload, trace.Actor); eventErr != nil && outcome.Err == nil {
			outcome.Err = fmt.Errorf("%w: 记录 Kubernetes 操作事件失败", ErrConnectFailed)
		}
	case ModeQuery:
		limits := dbResultLimits{
			MaxRows: dbMaxRows, MaxCellBytes: dbMaxCellBytes,
		}
		if s.recordingLimit > 0 {
			limits.MaxBytes = max(1024, s.recordingLimit*3/4)
		}
		result, qerr := dbRun.query(execCtx, req.Query, limits)
		redactDBResult(&result, redactor)
		bytesIn = len(req.Query)
		if qerr != nil {
			errMsg := fmt.Errorf("%w: %s", ErrExecFailed, redactor.Redact(qerr.Error()))
			stderr := []byte(errMsg.Error())
			outcome = sshCommandOutcome{
				Stderr: stderr, StderrBytes: len(stderr), ExitCode: 1, Err: errMsg,
			}
			if len(result.Columns) > 0 || len(result.Rows) > 0 {
				dbResult = &result
			}
		} else {
			stdout := dbResultJSON(&result, s.recordingLimit)
			dbResult = &result
			outcome = sshCommandOutcome{
				Stdout: stdout, StdoutBytes: len(stdout),
				RecordingTruncated: result.Truncated,
			}
		}
		bytesOut = outcome.StdoutBytes + outcome.StderrBytes
		payload := map[string]any{
			"engine": target.Engine, "database": target.Database,
			"query": redactor.Redact(redactedCommand), "effect": effect,
			"exit_code": outcome.ExitCode, "row_count": result.RowCount,
			"affected_rows": result.AffectedRows, "truncated": result.Truncated,
			"duration_ms": int(time.Since(startedAt).Milliseconds()),
		}
		if qerr != nil {
			payload["error"] = redactor.Redact(qerr.Error())
		}
		if _, eventErr := s.persistQueryExecuted(current.Key, payload, trace.Actor); eventErr != nil && outcome.Err == nil {
			outcome.Err = fmt.Errorf("%w: 记录查询审计事件失败", ErrConnectFailed)
		}
	case ModeSFTP:
		res, in, out, truncated, opErr := runSFTPOperation(execCtx, client, req, s.recordingLimit)
		sftpResult = &res
		redactSFTPResult(sftpResult, redactor)
		bytesIn = in
		bytesOut = out
		outcome = sshCommandOutcome{
			Stdout: sftpRecordingMeta(*sftpResult), StdoutBytes: out,
			RecordingTruncated: truncated, Err: opErr,
		}
		sftpPayload := map[string]any{
			"operation": req.SFTPOp,
			"path":      redactor.Redact(sftpResult.Path),
			"size":      sftpResult.Size,
			"sha256":    sftpResult.SHA256,
			"bytes_in":  in,
			"bytes_out": out,
			"truncated": sftpResult.Truncated,
		}
		if sftpResult.Path == "" {
			sftpPayload["path"] = redactor.Redact(req.RemotePath)
		}
		if sftpResult.Operation == "" && req.SFTPOp != "" {
			sftpPayload["operation"] = req.SFTPOp
		}
		if sftpResult.PathTo != "" {
			sftpPayload["path_to"] = redactor.Redact(sftpResult.PathTo)
		} else if req.RemotePathTo != "" {
			sftpPayload["path_to"] = redactor.Redact(req.RemotePathTo)
		}
		if opErr != nil {
			sftpPayload["error"] = redactor.Redact(opErr.Error())
		}
		if _, eventErr := s.persistFileTransferred(current.Key, sftpPayload, trace.Actor); eventErr != nil && outcome.Err == nil {
			outcome.Err = fmt.Errorf("%w: 记录文件传输事件失败", ErrConnectFailed)
		}
	case ModeShell:
		outcome = runSSHCommandWithOptions(execCtx, client, sshRunOptions{
			shell: true, pty: true, input: req.Input,
		}, s.recordingLimit)
		bytesIn = len(req.Input)
		bytesOut = outcome.StdoutBytes + outcome.StderrBytes
	default:
		outcome = runSSHCommandWithOptions(execCtx, client, sshRunOptions{
			argv: req.Argv, pty: req.Interactive, input: req.Input,
		}, s.recordingLimit)
		bytesIn = len(req.Input)
		bytesOut = outcome.StdoutBytes + outcome.StderrBytes
	}
	cancelExec()
	durationMS := int(time.Since(startedAt).Milliseconds())

	stdoutRedacted := redactor.RedactBytes(outcome.Stdout)
	stderrRedacted := redactor.RedactBytes(outcome.Stderr)
	var inputRedacted []byte
	if mode != ModeSFTP && len(req.Input) > 0 {
		inputRedacted = redactor.RedactBytes(req.Input)
	}
	summaryOut, summaryErr, outTrunc, errTrunc := summarizeOutput(stdoutRedacted, stderrRedacted, s.modelOutputLimit)
	modelTruncated := outTrunc || errTrunc
	if sftpResult != nil && sftpResult.Truncated {
		modelTruncated = true
	}
	if dbResult != nil && dbResult.Truncated {
		modelTruncated = true
	}
	if k8sResult != nil && k8sResult.Truncated {
		modelTruncated = true
	}

	if outcome.Err == nil {
		plain := buildExecRecording(current.Key, target.Key, account.Key, effect, redactedCommand, redactedArgv, inputRedacted, stdoutRedacted, stderrRedacted, outcome.ExitCode, "", outcome.RecordingTruncated)
		rec, recErr := s.recorder.Write(current.Key, plain, durationMS, outcome.RecordingTruncated)
		if recErr != nil {
			safeErr := fmt.Errorf("%w: 无法写入录像", ErrRecordingFailed)
			failed, ferr := s.failActive(current.Key, FailUpdate{
				ErrorKind: "recording_failed", Error: safeErr.Error(),
				BytesIn: 0, BytesOut: bytesOut, Truncated: modelTruncated,
			}, nil, trace.Actor)
			if ferr != nil {
				return ExecResult{Session: current}, safeErr
			}
			return ExecResult{Session: failed}, safeErr
		}
		closed, cerr := s.persistComplete(current.Key, CompleteUpdate{
			ExitCode: outcome.ExitCode, BytesIn: bytesIn, BytesOut: bytesOut, Truncated: modelTruncated,
		}, rec, trace.Actor)
		if cerr != nil {
			if cur, gerr := s.lookupSession(current.Key); gerr == nil && cur.Status == StatusCancelled {
				return ExecResult{Session: cur}, fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
			}
			return ExecResult{Session: current}, cerr
		}
		return ExecResult{
			Session: closed, Stdout: string(summaryOut), Stderr: string(summaryErr),
			ExitCode: outcome.ExitCode, Truncated: modelTruncated,
			StdoutTruncated: outTrunc, StderrTruncated: errTrunc,
			StdoutBytes: outcome.StdoutBytes, StderrBytes: outcome.StderrBytes,
			InputBytes: bytesIn, OutputSHA256: rec.SHA256, Recording: &rec, SFTP: sftpResult, DB: dbResult,
			K8s: k8sResult,
		}, nil
	}

	if errors.Is(outcome.Err, context.Canceled) {
		if cur, gerr := s.lookupSession(current.Key); gerr == nil && cur.Status == StatusCancelled {
			return s.finishCancelledExec(cur, target, account, effect, redactedCommand, redactedArgv,
				inputRedacted, stdoutRedacted, stderrRedacted, summaryOut, summaryErr, outTrunc, errTrunc,
				modelTruncated, outcome, durationMS, trace.Actor)
		}
		if s.shuttingDown.Load() {
			return ExecResult{Session: current}, fmt.Errorf("%w: 网关关闭", ErrSessionClosed)
		}
		cur, gerr := s.lookupSession(current.Key)
		if gerr != nil || cur.Status != StatusCancelled {
			if cancelled, cerr := s.persistCancelIfActive(current.Key, trace.Actor); cerr == nil {
				cur = cancelled
			} else if latest, lerr := s.lookupSession(current.Key); lerr == nil {
				cur = latest
			}
		}
		if cur.Status == StatusCancelled {
			return s.finishCancelledExec(cur, target, account, effect, redactedCommand, redactedArgv,
				inputRedacted, stdoutRedacted, stderrRedacted, summaryOut, summaryErr, outTrunc, errTrunc,
				modelTruncated, outcome, durationMS, trace.Actor)
		}
		if cur.Key != "" {
			return ExecResult{Session: cur}, fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
		}
		return ExecResult{Session: current}, fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
	}

	failKind := ""
	failMsg := ""
	finalErr := outcome.Err
	switch {
	case errors.Is(outcome.Err, ErrRecordingLimit):
		finalErr = fmt.Errorf("%w: 输出超过录像上限", ErrRecordingLimit)
		failKind = "recording_limit"
		failMsg = finalErr.Error()
	case errors.Is(outcome.Err, context.DeadlineExceeded):
		finalErr = fmt.Errorf("%w: 命令执行超时", ErrTimeout)
		failKind = "timeout"
		failMsg = finalErr.Error()
	case errors.Is(outcome.Err, ErrExecFailed):
		failKind = "exec_failed"
		failMsg = redactor.Redact(outcome.Err.Error())
	default:
		failKind = ErrorKind(outcome.Err)
		failMsg = redactor.Redact(outcome.Err.Error())
	}
	plain := buildExecRecording(current.Key, target.Key, account.Key, effect, redactedCommand, redactedArgv, inputRedacted, stdoutRedacted, stderrRedacted, outcome.ExitCode, failKind, outcome.RecordingTruncated)
	rec, recErr := s.recorder.Write(current.Key, plain, durationMS, outcome.RecordingTruncated)
	var recPtr *Recording
	if recErr != nil {
		failKind = "recording_failed"
		failMsg = "无法写入录像"
		finalErr = fmt.Errorf("%w: 无法写入录像", ErrRecordingFailed)
	} else {
		recPtr = &rec
	}
	failed, ferr := s.failActive(current.Key, FailUpdate{
		ErrorKind: failKind, Error: failMsg, BytesIn: bytesIn, BytesOut: bytesOut,
		Truncated: modelTruncated || outcome.RecordingTruncated,
	}, recPtr, trace.Actor)
	if ferr != nil {
		if cur, gerr := s.lookupSession(current.Key); gerr == nil {
			return ExecResult{Session: cur}, finalErr
		}
		return ExecResult{Session: current}, finalErr
	}
	return ExecResult{
		Session: failed, Stdout: string(summaryOut), Stderr: string(summaryErr),
		ExitCode: outcome.ExitCode, Truncated: modelTruncated,
		StdoutTruncated: outTrunc, StderrTruncated: errTrunc,
		StdoutBytes: outcome.StdoutBytes, StderrBytes: outcome.StderrBytes,
		InputBytes: bytesIn, OutputSHA256: rec.SHA256, Recording: recPtr, SFTP: sftpResult, DB: dbResult,
		K8s: k8sResult,
	}, finalErr
}

func selectAccount(accounts []Account, requestedKey, targetKey string) (Account, error) {
	if requestedKey != "" {
		for _, a := range accounts {
			if a.Key == requestedKey {
				if a.TargetKey != targetKey {
					return Account{}, fmt.Errorf("%w: 账号不属于目标", ErrValidation)
				}
				return a, nil
			}
		}
		return Account{}, fmt.Errorf("%w: account %s", ErrNotFound, requestedKey)
	}
	var enabled []Account
	for _, a := range accounts {
		if a.Enabled && a.TargetKey == targetKey {
			enabled = append(enabled, a)
		}
	}
	if len(enabled) == 0 {
		return Account{}, fmt.Errorf("%w: 目标没有启用的账号", ErrValidation)
	}
	var defaults []Account
	for _, a := range enabled {
		if a.Default {
			defaults = append(defaults, a)
		}
	}
	if len(defaults) == 1 {
		return defaults[0], nil
	}
	if len(defaults) > 1 {
		return Account{}, fmt.Errorf("%w: 目标有多个默认账号", ErrValidation)
	}
	if len(enabled) == 1 {
		return enabled[0], nil
	}
	return Account{}, fmt.Errorf("%w: 目标有多个账号，请指定 account", ErrValidation)
}

func targetAddress(target Target) string {
	return net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
}

func (s *Service) waitForApproval(ctx context.Context, sess Session, reason, actor string) (Session, error) {
	ch := make(chan approvalDecision, 1)
	s.mu.Lock()
	s.approvalWaiters[sess.Key] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.approvalWaiters[sess.Key] == ch {
			delete(s.approvalWaiters, sess.Key)
		}
		s.mu.Unlock()
	}()

	waiting, err := s.persistWaitingApproval(sess.Key, actor, reason)
	if err != nil {
		return sess, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, s.approvalWait)
	defer cancel()
	for {
		select {
		case dec := <-ch:
			return s.handleApprovalDecision(sess.Key, dec)
		case <-waitCtx.Done():
			select {
			case dec := <-ch:
				return s.handleApprovalDecision(sess.Key, dec)
			default:
			}
			if cur, gerr := s.lookupSession(sess.Key); gerr == nil && cur.Status == StatusActive {
				return cur, nil
			}
			pctx, pcancel := persistCtx()
			cancelled, cerr := s.store.CancelSession(pctx, sess.Key, "system", "approval wait ended")
			pcancel()
			if cerr == nil {
				if errors.Is(ctx.Err(), context.Canceled) {
					return cancelled, fmt.Errorf("%w: 审批等待已取消", ErrSessionClosed)
				}
				return cancelled, fmt.Errorf("%w: 审批等待超时", ErrTimeout)
			}
			if cur, gerr := s.lookupSession(sess.Key); gerr == nil {
				if cur.Status == StatusActive {
					return cur, nil
				}
				return cur, fmt.Errorf("%w: 审批等待已取消", ErrSessionClosed)
			}
			return waiting, fmt.Errorf("%w: 审批等待已取消", ErrSessionClosed)
		}
	}
}

func (s *Service) handleApprovalDecision(sessionKey string, dec approvalDecision) (Session, error) {
	cur, err := s.lookupSession(sessionKey)
	if err != nil {
		return Session{}, err
	}
	switch dec.decision {
	case "approved":
		if cur.Status == StatusActive {
			return cur, nil
		}
		return cur, fmt.Errorf("%w: 审批状态不一致 (%s)", ErrConflict, cur.Status)
	case "rejected":
		return cur, fmt.Errorf("%w: %s", ErrApprovalRejected, dec.comment)
	case "cancelled":
		if dec.comment == "" {
			dec.comment = "cancelled"
		}
		return cur, fmt.Errorf("%w: %s", ErrSessionClosed, dec.comment)
	default:
		return cur, fmt.Errorf("%w: 未知审批结果", ErrConflict)
	}
}

func (s *Service) handleConnectError(sessionKey string, target Target, actor string, err error, redactor *Redactor) (ExecResult, error) {
	var hkErr *HostKeyError
	if errors.As(err, &hkErr) {
		status := HostKeyRejected
		if errors.Is(err, ErrHostKeyUntrusted) {
			status = HostKeyPending
		}
		hk := HostKey{
			Key: randomID("hk_", 12), SessionKey: sessionKey, TargetKey: target.Key,
			Address: hkErr.Address, Algorithm: hkErr.Algorithm, Fingerprint: hkErr.Fingerprint,
			Status: status,
		}
		pctx, pcancel := persistCtx()
		failed, ferr := s.store.RecordHostKeyFailure(pctx, sessionKey, target.Key, hk,
			ErrorKind(err), redactor.Redact(err.Error()), actor)
		pcancel()
		if ferr != nil {
			if cur, gerr := s.lookupSession(sessionKey); gerr == nil {
				return ExecResult{Session: cur}, err
			}
			return ExecResult{}, err
		}
		return ExecResult{Session: failed}, err
	}
	if errors.Is(err, ErrSecretUnavailable) || errors.Is(err, ErrUnsupportedProtocol) {
		var msg string
		switch target.Kind {
		case TargetKindDB:
			msg = "数据库认证材料不可用"
		case TargetKindK8s:
			msg = "Kubernetes 认证材料不可用"
		default:
			msg = "SSH 认证材料不可用"
		}
		safeErr := fmt.Errorf("%w: %s", ErrSecretUnavailable, msg)
		failed, ferr := s.failActive(sessionKey, FailUpdate{
			ErrorKind: ErrorKind(safeErr), Error: safeErr.Error(),
		}, nil, actor)
		if ferr != nil {
			if cur, gerr := s.lookupSession(sessionKey); gerr == nil {
				return ExecResult{Session: cur}, safeErr
			}
			return ExecResult{}, safeErr
		}
		return ExecResult{Session: failed}, safeErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		safeErr := fmt.Errorf("%w: 连接超时", ErrTimeout)
		failed, ferr := s.failActive(sessionKey, FailUpdate{
			ErrorKind: "timeout", Error: safeErr.Error(),
		}, nil, actor)
		if ferr != nil {
			if cur, gerr := s.lookupSession(sessionKey); gerr == nil {
				return ExecResult{Session: cur}, safeErr
			}
			return ExecResult{}, safeErr
		}
		return ExecResult{Session: failed}, safeErr
	}
	if errors.Is(err, context.Canceled) {
		if s.shuttingDown.Load() {
			if cur, gerr := s.lookupSession(sessionKey); gerr == nil {
				return ExecResult{Session: cur}, fmt.Errorf("%w: 网关关闭", ErrSessionClosed)
			}
			return ExecResult{}, fmt.Errorf("%w: 网关关闭", ErrSessionClosed)
		}
		cancelled, cerr := s.persistCancelIfActive(sessionKey, actor)
		if cerr != nil {
			if cur, gerr := s.lookupSession(sessionKey); gerr == nil {
				return ExecResult{Session: cur}, fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
			}
			return ExecResult{}, fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
		}
		return ExecResult{Session: cancelled}, fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
	}
	var msg string
	switch target.Kind {
	case TargetKindDB:
		msg = "无法连接目标数据库"
	case TargetKindK8s:
		msg = "无法连接 Kubernetes API"
	default:
		msg = "无法连接目标主机"
	}
	safeErr := fmt.Errorf("%w: %s", ErrConnectFailed, msg)
	failed, ferr := s.failActive(sessionKey, FailUpdate{
		ErrorKind: "connect_failed", Error: redactor.Redact(safeErr.Error()),
	}, nil, actor)
	if ferr != nil {
		if cur, gerr := s.lookupSession(sessionKey); gerr == nil {
			return ExecResult{Session: cur}, safeErr
		}
		return ExecResult{}, safeErr
	}
	return ExecResult{Session: failed}, safeErr
}

func (s *Service) finishCancelledExec(sess Session, target Target, account Account, effect, redactedCommand string, redactedArgv []string, inputRedacted, stdout, stderr, summaryOut, summaryErr []byte, outTrunc, errTrunc, modelTruncated bool, outcome sshCommandOutcome, durationMS int, actor string) (ExecResult, error) {
	bytesOut := outcome.StdoutBytes + outcome.StderrBytes
	finalErr := fmt.Errorf("%w: 会话已取消", ErrSessionClosed)
	plain := buildExecRecording(sess.Key, target.Key, account.Key, effect, redactedCommand, redactedArgv,
		inputRedacted, stdout, stderr, outcome.ExitCode, "cancelled", outcome.RecordingTruncated)
	rec, recErr := s.recorder.Write(sess.Key, plain, durationMS, outcome.RecordingTruncated)
	if recErr != nil {
		return ExecResult{
			Session: sess, Stdout: string(summaryOut), Stderr: string(summaryErr),
			ExitCode: outcome.ExitCode, Truncated: modelTruncated,
			StdoutTruncated: outTrunc, StderrTruncated: errTrunc,
			StdoutBytes: outcome.StdoutBytes, StderrBytes: outcome.StderrBytes,
		}, finalErr
	}
	pctx, cancel := persistCtx()
	updated, err := s.store.CompleteCancelledSession(pctx, sess.Key, CompleteUpdate{
		ExitCode: outcome.ExitCode, BytesOut: bytesOut, Truncated: modelTruncated,
	}, rec, actor)
	cancel()
	if err != nil {
		if cur, gerr := s.lookupSession(sess.Key); gerr == nil {
			sess = cur
		}
		return ExecResult{
			Session: sess, Stdout: string(summaryOut), Stderr: string(summaryErr),
			ExitCode: outcome.ExitCode, Truncated: modelTruncated,
			StdoutTruncated: outTrunc, StderrTruncated: errTrunc,
			StdoutBytes: outcome.StdoutBytes, StderrBytes: outcome.StderrBytes,
		}, finalErr
	}
	return ExecResult{
		Session: updated, Stdout: string(summaryOut), Stderr: string(summaryErr),
		ExitCode: outcome.ExitCode, Truncated: modelTruncated,
		StdoutTruncated: outTrunc, StderrTruncated: errTrunc,
		StdoutBytes: outcome.StdoutBytes, StderrBytes: outcome.StderrBytes,
		OutputSHA256: rec.SHA256, Recording: &rec,
	}, finalErr
}

func sftpRecordingMeta(res SFTPResult) []byte {
	meta := res
	meta.Content = nil
	raw, err := json.Marshal(meta)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

func summarizeOutput(stdout, stderr []byte, limit int) ([]byte, []byte, bool, bool) {
	if limit <= 0 {
		return nil, nil, len(stdout) > 0, len(stderr) > 0
	}
	if len(stdout)+len(stderr) <= limit {
		return stdout, stderr, false, false
	}
	share := limit / 2
	keepOut := min(len(stdout), share)
	keepErr := min(len(stderr), share)
	remaining := limit - keepOut - keepErr
	if remaining > 0 && keepOut < len(stdout) {
		add := min(remaining, len(stdout)-keepOut)
		keepOut += add
		remaining -= add
	}
	if remaining > 0 && keepErr < len(stderr) {
		add := min(remaining, len(stderr)-keepErr)
		keepErr += add
	}
	outTrunc := keepOut < len(stdout)
	errTrunc := keepErr < len(stderr)
	return stdout[:keepOut], stderr[:keepErr], outTrunc, errTrunc
}

type execRecordingFrame struct {
	Kind       string   `json:"kind"`
	SessionKey string   `json:"session_key,omitempty"`
	TargetKey  string   `json:"target_key,omitempty"`
	AccountKey string   `json:"account_key,omitempty"`
	Effect     string   `json:"effect,omitempty"`
	Command    string   `json:"command,omitempty"`
	Argv       []string `json:"argv,omitempty"`
	Stream     string   `json:"stream,omitempty"`
	Data       string   `json:"data,omitempty"`
	ExitCode   int      `json:"exit_code,omitempty"`
	ErrorKind  string   `json:"error_kind,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`
}

func buildExecRecording(sessionKey, targetKey, accountKey, effect, command string, argv []string, stdin, stdout, stderr []byte, exitCode int, errorKind string, truncated bool) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	_ = enc.Encode(execRecordingFrame{
		Kind: "meta", SessionKey: sessionKey, TargetKey: targetKey, AccountKey: accountKey,
		Effect: effect, Command: command, Argv: argv,
	})
	if len(stdin) > 0 {
		_ = enc.Encode(execRecordingFrame{Kind: "input", Stream: "stdin", Data: string(stdin)})
	}
	if len(stdout) > 0 {
		_ = enc.Encode(execRecordingFrame{Kind: "output", Stream: "stdout", Data: string(stdout)})
	}
	if len(stderr) > 0 {
		_ = enc.Encode(execRecordingFrame{Kind: "output", Stream: "stderr", Data: string(stderr)})
	}
	_ = enc.Encode(execRecordingFrame{
		Kind: "exit", ExitCode: exitCode, ErrorKind: errorKind, Truncated: truncated,
	})
	return buf.Bytes()
}

func persistCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

func (s *Service) lookupSession(key string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.GetSession(pctx, key)
}

func (s *Service) persistDeny(key, reason, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.DenySession(pctx, key, reason, actor)
}

func (s *Service) persistWaitingApproval(key, actor, reason string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.MarkWaitingApproval(pctx, key, actor, reason)
}

func (s *Service) persistAuthorize(key, actor, grantKey string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.AuthorizeDirect(pctx, key, actor, grantKey)
}

func (s *Service) persistConnected(key, address, fingerprint, gatewayKey, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.MarkConnected(pctx, key, address, fingerprint, gatewayKey, actor)
}

func (s *Service) persistFileTransferred(key string, payload map[string]any, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.RecordFileTransferred(pctx, key, payload, actor)
}

func (s *Service) persistQueryExecuted(key string, payload map[string]any, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.RecordQueryExecuted(pctx, key, payload, actor)
}

func (s *Service) persistK8sExecuted(key string, payload map[string]any, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.RecordK8sExecuted(pctx, key, payload, actor)
}

func (s *Service) persistCommandStarted(key, command string, argv []string, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.MarkCommandStarted(pctx, key, command, actor, argv)
}

func (s *Service) persistComplete(key string, update CompleteUpdate, rec Recording, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.CompleteSession(pctx, key, update, rec, actor)
}

func (s *Service) failActive(key string, update FailUpdate, rec *Recording, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.FailSession(pctx, key, update, rec, actor)
}

func (s *Service) persistCancelIfActive(key, actor string) (Session, error) {
	pctx, cancel := persistCtx()
	defer cancel()
	return s.store.CancelSession(pctx, key, actor, "request cancelled")
}

func (s *Service) registerCancel(key string, cancel context.CancelFunc) {
	s.mu.Lock()
	s.cancelFuncs[key] = cancel
	s.mu.Unlock()
}

func (s *Service) unregisterCancel(key string, cancel context.CancelFunc) {
	s.mu.Lock()
	if existing, ok := s.cancelFuncs[key]; ok &&
		reflect.ValueOf(existing).Pointer() == reflect.ValueOf(cancel).Pointer() {
		delete(s.cancelFuncs, key)
	}
	s.mu.Unlock()
}

func (s *Service) cancelActive(key string) {
	s.mu.Lock()
	cancel := s.cancelFuncs[key]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) signalApproval(key, decision, comment string) {
	s.mu.Lock()
	ch := s.approvalWaiters[key]
	s.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- approvalDecision{decision: decision, comment: comment}:
	default:
	}
}
