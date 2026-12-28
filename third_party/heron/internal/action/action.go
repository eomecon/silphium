package action

import "strings"

import "github.com/eomecon/heron/internal/jsonx"
import "github.com/eomecon/heron/internal/msg"

// ToolCall is the slice of a provider tool call we act on.
type ToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Parse turns tool calls into actions, or returns the error text to feed back.
// One bad call rejects the whole batch, matching upstream behavior.
func Parse(calls []ToolCall) ([]map[string]any, string) {
	if len(calls) == 0 {
		return nil, "No tool calls found in the response. Every response MUST include at least one tool call."
	}
	actions := make([]map[string]any, 0, len(calls))
	for _, tc := range calls {
		var errMsg strings.Builder
		args := map[string]any{}
		if tc.Function.Arguments != "" {
			e := jsonx.Unmarshal([]byte(tc.Function.Arguments), &args)
			if e != nil {
				errMsg.WriteString("Error parsing tool call arguments: " + e.Error() + ".")
			}
		}
		if tc.Function.Name != "bash" {
			errMsg.WriteString("Unknown tool '" + tc.Function.Name + "'.")
		}
		command, ok := args["command"].(string)
		if !ok || command == "" {
			errMsg.WriteString("Missing 'command' argument in bash tool call.")
		}
		if errMsg.Len() > 0 {
			return nil, strings.TrimSpace(errMsg.String())
		}
		actions = append(actions, map[string]any{"command": command, "tool_call_id": tc.ID})
	}
	return actions, ""
}

// FormatObservation renders one output as the message the model reads next.
// Long output is clipped head+tail so a runaway command cannot blow the context.
func FormatObservation(action map[string]any, out map[string]any) msg.Message {
	text := observationText(out)
	m := msg.NewMessage("tool", text, nil)
	if id, ok := action["tool_call_id"].(string); ok && id != "" {
		m["tool_call_id"] = id
	} else {
		// Human-issued command: the model reads it as a plain user turn.
		m["role"] = "user"
	}
	return m.WithExtra("raw_output", out["output"]).
		WithExtra("returncode", out["returncode"]).
		WithExtra("exception_info", out["exception_info"])
}

const (
	// ClipLimit is the total budget before head/tail clipping kicks in.
	ClipLimit = 10000
	// ClipHalf is what survives from each end.
	ClipHalf = 5000
)

func observationText(out map[string]any) string {
	raw, _ := out["output"].(string)
	rc, _ := out["returncode"].(int)
	exc, _ := out["exception_info"].(string)

	body := map[string]any{}
	if len(raw) < ClipLimit {
		body["returncode"] = rc
		body["output"] = raw
	} else {
		body["returncode"] = rc
		body["output_head"] = head(raw, ClipHalf)
		body["output_tail"] = tail(raw, ClipHalf)
		body["elided_chars"] = len(raw) - ClipLimit
		body["warning"] = "Output too long."
	}
	if exc != "" {
		body["exception_info"] = exc
	}
	b, _ := jsonx.MarshalIndent(body, "", "  ")
	return string(b)
}

func head(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
