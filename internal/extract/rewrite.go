package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
)

// This file holds the two prompts that are not "extract from one exchange":
// rewriting a cluster during /mem tidy, and concluding a finished task run.
//
// Both reuse the same discipline as Candidates: a strict JSON answer, one retry
// when the model wraps it in prose, and silence (never an error the caller has
// to handle mid-turn) when it fails twice.

// mergePrompt asks for one sentence covering every member. The failure mode to
// avoid is invention: a rewrite that adds a fact none of the members stated is
// worse than the duplicate it replaced, because it looks confirmed.
const mergePrompt = `你要把几条意思相近的记忆合并成一条。只输出 JSON 对象，不要解释，不要代码块标记。

格式：{"content": "合并后的一句陈述，中文，不超过 60 字"}
要求：
- 保留每一条里的事实与限定条件，不要丢限定词；
- 不要添加任何原文没有的信息，不要推测；
- 如果几条互相矛盾，保留最后（最新）那条的说法；
- 用陈述句，不要写"以上几条"之类的元信息。

示例输入：
- 中文文档统一使用中文标点
- 所有中文文档要用全角标点
- 中文文档的标点统一为中文标点符号
示例输出：{"content":"中文文档统一使用全角标点符号"}`

// conclusionPrompt asks for the conclusion of a finished task, not its
// narrative. A run's log is long and mostly process; what belongs in memory is
// the end state a later turn would need.
const conclusionPrompt = `你从一次已完成的任务里抽取值得长期记住的结论。只输出 JSON 数组，不要解释，不要代码块标记。

每个元素：{"scope": "project", "type": "decision" 或 "fact", "content": "一句陈述，中文，不超过 60 字"}
只写结论：改了什么、最终状态是什么。
不要写过程：跑了哪些命令、看过哪些文件、试错经过都不算。
如果这次执行没有留下值得记住的结论（只是查询、只是跑测试没改动），输出 []。

示例输入：
指令：把 README 的安装步骤改成 curl 一行安装
状态：done
最后输出：README.md 已更新，安装步骤改为 curl 一行
示例输出：[{"scope":"project","type":"decision","content":"README 的安装步骤使用 curl 一行安装"}]

示例输入：
指令：跑一下 go test 看看现在的状态
状态：done
最后输出：ok github.com/eomecon/silphium/internal/memory
示例输出：[]`

// Merge rewrites one near-duplicate cluster into a single statement. It reports
// false when the model could not be used: the caller then leaves the cluster
// alone rather than writing a worse row.
func (e *Extractor) Merge(ctx context.Context, contents []string, scope, typ string) (string, bool) {
	if e.Client == nil || len(contents) == 0 {
		return "", false
	}
	var input strings.Builder
	fmt.Fprintf(&input, "分组：%s/%s\n以下是 %d 条：\n", scope, typ, len(contents))
	for _, content := range contents {
		input.WriteString("- ")
		input.WriteString(strings.TrimSpace(content))
		input.WriteString("\n")
	}

	messages := []llm.Message{
		{Role: "system", Content: mergePrompt},
		{Role: "user", Content: input.String()},
	}
	first, ok := e.ask(ctx, messages)
	if !ok {
		return "", false
	}
	if content, err := parseContent(first); err == nil {
		return content, true
	} else {
		e.logf("合并结果不是合法 JSON，重试一次: %v", err)
	}

	retry := append(append([]llm.Message{}, messages...),
		llm.Message{Role: "assistant", Content: first},
		llm.Message{Role: "user", Content: retryPrompt})
	second, ok := e.ask(ctx, retry)
	if !ok {
		return "", false
	}
	content, err := parseContent(second)
	if err != nil {
		e.logf("第二次合并仍然不是合法 JSON，跳过这一簇: %v", err)
		return "", false
	}
	return content, true
}

// Conclusion turns one finished task run into at most one candidate. Only the
// conclusion enters the prompt: instruction, terminal status, and the tail of
// the output. The full trajectory is exactly what must not become memory.
func (e *Extractor) Conclusion(ctx context.Context, instruction, status, output string) []core.Candidate {
	if e.Client == nil || strings.TrimSpace(instruction) == "" {
		return nil
	}
	input := fmt.Sprintf("指令：%s\n状态：%s\n最后输出：%s",
		strings.TrimSpace(instruction), status, truncate(strings.TrimSpace(output), conclusionOutputRunes))

	messages := []llm.Message{
		{Role: "system", Content: conclusionPrompt},
		{Role: "user", Content: input},
	}
	first, ok := e.ask(ctx, messages)
	if !ok {
		return nil
	}
	candidates, err := parse(first)
	if err == nil {
		return capConclusions(candidates)
	}
	e.logf("结论抽取不是合法 JSON，重试一次: %v", err)

	retry := append(append([]llm.Message{}, messages...),
		llm.Message{Role: "assistant", Content: first},
		llm.Message{Role: "user", Content: retryPrompt})
	second, ok := e.ask(ctx, retry)
	if !ok {
		return nil
	}
	candidates, err = parse(second)
	if err != nil {
		e.logf("第二次结论抽取仍然不是合法 JSON，丢弃这次: %v", err)
		return nil
	}
	return capConclusions(candidates)
}

// conclusionOutputRunes bounds the output tail shown to the model. The end of a
// run is where the result is; the middle is the log.
const conclusionOutputRunes = 800

// capConclusions keeps one conclusion. A task has one end state; several rows
// per run is how the candidate queue filled up in the first place.
func capConclusions(candidates []core.Candidate) []core.Candidate {
	if len(candidates) == 0 {
		return nil
	}
	return candidates[:1]
}

// parseContent reads the {"content": ...} shape the merge prompt asks for.
func parseContent(text string) (string, error) {
	body := stripFence(text)
	if body == "" {
		return "", fmt.Errorf("空回复")
	}
	var raw struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return "", err
	}
	content := strings.TrimSpace(raw.Content)
	if content == "" {
		return "", fmt.Errorf("content 为空")
	}
	return truncate(content, maxContentRunes), nil
}
