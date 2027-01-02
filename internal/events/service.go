package events

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options configures a Service.
type Options struct {
	Store *Store
	// Bin is the dws executable (default "dws").
	Bin string
	// MailEmailUID pins the mailbox account UID for the new-mail listener;
	// empty resolves it via `dws mail mailbox list --format json`.
	MailEmailUID string
	// SelfOpenID is the logged-in user's own openDingTalkId. IM messages sent
	// by this ID are ignored — they are one's own messages (including echoes of
	// things this service sent earlier), not something someone sent to me.
	// Empty resolves it via `dws contact user get-self --format json`.
	SelfOpenID string
	// Start / Run / Now are test seams.
	Start startFn
	Run   runFn
	Now   func() time.Time
	// OnEvent, when set, is called after a new event is written to the ledger
	// (including an im_group row upgraded to im_group_at). It must not block:
	// the inbox calls it from the listener goroutine.
	OnEvent func(ev Event)
}

type listenerState struct {
	kind   string
	state  string
	detail string
}

type sourceRuntime struct {
	source string

	mu          sync.Mutex
	paused      bool
	lastEventAt *time.Time
	dropped     int
	lastDrop    string
	listeners   []*listenerState
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}

func (rt *sourceRuntime) setAll(state, detail string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, ls := range rt.listeners {
		ls.state = state
		ls.detail = detail
	}
}

// Service supervises the dws listeners, turns lines into events and stores
// them in the ledger. It only accumulates: nothing is pushed back to DingTalk
// (the messages are already there) and nobody is ever replied to. One Service
// lives inside the gateway process.
type Service struct {
	st      *Store
	bin     string
	selfID  string
	mailUID string
	start   startFn
	run     runFn
	now     func() time.Time
	onEvent func(ev Event)

	rt map[string]*sourceRuntime

	// convs caches conversation_id → 群名 for IM group chats (conversation.go).
	convs *conversationCache
	// started is true once Run has begun; single-cid dws lookups only happen
	// on a live service (unit tests that drive handleLine directly never
	// shell out to dws).
	started atomic.Bool

	mu  sync.Mutex
	ctx context.Context
	// halted is set by HaltForLogout (the user logged out of DingTalk on this
	// machine): listeners stay stopped, without retry, until ResumeAfterLogin.
	halted bool

	// opsMu serialises listener lifecycle changes (pause / resume / Reconnect).
	opsMu sync.Mutex

	// ingestMu serialises IM segment ingestion so two listeners delivering at
	// the same time cannot both open a segment or lose an append.
	ingestMu sync.Mutex
}

// NewService builds a Service; listeners start in Run.
func NewService(opts Options) *Service {
	bin := strings.TrimSpace(opts.Bin)
	if bin == "" {
		bin = "dws"
	}
	start := opts.Start
	if start == nil {
		start = startExec
	}
	run := opts.Run
	if run == nil {
		run = runExec
	}
	now := opts.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	s := &Service{
		st: opts.Store, bin: bin,
		selfID: strings.TrimSpace(opts.SelfOpenID), mailUID: strings.TrimSpace(opts.MailEmailUID),
		start: start, run: run, now: now, onEvent: opts.OnEvent,
		convs: newConversationCache(),
		rt:    make(map[string]*sourceRuntime, len(Sources)),
	}
	for _, src := range Sources {
		r := &sourceRuntime{source: src}
		for _, kind := range listenerKinds(src) {
			r.listeners = append(r.listeners, &listenerState{kind: kind, state: StateDisconnected, detail: "未启动"})
		}
		s.rt[src] = r
	}
	return s
}

// Run starts the listeners and blocks until ctx is cancelled; it then asks
// every child to exit (SIGTERM) and waits for them.
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()

	if err := s.st.EnsureSources(ctx); err != nil {
		fmt.Printf("events: 初始化来源表失败: %v\n", err)
	}
	rows, err := s.st.SourceRows(ctx)
	if err != nil {
		fmt.Printf("events: 读取来源状态失败: %v\n", err)
	}
	bin := s.binPath()
	if s.mailUID == "" {
		if uid, err := resolveMailUID(ctx, bin, s.run); err == nil {
			s.mu.Lock()
			s.mailUID = uid
			s.mu.Unlock()
		}
	}
	if s.selfID == "" {
		if id := resolveSelfID(ctx, bin, s.run); id != "" {
			s.mu.Lock()
			s.selfID = id
			s.mu.Unlock()
		}
	}
	s.started.Store(true)
	s.loadConversationNames(ctx)
	s.backfillIMDisplay(ctx)
	s.backfillMailDetails(ctx)

	for _, src := range Sources {
		rt := s.rt[src]
		rt.mu.Lock()
		if row, ok := rows[src]; ok {
			rt.paused = row.Paused
			rt.lastEventAt = row.LastEventAt
			rt.dropped = row.DroppedCount
			rt.lastDrop = row.LastDrop
		}
		paused := rt.paused
		rt.mu.Unlock()
		if paused {
			rt.setAll(StatePaused, "")
			continue
		}
		s.startSource(src)
	}

	<-ctx.Done()
	s.stopAll()
}

// Sources returns the status of all three sources in fixed order.
func (s *Service) Sources() []SourceStatus {
	out := make([]SourceStatus, 0, len(Sources))
	for _, src := range Sources {
		out = append(out, s.Source(src))
	}
	return out
}

// AuthStale reports whether any listener is parked in StateWaitingLogin because
// dws refused the stored login (for example an expired token that can no longer
// be refreshed), as opposed to a logout halt. `dws auth status --readonly` can
// still say "logged in" in that state, so the integrations page uses this to
// warn that the login is stale and to allow starting a fresh login.
func (s *Service) AuthStale() bool {
	s.mu.Lock()
	halted := s.halted
	s.mu.Unlock()
	if halted {
		return false
	}
	for _, src := range Sources {
		rt := s.rt[src]
		if rt == nil {
			continue
		}
		rt.mu.Lock()
		paused := rt.paused
		stale := false
		for _, ls := range rt.listeners {
			if ls.state == StateWaitingLogin {
				stale = true
				break
			}
		}
		rt.mu.Unlock()
		if stale && !paused {
			return true
		}
	}
	return false
}

// Source returns the status of one source.
func (s *Service) Source(src string) SourceStatus {
	rt := s.rt[src]
	if rt == nil {
		return SourceStatus{Source: src, State: StateDisconnected, Detail: "未知来源"}
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	st := SourceStatus{
		Source: src, Paused: rt.paused, Dropped: rt.dropped,
		LastDrop: rt.lastDrop, LastEventAt: rt.lastEventAt,
	}
	for _, ls := range rt.listeners {
		st.Listeners = append(st.Listeners, ListenerStatus{Kind: ls.kind, State: ls.state, Detail: ls.detail})
	}
	st.State, st.Detail = aggregate(rt)
	return st
}

func aggregate(rt *sourceRuntime) (string, string) {
	if rt.paused {
		return StatePaused, ""
	}
	if len(rt.listeners) == 0 {
		return StateDisconnected, ""
	}
	allConnected := true
	waiting, disc := "", ""
	for _, ls := range rt.listeners {
		switch ls.state {
		case StateConnected:
		case StateWaitingLogin:
			allConnected = false
			if waiting == "" {
				waiting = ls.detail
			}
		case StateDisconnected:
			allConnected = false
			if disc == "" {
				disc = ls.detail
			}
		default:
			allConnected = false
		}
	}
	if allConnected {
		return StateConnected, ""
	}
	if waiting != "" {
		return StateWaitingLogin, waiting
	}
	return StateDisconnected, disc
}

// SetPaused persists the pause switch and stops / starts the source listeners.
func (s *Service) SetPaused(ctx context.Context, source string, paused bool) (SourceStatus, error) {
	if !ValidSource(source) {
		return SourceStatus{}, fmt.Errorf("未知来源: %s", source)
	}
	if err := s.st.SetPaused(ctx, source, paused); err != nil {
		return SourceStatus{}, err
	}
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	rt := s.rt[source]
	if paused {
		rt.mu.Lock()
		rt.paused = true
		rt.mu.Unlock()
		stopSource(rt)
		rt.setAll(StatePaused, "")
	} else {
		rt.mu.Lock()
		rt.paused = false
		rt.mu.Unlock()
		s.startSource(source)
	}
	return s.Source(source), nil
}

// detailLoggedOut is the listener detail shown while a logout halt is in place.
const detailLoggedOut = "已退出登录：在平台集成页点「登录钉钉」恢复接收"

// HaltForLogout stops every listener after the user logged out of DingTalk on
// this machine (`dws auth logout`): no listener is restarted (no retry), so no
// new DingTalk message is ingested until ResumeAfterLogin. Paused sources keep
// their paused state; the event ledger is not touched.
func (s *Service) HaltForLogout() {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	s.mu.Lock()
	s.halted = true
	s.mu.Unlock()
	for _, src := range Sources {
		stopSource(s.rt[src])
	}
	for _, src := range Sources {
		rt := s.rt[src]
		rt.wg.Wait()
		rt.mu.Lock()
		paused := rt.paused
		rt.mu.Unlock()
		if paused {
			continue
		}
		rt.setAll(StateWaitingLogin, detailLoggedOut)
	}
}

// SetBin points the listeners at a new dws executable (for
// example after the platform integration installed dws). It does not restart
// listeners; call Reconnect for that.
func (s *Service) SetBin(bin string) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		return
	}
	s.mu.Lock()
	s.bin = bin
	s.mu.Unlock()
}

func (s *Service) binPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bin
}

// Reconnect restarts every unpaused source's listeners and re-resolves the
// self ID / mailbox UID when they are still empty. The platform integration
// calls it after dws is installed, so listeners pick the new binary up
// immediately instead of waiting for the retry backoff. A logout halt stays in
// place: use ResumeAfterLogin once the user logs in again.
func (s *Service) Reconnect() {
	s.reconnect(false)
}

// ResumeAfterLogin lifts a HaltForLogout halt and reconnects the listeners.
// The platform integration calls it after a login finishes with a logged-in
// dws: listeners are only started again once login succeeded.
func (s *Service) ResumeAfterLogin() {
	s.reconnect(true)
}

func (s *Service) reconnect(resume bool) {
	s.opsMu.Lock()
	defer s.opsMu.Unlock()
	s.mu.Lock()
	if resume {
		s.halted = false
	}
	parent := s.ctx
	s.mu.Unlock()
	if parent == nil || parent.Err() != nil {
		return
	}
	s.mu.Lock()
	halted := s.halted
	s.mu.Unlock()
	if halted {
		return
	}
	bin := s.binPath()
	s.mu.Lock()
	needMail := s.mailUID == ""
	needSelf := s.selfID == ""
	s.mu.Unlock()
	if needMail {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		uid, err := resolveMailUID(ctx, bin, s.run)
		cancel()
		if err == nil {
			s.mu.Lock()
			s.mailUID = uid
			s.mu.Unlock()
		}
	}
	if needSelf {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		id := resolveSelfID(ctx, bin, s.run)
		cancel()
		if id != "" {
			s.mu.Lock()
			s.selfID = id
			s.mu.Unlock()
		}
	}
	if !s.convs.isLoaded() && s.loadConversationNames(parent) {
		s.backfillIMDisplay(parent)
	}
	s.backfillMailDetails(parent)
	for _, src := range Sources {
		rt := s.rt[src]
		rt.mu.Lock()
		paused := rt.paused
		rt.mu.Unlock()
		if paused {
			continue
		}
		stopSource(rt)
		rt.wg.Wait()
		s.startSource(src)
	}
}

// ListEvents is the store-backed list used by the API.
func (s *Service) ListEvents(ctx context.Context, f ListFilter) (ListResult, error) {
	return s.st.ListEvents(ctx, f)
}

// GetEvent loads one event.
func (s *Service) GetEvent(ctx context.Context, id string) (Event, error) {
	return s.st.GetEvent(ctx, id)
}

// SetStatus moves an event between unread / read / ignored.
func (s *Service) SetStatus(ctx context.Context, id, status string) (Event, error) {
	return s.st.SetStatus(ctx, id, status)
}

func stopSource(rt *sourceRuntime) {
	rt.mu.Lock()
	cancel := rt.cancel
	rt.cancel = nil
	rt.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) stopAll() {
	for _, src := range Sources {
		stopSource(s.rt[src])
	}
	for _, src := range Sources {
		s.rt[src].wg.Wait()
	}
}

func (s *Service) startSource(src string) {
	s.mu.Lock()
	parent := s.ctx
	mailUID := s.mailUID
	halted := s.halted
	s.mu.Unlock()
	if parent == nil || parent.Err() != nil || halted {
		return
	}
	rt := s.rt[src]
	rt.mu.Lock()
	if rt.paused || rt.cancel != nil {
		rt.mu.Unlock()
		return
	}
	specs := specsFor(src, mailUID)
	if len(specs) == 0 {
		detail := "未配置该来源的监听"
		if src == SourceMail {
			detail = "无法获取邮箱账号 UID：dws mail mailbox list 失败（可在 [events] 写 mail_email_uid）"
		}
		for _, ls := range rt.listeners {
			ls.state = StateDisconnected
			ls.detail = detail
		}
		rt.mu.Unlock()
		return
	}
	sctx, cancel := context.WithCancel(parent)
	rt.cancel = cancel
	for _, ls := range rt.listeners {
		ls.state = StateDisconnected
		ls.detail = "连接中…"
	}
	rt.mu.Unlock()
	for i, spec := range specs {
		if i >= len(rt.listeners) {
			break
		}
		ls := rt.listeners[i]
		rt.wg.Add(1)
		go func(spec listenerSpec, ls *listenerState) {
			defer rt.wg.Done()
			s.runListener(sctx, rt, ls, spec)
		}(spec, ls)
	}
}

func (s *Service) setListener(rt *sourceRuntime, ls *listenerState, state, detail string) {
	rt.mu.Lock()
	ls.state = state
	ls.detail = detail
	rt.mu.Unlock()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func nextBackoff(d time.Duration) time.Duration {
	switch {
	case d < 5*time.Second:
		return 5 * time.Second
	case d < 10*time.Second:
		return 10 * time.Second
	default:
		return 30 * time.Second
	}
}

// runListener keeps one dws listener alive: start the child, parse its stdout
// NDJSON lines and stderr lifecycle lines, and restart it with backoff when it
// exits. It returns only when ctx is cancelled.
func (s *Service) runListener(ctx context.Context, rt *sourceRuntime, ls *listenerState, spec listenerSpec) {
	backoff := 2 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		proc, err := s.start(s.binPath(), spec.args...)
		if err != nil {
			s.setListener(rt, ls, StateDisconnected, "启动 dws 失败："+err.Error())
			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = nextBackoff(backoff)
			continue
		}
		var connected atomic.Bool
		var authErr atomic.Bool
		var stderrMu sync.Mutex
		lastStderr := ""

		var rwg sync.WaitGroup
		rwg.Add(2)
		go func() {
			defer rwg.Done()
			sc := bufio.NewScanner(proc.Stdout())
			sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" {
					continue
				}
				s.handleLine(ctx, rt, spec, line)
			}
		}()
		go func() {
			defer rwg.Done()
			sc := bufio.NewScanner(proc.Stderr())
			sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" {
					continue
				}
				stderrMu.Lock()
				lastStderr = line
				stderrMu.Unlock()
				low := strings.ToLower(line)
				switch {
				case strings.Contains(low, "ready"):
					connected.Store(true)
					authErr.Store(false)
					s.setListener(rt, ls, StateConnected, "")
				case strings.Contains(low, "未登录"), strings.Contains(low, "not logged"),
					strings.Contains(low, "not_authenticated"), strings.Contains(low, "auth login"),
					strings.Contains(low, "login required"):
					authErr.Store(true)
				}
			}
		}()

		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = proc.Terminate()
				select {
				case <-time.After(5 * time.Second):
					_ = proc.Kill()
				case <-stopWatch:
				}
			case <-stopWatch:
			}
		}()
		waitErr := proc.Wait()
		close(stopWatch)
		rwg.Wait()
		if ctx.Err() != nil {
			return
		}
		if authErr.Load() {
			s.setListener(rt, ls, StateWaitingLogin, "等待登录：在平台集成页点「登录钉钉」（或运行 dws auth login）")
			if !sleepCtx(ctx, 30*time.Second) {
				return
			}
			continue
		}
		stderrMu.Lock()
		detail := lastStderr
		stderrMu.Unlock()
		if detail == "" {
			if waitErr != nil {
				detail = "dws 进程退出：" + waitErr.Error()
			} else {
				detail = "dws 进程退出"
			}
		}
		s.setListener(rt, ls, StateDisconnected, detail)
		if connected.Load() {
			backoff = 2 * time.Second
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = nextBackoff(backoff)
	}
}

// handleLine processes one stdout NDJSON line of a listener.
func (s *Service) handleLine(ctx context.Context, rt *sourceRuntime, spec listenerSpec, line string) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		s.recordDrop(rt, "无法解析的 dws 行："+truncateText(line, 80))
		return
	}
	now := s.now()
	switch spec.source {
	case SourceIM:
		ev, ok := normalizeIM(raw, spec.kind, now)
		if !ok {
			s.recordDrop(rt, "IM 事件缺少 message_id")
			return
		}
		s.ingestIM(ctx, rt, ev)
	case SourceOA:
		action, ev := normalizeOA(raw, now)
		switch action {
		case oaActionNewApproval:
			s.ingest(ctx, rt, ev)
		case oaActionTaskFinished:
			n, err := s.st.MarkOADoneByTask(ctx, ev.ExternalID)
			if err != nil {
				fmt.Printf("events: 标记 OA 任务已办失败: %v\n", err)
				return
			}
			if n == 0 && ev.OAInstanceID != "" {
				n, _ = s.st.MarkOADoneByInstance(ctx, ev.OAInstanceID)
			}
			if n == 0 {
				s.recordDrop(rt, "OA 办结事件未找到对应待审批事件")
			}
		case oaActionInstanceClosed:
			n, err := s.st.MarkOADoneByInstance(ctx, ev.OAInstanceID)
			if err != nil {
				fmt.Printf("events: 标记 OA 实例已办失败: %v\n", err)
				return
			}
			if n == 0 {
				s.recordDrop(rt, "OA 实例结束事件未找到对应待审批事件")
			}
		default:
			s.recordDrop(rt, "未识别的 OA 事件类型")
		}
	case SourceMail:
		ev, ok := normalizeMail(raw, now)
		if !ok {
			s.recordDrop(rt, "邮件事件缺少 message_id")
			return
		}
		ev = s.decorateMail(ctx, raw, ev)
		s.ingest(ctx, rt, ev)
	}
}

// ingestIM handles the dual-listener IM flow on top of conversation segments:
// private messages and group messages fold into the conversation's current
// segment (≤ 45 分钟间隔) or open a new one; the at-me listener either opens /
// appends an im_group_at segment or promotes an existing im_group segment
// (and the message) to @me. Messages sent by the logged-in user themselves are
// ignored: they are one's own echoes, not messages someone sent to me.
func (s *Service) ingestIM(ctx context.Context, rt *sourceRuntime, ev Event) {
	if s.isSelfSender(ev) {
		return
	}
	mentioned := ev.Kind == KindIMGroupAt
	ev = s.decorateIM(ctx, ev)
	s.ingestMu.Lock()
	stored, change, err := s.st.IngestIMMessage(ctx, ev, mentioned, IMSegmentWindow)
	s.ingestMu.Unlock()
	if err != nil {
		fmt.Printf("events: 写入 IM 会话段失败: %v\n", err)
		return
	}
	if change == ChangeDuplicate {
		return
	}
	s.afterInsert(rt, stored)
}

// isSelfSender reports whether ev is an IM message sent by the logged-in user
// (sender openDingTalkId equals the self openDingTalkId).
func (s *Service) isSelfSender(ev Event) bool {
	if ev.Source != SourceIM || ev.SenderID == "" {
		return false
	}
	s.mu.Lock()
	self := s.selfID
	s.mu.Unlock()
	return self != "" && ev.SenderID == self
}

func (s *Service) ingest(ctx context.Context, rt *sourceRuntime, ev Event) {
	stored, created, err := s.st.InsertEvent(ctx, ev)
	if err != nil {
		fmt.Printf("events: 写入 %s 事件失败: %v\n", ev.Source, err)
		return
	}
	if !created {
		return
	}
	s.afterInsert(rt, stored)
}

// afterInsert updates the source bookkeeping. Events are only accumulated and
// never pushed back to DingTalk: the user already received the original message
// there, so a second DM about it is duplicate noise.
func (s *Service) afterInsert(rt *sourceRuntime, ev Event) {
	bg, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	rt.mu.Lock()
	if rt.lastEventAt == nil || ev.OccurredAt.After(*rt.lastEventAt) {
		at := ev.OccurredAt
		rt.lastEventAt = &at
	}
	rt.mu.Unlock()
	if err := s.st.TouchSourceEvent(bg, ev.Source, ev.OccurredAt); err != nil {
		fmt.Printf("events: 更新来源最近事件时间失败: %v\n", err)
	}
	if s.onEvent != nil {
		s.onEvent(ev)
	}
}

func (s *Service) recordDrop(rt *sourceRuntime, text string) {
	bg, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if r := []rune(text); len(r) > MaxDropText {
		text = string(r[:MaxDropText])
	}
	rt.mu.Lock()
	rt.dropped++
	rt.lastDrop = text
	rt.mu.Unlock()
	if err := s.st.RecordDrop(bg, rt.source, text, s.now()); err != nil {
		fmt.Printf("events: 记录丢弃计数失败: %v\n", err)
	}
}

func truncateText(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
