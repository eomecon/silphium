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
	"errors"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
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
	reply, err := e.askErr(ctx, messages)
	if err != nil {
		e.logf("抽取请求失败: %v", err)
		return "", false
	}
	return reply, true
}

// askErr is ask with the reason kept. The per-turn path only needs to know that
// it failed (extraction is opportunistic), while archiving has to report why a
// session was skipped.
func (e *Extractor) askErr(ctx context.Context, messages []llm.Message) (string, error) {
	temperature := 0.0
	reply, err := e.Client.Complete(ctx, llm.Request{
		Model:       e.Model,
		Messages:    messages,
		Temperature: &temperature,
	})
	if err != nil {
		return "", fmt.Errorf("模型请求失败: %w", err)
	}
	if reply.Code != "" {
		return "", fmt.Errorf("模型拒绝: %s: %s", reply.Code, reply.Message)
	}
	return reply.Text, nil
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

// archivePrompt asks for one paragraph about the whole session plus at most
// three long-lived facts. It is deliberately not per-turn extraction: a
// week-old session mined turn by turn fills the candidate list with progress
// chatter, which is what buries the memories worth confirming.
const archivePrompt = `你是一个会话归档器。下面是一个即将被释放的对话的完整内容。请输出 JSON：

{
  "summary": "一段话总结这个会话讲了什么、做到了哪一步，不超过 200 字",
  "candidates": [
    {"scope": "person|project", "type": "preference|fact|decision|rule", "content": "一条长期有效的事实"}
  ]
}

要求：
- summary 必须写清「这个会话在做什么、进展到哪」，不要复述对话
- candidates 最多 3 条，只收长期有效的偏好、约定、决定
- 明确禁止收录「第 N 轮记录进度」「当前进行到第 X 步」这类过程记录
- 没有值得长期保留的就给空数组，不要凑数`

// archiveRetryPrompt is the one retry after an unparseable answer, same as the
// per-turn path: the failure mode is a wrapper, not a wrong idea.
const archiveRetryPrompt = "上面的输出不是合法的 JSON 对象。只输出 JSON 对象本身，不要任何解释。"

// rawArchive is the wire shape of the archive answer.
type rawArchive struct {
	Summary    string         `json:"summary"`
	Candidates []rawCandidate `json:"candidates"`
}

// ArchiveSummary condenses a whole session before its turns are released: one
// paragraph of what it was about, and at most three long-lived facts worth
// keeping.
//
// Unlike Candidates and FromTexts, a failure here is an error rather than an
// empty result: releasing a session without its summary and without saying so
// would lose the only record of what it was about.
func (e *Extractor) ArchiveSummary(ctx context.Context, turns []store.Turn) (string, []core.Candidate, error) {
	if e.Client == nil {
		return "", nil, errors.New("没有配置模型")
	}
	body := archiveTranscript(turns)
	if body == "" {
		return "", nil, errors.New("会话没有可归档的内容")
	}

	messages := []llm.Message{
		{Role: "system", Content: archivePrompt},
		{Role: "user", Content: body},
	}
	first, err := e.askErr(ctx, messages)
	if err != nil {
		return "", nil, err
	}
	summary, candidates, err := parseArchive(first)
	if err == nil {
		return summary, candidates, nil
	}
	e.logf("归档结果不是合法 JSON，重试一次: %v", err)

	retry := append(append([]llm.Message{}, messages...),
		llm.Message{Role: "assistant", Content: first},
		llm.Message{Role: "user", Content: archiveRetryPrompt})
	second, err := e.askErr(ctx, retry)
	if err != nil {
		return "", nil, err
	}
	summary, candidates, err = parseArchive(second)
	if err != nil {
		return "", nil, fmt.Errorf("归档结果解析失败: %w", err)
	}
	return summary, candidates, nil
}

// archiveTranscript renders the session the way a reader would: role, then what
// was said. Released turns are skipped — their placeholder is not content — and
// the whole body is capped so a huge session cannot blow the archive model's
// window (the export on disk keeps the full text).
func archiveTranscript(turns []store.Turn) string {
	var b strings.Builder
	for _, turn := range turns {
		content := strings.TrimSpace(turn.Content)
		if content == "" || strings.HasPrefix(content, "[已释放") {
			continue
		}
		role := turn.Role
		switch role {
		case "user":
			role = "用户"
		case "assistant":
			role = "助手"
		}
		fmt.Fprintf(&b, "%s：%s\n", role, content)
	}
	return truncate(b.String(), maxArchiveRunes)
}

// maxArchiveRunes bounds the transcript handed to the archive model. A session
// long enough to pass this is summarised from its head, which is where the
// intent is; the export keeps everything.
const maxArchiveRunes = 20000

// parseArchive decodes the object shape, tolerating the fence models add. An
// object with neither a summary nor candidates is a failure: something came back,
// but not an archive.
func parseArchive(text string) (string, []core.Candidate, error) {
	body := stripFence(text)
	if body == "" {
		return "", nil, errors.New("空回复")
	}
	var raw rawArchive
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return "", nil, err
	}
	summary := strings.TrimSpace(raw.Summary)
	candidates := normalizeCandidates(raw.Candidates)
	if summary == "" && len(candidates) == 0 {
		return "", nil, errors.New("回复里既没有 summary 也没有 candidates")
	}
	return truncate(summary, maxSummaryRunes), candidates, nil
}

// maxSummaryRunes caps the archived summary; the prompt asks for 200 characters
// and a model that ignores it should not be able to write a page into the row.
const maxSummaryRunes = 400

// normalizeCandidates shares the validation of the per-turn path: unknown scopes
// are dropped, unknown types fall back to fact, duplicates collapse. An archive
// may ask for at most three.
func normalizeCandidates(raw []rawCandidate) []core.Candidate {
	const maxArchiveCandidates = 3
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
			continue
		}
		switch typ {
		case "preference", "fact", "decision", "rule":
		default:
			typ = "fact"
		}
		content = truncate(content, maxContentRunes)
		key := scope + "|" + typ + "|" + content
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, core.Candidate{Scope: scope, Type: typ, Content: content})
		if len(out) == maxArchiveCandidates {
			break
		}
	}
	return out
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
