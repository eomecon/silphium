package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/llm"
)

// DefaultMaxToolRounds bounds how many model/tool exchanges one run may have.
// Six is enough for a task that looks something up, acts, and checks the
// result; more than that is the model spinning.
const DefaultMaxToolRounds = 6

// Chat is the default core: it turns the assembled context into streaming
// model calls and translates the reply, including tool calls, into run events.
//
// It depends on the llm.Client interface, not on HTTP: the transport decides
// which endpoint the client points at, and tests drive a fake client.
type Chat struct {
	Client llm.Client
	// Memory supplies background for each turn. Nil means no recall: the run
	// still works, it just has no long-term memory.
	Memory Memory
	// Tools is the registry the model can call. Nil means the request carries
	// no tools at all, which is the v1 behaviour.
	Tools Tools
	// MaxToolRounds bounds the tool rounds of one run. Zero means
	// DefaultMaxToolRounds.
	MaxToolRounds int
}

// NewChat returns a core backed by a model client.
func NewChat(client llm.Client) *Chat {
	return &Chat{Client: client}
}

// Run implements Core.
//
// run.end has exactly three sources: a Done chunk, an error, or a cancellation.
// A channel that closes without Done is an aborted run, never a short but valid
// answer, because the transport stores whatever text it saw and would otherwise
// keep half a reply as a whole one.
func (c *Chat) Run(ctx context.Context, in Input) (<-chan Event, error) {
	if c.Client == nil {
		return nil, errors.New("core: 没有配置模型客户端")
	}
	if in.Executor != "" || in.SessionID != "" || in.TurnID != "" {
		ctx = llm.WithCallMeta(ctx, llm.CallMeta{
			Executor:  in.Executor,
			SessionID: in.SessionID,
			TurnID:    in.TurnID,
		})
	}

	out := make(chan Event)
	go func() {
		defer close(out)
		s := newRunStream(in.RunID, out)

		if !s.emit(ctx, Event{Type: EventRunStart, State: RunRunning}) {
			s.abortEnd(ctx)
			return
		}
		c.run(ctx, s, in)
	}()

	return out, nil
}

// run drives the conversation until the model answers without asking for a
// tool. History and memory are assembled once; each round appends the
// assistant's call and the tool result to the same message list, so the model
// sees its own trajectory.
func (c *Chat) run(ctx context.Context, s *runStream, in Input) {
	bg := c.background(ctx, s, in)
	// The snapshot is reported before the first model call: what was assembled
	// here is what this turn sends, and a transport that records it (and a
	// task_run that copies it) must have it even if the model then fails.
	if !c.reportInjected(ctx, s, bg.injected()) {
		s.abortEnd(ctx)
		return
	}
	msgs := wireMessages(in, bg)
	tools := c.toolSpecs()

	rounds := 0
	for {
		text, calls, stop := c.stream(ctx, s, msgs, tools)
		if stop {
			return
		}
		if len(calls) == 0 {
			s.emit(ctx, Event{Type: EventRunEnd, State: RunDone})
			return
		}
		if rounds >= c.maxToolRounds() {
			message := fmt.Sprintf("模型连续 %d 轮调用工具仍未给出答复，已停止", rounds)
			s.emit(ctx, Event{Type: EventError, Code: CodeToolRounds, Message: message})
			s.emit(ctx, Event{Type: EventRunEnd, State: RunFailed, Code: CodeToolRounds, Message: message})
			return
		}

		msgs = append(msgs, llm.Message{Role: "assistant", Content: text, ToolCalls: calls})
		for _, call := range calls {
			result, ok := c.execute(ctx, s, call)
			if !ok {
				s.abortEnd(ctx)
				return
			}
			msgs = append(msgs, llm.Message{Role: "tool", Content: result, ToolCallID: call.ID})
		}
		rounds++
	}
}

// maxToolRounds resolves the round limit.
func (c *Chat) maxToolRounds() int {
	if c.MaxToolRounds > 0 {
		return c.MaxToolRounds
	}
	return DefaultMaxToolRounds
}

// stream performs one model call and reports its text deltas.
//
// The returned text is what the model said in this round (possibly empty while
// calling tools), and calls is non-empty when it asked for tools. stop=true
// means the run has already ended and the caller must return; the terminal
// event has been emitted.
func (c *Chat) stream(ctx context.Context, s *runStream, msgs []llm.Message, tools []llm.Tool) (string, []llm.ToolCall, bool) {
	chunks, err := c.Client.Stream(ctx, llm.Request{Messages: msgs, Tools: tools})
	if err != nil {
		// The request never got as far as a stream. Report it like any other
		// upstream failure so the code and message can be stored.
		if ctx.Err() != nil {
			s.abortEnd(ctx)
			return "", nil, true
		}
		code, message := CodeUpstream, err.Error()
		s.emit(ctx, Event{Type: EventError, Code: code, Message: message})
		s.emit(ctx, Event{Type: EventRunEnd, State: RunFailed, Code: code, Message: message})
		return "", nil, true
	}

	var text strings.Builder
	var calls []llm.ToolCall
	for {
		select {
		case <-ctx.Done():
			s.abortEnd(ctx)
			return "", nil, true
		case chunk, ok := <-chunks:
			if !ok {
				// No Done chunk: the client stopped early. Never report done.
				// Cancellation and a closed stream can become ready at the
				// same instant, so the caller's intent wins over the guess.
				if ctx.Err() != nil {
					s.abortEnd(ctx)
					return "", nil, true
				}
				s.emit(ctx, Event{
					Type:    EventRunEnd,
					State:   RunAborted,
					Code:    CodeInternal,
					Message: "模型流在 done 之前关闭",
				})
				return "", nil, true
			}
			switch {
			case chunk.Code != "":
				s.emit(ctx, Event{Type: EventError, Code: chunk.Code, Message: chunk.Message})
				s.emit(ctx, Event{Type: EventRunEnd, State: RunFailed, Code: chunk.Code, Message: chunk.Message})
				return "", nil, true
			case chunk.Done:
				return text.String(), calls, false
			case len(chunk.ToolCalls) > 0:
				// The client delivers every call of a round in one chunk, so
				// there is nothing to merge here. A round with calls may have
				// streamed text as well; both are kept.
				calls = chunk.ToolCalls
			case chunk.Text != "":
				text.WriteString(chunk.Text)
				if !s.emit(ctx, Event{Type: EventTextDelta, Text: chunk.Text}) {
					s.abortEnd(ctx)
					return "", nil, true
				}
			}
		}
	}
}

// execute runs one tool call and reports it as tool.call + tool.result.
//
// A failure is never terminal: the reason goes back to the model as the tool
// result so it can try another approach. Only the channel being dead (the
// caller walked away) stops the loop, which is what ok=false means.
func (c *Chat) execute(ctx context.Context, s *runStream, call llm.ToolCall) (string, bool) {
	args := strings.TrimSpace(call.Arguments)
	if args == "" {
		// A tool without parameters often gets no arguments at all.
		args = "{}"
	}
	if !s.emit(ctx, Event{Type: EventToolCall, Payload: marshal(toolCallPayload{
		ID:        call.ID,
		Name:      call.Name,
		Arguments: summarize(args, argumentSummaryLimit),
	})}) {
		return "", false
	}

	output, err := c.invoke(ctx, call, args)
	ok := err == nil
	payload := toolResultPayload{
		ID:     call.ID,
		Name:   call.Name,
		OK:     ok,
		Output: summarize(output, outputSummaryLimit),
	}
	if !ok {
		payload.Output = summarize(err.Error(), outputSummaryLimit)
	}
	if !s.emit(ctx, Event{Type: EventToolResult, Payload: marshal(payload)}) {
		return "", false
	}

	if !ok {
		return "工具执行失败: " + err.Error(), true
	}
	return output, true
}

// invoke checks the call and hands it to the registry. Bad arguments and an
// unknown tool are failures like any other, reported to the model instead of
// taking the run down.
func (c *Chat) invoke(ctx context.Context, call llm.ToolCall, args string) (string, error) {
	switch {
	case call.Name == "":
		return "", errors.New("模型没有给出工具名")
	case !json.Valid([]byte(args)):
		return "", fmt.Errorf("参数不是合法的 JSON: %s", summarize(args, argumentSummaryLimit))
	case c.Tools == nil:
		return "", fmt.Errorf("没有注册任何工具，无法执行 %q", call.Name)
	}
	return c.Tools.Execute(ctx, call.Name, json.RawMessage(args))
}

// toolSpecs is the tool list sent with every request in this run. It is built
// once: the registry is fixed for the duration of a run.
func (c *Chat) toolSpecs() []llm.Tool {
	if c.Tools == nil {
		return nil
	}
	list := c.Tools.List()
	if len(list) == 0 {
		return nil
	}
	out := make([]llm.Tool, 0, len(list))
	for _, tool := range list {
		params := json.RawMessage(tool.Schema)
		if !json.Valid([]byte(tool.Schema)) {
			// A tool without a usable schema still has to be callable: an
			// object with no properties means "no arguments".
			params = defaultToolSchema
		}
		out = append(out, llm.Tool{
			Name:        tool.Name,
			Description: tool.Description,
			Parameters:  params,
		})
	}
	return out
}

// toolCallPayload is the JSON carried by a tool.call event. Arguments is a
// summary, never the whole value: an event row is for reading, and the full
// string is already on its way to the tool.
type toolCallPayload struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// toolResultPayload is the JSON carried by a tool.result event. OK is the
// machine-readable part; Output is either the result or the failure reason.
type toolResultPayload struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

const (
	argumentSummaryLimit = 300
	outputSummaryLimit   = 500
	// pinnedSkippedSummaryLimit keeps one skipped-rule line readable in the
	// terminal; the full text is still in the database.
	pinnedSkippedSummaryLimit = 80
)

var defaultToolSchema = json.RawMessage(`{"type":"object","properties":{}}`)

// summarize shortens s to limit runes for an event payload.
func summarize(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + "…"
}

// marshal turns a payload into raw JSON. The payloads here are plain structs of
// strings and bools, so encoding cannot fail; nil keeps the event storable
// instead of aborting on a condition that cannot happen.
func marshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// background is what the memory layer contributes to one prompt: the always-on
// pinned rows and the full-text hits for this input.
type background struct {
	// pinned goes in every turn, untouched by relevance.
	pinned []Item
	// recall is the full-text channel, with anything already in pinned removed.
	recall []Item
	// docs are knowledge-base snippets retrieved for this turn; they share the
	// background budget with recall.
	docs []DocHit
}

// background collects both memory channels for this turn.
//
// Order matters: pinned first, because it is the channel that must survive
// whatever the input says ("今天几号" still has to see the conventions), and it
// owns the dedupe — a row that is both pinned and matched belongs in the
// always-on block and nowhere else.
//
// Neither channel failing is a run failure: losing background is better than
// refusing to answer.
func (c *Chat) background(ctx context.Context, s *runStream, in Input) background {
	if c.Memory == nil {
		return background{recall: in.Memories, docs: in.Docs}
	}

	var bg background
	bg.docs = in.Docs
	kept, skipped, err := c.Memory.Pinned(ctx, pinnedBudget)
	if err == nil {
		bg.pinned = kept
	}
	if len(skipped) > 0 {
		c.reportSkippedPinned(ctx, s, skipped)
	}

	bg.recall = c.recall(ctx, in)
	return bg.withoutPinned()
}

// withoutPinned drops recalled rows that the always-on channel already shows.
func (bg background) withoutPinned() background {
	if len(bg.pinned) == 0 || len(bg.recall) == 0 {
		return bg
	}
	seen := make(map[string]struct{}, len(bg.pinned))
	for _, item := range bg.pinned {
		seen[item.ID] = struct{}{}
	}
	kept := bg.recall[:0]
	for _, item := range bg.recall {
		if _, dup := seen[item.ID]; dup {
			continue
		}
		kept = append(kept, item)
	}
	bg.recall = kept
	return bg
}

// injected is what actually entered the prompt, in the order it was rendered:
// pinned first, then recall. Only adopted rows are included, for the same reason
// the renderers skip the rest: a candidate is not sent to the model, so it must
// not be recorded as if it were.
func (bg background) injected() []Item {
	var out []Item
	for _, items := range [][]Item{bg.pinned, bg.recall} {
		for _, item := range items {
			if item.Status != "adopted" {
				continue
			}
			out = append(out, item)
		}
	}
	return out
}

// pinnedSkippedPayload is the JSON carried by a memory.pinned_skipped event.
// Content is shortened: the row is still in the database and /mem show has it.
type pinnedSkippedPayload struct {
	Items []pinnedSkippedItem `json:"items"`
}

type pinnedSkippedItem struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// reportSkippedPinned puts the rows the budget could not fit on the stream.
// Dropping a pinned rule quietly is the one thing the budget rule forbids: the
// human has to learn that the convention they pinned is not in force this turn.
func (c *Chat) reportSkippedPinned(ctx context.Context, s *runStream, skipped []Item) {
	payload := pinnedSkippedPayload{Items: make([]pinnedSkippedItem, 0, len(skipped))}
	for _, item := range skipped {
		payload.Items = append(payload.Items, pinnedSkippedItem{
			ID:      item.ID,
			Content: summarize(item.Content, pinnedSkippedSummaryLimit),
		})
	}
	s.emit(ctx, Event{Type: EventPinnedSkipped, Payload: marshal(payload)})
}

// injectedPayload is the JSON carried by a memory.injected event: the ids that
// entered the prompt, in render order. The content stays in the database; the
// record is a link, not a copy.
type injectedPayload struct {
	IDs []string `json:"ids"`
}

// reportInjected puts the injection snapshot on the stream. An empty snapshot
// emits nothing: no event already means "nothing was injected", and a row per
// turn saying so costs a write and reads no differently.
func (c *Chat) reportInjected(ctx context.Context, s *runStream, injected []Item) bool {
	if len(injected) == 0 {
		return true
	}
	payload := injectedPayload{IDs: make([]string, 0, len(injected))}
	for _, item := range injected {
		if item.ID == "" {
			continue
		}
		payload.IDs = append(payload.IDs, item.ID)
	}
	if len(payload.IDs) == 0 {
		return true
	}
	return s.emit(ctx, Event{Type: EventMemoryInjected, Payload: marshal(payload)})
}

// recall collects the memories that belong in this prompt. Input.Memories wins
// when the caller already recalled (a test or a replay); otherwise the query
// goes to the Memory implementation. A recall failure is not a run failure:
// losing background is better than refusing to answer.
func (c *Chat) recall(ctx context.Context, in Input) []Item {
	if len(in.Memories) > 0 {
		return in.Memories
	}
	if c.Memory == nil || in.Text == "" {
		return nil
	}
	items, err := c.Memory.Recall(ctx, Query{Text: in.Text, Scopes: recallScopes, Limit: recallLimit, Source: "chat"})
	if err != nil {
		return nil
	}
	return items
}

// wireMessages is the conversation sent to the model: the stable prefix first
// (always-on conventions, bound project directory, then the compacted digest),
// then the replayed history, then this run's dynamic background and user line
// last.
//
// Keeping recalled memories out of the stable prefix matters for prompt
// caching: recall changes every turn, so placing it early would invalidate the
// cached history that follows. Merging it into the final user message also
// avoids an out-of-place system message for providers that only accept system
// content at the start.
func wireMessages(in Input, bg background) []llm.Message {
	out := make([]llm.Message, 0, len(in.History)+4)
	if message, ok := pinnedMessage(bg.pinned); ok {
		out = append(out, llm.Message{Role: message.Role, Content: message.Content})
	}
	if message, ok := projectMessage(in.ProjectPath); ok {
		out = append(out, llm.Message{Role: message.Role, Content: message.Content})
	}
	if message, ok := summaryMessage(in.Summary); ok {
		out = append(out, llm.Message{Role: message.Role, Content: message.Content})
	}
	for _, message := range in.History {
		out = append(out, llm.Message{Role: message.Role, Content: message.Content})
	}
	userText := in.Text
	// Recalled memories and document snippets share one background block and
	// one budget; memories are charged first.
	bgText := ""
	if message, ok := memoryMessage(bg.recall); ok {
		bgText = message.Content
	}
	if message, ok := docMessage(bg.docs, docBudget(bgText)); ok {
		if bgText != "" {
			bgText += "\n\n" + message.Content
		} else {
			bgText = message.Content
		}
	}
	if bgText != "" {
		if userText != "" {
			userText = bgText + "\n\n" + userText
		} else {
			userText = bgText
		}
	}
	if userText != "" {
		out = append(out, llm.Message{Role: "user", Content: userText})
	}
	return out
}
