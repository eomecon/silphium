package core

import (
	"context"
	"errors"

	"github.com/eomecon/silphium/internal/llm"
)

// Chat is the default core: it turns the assembled context into one streaming
// model call and translates the reply into run events.
//
// It depends on the llm.Client interface, not on HTTP: the transport decides
// which endpoint the client points at, and tests drive a fake client.
type Chat struct {
	Client llm.Client
	// Memory supplies background for each turn. Nil means no recall: the run
	// still works, it just has no long-term memory.
	Memory Memory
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

	out := make(chan Event)
	go func() {
		defer close(out)
		s := newRunStream(in.RunID, out)

		if !s.emit(ctx, Event{Type: EventRunStart, State: RunRunning}) {
			s.abortEnd(ctx)
			return
		}

		chunks, err := c.Client.Stream(ctx, llm.Request{Messages: wireMessages(in, c.recall(ctx, in))})
		if err != nil {
			// The request never got as far as a stream. Report it like any other
			// upstream failure so the code and message can be stored.
			if ctx.Err() != nil {
				s.abortEnd(ctx)
				return
			}
			code, message := CodeUpstream, err.Error()
			s.emit(ctx, Event{Type: EventError, Code: code, Message: message})
			s.emit(ctx, Event{Type: EventRunEnd, State: RunFailed, Code: code, Message: message})
			return
		}

		for {
			select {
			case <-ctx.Done():
				s.abortEnd(ctx)
				return
			case chunk, ok := <-chunks:
				if !ok {
					// No Done chunk: the client stopped early. Never report done.
					// Cancellation and a closed stream can become ready at the
					// same instant, so the caller's intent wins over the guess.
					if ctx.Err() != nil {
						s.abortEnd(ctx)
						return
					}
					s.emit(ctx, Event{
						Type:    EventRunEnd,
						State:   RunAborted,
						Code:    CodeInternal,
						Message: "模型流在 done 之前关闭",
					})
					return
				}
				switch {
				case chunk.Code != "":
					s.emit(ctx, Event{Type: EventError, Code: chunk.Code, Message: chunk.Message})
					s.emit(ctx, Event{Type: EventRunEnd, State: RunFailed, Code: chunk.Code, Message: chunk.Message})
					return
				case chunk.Done:
					s.emit(ctx, Event{Type: EventRunEnd, State: RunDone})
					return
				case chunk.Text != "":
					if !s.emit(ctx, Event{Type: EventTextDelta, Text: chunk.Text}) {
						s.abortEnd(ctx)
						return
					}
				}
			}
		}
	}()

	return out, nil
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
	items, err := c.Memory.Recall(ctx, Query{Text: in.Text, Scopes: recallScopes, Limit: recallLimit})
	if err != nil {
		return nil
	}
	return items
}

// wireMessages is the conversation sent to the model: recalled memory first,
// then the replayed history, then the user line of this run. History arrives
// without the current turn, so the text is appended last.
func wireMessages(in Input, memories []Item) []llm.Message {
	out := make([]llm.Message, 0, len(in.History)+2)
	if message, ok := memoryMessage(memories); ok {
		out = append(out, llm.Message{Role: message.Role, Content: message.Content})
	}
	for _, message := range in.History {
		out = append(out, llm.Message{Role: message.Role, Content: message.Content})
	}
	if in.Text != "" {
		out = append(out, llm.Message{Role: "user", Content: in.Text})
	}
	return out
}
