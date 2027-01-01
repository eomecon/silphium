package integrations

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	probeTTL         = 2 * time.Second
	installTimeout   = 10 * time.Minute
	loginTimeout     = 5 * time.Minute
	defaultPackage   = "dingtalk-workspace-cli"
	installOutputCap = 8 << 10
	loginOutputCap   = 4 << 10

	msgNoNpm = "未找到 npm：请先安装 Node.js（自带 npm）"
)

type runFunc func(ctx context.Context, name string, args ...string) (string, error)

// Options configures a Service.
type Options struct {
	// DWSBin is the configured dws executable: [events].dws_bin (default "dws").
	DWSBin string
	// NpmBin overrides npm discovery (tests).
	NpmBin string
	// Package is the npm package to install (default dingtalk-workspace-cli).
	Package string
	// OnDWSReady is called with the resolved dws path after an install succeeds.
	OnDWSReady func(path string)
	// OnAuthorized is called after a login finishes with a logged-in dws.
	OnAuthorized func()
	// LookPath overrides exec.LookPath (tests).
	LookPath func(string) (string, error)
	// Run overrides how probe commands are executed (tests).
	Run runFunc
	// Now overrides time.Now (tests).
	Now func() time.Time
	// SearchDirs overrides the fallback directories searched for dws / npm.
	// A nil slice means the platform defaults; an empty non-nil slice disables
	// the fallback search (tests).
	SearchDirs []string
	// InstallTimeout / LoginTimeout override the job timeouts (tests).
	InstallTimeout time.Duration
	LoginTimeout   time.Duration
}

type probeResult struct {
	installed   bool
	dwsPath     string
	version     string
	npmPath     string
	loggedIn    bool
	account     Account
	authMessage string
	checkedAt   time.Time
}

// Service probes and manages platform integrations. All state lives in memory:
// dws / login state comes from live probes, and the two jobs (install, login)
// are in-process children of the gateway.
type Service struct {
	dwsBin       string
	npmBin       string
	pkg          string
	onDWSReady   func(string)
	onAuthorized func()
	lookPath     func(string) (string, error)
	run          runFunc
	now          func() time.Time
	dirs         []string
	installLimit time.Duration
	loginLimit   time.Duration

	base       context.Context
	baseCancel context.CancelFunc
	jobsWG     sync.WaitGroup

	mu       sync.Mutex
	cached   *probeResult
	cachedAt time.Time

	installMu     sync.Mutex
	install       InstallJob
	installCancel context.CancelFunc

	loginMu     sync.Mutex
	login       LoginJob
	loginCancel context.CancelFunc
	loginSeq    uint64
}

// NewService builds a Service.
func NewService(opts Options) *Service {
	base, cancel := context.WithCancel(context.Background())
	s := &Service{
		dwsBin:       strings.TrimSpace(opts.DWSBin),
		npmBin:       strings.TrimSpace(opts.NpmBin),
		pkg:          strings.TrimSpace(opts.Package),
		onDWSReady:   opts.OnDWSReady,
		onAuthorized: opts.OnAuthorized,
		lookPath:     opts.LookPath,
		run:          opts.Run,
		now:          opts.Now,
		base:         base,
		baseCancel:   cancel,
	}
	if s.dwsBin == "" {
		s.dwsBin = "dws"
	}
	if s.pkg == "" {
		s.pkg = defaultPackage
	}
	if s.lookPath == nil {
		s.lookPath = exec.LookPath
	}
	if s.run == nil {
		s.run = defaultRun
	}
	if s.now == nil {
		s.now = time.Now
	}
	if opts.SearchDirs != nil {
		s.dirs = append([]string{}, opts.SearchDirs...)
	}
	s.installLimit = opts.InstallTimeout
	if s.installLimit <= 0 {
		s.installLimit = installTimeout
	}
	s.loginLimit = opts.LoginTimeout
	if s.loginLimit <= 0 {
		s.loginLimit = loginTimeout
	}
	return s
}

func defaultRun(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (s *Service) stamp() string {
	return s.now().UTC().Format(time.RFC3339Nano)
}

// Stop cancels running install / login jobs and waits up to 3 seconds for
// their children to exit. It is called when the gateway shuts down.
func (s *Service) Stop() {
	s.baseCancel()
	done := make(chan struct{})
	go func() {
		s.jobsWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

// ResolveDWS returns an absolute path to dws when one can be found from the
// configured value, PATH, or common install directories; otherwise it returns
// the trimmed configured value (default "dws").
func ResolveDWS(configured string) string {
	s := &Service{dwsBin: configured, lookPath: exec.LookPath}
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		if p := s.lookupDWS(trimmed); p != "" {
			return p
		}
		return trimmed
	}
	if p := s.lookupDWS("dws"); p != "" {
		return p
	}
	return "dws"
}

func (s *Service) searchDirs() []string {
	if s.dirs != nil {
		return s.dirs
	}
	dirs := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	home, _ := os.UserHomeDir()
	if home != "" {
		dirs = append(dirs,
			filepath.Join(home, ".npm-global", "bin"),
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, ".volta", "bin"),
			filepath.Join(home, "Library", "pnpm"),
			filepath.Join(home, ".yarn", "bin"),
		)
		if matches, err := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin")); err == nil {
			dirs = append(dirs, matches...)
		}
	}
	return dirs
}

func (s *Service) lookupDWS(configured string) string {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return ""
	}
	if strings.ContainsAny(configured, `/\`) {
		if isExecutable(configured) {
			return configured
		}
		return ""
	}
	if p, err := s.lookPath(configured); err == nil && p != "" {
		return p
	}
	for _, dir := range s.searchDirs() {
		if p := executableIn(dir, configured); p != "" {
			return p
		}
	}
	return ""
}

func (s *Service) findNpm() string {
	if bin := s.npmBin; bin != "" {
		if strings.ContainsAny(bin, `/\`) {
			if isExecutable(bin) {
				return bin
			}
			return ""
		}
		if p, err := s.lookPath(bin); err == nil && p != "" {
			return p
		}
		return ""
	}
	if p, err := s.lookPath("npm"); err == nil && p != "" {
		return p
	}
	for _, dir := range s.searchDirs() {
		if p := executableIn(dir, "npm"); p != "" {
			return p
		}
	}
	return ""
}

func (s *Service) findDWS(ctx context.Context, npmPath string) string {
	if p := s.lookupDWS(s.dwsBin); p != "" {
		return p
	}
	if npmPath == "" {
		return ""
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	out, err := s.run(pctx, npmPath, "prefix", "-g")
	cancel()
	if err != nil {
		return ""
	}
	prefix := lastNonEmptyLine(out)
	if prefix == "" {
		return ""
	}
	dir := prefix
	if runtime.GOOS != "windows" {
		dir = filepath.Join(prefix, "bin")
	}
	return executableIn(dir, "dws")
}

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode()&0o111 != 0
}

func executableIn(dir, base string) string {
	names := []string{base}
	if runtime.GOOS == "windows" {
		names = []string{base + ".cmd", base + ".exe", base}
	}
	for _, n := range names {
		p := filepath.Join(dir, n)
		if isExecutable(p) {
			return p
		}
	}
	return ""
}

func (s *Service) invalidateProbe() {
	s.mu.Lock()
	s.cached = nil
	s.mu.Unlock()
}

func (s *Service) probe(ctx context.Context) probeResult {
	s.mu.Lock()
	if s.cached != nil && s.now().Sub(s.cachedAt) < probeTTL {
		r := *s.cached
		s.mu.Unlock()
		return r
	}
	s.mu.Unlock()
	r := s.doProbe(ctx)
	s.mu.Lock()
	s.cached = &r
	s.cachedAt = s.now()
	s.mu.Unlock()
	return r
}

func (s *Service) doProbe(ctx context.Context) probeResult {
	r := probeResult{checkedAt: s.now().UTC()}
	r.npmPath = s.findNpm()
	r.dwsPath = s.findDWS(ctx, r.npmPath)
	if r.dwsPath == "" {
		return r
	}
	r.installed = true
	vctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	out, err := s.run(vctx, r.dwsPath, "--version")
	cancel()
	if err == nil {
		r.version = parseVersion(out)
	}
	actx, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	out, err = s.run(actx, r.dwsPath, "auth", "status", "--readonly", "--format", "json")
	cancel2()
	if err != nil {
		r.authMessage = "无法获取登录状态"
		return r
	}
	st := parseAuthStatus(out)
	r.loggedIn = st.LoggedIn
	r.account = st.Account
	r.authMessage = st.Message
	if r.loggedIn {
		r.authMessage = ""
		s.enrichAccount(ctx, r.dwsPath, &r.account)
	}
	if !r.loggedIn && r.authMessage == "" {
		r.authMessage = "未登录"
	}
	return r
}

// enrichAccount fills account fields `dws auth status` does not carry (notably
// openDingTalkId) from `dws contact user get-self --format json`.
func (s *Service) enrichAccount(ctx context.Context, dwsPath string, acc *Account) {
	if acc.OpenDingTalkID != "" && acc.Name != "" && acc.Corp != "" {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	out, err := s.run(sctx, dwsPath, "contact", "user", "get-self", "--format", "json")
	cancel()
	if err != nil {
		return
	}
	var doc any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &doc); err != nil {
		return
	}
	if acc.OpenDingTalkID == "" {
		acc.OpenDingTalkID = lookupString(doc, "openDingTalkId", "open_dingtalk_id")
	}
	if acc.Name == "" {
		acc.Name = lookupString(doc, "orgUserName", "org_user_name")
	}
	if acc.Corp == "" {
		acc.Corp = lookupString(doc, "orgName", "org_name")
	}
}

// List returns every integration with its current probe and job state.
func (s *Service) List(ctx context.Context) []Integration {
	item, err := s.Get(ctx, DingTalkID)
	if err != nil {
		return []Integration{}
	}
	return []Integration{item}
}

// Get returns one integration; unknown ids return ErrNotFound.
func (s *Service) Get(ctx context.Context, id string) (Integration, error) {
	if id != DingTalkID {
		return Integration{}, ErrNotFound
	}
	pr := s.probe(ctx)
	item := Integration{
		ID:          DingTalkID,
		Name:        "钉钉",
		Description: "钉钉私聊、群聊（含 @我）、OA 审批与新邮件，经 dws 实时接入事件收件箱。",
		Installed:   pr.installed,
		DWSPath:     pr.dwsPath,
		Version:     pr.version,
		NpmPath:     pr.npmPath,
		LoggedIn:    pr.loggedIn,
		Account:     pr.account,
		AuthMessage: pr.authMessage,
		CheckedAt:   pr.checkedAt.UTC().Format(time.RFC3339Nano),
	}
	s.installMu.Lock()
	item.Install = s.install
	s.installMu.Unlock()
	s.loginMu.Lock()
	item.Login = s.login
	s.loginMu.Unlock()
	if item.Install.State == "" {
		item.Install.State = JobIdle
	}
	if item.Login.State == "" {
		item.Login.State = LoginIdle
	}
	return item, nil
}

// StartInstall starts `npm install -g dingtalk-workspace-cli`. A running job is
// returned as-is (idempotent); an already installed dws is left alone.
func (s *Service) StartInstall(ctx context.Context, id string) (Integration, error) {
	if id != DingTalkID {
		return Integration{}, ErrNotFound
	}
	s.installMu.Lock()
	if s.install.State == JobRunning {
		s.installMu.Unlock()
		return s.Get(ctx, id)
	}
	s.installMu.Unlock()
	if s.probe(ctx).installed {
		return s.Get(ctx, id)
	}
	npm := s.findNpm()
	s.installMu.Lock()
	if s.install.State == JobRunning {
		s.installMu.Unlock()
		return s.Get(ctx, id)
	}
	if npm == "" {
		now := s.stamp()
		s.install = InstallJob{State: JobFailed, Message: msgNoNpm, StartedAt: now, FinishedAt: now}
		s.installMu.Unlock()
		s.invalidateProbe()
		return s.Get(ctx, id)
	}
	jobCtx, cancel := context.WithTimeout(s.base, s.installLimit)
	s.install = InstallJob{State: JobRunning, StartedAt: s.stamp()}
	s.installCancel = cancel
	s.installMu.Unlock()
	s.invalidateProbe()
	s.jobsWG.Add(1)
	go func() {
		defer s.jobsWG.Done()
		defer cancel()
		s.runInstall(jobCtx, npm)
	}()
	return s.Get(ctx, id)
}

// StartLogin starts `dws auth login --recommend --no-browser`. A running job is
// returned as-is; an already logged-in dws is left alone; a missing dws is
// ErrDWSMissing.
func (s *Service) StartLogin(ctx context.Context, id string) (Integration, error) {
	if id != DingTalkID {
		return Integration{}, ErrNotFound
	}
	s.loginMu.Lock()
	if activeLogin(s.login.State) {
		s.loginMu.Unlock()
		return s.Get(ctx, id)
	}
	s.loginMu.Unlock()
	pr := s.probe(ctx)
	if !pr.installed || pr.dwsPath == "" {
		return Integration{}, ErrDWSMissing
	}
	if pr.loggedIn {
		return s.Get(ctx, id)
	}
	s.loginMu.Lock()
	if activeLogin(s.login.State) {
		s.loginMu.Unlock()
		return s.Get(ctx, id)
	}
	s.loginSeq++
	seq := s.loginSeq
	jobCtx, cancel := context.WithTimeout(s.base, s.loginLimit)
	s.login = LoginJob{State: LoginStarting, StartedAt: s.stamp()}
	s.loginCancel = cancel
	s.loginMu.Unlock()
	s.jobsWG.Add(1)
	go func() {
		defer s.jobsWG.Done()
		defer cancel()
		s.runLogin(jobCtx, seq, pr.dwsPath)
	}()
	return s.Get(ctx, id)
}

// CancelLogin cancels a starting / waiting login job.
func (s *Service) CancelLogin(ctx context.Context, id string) (Integration, error) {
	if id != DingTalkID {
		return Integration{}, ErrNotFound
	}
	s.loginMu.Lock()
	if !activeLogin(s.login.State) || s.loginCancel == nil {
		s.loginMu.Unlock()
		return Integration{}, ErrNoPendingLogin
	}
	s.login.State = LoginCancelled
	s.login.Message = "已取消登录"
	s.login.FinishedAt = s.stamp()
	cancel := s.loginCancel
	s.loginCancel = nil
	s.loginMu.Unlock()
	cancel()
	return s.Get(ctx, id)
}

func activeLogin(state string) bool {
	return state == LoginStarting || state == LoginWaiting
}
