package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/compact"
	"github.com/eomecon/silphium/internal/store"
)

// context assembles what one turn sends: the rolling summary plus the turns
// kept verbatim, inside the token budget.
//
// Two modes. With a compactor, the whole session is considered and the budget
// decides the cut; without one (echo mode, no model), the old newest-N window
// is sent, which is exactly what compaction degrades to when it cannot write a
// summary.
func (a *App) context(ctx context.Context, sessionID, currentTurnID string) ([]store.Turn, string, error) {
	if a.Compactor == nil {
		turns, err := a.Store.ContextTurns(ctx, sessionID, a.maxTurns())
		if err != nil {
			return nil, "", err
		}
		// The newest turn is the user line just written; it travels as Text.
		return withoutTurn(turns, currentTurnID), "", nil
	}

	turns, err := a.Store.ReplayTurns(ctx, sessionID)
	if err != nil {
		return nil, "", err
	}
	turns = withoutTurn(turns, currentTurnID)

	res, err := a.Compactor.Prepare(ctx, sessionID, compactTurns(turns), false, "")
	if err != nil {
		return nil, "", err
	}
	a.lastVersion = res.Version
	a.reportCompact(res)
	return fromCompact(res.History), digestOf(res), nil
}

// digestOf is the summary text to inject for this turn.
//
// On the truncation rung it is empty: the window is the last N turns and may
// overlap what an earlier summary already covered, so sending both would repeat
// the same text twice. This is the pre-compaction behaviour, deliberately.
func digestOf(res compact.Result) string {
	if res.Truncated || !res.HasSummary {
		return ""
	}
	return res.Summary.Content
}

// reportCompact prints one dim line per compaction, never a paragraph. Silence
// is reserved for the normal case (context already fits).
func (a *App) reportCompact(res compact.Result) {
	if a.Compactor != nil && !a.Compactor.IsLegacy() {
		a.reportCompactEvent(res)
		return
	}
	switch {
	case res.Skipped:
		return
	case res.Truncated:
		_, _ = fmt.Fprintf(a.Out, "\033[2m%s\033[0m\n", res.Note)
	case res.Turns > 0:
		_, _ = fmt.Fprintf(a.Out, "\033[2m上下文压缩：seq %d–%d（本次 %d 轮）→ 摘要 %d 字符，发送估算 %d → %d tokens（预算 %d），切点 seq %d%s\033[0m\n",
			res.FromSeq, res.ToSeq, res.Turns, len([]rune(res.Summary.Content)),
			res.Before, res.After, a.Compactor.TokenBudget(), res.CutSeq, noteSuffix(res))
	case res.Trimmed > 0:
		_, _ = fmt.Fprintf(a.Out, "\033[2m上下文压缩：剪掉 %d 段工具输出，发送估算 %d → %d tokens（预算 %d）\033[0m\n",
			res.Trimmed, res.Before, res.After, a.Compactor.TokenBudget())
	}
}

// reportCompactEvent is the event-mode report (design 3.5): a conflict line,
// a stub-only line, or a summary line, each with the row version, watermark
// and before -> after estimate.
func (a *App) reportCompactEvent(res compact.Result) {
	if res.Conflict {
		_, _ = fmt.Fprintf(a.Out, "\033[2m另一终端已完成压缩（版本 v%d→v%d），本轮跳过\033[0m\n", res.ConflictFrom, res.ConflictTo)
		return
	}
	if res.Skipped {
		return
	}
	if res.Truncated {
		_, _ = fmt.Fprintf(a.Out, "\033[2m%s\033[0m\n", res.Note)
		return
	}
	budget := a.Compactor.TokenBudget()
	watermark := res.Watermark
	if watermark == 0 {
		watermark = a.Compactor.WatermarkPercentResolved()
	}
	if res.Kind == "stub" || (res.Locked && res.Stubbed > 0 && res.Turns == 0) {
		_, _ = fmt.Fprintf(a.Out, "\033[2m上下文压缩：v%d 锁定（工具占位），%d 段工具输出 → stub，发送估算 %d → %d tokens（预算 %d，水位 %d%%）%s\033[0m\n",
			res.LockedRowVersion, res.Stubbed, res.Before, res.After, budget, watermark, noteSuffix(res))
		return
	}
	if res.Locked && (res.Turns > 0 || res.After != res.Before) {
		_, _ = fmt.Fprintf(a.Out, "\033[2m上下文压缩：v%d 锁定，seq %d–%d（本次 %d 轮）→ 摘要 %d 字符，发送估算 %d → %d tokens（预算 %d，水位 %d%%），切点 seq %d%s\033[0m\n",
			res.LockedRowVersion, res.FromSeq, res.ToSeq, res.Turns, len([]rune(res.Summary.Content)),
			res.Before, res.After, budget, watermark, res.CutSeq, noteSuffix(res))
		return
	}
	if res.Note != "" {
		_, _ = fmt.Fprintf(a.Out, "\033[2m上下文压缩：%s\033[0m\n", res.Note)
	}
}

// noteSuffix names the ladder rung in one phrase, or nothing on the normal path.
func noteSuffix(res compact.Result) string {
	var parts []string
	if res.Fallback {
		parts = append(parts, "兜底摘要")
	}
	if res.FromCache {
		parts = append(parts, "缓存命中")
	}
	if res.Note != "" {
		parts = append(parts, res.Note)
	}
	if len(parts) == 0 {
		return ""
	}
	return "（" + strings.Join(parts, "；") + "）"
}

// forceCompact implements /compact [instructions]: one compaction pass now,
// whether or not the budget is exceeded. --fresh and --no-cache are parsed
// from the line's leading tokens (design 3.5).
func (a *App) forceCompact(ctx context.Context, line string) {
	fresh, _, focus := parseCompactArgs(line)
	if a.Compactor == nil {
		_, _ = fmt.Fprintln(a.Out, "压缩未启用（echo 模式或没有配置模型）。")
		return
	}
	if a.sessionID == "" {
		_, _ = fmt.Fprintln(a.Out, "没有进行中的会话，先 chat 再 /compact。")
		return
	}
	if fresh && a.Compactor.IsLegacy() {
		_, _ = fmt.Fprintln(a.Out, "legacy 模式不支持 --fresh，已按普通 /compact 处理。")
		fresh = false
	}
	turns, err := a.Store.ReplayTurns(ctx, a.sessionID)
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "读取会话失败: %v\n", err)
		return
	}

	var res compact.Result
	if fresh {
		res, err = a.Compactor.PrepareFresh(ctx, a.sessionID, compactTurns(turns), focus, false)
	} else {
		res, err = a.Compactor.Prepare(ctx, a.sessionID, compactTurns(turns), true, focus)
	}
	if err != nil {
		_, _ = fmt.Fprintf(a.Out, "压缩失败: %v\n", err)
		return
	}
	a.lastVersion = res.Version

	_, _ = fmt.Fprintf(a.Out, "压缩前发送估算: %d tokens（预算 %d，共 %d 轮可回放）\n",
		res.Before, a.Compactor.TokenBudget(), len(turns))
	if res.Conflict {
		_, _ = fmt.Fprintf(a.Out, "另一终端已完成压缩（版本 v%d→v%d），本轮跳过\n", res.ConflictFrom, res.ConflictTo)
		return
	}
	if res.Truncated {
		_, _ = fmt.Fprintf(a.Out, "%s\n", res.Note)
		return
	}
	if res.Turns == 0 {
		_, _ = fmt.Fprintf(a.Out, "没有可压缩的中间段：%s\n", res.Note)
		return
	}
	if !a.Compactor.IsLegacy() {
		if res.Kind == "stub" {
			_, _ = fmt.Fprintf(a.Out, "已锁定 v%d（工具占位，本次 %d 轮）：%d 段工具输出 → stub，保留 seq %d 之后原文，水位 %d%%\n",
				res.LockedRowVersion, res.Turns, res.Stubbed, res.CutSeq, res.Watermark)
		} else {
			_, _ = fmt.Fprintf(a.Out, "已锁定 v%d：seq %d–%d（本次 %d 轮）→ 摘要 %d 字符，模型 %s，保留 seq %d 之后原文，水位 %d%%\n",
				res.LockedRowVersion, res.FromSeq, res.ToSeq, res.Turns, len([]rune(res.Summary.Content)), summaryModel(res), res.CutSeq, res.Watermark)
		}
		_, _ = fmt.Fprintf(a.Out, "压缩后发送估算: %d tokens%s\n", res.After, truncationMark(res))
		if res.Summary.Focus != "" {
			_, _ = fmt.Fprintf(a.Out, "焦点: %s\n", res.Summary.Focus)
		}
		if res.Fallback {
			_, _ = fmt.Fprintln(a.Out, "这次是兜底摘要：摘要模型失败，原文仍可用 /history 查看。")
		}
		return
	}
	_, _ = fmt.Fprintf(a.Out, "已压缩 seq %d–%d（本次 %d 轮）→ 摘要 %d 字符，模型 %s，保留 seq %d 之后原文\n",
		res.FromSeq, res.ToSeq, res.Turns, len([]rune(res.Summary.Content)), summaryModel(res), res.CutSeq)
	_, _ = fmt.Fprintf(a.Out, "压缩后发送估算: %d tokens%s\n", res.After, truncationMark(res))
	if res.Summary.Focus != "" {
		_, _ = fmt.Fprintf(a.Out, "焦点: %s\n", res.Summary.Focus)
	}
	if res.Fallback {
		_, _ = fmt.Fprintln(a.Out, "这次是兜底摘要：摘要模型失败，原文仍可用 /history 查看。")
	}
}

// truncationMark says when the summary itself had to be shortened.
func truncationMark(res compact.Result) string {
	if strings.Contains(res.Note, "截断") {
		return "（" + res.Note + "）"
	}
	return ""
}

// summaryModel names what wrote the summary, in the terms a reader can check.
func summaryModel(res compact.Result) string {
	if res.Summary.Model == "" {
		return "未知"
	}
	return res.Summary.Model
}

// printSummaryBanner shows the summary chain in force when a session resumes.
// The focus is part of it: "/history" is person-facing, and knowing that the
// earlier text was folded under a particular focus is what makes a surprising
// answer explainable.
//
// In event mode it prints the locked version line (design 3.5); without a
// locked version (compact_version 0) nothing is printed, so "v0" never shows.
// Legacy mode keeps the old wording.
func (a *App) printSummaryBanner(ctx context.Context) {
	if a.Compactor == nil || a.sessionID == "" {
		return
	}
	if !a.Compactor.IsLegacy() {
		a.printLockedBanner(ctx)
		return
	}
	summary, found, err := a.Compactor.Latest(ctx, a.sessionID)
	if err != nil || !found {
		return
	}
	focus := "无"
	if summary.Focus != "" {
		focus = summary.Focus
	}
	_, _ = fmt.Fprintf(a.Out, "已有摘要: seq %d–%d（%d 轮，焦点: %s，模型 %s）\n",
		summary.FromSeq, summary.ToSeq, summary.Turns, focus, summary.Model)
}

// printLockedBanner prints "锁定版本: v<N> · seq <from>–<to> · <N> 轮前锁定 ·
// 模型 <model> · 焦点: <focus|无>" for the locked version of the session.
func (a *App) printLockedBanner(ctx context.Context) {
	summary, found, err := a.Compactor.Locked(ctx, a.sessionID)
	if err != nil || !found {
		return
	}
	// A legacy tail (not yet adopted) has no version; the banner describes
	// the locked row, so show v0 only when nothing is locked yet.
	if summary.Version == 0 && !summary.LegacyTailPending {
		return
	}
	focus := "无"
	if summary.Focus != "" {
		focus = summary.Focus
	}
	line := fmt.Sprintf("锁定版本: v%d · seq %d–%d", summary.Version, summary.FromSeq, summary.ToSeq)
	if !summary.LockedAt.IsZero() {
		if d := time.Since(summary.LockedAt); d > 0 {
			line += fmt.Sprintf(" · %s前锁定", humanAgo(d))
		}
	}
	line += fmt.Sprintf(" · 模型 %s · 焦点: %s", summaryModelFromRow(summary), focus)
	_, _ = fmt.Fprintln(a.Out, line)
}

func summaryModelFromRow(s compact.Summary) string {
	if s.Model == "" {
		return "未知"
	}
	return s.Model
}

// humanAgo renders a duration the way the banner says "N 轮前锁定".
func humanAgo(d time.Duration) string {
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%d 小时", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
}

// parseCompactArgs splits "/compact [--fresh] [--no-cache] [focus...]". Only
// leading tokens are flags; everything else is the focus instruction.
func parseCompactArgs(line string) (fresh, noCache bool, focus string) {
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "/compact"))
	for {
		fields := strings.Fields(body)
		if len(fields) == 0 {
			return fresh, noCache, ""
		}
		switch fields[0] {
		case "--fresh":
			fresh = true
		case "--no-cache":
			noCache = true
		default:
			return fresh, noCache, strings.TrimSpace(body)
		}
		if len(fields) == 1 {
			return fresh, noCache, ""
		}
		body = strings.TrimSpace(body[len(fields[0]):])
	}
}

// compactTurns maps stored turns to the compactor's own type.
func compactTurns(turns []store.Turn) []compact.Turn {
	out := make([]compact.Turn, 0, len(turns))
	for _, turn := range turns {
		out = append(out, compact.Turn{
			ID:      turn.ID,
			Seq:     turn.Seq,
			Role:    turn.Role,
			Content: turn.Content,
		})
	}
	return out
}

// fromCompact maps a compactor window back to stored turns, so the rest of the
// transport keeps speaking in store.Turn.
func fromCompact(turns []compact.Turn) []store.Turn {
	out := make([]store.Turn, 0, len(turns))
	for _, turn := range turns {
		out = append(out, store.Turn{
			ID:      turn.ID,
			Seq:     turn.Seq,
			Role:    turn.Role,
			Content: turn.Content,
		})
	}
	return out
}

// SummaryStore adapts conversation_summary rows to the compactor's own types.
// internal/compact deliberately does not import the database layer: it is
// tested without one, and the mapping is two functions.
func SummaryStore(s *store.Store) compact.Store { return summaryStore{s: s} }

type summaryStore struct{ s *store.Store }

func (a summaryStore) LatestSummary(ctx context.Context, sessionID string) (compact.Summary, bool, error) {
	row, found, err := a.s.LatestSummary(ctx, sessionID)
	if err != nil {
		return compact.Summary{}, false, err
	}
	if !found {
		return compact.Summary{}, false, nil
	}
	return fromStoreSummary(row), true, nil
}

func (a summaryStore) AppendSummary(ctx context.Context, sessionID string, sum compact.Summary) (compact.Summary, error) {
	row, err := a.s.AppendSummary(ctx, sessionID, toStoreSummary(sum))
	if err != nil {
		return compact.Summary{}, err
	}
	return fromStoreSummary(row), nil
}

// LockedSummary, LegacyTail, AdoptLegacyTail, LockVersion and SessionVersion
// map the event-mode store methods to the compactor's own types.
func (a summaryStore) LockedSummary(ctx context.Context, sessionID string) (compact.Summary, bool, error) {
	row, found, err := a.s.LockedSummary(ctx, sessionID)
	if err != nil || !found {
		return compact.Summary{}, found, err
	}
	return fromStoreSummary(row), true, nil
}

func (a summaryStore) LegacyTail(ctx context.Context, sessionID string) (compact.Summary, bool, error) {
	row, found, err := a.s.LegacyTail(ctx, sessionID)
	if err != nil || !found {
		return compact.Summary{}, found, err
	}
	return fromStoreSummary(row), true, nil
}

func (a summaryStore) AdoptLegacyTail(ctx context.Context, sessionID string, expectLockedVersion, expectSessionVersion int) (compact.LockResult, bool, error) {
	res, adopted, err := a.s.AdoptLegacyTail(ctx, sessionID, expectLockedVersion, expectSessionVersion)
	if err != nil || !adopted {
		return compact.LockResult{}, adopted, mapStoreErr(err)
	}
	return compact.LockResult{Row: fromStoreSummary(res.Row), CompactVersion: res.CompactVersion}, true, nil
}

func (a summaryStore) LockVersion(ctx context.Context, sessionID string, req compact.LockRequest) (compact.LockResult, error) {
	row := req.New
	res, err := a.s.LockVersion(ctx, sessionID, store.LockRequest{
		ExpectedVersion:      req.ExpectedVersion,
		ExpectUnlock:         req.ExpectUnlock,
		ExpectSessionVersion: req.ExpectSessionVersion,
		New:                  toStoreSummary(row),
		Reason:               req.Reason,
	})
	if err != nil {
		return compact.LockResult{}, mapStoreErr(err)
	}
	return compact.LockResult{Row: fromStoreSummary(res.Row), CompactVersion: res.CompactVersion}, nil
}

func (a summaryStore) SessionVersion(ctx context.Context, sessionID string) (compact.SessionVersion, error) {
	sv, err := a.s.SessionVersion(ctx, sessionID)
	if err != nil {
		return compact.SessionVersion{}, err
	}
	out := compact.SessionVersion{
		CompactVersion:       sv.CompactVersion,
		CompactVersionReason: sv.CompactVersionReason,
	}
	if sv.CompactVersionAt != nil {
		out.CompactVersionAt = *sv.CompactVersionAt
	}
	if sv.LastSentVersion != nil {
		out.LastSentVersion = *sv.LastSentVersion
	}
	return out, nil
}

// mapStoreErr turns the store's conflict sentinels into the compactor's own.
func mapStoreErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrLockConflict):
		return fmt.Errorf("%w: %v", compact.ErrLockConflict, err)
	case errors.Is(err, store.ErrRecycleConflict):
		return fmt.Errorf("%w: %v", compact.ErrRecycleConflict, err)
	}
	return err
}

func fromStoreSummary(row store.Summary) compact.Summary {
	out := compact.Summary{
		ID:                row.ID,
		FromSeq:           row.FromSeq,
		ToSeq:             row.ToSeq,
		Content:           row.Content,
		Turns:             row.Turns,
		Focus:             row.Focus,
		Model:             row.Model,
		Supersedes:        row.Supersedes,
		Version:           row.Version,
		Locked:            row.Locked,
		LockedSlot:        row.LockedSlot,
		Kind:              row.Kind,
		InputHash:         row.InputHash,
		CacheKey:          row.CacheKey,
		PromptVersion:     row.PromptVersion,
		WatermarkPct:      row.WatermarkPct,
		FilesHash:         row.FilesHash,
		LegacyTailPending: row.LegacyTailPending,
		LockedBaseVersion: row.LockedBaseVersion,
	}
	if row.LockedAt != nil {
		out.LockedAt = *row.LockedAt
	}
	for _, s := range row.StubMap {
		out.StubMap = append(out.StubMap, compact.Stub{Seq: s.Seq, Text: s.Text})
	}
	return out
}

func toStoreSummary(sum compact.Summary) store.Summary {
	out := store.Summary{
		ID:            sum.ID,
		FromSeq:       sum.FromSeq,
		ToSeq:         sum.ToSeq,
		Content:       sum.Content,
		Turns:         sum.Turns,
		Focus:         sum.Focus,
		Model:         sum.Model,
		Supersedes:    sum.Supersedes,
		Version:       sum.Version,
		Locked:        sum.Locked,
		LockedSlot:    sum.LockedSlot,
		Kind:          sum.Kind,
		InputHash:     sum.InputHash,
		CacheKey:      sum.CacheKey,
		PromptVersion: sum.PromptVersion,
		WatermarkPct:  sum.WatermarkPct,
		FilesHash:     sum.FilesHash,
	}
	if !sum.LockedAt.IsZero() {
		t := sum.LockedAt
		out.LockedAt = &t
	}
	for _, s := range sum.StubMap {
		out.StubMap = append(out.StubMap, store.Stub{Seq: s.Seq, Text: s.Text})
	}
	return out
}
