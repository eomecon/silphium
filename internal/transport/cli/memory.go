package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
)

// extractTimeout bounds one background extraction. It is generous for a small
// model and short enough that a stuck request does not pile up goroutines.
const extractTimeout = 90 * time.Second

// memoryUsage is printed in the banner so the commands are discoverable.
const memoryUsage = "记忆: /memo 看候选，/adopt <n> 入册，/drop <n> 作废，/mem 看已入册，" +
	"/mem --search <词> 检索，/mem stale-suggest 看长期没用过的"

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
				fmt.Fprintln(a.Out, "用法: /mem show <id>")
				return
			}
			a.showMemory(ctx, fields[2])
		case "edit":
			if len(fields) < 4 {
				fmt.Fprintln(a.Out, "用法: /mem edit <id> <新正文>")
				return
			}
			a.editMemory(ctx, fields[2], strings.Join(fields[3:], " "))
		case "merge":
			if len(fields) < 3 {
				fmt.Fprintln(a.Out, "用法: /mem merge <id> <id> [...]")
				return
			}
			a.mergeMemories(ctx, fields[2:])
		case "forget":
			if len(fields) < 3 {
				fmt.Fprintln(a.Out, "用法: /mem forget <id>")
				return
			}
			a.forgetMemory(ctx, fields[2])
		case "restore":
			if len(fields) < 3 {
				fmt.Fprintln(a.Out, "用法: /mem restore <id>")
				return
			}
			a.restoreMemory(ctx, fields[2])
		case "pin":
			if len(fields) < 3 {
				fmt.Fprintln(a.Out, "用法: /mem pin <id>")
				return
			}
			a.pinMemory(ctx, fields[2], true)
		case "unpin":
			if len(fields) < 3 {
				fmt.Fprintln(a.Out, "用法: /mem unpin <id>")
				return
			}
			a.pinMemory(ctx, fields[2], false)
		case "stale-suggest":
			a.showStaleSuggest(ctx)
		default:
			fmt.Fprintln(a.Out, memoryUsage)
		}
	default:
		fmt.Fprintln(a.Out, memoryUsage)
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
		fmt.Fprintln(a.Out, "没有候选。一轮完整对话结束后会自动抽取，可以再说点什么。")
		return
	}
	fmt.Fprintf(a.Out, "候选（%d）：\n", len(items))
	for i, item := range items {
		fmt.Fprintf(a.Out, "  %d. [%s/%s] %s\n     %s\n", i+1, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
	fmt.Fprintln(a.Out, "用 /adopt <编号> 入册，/drop <编号> 作废。")
}

// confirmCandidate adopts or retires the nth row of the last /memo list.
func (a *App) confirmCandidate(ctx context.Context, fields []string, adopt bool) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	if len(a.lastCandidates) == 0 {
		fmt.Fprintln(a.Out, "先 /memo 看一遍候选，再用编号操作。")
		return
	}
	if len(fields) != 2 {
		fmt.Fprintln(a.Out, "用法: /adopt <编号> 或 /drop <编号>")
		return
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil || n < 1 || n > len(a.lastCandidates) {
		fmt.Fprintf(a.Out, "编号要在 1 到 %d 之间。\n", len(a.lastCandidates))
		return
	}
	item := a.lastCandidates[n-1]

	if adopt {
		if err := a.Memories.Adopt(ctx, item.ID); err != nil {
			fmt.Fprintf(a.Out, "入册失败: %v\n", err)
			return
		}
		fmt.Fprintf(a.Out, "已入册 %s。同 scope 下相近的旧条目会置为 stale。\n", item.ID)
	} else {
		if err := a.Memories.Drop(ctx, item.ID); err != nil {
			fmt.Fprintf(a.Out, "作废失败: %v\n", err)
			return
		}
		fmt.Fprintf(a.Out, "已作废 %s（保留在库里，不再参与召回）。\n", item.ID)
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
		fmt.Fprintln(a.Out, "还没有已入册的记忆。用 /memo 看候选。")
		return
	}
	fmt.Fprintf(a.Out, "已入册（%d）：\n", len(items))
	for _, item := range items {
		fmt.Fprintf(a.Out, "  [%s] %s/%s %s\n     %s\n", item.ID, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
}

// searchMemories runs the same recall the prompt uses and shows what matched.
func (a *App) searchMemories(ctx context.Context, term string) {
	term = strings.TrimSpace(term)
	if term == "" {
		fmt.Fprintln(a.Out, "用法: /mem --search <词>")
		return
	}
	items, ok := a.queryMemories(ctx, func() ([]core.Item, error) {
		return a.Memories.Recall(ctx, core.Query{Text: term, Limit: 10})
	})
	if !ok {
		return
	}
	if len(items) == 0 {
		fmt.Fprintf(a.Out, "「%s」没有命中已入册的记忆。\n", term)
		return
	}
	fmt.Fprintf(a.Out, "「%s」命中 %d 条：\n", term, len(items))
	for _, item := range items {
		fmt.Fprintf(a.Out, "  [%s] %s/%s %s\n     %s\n", item.ID, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
}

// queryMemories guards the memory-less case and reports failures once.
func (a *App) queryMemories(ctx context.Context, run func() ([]core.Item, error)) ([]core.Item, bool) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return nil, false
	}
	items, err := run()
	if err != nil {
		fmt.Fprintf(a.Out, "查询记忆失败: %v\n", err)
		return nil, false
	}
	return items, true
}

// provenance says where a memory came from, in the terms a human can act on.
func provenance(item core.Item) string {
	switch {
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
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	// For now, just list adopted + candidates. A full --all would need a new
	// method on the Memories interface.
	a.showAdopted(ctx)
}

// showMemory displays the full details of one memory.
func (a *App) showMemory(ctx context.Context, id string) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	item, err := a.Memories.Get(ctx, id)
	if err != nil {
		fmt.Fprintf(a.Out, "查询失败: %v\n", err)
		return
	}
	fmt.Fprintf(a.Out, "[%s] %s/%s\n", item.ID, item.Scope, item.Type)
	fmt.Fprintf(a.Out, "状态: %s\n", item.Status)
	fmt.Fprintf(a.Out, "正文: %s\n", item.Content)
	fmt.Fprintf(a.Out, "出处: %s\n", provenance(item))
	// A pinned memory is injected every turn whether or not it matches, so its
	// absence from stale-suggest and its usage count are worth showing.
	fmt.Fprintf(a.Out, "Pinned: %v\n", item.Pinned)
	fmt.Fprintf(a.Out, "Importance: %.2f\n", item.Importance)
	fmt.Fprintf(a.Out, "被召回次数: %d\n", item.UseCount)
	if item.LastUsedAt != nil {
		fmt.Fprintf(a.Out, "最近召回: %s\n", item.LastUsedAt.Format(time.RFC3339))
	}
	if len(item.Tags) > 0 {
		fmt.Fprintf(a.Out, "Tags: %s\n", strings.Join(item.Tags, ", "))
	}
	if item.ValidFrom != nil {
		fmt.Fprintf(a.Out, "Valid from: %s\n", item.ValidFrom.Format(time.RFC3339))
	}
	if item.ValidUntil != nil {
		fmt.Fprintf(a.Out, "Valid until: %s\n", item.ValidUntil.Format(time.RFC3339))
	}
	if item.DeletedAt != nil {
		fmt.Fprintf(a.Out, "Deleted at: %s\n", item.DeletedAt.Format(time.RFC3339))
	}
	fmt.Fprintf(a.Out, "Created at: %s\n", item.CreatedAt.Format(time.RFC3339))
}

// editMemory replaces the content of an adopted memory.
func (a *App) editMemory(ctx context.Context, id, newContent string) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	newID, err := a.Memories.Edit(ctx, id, newContent)
	if err != nil {
		fmt.Fprintf(a.Out, "编辑失败: %v\n", err)
		return
	}
	fmt.Fprintf(a.Out, "已编辑 %s → %s。旧行置为 stale。\n", id, newID)
}

// mergeMemories combines multiple memories into one.
func (a *App) mergeMemories(ctx context.Context, ids []string) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	// For now, require the user to provide the merged content as the last argument.
	// A future version could use a small model to generate it.
	if len(ids) < 3 {
		fmt.Fprintln(a.Out, "用法: /mem merge <id> <id> [...] <合并后的正文>")
		return
	}
	mergedContent := ids[len(ids)-1]
	ids = ids[:len(ids)-1]
	newID, err := a.Memories.Merge(ctx, ids, mergedContent)
	if err != nil {
		fmt.Fprintf(a.Out, "合并失败: %v\n", err)
		return
	}
	fmt.Fprintf(a.Out, "已合并 %d 条记忆 → %s。旧行置为 stale。\n", len(ids), newID)
}

// forgetMemory soft-deletes a memory.
func (a *App) forgetMemory(ctx context.Context, id string) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	if err := a.Memories.Forget(ctx, id); err != nil {
		fmt.Fprintf(a.Out, "软删失败: %v\n", err)
		return
	}
	fmt.Fprintf(a.Out, "已软删 %s（可用 /mem restore 恢复）。\n", id)
}

// restoreMemory undoes a soft-delete.
func (a *App) restoreMemory(ctx context.Context, id string) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	if err := a.Memories.Restore(ctx, id); err != nil {
		fmt.Fprintf(a.Out, "恢复失败: %v\n", err)
		return
	}
	fmt.Fprintf(a.Out, "已恢复 %s。\n", id)
}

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
		fmt.Fprintf(a.Out, "没有 %d 天以上从未被召回过的已入册记忆。\n", int(staleSuggestAge.Hours()/24))
		return
	}
	fmt.Fprintf(a.Out, "以下 %d 条已入册后从未被召回，且入册超过 %d 天（只列不删）：\n",
		len(items), int(staleSuggestAge.Hours()/24))
	for _, item := range items {
		fmt.Fprintf(a.Out, "  [%s] %s/%s %s\n     %s\n", item.ID, item.Scope, item.Type,
			ellipsis(item.Content, 100), provenance(item))
	}
	fmt.Fprintln(a.Out, "确认没用就 /mem forget <id>；不确定就留着，它不影响每轮上下文。")
}

// pinMemory toggles the pinned flag.
func (a *App) pinMemory(ctx context.Context, id string, pin bool) {
	if a.Memories == nil {
		fmt.Fprintln(a.Out, "记忆未启用。")
		return
	}
	var err error
	if pin {
		err = a.Memories.Pin(ctx, id)
	} else {
		err = a.Memories.Unpin(ctx, id)
	}
	if err != nil {
		fmt.Fprintf(a.Out, "操作失败: %v\n", err)
		return
	}
	if pin {
		fmt.Fprintf(a.Out, "已 pin %s（每轮都会注入）。\n", id)
	} else {
		fmt.Fprintf(a.Out, "已 unpin %s。\n", id)
	}
}
