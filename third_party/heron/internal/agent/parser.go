package agent

import "github.com/eomecon/heron/internal/action"
import "github.com/eomecon/heron/internal/model"
import "github.com/eomecon/heron/internal/msg"

// ActionParser turns one assistant message into executable actions.
// Upstream keeps this inside the model; here it is a separate seam so the two
// protocols can be swapped without touching the loop.
type ActionParser interface {
	// Parse returns actions, plus an error message when the reply is unusable.
	Parse(m msg.Message) ([]map[string]any, string)
	// Observe renders one execution result in this protocol's message shape.
	Observe(action map[string]any, out map[string]any) msg.Message
	// ErrorMsg renders a corrective turn in this protocol's message shape.
	ErrorMsg(text string) msg.Message
	// Name is recorded in the trajectory.
	Name() string
}

// ToolcallParser reads native function calls (the default protocol).
type ToolcallParser struct{}

func (ToolcallParser) Name() string {
	return "toolcall"
}

func (ToolcallParser) Parse(m msg.Message) ([]map[string]any, string) {
	return action.Parse(model.ToolCalls(m))
}

func (ToolcallParser) Observe(a map[string]any, out map[string]any) msg.Message {
	return action.FormatObservation(a, out)
}

func (ToolcallParser) ErrorMsg(text string) msg.Message {
	return msg.NewMessage("user", text, map[string]any{"interrupt_type": "FormatError"})
}

// TextParser reads a fenced ```mswea_bash_command block from plain content.
type TextParser struct {
	proto *action.TextProtocol
}

// NewTextParser builds a parser from a regex; empty means the default pattern.
func NewTextParser(pattern string) (*TextParser, error) {
	p, err := action.NewTextProtocol(pattern)
	if err != nil {
		return nil, err
	}
	return &TextParser{proto: p}, nil
}

func (t *TextParser) Name() string {
	return "text"
}

func (t *TextParser) Parse(m msg.Message) ([]map[string]any, string) {
	actions, errMsg, _ := t.proto.Parse(m.ContentString())
	return actions, errMsg
}

// Observe is identical to the toolcall shape: the reply is plain text, but the
// observation still answers a tool call by id when one exists.
func (t *TextParser) Observe(a map[string]any, out map[string]any) msg.Message {
	return action.FormatObservation(a, out)
}

func (t *TextParser) ErrorMsg(text string) msg.Message {
	return msg.NewMessage("user", text, map[string]any{"interrupt_type": "FormatError"})
}

// ResponsesParser reads function_call items from a Responses API output array.
type ResponsesParser struct{}

func (ResponsesParser) Name() string {
	return "responses"
}

func (ResponsesParser) Parse(m msg.Message) ([]map[string]any, string) {
	items, _ := m["output"].([]map[string]any)
	return action.ParseResponses(items)
}

func (ResponsesParser) Observe(a map[string]any, out map[string]any) msg.Message {
	return action.FormatResponsesObservation(a, out)
}

// ErrorMsg uses the Responses input-message shape: type "message" with a
// content part list, which is what the endpoint accepts as input.
func (ResponsesParser) ErrorMsg(text string) msg.Message {
	return msg.Message{
		"type":    "message",
		"role":    "user",
		"content": []any{map[string]any{"type": "input_text", "text": text}},
		"extra":   map[string]any{"interrupt_type": "FormatError"},
	}
}
