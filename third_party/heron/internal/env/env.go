package env

import "context"
import "errors"
import "os"
import "os/exec"
import "runtime"
import "strings"
import "time"

// Settings is the YAML-facing config for the local environment.
type Settings struct {
	Cwd     string            `yaml:"cwd"`
	Env     map[string]string `yaml:"env"`
	Timeout int               `yaml:"timeout"`
}

// Output is what one bash action produces, in the upstream vocabulary.
type Output struct {
	Output        string `json:"output"`
	Returncode    int    `json:"returncode"`
	ExceptionInfo string `json:"exception_info"`
}

// Local runs bash commands on this machine.
type Local struct {
	Cwd     string
	Env     map[string]string
	Timeout time.Duration
}

// NewLocal builds a Local environment.
func NewLocal(cwd string, extraEnv map[string]string, timeout time.Duration) *Local {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	return &Local{Cwd: cwd, Env: extraEnv, Timeout: timeout}
}

// TemplateVars exposes platform and cwd facts to prompt templates.
func (l *Local) TemplateVars() map[string]any {
	host, _ := os.Hostname()
	cwd := l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return map[string]any{
		"system":  runtime.GOOS,
		"machine": runtime.GOARCH,
		"host":    host,
		"cwd":     cwd,
	}
}

// Serialize records the environment config in the trajectory.
func (l *Local) Serialize() map[string]any {
	return map[string]any{
		"info": map[string]any{
			"config": map[string]any{
				"environment": map[string]any{
					"cwd":     l.Cwd,
					"env":     l.Env,
					"timeout": int(l.Timeout.Seconds()),
				},
				"environment_type": "heron/internal/env.Local",
			},
		},
	}
}

// Execute runs one action's command. A timeout is an output, not a panic:
// the loop keeps going and the model sees what happened, same as upstream.
func (l *Local) Execute(action map[string]any) Output {
	command, _ := action["command"].(string)
	cwd := l.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return runIn(command, cwd, l.Env, l.Timeout)
}

// runIn is the exec core: group kill on timeout, merged stdout/stderr.
func runIn(command, cwd string, extraEnv map[string]string, timeout time.Duration) Output {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	cmd := newShellCommand(ctx, command)
	cmd.Dir = cwd
	cmd.Env = envList(extraEnv)
	buf := &strings.Builder{}
	cmd.Stdout = buf
	cmd.Stderr = buf
	configureProcessGroup(cmd)

	err := cmd.Run()
	out := Output{Output: buf.String()}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			out.Returncode = ee.ExitCode()
		} else {
			out.Returncode = -1
			out.ExceptionInfo = "An error occurred while executing the command: " + err.Error()
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		out.Returncode = -1
		out.ExceptionInfo = "An error occurred while executing the command: timed out after " + timeout.String()
	}
	return out
}

func envList(extra map[string]string) []string {
	base := os.Environ()
	idx := map[string]int{}
	for i, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			idx[k] = i
		}
	}
	for k, v := range extra {
		if i, ok := idx[k]; ok {
			base[i] = k + "=" + v
		} else {
			base = append(base, k+"="+v)
		}
	}
	return base
}

// CheckFinished returns the submission and true when the command asked to stop.
// Upstream only submits when the marker is the first line and the exit code is 0.
func CheckFinished(out Output) (string, bool) {
	if out.Returncode != 0 {
		return "", false
	}
	lines := strings.Split(out.Output, "\n")
	if len(lines) == 0 {
		return "", false
	}
	if strings.TrimSpace(lines[0]) != "COMPLETE_TASK_AND_SUBMIT_FINAL_OUTPUT" {
		return "", false
	}
	return strings.Join(lines[1:], "\n"), true
}
