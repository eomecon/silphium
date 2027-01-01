package triage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/llm"
)

// Additional sentinel errors.
var (
	// ErrInvalid wraps validation failures; the gateway answers 400 with the
	// wrapped message text.
	ErrInvalid    = errors.New("参数无效")
	ErrNotInScope = errors.New("该类型事件不研判")
	ErrFailed     = errors.New("研判失败，请先重试")
	ErrCannotSend = errors.New("采纳或纠正后才能发送")
)

const (
	defaultTimeout   = 60 * time.Second
	defaultWorkers   = 2
	defaultQueueSize = 64
)

// Options configures a Service.
type Options struct {
	Store   *Store
	Client  llm.Completer
	Model   string
	Sources Sources
	Sender  Sender
	// Enabled is [triage].enabled. A disabled service answers nothing; the
	// gateway never wires it (503 on the API, 「研判未启用」 on the page).
	Enabled bool
	// Quiet is how long an IM conversation segment must stay silent after its
	// last message before triage runs (default 3 minutes); tests shorten it.
	Quiet time.Duration
	// Timeout caps one model call (default 60s). Worker / QueueSize / Now / Logf
	// are test seams.
	Timeout   time.Duration
	Workers   int
	QueueSize int
	Now       func() time.Time
	Logf      func(format string, args ...any)
}

type job struct {
	eventID  string
	triageID string // empty → the worker creates the run itself (auto triage)
}

// Service runs triage: a bounded queue of events, a small worker pool, and the
// human-facing operations (get, rerun, decide, send).
type Service struct {
	st      *Store
	client  llm.Completer
	model   string
	sources Sources
	sender  Sender
	enabled bool
	timeout time.Duration
	workers int
	now     func() time.Time
	logf    func(format string, args ...any)
	queue   chan job
	wg      sync.WaitGroup

	quiet   time.Duration
	timerMu sync.Mutex
	timers  map[string]*time.Timer
	stopped bool
}

// NewService builds a Service.
func NewService(opts Options) *Service {
	workers := opts.Workers
	if workers <= 0 {
		workers = defaultWorkers
	}
	size := opts.QueueSize
	if size <= 0 {
		size = defaultQueueSize
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(format string, args ...any) { fmt.Printf(format+"\n", args...) }
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	quiet := opts.Quiet
	if quiet <= 0 {
		quiet = defaultQuiet
	}
	return &Service{
		st: opts.Store, client: opts.Client, model: opts.Model, sources: opts.Sources,
		sender: opts.Sender, enabled: opts.Enabled, timeout: timeout, workers: workers,
		now: now, logf: logf, queue: make(chan job, size),
		quiet: quiet, timers: make(map[string]*time.Timer),
	}
}

// defaultQuiet is how long an IM conversation segment stays silent before it
// is triaged (see docs/spec/triage/triage.md R2 / R14).
const defaultQuiet = 3 * time.Minute

// isIMSegmentKind reports whether the event kind is an IM conversation segment
// (the kinds that wait for the quiet period before triage).
func isIMSegmentKind(kind string) bool {
	return kind == "im_private" || kind == "im_group_at"
}

// Enabled reports whether triage is on.
func (s *Service) Enabled() bool { return s != nil && s.enabled }

// OnEvent is the inbox callback: an in-scope event landed (or its conversation
// segment took in a new message / was promoted to @me). IM segments only reset
// their quiet timer — the job is queued once the segment has been silent for
// Quiet; mail and OA approvals are queued right away. It never blocks the
// inbox; a full queue drops the job with a log line.
func (s *Service) OnEvent(eventID, kind string) {
	if !s.enabled || !InScope(kind) {
		return
	}
	if isIMSegmentKind(kind) {
		s.scheduleQuiet(eventID)
		return
	}
	s.enqueue(job{eventID: eventID})
}

// scheduleQuiet (re)arms the quiet-period timer of one IM segment: a new
// message cancels the old timer and restarts the countdown from the last one.
func (s *Service) scheduleQuiet(eventID string) {
	s.timerMu.Lock()
	defer s.timerMu.Unlock()
	if s.stopped {
		return
	}
	if t, ok := s.timers[eventID]; ok {
		t.Stop()
	}
	s.timers[eventID] = time.AfterFunc(s.quiet, func() {
		s.timerMu.Lock()
		delete(s.timers, eventID)
		s.timerMu.Unlock()
		s.enqueue(job{eventID: eventID})
	})
}

// stopTimers cancels every pending quiet timer (gateway shutting down).
func (s *Service) stopTimers() {
	s.timerMu.Lock()
	s.stopped = true
	for id, t := range s.timers {
		t.Stop()
		delete(s.timers, id)
	}
	s.timerMu.Unlock()
}

func (s *Service) enqueue(j job) {
	select {
	case s.queue <- j:
	default:
		s.logf("triage: 队列已满，丢弃事件 %s 的研判任务", j.eventID)
	}
}

// Run resets triage runs interrupted by a previous gateway process, starts the
// workers and blocks until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	if !s.enabled {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	if n, err := s.st.ResetRunning(rctx, s.now()); err != nil {
		s.logf("triage: 重置中断的研判失败: %v", err)
	} else if n > 0 {
		s.logf("triage: %d 条中断的研判已标为失败（可重试）", n)
	}
	cancel()

	for range s.workers {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-s.queue:
					s.runJob(ctx, j)
				}
			}
		}()
	}
	<-ctx.Done()
	s.wg.Wait()
	s.stopTimers()
}

// runJob triages one event: create the run if needed, generate, persist.
func (s *Service) runJob(ctx context.Context, j job) {
	if ctx.Err() != nil {
		return
	}
	ev, err := s.st.GetEvent(ctx, j.eventID)
	if err != nil {
		s.logf("triage: 事件 %s 读取失败: %v", j.eventID, err)
		return
	}
	if !InScope(ev.Kind) {
		return
	}

	runID := j.triageID
	if runID == "" {
		// Auto triage: skip a closed segment (only a human 「重新研判」 reopens
		// it), skip a run in flight (FinishRun reschedules if new messages
		// arrived meanwhile), and skip when nothing changed since the current
		// done triage. Otherwise run — a first triage, a retry after failure,
		// or a fresh look at an undecided segment that took in new messages.
		cur, err := s.st.Current(ctx, ev.ID)
		if err != nil {
			s.logf("triage: 事件 %s 查询现有研判失败: %v", j.eventID, err)
			return
		}
		if cur != nil {
			switch {
			case cur.State == StateRunning:
				return
			case cur.State == StateDone && cur.Decision != DecisionOpen:
				return
			case cur.State == StateDone && ev.MessageCount <= cur.MessageCount:
				return
			}
		}
		run, err := s.st.BeginRun(ctx, ev.ID, ev.Kind, ev.MessageCount, s.now())
		if err != nil {
			s.logf("triage: 事件 %s 创建研判记录失败: %v", j.eventID, err)
			return
		}
		runID = run.ID
	}

	res, err := s.generate(ctx, ev)
	if err != nil {
		s.logf("triage: 事件 %s 研判失败: %v", j.eventID, err)
		wctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if ferr := s.st.FailRun(wctx, runID, err.Error(), s.now()); ferr != nil {
			s.logf("triage: 事件 %s 记录失败状态出错: %v", j.eventID, ferr)
		}
		return
	}
	wctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := s.st.FinishRun(wctx, runID, res, s.now()); err != nil {
		s.logf("triage: 事件 %s 保存研判结果失败: %v", j.eventID, err)
		return
	}
	// Messages that arrived while this run was generating are not covered by
	// it: after another quiet period, triage the segment again (this only
	// takes effect for an undecided segment; a closed one is skipped above).
	if isIMSegmentKind(ev.Kind) {
		if nowEv, gerr := s.st.GetEvent(wctx, ev.ID); gerr == nil && nowEv.MessageCount > ev.MessageCount {
			s.scheduleQuiet(ev.ID)
		}
	}
}

// generate asks the model, resolves evidence from the store, computes the
// metrics and runs the acceptance checks.
func (s *Service) generate(ctx context.Context, ev Event) (Result, error) {
	pool := s.sources.collect(ctx, ev)
	known, err := s.st.KnownCategories(ctx, 30)
	if err != nil {
		known = nil // known categories are a hint only; keep going
	}
	if s.client == nil {
		return Result{}, errors.New("模型未配置（在 gateway 里配置默认对话模型）")
	}
	temp := 0.2
	cctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	reply, err := s.client.Complete(cctx, llm.Request{
		Model:       s.model,
		Messages:    buildMessages(ev, pool, known),
		Temperature: &temp,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return Result{}, fmt.Errorf("模型超时（%s）", s.timeout)
		}
		return Result{}, fmt.Errorf("模型请求失败: %v", err)
	}
	if reply.Code != "" {
		return Result{}, fmt.Errorf("模型调用失败: %s: %s", reply.Code, reply.Message)
	}
	g, err := parseGeneration(reply.Text)
	if err != nil {
		return Result{}, fmt.Errorf("模型输出不合规: %v", err)
	}

	evidence, missing := resolveEvidence(g.Evidence, pool)
	var cases []Case
	if g.Category != "" {
		cases, err = s.st.CasesSameCategory(ctx, g.Category, ev.Occurred(), ev.ID)
		if err != nil {
			return Result{}, fmt.Errorf("查询同类指标失败: %v", err)
		}
	}
	metrics := ComputeMetrics(cases, ev.Occurred(), evidence)
	checks := EvaluateChecks(g, evidence, missing, metrics)
	aiVerdict := g.Verdict
	if !validVerdict(aiVerdict) {
		aiVerdict = VerdictUnknown
	}
	return Result{
		Category:    g.Category,
		CategoryDef: g.CategoryDef,
		Evidence:    evidence,
		Draft:       g.Draft,
		Metrics:     metrics,
		Checks:      checks,
		Verdict:     FinalVerdict(checks, aiVerdict),
		AIVerdict:   aiVerdict,
		SendState:   InitialSendState(ev.Kind),
	}, nil
}

// Get returns the current triage of an event, or nil when there is none.
func (s *Service) Get(ctx context.Context, eventID string) (*Triage, error) {
	if _, err := s.st.GetEvent(ctx, eventID); err != nil {
		return nil, err
	}
	return s.st.Current(ctx, eventID)
}

// Rerun starts a fresh triage run for an event that is not closed and returns
// the new running record. The run executes in the background.
func (s *Service) Rerun(ctx context.Context, eventID string) (Triage, error) {
	ev, err := s.st.GetEvent(ctx, eventID)
	if err != nil {
		return Triage{}, err
	}
	if !InScope(ev.Kind) {
		return Triage{}, ErrNotInScope
	}
	run, err := s.st.BeginRun(ctx, ev.ID, ev.Kind, ev.MessageCount, s.now())
	if err != nil {
		return Triage{}, err
	}
	s.enqueue(job{eventID: ev.ID, triageID: run.ID})
	return run, nil
}

// Decide validates and applies a human decision (adopted / corrected /
// ignored) to the event's current triage.
func (s *Service) Decide(ctx context.Context, eventID string, in DecisionInput) (Triage, error) {
	switch in.Decision {
	case DecisionAdopted, DecisionIgnored, DecisionCorrected:
	default:
		return Triage{}, fmt.Errorf("%w: decision 只能是 adopted、corrected 或 ignored", ErrInvalid)
	}
	in.Draft = trimPtr(in.Draft)
	in.Category = trimPtr(in.Category)
	in.CategoryDef = trimPtr(in.CategoryDef)
	in.Verdict = trimPtr(in.Verdict)
	if in.Verdict != nil && !validVerdict(*in.Verdict) {
		return Triage{}, fmt.Errorf("%w: verdict 只能是 yes、no 或 unknown", ErrInvalid)
	}
	if in.Draft != nil && *in.Draft == "" {
		return Triage{}, fmt.Errorf("%w: 草稿不能为空", ErrInvalid)
	}
	if in.Category != nil && *in.Category == "" {
		return Triage{}, fmt.Errorf("%w: 归类名不能为空", ErrInvalid)
	}
	if in.CategoryDef != nil && *in.CategoryDef == "" {
		return Triage{}, fmt.Errorf("%w: 归类定义不能为空", ErrInvalid)
	}
	if in.Decision != DecisionCorrected {
		in.Draft, in.Category, in.CategoryDef, in.Verdict = nil, nil, nil, nil
	}

	ev, err := s.st.GetEvent(ctx, eventID)
	if err != nil {
		return Triage{}, err
	}
	cur, err := s.st.Current(ctx, ev.ID)
	if err != nil {
		return Triage{}, err
	}
	if cur == nil {
		return Triage{}, ErrNoTriage
	}
	switch cur.State {
	case StateRunning:
		return Triage{}, ErrRunning
	case StateFailed:
		return Triage{}, ErrFailed
	}
	if cur.Decision != DecisionOpen {
		return Triage{}, ErrClosed
	}
	if in.Decision == DecisionCorrected && !correctedChanged(cur, in) {
		return Triage{}, fmt.Errorf("%w: 纠正至少需要修改一项（草稿、归类或判定）", ErrInvalid)
	}
	return s.st.Decide(ctx, ev, *cur, in, s.now())
}

func trimPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	return &v
}

func correctedChanged(cur *Triage, in DecisionInput) bool {
	if in.Draft != nil && *in.Draft != cur.Draft {
		return true
	}
	if in.Category != nil && *in.Category != cur.Category {
		return true
	}
	if in.CategoryDef != nil && *in.CategoryDef != cur.CategoryDef {
		return true
	}
	if in.Verdict != nil && *in.Verdict != cur.Verdict {
		return true
	}
	return false
}

// Send delivers the final answer of an adopted / corrected triage back to the
// event's own conversation. A send failure is recorded on the triage
// (send_state=failed + send_error) and returned as a nil-error item so the
// page can show the reason and a retry.
func (s *Service) Send(ctx context.Context, eventID string) (Triage, error) {
	ev, err := s.st.GetEvent(ctx, eventID)
	if err != nil {
		return Triage{}, err
	}
	if !ev.Sendable() {
		return Triage{}, ErrNotSendable
	}
	cur, err := s.st.Current(ctx, ev.ID)
	if err != nil {
		return Triage{}, err
	}
	if cur == nil {
		return Triage{}, ErrNoTriage
	}
	switch cur.State {
	case StateRunning:
		return Triage{}, ErrRunning
	case StateFailed:
		return Triage{}, ErrFailed
	}
	if cur.Decision != DecisionAdopted && cur.Decision != DecisionCorrected {
		return Triage{}, ErrCannotSend
	}
	if cur.SendState == SendSent {
		return Triage{}, fmt.Errorf("%w: 已发送，不重复发送", ErrSendState)
	}
	if cur.SendState != SendNotSent && cur.SendState != SendFailed {
		return Triage{}, ErrSendState
	}
	if s.sender == nil {
		return Triage{}, errors.New("发送功能未启用")
	}
	if err := s.sender.Send(ctx, ev, cur.Draft); err != nil {
		updated, merr := s.st.MarkSendFailed(ctx, cur.ID, err.Error())
		if merr != nil {
			return Triage{}, merr
		}
		return updated, nil
	}
	return s.st.MarkSent(ctx, cur.ID, s.now())
}
