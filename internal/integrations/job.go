package integrations

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// jobProcess is one running install / login child process.
type jobProcess interface {
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Wait() error
}

type execJob struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr io.ReadCloser
}

func (j *execJob) Stdout() io.ReadCloser { return j.stdout }
func (j *execJob) Stderr() io.ReadCloser { return j.stderr }
func (j *execJob) Wait() error           { return j.cmd.Wait() }

// startJob launches `name args...` in its own process group. Cancelling ctx
// asks the process group to terminate; WaitDelay bounds how long Wait may wait
// for inherited pipes after the process exits.
func startJob(ctx context.Context, name string, args ...string) (jobProcess, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	configureJobCmd(cmd)
	cmd.WaitDelay = 2 * time.Second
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
	return &execJob{cmd: cmd, stdout: stdout, stderr: stderr}, nil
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
	rwg.Wait()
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
		msg := lastNonEmptyLine(out)
		if msg == "" {
			msg = "npm install 退出：" + waitErr.Error()
		}
		s.finishInstall(JobFailed, msg, out)
		return
	}
	s.finishInstall(JobSucceeded, "", out)
	pctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	path := s.findDWS(pctx, npmPath)
	cancel()
	if path != "" && s.onDWSReady != nil {
		s.onDWSReady(path)
	}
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
	rwg.Wait()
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
		s.finishLogin(seq, LoginAuthorized, "")
		if s.onAuthorized != nil {
			s.onAuthorized()
		}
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
