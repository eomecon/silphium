// Command silphium is the single binary: chat and doctor for now.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/debuglog"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/extract"
	"github.com/eomecon/silphium/internal/kb"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/tools"
	"github.com/eomecon/silphium/internal/transport/cli"
	"github.com/eomecon/silphium/internal/transport/tui"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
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
		_, _ = fmt.Fprintf(os.Stderr, "错误: %v\n", err)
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
	case "sessions":
		return runSessions(args[1:])
	case "prune":
		return runPrune(args[1:])
	case "update":
		return runUpdate(args[1:])
	case "db":
		return runDB(args[1:])
	case "skill", "skills":
		return runSkill(args[1:])
	case "ops":
		return runOps(args[1:])
	case "access":
		return runAccess(args[1:])
	case "cmdb":
		return runCMDB(args[1:])
	case "repo":
		return runRepo(args[1:])
	case "tool", "tools":
		return runTool(args[1:])
	case "mcp":
		return runMCP(args[1:])
	case "kb":
		return runKB(args[1:])
	case "gateway":
		return runGateway(args[1:])
	case "setup":
		return runSetup(args[1:])
	case "login":
		return runLogin(args[1:])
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
	_, _ = fmt.Fprint(os.Stderr, `silphium 用法:

  silphium doctor   检查数据库连通性与 schema 是否已应用
  silphium chat     交互式对话：真终端进 TUI，管道或重定向走行模式
  silphium sessions 列出会话（按最后活动倒序）
  silphium prune    释放长期没用过的会话（默认 dry-run）
  silphium update   换二进制并迁移 schema（一条命令完成升级）
  silphium db       管理 SurrealDB（start/stop/status/restart/reload/schema）
  silphium skill    管理 Agent 技能并为 Bot 绑定技能（list/show/install/remove/bind/unbind）
  silphium ops      运维编排（capability/profile/playbook/run/gate/evidence/event）
  silphium access   访问代理（SSH target/account/grant/exec/session/recording）
  silphium cmdb     配置项台账（ci/rel/link/search/neighbors/context/events/seed/export；MCP 用 silphium mcp cmdb）
  silphium repo     仓库地图与符号查询（map/outline/symbols，只读）
  silphium tool     内置工具（list/ocr/db/help）
  silphium mcp      内置 MCP 服务（kb：知识库；ops：运维编排摘要信封；access：访问代理；cmdb：配置项台账只读查询；repo：仓库地图只读；db：按 CMDB database CI 查询）
  silphium kb       知识库维护（maintain：盘点统计/陈旧/冲突/近义聚类，默认 dry-run）
  silphium gateway  管理 API 网关（start/stop/status/restart/reload/providers/tokens，start/restart 可带 --host/--port）
  silphium setup    新机器一键初始化（配置 + surreal + DB + schema + 网关 + agent 配置）
  silphium login    通过 device_code 登录远程 Gateway 并自动保存下发的 token
  silphium version  打印版本

skill 参数:
  list | show <key> | install <来源> [--key <key>] [--path <子目录>] [--force]
  remove <key> [--force] | bind <bot> <skill> | unbind <bot> <skill>

ops 参数:
  capability list|show
  profile list|show|set
  playbook list|show|validate|confirm|version|create
  run start|status|list|resume|cancel
  gate decide
  evidence list|show
  event list

access 参数:
  target list|add
  account list|add
  grant list|add
  exec --target <target> -- <argv...>
  sessions | show | events | recording
  approve | reject | cancel | trust <session_key>

tool 参数:
  list [--json]     列出内置工具
  ocr [参数...]     代码审查工具（delegate preview / rule），无需额外配置

sessions 参数:
  --limit    最多显示多少条，默认 20

prune 参数:
  --older-than  最后活动早于这个时长才处理，默认 168h（7 天）；0 关闭
  --apply       真正执行：轮次正文换成占位符，会话标记归档；默认只列出
  --no-export   不导出备份（默认写 var/archive/<session-id>.jsonl.gz）

setup 参数:
  --agent       只配置指定 agent：claude、codex、opencode、qodercn、hermes、dsh、omp（可重复或逗号分隔，默认全部）
  --no-agents   跳过修改 agent 配置
  --gateway-host  Gateway 监听地址写入配置；远程访问用 0.0.0.0（本机 agent 仍连 127.0.0.1）
  --gateway      Gateway 地址；多台电脑共享远程 Gateway 时指定（如 http://192.168.1.10:20188），
                 本机地址则清空远程配置、恢复本地 Gateway；使用远程 Gateway 时不下载
                 SurrealDB、不启动本地 DB 与 Gateway
  --gateway-token  Gateway 共享访问 token（服务端与客户端填同一个值，至少 8 个字符；
                 显式传空字符串可清除）
  --gateway-auth   Gateway 认证模式：device 启用 device_code 登录并要求远程请求带 token；
                 none 关闭（默认）。显式传空字符串等价于 none

login 参数:
  --gateway     Gateway 地址（如 http://192.168.1.10:20188）；默认使用配置里的 gateway.url
  --name        设备名称，显示在服务端 token 列表里（默认主机名）
  --agent       只配置指定 agent（同 setup）
  --no-agents   只保存 token，不修改 agent 配置

gateway 参数:
  start/restart 支持 --host、--port 临时覆盖配置（持久生效请改 config.toml 或 setup --gateway-host）
  providers list | providers set <name> --base-url <url> [--api-key <key>] [--api-type openai|anthropic] [--models m1,m2] | providers remove <name>
                     配置转发厂商；provider/model 显式指定，未知模型不会自动兜底
  tokens list | revoke <id> | rename <id> <name> | bind <id> <provider|->  查看/吊销/改名/绑定默认厂商（device_code token）
  远程共享（device_code 登录）：服务端 silphium setup --gateway-host 0.0.0.0 --gateway-auth device，
  其他机器 silphium setup --gateway http://<主机IP>:20188（自动拉起浏览器验证码流程并下发 token），
  或 silphium login --gateway http://<主机IP>:20188 单独登录
  远程共享（静态 token）：服务端 silphium setup --gateway-host 0.0.0.0 --gateway-token <token>，其他机器
  silphium setup --gateway http://<主机IP>:20188 --gateway-token <token>

update 参数:
  默认：换二进制 → 用新二进制迁 schema → 打印 schema 状态
  --check          只报告当前/最新版本、schema 差什么、将要做的事；不写磁盘
  --binary         只换二进制
  --schema         只迁 schema（用当前二进制里嵌的迁移）
  --repo           发布源: github, gitee, gitcode（默认按出口地区探测）
  --base-url       发布根地址，优先级高于 --repo（或 SILPHIUM_BASE_URL）
  --version        指定版本，如 0.3.0；比当前旧时需配合 --allow-downgrade
  --allow-downgrade 允许降到比当前旧的版本
  --json           输出结构化结果

顺序固定：先换二进制，再迁 schema。新迁移只在新二进制里，旧进程迁不了。
--schema 不需要版本比较，从源码编译的 dev 构建照样能迁 schema。

chat 参数:
  --resume   续最近一个会话
  --session  按 id 或唯一前缀续指定会话（如 session:abc123、abc123、abc）
  --new      开新会话（默认）
  --plain    强制行模式（真终端下也不进 TUI，便于排查）
  --echo     不调用模型，把输入原样回显（排查用，不花钱；走行模式）
  --echo-delay  每块之间的延迟（如 20ms），仅配合 --echo
  --yes      跳过派发确认，exec_task 直接执行
  --max-turns   回放到上下文的最近轮数，默认 20（也可用 SILPHIUM_MAX_TURNS）

界面怎么选：stdin 与 stdout 都是真终端时起 TUI（inline 模式，完成的一轮写进终端
scrollback，Enter 发送，Ctrl+J 换行，Ctrl+C 中断当前一轮、连按两次退出）；任一侧不是
终端（管道、重定向、CI）就走行模式，一行一答，/exit 退出。--plain 强制行模式。

模型参数（chat 默认走模型，读环境变量）:
  SILPHIUM_BASE_URL  默认 http://127.0.0.1:20188/v1（本机 Gateway）
  SILPHIUM_MODEL     模型名；未设置时读 config.toml 的 gateway.default_model，未配置则报错
  SILPHIUM_API_KEY   可选，设置后加 Authorization: Bearer
  SILPHIUM_TIMEOUT   流式空闲超时（连接、等待响应、相邻数据块间隔），默认 120s
  SILPHIUM_EXTRACT_MODEL  抽取记忆与写摘要用的小模型，默认 deepseek-v4.1-flash
  SILPHIUM_CONTEXT_BUDGET 历史 token 预算，默认 8000；超了就压缩
  SILPHIUM_COMPACT_WATERMARK 压缩事件后的安全水位百分比，10–95，默认 60
  SILPHIUM_COMPACT_MODE 压缩模式：event（默认，事件式锁定）或 legacy（回退到渐进式）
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

数据库参数（doctor、chat、update 都接受）:
  --endpoint  SurrealDB 地址，默认 ws://127.0.0.1:20180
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
	fs.StringVar(&d.endpoint, "endpoint", envOr("SILPHIUM_ENDPOINT", "ws://127.0.0.1:20180"), "SurrealDB 地址")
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

// runSessions lists recent sessions with their activity.
func runSessions(args []string) error {
	fs := newFlagSet("sessions")
	db := registerDBFlags(fs)
	limit := fs.Int("limit", 20, "最多显示多少条会话")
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

	sessions, err := s.Sessions(ctx, *limit)
	if err != nil {
		return fmt.Errorf("查询会话列表失败: %w", err)
	}

	cli.PrintSessions(os.Stdout, sessions)
	return nil
}

// runPrune lists or releases sessions nobody has touched for a while. The
// default is a dry run: releasing rewrites text and marks a conversation gone,
// so the destructive form has to be asked for, and it always leaves a backup
// behind unless the user says otherwise.
func runPrune(args []string) error {
	fs := newFlagSet("prune")
	db := registerDBFlags(fs)
	apply := fs.Bool("apply", false, "真正执行：清空正文、标记归档；默认只列出")
	noExport := fs.Bool("no-export", false, "不导出 JSONL 备份（默认导出到 var/archive/）")
	noSummary := fs.Bool("no-summary", false, "不抽归档摘要、不写候选（不调模型）")
	olderThan := fs.Duration("older-than", store.DefaultPruneAfter, "只处理最后活动早于这个时长的会话（如 168h；0 关闭回收）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *olderThan < 0 {
		return errors.New("--older-than 不能是负数（0 表示关闭回收）")
	}
	if *olderThan == 0 {
		_, _ = fmt.Fprintln(os.Stdout, "回收已关闭（--older-than 0）。")
		return nil
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	// The archive summary is one small-model call per released session. It is
	// skipped on a dry run (nothing is released, nothing to summarise) and when
	// --no-summary is given, which is also the way to release without a model.
	var summarizer store.ArchiveSummarizer
	if *apply && !*noSummary {
		summarizer, err = archiveSummarizer(s, memory.New(s, memoryOptionsFromConfigFile()...))
		if err != nil {
			return err
		}
	}

	results, err := s.PruneSessions(ctx, *olderThan, *apply, !*noExport, summarizer)
	if err != nil {
		return err
	}
	cli.PrintPruneResults(os.Stdout, results, *apply)
	return nil
}

// pruneAfterEnv names the switch that decides when startup releases a session.
const pruneAfterEnv = "SILPHIUM_PRUNE_AFTER"

// pruneAfterFromEnv reads how old a session must be before startup releases it.
//
// A value that cannot be parsed is an error rather than a silent fallback: a
// typo would otherwise look exactly like "turned off", and the user would keep
// believing the setting works. "0" is the supported way to disable it.
func pruneAfterFromEnv() (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(pruneAfterEnv))
	if raw == "" {
		return store.DefaultPruneAfter, nil
	}
	after, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s=%q 不是合法的时长（例如 168h、24h；0 表示关闭）: %w", pruneAfterEnv, raw, err)
	}
	if after < 0 {
		return 0, fmt.Errorf("%s=%q 不能是负数（0 表示关闭）", pruneAfterEnv, raw)
	}
	return after, nil
}

// pruneStore is the slice of the store startup needs. An interface here keeps
// the printing and the failure handling testable without a database.
type pruneStore interface {
	PruneSessions(ctx context.Context, olderThan time.Duration, apply, export bool, summarizer store.ArchiveSummarizer) ([]store.PruneResult, error)
}

// autoPrune releases abandoned sessions once, before the conversation starts.
//
// It asks first and only then reports and acts: "正在释放 N 个…" is printed only
// when something is about to happen, and a quiet startup stays quiet — a line on
// every launch saying nothing needs doing is noise. Nothing here can stop the
// chat: a failure is one line, and a session that failed individually is one
// summary line.
func autoPrune(ctx context.Context, s pruneStore, after time.Duration, summarizer store.ArchiveSummarizer, out io.Writer) {
	if after <= 0 {
		return
	}
	preview, err := s.PruneSessions(ctx, after, false, false, nil)
	if err != nil {
		_, _ = fmt.Fprintf(out, "自动回收失败：%v（对话照常开始）\n", err)
		return
	}
	if len(preview) == 0 {
		return
	}
	_, _ = fmt.Fprintf(out, "正在释放 %d 个 %s未使用的会话…\n", len(preview), humanWindow(after))

	results, err := s.PruneSessions(ctx, after, true, true, summarizer)
	if err != nil {
		_, _ = fmt.Fprintf(out, "自动回收失败：%v（对话照常开始）\n", err)
		return
	}

	released, summaries, candidates := 0, 0, 0
	skipped, firstErr := 0, ""
	for _, result := range results {
		if result.Error != "" {
			skipped++
			if firstErr == "" {
				firstErr = result.Error
			}
			continue
		}
		released++
		if result.SummaryLen > 0 {
			summaries++
		}
		candidates += result.Candidates
	}
	_, _ = fmt.Fprintf(out, "已释放 %d 个会话（导出在 %s/，摘要 %d 条，候选 %d 条）\n",
		released, "var/archive", summaries, candidates)
	if skipped > 0 {
		_, _ = fmt.Fprintf(out, "有 %d 个会话没释放：%s\n", skipped, firstErr)
	}
}

// humanWindow spells a duration the way the release line reads it: days for the
// default week, hours or minutes for a shorter window, and the raw duration when
// nothing round fits.
func humanWindow(d time.Duration) string {
	switch {
	case d >= 24*time.Hour && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	case d >= time.Second && d%time.Second == 0:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	default:
		// The line reads "<window>未使用", so any unit here needs a space of its
		// own; a bare duration does not have one.
		return d.String() + " "
	}
}

// archiveSummarizer builds the model half a prune needs. One constructor so the
// startup pass and the manual subcommand cannot drift apart.
func archiveSummarizer(s *store.Store, memories *memory.Memory) (store.ArchiveSummarizer, error) {
	cfg, err := llmFromEnv()
	if err != nil {
		return nil, err
	}
	return archiveSummary{
		extractor: extract.New(llm.NewOpenAI(cfg), envOr(extractEnvModel, extract.DefaultModel)),
		memories:  memories,
	}, nil
}

// archiveSummary joins the two halves a prune needs: the model that condenses a
// session, and the memory layer that keeps what it produced. It exists so the
// store depends on one interface instead of on the model and the memory package
// both.
type archiveSummary struct {
	extractor *extract.Extractor
	memories  *memory.Memory
}

func (a archiveSummary) ArchiveSummary(ctx context.Context, turns []store.Turn) (string, []core.Candidate, error) {
	return a.extractor.ArchiveSummary(ctx, turns)
}

func (a archiveSummary) Propose(ctx context.Context, c core.Candidate) (string, error) {
	return a.memories.Propose(ctx, c)
}

// runChat is the one interactive entry point. Which interface it starts is a
// property of the environment, not a second subcommand: a real terminal gets
// the inline TUI, anything piped or redirected gets the line mode that
// scripts/test-m3-e2e.sh feeds through a fifo.
func runChat(args []string) error {
	fs := newFlagSet("chat")
	db := registerDBFlags(fs)
	resume := fs.Bool("resume", false, "续最近一个会话")
	fresh := fs.Bool("new", false, "开一个新会话（默认行为）")
	sessionRef := fs.String("session", "", "按 id 或唯一前缀续指定会话（如 session:abc123、abc123、abc）")
	plain := fs.Bool("plain", false, "强制行模式（真终端下也不进 TUI，便于排查）")
	echoOnly := fs.Bool("echo", false, "不调用模型，把输入原样回显（排查用，不花钱；走行模式）")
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
	endpointExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "endpoint" {
			endpointExplicit = true
		}
	})
	// One place decides what a valid start looks like: --resume, --new and
	// --session contradict each other, and naming the pair is what tells the
	// user which flag to drop.
	opts := cli.ChatOptions{Resume: *resume, New: *fresh, Session: *sessionRef}
	if err := opts.Validate(); err != nil {
		return err
	}

	// The interface is chosen before anything touches the database: it is a
	// property of the environment, and both --plain and --echo belong to the
	// line mode.
	stdinTTY, stdoutTTY := stdinIsTerminal(), stdoutIsTerminal()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var s *store.Store
	if chatUsesRemoteGateway(endpointExplicit) {
		base, token, _ := remoteGatewayConfig()
		ok, authFailure, reason := probeRemoteDBProxy(ctx, base, token)
		if authFailure {
			return fmt.Errorf("远程 Gateway 数据库代理鉴权失败：%s", reason)
		}
		if !ok {
			_, _ = fmt.Fprintf(os.Stderr, "远程 Gateway 未提供数据库代理（%s），降级为本地会话文件；记忆、上下文压缩与审计暂不可用（升级远程主机上的 silphium Gateway 后可启用）。\n", reason)
			return runRemoteChat(ctx, opts, *maxTurns, *plain, *echoOnly, *echoDelay, *yes, stdinTTY, stdoutTTY)
		}
		remoteCfg := db.config()
		remoteCfg.GatewayURL = base
		remoteCfg.GatewayToken = token
		var err error
		s, err = store.Open(ctx, remoteCfg)
		if err != nil {
			return err
		}
	} else {
		var err error
		s, err = store.Open(ctx, db.config())
		if err != nil {
			return err
		}
	}
	defer func() { _ = s.Close(ctx) }()

	status, err := s.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		// Say what is missing and in which database: a `make schema` that wrote
		// somewhere else is indistinguishable from one that did nothing unless
		// the endpoint/ns/db travel with the failure.
		return cli.NewSchemaMissingError(s.Config(), status)
	}

	memories := memory.New(s, memoryOptionsFromConfigFile()...)

	// Release abandoned sessions before the conversation starts. It runs on the
	// same signal-aware context as the chat: Ctrl-C during it is allowed to cut
	// it short, and a failure is reported as a line rather than as a reason not
	// to start.
	pruneAfter, err := pruneAfterFromEnv()
	if err != nil {
		return err
	}
	var summarizer store.ArchiveSummarizer
	if !*echoOnly {
		if summarizer, err = archiveSummarizer(s, memories); err != nil {
			return err
		}
	}
	autoPrune(ctx, s, pruneAfter, summarizer, os.Stdout)

	if *echoOnly {
		// Echo never calls the model, so it has no use for a live area: it
		// stays the line-mode debugging aid it always was.
		echo := core.NewEcho()
		echo.Delay = *echoDelay
		app := &cli.App{Store: s, In: os.Stdin, Out: os.Stdout, MaxTurns: *maxTurns, Memories: memories, Core: echo}
		return app.Chat(ctx, opts)
	}

	if !*plain && stdinTTY && stdoutTTY {
		return runTUI(ctx, s, memories, opts, *maxTurns, *yes)
	}

	app := &cli.App{Store: s, In: os.Stdin, Out: os.Stdout, MaxTurns: *maxTurns, Memories: memories}
	// The user approves one dispatch unless --yes is set; the runner
	// itself always executes the whole task without asking.
	var approve func(context.Context, tools.Approval) (tools.Decision, error)
	if !*yes {
		approve = app.DispatchPrompt()
	}
	if _, err := wireModel(app, s, memories, approve, *maxTurns); err != nil {
		return err
	}
	if !*plain {
		// Say why the plain interface was chosen: a piped stdin otherwise
		// reads as the TUI having failed to start.
		_, _ = fmt.Fprintf(os.Stdout, "检测到 %s 不是终端，使用行模式（--plain 可强制行模式）。\n", nonTerminalSides(stdinTTY, stdoutTTY))
	}
	return app.Chat(ctx, opts)
}

// nonTerminalSides names the sides that are not a terminal, for the line-mode
// hint. Both are listed when both are redirected.
func nonTerminalSides(stdinTTY, stdoutTTY bool) string {
	sides := make([]string, 0, 2)
	if !stdinTTY {
		sides = append(sides, "stdin")
	}
	if !stdoutTTY {
		sides = append(sides, "stdout")
	}
	return strings.Join(sides, " 和 ")
}

// stdinIsTerminal and stdoutIsTerminal answer with an ioctl, not
// os.ModeCharDevice: /dev/null is a character device too, so `chat < /dev/null`
// would be taken for an interactive terminal and start a TUI nobody can type
// into.
func stdinIsTerminal() bool  { return term.IsTerminal(os.Stdin.Fd()) }
func stdoutIsTerminal() bool { return term.IsTerminal(os.Stdout.Fd()) }

// runTUI is the chat entry's branch for a real terminal. It is the same
// session, the same core and the same wiring as the line mode; only the
// interface differs, which is why the model wiring is built by the shared
// wireModel.
func runTUI(ctx context.Context, s *store.Store, memories *memory.Memory, opts cli.ChatOptions, maxTurns int, yes bool) error {
	app := &cli.App{Store: s, In: os.Stdin, MaxTurns: maxTurns, Memories: memories}
	return runTUIWith(ctx, app, opts, yes, func(app *cli.App, approve func(context.Context, tools.Approval) (tools.Decision, error)) (llm.Config, error) {
		return wireModel(app, s, memories, approve, maxTurns)
	})
}

// runTUIWith runs the interactive terminal over an already configured App and
// a wire callback that attaches that App's model/core. Keeping the callback
// separate is what lets the local SurrealDB path and the remote-Gateway client
// path share one terminal program.
func runTUIWith(ctx context.Context, app *cli.App, opts cli.ChatOptions, yes bool, wire func(*cli.App, func(context.Context, tools.Approval) (tools.Decision, error)) (llm.Config, error)) error {
	// The writer stands in for the terminal: cli.App writes to it, and it
	// merges deltas into messages for the program.
	w := tui.NewWriter()
	app.Out = w
	session, resumed, err := app.OpenSession(ctx, opts)
	if err != nil {
		return err
	}

	model := tui.New(tui.Options{App: app, Writer: w, Session: session.ID, Farewell: app.Farewell})
	var approve func(context.Context, tools.Approval) (tools.Decision, error)
	if !yes {
		approve = model.Approver()
	}
	cfg, err := wire(app, approve)
	if err != nil {
		return err
	}
	budget := 0
	if app.Compactor != nil {
		budget = app.Compactor.TokenBudget()
	}
	model.SetHeader(cfg.Model, budget)

	// The banner goes straight to stdout: the program has not drawn yet, so
	// this is exactly where the first line of scrollback belongs.
	if resumed {
		_, _ = fmt.Fprintf(os.Stdout, "续会话 %s「%s」，已存 %d 轮\n",
			session.ID, cli.DisplayTitle(session.Title), turnCount(ctx, app.Store, session.ID))
	} else {
		_, _ = fmt.Fprintf(os.Stdout, "新会话 %s\n", session.ID)
	}
	_, _ = fmt.Fprintf(os.Stdout, "模型 %s @ %s · Enter 发送 · Ctrl+J 换行 · Ctrl+C 中断/退出 · /exit 退出\n\n", cfg.Model, cfg.BaseURL)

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
func turnCount(ctx context.Context, s cli.Store, sessionID string) int {
	turns, err := s.Turns(ctx, sessionID)
	if err != nil {
		return 0
	}
	return len(turns)
}

// wireModel attaches the model-backed half of a session to app: the core, the
// tool registry, memory extraction, and compaction.
//
// Both interfaces of `silphium chat` (inline TUI, line mode) share it, so the
// interface cannot change what a turn means. Only the approval callback and
// App.Out differ between them: the callback arrives from the caller because the
// TUI's version is a round trip through its own program.
func wireModel(app *cli.App, s *store.Store, memories *memory.Memory, approve func(context.Context, tools.Approval) (tools.Decision, error), maxTurns int) (llm.Config, error) {
	cfg, err := llmFromEnv()
	if err != nil {
		return cfg, err
	}
	client := llm.NewOpenAI(cfg)
	chatCore := core.NewChat(client)
	chatCore.Memory = memories
	app.Observer = debuglog.New(s)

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
	watermark, err := watermarkFromEnv()
	if err != nil {
		return cfg, err
	}
	mode, err := compactModeFromEnv()
	if err != nil {
		return cfg, err
	}
	compactor := &compact.Compactor{
		Store:            cli.SummaryStore(s),
		Summarizer:       compact.NewWriter(client, envOr(extractEnvModel, extract.DefaultModel)),
		Model:            envOr(extractEnvModel, extract.DefaultModel),
		MainModel:        cfg.Model,
		Budget:           budget,
		FallbackTurns:    maxTurns,
		WatermarkPercent: watermark,
		Mode:             mode,
		Extractor:        extractor,
		OnPreCompress:    preCompressSink(memories),
	}
	if os.Getenv("SILPHIUM_COMPACT_DEBUG") != "" {
		compactor.Logf = func(format string, args ...any) {
			_, _ = fmt.Fprintf(os.Stderr, format+"\n", args...)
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
	// A done or failed exec_task binds the memories it carried to an outcome
	// event, so the L4 counter has a terminal signal besides reply citations.
	dbRunner.OnTaskTerminal = func(ctx context.Context, run store.TaskRun) {
		kb.AttributeTaskRun(ctx, s, memories, driver.Actor{SessionID: run.SessionID, TurnID: run.TurnID}, run)
	}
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

// watermarkFromEnv reads SILPHIUM_COMPACT_WATERMARK: 10..95, default 60.
func watermarkFromEnv() (int, error) {
	raw := envOr("SILPHIUM_COMPACT_WATERMARK", strconv.Itoa(compact.DefaultWatermarkPercent))
	n, err := strconv.Atoi(raw)
	if err != nil || n < compact.MinWatermarkPercent || n > compact.MaxWatermarkPercent {
		return 0, fmt.Errorf("SILPHIUM_COMPACT_WATERMARK=%q 只能是 %d–%d 的整数", raw, compact.MinWatermarkPercent, compact.MaxWatermarkPercent)
	}
	return n, nil
}

// compactModeFromEnv reads SILPHIUM_COMPACT_MODE: event (default) or legacy,
// the rollback switch.
func compactModeFromEnv() (string, error) {
	raw := envOr("SILPHIUM_COMPACT_MODE", compact.ModeEvent)
	switch raw {
	case compact.ModeEvent, compact.ModeLegacy:
		return raw, nil
	}
	return "", fmt.Errorf("SILPHIUM_COMPACT_MODE=%q 只能是 event 或 legacy", raw)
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
		_, _ = fmt.Fprintf(os.Stderr, "用法: silphium %s [参数]\n\n参数:\n", name)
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
