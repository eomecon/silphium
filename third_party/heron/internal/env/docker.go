package env

import "errors"
import "io"
import "os"
import "os/exec"
import "strconv"
import "strings"
import "time"

// Docker runs actions inside a long-lived container, one per instance.
// This mirrors upstream: start once with `docker run -d`, then `docker exec`
// per action so state (edits, installed packages) persists between steps.
type Docker struct {
	ContainerID  string
	Image        string
	Cwd          string
	Env          map[string]string
	ForwardEnv   []string
	Timeout      time.Duration
	Interpreter  []string
	Executable   string
	RunArgs      []string
	PullTimeout  time.Duration
	ContainerTTL string
}

// NewDocker starts a container and returns the environment bound to it.
// Pulling a SWE-bench image can take minutes, so PullTimeout covers it.
func NewDocker(cfg Docker) (*Docker, error) {
	if cfg.Executable == "" {
		cfg.Executable = "docker"
	}
	if cfg.Cwd == "" {
		cfg.Cwd = "/"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.PullTimeout <= 0 {
		cfg.PullTimeout = 300 * time.Second
	}
	if cfg.ContainerTTL == "" {
		cfg.ContainerTTL = "2h"
	}
	if len(cfg.Interpreter) == 0 {
		cfg.Interpreter = []string{"bash", "-c"}
	}
	if len(cfg.RunArgs) == 0 {
		cfg.RunArgs = []string{"--rm"}
	}
	if cfg.Image == "" {
		return nil, errors.New("docker: no image given")
	}

	name := "heron-" + shortID()
	args := []string{"run", "-d", "--name", name, "-w", cfg.Cwd}
	args = append(args, cfg.RunArgs...)
	args = append(args, cfg.Image, "sleep", cfg.ContainerTTL)

	out, err := runHost(cfg.Executable, args, cfg.PullTimeout)
	if err != nil {
		return nil, errors.New("docker run " + cfg.Image + ": " + err.Error() + ": " + snippet(out))
	}
	cfg.ContainerID = strings.TrimSpace(out)
	return &cfg, nil
}

// shortID gives each container a distinct name without importing uuid.
func shortID() string {
	b := make([]byte, 4)
	if f, err := os.Open("/dev/urandom"); err == nil {
		// A short read leaves zeros behind, which would give every container
		// the same name. Fall back to the clock instead of reusing it.
		if _, err := io.ReadFull(f, b); err != nil {
			b = b[:0]
		}
		//nolint:errcheck // a read-only file's Close cannot lose data
		f.Close()
	}
	if len(b) == 0 {
		b = []byte(strconv.FormatInt(time.Now().UnixNano(), 16))
		for len(b) < 4 {
			b = append(b, 0)
		}
		b = b[len(b)-4:]
	}
	const hex = "0123456789abcdef"
	out := make([]byte, 8)
	for i, v := range b {
		out[i*2] = hex[v>>4]
		out[i*2+1] = hex[v&0xf]
	}
	return string(out)
}

// Execute runs one action inside the container.
func (d *Docker) Execute(action map[string]any) Output {
	command, _ := action["command"].(string)
	cwd := d.Cwd
	if cwd == "" {
		cwd = "/"
	}

	args := []string{"exec", "-w", cwd}
	// forward_env only passes variables that actually exist on the host.
	for _, k := range d.ForwardEnv {
		if v := os.Getenv(k); v != "" {
			args = append(args, "-e", k+"="+v)
		}
	}
	for k, v := range d.Env {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, d.ContainerID)
	args = append(args, d.Interpreter...)
	args = append(args, command)

	out, err := runHost(d.Executable, args, d.Timeout)
	res := Output{Output: out}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			// docker exec passes the container command's exit code through.
			res.Returncode = ee.ExitCode()
		} else {
			res.Returncode = -1
			res.ExceptionInfo = "An error occurred while executing the command: " + err.Error()
		}
	}
	return res
}

// runHost is the shared docker/container invocation with a hard timeout.
func runHost(executable string, args []string, timeout time.Duration) (string, error) {
	cmd := exec.Command(executable, args...)
	out := &strings.Builder{}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = 2 * time.Second
	done := make(chan error, 1)
	go func() {
		done <- cmd.Run()
	}()
	select {
	case err := <-done:
		return out.String(), err
	case <-time.After(timeout):
		killErr := error(nil)
		if cmd.Process != nil {
			killErr = cmd.Process.Kill()
		}
		// Wait for the goroutine to drain so no child outlives this call.
		//nolint:errcheck // the result is irrelevant: the timeout already happened
		<-done
		if killErr != nil {
			return out.String(), errors.New("timed out after " + timeout.String() + ": killing the process failed: " + killErr.Error())
		}
		return out.String(), errors.New("timed out after " + timeout.String())
	}
}

// Close removes the container. Safe to call twice.
func (d *Docker) Close() {
	if d.ContainerID == "" {
		return
	}
	// A failure to remove the container is not actionable here: the run is
	// over either way, and the caller has no way to recover from it.
	_, _ = runHost(d.Executable, []string{"rm", "-f", d.ContainerID}, 60*time.Second)
	d.ContainerID = ""
}

// TemplateVars exposes container facts to prompt templates.
func (d *Docker) TemplateVars() map[string]any {
	return map[string]any{
		"cwd":     d.Cwd,
		"system":  "linux",
		"machine": "x86_64",
		"host":    "docker",
	}
}

// Serialize records the environment config in the trajectory.
func (d *Docker) Serialize() map[string]any {
	return map[string]any{
		"info": map[string]any{
			"config": map[string]any{
				"environment": map[string]any{
					"cwd":     d.Cwd,
					"image":   d.Image,
					"env":     d.Env,
					"timeout": int(d.Timeout.Seconds()),
				},
				"environment_type": "heron/internal/env.Docker",
			},
		},
	}
}

func snippet(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		return s[:400] + "..."
	}
	return s
}
