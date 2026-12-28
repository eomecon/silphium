package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	ErrorKindTimeout            = "timeout"
	ErrorKindOutputLimit        = "output_limit"
	ErrorKindExitNonzero        = "exit_nonzero"
	ErrorKindSandboxUnavailable = "sandbox_unavailable"
	ErrorKindNetworkDenied      = "network_denied"
	ErrorKindSecretResolution   = "secret_resolution"
	ErrorKindRedactionFailed    = "redaction_failed"
	ErrorKindEvidenceFailed     = "evidence_failed"
	ErrorKindHTTPStatus         = "http_status"
	ErrorKindHTTPError          = "http_error"
	ErrorKindInvalidInput       = "invalid_input"
	ErrorKindInvalidAdapter     = "invalid_adapter"
	ErrorKindUnsupportedAdapter = "unsupported_adapter"
	ErrorKindCanceled           = "canceled"
	ErrorKindInterrupted        = "interrupted"
	ErrorKindStartFailed        = "start_failed"
	ErrorKindExecution          = "execution_failed"
	ErrorKindShellNotAllowed    = "shell_not_allowed"
	ErrorKindVerification       = "verification_failed"
)

const (
	defaultSandboxTimeout = 30 * time.Second
	defaultProbeTimeout   = 5 * time.Second
)

// ExecutionError carries a stable failure kind for step runs and evidence.
type ExecutionError struct {
	Kind      string
	Message   string
	ExitCode  int
	Retryable bool
}

func (e *ExecutionError) Error() string {
	if e == nil {
		return ""
	}
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return "ops 执行失败: " + e.Kind
}

func execError(kind, message string) *ExecutionError {
	return &ExecutionError{Kind: kind, Message: message}
}

type SandboxRequest struct {
	RunID          string
	StepID         string
	Command        string
	Args           []string
	Env            map[string]string
	Timeout        time.Duration
	MaxOutputBytes int
	WorkRoot       string
	Image          string
	Network        string
	Mounts         []map[string]any
}

type SandboxResult struct {
	Sandbox             string
	Stdout              []byte
	Stderr              []byte
	ExitCode            int
	Duration            time.Duration
	OutputLimitExceeded bool
	TimedOut            bool
	Canceled            bool
}

type Sandbox interface {
	Name() string
	Available(ctx context.Context) error
	Run(ctx context.Context, req SandboxRequest) (SandboxResult, error)
}

type LocalSandbox struct{}

func NewLocalSandbox() *LocalSandbox { return &LocalSandbox{} }

func (s *LocalSandbox) Name() string { return "local" }

func (s *LocalSandbox) Available(ctx context.Context) error { return ctx.Err() }

func (s *LocalSandbox) Run(ctx context.Context, req SandboxRequest) (SandboxResult, error) {
	if err := validateSandboxCommand(req.Command); err != nil {
		return SandboxResult{Sandbox: s.Name()}, err
	}
	for _, arg := range req.Args {
		if strings.ContainsRune(arg, 0) {
			return SandboxResult{Sandbox: s.Name()}, execError(ErrorKindInvalidInput, "命令参数不能包含空字节")
		}
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultSandboxTimeout
	}
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultEvidenceMaxBytes
	}
	workRoot := strings.TrimSpace(req.WorkRoot)
	if workRoot == "" {
		workRoot = defaultOpsWorkRoot()
	}
	workdir, err := createSandboxWorkdir(workRoot, req.RunID, req.StepID)
	if err != nil {
		return SandboxResult{Sandbox: s.Name()}, execError(ErrorKindStartFailed, fmt.Sprintf("创建临时工作目录失败: %v", err))
	}
	defer func() { _ = os.RemoveAll(workdir) }()
	envList := sandboxEnvList(req.Env)
	res, err := runProcess(ctx, workdir, envList, req.Command, req.Args, timeout, maxBytes)
	res.Sandbox = s.Name()
	return res, err
}

func validateSandboxCommand(command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return execError(ErrorKindInvalidAdapter, "adapter 缺少可执行命令")
	}
	if strings.ContainsAny(command, "\x00\r\n") {
		return execError(ErrorKindInvalidAdapter, "adapter 命令包含非法字符")
	}
	if isShellCommand(command) {
		return execError(ErrorKindShellNotAllowed, fmt.Sprintf("禁止通过 shell 执行 adapter 命令 %q；请使用 argv 数组配置具体工具", command))
	}
	return nil
}

func isShellCommand(command string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "csh", "tcsh", "fish", "ash", "busybox",
		"cmd", "powershell", "pwsh", "wsl":
		return true
	}
	return false
}

func sandboxEnvList(env map[string]string) []string {
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+env[key])
	}
	return out
}

func createSandboxWorkdir(root, runID, stepID string) (string, error) {
	runSeg := sanitizePathSegment(runID)
	if runSeg == "" {
		runSeg = "run"
	}
	stepSeg := sanitizePathSegment(stepID)
	if stepSeg == "" {
		stepSeg = "step"
	}
	parent := filepath.Join(root, runSeg)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, stepSeg+"-*")
}

func sanitizePathSegment(value string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(value) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}

func defaultOpsWorkRoot() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(os.TempDir(), "silphium-ops-runs")
	}
	return filepath.Join(home, ".silphium", "ops", "runs")
}

type outputCapture struct {
	mu       sync.Mutex
	max      int
	total    int
	exceeded bool
	stdout   bytes.Buffer
	stderr   bytes.Buffer
	cancel   context.CancelFunc
}

func newOutputCapture(maxBytes int, cancel context.CancelFunc) *outputCapture {
	return &outputCapture{max: maxBytes, cancel: cancel}
}

func (c *outputCapture) write(dst *bytes.Buffer, p []byte) (int, error) {
	shouldCancel := false
	c.mu.Lock()
	if !c.exceeded {
		remaining := c.max - c.total
		if remaining > 0 {
			n := len(p)
			if n > remaining {
				n = remaining
			}
			if n > 0 {
				_, _ = dst.Write(p[:n])
				c.total += n
			}
			if n < len(p) {
				c.exceeded = true
				shouldCancel = true
			}
		} else if len(p) > 0 {
			c.exceeded = true
			shouldCancel = true
		}
	}
	c.mu.Unlock()
	if shouldCancel && c.cancel != nil {
		c.cancel()
	}
	return len(p), nil
}

func (c *outputCapture) stdoutWriter() *captureWriter {
	return &captureWriter{capture: c, stdout: true}
}

func (c *outputCapture) stderrWriter() *captureWriter {
	return &captureWriter{capture: c, stdout: false}
}

func (c *outputCapture) stdoutBytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.stdout.Bytes()...)
}

func (c *outputCapture) stderrBytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.stderr.Bytes()...)
}

func (c *outputCapture) wasExceeded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exceeded
}

type captureWriter struct {
	capture *outputCapture
	stdout  bool
}

func (w *captureWriter) Write(p []byte) (int, error) {
	if w.stdout {
		return w.capture.write(&w.capture.stdout, p)
	}
	return w.capture.write(&w.capture.stderr, p)
}

func runProcess(parent context.Context, dir string, env []string, name string, args []string, timeout time.Duration, maxBytes int) (SandboxResult, error) {
	start := time.Now()
	timeoutCtx := parent
	var timeoutCancel context.CancelFunc
	if timeout > 0 {
		timeoutCtx, timeoutCancel = context.WithTimeout(parent, timeout)
		defer timeoutCancel()
	}
	runCtx, cancel := context.WithCancel(timeoutCtx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.WaitDelay = 2 * time.Second
	capture := newOutputCapture(maxBytes, cancel)
	cmd.Stdout = capture.stdoutWriter()
	cmd.Stderr = capture.stderrWriter()

	err := cmd.Run()
	res := SandboxResult{
		Stdout:              capture.stdoutBytes(),
		Stderr:              capture.stderrBytes(),
		Duration:            time.Since(start),
		OutputLimitExceeded: capture.wasExceeded(),
	}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	if parent.Err() != nil {
		res.Canceled = true
		return res, execError(ErrorKindCanceled, "步骤执行已取消")
	}
	if res.OutputLimitExceeded {
		return res, execError(ErrorKindOutputLimit, fmt.Sprintf("命令输出超过上限 %d 字节，已终止进程", maxBytes))
	}
	if timeout > 0 && errors.Is(timeoutCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, execError(ErrorKindTimeout, fmt.Sprintf("命令执行超时（%s），已终止进程", timeout))
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, &ExecutionError{
				Kind:     ErrorKindExitNonzero,
				Message:  fmt.Sprintf("命令退出码 %d", res.ExitCode),
				ExitCode: res.ExitCode,
			}
		}
		return res, execError(ErrorKindStartFailed, fmt.Sprintf("无法启动命令 %q: %v", filepath.Base(name), err))
	}
	res.ExitCode = 0
	return res, nil
}

type DockerSandbox struct {
	Binary       string
	ProbeTimeout time.Duration
}

func NewDockerSandbox() *DockerSandbox { return &DockerSandbox{} }

func (d *DockerSandbox) binary() string {
	if d != nil && strings.TrimSpace(d.Binary) != "" {
		return d.Binary
	}
	return "docker"
}

func (d *DockerSandbox) Name() string { return "docker" }

func (d *DockerSandbox) Available(ctx context.Context) error {
	probeTimeout := defaultProbeTimeout
	if d != nil && d.ProbeTimeout > 0 {
		probeTimeout = d.ProbeTimeout
	}
	probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, d.binary(), "info", "--format", "{{.ServerVersion}}")
	cmd.Env = dockerClientEnv(nil)
	cmd.WaitDelay = 2 * time.Second
	output, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	detail := strings.TrimSpace(string(output))
	detail, _ = truncateUTF8Bytes(detail, 200)
	if detail == "" {
		detail = err.Error()
	}
	return &ExecutionError{
		Kind:    ErrorKindSandboxUnavailable,
		Message: fmt.Sprintf("Docker 不可用，写步骤拒绝启动，不降级为 local: %s", detail),
	}
}

func (d *DockerSandbox) Run(ctx context.Context, req SandboxRequest) (SandboxResult, error) {
	if err := validateSandboxCommand(req.Command); err != nil {
		return SandboxResult{Sandbox: d.Name()}, err
	}
	if strings.TrimSpace(req.Image) == "" {
		return SandboxResult{Sandbox: d.Name()}, execError(ErrorKindInvalidAdapter, "Docker sandbox 缺少 adapter image")
	}
	mountArgs, err := buildDockerMounts(req.Mounts)
	if err != nil {
		return SandboxResult{Sandbox: d.Name()}, err
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultSandboxTimeout
	}
	maxBytes := req.MaxOutputBytes
	if maxBytes <= 0 {
		maxBytes = DefaultEvidenceMaxBytes
	}
	args := []string{
		"run", "--rm",
		"--read-only",
		"--user", "65534:65534",
		"--network", dockerNetworkMode(req.Network),
		"--workdir", "/workspace",
		"--tmpfs", "/workspace:rw",
	}
	args = append(args, mountArgs...)
	envNames := sortedKeys(req.Env)
	for _, name := range envNames {
		if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "=\x00\r\n") {
			return SandboxResult{Sandbox: d.Name()}, execError(ErrorKindInvalidAdapter, fmt.Sprintf("非法环境变量名 %q", name))
		}
		args = append(args, "-e", name)
	}
	args = append(args, req.Image, req.Command)
	args = append(args, req.Args...)

	env := dockerClientEnv(req.Env)
	res, err := runProcess(ctx, "", env, d.binary(), args, timeout, maxBytes)
	res.Sandbox = d.Name()
	if err != nil {
		var execErr *ExecutionError
		if errors.As(err, &execErr) {
			if execErr.Kind == ErrorKindStartFailed {
				return res, &ExecutionError{
					Kind:    ErrorKindSandboxUnavailable,
					Message: fmt.Sprintf("Docker 不可用，步骤拒绝执行，不降级为 local: %s", execErr.Message),
				}
			}
			if execErr.Kind == ErrorKindExitNonzero && res.ExitCode == 125 {
				return res, &ExecutionError{
					Kind:     ErrorKindSandboxUnavailable,
					Message:  fmt.Sprintf("Docker 无法启动容器（退出码 125）: %s", execErr.Message),
					ExitCode: res.ExitCode,
				}
			}
		}
	}
	return res, err
}

func dockerNetworkMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "none", "off", "false", "no", "deny", "denied":
		return "none"
	case "allow", "true", "yes", "on", "bridge", "egress":
		return "bridge"
	default:
		return strings.TrimSpace(mode)
	}
}

func buildDockerMounts(mounts []map[string]any) ([]string, error) {
	var args []string
	for _, mount := range mounts {
		source := firstNonEmptyString(mount, "source", "src", "host")
		target := firstNonEmptyString(mount, "target", "dst", "destination", "container")
		if source == "" || target == "" {
			return nil, execError(ErrorKindInvalidAdapter, "Docker mount 必须包含 source 与 target")
		}
		if strings.ContainsAny(source+target, ",\x00\r\n\"'") {
			return nil, execError(ErrorKindInvalidAdapter, "Docker mount 路径包含非法字符")
		}
		if !strings.HasPrefix(target, "/") {
			return nil, execError(ErrorKindInvalidAdapter, "Docker mount target 必须是容器内绝对路径")
		}
		if source[0] != '/' {
			return nil, execError(ErrorKindInvalidAdapter, "Docker mount source 必须是本机绝对路径")
		}
		if raw, ok := mount["read_only"]; ok {
			readOnly, ok := raw.(bool)
			if !ok || !readOnly {
				return nil, execError(ErrorKindInvalidAdapter, "Docker mount 必须声明为只读（read_only=true）")
			}
		}
		args = append(args, "--mount", fmt.Sprintf("type=bind,source=%s,target=%s,readonly", source, target))
	}
	return args, nil
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if raw, ok := m[key]; ok {
			if value, ok := raw.(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}

var dockerClientEnvKeys = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "USER": true,
	"DOCKER_HOST": true, "DOCKER_CONTEXT": true, "DOCKER_CONFIG": true,
	"DOCKER_TLS_VERIFY": true, "DOCKER_CERT_PATH": true,
	"XDG_RUNTIME_DIR": true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true,
}

func dockerClientEnv(childEnv map[string]string) []string {
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && dockerClientEnvKeys[key] {
			values[key] = value
		}
	}
	for key, value := range childEnv {
		values[key] = value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		out = append(out, key+"="+values[key])
	}
	return out
}

func networkAllowed(profile Profile, adapter Adapter) bool {
	if profile.Policy != nil {
		if value, ok := profile.Policy["allow_network"]; ok {
			if allow, ok := value.(bool); ok && !allow {
				return false
			}
		}
		if value, ok := profile.Policy["deny_network"]; ok {
			if deny, ok := value.(bool); ok && deny {
				return false
			}
		}
	}
	switch strings.ToLower(strings.TrimSpace(adapter.Network)) {
	case "none", "off", "false", "no", "deny", "denied":
		return false
	}
	return true
}

func resolveDockerImage(profile Profile, adapter Adapter) string {
	if image := strings.TrimSpace(adapter.Image); image != "" {
		return image
	}
	if profile.Policy != nil {
		for _, key := range []string{"docker_image", "image"} {
			if image, ok := profile.Policy[key].(string); ok && strings.TrimSpace(image) != "" {
				return strings.TrimSpace(image)
			}
		}
	}
	return ""
}

func needsDockerSandbox(capability Capability, adapter Adapter, profile Profile) bool {
	if capability.Effect == EffectWrite || capability.Effect == EffectDestructive {
		return true
	}
	if strings.TrimSpace(adapter.Image) != "" {
		return true
	}
	return adapter.Kind == AdapterKindCLI && profileSandboxDocker(profile)
}
