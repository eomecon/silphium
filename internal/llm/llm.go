// Package llm is the model client layer: one request in, a stream of chunks out.
//
// It speaks the OpenAI-compatible dialect over HTTP, which is what the local
// gateway serves. It knows nothing about sessions, storage or the terminal, and
// it deliberately has no retry loop: a failed stream is reported as an error
// chunk with a code, and deciding what to do about it belongs to the caller.
package llm

import (
	"context"
	"encoding/json"
	"strconv"
	"time"
)

// Client is the whole contract the upper layers see. The returned error only
// covers a request that never started (bad arguments, no connection); anything
// that goes wrong after the stream opens arrives as a Chunk carrying Code and
// Message, so it can be written to the database as-is.
type Client interface {
	Stream(ctx context.Context, req Request) (<-chan Chunk, error)
}

// Request is one streaming completion request.
type Request struct {
	Messages    []Message
	Model       string   // empty means the client's configured model
	Temperature *float64 // nil leaves the server default alone
	// Tools advertises callable functions. Empty sends no tools field at all.
	Tools []Tool
	// ToolChoice is passed through as-is; empty means "auto" whenever Tools is
	// set, which lets the model decide by itself.
	ToolChoice string
}

// Message is one entry of the conversation sent to the model.
type Message struct {
	Role    string // system | user | assistant | tool
	Content string
	// ToolCalls is what the assistant asked for. Only assistant messages carry
	// it; it is replayed so the model can see its own earlier calls.
	ToolCalls []ToolCall
	// ToolCallID links a role=tool result back to the call it answers.
	ToolCallID string
}

// ToolCall is one function call requested by the model.
//
// Arguments is the raw JSON the model produced, already re-assembled from its
// stream fragments. It is deliberately left as a string: parsing belongs to the
// caller, happens exactly once, and an invalid value must be reportable instead
// of turning into a dead call.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Tool describes one function offered to the model.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage // JSON Schema object
}

// Chunk is one item of the reply stream. The last chunk of a clean run has
// Done set; an error chunk has Code set and closes the stream.
//
// Only delta.content ever lands in Text. Provider reasoning/thinking fields are
// dropped at parse time: they are neither shown to the user nor stored.
//
// A reply that asks for tools arrives as one chunk carrying ToolCalls, right
// before Done, because the fragments cannot be interpreted until the stream
// ends. A chunk that carries tool calls may have an empty Text: that is a
// complete reply, not a failure.
type Chunk struct {
	Text      string
	ToolCalls []ToolCall
	Done      bool
	Code      string
	Message   string
}

// Error codes reported through Chunk.Code. HTTP status codes take the form
// "HTTP_<status>" and are built with StatusCode.
const (
	// CodeStreamTruncated means the connection ended before [DONE]. A stream
	// that stops mid-sentence is a failure, never a short but valid answer.
	CodeStreamTruncated = "stream_truncated"
	// CodeStreamBroken means the stream could not be read or parsed.
	CodeStreamBroken = "stream_broken"
	// CodeUpstreamError means the gateway reported an error inside the stream.
	CodeUpstreamError = "upstream_error"
	// CodeTimeout means the request deadline fired before the stream finished.
	CodeTimeout = "timeout"
)

// StatusCode maps an HTTP status to the code carried by the error chunk.
func StatusCode(status int) string {
	return "HTTP_" + strconv.Itoa(status)
}

// DefaultTimeout is the default idle timeout for a streaming request: connect,
// wait for headers, and the gap between incoming chunks. It is reset whenever
// data arrives, so a slow but progressing answer is never cut off. A
// non-streaming request (Complete) uses it as a whole-request deadline.
const DefaultTimeout = 120 * time.Second
