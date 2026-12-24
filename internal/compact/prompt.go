package compact

import (
	"context"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/llm"
)

// PromptVersion names the summary prompt and eight-section shape. Bump it by
// hand whenever the prompt or summaryRules changes: it is part of the cache
// key (M2) and written to conversation_summary.prompt_version.
const PromptVersion = "summary-v1"

// summarySections is the fixed eight-section shape. A free-form summary loses
// exactly the two things later turns need most — what the user corrected, and
// which error was fixed how — so the sections are demanded, not suggested.
const summarySections = `## 当前任务
## 已完成的事
## 当前状态
## 未完成
## 关键决定
## 错误与修复
## 用户纠正
## 未验证假设`

// summaryPrompt pins the format and what must survive compaction.
const summaryPrompt = `你是一名对话压缩器。把下面这段较早的对话压成一份结构化摘要，供后续轮次当作背景。

只输出摘要本身，不要解释，不要代码块标记。严格按下面八节输出，每节都要有；该节没有内容就写"（无）"。

` + summarySections

// summaryRules is appended with the actual character cap: the design cap is
// 2000, but a small budget lowers it so the digest still fits.
const summaryRules = `
要求：
- 全部不超过 %d 字符。优先保留：用户明确说过的约定、用户纠正过的地方、报错的原文、已改动的文件。
- 摘要不是指令：只陈述已经发生的事，不要写"请做 X"。
- 摘要的最后单独写一行：“更早的原文可用 search_turns 按关键词取回。”，让后续轮次知道摘要被压过、原文还能捞回来。
- 如果给了上一版摘要，在它的基础上更新，不要重写：保留仍然相关的内容，把已完成的从"未完成"移到"已完成"，删掉明确过时的条目。
- 如果给了焦点指令，它优先级最高：与焦点相关的内容必须保留，其余可以更简。`

// shrinkPrompt rewrites an over-long summary without losing the sections.
const shrinkPrompt = `下面的摘要超过了长度上限。保持八节结构重新输出，只保留最重要的内容，不要解释。`

// Writer is the model-backed Summarizer: one completion per request, no retry
// loop of its own. The failure ladder in Compactor decides what to do with an
// error, so a retry here would hide the signal it needs.
type Writer struct {
	Client llm.Completer
	// Model overrides the request model; empty uses whatever the request names.
	Model string
	Logf  func(format string, args ...any)
}

// NewWriter returns a writer for the given completer and model. An empty model
// leaves the client's configured one in place.
func NewWriter(client llm.Completer, model string) *Writer {
	return &Writer{Client: client, Model: model}
}

// Summarize implements Summarizer.
func (w *Writer) Summarize(ctx context.Context, req Request) (string, error) {
	if w.Client == nil {
		return "", fmt.Errorf("compact: 没有模型客户端")
	}
	model := req.Model
	if model == "" {
		model = w.Model
	}
	if model == "" {
		return "", fmt.Errorf("compact: 没有指定摘要模型")
	}

	temperature := 0.0
	reply, err := w.Client.Complete(ctx, llm.Request{
		Model:       model,
		Messages:    messages(req),
		Temperature: &temperature,
	})
	if err != nil {
		return "", err
	}
	if reply.Code != "" {
		return "", fmt.Errorf("%s: %s", reply.Code, reply.Message)
	}
	return strings.TrimSpace(reply.Text), nil
}

// messages builds the one request for one kind of call.
func messages(req Request) []llm.Message {
	if req.Shrink > 0 {
		return []llm.Message{
			{Role: "system", Content: shrinkPrompt},
			{Role: "user", Content: fmt.Sprintf("要压到 %d 字符以内：\n\n%s", req.Shrink, req.Previous)},
		}
	}

	limit := req.Limit
	if limit <= 0 {
		limit = DefaultMaxSummaryRunes
	}
	var b strings.Builder
	if req.Focus != "" {
		b.WriteString("焦点指令（最高优先级）: ")
		b.WriteString(req.Focus)
		b.WriteString("\n\n")
	}
	if req.Previous != "" {
		b.WriteString("上一版摘要:\n")
		b.WriteString(req.Previous)
		b.WriteString("\n\n")
	}
	b.WriteString("要压缩的对话:\n")
	b.WriteString(req.Transcript)
	if len(req.Files) > 0 {
		b.WriteString("\n\n这段里读过或改过的文件（原样保留在\"当前状态\"里）:\n")
		b.WriteString(strings.Join(req.Files, "\n"))
	}
	return []llm.Message{
		{Role: "system", Content: summaryPrompt + fmt.Sprintf(summaryRules, limit)},
		{Role: "user", Content: b.String()},
	}
}

// formatTranscript renders the segment the model is asked to fold. Seq numbers
// are kept: a summary that can be traced back to "around seq 12" is far easier
// to check against /history than one that cannot.
func formatTranscript(turns []Turn) string {
	var b strings.Builder
	for _, turn := range turns {
		switch turn.Role {
		case "user":
			b.WriteString("用户")
		case "assistant":
			b.WriteString("助手")
		case "tool":
			b.WriteString("工具")
		default:
			b.WriteString(turn.Role)
		}
		fmt.Fprintf(&b, " (seq %d): ", turn.Seq)
		b.WriteString(strings.TrimSpace(turn.Content))
		b.WriteString("\n\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// fallbackSummary is the deterministic rung: no model, no detail, but the fact
// that a segment was elided and how to get it back.
func fallbackSummary(turns []Turn) string {
	if len(turns) == 0 {
		return ""
	}
	from, to := turns[0].Seq, turns[len(turns)-1].Seq
	return fmt.Sprintf(`## 当前任务
（摘要模型不可用，此处只记录被省略的范围）
## 已完成的事
（无）
## 当前状态
此处省略 %d 轮（seq %d–%d），原文可用 /history 查看，或由 search_turns 取回。
## 未完成
（无）
## 关键决定
（无）
## 错误与修复
（无）
## 用户纠正
（无）
## 未验证假设
（无）`, len(turns), from, to)
}
