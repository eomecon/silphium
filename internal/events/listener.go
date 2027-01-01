package events

import (
	"context"
	"io"
	"os/exec"
	"strings"
)

// process is one running dws listener child process.
type process interface {
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Terminate() error
	Kill() error
	Wait() error
}

// startFn launches a long-lived listener command. Overridable in tests.
type startFn func(name string, args ...string) (process, error)

// runFn runs a short-lived dws command and returns its stdout.
type runFn func(ctx context.Context, name string, args ...string) (string, error)

type execProcess struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr io.ReadCloser
}

func (p *execProcess) Stdout() io.ReadCloser { return p.stdout }
func (p *execProcess) Stderr() io.ReadCloser { return p.stderr }
func (p *execProcess) Terminate() error      { return terminateProcess(p.cmd) }
func (p *execProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}
func (p *execProcess) Wait() error { return p.cmd.Wait() }

// startExec starts `name args...` with separate stdout / stderr pipes.
func startExec(name string, args ...string) (process, error) {
	cmd := exec.Command(name, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &execProcess{cmd: cmd, stdout: stdout, stderr: stderr}, nil
}

// runExec runs a short-lived command and returns stdout; a non-zero exit
// carries the trimmed stderr in the error message.
func runExec(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return string(out), &execError{err: err, stderr: msg}
		}
		return string(out), err
	}
	return string(out), nil
}

type execError struct {
	err    error
	stderr string
}

func (e *execError) Error() string { return e.err.Error() + ": " + e.stderr }
func (e *execError) Unwrap() error { return e.err }

// listenerSpec describes one long-lived dws listener.
type listenerSpec struct {
	source string // im / oa / mail
	kind   string // all-direct / all-group / at-me / oa / mail
	args   []string
}

// listenerKinds is the fixed ordered listener set per source. It also seeds the
// runtime listener states so the sources API can list them before Run starts.
func listenerKinds(source string) []string {
	switch source {
	case SourceIM:
		return []string{"all-direct", "all-group", "at-me"}
	case SourceOA:
		return []string{"oa"}
	case SourceMail:
		return []string{"mail"}
	}
	return nil
}

// specsFor builds the dws argument lists of a source's listeners.
func specsFor(source, mailUID string) []listenerSpec {
	switch source {
	case SourceIM:
		return []listenerSpec{
			// dws v1.0.74 rejects --flatten on +listen-im (its NDJSON is already
			// the listener stream); -f ndjson is accepted as a global flag.
			{source: SourceIM, kind: "all-direct", args: []string{"event", "+listen-im", "--kind", "all-direct", "-f", "ndjson"}},
			{source: SourceIM, kind: "all-group", args: []string{"event", "+listen-im", "--kind", "all-group", "-f", "ndjson"}},
			{source: SourceIM, kind: "at-me", args: []string{"event", "+listen-im", "--kind", "at-me", "-f", "ndjson"}},
		}
	case SourceOA:
		return []listenerSpec{{source: SourceOA, kind: "oa", args: []string{"event", "consume",
			"user_oa_approval_task_created", "user_oa_approval_task_redirected", "user_oa_approval_task_finished",
			"user_oa_approval_instance_terminated", "user_oa_approval_instance_finished",
			"--flatten", "-f", "ndjson"}}}
	case SourceMail:
		if mailUID == "" {
			return nil
		}
		return []listenerSpec{{source: SourceMail, kind: "mail", args: []string{"event", "consume",
			"user_mail_message_created", "--email-uid", mailUID, "--flatten", "-f", "ndjson"}}}
	}
	return nil
}
