// Command silphium is the single binary: chat and doctor for now.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/extract"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/tools"
	"github.com/eomecon/silphium/internal/transport/cli"
	"github.com/eomecon/silphium/internal/transport/tui"

	tea "charm.land/bubbletea/v2"
)

// version is stamped at release time with
// -ldflags "-X main.version=<tag without v>". A release workflow refuses to
// publish when the tag and this value disagree, so the binary and the download
// URL never drift apart.
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		// Ctrl-C is not a failure of the program: the terminal already explained
		// it, so only the exit code carries it.
		if errors.Is(err, cli.ErrInterrupted) {
			os.Exit(130)
		}
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return errors.New("缺少子命令")
	}

	switch args[0] {
	case "doctor":
		return runDoctor(args[1:])
	case "chat":
		return runChat(args[1:])
	case "tui":
		return runTUI(args[1:])
	case "version", "-v", "--version":
		fmt.Println(version)
		return nil
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("未知子命令 %q", args[0])
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `silphium 用法:

  silphium doctor   检查数据库连通性与 schema 是否已应用
  silphium chat     交互式对话
  silphium tui      交互式对话（inline 终端界面，与 chat 共用同一套会话与记忆）
  silphium version  打印版本

tui 参数:
  --resume   续最近一个会话
  --new      开新会话（默认）
  --yes      跳过派发确认，exec_task 直接执行
  --max-turns   回放到上下文的最近轮数，默认 20
  （数据库参数同下）

chat 参数:
  --resume   续最近一个会话
  --new      开新会话（默认）
  --echo     不调用模型，把输入原样回显（排查用，不花钱）
  --echo-delay  每块之间的延迟（如 20ms），仅配合 --echo
  --yes      跳过派发确认，exec_task 直接执行
  --max-turns   回放到上下文的最近轮数，默认 20（也可用 SILPHIUM_MAX_TURNS）

模型参数（chat 默认走模型，读环境变量）:
  SILPHIUM_BASE_URL  默认 http://127.0.0.1:10178/v1
  SILPHIUM_MODEL     默认 xylem-auto-1.1
  SILPHIUM_API_KEY   可选，设置后加 Authorization: Bearer
  SILPHIUM_TIMEOUT   请求超时，默认 120s
  SILPHIUM_EXTRACT_MODEL  抽取记忆与写摘要用的小模型，默认 deepseek-v4.1-flash
  SILPHIUM_CONTEXT_BUDGET 历史 token 预算，默认 8000；超了就压缩
  SILPHIUM_EXEC_ROOT  exec_task 可操作的目录范围，默认当前目录

chat 内的斜杠命令:
  /memo              列出记忆候选
  /adopt <n>         把第 n 条候选入册
  /drop <n>          作废第 n 条候选
  /mem               列出已入册的记忆
  /mem --search <词> 全文检索已入册的记忆
  /mem show <id>     看一条记忆的详情（出处、使用次数、时间区间）
  /mem edit <id> <正文>  改写一条已入册的记忆
  /mem merge <id> ... <正文>  手工合并若干条
  /mem forget <id>   软删（可 /mem restore 恢复）
  /mem pin <id>      设为常驻，每轮注入
  /mem stale-suggest 列出长期没被召回过的记忆（只列不删）
  /mem tidy [--apply] 合并近义条目；默认 dry-run，--apply 才写库
  /compact [指令]    立刻压缩一次上下文；指令作为摘要焦点，写入摘要条目
  /history [n]       列出当前会话最近 n 轮原文（默认 10），标注哪些区间已被摘要覆盖

数据库参数（doctor 与 chat 都接受）:
  --endpoint  SurrealDB 地址，默认 ws://127.0.0.1:8000
  --user      用户名，默认 root
  --pass      密码，默认 root
  --ns        namespace，默认 silphium
  --db        database，默认 main

也可以用环境变量 SILPHIUM_ENDPOINT / SILPHIUM_USER / SILPHIUM_PASS /
SILPHIUM_NAMESPACE / SILPHIUM_DATABASE 覆盖默认值。
`)
}

// dbFlags holds the connection flags shared by every subcommand.
type dbFlags struct {
	endpoint  string
	username  string
	password  string
	namespace string
	database  string
}

func registerDBFlags(fs *flag.FlagSet) *dbFlags {
	d := &dbFlags{}
	fs.StringVar(&d.endpoint, "endpoint", envOr("SILPHIUM_ENDPOINT", "ws://127.0.0.1:8000"), "SurrealDB 地址")
	fs.StringVar(&d.username, "user", envOr("SILPHIUM_USER", "root"), "数据库用户名")
	fs.StringVar(&d.password, "pass", envOr("SILPHIUM_PASS", "root"), "数据库密码")
	fs.StringVar(&d.namespace, "ns", envOr("SILPHIUM_NAMESPACE", "silphium"), "namespace")
	fs.StringVar(&d.database, "db", envOr("SILPHIUM_DATABASE", "main"), "database")
	return d
}

func (d *dbFlags) config() store.Config {
	return store.Config{
		Endpoint:  d.endpoint,
		Username:  d.username,
		Password:  d.password,
		Namespace: d.namespace,
		Database:  d.database,
	}
}

func runDoctor(args []string) error {
	fs := newFlagSet("doctor")
	db := registerDBFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	app := &cli.App{Store: s, In: os.Stdin, Out: os.Stdout}
	return app.Doctor(ctx)
}

func runChat(args []string) error {
	fs := newFlagSet("chat")
	db := registerDBFlags(fs)
	resume := fs.Bool("resume", false, "续最近一个会话")
	fresh := fs.Bool("new", false, "开一个新会话（默认行为）")
	echoOnly := fs.Bool("echo", false, "不调用模型，把输入原样回显（排查用，不花钱）")
	echoDelay := fs.Duration("echo-delay", 0, "echo core 每块之间的延迟，仅配合 --echo")
	yes := fs.Bool("yes", false, "跳过派发确认，直接执行任务")

	maxTurnsDefault, err := maxTurnsFromEnv()
	if err != nil {
		return err
	}
	maxTurns := fs.Int("max-turns", maxTurnsDefault, "回放到上下文的最近轮数（默认 20，也可用 SILPHIUM_MAX_TURNS）")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *maxTurns <= 0 {
		return errors.New("--max-turns 必须是正整数")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	status, err := s.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		return cli.ErrSchemaMissing
	}

	memories := memory.New(s)

	app := &cli.App{Store: s, In: os.Stdin, Out: os.Stdout, MaxTurns: *maxTurns, Memories: memories}
	if *echoOnly {
		echo := core.NewEcho()
		echo.Delay = *echoDelay
		app.Core = echo
	} else {
		// The user approves one dispatch unless --yes is set; the runner
		// itself always executes the whole task without asking.
		var approve func(context.Context, tools.Approval) (tools.Decision, error)
		if !*yes {
			approve = app.DispatchPrompt()
		}
		if _, err := wireModel(app, s, memories, approve, *maxTurns); err != nil {
			return err
		}
	}

	return app.Chat(ctx, cli.ChatOptions{Resume: *resume, New: *fresh})
}

// runTUI starts the inline terminal UI. It is the same session, the same core
// and the same wiring as chat; only the interface differs, which is why the
// model wiring is built by the shared wireModel.
func runTUI(args []string) error {
	fs := newFlagSet("tui")
	db := registerDBFlags(fs)
	resume := fs.Bool("resume", false, "续最近一个会话")
	fresh := fs.Bool("new", false, "开一个新会话（默认行为）")
	yes := fs.Bool("yes", false, "跳过派发确认，直接执行任务")

	maxTurnsDefault, err := maxTurnsFromEnv()
	if err != nil {
		return err
	}
	maxTurns := fs.Int("max-turns", maxTurnsDefault, "回放到上下文的最近轮数（默认 20，也可用 SILPHIUM_MAX_TURNS）")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *maxTurns <= 0 {
		return errors.New("--max-turns 必须是正整数")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	status, err := s.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		return cli.ErrSchemaMissing
	}

	memories := memory.New(s)

	// The writer stands in for the terminal: cli.App writes to it, and it
	// merges deltas into messages for the program.
	w := tui.NewWriter()
	app := &cli.App{Store: s, In: os.Stdin, Out: w, MaxTurns: *maxTurns, Memories: memories}
	session, resumed, err := app.OpenSession(ctx, cli.ChatOptions{Resume: *resume, New: *fresh})
	if err != nil {
		return err
	}

	model := tui.New(tui.Options{App: app, Writer: w, Session: session.ID})
	var approve func(context.Context, tools.Approval) (tools.Decision, error)
	if !*yes {
		approve = model.Approver()
	}
	cfg, err := wireModel(app, s, memories, approve, *maxTurns)
	if err != nil {
		return err
	}
	model.SetHeader(cfg.Model, app.Compactor.TokenBudget())

	// The banner goes straight to stdout: the program has not drawn yet, so
	// this is exactly where the first line of scrollback belongs.
	if resumed {
		fmt.Fprintf(os.Stdout, "续会话 %s，已存 %d 轮\n", session.ID, turnCount(ctx, s, session.ID))
	} else {
		fmt.Fprintf(os.Stdout, "新会话 %s\n", session.ID)
	}
	fmt.Fprintf(os.Stdout, "模型 %s @ %s · Enter 发送 · Ctrl+J 换行 · Ctrl+C 中断/退出 · /exit 退出\n\n", cfg.Model, cfg.BaseURL)

	// No AltScreen: this is what keeps finished turns in the terminal's own
	// scrollback instead of a screen the program has to paint and scroll.
	program := tea.NewProgram(model, tea.WithInput(os.Stdin), tea.WithOutput(os.Stdout), tea.WithContext(ctx))
	w.Attach(program.Send)
	model.Attach(program.Send)

	_, err = program.Run()
	w.Close()
	return err
}

// turnCount is the resume banner's number; a failed read prints zero rather
// than stopping the program over a label.
func turnCount(ctx context.Context, s *store.Store, sessionID string) int {
	turns, err := s.Turns(ctx, sessionID)
	if err != nil {
		return 0
	}
	return len(turns)
}

// wireModel attaches the model-backed half of a session to app: the core, the
// tool registry, memory extraction, and compaction.
//
// chat and tui share it so the two transports cannot drift apart in what a turn
// means. Only the approval callback and App.Out differ between them: the
// callback arrives from the caller because the TUI's version is a round trip
// through its own program.
func wireModel(app *cli.App, s *store.Store, memories *memory.Memory, approve func(context.Context, tools.Approval) (tools.Decision, error), maxTurns int) (llm.Config, error) {
	cfg, err := llm.FromEnv()
	if err != nil {
		return cfg, err
	}
	client := llm.NewOpenAI(cfg)
	chatCore := core.NewChat(client)
	chatCore.Memory = memories

	runner := tools.NewHeronRunner(cfg.BaseURL, cfg.APIKey, cfg.Model)
	// Wrap with DatabaseRunner to write task_run + run_event.
	// The sessionID and turnID are set per-turn in the transport loop.
	dbRunner := tools.NewDatabaseRunner(runner, s, "", "", cli.ToolEventPrinter(app.Out))
	registry := tools.NewRegistry(tools.RegistryConfig{
		Runner:   dbRunner,
		ExecRoot: envOr("SILPHIUM_EXEC_ROOT", ""),
		Approve:  approve,
		OnReject: dbRunner.Reject,
		Memory:   memories,
		// search_turns reads the raw turns; the store is the history and
		// the current session is resolved lazily as the loop advances.
		Turns:   s,
		Session: app.SessionID,
	})
	chatCore.Tools = registry

	app.Core = chatCore
	// One small model instance serves all three memory jobs: per-turn
	// extraction, /mem tidy rewrites, and exec_task conclusions.
	extractor := extract.New(client, envOr(extractEnvModel, extract.DefaultModel))
	app.Extractor = extractor
	app.Merger = extractor

	// Context compaction. The summarizer is the same small model, the
	// retry is the model that just answered, and the last-resort window is
	// whatever --max-turns says.
	budget, err := contextBudgetFromEnv()
	if err != nil {
		return cfg, err
	}
	compactor := &compact.Compactor{
		Store:         cli.SummaryStore(s),
		Summarizer:    compact.NewWriter(client, envOr(extractEnvModel, extract.DefaultModel)),
		Model:         envOr(extractEnvModel, extract.DefaultModel),
		MainModel:     cfg.Model,
		Budget:        budget,
		FallbackTurns: maxTurns,
		Extractor:     extractor,
		OnPreCompress: preCompressSink(memories),
	}
	if os.Getenv("SILPHIUM_COMPACT_DEBUG") != "" {
		compactor.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
	}
	app.Compactor = compactor
	// Only for the banner and for the hint printed when the gateway is down.
	app.Model, app.Endpoint = cfg.Model, cfg.BaseURL
	// Store the dbRunner so the transport can update sessionID/turnID per turn.
	app.DBRunner = dbRunner

	// A finished exec_task is distilled into one memory candidate, off the
	// tool's critical path: the conclusion costs a model call, and the tool
	// result must not wait for it.
	dbRunner.OnTaskDone = conclusionSink(extractor, memories)
	return cfg, nil
}

// conclusionTimeout bounds one background distillation. Same scale as turn
// extraction: a small model, one short answer.
const conclusionTimeout = 90 * time.Second

// conclusionSink turns a finished exec_task into at most one memory candidate.
//
// It runs on the runner's goroutine, after the task_run row is final, so the
// tool result the model sees is not delayed by it. Provenance is the task run
// itself plus the turn that dispatched it: "which run did this" is the question
// a reader has about a conclusion, not "which conversation".
//
// Nothing is printed in either direction. A failed write costs nothing the user
// asked for, and a line appearing mid-answer would look like part of the reply.
func conclusionSink(ext *extract.Extractor, memories *memory.Memory) func(context.Context, store.TaskRun, tools.Result) {
	return func(ctx context.Context, run store.TaskRun, result tools.Result) {
		if ext == nil || memories == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), conclusionTimeout)
		defer cancel()

		// The end of the run is where its conclusion is: the runner's own
		// summary first, then the last command's output.
		output := strings.TrimSpace(strings.Join([]string{result.Message, result.LastOutput}, "\n"))
		if output == "" {
			output = result.Output
		}
		for _, candidate := range ext.Conclusion(ctx, run.Instruction, run.Status, output) {
			candidate.SourceTurn = run.TurnID
			candidate.SourceTask = run.ID
			if _, err := memories.Propose(ctx, candidate); err != nil {
				continue // one bad candidate must not stop the rest
			}
		}
	}
}

// extractEnvModel overrides the small model used for memory extraction.
const extractEnvModel = "SILPHIUM_EXTRACT_MODEL"

// preCompressSink proposes the candidates extracted just before a segment is
// folded into the summary. Each one enters the candidate pool exactly like a
// per-turn extraction — a human still has to /adopt it — but it is captured
// while the raw turns are still the source of truth, not after they are gone.
//
// Silent in every direction: a proposal failure costs nothing the user asked for
// and must not interrupt compaction.
func preCompressSink(memories *memory.Memory) func(context.Context, []core.Candidate) {
	return func(ctx context.Context, candidates []core.Candidate) {
		if memories == nil || len(candidates) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), conclusionTimeout)
		defer cancel()
		for _, candidate := range candidates {
			_, _ = memories.Propose(ctx, candidate)
		}
	}
}

// maxTurnsFromEnv reads the replay-window default. A typo here would silently
// shrink the context, so it is an error instead of a fallback.
func maxTurnsFromEnv() (int, error) {
	raw := envOr("SILPHIUM_MAX_TURNS", strconv.Itoa(cli.DefaultMaxTurns))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("SILPHIUM_MAX_TURNS=%q 必须是正整数", raw)
	}
	return n, nil
}

// contextBudgetFromEnv reads the history token budget for compaction. Same rule
// as maxTurnsFromEnv: a typo must fail loudly, because a silently tiny budget
// would compact on every turn.
func contextBudgetFromEnv() (int, error) {
	raw := envOr("SILPHIUM_CONTEXT_BUDGET", strconv.Itoa(compact.DefaultBudget))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("SILPHIUM_CONTEXT_BUDGET=%q 必须是正整数", raw)
	}
	return n, nil
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "用法: silphium %s [参数]\n\n参数:\n", name)
		fs.PrintDefaults()
	}
	return fs
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
