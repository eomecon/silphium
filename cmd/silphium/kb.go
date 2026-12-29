package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/kb"
	"github.com/eomecon/silphium/internal/store"
)

const kbUsage = `kb 参数:
  maintain [--apply] [--age-days 30] [--days 7] [--reason <理由>] [--json]
      盘点知识库：统计、陈旧、冲突与近义聚类（含文档/附件/项目）；默认 dry-run，加 --apply 才合并近义聚类`

func runKB(args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, kbUsage)
		return errors.New("缺少 kb 子命令")
	}
	switch args[0] {
	case "maintain":
		return runKBMaintain(args[1:])
	default:
		fmt.Fprintln(os.Stderr, kbUsage)
		return fmt.Errorf("未知 kb 子命令: %s", args[0])
	}
}

func runKBMaintain(args []string) error {
	fs := newFlagSet("kb maintain")
	db := registerDBFlags(fs)
	apply := fs.Bool("apply", false, "执行近义聚类合并（默认只盘点，不修改）")
	ageDays := fs.Int("age-days", 30, "陈旧条目判定天数")
	days := fs.Int("days", 7, "事件统计窗口天数")
	reason := fs.String("reason", "silphium kb maintain", "治理变更理由（--apply 时写入事件）")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *apply && strings.TrimSpace(*reason) == "" {
		return errors.New("--apply 需要非空的 --reason")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := store.Open(ctx, db.config())
	if err != nil {
		return err
	}
	defer func() { _ = s.Close(context.Background()) }()
	if _, err := s.ApplySchema(ctx); err != nil {
		return fmt.Errorf("apply schema: %w", err)
	}

	svc := kb.New(s, memoryOptionsFromConfigFile()...)
	actor := driver.Actor{}
	statsRaw, err := svc.Call(ctx, "kb_stats", actor, map[string]any{"days": *days})
	if err != nil {
		return fmt.Errorf("kb_stats: %w", err)
	}
	staleRaw, err := svc.Call(ctx, "kb_stale", actor, map[string]any{"age_days": *ageDays})
	if err != nil {
		return fmt.Errorf("kb_stale: %w", err)
	}
	conflictsRaw, err := svc.Call(ctx, "kb_conflicts", actor, nil)
	if err != nil {
		return fmt.Errorf("kb_conflicts: %w", err)
	}
	tidyArgs := map[string]any{"apply": *apply}
	if *apply {
		tidyArgs["reason"] = strings.TrimSpace(*reason)
	}
	tidyRaw, err := svc.Call(ctx, "kb_tidy", actor, tidyArgs)
	if err != nil {
		return fmt.Errorf("kb_tidy: %w", err)
	}

	result := map[string]any{
		"stats": statsRaw, "stale": staleRaw, "conflicts": conflictsRaw, "tidy": tidyRaw,
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(result)
	}

	stats := toPlainMap(statsRaw)
	mem := mapField(stats, "memory")
	docs := mapField(stats, "docs")
	attaches := mapField(stats, "attachments")
	projects := mapField(stats, "projects")
	events := mapField(stats, "events")
	stale := toPlainMap(staleRaw)
	conflicts := toPlainMap(conflictsRaw)
	tidy := toPlainMap(tidyRaw)

	fmt.Printf("知识库盘点（%d 天事件窗口）\n", *days)
	fmt.Printf("  记忆: 总数 %v，已入册 %v，待确认 %v\n",
		mem["total"], statusCount(mem, "adopted"), statusCount(mem, "candidate"))
	fmt.Printf("  文档: 总数 %v，已入册 %v，已遗忘 %v\n",
		docs["total"], statusCount(docs, "adopted"), statusCount(docs, "deleted"))
	fmt.Printf("  附件: %v 个，项目: %v 个\n", attaches["total"], projects["total"])
	fmt.Printf("  归因: 注入 %v，引用 %v，读取 %v，反馈 ok %v / fail %v\n",
		mem["inject_count"], mem["cite_count"], mem["fetch_count"], mem["ok_count"], mem["fail_count"])
	fmt.Printf("  事件: 近 %d 天 %v 条\n", *days, events["total"])
	fmt.Printf("  陈旧候选（%d 天未使用）: %v 条\n", *ageDays, stale["count"])
	fmt.Printf("  冲突/近义: %v 组\n", conflicts["count"])
	fmt.Printf("  近义聚类: %v 组\n", sliceLen(tidy["clusters"]))
	if *apply {
		fmt.Printf("  已合并: %v 组（理由: %s）\n", sliceLen(tidy["merged"]), strings.TrimSpace(*reason))
	} else {
		fmt.Println("  dry-run：未修改知识库；加 --apply 才会合并近义聚类")
	}
	return nil
}

func toPlainMap(v any) map[string]any {
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

func mapField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return nil
}

func statusCount(m map[string]any, status string) any {
	by := mapField(m, "by_status")
	if by == nil {
		return 0
	}
	if v, ok := by[status]; ok {
		return v
	}
	return 0
}

func sliceLen(v any) int {
	if items, ok := v.([]any); ok {
		return len(items)
	}
	return 0
}
