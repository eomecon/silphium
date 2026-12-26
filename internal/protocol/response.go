package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type openAIUsageJSON struct {
	PromptTokens          int `json:"prompt_tokens"`
	CompletionTokens      int `json:"completion_tokens"`
	TotalTokens           int `json:"total_tokens"`
	PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
	PromptTokensDetails   *struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

func (u *openAIUsageJSON) canonical() Usage {
	if u == nil {
		return Usage{}
	}
	cached := 0
	cacheWrite := 0
	if u.PromptTokensDetails != nil {
		cached = u.PromptTokensDetails.CachedTokens
		cacheWrite = u.PromptTokensDetails.CacheWriteTokens
	}
	if cached == 0 {
		cached = u.PromptCacheHitTokens
	}
	usage := usageFromOpenAI(u.PromptTokens, u.CompletionTokens, u.TotalTokens, cached)
	usage.CacheWriteTokens = cacheWrite
	if u.CompletionTokensDetails != nil {
		usage.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
	}
	return usage
}

type anthropicUsageJSON struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

func (u anthropicUsageJSON) canonical() Usage {
	return usageFromAnthropic(u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens)
}

func ConvertResponse(client, upstream string, body []byte) ([]byte, error) {
	resp, err := DecodeResponse(upstream, body)
	if err != nil {
		return nil, err
	}
	return EncodeResponse(client, resp, resp.Model)
}

func DecodeResponse(upstream string, body []byte) (*Response, error) {
	if upstream == Anthropic {
		return decodeAnthropicResponse(body)
	}
	return decodeOpenAIResponse(body)
}

func decodeOpenAIResponse(body []byte) (*Response, error) {
	var raw struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Content          json.RawMessage `json:"content"`
				ReasoningContent string          `json:"reasoning_content"`
				Reasoning        string          `json:"reasoning"`
				EncryptedContent string          `json:"encrypted_content"`
				ToolCalls        []struct {
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *openAIUsageJSON `json:"usage"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	resp := &Response{ID: raw.ID, Model: raw.Model, Usage: raw.Usage.canonical()}
	if len(raw.Choices) == 0 {
		return resp, nil
	}
	choice := raw.Choices[0]
	var content any
	if len(choice.Message.Content) > 0 {
		_ = json.Unmarshal(choice.Message.Content, &content)
	}
	resp.Content = textFromContent(content)
	resp.Reasoning = choice.Message.ReasoningContent
	if resp.Reasoning == "" {
		resp.Reasoning = choice.Message.Reasoning
	}
	resp.ReasoningSignature = choice.Message.EncryptedContent
	for _, tc := range choice.Message.ToolCalls {
		resp.ToolCalls = append(resp.ToolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: rawArgumentString(tc.Function.Arguments),
		})
	}
	resp.Finish = normalizeOpenAIFinish(choice.FinishReason)
	return resp, nil
}

func decodeAnthropicResponse(body []byte) (*Response, error) {
	var raw struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string             `json:"stop_reason"`
		Usage      anthropicUsageJSON `json:"usage"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	resp := &Response{
		ID:     raw.ID,
		Model:  raw.Model,
		Finish: normalizeAnthropicFinish(raw.StopReason),
		Usage:  raw.Usage.canonical(),
	}
	var text, reasoning strings.Builder
	for _, block := range raw.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			reasoning.WriteString(block.Thinking)
			if block.Signature != "" {
				resp.ReasoningSignature = block.Signature
			}
		case "tool_use":
			args := "{}"
			if trimmed := strings.TrimSpace(string(block.Input)); trimmed != "" && trimmed != "null" {
				args = trimmed
			}
			resp.ToolCalls = append(resp.ToolCalls, ToolCall{
				ID:        block.ID,
				Name:      block.Name,
				Arguments: args,
			})
		}
	}
	resp.Content = text.String()
	resp.Reasoning = reasoning.String()
	return resp, nil
}

func EncodeResponse(client string, resp *Response, fallbackModel string) ([]byte, error) {
	if resp == nil {
		resp = &Response{}
	}
	model := resp.Model
	if model == "" {
		model = fallbackModel
	}
	switch client {
	case Anthropic:
		return json.Marshal(encodeAnthropicResponse(resp, model))
	case Responses:
		return json.Marshal(encodeResponsesResponse(resp, model))
	default:
		return json.Marshal(encodeOpenAIResponse(resp, model))
	}
}

func encodeOpenAIResponse(resp *Response, model string) map[string]any {
	id := resp.ID
	if id == "" {
		id = "chatcmpl-" + randomHex(12)
	}
	message := map[string]any{"role": "assistant"}
	if resp.Content != "" || len(resp.ToolCalls) == 0 {
		message["content"] = resp.Content
	} else {
		message["content"] = nil
	}
	if resp.Reasoning != "" {
		message["reasoning_content"] = resp.Reasoning
	}
	if resp.ReasoningSignature != "" {
		message["encrypted_content"] = resp.ReasoningSignature
	}
	if len(resp.ToolCalls) > 0 {
		calls := make([]any, 0, len(resp.ToolCalls))
		for _, tc := range resp.ToolCalls {
			args := tc.Arguments
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			calls = append(calls, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": args,
				},
			})
		}
		message["tool_calls"] = calls
	}
	return map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       message,
			"finish_reason": resolvedFinish(resp),
		}},
		"usage": usageToOpenAI(resp.Usage),
	}
}

func encodeAnthropicResponse(resp *Response, model string) map[string]any {
	id := resp.ID
	if id == "" {
		id = "msg_" + randomHex(24)
	}
	content := make([]any, 0, 2+len(resp.ToolCalls))
	if resp.Reasoning != "" || resp.ReasoningSignature != "" {
		content = append(content, map[string]any{
			"type":      "thinking",
			"thinking":  resp.Reasoning,
			"signature": resp.ReasoningSignature,
		})
	}
	if resp.Content != "" {
		content = append(content, map[string]any{"type": "text", "text": resp.Content})
	}
	for _, tc := range resp.ToolCalls {
		toolID := tc.ID
		if toolID == "" {
			toolID = "toolu_" + randomHex(24)
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    toolID,
			"name":  tc.Name,
			"input": anthropicResponseInput(tc.Arguments),
		})
	}
	return map[string]any{
		"id":            id,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   anthropicStopReason(resolvedFinish(resp)),
		"stop_sequence": nil,
		"usage":         usageToAnthropic(resp.Usage),
	}
}

func encodeResponsesResponse(resp *Response, model string) map[string]any {
	id := responsesID(resp.ID)
	output := make([]any, 0, 2+len(resp.ToolCalls))
	if resp.Reasoning != "" || resp.ReasoningSignature != "" {
		output = append(output, responsesReasoningItem("rs_"+randomHex(24), resp.Reasoning, resp.ReasoningSignature, "completed"))
	}
	if resp.Content != "" {
		output = append(output, responsesMessageItem("msg_"+randomHex(24), resp.Content, "completed"))
	}
	for _, tc := range resp.ToolCalls {
		callID := tc.ID
		if callID == "" {
			callID = "call_" + randomHex(24)
		}
		args := tc.Arguments
		if strings.TrimSpace(args) == "" {
			args = "{}"
		}
		output = append(output, responsesFunctionItem("fc_"+randomHex(24), callID, tc.Name, args, "completed"))
	}
	usage := resp.Usage
	return responsesObject(id, model, "completed", output, &usage, time.Now().Unix())
}

func responsesID(id string) string {
	if id == "" {
		return "resp_" + randomHex(24)
	}
	if strings.HasPrefix(id, "resp_") {
		return id
	}
	return "resp_" + id
}

func responsesObject(id, model, status string, output []any, usage *Usage, createdAt int64) map[string]any {
	obj := map[string]any{
		"id":                  id,
		"object":              "response",
		"created_at":          createdAt,
		"status":              status,
		"model":               model,
		"output":              output,
		"parallel_tool_calls": true,
		"tool_choice":         "auto",
		"tools":               []any{},
	}
	if usage != nil {
		obj["usage"] = usageToResponses(*usage)
	}
	return obj
}

func responsesMessageItem(id, text, status string) map[string]any {
	return map[string]any{
		"id":     id,
		"type":   "message",
		"status": status,
		"role":   "assistant",
		"content": []any{
			map[string]any{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			},
		},
	}
}

func responsesFunctionItem(id, callID, name, arguments, status string) map[string]any {
	return map[string]any{
		"id":        id,
		"type":      "function_call",
		"status":    status,
		"call_id":   callID,
		"name":      name,
		"arguments": arguments,
	}
}

func responsesReasoningItem(id, text, signature, status string) map[string]any {
	summary := []any{}
	if text != "" {
		summary = []any{map[string]any{"type": "summary_text", "text": text}}
	}
	item := map[string]any{
		"id":     id,
		"type":   "reasoning",
		"status": status,
		"content": []any{
			map[string]any{"type": "reasoning_text", "text": text},
		},
		"summary": summary,
	}
	if signature != "" {
		item["encrypted_content"] = signature
	}
	return item
}

func anthropicResponseInput(arguments string) any {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		if obj, ok := v.(map[string]any); ok {
			return obj
		}
	}
	return map[string]any{}
}

func resolvedFinish(resp *Response) string {
	finish := normalizeOpenAIFinish(resp.Finish)
	if finish == "" {
		if len(resp.ToolCalls) > 0 {
			return "tool_calls"
		}
		return "stop"
	}
	if len(resp.ToolCalls) > 0 && finish == "stop" {
		return "tool_calls"
	}
	return finish
}

func rawArgumentString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	return string(raw)
}

func ConvertError(client string, status int, body []byte) []byte {
	message := extractErrorMessage(body)
	if message == "" {
		message = http.StatusText(status)
	}
	if message == "" {
		message = "upstream error"
	}
	errType := errorTypeForStatus(status)
	if client == Anthropic {
		payload := map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    anthropicErrorType(errType),
				"message": message,
			},
		}
		b, _ := json.Marshal(payload)
		return b
	}
	payload := map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errType,
			"param":   nil,
			"code":    errorCodeForStatus(status),
		},
	}
	b, _ := json.Marshal(payload)
	return b
}

func extractErrorMessage(body []byte) string {
	var env struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(body, &env); err == nil {
		if len(env.Error) > 0 {
			var obj struct {
				Message string `json:"message"`
				Type    string `json:"type"`
				Code    any    `json:"code"`
			}
			if err := json.Unmarshal(env.Error, &obj); err == nil && obj.Message != "" {
				return obj.Message
			}
			var s string
			if err := json.Unmarshal(env.Error, &s); err == nil && s != "" {
				return s
			}
		}
		if env.Message != "" {
			return env.Message
		}
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return ""
	}
	if len(text) > 1000 {
		text = text[:1000]
	}
	return text
}

func errorTypeForStatus(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "not_found_error"
	case status == http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status == 529:
		return "overloaded_error"
	case status >= 500:
		return "api_error"
	case status >= 400:
		return "invalid_request_error"
	default:
		return "api_error"
	}
}

func anthropicErrorType(errType string) string {
	switch errType {
	case "invalid_request_error", "authentication_error", "permission_error",
		"not_found_error", "request_too_large", "rate_limit_error", "api_error", "overloaded_error":
		return errType
	}
	return "api_error"
}

func errorCodeForStatus(status int) any {
	switch {
	case status == http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	case status == http.StatusUnauthorized:
		return "invalid_api_key"
	case status == http.StatusNotFound:
		return "model_not_found"
	case status >= 500:
		return fmt.Sprintf("upstream_%d", status)
	}
	return nil
}
