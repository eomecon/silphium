package cli

import (
	"context"
	"fmt"
	"strings"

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
	switch {
	case res.Skipped:
		return
	case res.Truncated:
		fmt.Fprintf(a.Out, "\033[2m%s\033[0m\n", res.Note)
	case res.Turns > 0:
		fmt.Fprintf(a.Out, "\033[2m上下文压缩：seq %d–%d（本次 %d 轮）→ 摘要 %d 字符，发送估算 %d → %d tokens（预算 %d），切点 seq %d%s\033[0m\n",
			res.FromSeq, res.ToSeq, res.Turns, len([]rune(res.Summary.Content)),
			res.Before, res.After, a.Compactor.TokenBudget(), res.CutSeq, noteSuffix(res))
	case res.Trimmed > 0:
		fmt.Fprintf(a.Out, "\033[2m上下文压缩：剪掉 %d 段工具输出，发送估算 %d → %d tokens（预算 %d）\033[0m\n",
			res.Trimmed, res.Before, res.After, a.Compactor.TokenBudget())
	}
}

// noteSuffix names the ladder rung in one phrase, or nothing on the normal path.
func noteSuffix(res compact.Result) string {
	var parts []string
	if res.Fallback {
		parts = append(parts, "兜底摘要")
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
// whether or not the budget is exceeded.
func (a *App) forceCompact(ctx context.Context, focus string) {
	if a.Compactor == nil {
		fmt.Fprintln(a.Out, "压缩未启用（echo 模式或没有配置模型）。")
		return
	}
	if a.sessionID == "" {
		fmt.Fprintln(a.Out, "没有进行中的会话，先 chat 再 /compact。")
		return
	}
	turns, err := a.Store.ReplayTurns(ctx, a.sessionID)
	if err != nil {
		fmt.Fprintf(a.Out, "读取会话失败: %v\n", err)
		return
	}

	res, err := a.Compactor.Prepare(ctx, a.sessionID, compactTurns(turns), true, focus)
	if err != nil {
		fmt.Fprintf(a.Out, "压缩失败: %v\n", err)
		return
	}

	fmt.Fprintf(a.Out, "压缩前发送估算: %d tokens（预算 %d，共 %d 轮可回放）\n",
		res.Before, a.Compactor.TokenBudget(), len(turns))
	if res.Truncated {
		fmt.Fprintf(a.Out, "%s\n", res.Note)
		return
	}
	if res.Turns == 0 {
		fmt.Fprintf(a.Out, "没有可压缩的中间段：%s\n", res.Note)
		return
	}
	fmt.Fprintf(a.Out, "已压缩 seq %d–%d（本次 %d 轮）→ 摘要 %d 字符，模型 %s，保留 seq %d 之后原文\n",
		res.FromSeq, res.ToSeq, res.Turns, len([]rune(res.Summary.Content)), summaryModel(res), res.CutSeq)
	fmt.Fprintf(a.Out, "压缩后发送估算: %d tokens%s\n", res.After, truncationMark(res))
	if res.Summary.Focus != "" {
		fmt.Fprintf(a.Out, "焦点: %s\n", res.Summary.Focus)
	}
	if res.Fallback {
		fmt.Fprintln(a.Out, "这次是兜底摘要：摘要模型失败，原文仍可用 /history 查看。")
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
func (a *App) printSummaryBanner(ctx context.Context) {
	if a.Compactor == nil || a.sessionID == "" {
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
	fmt.Fprintf(a.Out, "已有摘要: seq %d–%d（%d 轮，焦点: %s，模型 %s）\n",
		summary.FromSeq, summary.ToSeq, summary.Turns, focus, summary.Model)
}

// focusFromLine is the instruction part of "/compact 聚焦认证重构".
func focusFromLine(line string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "/compact"))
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
	return compact.Summary{
		ID:         row.ID,
		FromSeq:    row.FromSeq,
		ToSeq:      row.ToSeq,
		Content:    row.Content,
		Turns:      row.Turns,
		Focus:      row.Focus,
		Model:      row.Model,
		Supersedes: row.Supersedes,
	}, true, nil
}

func (a summaryStore) AppendSummary(ctx context.Context, sessionID string, sum compact.Summary) (compact.Summary, error) {
	row, err := a.s.AppendSummary(ctx, sessionID, store.Summary{
		FromSeq:    sum.FromSeq,
		ToSeq:      sum.ToSeq,
		Content:    sum.Content,
		Turns:      sum.Turns,
		Focus:      sum.Focus,
		Model:      sum.Model,
		Supersedes: sum.Supersedes,
	})
	if err != nil {
		return compact.Summary{}, err
	}
	return compact.Summary{
		ID:         row.ID,
		FromSeq:    row.FromSeq,
		ToSeq:      row.ToSeq,
		Content:    row.Content,
		Turns:      row.Turns,
		Focus:      row.Focus,
		Model:      row.Model,
		Supersedes: row.Supersedes,
	}, nil
}
