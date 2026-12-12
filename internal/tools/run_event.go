package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/core"
)

// eventOutputLimit bounds the command output kept in one run_event row, as
// runes. heron hands over the raw output unclipped, so one `cat` of a large
// file would otherwise become a multi-megabyte row. The head and the tail are
// kept because the tail is where a failure usually explains itself.
const eventOutputLimit = 16 * 1024

// heron event kinds, as documented on heron.Event.
const (
	kindAssistant = "assistant"
	kindTool      = "tool"
	kindExit      = "exit"
)

// runEventType maps a heron event kind to the run_event.type it is stored
// as. The second value is false for the kinds that are not stored.
//
//   - assistant → tool.call: the model asked for commands; they have not run
//     yet, which is exactly what a call is.
//   - tool → tool.result: the output of the commands asked for above.
//   - exit → tool.result: the outcome of the whole run, which is the result
//     of the exec_task call. It is kept because heron's exit status
//     (Submitted, LimitsExceeded, TimeExceeded, ConfirmRejected,
//     RepeatedFormatError, Error) is finer than task_run.status, which only
//     has done / failed / aborted.
//   - system, user → not stored. system is the same rendered prompt for
//     every run. user is the rendered task, already on task_run.instruction,
//     or heron's corrective message after an unusable reply, which heron's
//     Event does not mark as such; its outcome shows up in the exit status.
//   - done → not stored. It summarizes "status= steps= cost=", all of which
//     the exit row and task_run already hold.
//
// The schema allows seven types and this mapping only produces tool.call and
// tool.result; heron's own kind is always kept in payload.kind, so nothing is
// lost by the mapping.
func runEventType(kind string) (string, bool) {
	switch kind {
	case kindAssistant:
		return string(core.EventToolCall), true
	case kindTool, kindExit:
		return string(core.EventToolResult), true
	}
	return "", false
}

// runEventOf turns one heron event into the run_event type and payload it is
// stored as. ok is false when the kind is not stored.
func runEventOf(kind, detail string) (eventType string, payload json.RawMessage, ok bool) {
	eventType, ok = runEventType(kind)
	if !ok {
		return "", nil, false
	}
	var body any
	switch kind {
	case kindAssistant:
		text, commands := splitAssistantDetail(detail)
		if commands == nil {
			commands = []string{}
		}
		body = toolCallEvent{Kind: kind, Text: text, Commands: commands}
	case kindTool:
		body = toolOutputEvent{Kind: kind, Output: clip(detail, eventOutputLimit)}
	default:
		body = runExitEvent{Kind: kind, Status: detail}
	}
	// The payloads are plain structs of strings, so this cannot fail; the
	// fallback only keeps the row storable if that ever changes.
	raw, err := json.Marshal(body)
	if err != nil {
		return eventType, json.RawMessage(fmt.Sprintf(`{"kind":%q}`, kind)), true
	}
	return eventType, raw, true
}

// The payload of each stored kind. Kind is heron's Event.Kind on all three,
// so a row can be read without knowing the type mapping.

// toolCallEvent is an assistant event: the model's text and the commands
// heron is about to run, in order.
type toolCallEvent struct {
	Kind     string   `json:"kind"`
	Text     string   `json:"text"`
	Commands []string `json:"commands"`
}

// toolOutputEvent is a tool event: the raw output of the command(s).
//
// There is no exit code: heron's Event carries only the output text, and the
// per-command return code stays inside heron's message bookkeeping.
type toolOutputEvent struct {
	Kind   string `json:"kind"`
	Output string `json:"output"`
}

// runExitEvent is the exit event: heron's exit status of the whole run.
type runExitEvent struct {
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

// splitAssistantDetail separates the model's text from the commands heron
// appended to it as "$ <command>" lines. Only the first line of a command
// carries the marker, so a multi-line command continues until the next one.
func splitAssistantDetail(detail string) (text string, commands []string) {
	lines := strings.Split(detail, "\n")
	cut := len(lines)
	for i, line := range lines {
		if strings.HasPrefix(line, "$ ") {
			cut = i
			break
		}
	}
	text = strings.TrimSpace(strings.Join(lines[:cut], "\n"))
	for _, line := range lines[cut:] {
		if strings.HasPrefix(line, "$ ") {
			commands = append(commands, strings.TrimPrefix(line, "$ "))
		} else if len(commands) > 0 {
			commands[len(commands)-1] += "\n" + line
		}
	}
	return text, commands
}

// clip shortens s to limit runes, keeping the head and the tail and marking
// the elision with the number of runes dropped.
func clip(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	half := limit / 2
	return string(runes[:half]) +
		fmt.Sprintf("\n…（已截断，省略 %d 字符）\n", len(runes)-2*half) +
		string(runes[len(runes)-half:])
}
