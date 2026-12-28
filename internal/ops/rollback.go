package ops

import (
	"context"
	"fmt"
	"strings"
	"time"
)

func rollbackTriggered(def PlaybookDefinition, stepID string) bool {
	if def.OnFailure == nil || len(def.OnFailure.Steps) == 0 {
		return false
	}
	for _, trigger := range def.OnFailure.TriggerSteps {
		if strings.TrimSpace(trigger) == stepID {
			return true
		}
	}
	return false
}

func (e *Engine) handleStepFailure(ctx context.Context, active *activeRun, run Run, definition PlaybookDefinition, step PlaybookStep, res StepResult, stepErr error, outputs map[string]any, actor Actor, lockHeld bool) {
	if e.stopOrCancel(ctx, active, run, actor, lockHeld) {
		return
	}
	stepID := step.ID
	if stepID == "" {
		stepID = res.StepRun.StepID
	}
	if !rollbackTriggered(definition, stepID) {
		e.failRun(ctx, active, run, step, res, stepErr, actor, lockHeld)
		return
	}
	e.executeRollback(ctx, active, run, definition, step, res, stepErr, outputs, actor, lockHeld)
}

func (e *Engine) executeRollback(ctx context.Context, active *activeRun, run Run, definition PlaybookDefinition, failedStep PlaybookStep, res StepResult, stepErr error, outputs map[string]any, actor Actor, lockHeld bool) {
	failedStepID := failedStep.ID
	if failedStepID == "" {
		failedStepID = res.StepRun.StepID
	}
	originalSummary := e.stepFailureSummary(failedStep, res, stepErr)
	_, _ = e.updateRun(ctx, run.ID, func(r *Run) {
		r.Status = RunRunning
		if failedStepID != "" {
			r.CurrentStep = failedStepID
		}
		r.FailureStep = failedStepID
		r.Summary = e.truncateRunSummary(originalSummary + "；正在执行剧本声明的回滚")
	}, actor)

	rollbackOutputs := make(map[string]any, len(outputs)+len(definition.OnFailure.Steps))
	for id, output := range outputs {
		rollbackOutputs[id] = output
	}
	executed := make([]string, 0, len(definition.OnFailure.Steps))
	for _, step := range orderPlaybookSteps(definition.OnFailure.Steps) {
		if e.stopOrCancel(ctx, active, run, actor, lockHeld) {
			return
		}
		stepRes, execErr := e.executor.ExecuteStep(ctx, StepRequest{
			RunID: run.ID, StepID: step.ID, Attempt: 1,
			Params: run.Params, StepOutputs: rollbackOutputs, Actor: actor,
		})
		if ctx.Err() != nil {
			e.stopOrCancel(ctx, active, run, actor, lockHeld)
			return
		}
		if execErr == nil && stepRes.Succeeded {
			if stepRes.StepRun.RunID != "" {
				updated := stepRes.StepRun
				updated.Status = StepRolledBack
				if saved, err := e.store.UpdateStepRun(ctx, updated, actor); err == nil {
					stepRes.StepRun = saved
				}
			}
			executed = append(executed, step.ID)
			if stepRes.StepRun.Checkpoint != nil {
				if out, ok := stepRes.StepRun.Checkpoint["output"]; ok {
					rollbackOutputs[step.ID] = out
				}
			}
			continue
		}

		rollbackStepID := step.ID
		if rollbackStepID == "" {
			rollbackStepID = stepRes.StepRun.StepID
		}
		if stepRes.StepRun.RunID != "" {
			updated := stepRes.StepRun
			updated.Status = StepRollbackFailed
			_, _ = e.store.UpdateStepRun(ctx, updated, actor)
		}
		rollbackSummary := e.stepFailureSummary(step, stepRes, execErr)
		summary := e.truncateRunSummary(originalSummary + "；回滚失败：" + rollbackSummary)
		now := time.Now().UTC()
		if lockHeld {
			e.releaseLock(ctx, run, actor)
		}
		_, _ = e.updateRun(ctx, run.ID, func(r *Run) {
			r.Status = RunFailed
			r.CurrentStep = rollbackStepID
			r.FailureStep = rollbackStepID
			r.Summary = summary
			r.EndedAt = &now
		}, actor)
		return
	}

	lastStep := failedStepID
	if len(executed) > 0 {
		lastStep = executed[len(executed)-1]
	}
	summary := originalSummary + "；已执行剧本声明的回滚"
	if len(executed) > 0 {
		summary += "（" + strings.Join(executed, "、") + "）"
	}
	summary = e.truncateRunSummary(summary)
	now := time.Now().UTC()
	if lockHeld {
		e.releaseLock(ctx, run, actor)
	}
	_, _ = e.updateRun(ctx, run.ID, func(r *Run) {
		r.Status = RunRolledBack
		if lastStep != "" {
			r.CurrentStep = lastStep
		}
		r.FailureStep = failedStepID
		r.Summary = summary
		r.EndedAt = &now
	}, actor)
}

func (e *Engine) stepFailureSummary(step PlaybookStep, res StepResult, stepErr error) string {
	kind := res.ErrorKind
	if kind == "" && res.StepRun.ErrorKind != "" {
		kind = res.StepRun.ErrorKind
	}
	stepID := step.ID
	if stepID == "" {
		stepID = res.StepRun.StepID
	}
	summary := fmt.Sprintf("步骤 %s 执行失败", stepID)
	if kind != "" {
		summary += "（" + kind + "）"
	}
	if res.Summary != "" {
		summary += "：" + res.Summary
	} else if kind == "" {
		if stepErr != nil {
			summary += "：" + stepErr.Error()
		} else {
			summary += "：步骤未生成执行记录"
		}
	}
	return e.truncateRunSummary(summary)
}

func (e *Engine) truncateRunSummary(summary string) string {
	if e.executor == nil {
		return summary
	}
	out, _ := truncateUTF8Bytes(summary, e.executor.summaryMaxBytes())
	return out
}
