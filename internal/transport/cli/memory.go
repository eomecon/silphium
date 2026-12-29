package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

// extractTimeout bounds one background extraction. It is generous for a small
// model and short enough that a stuck request does not pile up goroutines.
const extractTimeout = 90 * time.Second

// memoryUsage is printed in the banner so the commands are discoverable.
const memoryUsage = "记忆: /memo 看候选，/adopt <n> 入册，/drop <n> 作废，/mem 看已入册，" +
	"/mem --search <词> 检索，/mem stale-suggest 看长期没用过的，/mem tidy 合并近义条目\n" +
	"历史: /history [n] 看最近 n 轮原文（默认 10），标注哪些区间已被摘要覆盖"

// wantsApply reads the tidy flags. Only --apply changes the database.
func wantsApply(args []string) bool {
	for _, arg := range args {
		if arg == "--apply" {
			return true
		}
	}
	return false
}

// staleSuggestAge is how old a never-recalled memory must be before /mem
// stale-suggest lists it: the plan's 30 days.
const staleSuggestAge = 30 * 24 * time.Hour

// command runs one slash command. Unknown commands print the usage line instead
// of being sent to the model: a stray "/foo" is a typo, not a question.
func (a *App) command(ctx context.Context, line string) {
	fields := strings.Fields(line)
	switch fields[0] {
	case "/memo":
		a.showCandidates(ctx)
	case "/adopt":
		a.confirmCandidate(ctx, fields, true)
	case "/drop":
		a.confirmCandidate(ctx, fields, false)
	case "/compact":
		a.forceCompact(ctx, line)
	case "/history":
		a.showHistory(ctx, fields)
	case "/sessions":
		a.listSessions(ctx)
	case "/mem":
		if len(fields) < 2 {
			a.showAdopted(ctx)
			return
		}
		switch fields[1] {
		case "--search":
			a.searchMemories(ctx, strings.Join(fields[2:], " "))
		case "--all":
			a.showAll(ctx)
		case "show":
			if len(fields) < 3 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem show <id>")
				return
			}
			a.showMemory(ctx, fields[2])
		case "edit":
			if len(fields) < 4 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem edit <id> <新正文>")
				return
			}
			a.editMemory(ctx, fields[2], strings.Join(fields[3:], " "))
		case "merge":
			if len(fields) < 3 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem merge <id> <id> [...]")
				return
			}
			a.mergeMemories(ctx, fields[2:])
		case "forget":
			if len(fields) < 3 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem forget <id>")
				return
			}
			a.forgetMemory(ctx, fields[2])
		case "restore":
			if len(fields) < 3 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem restore <id>")
				return
			}
			a.restoreMemory(ctx, fields[2])
		case "pin":
			if len(fields) < 3 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem pin <id>")
				return
			}
			a.pinMemory(ctx, fields[2], true)
		case "unpin":
			if len(fields) < 3 {
				_, _ = fmt.Fprintln(a.Out, "用法: /mem unpin <id>")
				return
			}
			a.pinMemory(ctx, fields[2], false)
		case "stale-suggest":
			a.showStaleSuggest(ctx)
		case "tidy":
			a.tidy(ctx, wantsApply(fields[2:]))
		default:
			_, _ = fmt.Fprintln(a.Out, memoryUsage)
		}
	default:
		_, _ = fmt.Fprintln(a.Out, memoryUsage)
	}
}

// showCandidates prints the proposals as a numbered list and remembers it, so
// /adopt 2 refers to the row the user just read.
func (a *App) showCandidates(ctx context.Context) {
	items, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.Candidates(ctx, 20)
	})
	if !ok {
		return
	}
	a.lastCandidates = items
	if len(items) == 0 {
		_, _ = fmt.Fprintln(a.Out, "没有候选。一轮完整对话结束后会自动抽取，可以再说点什么。")
		return
	}
	_, _ = fmt.Fprintf(a.Out, "候选（%d）：\n", len(items))
	for i, item := range items {
		_, _ = fmt.Fprintf(a.Out, "  %d. [%s/%s] %s\n     %s\n", i+1, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
	_, _ = fmt.Fprintln(a.Out, "用 /adopt <编号> 入册，/drop <编号> 作废。")
}

// confirmCandidate adopts or retires the nth row of the last /memo list.
func (a *App) confirmCandidate(ctx context.Context, fields []string, adopt bool) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	if len(a.lastCandidates) == 0 {
		_, _ = fmt.Fprintln(a.Out, "先 /memo 看一遍候选，再用编号操作。")
		return
	}
	if len(fields) != 2 {
		_, _ = fmt.Fprintln(a.Out, "用法: /adopt <编号> 或 /drop <编号>")
		return
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil || n < 1 || n > len(a.lastCandidates) {
		_, _ = fmt.Fprintf(a.Out, "编号要在 1 到 %d 之间。\n", len(a.lastCandidates))
		return
	}
	item := a.lastCandidates[n-1]

	if adopt {
		if err := a.Memories.Adopt(ctx, item.ID); err != nil {
			_, _ = fmt.Fprintf(a.Out, "入册失败: %v\n", err)
			return
		}
		_, _ = fmt.Fprintf(a.Out, "已入册 %s。同 scope 下相近的旧条目会置为 stale。\n", item.ID)
	} else {
		if err := a.Memories.Drop(ctx, item.ID); err != nil {
			_, _ = fmt.Fprintf(a.Out, "作废失败: %v\n", err)
			return
		}
		_, _ = fmt.Fprintf(a.Out, "已作废 %s（保留在库里，不再参与召回）。\n", item.ID)
	}
	// The list is stale after an action; ask for a fresh one.
	a.lastCandidates = nil
}

// showAdopted lists the memories currently in force.
func (a *App) showAdopted(ctx context.Context) {
	items, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.Adopted(ctx, 50)
	})
	if !ok {
		return
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(a.Out, "还没有已入册的记忆。用 /memo 看候选。")
		return
	}
	_, _ = fmt.Fprintf(a.Out, "已入册（%d）：\n", len(items))
	for _, item := range items {
		_, _ = fmt.Fprintf(a.Out, "  [%s] %s/%s %s\n     %s\n", item.ID, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
}

// searchMemories runs the same recall the prompt uses and shows what matched.
func (a *App) searchMemories(ctx context.Context, term string) {
	term = strings.TrimSpace(term)
	if term == "" {
		_, _ = fmt.Fprintln(a.Out, "用法: /mem --search <词>")
		return
	}
	items, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.Recall(ctx, core.Query{Text: term, Limit: 10, Source: "cli"})
	})
	if !ok {
		return
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintf(a.Out, "「%s」没有命中已入册的记忆。\n", term)
		return
	}
	_, _ = fmt.Fprintf(a.Out, "「%s」命中 %d 条：\n", term, len(items))
	for _, item := range items {
		_, _ = fmt.Fprintf(a.Out, "  [%s] %s/%s %s\n     %s\n", item.ID, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
}

// queryMemories guards the memory-less case and reports failures once.
func (a *App) queryMemories(ctx context.Context, run func() ([]core.Item, error)) ([]core.Item, bool) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return nil, false
	}
	items, err := run()
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "查询记忆失败: %v\n", err)
		return nil, false
	}
	return items, true
}

// provenance says where a memory came from, in the terms a human can act on.
// An exec_task conclusion names the task run: that is the row a reader can look
// up, and it is a different question from "which turn did this happen in".
func provenance(item core.Item) string {
	switch {
	case item.SourceTask != "" && item.SourceSession != "" && item.SourceSeq > 0:
		return fmt.Sprintf("来自 %s（会话 %s 第 %d 轮 %s）", item.SourceTask, item.SourceSession, item.SourceSeq, item.SourceTurn)
	case item.SourceTask != "":
		return "来自 " + item.SourceTask
	case item.SourceSession != "" && item.SourceSeq > 0:
		return fmt.Sprintf("来自 会话 %s 第 %d 轮 %s", item.SourceSession, item.SourceSeq, item.SourceTurn)
	case item.SourceTurn != "":
		return "来自 " + item.SourceTurn
	}
	return "来源未记录"
}

// extractInBackground proposes candidates for one finished exchange.
//
// It is detached from the turn's context on purpose: Ctrl-C or the next prompt
// must not cancel a request that costs the user nothing to finish. Nothing is
// printed either way: extraction is opportunistic, so a failure here must not
// look like a problem with the conversation.
func (a *App) extractInBackground(ctx context.Context, userText, reply, sourceTurn string) {
	if a.Extractor == nil || a.Memories == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, extractTimeout)
		defer cancel()

		for _, candidate := range a.Extractor.Candidates(ctx, userText, reply) {
			candidate.SourceTurn = sourceTurn
			if _, err := a.Memories.Propose(ctx, candidate); err != nil {
				continue // one bad candidate must not stop the rest
			}
		}
	}()
}

// showAll lists every memory, including stale and deleted.
func (a *App) showAll(ctx context.Context) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	// For now, just list adopted + candidates. A full --all would need a new
	// method on the Memories interface.
	a.showAdopted(ctx)
}

// showMemory displays the full details of one memory.
func (a *App) showMemory(ctx context.Context, id string) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	item, err := a.Memories.Get(ctx, id)
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "查询失败: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(a.Out, "[%s] %s/%s\n", item.ID, item.Scope, item.Type)
	_, _ = fmt.Fprintf(a.Out, "状态: %s\n", item.Status)
	_, _ = fmt.Fprintf(a.Out, "正文: %s\n", item.Content)
	_, _ = fmt.Fprintf(a.Out, "出处: %s\n", provenance(item))
	// A pinned memory is injected every turn whether or not it matches, so its
	// absence from stale-suggest and its usage count are worth showing.
	_, _ = fmt.Fprintf(a.Out, "Pinned: %v\n", item.Pinned)
	_, _ = fmt.Fprintf(a.Out, "Importance: %.2f\n", item.Importance)
	_, _ = fmt.Fprintf(a.Out, "被召回次数: %d\n", item.UseCount)
	if item.LastUsedAt != nil {
		_, _ = fmt.Fprintf(a.Out, "最近召回: %s\n", item.LastUsedAt.Format(time.RFC3339))
	}
	if len(item.Tags) > 0 {
		_, _ = fmt.Fprintf(a.Out, "Tags: %s\n", strings.Join(item.Tags, ", "))
	}
	if item.ValidFrom != nil {
		_, _ = fmt.Fprintf(a.Out, "Valid from: %s\n", item.ValidFrom.Format(time.RFC3339))
	}
	if item.ValidUntil != nil {
		_, _ = fmt.Fprintf(a.Out, "Valid until: %s\n", item.ValidUntil.Format(time.RFC3339))
	}
	if item.DeletedAt != nil {
		_, _ = fmt.Fprintf(a.Out, "Deleted at: %s\n", item.DeletedAt.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintf(a.Out, "Created at: %s\n", item.CreatedAt.Format(time.RFC3339))
}

// editMemory replaces the content of an adopted memory.
func (a *App) editMemory(ctx context.Context, id, newContent string) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	newID, err := a.Memories.Edit(ctx, id, newContent)
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "编辑失败: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(a.Out, "已编辑 %s → %s。旧行置为 stale。\n", id, newID)
}

// mergeMemories combines multiple memories into one.
func (a *App) mergeMemories(ctx context.Context, ids []string) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	// For now, require the user to provide the merged content as the last argument.
	// A future version could use a small model to generate it.
	if len(ids) < 3 {
		_, _ = fmt.Fprintln(a.Out, "用法: /mem merge <id> <id> [...] <合并后的正文>")
		return
	}
	mergedContent := ids[len(ids)-1]
	ids = ids[:len(ids)-1]
	newID, err := a.Memories.Merge(ctx, ids, mergedContent)
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "合并失败: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(a.Out, "已合并 %d 条记忆 → %s。旧行置为 stale。\n", len(ids), newID)
}

// forgetMemory soft-deletes a memory.
func (a *App) forgetMemory(ctx context.Context, id string) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	if err := a.Memories.Forget(ctx, id); err != nil {
		_, _ = fmt.Fprintf(a.Out, "软删失败: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(a.Out, "已软删 %s（可用 /mem restore 恢复）。\n", id)
}

// restoreMemory undoes a soft-delete.
func (a *App) restoreMemory(ctx context.Context, id string) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	if err := a.Memories.Restore(ctx, id); err != nil {
		_, _ = fmt.Fprintf(a.Out, "恢复失败: %v\n", err)
		return
	}
	_, _ = fmt.Fprintf(a.Out, "已恢复 %s。\n", id)
}

// tidy merges near-duplicate memories that the per-turn gates let through.
//
// The default is a report: clustering is cheap and safe, but a merge rewrites
// text and retires rows, so it only happens with --apply.
//
// Two lists, never one: candidates and adopted rows are clustered separately,
// because they are at different stages of the human decision (see
// memory.Clusters). The merged result is always a candidate, even when the
// cluster was adopted: a rewrite can change what a rule means, and only a person
// can confirm that.
func (a *App) tidy(ctx context.Context, apply bool) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	candidates, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.Candidates(ctx, tidyScanLimit)
	})
	if !ok {
		return
	}
	adopted, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.Adopted(ctx, tidyScanLimit)
	})
	if !ok {
		return
	}
	clusters := append(memory.Clusters(candidates), memory.Clusters(adopted)...)

	if len(clusters) == 0 {
		_, _ = fmt.Fprintf(a.Out, "没有可合并的近义簇（阈值：同状态、同 scope/type、≥%d 条、合计 ≥%d 字符，rule 不合并）。\n",
			memory.MinClusterSize, memory.MinClusterRunes)
		return
	}

	_, _ = fmt.Fprintf(a.Out, "发现 %d 个近义簇（%s）：\n\n", len(clusters), tidyMode(apply))
	for i, cluster := range clusters {
		_, _ = fmt.Fprintf(a.Out, "%d. [%s] %s/%s，%d 条，合计 %d 字符\n", i+1, cluster.Status,
			cluster.Scope, cluster.Type, len(cluster.Items), cluster.Runes())
		for _, item := range cluster.Items {
			_, _ = fmt.Fprintf(a.Out, "   - [%s] %s\n", item.ID, ellipsis(item.Content, 100))
		}
	}

	if !apply {
		_, _ = fmt.Fprintln(a.Out, "\n这是 dry-run：没有调用模型，也没有改库。确认要合并就再跑 /mem tidy --apply。")
		return
	}
	if a.Merger == nil {
		_, _ = fmt.Fprintln(a.Out, "\n合并需要小模型改写，但当前没有配置模型（echo 模式），已跳过。")
		return
	}

	_, _ = fmt.Fprintln(a.Out, "\n开始合并（每簇一次模型调用）：")
	merged := 0
	for i, cluster := range clusters {
		contents := make([]string, 0, len(cluster.Items))
		for _, item := range cluster.Items {
			contents = append(contents, item.Content)
		}
		content, ok := a.Merger.Merge(ctx, contents, cluster.Scope, cluster.Type)
		if !ok {
			_, _ = fmt.Fprintf(a.Out, "\n%d. [%s] %s/%s：改写失败，这一簇保持原样。\n", i+1, cluster.Status, cluster.Scope, cluster.Type)
			continue
		}
		newID, err := a.Memories.Tidy(ctx, cluster.Ids(), cluster.Scope, cluster.Type, content)
		if err != nil {
			_, _ = fmt.Fprintf(a.Out, "\n%d. [%s] %s/%s：写入失败: %v\n", i+1, cluster.Status, cluster.Scope, cluster.Type, err)
			continue
		}
		merged++
		printMerge(a.Out, i+1, cluster, newID, content)
	}

	if merged == 0 {
		_, _ = fmt.Fprintln(a.Out, "\n没有簇被合并。")
		return
	}
	_, _ = fmt.Fprintf(a.Out, "\n已合并 %d 簇，旧条目全部置为 stale（仍可 /mem show 查），合并结果都是候选："+
		"用 /memo 查看，/adopt <n> 入册后才生效。\n", merged)
}

// tidyMode names what the command is about to do, so a reader can tell the
// report from the run.
func tidyMode(apply bool) string {
	if apply {
		return "--apply：会改写并作废旧条目"
	}
	return "dry-run：只看不改"
}

// printMerge is the side-by-side the design insists on: without the old text
// next to the new one, nobody can judge whether the rewrite kept the meaning.
func printMerge(out io.Writer, index int, cluster memory.Cluster, newID, content string) {
	_, _ = fmt.Fprintf(out, "\n%d. [%s] %s/%s：旧 %d 条 → 新 1 条 [%s]\n",
		index, cluster.Status, cluster.Scope, cluster.Type, len(cluster.Items), newID)
	for _, item := range cluster.Items {
		_, _ = fmt.Fprintf(out, "旧 [%s] %s\n", item.ID, item.Content)
	}
	_, _ = fmt.Fprintf(out, "新 [%s] %s\n", newID, content)
}

// tidyScanLimit bounds one tidy pass over each status: a screenful of rows is
// all a person can review, and the model call count is one per cluster.
const tidyScanLimit = 200

// showStaleSuggest lists adopted memories that were never recalled and are old
// enough to be suspects. It only lists: deciding what is obsolete is the
// human's job, and a rule that never matched a query can still be the one that
// matters.
func (a *App) showStaleSuggest(ctx context.Context) {
	items, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.StaleSuggest(ctx, staleSuggestAge)
	})
	if !ok {
		return
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintf(a.Out, "没有 %d 天以上从未被召回过的已入册记忆。\n", int(staleSuggestAge.Hours()/24))
		return
	}
	_, _ = fmt.Fprintf(a.Out, "以下 %d 条已入册后从未被召回，且入册超过 %d 天（只列不删）：\n",
		len(items), int(staleSuggestAge.Hours()/24))
	for _, item := range items {
		_, _ = fmt.Fprintf(a.Out, "  [%s] %s/%s %s\n     %s\n", item.ID, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
	_, _ = fmt.Fprintln(a.Out, "确认没用就 /mem forget <id>；不确定就留着，它不影响每轮上下文。")
}

// pinMemory toggles the pinned flag.
func (a *App) pinMemory(ctx context.Context, id string, pin bool) {
	if a.Memories == nil {
		_, _ = fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	var err error
	if pin {
		err = a.Memories.Pin(ctx, id)
	} else {
		err = a.Memories.Unpin(ctx, id)
	}
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "操作失败: %v\n", err)
		return
	}
	if pin {
		_, _ = fmt.Fprintf(a.Out, "已 pin %s（每轮都会注入）。\n", id)
	} else {
		_, _ = fmt.Fprintf(a.Out, "已 unpin %s。\n", id)
	}
}

// showHistory lists the last n turns of the current session, marking which
// ranges are covered by summaries. Default is 10 turns.
func (a *App) showHistory(ctx context.Context, fields []string) {
	if a.sessionID == "" {
		_, _ = fmt.Fprintln(a.Out, "没有进行中的会话，先 chat 再 /history。")
		return
	}

	n := 10
	if len(fields) > 1 {
		parsed, err := strconv.Atoi(fields[1])
		if err != nil || parsed <= 0 {
			_, _ = fmt.Fprintln(a.Out, "用法: /history [n]，n 必须是正整数。")
			return
		}
		n = parsed
	}

	turns, err := a.Store.ContextTurns(ctx, a.sessionID, n)
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "读取历史失败: %v\n", err)
		return
	}
	if len(turns) == 0 {
		_, _ = fmt.Fprintln(a.Out, "这个会话还没有任何轮次。")
		return
	}

	// Get the locked version (event) or latest summary (legacy) to mark
	// covered ranges.
	var summaryToSeq int
	var lockedKinds string
	var lockedVersion int
	if a.Compactor != nil {
		if !a.Compactor.IsLegacy() {
			summary, found, err := a.Compactor.Locked(ctx, a.sessionID)
			if err == nil && found {
				summaryToSeq = summary.ToSeq
				lockedKinds = summary.Kind
				lockedVersion = summary.Version
			}
		} else {
			summary, found, err := a.Compactor.Latest(ctx, a.sessionID)
			if err == nil && found {
				summaryToSeq = summary.ToSeq
			}
		}
	}

	_, _ = fmt.Fprintf(a.Out, "最近 %d 轮（会话 %s）：\n", len(turns), a.sessionID)
	for _, turn := range turns {
		role := roleLabel(turn.Role)
		content := ellipsis(turn.Content, 80)
		marker := ""
		if turn.Seq <= summaryToSeq {
			marker = " [已摘要]"
		}
		_, _ = fmt.Fprintf(a.Out, "  %d  %s  %s%s\n", turn.Seq, role, content, marker)
	}
	if summaryToSeq > 0 && a.Compactor != nil && !a.Compactor.IsLegacy() {
		if lockedKinds == "stub" {
			_, _ = fmt.Fprintf(a.Out, "\nseq ≤ %d 的轮次已锁定（工具占位），原文仍可用 search_turns 检索。\n", summaryToSeq)
		} else {
			_, _ = fmt.Fprintf(a.Out, "\nseq ≤ %d 的轮次已被锁定版本 v%d 覆盖，原文仍可用 search_turns 检索。\n", summaryToSeq, lockedVersion)
		}
		return
	}
	if summaryToSeq > 0 {
		_, _ = fmt.Fprintf(a.Out, "\nseq ≤ %d 的轮次已被压缩进摘要，原文仍可用 search_turns 检索。\n", summaryToSeq)
	}
}

// listSessions prints the session list.
func (a *App) listSessions(ctx context.Context) {
	sessions, err := a.Store.Sessions(ctx, 20)
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "查询会话列表失败: %v\n", err)
		return
	}
	PrintSessions(a.Out, sessions)
}

// PrintSessions formats and prints the session list to the given writer.
func PrintSessions(out io.Writer, sessions []store.SessionSummary) {
	if len(sessions) == 0 {
		_, _ = fmt.Fprintln(out, "还没有任何会话。")
		return
	}

	_, _ = fmt.Fprintln(out, " #  会话                            轮数  最后活动      状态")
	for i, s := range sessions {
		title := truncateDisplay(s.Title, 20)
		sessionCol := fmt.Sprintf("%s %s", s.ID, title)
		// Pad to 32 columns for alignment
		if pad := 32 - ansi.StringWidth(sessionCol); pad > 0 {
			sessionCol += strings.Repeat(" ", pad)
		}
		turns := fmt.Sprintf("%d", s.Turns)
		if pad := 4 - len(turns); pad > 0 {
			turns = strings.Repeat(" ", pad) + turns
		}
		activity := relativeTime(s.LastActiveAt)
		if pad := 12 - ansi.StringWidth(activity); pad > 0 {
			activity += strings.Repeat(" ", pad)
		}
		status := "活跃"
		if s.Archived {
			status = "已归档"
		}
		_, _ = fmt.Fprintf(out, "%2d  %s  %s  %s  %s\n", i+1, sessionCol, turns, activity, status)
	}
}

// truncateDisplay truncates a string to fit within maxCols display columns,
// appending "…" if truncated.
func truncateDisplay(s string, maxCols int) string {
	if ansi.StringWidth(s) <= maxCols {
		return s
	}
	// Reserve 1 column for the ellipsis
	target := maxCols - 1
	var b strings.Builder
	width := 0
	for _, r := range s {
		w := ansi.StringWidth(string(r))
		if width+w > target {
			break
		}
		b.WriteRune(r)
		width += w
	}
	return b.String() + "…"
}

// relativeTime formats a time as "N 分钟前", "N 小时前", or "N 天前".
func relativeTime(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}

// PrintPruneResults renders one prune pass. A dry run and a real run share the
// rows; only the header and the last line of each entry differ, because the
// reader has to be able to tell what already happened from what is about to.
func PrintPruneResults(out io.Writer, results []store.PruneResult, apply bool) {
	if len(results) == 0 {
		_, _ = fmt.Fprintln(out, "没有需要释放的会话。")
		return
	}
	if apply {
		_, _ = fmt.Fprintf(out, "释放 %d 个会话：\n", len(results))
	} else {
		_, _ = fmt.Fprintf(out, "准备释放 %d 个会话（dry-run：只看不改，加 --apply 才执行）：\n", len(results))
	}

	for i, result := range results {
		_, _ = fmt.Fprintf(out, "  %d  %s「%s」· %d 轮\n", i+1, result.SessionID, DisplayTitle(result.Title), result.Turns)
		if result.Error != "" {
			_, _ = fmt.Fprintf(out, "     跳过: %s\n", result.Error)
			continue
		}
		if result.Exported != "" {
			_, _ = fmt.Fprintf(out, "     导出: %s\n", result.Exported)
		}
		if result.SummaryLen > 0 || result.Candidates > 0 {
			_, _ = fmt.Fprintf(out, "     摘要: %d 字 · 候选 %d 条（标签 %s）\n",
				result.SummaryLen, result.Candidates, "archived-session")
		}
		switch {
		case result.Archived:
			_, _ = fmt.Fprintln(out, "     状态: 已释放（正文换成占位符，会话标记归档）")
		case apply:
			_, _ = fmt.Fprintln(out, "     状态: 未释放")
		default:
			_, _ = fmt.Fprintln(out, "     状态: 会释放")
		}
	}

	if !apply {
		_, _ = fmt.Fprintln(out, "没有改库，也没有写文件。")
	}
}
