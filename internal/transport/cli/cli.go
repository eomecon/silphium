// Package cli is the terminal transport. It owns every user-facing line and
// every prompt; core and store never write to stdout.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// ErrSchemaMissing means the database is reachable but the schema is not there.
var ErrSchemaMissing = errors.New("schema 未应用，先运行 make schema")

// ErrInterrupted means the user pressed Ctrl-C. Whoever started the chat maps it
// to a non-zero exit code; the transport has already told the user how to
// resume, so it prints nothing more.
var ErrInterrupted = errors.New("对话已中断")

// DefaultMaxTurns is the fallback replay window, counted in turns: one user line
// or one reply each.
//
// The context is bounded by a token budget (internal/compact,
// SILPHIUM_CONTEXT_BUDGET) and compacted when it overflows. This window matters
// in two places only: echo mode, which has no summarizer, and the last rung of
// the failure ladder, where a summary cannot be stored at all. Down to the turn
// count it is still the old behaviour: exact, cheap, and wrong in general — one
// pasted file weighs as much as fifty short lines — which is why it is no longer
// the default path.
const DefaultMaxTurns = 20

// Store is the slice of store.Store the terminal needs. Keeping it an interface
// lets the CLI be tested without a database and lets a TUI arrive with the same
// wiring.
type Store interface {
	Config() store.Config
	Health(ctx context.Context) error
	Version(ctx context.Context) (string, error)
	SchemaStatus(ctx context.Context) (store.SchemaStatus, error)
	CreateSession(ctx context.Context, title string) (store.Session, error)
	LatestSession(ctx context.Context) (store.Session, error)
	Turns(ctx context.Context, sessionID string) ([]store.Turn, error)
	ContextTurns(ctx context.Context, sessionID string, n int) ([]store.Turn, error)
	// ReplayTurns is the whole replayable session: compaction needs the oldest
	// turns, not the newest N, because they are what a rolling summary absorbs.
	ReplayTurns(ctx context.Context, sessionID string) ([]store.Turn, error)
	AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error)
}

// Memories is the slice of the memory layer the terminal needs: listing,
// confirmation, retiring, and writing what the extractor proposed. Keeping it an
// interface lets the commands be tested without a database.
type Memories interface {
	Candidates(ctx context.Context, limit int) ([]core.Item, error)
	Adopted(ctx context.Context, limit int) ([]core.Item, error)
	Recall(ctx context.Context, q core.Query) ([]core.Item, error)
	Propose(ctx context.Context, c core.Candidate) (string, error)
	Adopt(ctx context.Context, id string) error
	Drop(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (core.Item, error)
	Edit(ctx context.Context, id, newContent string) (string, error)
	Merge(ctx context.Context, ids []string, mergedContent string) (string, error)
	Forget(ctx context.Context, id string) error
	Restore(ctx context.Context, id string) error
	Pin(ctx context.Context, id string) error
	Unpin(ctx context.Context, id string) error
	StaleSuggest(ctx context.Context, age time.Duration) ([]core.Item, error)
	Tidy(ctx context.Context, ids []string, scope, typ, content string) (string, error)
}

// Merger rewrites a cluster of near-duplicate memories into one statement.
// /mem tidy uses it; nil means no model is configured and merging is skipped.
type Merger interface {
	Merge(ctx context.Context, contents []string, scope, typ string) (string, bool)
}

// Extractor proposes memory candidates for one finished exchange.
type Extractor interface {
	Candidates(ctx context.Context, userText, reply string) []core.Candidate
}

// App wires one store and one core to a terminal.
type App struct {
	Store Store
	Core  core.Core
	In    io.Reader
	Out   io.Writer
	// Memories is nil when the session runs without memory commands.
	Memories Memories
	// Extractor is nil when nothing should be proposed in the background.
	Extractor Extractor
	// Merger rewrites a near-duplicate cluster for /mem tidy. nil (echo mode)
	// leaves tidy as a report only.
	Merger Merger
	// Compactor keeps the context inside the token budget. nil keeps the old
	// behaviour: replay the newest MaxTurns and drop the rest.
	Compactor *compact.Compactor
	// MaxTurns bounds how many past turns are replayed when there is no
	// compactor, and is the last-resort window when a summary cannot be stored.
	MaxTurns int
	// Model and Endpoint are shown in the banner and in failure hints. Both are
	// empty when the core does not call a model (echo).
	Model    string
	Endpoint string

	// DBRunner is the database-backed runner for exec_task. It is nil when
	// tools are not wired (echo mode).
	DBRunner interface {
		SetContext(sessionID, turnID string)
	}

	// lines is the session's line source while Chat is running. The dispatch
	// prompt draws from it too, so that piped input reaches both in order.
	lines <-chan string

	// sessionID is the session Chat is running in, so a slash command such as
	// /compact can act on the same conversation.
	sessionID string

	// lastCandidates is the list /memo printed, so /adopt <n> means the row the
	// user just read.
	lastCandidates []core.Item
}

// maxTurns resolves the replay window.
func (a *App) maxTurns() int {
	if a.MaxTurns > 0 {
		return a.MaxTurns
	}
	return DefaultMaxTurns
}

// SessionID returns the session the chat loop is running in. It is empty before
// Chat starts, so callers that need it (the search_turns default) read it lazily
// through this getter rather than capturing the value up front.
func (a *App) SessionID() string { return a.sessionID }

// Turn is the exported wrapper around turn, so another transport (the TUI) can
// run one exchange through the same wiring: user turn written, context and
// summary assembled, core run, assistant turn persisted, memory extracted.
func (a *App) Turn(ctx context.Context, sessionID, text string) error {
	return a.turn(ctx, sessionID, text)
}

// Command is the exported wrapper around command, so another transport can run
// one slash command against the same session and the same App.Out.
func (a *App) Command(ctx context.Context, line string) { a.command(ctx, line) }

// OpenSession is the exported wrapper around openSession, plus the bookkeeping
// the rest of App reads. Turn takes a session ID explicitly, but /compact and
// the search_turns default resolve the current session, so a transport that
// opens its own session (the TUI) has to come through here: otherwise its slash
// commands would act on no session at all.
func (a *App) OpenSession(ctx context.Context, opts ChatOptions) (store.Session, bool, error) {
	session, resumed, err := a.openSession(ctx, opts)
	if err != nil {
		return session, resumed, err
	}
	a.sessionID = session.ID
	return session, resumed, nil
}

// Doctor checks connectivity and whether the schema has been applied.
func (a *App) Doctor(ctx context.Context) error {
	cfg := a.Store.Config()
	fmt.Fprintf(a.Out, "地址: %s (ns=%s db=%s)\n", cfg.Endpoint, cfg.Namespace, cfg.Database)

	if err := a.Store.Health(ctx); err != nil {
		return fmt.Errorf("数据库未连通: %w", err)
	}
	fmt.Fprintln(a.Out, "连通性: OK")

	if version, err := a.Store.Version(ctx); err == nil {
		fmt.Fprintf(a.Out, "服务端版本: %s\n", version)
	}

	status, err := a.Store.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		if len(status.MissingTables) > 0 {
			fmt.Fprintf(a.Out, "缺少表: %s\n", strings.Join(status.MissingTables, ", "))
		}
		if len(status.MissingAnalyzers) > 0 {
			fmt.Fprintf(a.Out, "缺少 analyzer: %s\n", strings.Join(status.MissingAnalyzers, ", "))
		}
		if len(status.MissingIndexes) > 0 {
			fmt.Fprintf(a.Out, "缺少索引: %s\n", strings.Join(status.MissingIndexes, ", "))
		}
		if len(status.MissingFields) > 0 {
			fmt.Fprintf(a.Out, "缺少字段: %s\n", strings.Join(status.MissingFields, ", "))
		}
		fmt.Fprintln(a.Out, "schema: 未应用")
		return ErrSchemaMissing
	}

	fmt.Fprintln(a.Out, "schema: 已应用")
	return nil
}

// ChatOptions controls how a chat session starts.
type ChatOptions struct {
	Resume bool
	New    bool
}

// Chat runs the interactive loop until EOF or /exit.
func (a *App) Chat(ctx context.Context, opts ChatOptions) error {
	if opts.Resume && opts.New {
		return errors.New("--resume 和 --new 只能选一个")
	}

	session, resumed, err := a.openSession(ctx, opts)
	if err != nil {
		return err
	}
	a.sessionID = session.ID

	if resumed {
		turns, err := a.Store.Turns(ctx, session.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "续会话 %s，已存 %d 轮，最近几条：\n", session.ID, len(turns))
		for _, turn := range tail(turns, 6) {
			fmt.Fprintf(a.Out, "%s: %s%s\n", roleLabel(turn.Role), ellipsis(turn.Content, 200), interruptedMark(turn))
		}
		a.printSummaryBanner(ctx)
	} else {
		fmt.Fprintf(a.Out, "新会话 %s\n", session.ID)
	}
	if a.Model != "" {
		fmt.Fprintf(a.Out, "模型: %s @ %s\n", a.Model, a.Endpoint)
	}
	fmt.Fprintln(a.Out, "输入内容回车发送，/exit 退出")
	if a.Memories != nil {
		fmt.Fprintln(a.Out, memoryUsage)
	}

	// Reading happens on its own goroutine so the prompt can also react to
	// Ctrl-C: a bare scanner.Scan blocks inside the read syscall, which is why
	// interrupting at the prompt used to look like a hung process.
	lines, readErr := a.readLines(ctx)
	a.lines = lines

	for {
		fmt.Fprint(a.Out, "你> ")
		select {
		case <-ctx.Done():
			fmt.Fprintln(a.Out)
			a.interruptedHint()
			return ErrInterrupted

		case line, ok := <-lines:
			if !ok {
				fmt.Fprintln(a.Out)
				if err := <-readErr; err != nil {
					return fmt.Errorf("读取输入失败: %w", err)
				}
				return nil
			}

			line = strings.TrimSpace(line)
			switch line {
			case "":
				continue
			case "/exit", "/quit":
				return nil
			}
			if strings.HasPrefix(line, "/") {
				a.command(ctx, line)
				continue
			}

			if err := a.turn(ctx, session.ID, line); err != nil {
				fmt.Fprintf(a.Out, "出错: %v\n", err)
				a.reachabilityHint(err)
			}
			if ctx.Err() != nil {
				// The interrupt cancelled the whole session context, so no further
				// turn can run; the partial reply is already stored. Leave with a
				// non-zero code and say how to continue.
				a.interruptedHint()
				return ErrInterrupted
			}
		}
	}
}

// interruptedHint tells the user what happened to the half-saved reply and how
// to pick the conversation up again.
func (a *App) interruptedHint() {
	fmt.Fprintln(a.Out, "已中断，退出。半截回复按中断态存下了；用 --resume 续这次会话。")
}

// reachabilityHint names the endpoint when a failure already mentions it, which
// is what a stopped gateway looks like. The raw error is worth keeping, but on
// its own it reads like a bug in the program.
func (a *App) reachabilityHint(err error) {
	if a.Endpoint == "" || !strings.Contains(err.Error(), a.Endpoint) {
		return
	}
	fmt.Fprintf(a.Out, "提示: 模型网关 %s 连不上，先确认它在跑（SILPHIUM_BASE_URL）。\n", a.Endpoint)
}

// readLines feeds input lines into a channel. The goroutine outlives a
// cancellation only until stdin closes: there is no portable way to interrupt a
// blocking read, and the process is exiting anyway.
func (a *App) readLines(ctx context.Context) (<-chan string, <-chan error) {
	lines := make(chan string)
	errs := make(chan error, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(a.In)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
		errs <- scanner.Err()
	}()
	return lines, errs
}

func (a *App) openSession(ctx context.Context, opts ChatOptions) (store.Session, bool, error) {
	if opts.Resume {
		session, err := a.Store.LatestSession(ctx)
		if errors.Is(err, store.ErrNoSession) {
			session, err = a.Store.CreateSession(ctx, "")
			return session, false, err
		}
		return session, err == nil, err
	}
	session, err := a.Store.CreateSession(ctx, "")
	return session, false, err
}

// turn writes the user turn, streams the core reply, and writes it back.
//
// The reply is persisted whatever the terminal state was, as long as the core
// produced text: the user already saw those bytes, so dropping them would make
// the stored history disagree with the screen and poison the next prompt. A run
// that did not reach run.end(done) is stored with interrupted set, which keeps
// it out of history assembly.
func (a *App) turn(ctx context.Context, sessionID, text string) error {
	userTurn, err := a.Store.AppendTurn(ctx, sessionID, "user", text, false)
	if err != nil {
		return err
	}

	history, digest, err := a.context(ctx, sessionID, userTurn.ID)
	if err != nil {
		return err
	}

	in := core.Input{
		SessionID: sessionID,
		Text:      text,
		History:   messages(history),
		Summary:   digest,
	}
	// Update the DBRunner context so task_run references this turn.
	if a.DBRunner != nil {
		a.DBRunner.SetContext(sessionID, userTurn.ID)
	}
	events, err := a.Core.Run(ctx, in)
	if err != nil {
		return err
	}

	var reply strings.Builder
	summary := a.collect(ctx, events, &reply)
	fmt.Fprintln(a.Out)

	// Persist on a context that outlives Ctrl-C: this write exists precisely
	// because the run died, so it must not die with the same cancellation.
	saveCtx := context.WithoutCancel(ctx)
	if reply.Len() > 0 {
		interrupted := summary.outcome != outcomeDone
		assistant, err := a.Store.AppendTurn(saveCtx, sessionID, "assistant", reply.String(), interrupted)
		if err != nil {
			return fmt.Errorf("保存回复失败: %w", err)
		}
		if !interrupted {
			// Only a complete answer is worth mining: a half reply does not say
			// what the model meant to say.
			a.extractInBackground(ctx, text, reply.String(), assistant.ID)
		}
		if interrupted {
			fmt.Fprintf(a.Out, "%s：%s。半截回复已存为中断态，不进下一轮上下文。\n",
				summary.label(), summary.reason)
		}
		return nil
	}
	return summary.err()
}

// runOutcome is how one run ended, decided from the event stream alone.
type runOutcome int

const (
	outcomeDone    runOutcome = iota // run.end(done) arrived
	outcomeFailed                    // an error event, or run.end(failed)
	outcomeAborted                   // cancelled, or the stream closed without run.end
)

type runSummary struct {
	outcome runOutcome
	reason  string // short, user facing; empty for a clean run
}

func (s runSummary) label() string {
	switch s.outcome {
	case outcomeDone:
		return "正常结束"
	case outcomeFailed:
		return "运行失败"
	default:
		return "已中断"
	}
}

func (s runSummary) err() error {
	if s.outcome == outcomeDone {
		return errors.New("core 没有返回任何内容")
	}
	return fmt.Errorf("%s：%s", s.label(), s.reason)
}

// collect drains one run and decides its terminal state, streaming text as it
// arrives. Only an explicit run.end(done) counts as a complete run: a channel
// that closes early is a failure, not a short but valid answer, so a half reply
// can never be mistaken for a whole one.
func (a *App) collect(ctx context.Context, events <-chan core.Event, reply *strings.Builder) runSummary {
	var (
		sawEnd   bool
		endState core.RunState
		failed   bool
		code     string
		message  string
		stopped  bool
	)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return summarize(sawEnd, endState, failed, code, message)
			}
			switch ev.Type {
			case core.EventTextDelta:
				reply.WriteString(ev.Text)
				fmt.Fprint(a.Out, ev.Text)
			case core.EventToolCall:
				// Tools other than exec_task (recall_memory today) are otherwise
				// invisible: the model reads their result and answers, so the
				// terminal shows nothing about what it looked up. One dim line
				// per call keeps that auditable without narrating the output.
				var call struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}
				if json.Unmarshal(ev.Payload, &call) == nil && call.Name != "" && call.Name != "exec_task" {
					fmt.Fprintf(a.Out, "\n\033[2m[工具 %s %s]\033[0m\n", call.Name, call.Arguments)
				}
			case core.EventToolResult:
				var result struct {
					Name string `json:"name"`
					OK   bool   `json:"ok"`
				}
				if json.Unmarshal(ev.Payload, &result) == nil && result.Name != "" && result.Name != "exec_task" {
					if !result.OK {
						fmt.Fprint(a.Out, "\033[2m[工具返回失败]\033[0m\n")
					}
				}
			case core.EventPinnedSkipped:
				// Never silent: a pinned convention that the budget could not
				// fit is not in force this turn, and only a human can decide
				// what to unpin.
				var skipped struct {
					Items []struct {
						ID      string `json:"id"`
						Content string `json:"content"`
					} `json:"items"`
				}
				if json.Unmarshal(ev.Payload, &skipped) != nil || len(skipped.Items) == 0 {
					break
				}
				fmt.Fprintf(a.Out, "\n以下 pinned 记忆因预算（%d 字符）未注入：\n", core.PinnedBudget())
				for _, item := range skipped.Items {
					fmt.Fprintf(a.Out, "  [%s] %s\n", item.ID, item.Content)
				}
				fmt.Fprintln(a.Out, "用 /mem unpin <id> 解除某条常驻，或用 /mem edit <id> 缩短正文。")
			case core.EventError:
				failed = true
				code, message = ev.Code, ev.Message
				// Not printed here: the run's terminal line is the single place
				// that reports why it stopped, so the reason never shows twice.
			case core.EventRunEnd:
				sawEnd, endState = true, ev.State
				if ev.State != core.RunDone {
					code, message = ev.Code, ev.Message
				}
			}
		case <-ctx.Done():
			// The caller gave up on this run; stop reading so the partial reply
			// can still be written before the process exits.
			stopped = true
		}
		if stopped {
			return runSummary{outcome: outcomeAborted, reason: "收到中断信号"}
		}
	}
}

// summarize turns what the stream delivered into a terminal state.
func summarize(sawEnd bool, endState core.RunState, failed bool, code, message string) runSummary {
	if !sawEnd {
		if failed {
			return runSummary{outcome: outcomeFailed, reason: detail(code, message, "core 报错后关闭了流")}
		}
		return runSummary{outcome: outcomeAborted, reason: "流提前关闭，没有收到 run.end"}
	}
	switch {
	case failed:
		return runSummary{outcome: outcomeFailed, reason: detail(code, message, "core 返回了错误事件")}
	case endState == core.RunDone:
		return runSummary{outcome: outcomeDone}
	case endState == core.RunFailed:
		return runSummary{outcome: outcomeFailed, reason: detail(code, message, "run.end 报告 failed")}
	case endState == core.RunAborted:
		return runSummary{outcome: outcomeAborted, reason: detail(code, message, "run.end 报告 aborted")}
	default:
		return runSummary{outcome: outcomeFailed, reason: "run.end 状态异常: " + string(endState)}
	}
}

// detail prefers the core's own code and message over a generic fallback.
func detail(code, message, fallback string) string {
	switch {
	case code == "" && message == "":
		return fallback
	case message == "":
		return code
	case code == "":
		return message
	default:
		return code + ": " + message
	}
}

func messages(turns []store.Turn) []core.Message {
	out := make([]core.Message, 0, len(turns))
	for _, turn := range turns {
		out = append(out, core.Message{Role: turn.Role, Content: turn.Content})
	}
	return out
}

// withoutTurn returns turns without the one whose id matches.
func withoutTurn(turns []store.Turn, id string) []store.Turn {
	if id == "" {
		return turns
	}
	out := turns[:0]
	for _, turn := range turns {
		if turn.ID != id {
			out = append(out, turn)
		}
	}
	return out
}

func tail(turns []store.Turn, n int) []store.Turn {
	if len(turns) <= n {
		return turns
	}
	return turns[len(turns)-n:]
}

func roleLabel(role string) string {
	switch role {
	case "user":
		return "你"
	case "assistant":
		return "silphium"
	default:
		return role
	}
}

// interruptedMark flags an audit row in the resume banner, so a half reply never
// reads as a real answer.
func interruptedMark(turn store.Turn) string {
	if turn.Interrupted {
		return "（中断，未进上下文）"
	}
	return ""
}

func ellipsis(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n]) + "…"
}
