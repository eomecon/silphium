package protocol

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

var errStreamEnd = errors.New("stream end")

type StreamWriter interface {
	SetMeta(id, model string)
	Write(Chunk) error
	Finish(finish string, usage *Usage) error
	Error(message string) error
}

func NewStreamWriter(client string, w http.ResponseWriter, model string) (StreamWriter, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("streaming not supported")
	}
	sw := &sseWriter{w: w, f: flusher}
	switch client {
	case Anthropic:
		return newAnthropicStream(sw, model), nil
	case Responses:
		return newResponsesStream(sw, model), nil
	default:
		return newChatStream(sw, model), nil
	}
}

type sseWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func (s *sseWriter) sendEvent(name string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if name != "" {
		if _, err := fmt.Fprintf(s.w, "event: %s\n", name); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", b); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func (s *sseWriter) sendRaw(data string) error {
	if _, err := fmt.Fprintf(s.w, "data: %s\n\n", data); err != nil {
		return err
	}
	s.f.Flush()
	return nil
}

func ParseStream(upstream string, r io.Reader, emit func(Chunk) error) (StreamResult, error) {
	if upstream == Anthropic {
		return parseAnthropicStream(r, emit)
	}
	return parseOpenAIStream(r, emit)
}

func readSSE(r io.Reader, emit func(event string, data []byte) error) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var event string
	var data []byte
	flush := func() error {
		if len(data) == 0 {
			event = ""
			return nil
		}
		payload := data
		ev := event
		event = ""
		data = nil
		return emit(ev, payload)
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, found := strings.Cut(line, ":")
		if !found {
			field = line
			value = ""
		}
		if strings.HasPrefix(value, " ") {
			value = value[1:]
		}
		switch field {
		case "event":
			event = value
		case "data":
			if len(data) == 0 {
				data = []byte(value)
			} else {
				data = append(data, '\n')
				data = append(data, value...)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return flush()
}

func parseOpenAIStream(r io.Reader, emit func(Chunk) error) (StreamResult, error) {
	var res StreamResult
	err := readSSE(r, func(_ string, data []byte) error {
		if strings.TrimSpace(string(data)) == "[DONE]" {
			return errStreamEnd
		}
		var up struct {
			ID      string          `json:"id"`
			Model   string          `json:"model"`
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					EncryptedContent string `json:"encrypted_content"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *openAIUsageJSON `json:"usage"`
		}
		if err := json.Unmarshal(data, &up); err != nil {
			return err
		}
		if len(up.Error) > 0 && strings.TrimSpace(string(up.Error)) != "null" {
			msg := extractErrorMessage(data)
			if msg == "" {
				msg = "upstream stream error"
			}
			return errors.New(msg)
		}
		if up.ID != "" {
			res.ID = up.ID
		}
		if up.Model != "" {
			res.Model = up.Model
		}
		chunk := Chunk{ID: res.ID, Model: res.Model}
		if len(up.Choices) > 0 {
			choice := up.Choices[0]
			chunk.Content = choice.Delta.Content
			chunk.Reasoning = choice.Delta.ReasoningContent
			if chunk.Reasoning == "" {
				chunk.Reasoning = choice.Delta.Reasoning
			}
			chunk.ReasoningSignature = choice.Delta.EncryptedContent
			for _, tc := range choice.Delta.ToolCalls {
				chunk.ToolCalls = append(chunk.ToolCalls, ToolCallDelta{
					Index:     tc.Index,
					ID:        tc.ID,
					Type:      tc.Type,
					Name:      tc.Function.Name,
					Arguments: tc.Function.Arguments,
				})
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				res.FinishReason = normalizeOpenAIFinish(*choice.FinishReason)
			}
		}
		if up.Usage != nil {
			u := up.Usage.canonical()
			res.Usage = &u
		}
		if chunk.Content != "" || chunk.Reasoning != "" || chunk.ReasoningSignature != "" || len(chunk.ToolCalls) > 0 {
			if err := emit(chunk); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, errStreamEnd) {
		err = nil
	}
	return res, err
}

func parseAnthropicStream(r io.Reader, emit func(Chunk) error) (StreamResult, error) {
	var res StreamResult
	var inputTokens, outputTokens, cacheRead, cacheCreate int
	var toolSeq int
	toolIndexes := make(map[int]int)
	sawUsage := false
	err := readSSE(r, func(_ string, data []byte) error {
		var envelope struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			return err
		}
		switch envelope.Type {
		case "message_start":
			var ev struct {
				Message struct {
					ID    string             `json:"id"`
					Model string             `json:"model"`
					Usage anthropicUsageJSON `json:"usage"`
				} `json:"message"`
			}
			if err := json.Unmarshal(data, &ev); err != nil {
				return err
			}
			res.ID = ev.Message.ID
			res.Model = ev.Message.Model
			u := ev.Message.Usage
			inputTokens = u.InputTokens
			outputTokens = u.OutputTokens
			cacheRead = u.CacheReadInputTokens
			cacheCreate = u.CacheCreationInputTokens
			if inputTokens > 0 || outputTokens > 0 || cacheRead > 0 || cacheCreate > 0 {
				sawUsage = true
			}
		case "content_block_start":
			var ev struct {
				Index        int `json:"index"`
				ContentBlock struct {
					Type     string          `json:"type"`
					Text     string          `json:"text"`
					Thinking string          `json:"thinking"`
					ID       string          `json:"id"`
					Name     string          `json:"name"`
					Input    json.RawMessage `json:"input"`
				} `json:"content_block"`
			}
			if err := json.Unmarshal(data, &ev); err != nil {
				return err
			}
			chunk := Chunk{ID: res.ID, Model: res.Model}
			switch ev.ContentBlock.Type {
			case "text":
				chunk.Content = ev.ContentBlock.Text
			case "thinking":
				chunk.Reasoning = ev.ContentBlock.Thinking
			case "tool_use":
				idx := toolSeq
				toolSeq++
				toolIndexes[ev.Index] = idx
				args := ""
				if raw := strings.TrimSpace(string(ev.ContentBlock.Input)); raw != "" && raw != "null" && raw != "{}" {
					args = raw
				}
				chunk.ToolCalls = []ToolCallDelta{{
					Index:     idx,
					ID:        ev.ContentBlock.ID,
					Type:      "function",
					Name:      ev.ContentBlock.Name,
					Arguments: args,
				}}
			}
			if chunk.Content != "" || chunk.Reasoning != "" || chunk.ReasoningSignature != "" || len(chunk.ToolCalls) > 0 {
				return emit(chunk)
			}
		case "content_block_delta":
			var ev struct {
				Index int `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					Thinking    string `json:"thinking"`
					Signature   string `json:"signature"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			if err := json.Unmarshal(data, &ev); err != nil {
				return err
			}
			chunk := Chunk{ID: res.ID, Model: res.Model}
			switch ev.Delta.Type {
			case "text_delta":
				chunk.Content = ev.Delta.Text
			case "thinking_delta":
				chunk.Reasoning = ev.Delta.Thinking
			case "signature_delta":
				chunk.ReasoningSignature = ev.Delta.Signature
			case "input_json_delta":
				idx, ok := toolIndexes[ev.Index]
				if !ok {
					idx = toolSeq
					toolSeq++
					toolIndexes[ev.Index] = idx
				}
				chunk.ToolCalls = []ToolCallDelta{{
					Index:     idx,
					Arguments: ev.Delta.PartialJSON,
				}}
			}
			if chunk.Content != "" || chunk.Reasoning != "" || chunk.ReasoningSignature != "" || len(chunk.ToolCalls) > 0 {
				return emit(chunk)
			}
		case "message_delta":
			var ev struct {
				Delta struct {
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage anthropicUsageJSON `json:"usage"`
			}
			if err := json.Unmarshal(data, &ev); err != nil {
				return err
			}
			if ev.Delta.StopReason != "" {
				res.FinishReason = normalizeAnthropicFinish(ev.Delta.StopReason)
			}
			if ev.Usage.InputTokens > 0 {
				inputTokens = ev.Usage.InputTokens
			}
			if ev.Usage.OutputTokens > 0 {
				outputTokens = ev.Usage.OutputTokens
			}
			if ev.Usage.CacheReadInputTokens > 0 {
				cacheRead = ev.Usage.CacheReadInputTokens
			}
			if ev.Usage.CacheCreationInputTokens > 0 {
				cacheCreate = ev.Usage.CacheCreationInputTokens
			}
			sawUsage = true
		case "message_stop":
			return errStreamEnd
		case "error":
			var ev struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(data, &ev); err != nil {
				return err
			}
			msg := ev.Error.Message
			if msg == "" {
				msg = "upstream stream error"
			}
			return errors.New(msg)
		}
		return nil
	})
	if errors.Is(err, errStreamEnd) {
		err = nil
	}
	if err != nil {
		return res, err
	}
	if sawUsage {
		u := usageFromAnthropic(inputTokens, outputTokens, cacheRead, cacheCreate)
		res.Usage = &u
	}
	return res, nil
}

type chatStream struct {
	sw            *sseWriter
	id            string
	model         string
	fallbackModel string
	created       int64
	started       bool
	stopped       bool
	hasToolCalls  bool
}

func newChatStream(sw *sseWriter, model string) *chatStream {
	return &chatStream{sw: sw, fallbackModel: model, created: time.Now().Unix()}
}

func (s *chatStream) SetMeta(id, model string) {
	if id != "" {
		s.id = id
	}
	if model != "" {
		s.model = model
	}
}

func (s *chatStream) ensureStart() error {
	if s.started {
		return nil
	}
	if s.id == "" {
		s.id = "chatcmpl-" + randomHex(12)
	}
	if s.model == "" {
		s.model = s.fallbackModel
	}
	s.started = true
	return s.sw.sendEvent("", s.chunkPayload(map[string]any{"role": "assistant", "content": ""}, nil))
}

func (s *chatStream) chunkPayload(delta map[string]any, finish any) map[string]any {
	return map[string]any{
		"id":      s.id,
		"object":  "chat.completion.chunk",
		"created": s.created,
		"model":   s.model,
		"choices": []any{map[string]any{
			"index":         0,
			"delta":         delta,
			"finish_reason": finish,
		}},
	}
}

func (s *chatStream) Write(c Chunk) error {
	if s.stopped {
		return nil
	}
	if c.ID != "" {
		s.id = c.ID
	}
	if c.Model != "" {
		s.model = c.Model
	}
	if err := s.ensureStart(); err != nil {
		return err
	}
	if c.Content != "" {
		if err := s.sw.sendEvent("", s.chunkPayload(map[string]any{"content": c.Content}, nil)); err != nil {
			return err
		}
	}
	if c.Reasoning != "" {
		if err := s.sw.sendEvent("", s.chunkPayload(map[string]any{"reasoning_content": c.Reasoning}, nil)); err != nil {
			return err
		}
	}
	if c.ReasoningSignature != "" {
		if err := s.sw.sendEvent("", s.chunkPayload(map[string]any{"encrypted_content": c.ReasoningSignature}, nil)); err != nil {
			return err
		}
	}
	for _, tc := range c.ToolCalls {
		s.hasToolCalls = true
		fn := map[string]any{"arguments": tc.Arguments}
		if tc.Name != "" {
			fn["name"] = tc.Name
		}
		delta := map[string]any{
			"index":    tc.Index,
			"type":     "function",
			"function": fn,
		}
		if tc.ID != "" {
			delta["id"] = tc.ID
		}
		if err := s.sw.sendEvent("", s.chunkPayload(map[string]any{"tool_calls": []any{delta}}, nil)); err != nil {
			return err
		}
	}
	return nil
}

func (s *chatStream) Finish(finish string, usage *Usage) error {
	if s.stopped {
		return nil
	}
	if finish == "" {
		if s.hasToolCalls {
			finish = "tool_calls"
		} else {
			finish = "stop"
		}
	} else if finish == "stop" && s.hasToolCalls {
		finish = "tool_calls"
	}
	if err := s.ensureStart(); err != nil {
		return err
	}
	if err := s.sw.sendEvent("", s.chunkPayload(map[string]any{}, finish)); err != nil {
		return err
	}
	if usage != nil {
		payload := s.chunkPayload(map[string]any{}, nil)
		payload["choices"] = []any{}
		payload["usage"] = usageToOpenAI(*usage)
		if err := s.sw.sendEvent("", payload); err != nil {
			return err
		}
	}
	if err := s.sw.sendRaw("[DONE]"); err != nil {
		return err
	}
	s.stopped = true
	return nil
}

func (s *chatStream) Error(message string) error {
	if s.stopped {
		return nil
	}
	s.stopped = true
	if err := s.sw.sendEvent("", map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    "upstream_error",
		},
	}); err != nil {
		return err
	}
	return s.sw.sendRaw("[DONE]")
}

type streamBlock struct {
	index int
	kind  string
}

type anthropicStream struct {
	sw            *sseWriter
	id            string
	model         string
	fallbackModel string
	started       bool
	stopped       bool
	nextIndex     int
	current       *streamBlock
	open          map[int]string
	toolBlocks    map[int]int
	hadTool       bool
}

func newAnthropicStream(sw *sseWriter, model string) *anthropicStream {
	return &anthropicStream{
		sw:            sw,
		fallbackModel: model,
		open:          make(map[int]string),
		toolBlocks:    make(map[int]int),
	}
}

func (s *anthropicStream) SetMeta(id, model string) {
	if id != "" {
		s.id = id
	}
	if model != "" {
		s.model = model
	}
}

func (s *anthropicStream) ensureStart() error {
	if s.started {
		return nil
	}
	if s.id == "" {
		s.id = "msg_" + randomHex(24)
	}
	if s.model == "" {
		s.model = s.fallbackModel
	}
	s.started = true
	return s.sw.sendEvent("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            s.id,
			"type":          "message",
			"role":          "assistant",
			"model":         s.model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         usageToAnthropic(Usage{}),
		},
	})
}

func (s *anthropicStream) startBlock(kind string, contentBlock map[string]any) (int, error) {
	index := s.nextIndex
	s.nextIndex++
	s.open[index] = kind
	if err := s.sw.sendEvent("content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         index,
		"content_block": contentBlock,
	}); err != nil {
		return 0, err
	}
	return index, nil
}

func (s *anthropicStream) closeBlock(index int) error {
	if _, ok := s.open[index]; !ok {
		return nil
	}
	delete(s.open, index)
	if s.current != nil && s.current.index == index {
		s.current = nil
	}
	return s.sw.sendEvent("content_block_stop", map[string]any{
		"type":  "content_block_stop",
		"index": index,
	})
}

func (s *anthropicStream) closeAll() error {
	indexes := make([]int, 0, len(s.open))
	for index := range s.open {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	for _, index := range indexes {
		if err := s.closeBlock(index); err != nil {
			return err
		}
	}
	s.current = nil
	return nil
}

func (s *anthropicStream) Write(c Chunk) error {
	if s.stopped {
		return nil
	}
	if c.ID != "" {
		s.id = c.ID
	}
	if c.Model != "" {
		s.model = c.Model
	}
	if c.Reasoning != "" {
		if err := s.ensureStart(); err != nil {
			return err
		}
		if s.current == nil || s.current.kind != "thinking" {
			if err := s.closeAll(); err != nil {
				return err
			}
			index, err := s.startBlock("thinking", map[string]any{"type": "thinking", "thinking": ""})
			if err != nil {
				return err
			}
			s.current = &streamBlock{index: index, kind: "thinking"}
		}
		if err := s.sw.sendEvent("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.current.index,
			"delta": map[string]any{"type": "thinking_delta", "thinking": c.Reasoning},
		}); err != nil {
			return err
		}
	}
	if c.ReasoningSignature != "" {
		if err := s.ensureStart(); err != nil {
			return err
		}
		if s.current == nil || s.current.kind != "thinking" {
			if err := s.closeAll(); err != nil {
				return err
			}
			index, err := s.startBlock("thinking", map[string]any{"type": "thinking", "thinking": ""})
			if err != nil {
				return err
			}
			s.current = &streamBlock{index: index, kind: "thinking"}
		}
		if err := s.sw.sendEvent("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.current.index,
			"delta": map[string]any{"type": "signature_delta", "signature": c.ReasoningSignature},
		}); err != nil {
			return err
		}
	}
	if c.Content != "" {
		if err := s.ensureStart(); err != nil {
			return err
		}
		if s.current == nil || s.current.kind != "text" {
			if err := s.closeAll(); err != nil {
				return err
			}
			index, err := s.startBlock("text", map[string]any{"type": "text", "text": ""})
			if err != nil {
				return err
			}
			s.current = &streamBlock{index: index, kind: "text"}
		}
		if err := s.sw.sendEvent("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.current.index,
			"delta": map[string]any{"type": "text_delta", "text": c.Content},
		}); err != nil {
			return err
		}
	}
	for _, tc := range c.ToolCalls {
		if err := s.ensureStart(); err != nil {
			return err
		}
		blockIndex, exists := s.toolBlocks[tc.Index]
		if !exists {
			if err := s.closeAll(); err != nil {
				return err
			}
			id := tc.ID
			if id == "" {
				id = "toolu_" + randomHex(24)
			}
			index, err := s.startBlock("tool_use", map[string]any{
				"type":  "tool_use",
				"id":    id,
				"name":  tc.Name,
				"input": map[string]any{},
			})
			if err != nil {
				return err
			}
			s.toolBlocks[tc.Index] = index
			s.hadTool = true
			blockIndex = index
		}
		if tc.Arguments != "" {
			if err := s.sw.sendEvent("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": blockIndex,
				"delta": map[string]any{
					"type":         "input_json_delta",
					"partial_json": tc.Arguments,
				},
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *anthropicStream) Finish(finish string, usage *Usage) error {
	if s.stopped {
		return nil
	}
	if err := s.ensureStart(); err != nil {
		return err
	}
	if err := s.closeAll(); err != nil {
		return err
	}
	stopReason := anthropicStopReason(finish)
	if s.hadTool && stopReason == "end_turn" {
		stopReason = "tool_use"
	}
	u := Usage{}
	if usage != nil {
		u = *usage
	}
	if err := s.sw.sendEvent("message_delta", map[string]any{
		"type": "message_delta",
		"delta": map[string]any{
			"stop_reason":   stopReason,
			"stop_sequence": nil,
		},
		"usage": usageToAnthropic(u),
	}); err != nil {
		return err
	}
	if err := s.sw.sendEvent("message_stop", map[string]any{"type": "message_stop"}); err != nil {
		return err
	}
	s.stopped = true
	return nil
}

func (s *anthropicStream) Error(message string) error {
	if s.stopped {
		return nil
	}
	s.stopped = true
	return s.sw.sendEvent("error", map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    "api_error",
			"message": message,
		},
	})
}

type responsesToolState struct {
	upstreamIndex int
	outputIndex   int
	itemID        string
	callID        string
	name          string
	args          strings.Builder
	added         bool
}

type responsesStream struct {
	sw                   *sseWriter
	rawID                string
	model                string
	fallbackModel        string
	id                   string
	createdAt            int64
	sequence             int
	started              bool
	stopped              bool
	textOpen             bool
	textItemID           string
	textOutputIndex      int
	textBuf              strings.Builder
	reasoningOpen        bool
	reasoningItemID      string
	reasoningOutputIndex int
	reasoningBuf         strings.Builder
	reasoningSignature   string
	reasoningItem        map[string]any
	nextOutputIndex      int
	tools                map[int]*responsesToolState
	toolOrder            []int
}

func newResponsesStream(sw *sseWriter, model string) *responsesStream {
	return &responsesStream{
		sw:            sw,
		fallbackModel: model,
		createdAt:     time.Now().Unix(),
		tools:         make(map[int]*responsesToolState),
	}
}

func (s *responsesStream) SetMeta(id, model string) {
	if id != "" {
		s.rawID = id
	}
	if model != "" {
		s.model = model
	}
}

func (s *responsesStream) send(event string, payload map[string]any) error {
	payload["type"] = event
	payload["sequence_number"] = s.sequence
	s.sequence++
	return s.sw.sendEvent(event, payload)
}

func (s *responsesStream) ensureStart() error {
	if s.started {
		return nil
	}
	s.id = responsesID(s.rawID)
	if s.model == "" {
		s.model = s.fallbackModel
	}
	s.started = true
	response := responsesObject(s.id, s.model, "in_progress", []any{}, nil, s.createdAt)
	if err := s.send("response.created", map[string]any{"response": response}); err != nil {
		return err
	}
	return s.send("response.in_progress", map[string]any{"response": response})
}

func (s *responsesStream) Write(c Chunk) error {
	if s.stopped {
		return nil
	}
	if c.ID != "" {
		s.rawID = c.ID
	}
	if c.Model != "" {
		s.model = c.Model
	}
	if c.ReasoningSignature != "" {
		s.reasoningSignature = c.ReasoningSignature
	}
	if c.Reasoning != "" {
		if err := s.ensureStart(); err != nil {
			return err
		}
		if !s.reasoningOpen {
			s.reasoningOpen = true
			s.reasoningItemID = "rs_" + randomHex(24)
			s.reasoningOutputIndex = s.nextOutputIndex
			s.nextOutputIndex++
			item := map[string]any{
				"id":      s.reasoningItemID,
				"type":    "reasoning",
				"status":  "in_progress",
				"content": []any{},
				"summary": []any{},
			}
			if err := s.send("response.output_item.added", map[string]any{
				"output_index": s.reasoningOutputIndex,
				"item":         item,
			}); err != nil {
				return err
			}
			if err := s.send("response.content_part.added", map[string]any{
				"item_id":       s.reasoningItemID,
				"output_index":  s.reasoningOutputIndex,
				"content_index": 0,
				"part": map[string]any{
					"type": "reasoning_text",
					"text": "",
				},
			}); err != nil {
				return err
			}
		}
		s.reasoningBuf.WriteString(c.Reasoning)
		if err := s.send("response.reasoning_text.delta", map[string]any{
			"item_id":       s.reasoningItemID,
			"output_index":  s.reasoningOutputIndex,
			"content_index": 0,
			"delta":         c.Reasoning,
		}); err != nil {
			return err
		}
	}
	if c.Content != "" {
		if err := s.ensureStart(); err != nil {
			return err
		}
		if err := s.finishReasoning(); err != nil {
			return err
		}
		if !s.textOpen {
			s.textOpen = true
			s.textItemID = "msg_" + randomHex(24)
			s.textOutputIndex = s.nextOutputIndex
			s.nextOutputIndex++
			item := map[string]any{
				"id":      s.textItemID,
				"type":    "message",
				"status":  "in_progress",
				"role":    "assistant",
				"content": []any{},
			}
			if err := s.send("response.output_item.added", map[string]any{
				"output_index": s.textOutputIndex,
				"item":         item,
			}); err != nil {
				return err
			}
			if err := s.send("response.content_part.added", map[string]any{
				"item_id":       s.textItemID,
				"output_index":  s.textOutputIndex,
				"content_index": 0,
				"part": map[string]any{
					"type":        "output_text",
					"text":        "",
					"annotations": []any{},
				},
			}); err != nil {
				return err
			}
		}
		s.textBuf.WriteString(c.Content)
		if err := s.send("response.output_text.delta", map[string]any{
			"item_id":       s.textItemID,
			"output_index":  s.textOutputIndex,
			"content_index": 0,
			"delta":         c.Content,
		}); err != nil {
			return err
		}
	}
	for _, tc := range c.ToolCalls {
		if err := s.ensureStart(); err != nil {
			return err
		}
		if err := s.finishReasoning(); err != nil {
			return err
		}
		state, ok := s.tools[tc.Index]
		if !ok {
			state = &responsesToolState{
				upstreamIndex: tc.Index,
				itemID:        "fc_" + randomHex(24),
			}
			s.tools[tc.Index] = state
			s.toolOrder = append(s.toolOrder, tc.Index)
		}
		if tc.ID != "" {
			state.callID = tc.ID
		}
		if tc.Name != "" {
			state.name = tc.Name
		}
		if !state.added {
			if state.callID == "" {
				state.callID = "call_" + randomHex(24)
			}
			state.added = true
			state.outputIndex = s.nextOutputIndex
			s.nextOutputIndex++
			item := responsesFunctionItem(state.itemID, state.callID, state.name, "", "in_progress")
			if err := s.send("response.output_item.added", map[string]any{
				"output_index": state.outputIndex,
				"item":         item,
			}); err != nil {
				return err
			}
		}
		if tc.Arguments != "" {
			state.args.WriteString(tc.Arguments)
			if err := s.send("response.function_call_arguments.delta", map[string]any{
				"item_id":      state.itemID,
				"output_index": state.outputIndex,
				"delta":        tc.Arguments,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *responsesStream) finishReasoning() error {
	if !s.reasoningOpen {
		return nil
	}
	reasoning := s.reasoningBuf.String()
	if err := s.send("response.reasoning_text.done", map[string]any{
		"item_id":       s.reasoningItemID,
		"output_index":  s.reasoningOutputIndex,
		"content_index": 0,
		"text":          reasoning,
	}); err != nil {
		return err
	}
	if err := s.send("response.content_part.done", map[string]any{
		"item_id":       s.reasoningItemID,
		"output_index":  s.reasoningOutputIndex,
		"content_index": 0,
		"part": map[string]any{
			"type": "reasoning_text",
			"text": reasoning,
		},
	}); err != nil {
		return err
	}
	item := responsesReasoningItem(s.reasoningItemID, reasoning, s.reasoningSignature, "completed")
	if err := s.send("response.output_item.done", map[string]any{
		"output_index": s.reasoningOutputIndex,
		"item":         item,
	}); err != nil {
		return err
	}
	s.reasoningItem = item
	s.reasoningOpen = false
	s.reasoningBuf.Reset()
	s.reasoningSignature = ""
	return nil
}

func (s *responsesStream) Finish(_ string, usage *Usage) error {
	if s.stopped {
		return nil
	}
	if err := s.ensureStart(); err != nil {
		return err
	}
	type outputEntry struct {
		index int
		item  any
	}
	entries := make([]outputEntry, 0, 2+len(s.toolOrder))
	if err := s.finishReasoning(); err != nil {
		return err
	}
	if s.reasoningItem != nil {
		entries = append(entries, outputEntry{index: s.reasoningOutputIndex, item: s.reasoningItem})
	}
	if s.textOpen {
		text := s.textBuf.String()
		if err := s.send("response.output_text.done", map[string]any{
			"item_id":       s.textItemID,
			"output_index":  s.textOutputIndex,
			"content_index": 0,
			"text":          text,
		}); err != nil {
			return err
		}
		if err := s.send("response.content_part.done", map[string]any{
			"item_id":       s.textItemID,
			"output_index":  s.textOutputIndex,
			"content_index": 0,
			"part": map[string]any{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			},
		}); err != nil {
			return err
		}
		item := responsesMessageItem(s.textItemID, text, "completed")
		if err := s.send("response.output_item.done", map[string]any{
			"output_index": s.textOutputIndex,
			"item":         item,
		}); err != nil {
			return err
		}
		entries = append(entries, outputEntry{index: s.textOutputIndex, item: item})
		s.textOpen = false
	}
	for _, index := range s.toolOrder {
		state := s.tools[index]
		if state == nil || !state.added {
			continue
		}
		args := state.args.String()
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		if err := s.send("response.function_call_arguments.done", map[string]any{
			"item_id":      state.itemID,
			"output_index": state.outputIndex,
			"arguments":    args,
		}); err != nil {
			return err
		}
		item := responsesFunctionItem(state.itemID, state.callID, state.name, args, "completed")
		if err := s.send("response.output_item.done", map[string]any{
			"output_index": state.outputIndex,
			"item":         item,
		}); err != nil {
			return err
		}
		entries = append(entries, outputEntry{index: state.outputIndex, item: item})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].index < entries[j].index })
	output := make([]any, 0, len(entries))
	for _, entry := range entries {
		output = append(output, entry.item)
	}
	u := Usage{}
	if usage != nil {
		u = *usage
	}
	response := responsesObject(s.id, s.model, "completed", output, &u, s.createdAt)
	if err := s.send("response.completed", map[string]any{"response": response}); err != nil {
		return err
	}
	s.stopped = true
	return nil
}

func (s *responsesStream) Error(message string) error {
	if s.stopped {
		return nil
	}
	s.stopped = true
	return s.send("error", map[string]any{
		"code":    "upstream_error",
		"message": message,
		"param":   nil,
	})
}
