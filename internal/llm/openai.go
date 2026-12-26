package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// maxLine bounds one SSE line. A content delta of a few hundred KB is already
// absurd; anything larger is a broken upstream and should fail loudly rather
// than exhaust memory.
const maxLine = 1 << 20

// errorBodyLimit is how much of a non-2xx response body is kept as the message.
// Gateways put the useful line at the front; the rest is usually HTML noise.
const errorBodyLimit = 500

// OpenAI is a Client for an OpenAI-compatible endpoint (the local gateway, or
// any provider speaking the same dialect).
type OpenAI struct {
	cfg  Config
	http *http.Client
}

// NewOpenAI returns a client for cfg. Configuration problems are reported by
// Stream, which is where the values are first used.
func NewOpenAI(cfg Config) *OpenAI {
	return &OpenAI{cfg: cfg, http: &http.Client{}}
}

// chatPayload is the request body. Field order follows the usual examples so a
// request dump stays readable.
type chatPayload struct {
	Model         string        `json:"model"`
	Messages      []wireMessage `json:"messages"`
	Stream        bool          `json:"stream"`
	StreamOptions streamOptions `json:"stream_options"`
	Temperature   *float64      `json:"temperature,omitempty"`
	Tools         []wireTool    `json:"tools,omitempty"`
	ToolChoice    string        `json:"tool_choice,omitempty"`
}

// streamOptions asks for a final usage frame. The local gateway accepts it (and
// answers with choices: []), so the usage-only frame is parsed by readStream.
type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

// wireToolCall is the tool_calls form of an assistant message being replayed.
type wireToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"` // always "function"
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // a JSON string, not an object
}

// wireTool advertises one function in the request.
type wireTool struct {
	Type     string       `json:"type"` // always "function"
	Function wireToolSpec `json:"function"`
}

type wireToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// streamFrame is one data: line of the reply. Only delta.content and
// delta.tool_calls are decoded. reasoning_content is left out on purpose: it
// must never reach Text, a log or the database, and a field that is never
// decoded cannot leak.
type streamFrame struct {
	Choices []struct {
		Delta struct {
			Content   string             `json:"content"`
			ToolCalls []toolCallFragment `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage   `json:"usage"`
	Error *streamError `json:"error"`
}

// toolCallFragment is one piece of a tool call. Providers split a single call
// across frames: the id usually arrives once, the name may be split too, and
// arguments is a JSON string that only makes sense once every piece is joined.
// Index says which call a fragment belongs to; parallel calls interleave.
type toolCallFragment struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type streamError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// Stream implements Client.
//
// The POST happens on the calling goroutine so that a dead endpoint or a bad
// argument is a plain returned error. Everything after the headers — status
// errors, truncation, cancellation — is delivered on the channel, whose closing
// always means "this stream is over".
func (c *OpenAI) Stream(ctx context.Context, req Request) (<-chan Chunk, error) {
	model := req.Model
	if model == "" {
		model = c.cfg.Model
	}
	switch {
	case c.cfg.BaseURL == "":
		return nil, errors.New("llm: 未配置 base URL")
	case model == "":
		return nil, errors.New("llm: 未指定 model")
	case len(req.Messages) == 0:
		return nil, errors.New("llm: 消息列表为空")
	}

	body, err := json.Marshal(c.payload(model, req))
	if err != nil {
		return nil, fmt.Errorf("llm: 编码请求失败: %w", err)
	}
	trace := traceFromContext(ctx, model, c.cfg.BaseURL, body)

	timeout := c.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	// Timeout is an idle timeout: it bounds connecting, waiting for headers,
	// and any gap between body reads. A model that keeps emitting tokens can
	// stream for as long as it needs; one that stalls still fails after
	// timeout. A wall-clock deadline would cut a legitimate long answer.
	reqCtx, cancel := context.WithCancel(ctx)
	var timedOut atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		timedOut.Store(true)
		cancel()
	})

	url := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		timer.Stop()
		cancel()
		message := fmt.Sprintf("llm: 构造请求失败: %v", err)
		trace.finish("error", "bad_request", message, "", nil)
		return nil, fmt.Errorf("llm: 构造请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		timer.Stop()
		cancel()
		if ctxErr := ctx.Err(); ctxErr != nil {
			trace.finish("canceled", "canceled", "请求已取消", "", nil)
			return nil, fmt.Errorf("llm: 请求已取消: %w", ctxErr)
		}
		if timedOut.Load() {
			trace.finish("error", CodeTimeout, "连接超时", "", nil)
			return nil, fmt.Errorf("llm: 连接 %s 超时（%v 内无响应）", c.cfg.BaseURL, timeout)
		}
		message := fmt.Sprintf("连接 %s 失败: %v", c.cfg.BaseURL, err)
		trace.finish("error", "connection", message, "", nil)
		return nil, fmt.Errorf("llm: 连接 %s 失败: %w", c.cfg.BaseURL, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg := readErrorBody(resp.Body)
		_ = resp.Body.Close()
		timer.Stop()
		cancel()
		if trace != nil {
			trace.call.HTTPStatus = resp.StatusCode
			trace.responseLine(msg)
			trace.finish("error", StatusCode(resp.StatusCode), msg, "", nil)
		}
		out := make(chan Chunk, 1)
		out <- Chunk{Code: StatusCode(resp.StatusCode), Message: msg}
		close(out)
		return out, nil
	}

	// Headers arrived; give the first body read a full idle window.
	timer.Reset(timeout)
	if trace != nil {
		trace.call.HTTPStatus = resp.StatusCode
	}

	out := make(chan Chunk)
	go func() {
		defer close(out)
		defer cancel()
		defer timer.Stop()
		defer func() { _ = resp.Body.Close() }()
		c.readStream(streamState{
			out:      out,
			caller:   ctx, // cancelled here means nobody is listening any more
			req:      reqCtx,
			timedOut: &timedOut,
			timeout:  timeout,
			trace:    trace,
			body: &idleReader{
				r:       resp.Body,
				timer:   timer,
				timeout: timeout,
			},
		})
	}()
	return out, nil
}

// idleReader resets the request watchdog whenever bytes arrive from upstream.
// That is what turns the fixed request timeout into an idle timeout: only a
// stalled stream reaches the deadline.
type idleReader struct {
	r       io.Reader
	timer   *time.Timer
	timeout time.Duration
}

func (ir *idleReader) Read(p []byte) (int, error) {
	n, err := ir.r.Read(p)
	if n > 0 {
		ir.timer.Reset(ir.timeout)
	}
	return n, err
}

// streamState is one open response body being turned into chunks. The two
// contexts are kept apart because they mean different things: caller
// cancellation closes the stream silently, a watchdog timeout is an error the
// consumer must see.
type streamState struct {
	out      chan<- Chunk
	caller   context.Context
	req      context.Context
	timedOut *atomic.Bool
	timeout  time.Duration
	trace    *callTrace
	body     io.Reader
}

func (c *OpenAI) payload(model string, req Request) chatPayload {
	msgs := make([]wireMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		msg := wireMessage{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		for _, call := range m.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, wireToolCall{
				ID:   call.ID,
				Type: "function",
				Function: wireFunction{
					Name:      call.Name,
					Arguments: call.Arguments,
				},
			})
		}
		msgs = append(msgs, msg)
	}
	payload := chatPayload{
		Model:         model,
		Messages:      msgs,
		Stream:        true,
		StreamOptions: streamOptions{IncludeUsage: true},
		Temperature:   req.Temperature,
	}
	if len(req.Tools) > 0 {
		payload.Tools = make([]wireTool, 0, len(req.Tools))
		for _, tool := range req.Tools {
			payload.Tools = append(payload.Tools, wireTool{
				Type:     "function",
				Function: wireToolSpec(tool),
			})
		}
		// Auto is the only sane default: the whole point is letting the model
		// decide when a tool is needed.
		payload.ToolChoice = req.ToolChoice
		if payload.ToolChoice == "" {
			payload.ToolChoice = "auto"
		}
	}
	return payload
}

// readStream turns the SSE body into chunks. It returns when the stream ends in
// any way; the caller closes the channel.
func (c *OpenAI) readStream(s streamState) {
	scanner := bufio.NewScanner(s.body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxLine)

	// Tool call fragments are buffered until [DONE]: only the joined arguments
	// string is a JSON document, so nothing useful can be emitted earlier.
	var pending toolCallBuffer
	status, code, message := "ok", "", ""
	finishReason := ""
	defer func() {
		s.trace.finish(status, code, message, finishReason, pending.calls())
	}()

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		s.trace.responseLine(line)
		// Blank lines separate events; "event:" names the event type and ":"
		// starts a comment (some gateways send keep-alives that way).
		if line == "" || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, ":") {
			continue
		}
		data, ok := sseData(line)
		if !ok || data == "" {
			continue
		}
		if data == "[DONE]" {
			if calls := pending.calls(); len(calls) > 0 {
				if !s.send(Chunk{ToolCalls: calls}) {
					status, code, message = s.stopOutcome()
					return
				}
			}
			if !s.send(Chunk{Done: true}) {
				status, code, message = s.stopOutcome()
			}
			return
		}

		var frame streamFrame
		if err := json.Unmarshal([]byte(data), &frame); err != nil {
			status, code, message = "error", CodeStreamBroken, "解析 SSE 数据失败: "+err.Error()
			s.send(Chunk{Code: code, Message: message})
			return
		}
		if frame.Error != nil {
			status, code, message = "error", CodeUpstreamError, upstreamMessage(*frame.Error)
			s.send(Chunk{Code: code, Message: message})
			return
		}
		if frame.Usage != nil {
			s.trace.usage(frame.Usage.canonical())
		}
		// A usage-only frame carries no choices; nothing to stream.
		if len(frame.Choices) == 0 {
			continue
		}
		if reason := frame.Choices[0].FinishReason; reason != "" {
			finishReason = reason
		}
		delta := frame.Choices[0].Delta
		if len(delta.ToolCalls) > 0 {
			s.trace.firstToken()
		}
		for _, fragment := range delta.ToolCalls {
			pending.add(fragment)
		}
		if delta.Content != "" {
			s.trace.firstToken()
			s.trace.recordDelta(delta.Content)
			if !s.send(Chunk{Text: delta.Content}) {
				status, code, message = s.stopOutcome()
				return
			}
		}
	}

	if s.caller.Err() != nil {
		status, code, message = "canceled", "canceled", "请求已取消"
		return // the caller walked away before its deadline; stay quiet
	}
	if (s.timedOut != nil && s.timedOut.Load()) || s.req.Err() != nil {
		status, code, message = "error", CodeTimeout, "请求超过 "+s.timeout.String()+" 未收到新数据"
		s.send(Chunk{Code: code, Message: message})
		return
	}
	if err := scanner.Err(); err != nil {
		status, code, message = "error", CodeStreamBroken, "读取流失败: "+err.Error()
		s.send(Chunk{Code: code, Message: message})
		return
	}
	// A body that ends without [DONE] is a broken stream, not a finished reply.
	// Reporting it as Done would store half an answer as a whole one.
	status, code, message = "error", CodeStreamTruncated, "流在 [DONE] 之前结束"
	s.send(Chunk{Code: code, Message: message})
}

// stopOutcome explains why a send could not complete, for the debug trace.
func (s streamState) stopOutcome() (string, string, string) {
	if s.caller.Err() != nil {
		return "canceled", "canceled", "请求已取消"
	}
	if (s.timedOut != nil && s.timedOut.Load()) || s.req.Err() != nil {
		return "error", CodeTimeout, "请求超过 " + s.timeout.String() + " 未收到新数据"
	}
	return "canceled", "canceled", "消费者已停止读取"
}

// send hands one chunk to the consumer, giving up as soon as it stops reading.
func (s streamState) send(ch Chunk) bool {
	select {
	case s.out <- ch:
		return true
	case <-s.caller.Done():
		return false
	case <-s.req.Done():
		// The deadline fired while nobody was reading. Still make one
		// immediate attempt so a slow consumer gets the error as well.
		select {
		case s.out <- ch:
			return true
		default:
			return false
		}
	}
}

// toolCallBuffer joins tool call fragments by index. Fragments of several calls
// can interleave, so the map is keyed by index and the order is kept separately
// for a stable result.
type toolCallBuffer struct {
	order []int
	byIdx map[int]*ToolCall
}

func (b *toolCallBuffer) add(f toolCallFragment) {
	if b.byIdx == nil {
		b.byIdx = make(map[int]*ToolCall)
	}
	call, ok := b.byIdx[f.Index]
	if !ok {
		call = &ToolCall{}
		b.byIdx[f.Index] = call
		b.order = append(b.order, f.Index)
	}
	// id and name normally arrive whole, but a provider is free to repeat or
	// split them; appending only the non-empty pieces handles both.
	if f.ID != "" {
		call.ID = f.ID
	}
	call.Name += f.Function.Name
	call.Arguments += f.Function.Arguments
}

// calls returns the assembled calls in index order. Arguments stay unparsed:
// one invalid call must not cost the others, and the caller decides what to do
// with a broken JSON string.
func (b *toolCallBuffer) calls() []ToolCall {
	if len(b.order) == 0 {
		return nil
	}
	order := append([]int(nil), b.order...)
	sort.Ints(order)
	out := make([]ToolCall, 0, len(order))
	for _, idx := range order {
		out = append(out, *b.byIdx[idx])
	}
	return out
}

// sseData returns the payload of a "data:" line.
func sseData(line string) (string, bool) {
	const prefix = "data:"
	if !strings.HasPrefix(line, prefix) {
		return "", false
	}
	return strings.TrimSpace(strings.TrimPrefix(line, prefix)), true
}

// readErrorBody keeps the first errorBodyLimit bytes of a failed response. The
// useful message is at the front; the rest is usually HTML noise.
func readErrorBody(body io.Reader) string {
	b, err := io.ReadAll(io.LimitReader(body, errorBodyLimit))
	msg := strings.TrimSpace(string(b))
	switch {
	case msg == "" && err != nil:
		return "读响应体失败: " + err.Error()
	case msg == "":
		return "上游没有返回响应体"
	}
	return msg
}

// upstreamMessage flattens the error object some gateways send mid-stream.
func upstreamMessage(e streamError) string {
	detail := e.Message
	if e.Type != "" {
		detail += " (" + e.Type + ")"
	}
	if code, ok := e.Code.(string); ok && code != "" {
		detail += " [" + code + "]"
	}
	if detail == "" {
		return "上游在流中报告了错误"
	}
	return detail
}
