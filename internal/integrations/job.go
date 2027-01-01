package integrations

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// jobProcess is one running install / login child process.
type jobProcess interface {
	Stdout() io.Reader
	Stderr() io.Reader
	Wait() error
	// ClosePipes closes the read ends of stdout / stderr, unblocking readers
	// that are still waiting on a pipe some lingering grandchild holds open.
	ClosePipes()
}

type execJob struct {
	cmd    *exec.Cmd
	stdout *os.File
	stderr *os.File
}

func (j *execJob) Stdout() io.Reader { return j.stdout }
func (j *execJob) Stderr() io.Reader { return j.stderr }
func (j *execJob) Wait() error       { return j.cmd.Wait() }
func (j *execJob) ClosePipes() {
	_ = j.stdout.Close()
	_ = j.stderr.Close()
}

// startJob launches `name args...` in its own process group with plain
// os.Pipe read ends instead of StdoutPipe / StderrPipe: cmd.Wait must not
// close the pipes under the readers (it would drop buffered output), so the
// readers own the read ends and see EOF only once every writer is gone.
// Cancelling ctx asks the process group to terminate; WaitDelay bounds how
// long Wait waits for a stuck child after that.
func startJob(ctx context.Context, name string, args ...string) (jobProcess, error) {
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = withBinOnPath(os.Environ(), name)
	configureJobCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	if err := cmd.Start(); err != nil {
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		return nil, err
	}
	// The child owns the write ends now; close ours so readers see EOF when it exits.
	_ = stdoutW.Close()
	_ = stderrW.Close()
	return &execJob{cmd: cmd, stdout: stdoutR, stderr: stderrR}, nil
}

// drainScanners waits for the output scanners to reach EOF after the child
// exited. If a lingering descendant keeps a pipe open, it closes the read ends
// after 2 seconds instead of hanging the job.
func drainScanners(rwg *sync.WaitGroup, proc jobProcess) {
	done := make(chan struct{})
	go func() {
		rwg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		proc.ClosePipes()
		<-done
	}
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	truncated bool
}

func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

func (b *tailBuffer) WriteString(s string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, s...)
	if len(b.buf) > b.max {
		drop := len(b.buf) - b.max
		b.buf = append(b.buf[:0], b.buf[drop:]...)
		b.truncated = true
	}
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := string(b.buf)
	if b.truncated {
		if i := strings.IndexByte(s, '\n'); i >= 0 && i+1 < len(s) {
			s = s[i+1:]
		}
	}
	return strings.TrimRight(s, "\r\n")
}

func (s *Service) finishInstall(state, message, output string) {
	s.installMu.Lock()
	s.install.State = state
	s.install.Message = message
	s.install.Output = output
	s.install.FinishedAt = s.stamp()
	s.installCancel = nil
	s.installMu.Unlock()
	s.invalidateProbe()
}

func (s *Service) runInstall(ctx context.Context, npmPath string) {
	log := newTailBuffer(installOutputCap)
	proc, err := startJob(ctx, npmPath, "install", "-g", "--no-audit", "--no-fund", s.pkg)
	if err != nil {
		s.finishInstall(JobFailed, "启动 npm 失败："+err.Error(), "")
		return
	}
	var rwg sync.WaitGroup
	scan := func(r io.Reader) {
		defer rwg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 64*1024)
		for sc.Scan() {
			log.WriteString(sc.Text() + "\n")
		}
	}
	rwg.Add(2)
	go scan(proc.Stdout())
	go scan(proc.Stderr())
	waitErr := proc.Wait()
	drainScanners(&rwg, proc)
	out := log.String()
	if ctx.Err() == context.DeadlineExceeded {
		s.finishInstall(JobFailed, "下载超时（10 分钟），请检查网络后重试", out)
		return
	}
	if ctx.Err() != nil {
		s.finishInstall(JobFailed, "已取消", out)
		return
	}
	if waitErr != nil {
		msg := npmFailureLine(out)
		if msg == "" {
			msg = "npm install 退出：" + waitErr.Error()
		}
		s.finishInstall(JobFailed, msg, out)
		return
	}
	// Resolve the new dws path and notify before publishing the terminal state,
	// so callers that observe succeeded already see the callback's effect.
	pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	path := s.findDWS(pctx, npmPath)
	cancel()
	if path != "" && s.onDWSReady != nil {
		s.onDWSReady(path)
	}
	s.finishInstall(JobSucceeded, "", out)
}

func (s *Service) setLoginLink(seq uint64, url, code string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if s.loginSeq != seq {
		return
	}
	if s.login.State != LoginStarting && s.login.State != LoginWaiting {
		return
	}
	if url != "" && s.login.URL == "" {
		s.login.URL = url
	}
	if code != "" && s.login.Code == "" {
		s.login.Code = code
	}
	if s.login.URL != "" {
		s.login.State = LoginWaiting
	}
}

// finishLogin writes the terminal state of login job seq. A job that was
// already cancelled or timed out keeps that state.
func (s *Service) finishLogin(seq uint64, state, message string) {
	s.loginMu.Lock()
	if s.loginSeq != seq {
		s.loginMu.Unlock()
		return
	}
	if s.login.State == LoginCancelled || s.login.State == LoginTimeout {
		s.loginMu.Unlock()
		return
	}
	s.login.State = state
	s.login.Message = message
	s.login.FinishedAt = s.stamp()
	s.loginCancel = nil
	s.loginMu.Unlock()
	s.invalidateProbe()
}

func (s *Service) runLogin(ctx context.Context, seq uint64, dwsPath string) {
	log := newTailBuffer(loginOutputCap)
	proc, err := startJob(ctx, dwsPath, "auth", "login", "--recommend", "--no-browser")
	if err != nil {
		s.finishLogin(seq, LoginFailed, "启动 dws 失败："+err.Error())
		return
	}
	var rwg sync.WaitGroup
	scan := func(r io.Reader) {
		defer rwg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 0, 64*1024), 64*1024)
		for sc.Scan() {
			line := sc.Text()
			log.WriteString(line + "\n")
			if u := parseLoginURL(line); u != "" {
				s.setLoginLink(seq, u, "")
			}
			if c := parseLoginCode(line); c != "" {
				s.setLoginLink(seq, "", c)
			}
		}
	}
	rwg.Add(2)
	go scan(proc.Stdout())
	go scan(proc.Stderr())
	waitErr := proc.Wait()
	drainScanners(&rwg, proc)
	out := log.String()
	if ctx.Err() == context.DeadlineExceeded {
		s.finishLogin(seq, LoginTimeout, "授权链接已过期，请重新发起登录")
		return
	}
	if ctx.Err() != nil {
		s.finishLogin(seq, LoginFailed, "已取消登录")
		return
	}
	s.invalidateProbe()
	pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	pr := s.doProbe(pctx)
	cancel()
	if pr.loggedIn {
		// Notify before publishing authorized so callers observing the terminal
		// state already see the reconnected listeners.
		if s.onAuthorized != nil {
			s.onAuthorized()
		}
		s.finishLogin(seq, LoginAuthorized, "")
		return
	}
	if waitErr == nil {
		s.finishLogin(seq, LoginFailed, "登录未完成：dws auth login 已退出，但钉钉仍未登录")
		return
	}
	msg := lastNonEmptyLine(out)
	if msg == "" {
		msg = "dws auth login 退出：" + waitErr.Error()
	}
	s.finishLogin(seq, LoginFailed, msg)
}
