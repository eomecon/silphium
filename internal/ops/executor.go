package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type ExecutorOptions struct {
	SecretResolver        SecretResolver
	LocalSandbox          *LocalSandbox
	DockerSandbox         *DockerSandbox
	WorkRoot              string
	MaxEvidenceBytes      int
	MaxSummaryBytes       int
	DefaultMaxOutputBytes int
	RedactorFactory       func(secrets []string) (Redactor, error)
	RecordEvidence        func(ctx context.Context, e Evidence, actor Actor) (Evidence, error)
	HTTPClient            *http.Client
}

type Executor struct {
	store *Store
	opts  ExecutorOptions
}

func NewExecutor(st *Store, opts ExecutorOptions) *Executor {
	if opts.SecretResolver == nil {
		opts.SecretResolver = NewLocalSecretResolver(nil)
	}
	if opts.LocalSandbox == nil {
		opts.LocalSandbox = NewLocalSandbox()
	}
	if opts.DockerSandbox == nil {
		opts.DockerSandbox = NewDockerSandbox()
	}
	if strings.TrimSpace(opts.WorkRoot) == "" {
		opts.WorkRoot = defaultOpsWorkRoot()
	}
	return &Executor{store: st, opts: opts}
}

func (e *Executor) secrets() SecretResolver {
	if e == nil || e.opts.SecretResolver == nil {
		return NewLocalSecretResolver(nil)
	}
	return e.opts.SecretResolver
}

func (e *Executor) local() *LocalSandbox {
	if e == nil || e.opts.LocalSandbox == nil {
		return NewLocalSandbox()
	}
	return e.opts.LocalSandbox
}

func (e *Executor) docker() *DockerSandbox {
	if e == nil || e.opts.DockerSandbox == nil {
		return NewDockerSandbox()
	}
	return e.opts.DockerSandbox
}

func (e *Executor) newRedactor(secrets []string) (Redactor, error) {
	if e != nil && e.opts.RedactorFactory != nil {
		redactor, err := e.opts.RedactorFactory(secrets)
		if err != nil {
			return nil, err
		}
		if redactor == nil {
			return nil, fmt.Errorf("redactor 工厂返回空值")
		}
		return redactor, nil
	}
	return NewRedactor(secrets...), nil
}

type StepRequest struct {
	RunID       string
	StepID      string
	Attempt     int
	Params      map[string]any
	StepOutputs map[string]any
	Actor       Actor
}

type StepResult struct {
	StepRun    StepRun
	Output     any
	Summary    string
	Evidence   []Evidence
	Succeeded  bool
	ErrorKind  string
	Retryable  bool
	ExitCode   int
	HTTPStatus int
	Sandbox    string
}

type preparedStep struct {
	run         Run
	version     PlaybookVersion
	definition  PlaybookDefinition
	step        PlaybookStep
	profile     Profile
	resolved    ResolvedBinding
	params      map[string]any
	stepOutputs map[string]any
	input       map[string]any
	inputDigest string
	adapterCtx  map[string]any
	args        []string
	targetURL   string
	method      string
	timeout     time.Duration
	maxOutput   int
	needsDocker bool
	image       string
	sandboxName string
	plan        map[string]any
}

func findPlaybookStep(def PlaybookDefinition, stepID string) (PlaybookStep, bool) {
	for _, step := range def.Steps {
		if step.ID == stepID {
			return step, true
		}
	}
	if def.OnFailure != nil {
		for _, step := range def.OnFailure.Steps {
			if step.ID == stepID {
				return step, true
			}
		}
	}
	return PlaybookStep{}, false
}

func SnapshotProfile(profile Profile) map[string]any {
	raw, err := json.Marshal(profile)
	if err != nil {
		return map[string]any{}
	}
	var snapshot map[string]any
	if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot == nil {
		return map[string]any{}
	}
	return snapshot
}

func profileFromSnapshot(run Run) (Profile, error) {
	if len(run.ProfileSnapshot) == 0 {
		return Profile{}, fmt.Errorf("%w: run %s 缺少 profile 快照；启动运行时必须固定 profile 版本", ErrValidation, run.ID)
	}
	raw, err := json.Marshal(run.ProfileSnapshot)
	if err != nil {
		return Profile{}, fmt.Errorf("%w: run %s 的 profile 快照无法序列化: %v", ErrValidation, run.ID, err)
	}
	var profile Profile
	if err := json.Unmarshal(raw, &profile); err != nil {
		return Profile{}, fmt.Errorf("%w: run %s 的 profile 快照无效: %v", ErrValidation, run.ID, err)
	}
	if strings.TrimSpace(profile.Key) == "" {
		profile.Key = run.ProfileKey
	}
	if strings.TrimSpace(run.ProfileKey) != "" && profile.Key != run.ProfileKey {
		return Profile{}, fmt.Errorf("%w: run %s 的 profile 快照 key %q 与运行不一致", ErrValidation, run.ID, profile.Key)
	}
	return profile, nil
}

func (s *Store) resolveSnapshotBinding(ctx context.Context, profile Profile, capabilityKey string, capabilityVersion int) (ResolvedBinding, error) {
	if capabilityVersion <= 0 {
		return ResolvedBinding{}, fmt.Errorf("%w: 步骤引用的 capability %s 缺少版本", ErrValidation, capabilityKey)
	}
	var matches []Binding
	for _, binding := range profile.Bindings {
		if binding.Capability == capabilityKey && binding.CapabilityVersion == capabilityVersion {
			matches = append(matches, binding)
		}
	}
	switch len(matches) {
	case 0:
		return ResolvedBinding{}, fmt.Errorf("%w: profile %q 未绑定 capability %s@%d；请更新 profile 绑定", ErrValidation, profile.Key, capabilityKey, capabilityVersion)
	case 1:
		return s.resolveProfileBinding(ctx, profile, matches[0])
	default:
		return ResolvedBinding{}, fmt.Errorf("%w: profile %q 为 capability %s@%d 配置了多个绑定，请只保留一个", ErrValidation, profile.Key, capabilityKey, capabilityVersion)
	}
}

func (e *Executor) prepareStep(ctx context.Context, req StepRequest) (*preparedStep, error) {
	if strings.TrimSpace(req.RunID) == "" {
		return nil, fmt.Errorf("%w: 必须指定 run_id", ErrValidation)
	}
	if strings.TrimSpace(req.StepID) == "" {
		return nil, fmt.Errorf("%w: 必须指定 step_id", ErrValidation)
	}
	run, err := e.store.GetRun(ctx, req.RunID)
	if err != nil {
		return nil, err
	}
	version, err := e.store.GetPlaybookVersion(ctx, run.PlaybookKey, run.PlaybookVersion)
	if err != nil {
		return nil, err
	}
	definition, err := parseStoredPlaybookDocument(version.Definition)
	if err != nil {
		return nil, err
	}
	step, ok := findPlaybookStep(definition, req.StepID)
	if !ok {
		return nil, fmt.Errorf("%w: 运行 %s 固定的剧本 %s@%d 中没有步骤 %q", ErrValidation, run.ID, run.PlaybookKey, run.PlaybookVersion, req.StepID)
	}
	profile, err := profileFromSnapshot(run)
	if err != nil {
		return nil, err
	}
	resolved, err := e.store.resolveSnapshotBinding(ctx, profile, step.Capability, step.Version)
	if err != nil {
		return nil, err
	}
	params := req.Params
	if params == nil {
		params = run.Params
	}
	if params == nil {
		params = map[string]any{}
	}
	stepOutputs := req.StepOutputs
	if stepOutputs == nil {
		stepOutputs = map[string]any{}
	}
	input, err := renderStepInput(step, params, stepOutputs)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	if err := validateJSONSchema(resolved.Capability.InputSchema, input, "input"); err != nil {
		return nil, fmt.Errorf("%w: 步骤 %s 输入不符合能力 schema: %v", ErrValidation, step.ID, err)
	}
	prep := &preparedStep{
		run:         run,
		version:     version,
		definition:  definition,
		step:        step,
		profile:     profile,
		resolved:    resolved,
		params:      params,
		stepOutputs: stepOutputs,
		input:       input,
		inputDigest: canonicalJSONDigest(input),
		timeout:     effectiveTimeout(resolved.Capability, resolved.Adapter),
		maxOutput:   effectiveMaxOutput(resolved.Adapter, e.defaultMaxOutputBytes()),
		needsDocker: needsDockerSandbox(resolved.Capability, resolved.Adapter, profile),
		image:       resolveDockerImage(profile, resolved.Adapter),
	}
	adapter := resolved.Adapter
	switch adapter.Kind {
	case AdapterKindCLI:
		if err := validateSandboxCommand(adapter.Command); err != nil {
			return nil, err
		}
		if prep.needsDocker && prep.image == "" {
			return nil, fmt.Errorf("%w: 步骤 %s 为写操作，必须使用 Docker 沙箱，但 adapter %s@%d 缺少 image；请为 adapter 配置 image 或在 profile policy 设置 docker_image",
				ErrValidation, step.ID, adapter.Key, adapter.Version)
		}
		prep.sandboxName = "local"
		if prep.needsDocker {
			prep.sandboxName = "docker"
		}
		prep.adapterCtx = templateAdapterContext(input, params, stepOutputs)
		args := make([]string, len(adapter.ArgsTemplate))
		for i, tmpl := range adapter.ArgsTemplate {
			rendered, err := renderTemplateString(tmpl, prep.adapterCtx)
			if err != nil {
				return nil, fmt.Errorf("%w: 渲染 adapter %s 的第 %d 个参数失败: %v", ErrValidation, adapter.Key, i, err)
			}
			if strings.ContainsRune(rendered, 0) {
				return nil, fmt.Errorf("%w: adapter %s 参数包含空字节", ErrValidation, adapter.Key)
			}
			args[i] = rendered
		}
		prep.args = args
	case AdapterKindHTTP:
		prep.sandboxName = "http"
		prep.adapterCtx = templateAdapterContext(input, params, stepOutputs)
		target, err := renderTemplateString(adapter.URL, prep.adapterCtx)
		if err != nil {
			return nil, fmt.Errorf("%w: 渲染 adapter %s 的 URL 失败: %v", ErrValidation, adapter.Key, err)
		}
		parsed, err := url.Parse(target)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return nil, fmt.Errorf("%w: adapter %s 的 URL 必须是合法的 http/https 地址", ErrValidation, adapter.Key)
		}
		if parsed.User != nil {
			return nil, fmt.Errorf("%w: adapter %s 的 URL 不能内嵌用户名或密钥；请使用 headers_ref", ErrValidation, adapter.Key)
		}
		method := strings.ToUpper(strings.TrimSpace(adapter.Method))
		if method == "" {
			method = http.MethodGet
		}
		if !validHTTPMethod(method) {
			return nil, fmt.Errorf("%w: adapter %s 的 HTTP method %q 无效", ErrValidation, adapter.Key, adapter.Method)
		}
		if issues := validateAdapterHeaderRefs(profile, adapter); len(issues) > 0 {
			return nil, fmt.Errorf("%w: %s", ErrValidation, issues[0].Message)
		}
		prep.targetURL = target
		prep.method = method
	default:
		return nil, &ExecutionError{Kind: ErrorKindUnsupportedAdapter, Message: fmt.Sprintf("不支持的 adapter kind %q；v1 只支持 cli 与 http", adapter.Kind)}
	}
	plan := map[string]any{
		"capability":         resolved.Capability.Key,
		"capability_version": resolved.Capability.Version,
		"adapter":            adapter.Key,
		"adapter_version":    adapter.Version,
		"kind":               adapter.Kind,
		"sandbox":            prep.sandboxName,
		"input":              input,
	}
	if prep.needsDocker {
		plan["docker_required"] = true
		if prep.image != "" {
			plan["image"] = prep.image
		}
	}
	if adapter.Kind == AdapterKindCLI {
		plan["command"] = adapter.Command
		plan["args"] = prep.args
		plan["env_names"] = sortedEnvAllowlist(adapter.EnvAllowlist)
		plan["workdir"] = "temp"
		if prep.needsDocker {
			plan["network"] = dockerNetworkMode(adapter.Network)
		}
	} else {
		plan["method"] = prep.method
		plan["url"] = prep.targetURL
		plan["header_names"] = sortedKeys(adapter.HeadersRef)
		plan["network_allowed"] = networkAllowed(profile, adapter)
	}
	prep.plan = plan
	return prep, nil
}

func sortedEnvAllowlist(items []string) []string {
	seen := make(map[string]bool, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func effectiveTimeout(capability Capability, adapter Adapter) time.Duration {
	seconds := adapter.TimeoutSec
	if seconds <= 0 {
		seconds = capability.TimeoutSec
	}
	if seconds <= 0 {
		return defaultSandboxTimeout
	}
	return time.Duration(seconds) * time.Second
}

func effectiveMaxOutput(adapter Adapter, fallback int) int {
	if adapter.MaxOutputBytes > 0 {
		return adapter.MaxOutputBytes
	}
	if fallback > 0 {
		return fallback
	}
	return DefaultEvidenceMaxBytes
}

func (e *Executor) ExecuteStep(ctx context.Context, req StepRequest) (StepResult, error) {
	prep, err := e.prepareStep(ctx, req)
	if err != nil {
		return StepResult{}, err
	}
	if prep.needsDocker {
		if err := e.docker().Available(ctx); err != nil {
			return StepResult{}, err
		}
	}
	actor := req.Actor
	if actor == (Actor{}) {
		actor = prep.run.Actor
	}
	attempt := req.Attempt
	if attempt <= 0 {
		attempt = 1
	}
	created, err := e.store.CreateStepRun(ctx, StepRun{
		RunID:             prep.run.ID,
		StepID:            prep.step.ID,
		Capability:        prep.resolved.Capability.Key,
		CapabilityVersion: prep.resolved.Capability.Version,
		Adapter:           prep.resolved.Adapter.Key,
		AdapterVersion:    prep.resolved.Adapter.Version,
		Attempt:           attempt,
		Status:            StepRunning,
		InputDigest:       prep.inputDigest,
		StartedAt:         time.Now().UTC(),
	}, actor)
	if err != nil {
		return StepResult{}, err
	}

	refs := make([]string, 0, 3)
	evidenceList := make([]Evidence, 0, 3)
	checkpoint := map[string]any{"sandbox": prep.sandboxName}

	planRedactor, err := e.newRedactor(nil)
	if err != nil {
		res, ferr := e.failStep(ctx, prep, created, actor, execError(ErrorKindRedactionFailed, "证据脱敏器初始化失败，步骤按失败处理且未存储原始输出"), refs, evidenceList, checkpoint, nil)
		return res, ferr
	}
	planJSON, err := json.Marshal(prep.plan)
	if err != nil {
		res, ferr := e.failStep(ctx, prep, created, actor, fmt.Errorf("%w: 无法序列化执行计划: %v", ErrValidation, err), refs, evidenceList, checkpoint, planRedactor)
		return res, ferr
	}
	planEvidence, err := e.writeEvidence(ctx, prep.run, prep.step.ID, EvidencePlan, "application/json", string(planJSON), false, planRedactor, actor)
	if err != nil {
		res, ferr := e.failStep(ctx, prep, created, actor, err, refs, evidenceList, checkpoint, planRedactor)
		return res, ferr
	}
	refs = append(refs, planEvidence.ID)
	evidenceList = append(evidenceList, planEvidence)

	adapter := prep.resolved.Adapter
	var env map[string]string
	var headers http.Header
	var secretValues []string
	if adapter.Kind == AdapterKindCLI {
		env, secretValues, err = resolveCLIEnv(ctx, e.secrets(), prep.profile, adapter)
	} else {
		headers, err = resolveHTTPHeaders(ctx, e.secrets(), prep.profile, adapter)
		if err == nil {
			for _, name := range sortedKeys(adapter.HeadersRef) {
				if value := headers.Get(name); value != "" {
					secretValues = append(secretValues, value)
				}
			}
			secretValues = uniqueStrings(secretValues)
		}
	}
	if err != nil {
		res, ferr := e.failStep(ctx, prep, created, actor, toExecutionError(err, ErrorKindSecretResolution), refs, evidenceList, checkpoint, planRedactor)
		return res, ferr
	}
	redactor, err := e.newRedactor(secretValues)
	if err != nil {
		res, ferr := e.failStep(ctx, prep, created, actor, execError(ErrorKindRedactionFailed, "证据脱敏器初始化失败，步骤按失败处理且未存储原始输出"), refs, evidenceList, checkpoint, planRedactor)
		return res, ferr
	}

	var runtimeErr error
	var output any
	var summaryText string
	var exitCode, httpStatus, stdoutLen, stderrLen int
	var duration time.Duration
	var timedOut, outputLimit bool

	if adapter.Kind == AdapterKindCLI {
		sreq := SandboxRequest{
			RunID:          prep.run.ID,
			StepID:         prep.step.ID,
			Command:        adapter.Command,
			Args:           prep.args,
			Env:            env,
			Timeout:        prep.timeout,
			MaxOutputBytes: prep.maxOutput,
			WorkRoot:       e.opts.WorkRoot,
			Image:          prep.image,
			Network:        adapter.Network,
			Mounts:         adapter.Mounts,
		}
		var sres SandboxResult
		if prep.needsDocker {
			sres, runtimeErr = e.docker().Run(ctx, sreq)
		} else {
			sres, runtimeErr = e.local().Run(ctx, sreq)
		}
		if sres.Sandbox != "" {
			prep.sandboxName = sres.Sandbox
		}
		exitCode = sres.ExitCode
		duration = sres.Duration
		timedOut = sres.TimedOut
		outputLimit = sres.OutputLimitExceeded
		stdoutLen = len(sres.Stdout)
		stderrLen = len(sres.Stderr)
		if len(sres.Stdout) > 0 {
			ev, eerr := e.writeEvidence(ctx, prep.run, prep.step.ID, EvidenceStdout, "text/plain", string(sres.Stdout), outputLimit, redactor, actor)
			if eerr != nil {
				runtimeErr = eerr
			} else {
				refs = append(refs, ev.ID)
				evidenceList = append(evidenceList, ev)
			}
		}
		if runtimeErr == nil || !isEvidenceFailure(runtimeErr) {
			if len(sres.Stderr) > 0 {
				ev, eerr := e.writeEvidence(ctx, prep.run, prep.step.ID, EvidenceStderr, "text/plain", string(sres.Stderr), outputLimit, redactor, actor)
				if eerr != nil {
					runtimeErr = eerr
				} else {
					refs = append(refs, ev.ID)
					evidenceList = append(evidenceList, ev)
				}
			}
		}
		if runtimeErr == nil {
			output = parseCLIOutput(sres.Stdout)
			summaryText = summarizeOutput(output, sres.Stdout)
		}
	} else {
		httpRes, herr := performHTTPRequest(ctx, e, prep, headers)
		httpStatus = httpRes.StatusCode
		duration = httpRes.Duration
		timedOut = httpRes.TimedOut
		outputLimit = httpRes.OutputLimitExceeded
		runtimeErr = herr
		if len(httpRes.Body) > 0 {
			ev, eerr := e.writeEvidence(ctx, prep.run, prep.step.ID, EvidenceHTTPResponse, httpRes.MediaType, string(httpRes.Body), outputLimit, redactor, actor)
			if eerr != nil {
				runtimeErr = eerr
			} else {
				refs = append(refs, ev.ID)
				evidenceList = append(evidenceList, ev)
			}
		}
		if runtimeErr == nil {
			output = parseHTTPOutput(httpRes.Body, httpRes.MediaType)
			summaryText = summarizeOutput(output, httpRes.Body)
		}
	}

	checkpoint = buildCheckpoint(prep.sandboxName, exitCode, httpStatus, stdoutLen, stderrLen, duration, timedOut, outputLimit)
	if runtimeErr == nil {
		summary, rerr := redactSummary(redactor, summaryText, e.summaryMaxBytes())
		if rerr != nil {
			failure := execError(ErrorKindRedactionFailed, "步骤摘要脱敏失败，未保存原始内容")
			res, ferr := e.completeStep(ctx, prep, created, actor, StepFailed, "", failure.Kind, false, checkpoint, refs, evidenceList, nil, failure)
			res.ExitCode = exitCode
			res.HTTPStatus = httpStatus
			return res, ferr
		}
		if oerr := storeStepOutputCheckpoint(checkpoint, output, redactor); oerr != nil {
			failure := execError(ErrorKindRedactionFailed, "步骤输出脱敏失败，未保存原始内容")
			res, ferr := e.completeStep(ctx, prep, created, actor, StepFailed, "", failure.Kind, false, checkpoint, refs, evidenceList, nil, failure)
			res.ExitCode = exitCode
			res.HTTPStatus = httpStatus
			return res, ferr
		}
		if verr := evaluateStepExpectations(prep.step, output, prep.params, prep.stepOutputs); verr != nil {
			failure := execError(ErrorKindVerification, "验证失败："+verr.Error())
			res, ferr := e.failStep(ctx, prep, created, actor, failure, refs, evidenceList, checkpoint, redactor)
			res.ExitCode = exitCode
			res.HTTPStatus = httpStatus
			return res, ferr
		}
		res, ferr := e.completeStep(ctx, prep, created, actor, StepSucceeded, summary, "", false, checkpoint, refs, evidenceList, output, nil)
		res.ExitCode = exitCode
		res.HTTPStatus = httpStatus
		return res, ferr
	}

	finalErr := toExecutionError(runtimeErr, ErrorKindExecution)
	redactedMsg, rerr := redactor.Redact(finalErr.Message)
	if rerr != nil {
		failure := execError(ErrorKindRedactionFailed, "步骤摘要脱敏失败，未保存原始内容")
		res, ferr := e.completeStep(ctx, prep, created, actor, StepFailed, "", failure.Kind, false, checkpoint, refs, evidenceList, nil, failure)
		res.ExitCode = exitCode
		res.HTTPStatus = httpStatus
		return res, ferr
	}
	redactedMsg, _ = truncateUTF8Bytes(redactedMsg, e.summaryMaxBytes())
	retryable := stepRetryable(prep, finalErr.Kind)
	wrapped := &ExecutionError{Kind: finalErr.Kind, Message: redactedMsg, ExitCode: finalErr.ExitCode, Retryable: retryable}
	res, ferr := e.completeStep(ctx, prep, created, actor, StepFailed, redactedMsg, finalErr.Kind, retryable, checkpoint, refs, evidenceList, nil, wrapped)
	res.ExitCode = exitCode
	res.HTTPStatus = httpStatus
	return res, ferr
}

func (e *Executor) writeEvidence(ctx context.Context, run Run, stepID, kind, mediaType, raw string, forceTruncated bool, redactor Redactor, actor Actor) (Evidence, error) {
	if redactor == nil {
		redactor = NewRedactor()
	}
	redacted, err := redactor.Redact(raw)
	if err != nil {
		return Evidence{}, execError(ErrorKindRedactionFailed, "证据脱敏失败，步骤按失败处理且未存储原始输出")
	}
	limit := e.evidenceMaxBytes()
	stored, truncatedByLimit := truncateUTF8Bytes(redacted, limit)
	ev := Evidence{
		RunID:         run.ID,
		StepID:        stepID,
		Kind:          kind,
		MediaType:     mediaType,
		Content:       stored,
		OriginalBytes: len(raw),
		Truncated:     forceTruncated || truncatedByLimit,
		ContentSHA256: sha256Hex(stored),
	}
	recorder := e.opts.RecordEvidence
	if recorder == nil {
		recorder = func(ctx context.Context, evidence Evidence, actor Actor) (Evidence, error) {
			return e.store.CreateEvidence(ctx, evidence, actor)
		}
	}
	saved, err := recorder(ctx, ev, actor)
	if err != nil {
		return Evidence{}, execError(ErrorKindEvidenceFailed, "证据存储失败，步骤按失败处理且未回退保存原始输出")
	}
	if saved.ContentSHA256 == "" {
		saved.ContentSHA256 = sha256Hex(saved.Content)
	}
	if saved.MediaType == "" {
		saved.MediaType = ev.MediaType
	}
	if saved.OriginalBytes == 0 {
		saved.OriginalBytes = ev.OriginalBytes
	}
	saved.Truncated = saved.Truncated || ev.Truncated
	return saved, nil
}

func (e *Executor) failStep(ctx context.Context, prep *preparedStep, sr StepRun, actor Actor, cause error, refs []string, evidence []Evidence, checkpoint map[string]any, redactor Redactor) (StepResult, error) {
	finalErr := toExecutionError(cause, ErrorKindExecution)
	summary := ""
	if redactor != nil {
		redacted, err := redactor.Redact(finalErr.Message)
		if err != nil {
			finalErr = execError(ErrorKindRedactionFailed, "步骤摘要脱敏失败，未保存原始内容")
		} else {
			summary, _ = truncateUTF8Bytes(redacted, e.summaryMaxBytes())
		}
	} else {
		summary, _ = truncateUTF8Bytes(finalErr.Message, e.summaryMaxBytes())
	}
	return e.completeStep(ctx, prep, sr, actor, StepFailed, summary, finalErr.Kind, false, checkpoint, refs, evidence, nil, finalErr)
}

func (e *Executor) completeStep(ctx context.Context, prep *preparedStep, sr StepRun, actor Actor, status, summary, errorKind string, retryable bool, checkpoint map[string]any, refs []string, evidence []Evidence, output any, finalErr error) (StepResult, error) {
	ended := time.Now().UTC()
	sr.Status = status
	sr.OutputSummary = summary
	sr.ErrorKind = errorKind
	sr.Retryable = retryable
	sr.Checkpoint = checkpoint
	if refs == nil {
		refs = []string{}
	}
	sr.EvidenceRefs = refs
	sr.EndedAt = &ended
	result := StepResult{
		StepRun:   sr,
		Output:    output,
		Summary:   summary,
		Evidence:  evidence,
		Succeeded: status == StepSucceeded,
		ErrorKind: errorKind,
		Retryable: retryable,
		Sandbox:   prep.sandboxName,
	}
	updated, err := e.store.UpdateStepRun(ctx, sr, actor)
	if err != nil {
		return result, errors.Join(finalErr, err)
	}
	result.StepRun = updated
	return result, finalErr
}

func toExecutionError(err error, fallbackKind string) *ExecutionError {
	if err == nil {
		return nil
	}
	var execErr *ExecutionError
	if errors.As(err, &execErr) {
		return execErr
	}
	return &ExecutionError{Kind: fallbackKind, Message: err.Error()}
}

const stepOutputCheckpointMaxBytes = 64 * 1024

func storeStepOutputCheckpoint(checkpoint map[string]any, output any, redactor Redactor) error {
	if checkpoint == nil || output == nil {
		return nil
	}
	raw, err := json.Marshal(output)
	if err != nil {
		return err
	}
	if redactor == nil {
		redactor = NewRedactor()
	}
	redacted, err := redactor.Redact(string(raw))
	if err != nil {
		return err
	}
	if len(redacted) > stepOutputCheckpointMaxBytes {
		checkpoint["output_truncated"] = true
		return nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(redacted), &decoded); err != nil {
		return err
	}
	checkpoint["output"] = decoded
	checkpoint["output_bytes"] = len(redacted)
	return nil
}

func isEvidenceFailure(err error) bool {
	var execErr *ExecutionError
	if errors.As(err, &execErr) {
		return execErr.Kind == ErrorKindEvidenceFailed || execErr.Kind == ErrorKindRedactionFailed
	}
	return false
}

func stepRetryable(prep *preparedStep, kind string) bool {
	if prep == nil || prep.resolved.Capability.Effect != EffectRead || !prep.resolved.Capability.Idempotent {
		return false
	}
	switch kind {
	case ErrorKindTimeout, ErrorKindOutputLimit, ErrorKindExitNonzero, ErrorKindHTTPStatus, ErrorKindHTTPError:
		return true
	}
	return false
}

func buildCheckpoint(sandboxName string, exitCode, httpStatus, stdoutLen, stderrLen int, duration time.Duration, timedOut, outputLimit bool) map[string]any {
	out := map[string]any{
		"sandbox":               sandboxName,
		"duration_ms":           duration.Milliseconds(),
		"stdout_bytes":          stdoutLen,
		"stderr_bytes":          stderrLen,
		"timed_out":             timedOut,
		"output_limit_exceeded": outputLimit,
	}
	if sandboxName == "local" || sandboxName == "docker" {
		out["exit_code"] = exitCode
	}
	if httpStatus > 0 {
		out["http_status"] = httpStatus
	}
	return out
}

func redactSummary(redactor Redactor, text string, maxBytes int) (string, error) {
	if redactor == nil {
		redactor = NewRedactor()
	}
	redacted, err := redactor.Redact(text)
	if err != nil {
		return "", err
	}
	out, _ := truncateUTF8Bytes(redacted, maxBytes)
	return out, nil
}

func parseCLIOutput(stdout []byte) any {
	trimmed := strings.TrimSpace(string(stdout))
	if trimmed == "" {
		return nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		return parsed
	}
	return string(stdout)
}

func parseHTTPOutput(body []byte, mediaType string) any {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil
	}
	lowerMedia := strings.ToLower(mediaType)
	if strings.Contains(lowerMedia, "json") {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			return parsed
		}
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
		return parsed
	}
	return string(body)
}

func summarizeOutput(output any, raw []byte) string {
	if output != nil {
		if rawJSON, err := json.Marshal(output); err == nil {
			return string(rawJSON)
		}
	}
	return string(raw)
}

func resolveHTTPHeaders(ctx context.Context, resolver SecretResolver, profile Profile, adapter Adapter) (http.Header, error) {
	if resolver == nil {
		resolver = NewLocalSecretResolver(nil)
	}
	headers := http.Header{}
	for _, name := range sortedKeys(adapter.HeadersRef) {
		ref := adapter.HeadersRef[name]
		value, err := resolveHeaderSecret(ctx, resolver, profile, name, ref)
		if err != nil {
			return nil, err
		}
		headers.Set(name, value)
	}
	return headers, nil
}

func validHTTPMethod(method string) bool {
	if method == "" {
		return false
	}
	for _, r := range method {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}
