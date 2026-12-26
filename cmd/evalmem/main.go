// Command evalmem is the memory baseline harness (M4-0).
//
// It replays the scripted conversations in testdata/memory-eval/cases.json
// through the real stack — the real SurrealDB, the real extractor model, the
// real Propose/Adopt/Drop/Recall path — then asks one question per case in a
// fresh session and scores the reply. Nothing here is a mock: the only thing
// scripted is the conversation text, so the numbers describe the current
// implementation rather than a stub.
//
// Output is eight detail lines plus one summary line; the summary line is the
// baseline that docs/memory-redesign.md records.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/extract"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

// env is the wired stack one eval run drives.
type env struct {
	store     *store.Store
	memories  *memory.Memory
	extractor *extract.Extractor
	chat      *core.Chat
	rec       *recorder
}

// result is one case's row in the score table.
type result struct {
	Name    string
	Kind    string
	Failure string
	// Outcome is the three-way verdict of a positive case: not_recalled,
	// recalled_unused, or used. Empty for a negative case.
	Outcome    string
	Pass       bool
	Note       string
	Injected   int
	Candidates int
	Recalled   int
	Rounds     int
}

func run() error {
	fs := flag.NewFlagSet("evalmem", flag.ContinueOnError)
	casesPath := fs.String("cases", "testdata/memory-eval/cases.json", "用例文件路径")
	dbName := fs.String("db", envOr("SILPHIUM_EVAL_DB", "memory-eval"), "eval 用的 database，与日常库分开")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "用法: evalmem [参数]\n\n参数:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(os.Args[1:]); err != nil {
		return err
	}

	suite, err := loadSuite(*casesPath)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := llm.FromEnv()
	if err != nil {
		return err
	}
	// One recorder for both halves of the client: extraction goes through
	// Complete, the question through Stream, and the character totals cover
	// both, which is what "跑一次花了多少" means here.
	rec := &recorder{client: llm.NewOpenAI(cfg)}

	s, err := store.Open(ctx, store.Config{
		Endpoint:  envOr("SILPHIUM_TEST_ENDPOINT", envOr("SILPHIUM_ENDPOINT", "ws://127.0.0.1:20180")),
		Username:  envOr("SILPHIUM_TEST_USER", envOr("SILPHIUM_USER", "root")),
		Password:  envOr("SILPHIUM_TEST_PASS", envOr("SILPHIUM_PASS", "root")),
		Namespace: envOr("SILPHIUM_TEST_NS", envOr("SILPHIUM_NAMESPACE", "silphium")),
		Database:  *dbName,
	})
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(ctx) }()

	if err := ensureSchema(ctx, s); err != nil {
		return err
	}

	memories := memory.New(s)
	ext := extract.New(rec, envOr("SILPHIUM_EXTRACT_MODEL", extract.DefaultModel))
	ext.Logf = func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "  抽取: "+format+"\n", args...)
	}
	chat := core.NewChat(rec)
	chat.Memory = memories

	e := &env{store: s, memories: memories, extractor: ext, chat: chat, rec: rec}

	fmt.Printf("用例: %s\n", *casesPath)
	fmt.Printf("库: %s（ns=%s db=%s，每例前清空记忆）\n", s.Config().Endpoint, s.Config().Namespace, s.Config().Database)
	fmt.Printf("模型: 作答 %s @ %s，抽取 %s\n\n", cfg.Model, cfg.BaseURL, ext.Model)

	start := time.Now()
	results := make([]result, 0, len(suite.Cases))
	for i, c := range suite.Cases {
		fmt.Fprintf(os.Stderr, "[%d/%d] %s\n", i+1, len(suite.Cases), c.Name)
		r, err := runCase(ctx, c, e)
		if err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
		results = append(results, r)
	}
	elapsed := time.Since(start)

	printTable(results)
	calls, chars := rec.totals()
	return printSummary(results, elapsed, calls, chars)
}

// runCase drives one case end to end: wipe, ingest, adopt, drop, ask, judge.
func runCase(ctx context.Context, c Case, e *env) (result, error) {
	if err := wipe(ctx, e.store); err != nil {
		return result{}, err
	}
	session, err := e.store.CreateSession(ctx, "eval:"+c.Name, "")
	if err != nil {
		return result{}, fmt.Errorf("建会话失败: %w", err)
	}

	for _, round := range c.Rounds {
		if _, err := e.store.AppendTurn(ctx, session.ID, "user", round.User, false); err != nil {
			return result{}, fmt.Errorf("写用户轮失败: %w", err)
		}
		reply, err := e.store.AppendTurn(ctx, session.ID, "assistant", round.Assistant, false)
		if err != nil {
			return result{}, fmt.Errorf("写助手轮失败: %w", err)
		}
		// Same call the CLI makes after a finished turn.
		for _, candidate := range e.extractor.Candidates(ctx, round.User, round.Assistant) {
			candidate.SourceTurn = reply.ID
			if _, err := e.memories.Propose(ctx, candidate); err != nil {
				fmt.Fprintf(os.Stderr, "  警告: 写入候选失败: %v\n", err)
			}
		}
	}

	candidates, err := e.memories.Candidates(ctx, 200)
	if err != nil {
		return result{}, fmt.Errorf("列候选失败: %w", err)
	}
	// Adopt oldest first, the way a person works down /memo: a later
	// restatement then supersedes the earlier one instead of being refused.
	for i := len(candidates) - 1; i >= 0; i-- {
		if err := e.memories.Adopt(ctx, candidates[i].ID); err != nil {
			fmt.Fprintf(os.Stderr, "  警告: 入册 %s 失败: %v\n", candidates[i].ID, err)
		}
	}
	for _, marker := range c.Drop {
		for _, item := range candidates {
			if !strings.Contains(item.Content, marker) {
				continue
			}
			if err := e.memories.Drop(ctx, item.ID); err != nil {
				fmt.Fprintf(os.Stderr, "  警告: 作废 %s 失败: %v\n", item.ID, err)
			}
		}
	}

	if _, err := e.store.CreateSession(ctx, "eval:"+c.Name+" 提问", ""); err != nil {
		return result{}, fmt.Errorf("建提问会话失败: %w", err)
	}
	e.rec.clearStream()
	answer, err := ask(ctx, e.chat, c.Question)
	if err != nil {
		return result{}, fmt.Errorf("提问轮失败: %w", err)
	}

	block, recalled := memoryBlock(e.rec.lastStream())
	after := after{
		proposed: contents(candidates),
		injected: block,
		recalled: recalled,
		answer:   answer,
	}
	pass, note := c.judge(after)

	outcome := ""
	if c.Kind == "positive" {
		got, _ := classifyPositive(c, after)
		outcome = string(got)
	}
	return result{
		Name:       c.Name,
		Kind:       c.Kind,
		Failure:    c.Failure,
		Pass:       pass,
		Note:       note,
		Outcome:    outcome,
		Injected:   len([]rune(block)),
		Candidates: len(candidates),
		Recalled:   len(recalled),
		Rounds:     len(c.Rounds),
	}, nil
}

// ask runs the question turn in a session with no history and returns the reply.
func ask(ctx context.Context, c core.Core, text string) (string, error) {
	events, err := c.Run(ctx, core.Input{Text: text})
	if err != nil {
		return "", err
	}
	var reply strings.Builder
	var failure error
	for ev := range events {
		switch ev.Type {
		case core.EventTextDelta:
			reply.WriteString(ev.Text)
		case core.EventError:
			failure = fmt.Errorf("%s: %s", ev.Code, ev.Message)
		case core.EventRunEnd:
			if ev.State != core.RunDone {
				if failure == nil {
					failure = fmt.Errorf("%s: %s", ev.Code, ev.Message)
				}
				return "", failure
			}
		}
	}
	if failure != nil {
		return "", failure
	}
	if reply.Len() == 0 {
		return "", fmt.Errorf("模型没有返回内容")
	}
	return reply.String(), nil
}

// wipe empties the eval database before each case. Sessions are per case, and
// memory is global by design, so without this a later case would recall an
// earlier case's rows.
func wipe(ctx context.Context, s *store.Store) error {
	for _, stmt := range []string{`DELETE memory;`, `DELETE turn;`, `DELETE session;`} {
		if _, err := store.QueryMany[any](ctx, s, stmt, nil); err != nil {
			return fmt.Errorf("清空 eval 库失败: %w", err)
		}
	}
	return nil
}

// ensureSchema applies the embedded migrations to the eval database. The
// migrations carry `USE NS ... DB main;` lines, which would switch this
// connection back to the daily database, so those statements are dropped: the
// connection already selected the eval database.
func ensureSchema(ctx context.Context, s *store.Store) error {
	migrations, err := root.Migrations()
	if err != nil {
		return err
	}
	for _, migration := range migrations {
		for _, stmt := range store.SplitStatements(migration.SQL) {
			if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(stmt)), "USE ") {
				continue
			}
			if _, err := store.QueryMany[any](ctx, s, stmt, nil); err != nil {
				return fmt.Errorf("%s 应用失败: %w", migration.Name, err)
			}
		}
	}
	status, err := s.SchemaStatus(ctx)
	if err != nil {
		return err
	}
	if !status.Ready() {
		return fmt.Errorf("eval 库 schema 不完整: 缺表 %v，缺 analyzer %v，缺索引 %v，缺字段 %v",
			status.MissingTables, status.MissingAnalyzers, status.MissingIndexes, status.MissingFields)
	}
	return nil
}

func contents(items []core.Item) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Content)
	}
	return out
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// gitCommit is the commit the baseline is measured at, for the doc line.
func gitCommit() string {
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// gitDirty reports whether the working tree has uncommitted changes, which
// would make the recorded commit an approximation.
func gitDirty() bool {
	out, err := exec.Command("git", "status", "--porcelain").Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}
