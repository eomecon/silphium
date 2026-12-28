package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	defaultOpsLockTTL    = 30 * time.Second
	defaultOpsGatePoll   = 100 * time.Millisecond
	cleanupWriteTimeout  = 10 * time.Second
	runUpdateRetryWindow = 5
)

type EngineOptions struct {
	LockTTL           time.Duration
	HeartbeatInterval time.Duration
	GatePollInterval  time.Duration
}

type StartRunRequest struct {
	PlaybookKey     string
	PlaybookVersion int
	ProfileKey      string
	Params          map[string]any
	IdempotencyKey  string
	Actor           Actor
}

type Engine struct {
	store    *Store
	executor *Executor
	opts     EngineOptions
	ctx      context.Context
	cancel   context.CancelFunc
	startMu  sync.Mutex
	mu       sync.Mutex
	runs     map[string]*activeRun
	wg       sync.WaitGroup
	started  bool
}

type activeRun struct {
	runID           string
	cancel          context.CancelFunc
	done            chan struct{}
	notify          chan struct{}
	mu              sync.Mutex
	cancelRequested bool
	cancelReason    string
	cancelActor     Actor
}

func NewEngine(st *Store, ex *Executor, opts EngineOptions) *Engine {
	if opts.LockTTL <= 0 {
		opts.LockTTL = defaultOpsLockTTL
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = opts.LockTTL / 3
		if opts.HeartbeatInterval <= 0 {
			opts.HeartbeatInterval = time.Second
		}
	}
	if opts.GatePollInterval <= 0 {
		opts.GatePollInterval = defaultOpsGatePoll
	}
	if ex == nil && st != nil {
		ex = NewExecutor(st, ExecutorOptions{})
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{
		store:    st,
		executor: ex,
		opts:     opts,
		ctx:      ctx,
		cancel:   cancel,
		runs:     map[string]*activeRun{},
	}
}

// Init recovers ledger state from a previous gateway process: unfinished
// running runs become interrupted, stale locks for inactive runs are released,
// and waiting gates keep watching for a decision.
func (e *Engine) Init(ctx context.Context) (int, error) {
	e.mu.Lock()
	if e.started {
		e.mu.Unlock()
		return 0, nil
	}
	e.started = true
	e.mu.Unlock()

	runningRuns, err := e.store.ListRunsByStatus(ctx, RunRunning)
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, run := range runningRuns {
		e.markRunningSteps(ctx, run.ID, run.Actor, StepFailed, ErrorKindInterrupted, "运行在服务重启时中断")
		updated, uerr := e.updateRun(ctx, run.ID, func(r *Run) {
			r.Status = RunInterrupted
			r.EndedAt = nil
			r.CancelReason = ""
			r.Summary = "Silphium 服务重启，运行已中断；可 resume 接续"
		}, run.Actor)
		if uerr != nil {
			return recovered, uerr
		}
		_, _ = e.store.AppendEvent(ctx, Event{
			RunID: updated.ID, Kind: EventRunInterrupted,
			PlaybookKey: updated.PlaybookKey, PlaybookVersion: updated.PlaybookVersion,
			ProfileKey: updated.ProfileKey, Actor: run.Actor, Reason: "gateway_restart",
			Payload: map[string]any{"previous_status": RunRunning},
		})
		recovered++
	}

	if err := e.cleanupStaleLocks(ctx); err != nil {
		return recovered, err
	}

	waiting, err := e.store.ListRunsByStatus(ctx, RunWaitingGate)
	if err != nil {
		return recovered, err
	}
	for _, run := range waiting {
		if err := e.launchWaitingRun(ctx, run); err != nil {
			return recovered, err
		}
	}
	return recovered, nil
}

func (e *Engine) Shutdown(ctx context.Context) error {
	e.cancel()
	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *Engine) StartRun(ctx context.Context, req StartRunRequest) (Run, error) {
	if strings.TrimSpace(req.PlaybookKey) == "" || strings.TrimSpace(req.ProfileKey) == "" {
		return Run{}, fmt.Errorf("%w: 启动运行必须指定 playbook 与 profile", ErrValidation)
	}
	actor := req.Actor
	idemKey := strings.TrimSpace(req.IdempotencyKey)

	e.startMu.Lock()
	defer e.startMu.Unlock()

	if idemKey != "" {
		existing, err := e.store.findRunByIdempotency(ctx, Run{
			PlaybookKey: req.PlaybookKey, ProfileKey: req.ProfileKey,
			IdempotencyKey: idemKey, Actor: actor,
		})
		if err == nil {
			return existing, nil
		}
		if !isNotFound(err) {
			return Run{}, err
		}
	}

	result, err := e.executor.PreflightRun(ctx, PreflightRequest{
		PlaybookKey: req.PlaybookKey, PlaybookVersion: req.PlaybookVersion,
		ProfileKey: req.ProfileKey, Params: req.Params,
	})
	if err != nil {
		return Run{}, err
	}

	profile := result.Profile
	run := Run{
		PlaybookKey:     result.Playbook.PlaybookKey,
		PlaybookVersion: result.Playbook.Version,
		ProfileKey:      profile.Key,
		ProfileSnapshot: result.ProfileSnapshot,
		Params:          req.Params,
		Status:          RunRunning,
		IdempotencyKey:  idemKey,
		TargetKey:       profile.Key,
		Summary:         "运行已启动",
		Actor:           actor,
	}
	writeRun := preflightHasWrite(result)
	if writeRun {
		if active, ok, aerr := e.activeWriteRun(ctx, run.TargetKey); aerr != nil {
			return Run{}, aerr
		} else if ok {
			return Run{}, &ActiveWriteRunError{TargetKey: run.TargetKey, Run: active}
		}
	}

	created, err := e.store.CreateRun(ctx, run, actor)
	if err != nil {
		return Run{}, err
	}
	if writeRun {
		if _, lerr := e.store.AcquireLock(ctx, run.TargetKey, created.ID, e.opts.LockTTL, actor); lerr != nil {
			now := time.Now().UTC()
			_, _ = e.updateRun(ctx, created.ID, func(r *Run) {
				r.Status = RunFailed
				r.Summary = "启动失败：目标已有运行锁"
				r.EndedAt = &now
			}, actor)
			if errors.Is(lerr, ErrLockConflict) {
				if active, ok, aerr := e.activeWriteRun(ctx, run.TargetKey); aerr == nil && ok {
					return Run{}, &ActiveWriteRunError{TargetKey: run.TargetKey, Run: active}
				}
			}
			return Run{}, lerr
		}
	}
	e.launch(created, actor, false, writeRun)
	return created, nil
}

func (e *Engine) ResumeRun(ctx context.Context, runID string, actor Actor) (Run, error) {
	e.startMu.Lock()
	defer e.startMu.Unlock()

	run, err := e.store.GetRun(ctx, runID)
	if err != nil {
		return Run{}, err
	}
	if run.Status != RunInterrupted {
		return Run{}, fmt.Errorf("%w: 只有 interrupted 运行可以恢复，当前状态为 %s", ErrConflict, run.Status)
	}
	if actor == (Actor{}) {
		actor = run.Actor
	}
	definition, err := e.loadRunDefinition(ctx, run)
	if err != nil {
		return Run{}, err
	}
	writeRun, err := e.runHasWriteSteps(ctx, run, definition)
	if err != nil {
		return Run{}, err
	}
	if writeRun {
		if active, ok, aerr := e.activeWriteRun(ctx, run.TargetKey); aerr != nil {
			return Run{}, aerr
		} else if ok && active.ID != run.ID {
			return Run{}, &ActiveWriteRunError{TargetKey: run.TargetKey, Run: active}
		}
		if err := e.acquireOrRenewLock(ctx, run, actor); err != nil {
			return Run{}, err
		}
	}

	updated, err := e.updateRun(ctx, run.ID, func(r *Run) {
		r.Status = RunRunning
		r.EndedAt = nil
		r.FailureStep = ""
		r.CancelReason = ""
		r.Summary = "运行已恢复，继续执行未完成步骤"
	}, actor)
	if err != nil {
		return Run{}, err
	}
	_, _ = e.store.AppendEvent(ctx, Event{
		RunID: updated.ID, Kind: EventRunResumed,
		PlaybookKey: updated.PlaybookKey, PlaybookVersion: updated.PlaybookVersion,
		ProfileKey: updated.ProfileKey, Actor: actor, Reason: "resume",
	})
	e.launch(updated, actor, true, writeRun)
	return updated, nil
}

func (e *Engine) DecideGate(ctx context.Context, gateID, decision, comment, decidedBy string, actor Actor) (Gate, error) {
	gate, err := e.store.DecideGate(ctx, gateID, decision, comment, decidedBy, actor)
	if err != nil {
		return Gate{}, err
	}
	e.mu.Lock()
	active := e.runs[gate.RunID]
	e.mu.Unlock()
	if active != nil {
		select {
		case active.notify <- struct{}{}:
		default:
		}
	}
	return gate, nil
}

func (e *Engine) CancelRun(ctx context.Context, runID, reason string, actor Actor) (Run, error) {
	run, err := e.store.GetRun(ctx, runID)
	if err != nil {
		return Run{}, err
	}
	if strings.TrimSpace(reason) == "" {
		reason = "操作者取消运行"
	}
	switch run.Status {
	case RunSucceeded, RunFailed, RunRolledBack, RunCancelled:
		return run, fmt.Errorf("%w: 运行 %s 已结束（%s）", ErrConflict, run.ID, run.Status)
	}

	e.mu.Lock()
	active := e.runs[run.ID]
	e.mu.Unlock()
	if active != nil {
		active.mu.Lock()
		active.cancelRequested = true
		active.cancelReason = reason
		active.cancelActor = actor
		cancel := active.cancel
		active.mu.Unlock()
		cancel()
		select {
		case active.notify <- struct{}{}:
		default:
		}
		select {
		case <-active.done:
		case <-ctx.Done():
			return Run{}, ctx.Err()
		}
		return e.store.GetRun(ctx, run.ID)
	}

	cctx, cancel := cleanupContext()
	defer cancel()
	return e.finalizeStopped(cctx, run.ID, RunCancelled, reason, "运行已取消："+reason, actor, true)
}

func (e *Engine) WaitRun(ctx context.Context, runID string) (Run, error) {
	for {
		run, err := e.store.GetRun(ctx, runID)
		if err != nil {
			return Run{}, err
		}
		if isTerminalRunStatus(run.Status) {
			return run, nil
		}
		select {
		case <-ctx.Done():
			return Run{}, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func (e *Engine) launchWaitingRun(ctx context.Context, run Run) error {
	definition, err := e.loadRunDefinition(ctx, run)
	if err != nil {
		return err
	}
	writeRun, err := e.runHasWriteSteps(ctx, run, definition)
	if err != nil {
		return err
	}
	if writeRun {
		if err := e.acquireOrRenewLock(ctx, run, run.Actor); err != nil {
			return err
		}
	}
	e.launch(run, run.Actor, true, writeRun)
	return nil
}

func (e *Engine) launch(run Run, actor Actor, resumed, lockHeld bool) *activeRun {
	e.mu.Lock()
	if existing, ok := e.runs[run.ID]; ok {
		e.mu.Unlock()
		return existing
	}
	ctx, cancel := context.WithCancel(e.ctx)
	active := &activeRun{
		runID: run.ID, cancel: cancel, done: make(chan struct{}),
		notify: make(chan struct{}, 1),
	}
	e.runs[run.ID] = active
	e.wg.Add(1)
	e.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			e.mu.Lock()
			delete(e.runs, run.ID)
			e.mu.Unlock()
			close(active.done)
			e.wg.Done()
		}()
		e.runLoop(ctx, active, run, actor, resumed, lockHeld)
	}()
	return active
}

func (e *Engine) startHeartbeat(ctx context.Context, run Run, actor Actor) {
	interval := e.opts.HeartbeatInterval
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				hctx, cancel := context.WithTimeout(ctx, interval)
				_, _ = e.store.HeartbeatLock(hctx, run.TargetKey, run.ID, e.opts.LockTTL, actor)
				cancel()
			}
		}
	}()
}

func (e *Engine) runLoop(ctx context.Context, active *activeRun, run Run, actor Actor, resumed, lockHeld bool) {
	if lockHeld {
		e.startHeartbeat(ctx, run, actor)
	}
	definition, err := e.loadRunDefinition(ctx, run)
	if err != nil {
		e.failRun(ctx, active, run, PlaybookStep{ID: run.CurrentStep}, StepResult{}, err, actor, lockHeld)
		return
	}
	profile, err := profileFromSnapshot(run)
	if err != nil {
		e.failRun(ctx, active, run, PlaybookStep{ID: run.CurrentStep}, StepResult{}, err, actor, lockHeld)
		return
	}
	stepRuns, err := e.store.ListStepRuns(ctx, run.ID)
	if err != nil {
		e.failRun(ctx, active, run, PlaybookStep{ID: run.CurrentStep}, StepResult{}, err, actor, lockHeld)
		return
	}
	outputs := map[string]any{}
	succeeded := map[string]bool{}
	maxAttempt := map[string]int{}
	for _, sr := range stepRuns {
		if sr.Attempt > maxAttempt[sr.StepID] {
			maxAttempt[sr.StepID] = sr.Attempt
		}
		if sr.Status == StepSucceeded {
			succeeded[sr.StepID] = true
			if sr.Checkpoint != nil {
				if out, ok := sr.Checkpoint["output"]; ok {
					outputs[sr.StepID] = out
				}
			}
		}
	}

	ordered := orderPlaybookSteps(definition.Steps)
	for _, step := range ordered {
		if e.stopOrCancel(ctx, active, run, actor, lockHeld) {
			return
		}
		if succeeded[step.ID] {
			continue
		}
		resolved, rerr := e.store.resolveSnapshotBinding(ctx, profile, step.Capability, step.Version)
		if rerr != nil {
			e.failRun(ctx, active, run, step, StepResult{}, rerr, actor, lockHeld)
			return
		}
		capability := resolved.Capability
		safe := capability.Effect == EffectRead && capability.Idempotent

		outcome, gate, gerr := e.awaitGate(ctx, active, run, step, !safe, resumed, actor)
		if gerr != nil {
			if e.stopOrCancel(ctx, active, run, actor, lockHeld) {
				return
			}
			e.failRun(ctx, active, run, step, StepResult{}, gerr, actor, lockHeld)
			return
		}
		switch outcome {
		case gateRejected:
			cctx, cancel := cleanupContext()
			reason := "确认点被拒绝"
			if strings.TrimSpace(gate.Comment) != "" {
				reason += "：" + gate.Comment
			}
			if strings.TrimSpace(gate.DecidedBy) != "" {
				reason += "（" + gate.DecidedBy + "）"
			}
			_, _ = e.finalizeStopped(cctx, run.ID, RunCancelled, reason, "运行已取消："+reason, actor, lockHeld)
			cancel()
			return
		case gateCancelled:
			cctx, cancel := cleanupContext()
			reason := "确认点已取消"
			if strings.TrimSpace(gate.Comment) != "" {
				reason += "：" + gate.Comment
			}
			_, _ = e.finalizeStopped(cctx, run.ID, RunCancelled, reason, "运行已取消："+reason, actor, lockHeld)
			cancel()
			return
		}

		maxAttempts := 1
		var backoff time.Duration
		if step.Retry != nil {
			maxAttempts = step.Retry.MaxAttempts
			backoff = time.Duration(step.Retry.BackoffMS) * time.Millisecond
		}
		if maxAttempts < 1 {
			maxAttempts = 1
		}
		if maxAttempts > 3 {
			maxAttempts = 3
		}
		if !safe {
			maxAttempts = 1
		}
		attempt := maxAttempt[step.ID] + 1
		stepSucceeded := false
		var lastRes StepResult
		var lastErr error
		for try := 1; try <= maxAttempts; try++ {
			if e.stopOrCancel(ctx, active, run, actor, lockHeld) {
				return
			}
			res, execErr := e.executor.ExecuteStep(ctx, StepRequest{
				RunID: run.ID, StepID: step.ID, Attempt: attempt,
				Params: run.Params, StepOutputs: outputs, Actor: actor,
			})
			lastRes, lastErr = res, execErr
			maxAttempt[step.ID] = attempt
			if ctx.Err() != nil {
				e.stopOrCancel(ctx, active, run, actor, lockHeld)
				return
			}
			if execErr == nil && res.Succeeded {
				stepSucceeded = true
				if res.StepRun.Checkpoint != nil {
					if out, ok := res.StepRun.Checkpoint["output"]; ok {
						outputs[step.ID] = out
					}
				}
				break
			}
			if safe && res.StepRun.Retryable && try < maxAttempts {
				if backoff > 0 {
					timer := time.NewTimer(backoff)
					select {
					case <-ctx.Done():
						timer.Stop()
						e.stopOrCancel(ctx, active, run, actor, lockHeld)
						return
					case <-timer.C:
					}
				}
				attempt++
				continue
			}
			break
		}
		if !stepSucceeded {
			e.handleStepFailure(ctx, active, run, definition, step, lastRes, lastErr, outputs, actor, lockHeld)
			return
		}
	}

	lastStep := ""
	if len(ordered) > 0 {
		lastStep = ordered[len(ordered)-1].ID
	}
	now := time.Now().UTC()
	if lockHeld {
		e.releaseLock(ctx, run, actor)
	}
	if _, uerr := e.updateRun(ctx, run.ID, func(r *Run) {
		r.Status = RunSucceeded
		if lastStep != "" {
			r.CurrentStep = lastStep
		}
		r.FailureStep = ""
		r.CancelReason = ""
		r.Summary = fmt.Sprintf("剧本 %s@%d 执行成功，共 %d 个步骤", run.PlaybookKey, run.PlaybookVersion, len(definition.Steps))
		r.EndedAt = &now
	}, actor); uerr != nil {
		return
	}
}

type gateOutcome int

const (
	gateProceed gateOutcome = iota
	gateRejected
	gateCancelled
)

func (e *Engine) awaitGate(ctx context.Context, active *activeRun, run Run, step PlaybookStep, unsafe, resumed bool, actor Actor) (gateOutcome, Gate, error) {
	gates, err := e.store.ListGatesByRun(ctx, run.ID)
	if err != nil {
		return gateProceed, Gate{}, err
	}
	var latest *Gate
	var pending *Gate
	for i := range gates {
		g := gates[i]
		if g.StepID != step.ID {
			continue
		}
		copyG := g
		latest = &copyG
		if g.Status == GatePending {
			pending = &copyG
		}
	}
	if pending != nil {
		return e.waitForGate(ctx, active, run, step, *pending, actor)
	}
	needFresh := resumed && unsafe
	if latest != nil {
		switch latest.Status {
		case GateApproved:
			if !needFresh {
				return gateProceed, *latest, nil
			}
		case GateRejected:
			return gateRejected, *latest, nil
		}
	}
	if step.Gate == nil && !needFresh {
		return gateProceed, Gate{}, nil
	}
	var request Gate
	if step.Gate != nil {
		request = Gate{
			RunID: run.ID, StepID: step.ID, Status: GatePending,
			Prompt: step.Gate.Reason, RiskSummary: step.Gate.RiskSummary,
		}
	} else {
		request = Gate{
			RunID: run.ID, StepID: step.ID, Status: GatePending,
			Prompt:      fmt.Sprintf("恢复运行后继续步骤 %s（%s@%d）需要人工确认", step.ID, step.Capability, step.Version),
			RiskSummary: fmt.Sprintf("步骤 %s 为非只读或非幂等操作；服务重启后无法确认其是否已部分执行，必须由操作者确认后才能继续。", step.ID),
		}
	}
	created, rerr := e.store.RequestGate(ctx, request, actor)
	if rerr != nil {
		if errors.Is(rerr, ErrGateConflict) || errors.Is(rerr, ErrExists) {
			reloaded, lerr := e.store.ListGatesByRun(ctx, run.ID)
			if lerr != nil {
				return gateProceed, Gate{}, lerr
			}
			for _, g := range reloaded {
				if g.StepID == step.ID && g.Status == GatePending {
					return e.waitForGate(ctx, active, run, step, g, actor)
				}
			}
		}
		return gateProceed, Gate{}, rerr
	}
	return e.waitForGate(ctx, active, run, step, created, actor)
}

func (e *Engine) waitForGate(ctx context.Context, active *activeRun, run Run, step PlaybookStep, gate Gate, actor Actor) (gateOutcome, Gate, error) {
	if _, err := e.updateRun(ctx, run.ID, func(r *Run) {
		r.Status = RunWaitingGate
		r.CurrentStep = step.ID
		r.Summary = fmt.Sprintf("等待人工确认：步骤 %s", step.ID)
	}, actor); err != nil {
		return gateProceed, gate, err
	}
	ticker := time.NewTicker(e.opts.GatePollInterval)
	defer ticker.Stop()
	for {
		current, err := e.store.GetGate(ctx, gate.ID)
		if err == nil {
			switch current.Status {
			case GateApproved:
				if _, uerr := e.updateRun(ctx, run.ID, func(r *Run) {
					r.Status = RunRunning
					r.CurrentStep = step.ID
					r.Summary = fmt.Sprintf("确认点已批准，继续执行步骤 %s", step.ID)
				}, actor); uerr != nil {
					return gateProceed, current, uerr
				}
				return gateProceed, current, nil
			case GateRejected:
				return gateRejected, current, nil
			case GateCancelled:
				return gateCancelled, current, nil
			}
		} else if !isNotFound(err) {
			return gateProceed, Gate{}, err
		}
		select {
		case <-ctx.Done():
			return gateProceed, gate, ctx.Err()
		case <-active.notify:
		case <-ticker.C:
		}
	}
}

func (e *Engine) stopOrCancel(ctx context.Context, active *activeRun, run Run, actor Actor, lockHeld bool) bool {
	if ctx.Err() == nil {
		return false
	}
	active.mu.Lock()
	requested := active.cancelRequested
	reason := active.cancelReason
	cancelActor := active.cancelActor
	active.mu.Unlock()
	if requested {
		if cancelActor == (Actor{}) {
			cancelActor = actor
		}
		cctx, cancel := cleanupContext()
		defer cancel()
		_, _ = e.finalizeStopped(cctx, run.ID, RunCancelled, reason, "运行已取消："+reason, cancelActor, lockHeld)
	}
	return true
}

func (e *Engine) finalizeStopped(ctx context.Context, runID, status, reason, summary string, actor Actor, lockHeld bool) (Run, error) {
	current, err := e.store.GetRun(ctx, runID)
	if err != nil {
		return Run{}, err
	}
	if isTerminalRunStatus(current.Status) {
		if current.Status == status {
			return current, nil
		}
		return current, fmt.Errorf("%w: 运行 %s 已结束（%s）", ErrConflict, current.ID, current.Status)
	}
	if gates, gerr := e.store.ListGatesByRun(ctx, current.ID); gerr == nil {
		for _, g := range gates {
			if g.Status == GatePending {
				_, _ = e.store.CancelGate(ctx, g.ID, reason, actor)
			}
		}
	}
	e.markRunningSteps(ctx, current.ID, actor, StepCancelled, ErrorKindCanceled, "运行被取消，步骤中止")
	now := time.Now().UTC()
	if lockHeld {
		e.releaseLock(ctx, current, actor)
	}
	updated, err := e.updateRun(ctx, current.ID, func(r *Run) {
		r.Status = status
		r.CancelReason = reason
		r.Summary = summary
		r.EndedAt = &now
	}, actor)
	if err != nil {
		return Run{}, err
	}
	return updated, nil
}

func (e *Engine) failRun(ctx context.Context, active *activeRun, run Run, step PlaybookStep, res StepResult, stepErr error, actor Actor, lockHeld bool) {
	if e.stopOrCancel(ctx, active, run, actor, lockHeld) {
		return
	}
	stepID := step.ID
	if stepID == "" {
		stepID = res.StepRun.StepID
	}
	summary := e.stepFailureSummary(step, res, stepErr)
	now := time.Now().UTC()
	if lockHeld {
		e.releaseLock(ctx, run, actor)
	}
	_, uerr := e.updateRun(ctx, run.ID, func(r *Run) {
		r.Status = RunFailed
		r.CurrentStep = stepID
		r.FailureStep = stepID
		r.Summary = summary
		r.EndedAt = &now
	}, actor)
	if uerr != nil {
		return
	}
}

func (e *Engine) updateRun(ctx context.Context, runID string, mutate func(*Run), actor Actor) (Run, error) {
	var lastErr error
	for i := 0; i < runUpdateRetryWindow; i++ {
		current, err := e.store.GetRun(ctx, runID)
		if err != nil {
			return Run{}, err
		}
		mutate(&current)
		updated, err := e.store.UpdateRun(ctx, current, current.Rev, actor)
		if err == nil {
			return updated, nil
		}
		lastErr = err
		if !errors.Is(err, ErrConflict) {
			return Run{}, err
		}
		select {
		case <-ctx.Done():
			return Run{}, ctx.Err()
		case <-time.After(15 * time.Millisecond):
		}
	}
	return Run{}, lastErr
}

func (e *Engine) markRunningSteps(ctx context.Context, runID string, actor Actor, status, errorKind, summary string) {
	steps, err := e.store.ListStepRuns(ctx, runID)
	if err != nil {
		return
	}
	refsByStep := map[string][]string{}
	if evidence, eerr := e.store.ListEvidence(ctx, runID, EvidenceFilter{Limit: 500}); eerr == nil {
		for _, ev := range evidence {
			refsByStep[ev.StepID] = append(refsByStep[ev.StepID], ev.ID)
		}
	}
	now := time.Now().UTC()
	for _, sr := range steps {
		if sr.Status != StepRunning {
			continue
		}
		sr.Status = status
		sr.ErrorKind = errorKind
		sr.Retryable = false
		sr.OutputSummary = summary
		if len(sr.EvidenceRefs) == 0 {
			sr.EvidenceRefs = refsByStep[sr.StepID]
		}
		sr.EndedAt = &now
		_, _ = e.store.UpdateStepRun(ctx, sr, actor)
	}
}

func (e *Engine) releaseLock(ctx context.Context, run Run, actor Actor) {
	if strings.TrimSpace(run.TargetKey) == "" || strings.TrimSpace(run.ID) == "" {
		return
	}
	for attempt := 0; attempt < 5; attempt++ {
		err := e.store.ReleaseLock(ctx, run.TargetKey, run.ID, actor)
		if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrLockConflict) || errors.Is(err, ErrValidation) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (e *Engine) cleanupStaleLocks(ctx context.Context) error {
	locks, err := e.store.ListLocks(ctx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	for _, lock := range locks {
		if lock.ExpiresAt.After(now) {
			continue
		}
		actor := Actor{}
		run, err := e.store.GetRun(ctx, lock.RunID)
		if err == nil {
			if isActiveRunStatus(run.Status) {
				continue
			}
			actor = run.Actor
		} else if !isNotFound(err) {
			return err
		}
		_ = e.store.ReleaseLock(ctx, lock.TargetKey, lock.RunID, actor)
	}
	return nil
}

func (e *Engine) activeWriteRun(ctx context.Context, targetKey string) (Run, bool, error) {
	lock, err := e.store.GetLock(ctx, targetKey)
	if err != nil {
		if isNotFound(err) {
			return Run{}, false, nil
		}
		return Run{}, false, err
	}
	holder, err := e.store.GetRun(ctx, lock.RunID)
	if err != nil {
		if isNotFound(err) {
			return Run{}, false, nil
		}
		return Run{}, false, err
	}
	if isActiveRunStatus(holder.Status) {
		return holder, true, nil
	}
	return Run{}, false, nil
}

func (e *Engine) acquireOrRenewLock(ctx context.Context, run Run, actor Actor) error {
	if strings.TrimSpace(run.TargetKey) == "" {
		return nil
	}
	lock, err := e.store.GetLock(ctx, run.TargetKey)
	if err == nil && lock.RunID == run.ID && lock.ExpiresAt.After(time.Now().UTC()) {
		_, herr := e.store.HeartbeatLock(ctx, run.TargetKey, run.ID, e.opts.LockTTL, actor)
		if herr == nil {
			return nil
		}
		if !errors.Is(herr, ErrLockConflict) && !isNotFound(herr) {
			return herr
		}
	} else if err != nil && !isNotFound(err) {
		return err
	}
	if _, aerr := e.store.AcquireLock(ctx, run.TargetKey, run.ID, e.opts.LockTTL, actor); aerr != nil {
		if errors.Is(aerr, ErrLockConflict) {
			if active, ok, werr := e.activeWriteRun(ctx, run.TargetKey); werr == nil && ok && active.ID != run.ID {
				return &ActiveWriteRunError{TargetKey: run.TargetKey, Run: active}
			}
		}
		return aerr
	}
	return nil
}

func (e *Engine) loadRunDefinition(ctx context.Context, run Run) (PlaybookDefinition, error) {
	pv, err := e.store.GetPlaybookVersion(ctx, run.PlaybookKey, run.PlaybookVersion)
	if err != nil {
		return PlaybookDefinition{}, err
	}
	return parseStoredPlaybookDocument(pv.Definition)
}

func (e *Engine) runHasWriteSteps(ctx context.Context, run Run, definition PlaybookDefinition) (bool, error) {
	profile, err := profileFromSnapshot(run)
	if err != nil {
		return false, err
	}
	steps := append([]PlaybookStep{}, definition.Steps...)
	if definition.OnFailure != nil {
		steps = append(steps, definition.OnFailure.Steps...)
	}
	for _, step := range steps {
		resolved, rerr := e.store.resolveSnapshotBinding(ctx, profile, step.Capability, step.Version)
		if rerr != nil {
			return false, rerr
		}
		if resolved.Capability.Effect == EffectWrite || resolved.Capability.Effect == EffectDestructive {
			return true, nil
		}
	}
	return false, nil
}

func preflightHasWrite(result PreflightResult) bool {
	for _, binding := range result.Bindings {
		if binding.Capability.Effect == EffectWrite || binding.Capability.Effect == EffectDestructive {
			return true
		}
	}
	return false
}

func orderPlaybookSteps(steps []PlaybookStep) []PlaybookStep {
	if len(steps) <= 1 {
		return append([]PlaybookStep{}, steps...)
	}
	indexByID := make(map[string]int, len(steps))
	for i, step := range steps {
		indexByID[step.ID] = i
	}
	indegree := make([]int, len(steps))
	dependents := make([][]int, len(steps))
	for i, step := range steps {
		for _, dep := range step.DependsOn {
			j, ok := indexByID[strings.TrimSpace(dep)]
			if !ok || j == i {
				continue
			}
			indegree[i]++
			dependents[j] = append(dependents[j], i)
		}
	}
	ordered := make([]PlaybookStep, 0, len(steps))
	used := make([]bool, len(steps))
	for len(ordered) < len(steps) {
		next := -1
		for i := range steps {
			if !used[i] && indegree[i] == 0 {
				next = i
				break
			}
		}
		if next == -1 {
			return append([]PlaybookStep{}, steps...)
		}
		used[next] = true
		ordered = append(ordered, steps[next])
		for _, dep := range dependents[next] {
			indegree[dep]--
		}
	}
	return ordered
}

func cleanupContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), cleanupWriteTimeout)
}

func isActiveRunStatus(status string) bool {
	return status == RunRunning || status == RunWaitingGate
}

func isTerminalRunStatus(status string) bool {
	switch status {
	case RunSucceeded, RunFailed, RunRolledBack, RunCancelled:
		return true
	}
	return false
}
