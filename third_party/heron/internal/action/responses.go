package action

import "github.com/eomecon/heron/internal/jsonx"
import "strings"
import "github.com/eomecon/heron/internal/msg"

// ResponsesTool is the flat tool schema the Responses API expects:
// name/description/parameters at the top level, with no nested "function" key.
func ResponsesTool() map[string]any {
	return map[string]any{
		"type":        "function",
		"name":        "bash",
		"description": "Execute a bash command",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The bash command to execute",
				},
			},
			"required": []string{"command"},
		},
	}
}

// ParseResponses pulls function calls out of a Responses API output array.
// The shape differs from chat/completions: name and arguments sit at the top
// level of a "function_call" item, and the id is call_id.
func ParseResponses(items []map[string]any) ([]map[string]any, string) {
	calls := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if t, _ := item["type"].(string); t == "function_call" {
			calls = append(calls, item)
		}
	}
	if len(calls) == 0 {
		return nil, "No tool calls found in the response. Every response MUST include at least one tool call."
	}
	actions := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		errMsg := strings.Builder{}
		args := map[string]any{}
		rawArgs, _ := call["arguments"].(string)
		if rawArgs != "" {
			if e := jsonx.Unmarshal([]byte(rawArgs), &args); e != nil {
				errMsg.WriteString("Error parsing tool call arguments: " + e.Error() + ".")
			}
		}
		name, _ := call["name"].(string)
		if name != "bash" {
			errMsg.WriteString("Unknown tool '" + name + "'.")
		}
		command, ok := args["command"].(string)
		if !ok || command == "" {
			errMsg.WriteString("Missing 'command' argument in bash tool call.")
		}
		if errMsg.Len() > 0 {
			return nil, strings.TrimSpace(errMsg.String())
		}
		// call_id is what a function_call_output must reference.
		id, _ := call["call_id"].(string)
		if id == "" {
			id, _ = call["id"].(string)
		}
		actions = append(actions, map[string]any{"command": command, "tool_call_id": id})
	}
	return actions, ""
}

// FormatResponsesObservation renders one output as a function_call_output item.
// Human-issued commands become a plain user message, as upstream does.
func FormatResponsesObservation(action map[string]any, out map[string]any) msg.Message {
	text := observationText(out)
	extra := map[string]any{
		"raw_output":     out["output"],
		"returncode":     out["returncode"],
		"exception_info": out["exception_info"],
	}
	if id, ok := action["tool_call_id"].(string); ok && id != "" {
		m := msg.Message{
			"type":    "function_call_output",
			"call_id": id,
			"output":  text,
			"extra":   extra,
		}
		return m
	}
	return msg.Message{
		"type":    "message",
		"role":    "user",
		"content": []any{map[string]any{"type": "input_text", "text": text}},
		"extra":   extra,
	}
}

// FlattenMessages turns the stored conversation into Responses API input items.
// A stored response object is expanded into its output items, which is how a
// stateless call replays history; everything else is passed through minus extra.
func FlattenMessages(msgs []msg.Message) []any {
	out := make([]any, 0, len(msgs)*2)
	for _, m := range msgs {
		if obj, _ := m["object"].(string); obj == "response" {
			// output is []map[string]any in memory and []any after a JSON round
			// trip, so both shapes have to be accepted here.
			switch items := m["output"].(type) {
			case []map[string]any:
				for _, item := range items {
					out = append(out, stripExtraMap(item))
				}
			case []any:
				for _, item := range items {
					out = append(out, stripExtraAny(item))
				}
			}
			continue
		}
		// m is a named map type, so an assertion to map[string]any would fail;
		// convert explicitly or extra leaks into the request body.
		out = append(out, stripExtraMap(map[string]any(m)))
	}
	return out
}

func stripExtraMap(m map[string]any) map[string]any {
	clean := make(map[string]any, len(m))
	for k, val := range m {
		if k == "extra" {
			continue
		}
		clean[k] = val
	}
	return clean
}

func stripExtraAny(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	clean := make(map[string]any, len(m))
	for k, val := range m {
		if k == "extra" {
			continue
		}
		clean[k] = val
	}
	return clean
}
