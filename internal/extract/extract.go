// Package extract turns one finished exchange into memory candidates.
//
// It runs a small, cheap model with a narrow prompt and expects a strict JSON
// array back. Extraction is opportunistic: it is never allowed to interrupt a
// conversation, so every failure (bad endpoint, bad JSON twice, a model that
// writes prose) ends in an empty result and a log line, not an error.
package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
)

// DefaultModel is a fast, cheap model that the local gateway serves. Extraction
// judges short text; it does not need the model that answers the user.
const DefaultModel = "deepseek-v4.1-flash"

// maxContentRunes caps one candidate. Anything longer is a summary of the whole
// answer, not a memory.
const maxContentRunes = 500

// Extractor proposes candidates. Logf is optional: nil keeps it silent apart
// from what the caller prints.
type Extractor struct {
	Client llm.Completer
	Model  string
	Logf   func(format string, args ...any)
}

// New returns an extractor for the given completer and model.
func New(client llm.Completer, model string) *Extractor {
	if model == "" {
		model = DefaultModel
	}
	return &Extractor{Client: client, Model: model}
}

// systemPrompt pins the format and the bar for what counts as a memory. The
// examples are pair-shaped on purpose: they show that small talk yields [].
const systemPrompt = `你从一段对话里抽取值得长期记住的事实。只输出 JSON 数组，不要解释，不要代码块标记。

每个元素：{"scope": "person" 或 "project", "type": "preference" 或 "fact" 或 "decision", "content": "一句陈述，中文，不超过 60 字"}
scope 的用法：person 是关于用户本人的偏好、习惯、约定；project 是关于某个项目的事实或决定。
只抽取用户明确说出、以后还用得上的东西；寒暄、临时请求、助手的自我描述都不要。
没有值得记的就输出 []。

示例输入：用户：我们约定所有中文文档用中文标点。助手：好的。
示例输出：[{"scope":"person","type":"preference","content":"中文文档统一使用中文标点"}]

示例输入：用户：今天天气不错。助手：是呀。
示例输出：[]`

// retryPrompt is appended after an unparseable answer. One retry catches the
// common failure of a model wrapping JSON in prose or fences.
const retryPrompt = "上面的输出不是合法的 JSON 数组。只输出 JSON 数组本身，不要任何解释。"

// rawCandidate is the wire shape the model is asked for.
type rawCandidate struct {
	Scope   string `json:"scope"`
	Type    string `json:"type"`
	Content string `json:"content"`
}

// Candidates implements the extraction contract: user text plus the assistant
// reply in, at most a handful of candidates out. The turn id is left for the
// caller to fill in, because only the transport knows which row was just
// written.
func (e *Extractor) Candidates(ctx context.Context, userText, reply string) []core.Candidate {
	if e.Client == nil || strings.TrimSpace(reply) == "" {
		return nil
	}
	messages := []llm.Message{
		{Role: "system", Content: systemPrompt},
		{Role: "user", Content: "用户：" + userText + "\n\n助手：" + reply},
	}
	return e.candidatesFrom(ctx, messages)
}

// preCompressPrompt asks for the facts of a segment that is about to leave the
// context. It is the same JSON shape as a per-turn extraction, but the input is
// a whole transcript rather than one exchange, and the bar is "what would a
// later turn still need", not "what was just said".
const preCompressPrompt = `下面是一段较早的对话，它马上会被压缩成摘要并从上下文里移除。请在移除前，从中抽取值得长期记住的事实。只输出 JSON 数组，不要解释，不要代码块标记。

每个元素：{"scope": "person" 或 "project", "type": "preference" 或 "fact" 或 "decision", "content": "一句陈述，中文，不超过 60 字"}
只抽取用户明确说过的约定、偏好、决定，以及以后还用得上的项目事实；助手的推断、寒暄、过程叙述都不要。
没有值得记的就输出 []。`

// FromTexts extracts candidates from text that is about to be folded into a
// summary (the on_pre_compress hook). texts are joined with newlines; the
// compactor passes one formatted transcript. Same discipline as Candidates:
// strict JSON, one retry, silence on failure.
func (e *Extractor) FromTexts(ctx context.Context, texts []string) []core.Candidate {
	if e.Client == nil {
		return nil
	}
	body := strings.TrimSpace(strings.Join(texts, "\n"))
	if body == "" {
		return nil
	}
	messages := []llm.Message{
		{Role: "system", Content: preCompressPrompt},
		{Role: "user", Content: body},
	}
	return e.candidatesFrom(ctx, messages)
}

// candidatesFrom runs one extraction request and its single JSON retry. Both
// entry points share it so the retry and the strict-parse rules stay in one
// place.
func (e *Extractor) candidatesFrom(ctx context.Context, messages []llm.Message) []core.Candidate {
	first, ok := e.ask(ctx, messages)
	if !ok {
		return nil
	}
	if candidates, err := parse(first); err == nil {
		return candidates
	} else {
		e.logf("抽取结果不是合法 JSON，重试一次: %v", err)
	}

	// One retry: show the bad answer back and ask for the array only.
	retry := append(append([]llm.Message{}, messages...),
		llm.Message{Role: "assistant", Content: first},
		llm.Message{Role: "user", Content: retryPrompt})
	second, ok := e.ask(ctx, retry)
	if !ok {
		return nil
	}
	candidates, err := parse(second)
	if err != nil {
		e.logf("第二次抽取仍然不是合法 JSON，丢弃这一轮: %v", err)
		return nil
	}
	return candidates
}

// ask performs one completion and reports whether a usable body came back.
func (e *Extractor) ask(ctx context.Context, messages []llm.Message) (string, bool) {
	temperature := 0.0
	reply, err := e.Client.Complete(ctx, llm.Request{
		Model:       e.Model,
		Messages:    messages,
		Temperature: &temperature,
	})
	if err != nil {
		e.logf("抽取请求失败: %v", err)
		return "", false
	}
	if reply.Code != "" {
		e.logf("抽取被上游拒绝: %s: %s", reply.Code, reply.Message)
		return "", false
	}
	return reply.Text, true
}

// parse turns the model's answer into candidates. It is strict about the shape
// and forgiving about the wrapper: fences and prose around one array are
// stripped, everything else is a failure.
func parse(text string) ([]core.Candidate, error) {
	body := stripFence(text)
	if body == "" {
		return nil, fmt.Errorf("空回复")
	}
	var raw []rawCandidate
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return nil, err
	}

	out := make([]core.Candidate, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, item := range raw {
		scope := strings.ToLower(strings.TrimSpace(item.Scope))
		typ := strings.ToLower(strings.TrimSpace(item.Type))
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		if scope != "person" && scope != "project" {
			continue // an unknown scope has nowhere to go
		}
		switch typ {
		case "preference", "fact", "decision":
		default:
			typ = "fact" // a vague label is still a memory; keep its text
		}
		content = truncate(content, maxContentRunes)
		key := scope + "|" + typ + "|" + content
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, core.Candidate{Scope: scope, Type: typ, Content: content})
	}
	return out, nil
}

// stripFence removes a ```...``` wrapper, which models add despite the prompt.
func stripFence(text string) string {
	body := strings.TrimSpace(text)
	if !strings.HasPrefix(body, "```") {
		return body
	}
	if idx := strings.IndexByte(body, '\n'); idx >= 0 {
		body = body[idx+1:]
	}
	body = strings.TrimSuffix(strings.TrimSpace(body), "```")
	return strings.TrimSpace(body)
}

func truncate(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

func (e *Extractor) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}
