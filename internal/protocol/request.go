package protocol

import (
	"encoding/json"
	"strings"
)

func ConvertRequest(client, upstream string, raw map[string]any) (map[string]any, error) {
	var req *Request
	var err error
	switch client {
	case Anthropic:
		req, err = decodeAnthropicRequest(raw)
	case Responses:
		req, err = decodeResponsesRequest(raw)
	default:
		req, err = decodeOpenAIRequest(raw)
	}
	if err != nil {
		return nil, err
	}
	switch upstream {
	case Anthropic:
		return encodeAnthropicRequest(req), nil
	default:
		return encodeOpenAIRequest(req), nil
	}
}

func decodeOpenAIRequest(raw map[string]any) (*Request, error) {
	req := &Request{
		Model:       strVal(raw, "model"),
		MaxTokens:   intVal(raw, "max_tokens"),
		Temperature: floatPtr(raw, "temperature"),
		TopP:        floatPtr(raw, "top_p"),
		Stream:      boolVal(raw, "stream"),
		Stop:        stringSlice(raw["stop"]),
		Reasoning:   decodeOpenAIReasoning(raw),
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = intVal(raw, "max_completion_tokens")
	}
	for _, item := range sliceVal(raw, "messages") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role := strVal(m, "role")
		if role == "developer" {
			role = "system"
		}
		cc := contentCacheControl(m["content"])
		msg := Message{
			Role:               role,
			Content:            textFromContent(m["content"]),
			ToolCallID:         strVal(m, "tool_call_id"),
			Name:               strVal(m, "name"),
			Reasoning:          strVal(m, "reasoning_content"),
			ReasoningSignature: strVal(m, "reasoning_signature"),
			CacheControl:       cc,
		}
		if role == "tool" {
			msg.ToolResultCacheControl = cc
		}
		if msg.Reasoning == "" {
			msg.Reasoning = strVal(m, "reasoning")
		}
		for _, tcItem := range sliceVal(m, "tool_calls") {
			tcm, ok := tcItem.(map[string]any)
			if !ok {
				continue
			}
			fn := mapVal(tcm, "function")
			if fn == nil {
				fn = tcm
			}
			call := ToolCall{
				ID:        strVal(tcm, "id"),
				Name:      strVal(fn, "name"),
				Arguments: valueToString(fn["arguments"]),
			}
			if call.ID == "" {
				call.ID = strVal(fn, "id")
			}
			if call.Name == "" {
				call.Name = strVal(tcm, "name")
			}
			msg.ToolCalls = append(msg.ToolCalls, call)
		}
		if msg.Role == "" {
			continue
		}
		if msg.Role == "assistant" && msg.Content == "" && msg.Reasoning == "" && len(msg.ToolCalls) == 0 {
			continue
		}
		req.Messages = append(req.Messages, msg)
	}
	for _, item := range sliceVal(raw, "tools") {
		tm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		fn := mapVal(tm, "function")
		if fn == nil {
			fn = tm
		}
		name := strVal(fn, "name")
		if name == "" {
			continue
		}
		req.Tools = append(req.Tools, Tool{
			Name:        name,
			Description: strVal(fn, "description"),
			Parameters:  schemaOrDefault(rawJSON(fn["parameters"])),
		})
	}
	req.ToolChoice = decodeOpenAIToolChoice(raw["tool_choice"])
	return req, nil
}

func encodeOpenAIRequest(req *Request) map[string]any {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	payload := map[string]any{
		"model":      req.Model,
		"max_tokens": maxTokens,
		"stream":     req.Stream,
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		payload["top_p"] = *req.TopP
	}
	if len(req.Stop) > 0 {
		payload["stop"] = req.Stop
	}
	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.Name == "" {
				continue
			}
			fn := map[string]any{
				"name":       t.Name,
				"parameters": schemaOrDefault(t.Parameters),
			}
			if t.Description != "" {
				fn["description"] = t.Description
			}
			tools = append(tools, map[string]any{"type": "function", "function": fn})
		}
		if len(tools) > 0 {
			payload["tools"] = tools
			if choice := encodeOpenAIToolChoice(req.ToolChoice); choice != nil {
				payload["tool_choice"] = choice
			}
		}
	}
	messages := make([]any, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := m.Role
		switch role {
		case "system", "developer":
			messages = append(messages, map[string]any{"role": "system", "content": openAIContent(m.Content, m.CacheControl)})
		case "assistant":
			item := map[string]any{"role": "assistant"}
			if m.Content != "" || len(m.ToolCalls) == 0 {
				item["content"] = openAIContent(m.Content, m.CacheControl)
			}
			if m.Reasoning != "" {
				item["reasoning_content"] = m.Reasoning
			}
			if m.ReasoningSignature != "" {
				item["encrypted_content"] = m.ReasoningSignature
			}
			if len(m.ToolCalls) > 0 {
				calls := make([]any, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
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
				item["tool_calls"] = calls
			}
			messages = append(messages, item)
		case "tool":
			content := m.Content
			if m.ToolError {
				content = "[tool error] " + content
			}
			item := map[string]any{
				"role":         "tool",
				"tool_call_id": m.ToolCallID,
				"content":      openAIContent(content, firstMarker(m.ToolResultCacheControl, m.CacheControl)),
			}
			if m.Name != "" {
				item["name"] = m.Name
			}
			messages = append(messages, item)
		default:
			role = "user"
			item := map[string]any{"role": role, "content": openAIContent(m.Content, m.CacheControl)}
			if m.Name != "" {
				item["name"] = m.Name
			}
			messages = append(messages, item)
		}
	}
	payload["messages"] = messages
	if req.Stream {
		payload["stream_options"] = map[string]any{"include_usage": true}
	}
	applyOpenAIReasoning(payload, req.Reasoning)
	return payload
}

func encodeOpenAIToolChoice(choice ToolChoice) any {
	switch choice.Mode {
	case "auto", "required", "none":
		return choice.Mode
	case "tool":
		if choice.Name != "" {
			return map[string]any{
				"type":     "function",
				"function": map[string]any{"name": choice.Name},
			}
		}
	}
	return nil
}

func decodeOpenAIToolChoice(v any) ToolChoice {
	switch x := v.(type) {
	case string:
		switch x {
		case "auto", "required", "none":
			return ToolChoice{Mode: x}
		}
	case map[string]any:
		typ := strVal(x, "type")
		if typ == "function" {
			name := ""
			if fn := mapVal(x, "function"); fn != nil {
				name = strVal(fn, "name")
			}
			if name == "" {
				name = strVal(x, "name")
			}
			if name != "" {
				return ToolChoice{Mode: "tool", Name: name}
			}
		}
		switch typ {
		case "auto", "required", "none":
			return ToolChoice{Mode: typ}
		}
	}
	return ToolChoice{}
}

func decodeAnthropicRequest(raw map[string]any) (*Request, error) {
	req := &Request{
		Model:       strVal(raw, "model"),
		MaxTokens:   intVal(raw, "max_tokens"),
		Temperature: floatPtr(raw, "temperature"),
		TopP:        floatPtr(raw, "top_p"),
		Stream:      boolVal(raw, "stream"),
		Stop:        stringSlice(raw["stop_sequences"]),
		Reasoning:   decodeAnthropicReasoning(raw),
	}
	if system := anthropicText(raw["system"]); system != "" {
		req.Messages = append(req.Messages, Message{
			Role:         "system",
			Content:      system,
			CacheControl: contentCacheControl(raw["system"]),
		})
	}
	for _, item := range sliceVal(raw, "messages") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		msgs, err := decodeAnthropicMessage(m)
		if err != nil {
			return nil, err
		}
		req.Messages = append(req.Messages, msgs...)
	}
	for _, item := range sliceVal(raw, "tools") {
		tm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := strVal(tm, "name")
		if name == "" {
			continue
		}
		req.Tools = append(req.Tools, Tool{
			Name:        name,
			Description: strVal(tm, "description"),
			Parameters:  schemaOrDefault(rawJSON(tm["input_schema"])),
		})
	}
	req.ToolChoice = decodeAnthropicToolChoice(raw["tool_choice"])
	return req, nil
}

func decodeAnthropicMessage(m map[string]any) ([]Message, error) {
	role := strVal(m, "role")
	content := m["content"]
	if s, ok := content.(string); ok {
		if s == "" {
			return nil, nil
		}
		return []Message{{Role: role, Content: s}}, nil
	}
	blocks, ok := content.([]any)
	if !ok {
		if s := anthropicText(content); s != "" {
			return []Message{{Role: role, Content: s}}, nil
		}
		return nil, nil
	}
	if role == "assistant" {
		var text, reasoning, signature strings.Builder
		var toolCalls []ToolCall
		var textCacheControl map[string]any
		for _, item := range blocks {
			b, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch strVal(b, "type") {
			case "text":
				text.WriteString(strVal(b, "text"))
				if cc := cacheControlOf(b["cache_control"]); cc != nil {
					textCacheControl = cc
				}
			case "thinking":
				reasoning.WriteString(strVal(b, "thinking"))
				if sig := strVal(b, "signature"); sig != "" {
					signature.Reset()
					signature.WriteString(sig)
				}
			case "tool_use":
				args := "{}"
				if input, ok := b["input"]; ok && input != nil {
					if encoded, err := json.Marshal(input); err == nil && len(encoded) > 0 {
						args = string(encoded)
					}
				}
				toolCalls = append(toolCalls, ToolCall{
					ID:           strVal(b, "id"),
					Name:         strVal(b, "name"),
					Arguments:    args,
					CacheControl: cacheControlOf(b["cache_control"]),
				})
			}
		}
		msg := Message{
			Role:               "assistant",
			Content:            text.String(),
			Reasoning:          reasoning.String(),
			ReasoningSignature: signature.String(),
			ToolCalls:          toolCalls,
			CacheControl:       textCacheControl,
		}
		if msg.Content == "" && msg.Reasoning == "" && len(msg.ToolCalls) == 0 {
			return nil, nil
		}
		return []Message{msg}, nil
	}
	var toolMessages []Message
	var text strings.Builder
	var textCacheControl map[string]any
	for _, item := range blocks {
		b, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch strVal(b, "type") {
		case "tool_result":
			isError := false
			if v, ok := b["is_error"].(bool); ok {
				isError = v
			}
			cc := cacheControlOf(b["cache_control"])
			if cc == nil {
				cc = contentCacheControl(b["content"])
			}
			toolMessages = append(toolMessages, Message{
				Role:                   "tool",
				ToolCallID:             strVal(b, "tool_use_id"),
				Content:                anthropicText(b["content"]),
				ToolError:              isError,
				CacheControl:           cc,
				ToolResultCacheControl: cc,
			})
		case "text":
			text.WriteString(strVal(b, "text"))
			if cc := cacheControlOf(b["cache_control"]); cc != nil {
				textCacheControl = cc
			}
		}
	}
	if text.Len() > 0 {
		toolMessages = append(toolMessages, Message{Role: role, Content: text.String(), CacheControl: textCacheControl})
	}
	return toolMessages, nil
}

func decodeAnthropicToolChoice(v any) ToolChoice {
	switch x := v.(type) {
	case string:
		switch x {
		case "auto", "any", "none":
			return ToolChoice{Mode: map[string]string{"auto": "auto", "any": "required", "none": "none"}[x]}
		}
	case map[string]any:
		typ := strVal(x, "type")
		switch typ {
		case "auto":
			return ToolChoice{Mode: "auto"}
		case "any":
			return ToolChoice{Mode: "required"}
		case "none":
			return ToolChoice{Mode: "none"}
		case "tool":
			return ToolChoice{Mode: "tool", Name: strVal(x, "name")}
		}
	}
	return ToolChoice{}
}

func encodeAnthropicRequest(req *Request) map[string]any {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	payload := map[string]any{
		"model":      req.Model,
		"max_tokens": maxTokens,
		"stream":     req.Stream,
	}
	if req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}
	if req.TopP != nil {
		payload["top_p"] = *req.TopP
	}
	if len(req.Stop) > 0 {
		payload["stop_sequences"] = req.Stop
	}
	var systemParts []string
	var systemBlocks []any
	systemMarked := false
	type turn struct {
		role   string
		blocks []any
	}
	var turns []turn
	add := func(role string, blocks ...any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(turns); n > 0 && turns[n-1].role == role {
			turns[n-1].blocks = append(turns[n-1].blocks, blocks...)
			return
		}
		turns = append(turns, turn{role: role, blocks: blocks})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case "system", "developer":
			if m.Content != "" {
				systemParts = append(systemParts, m.Content)
				block := map[string]any{"type": "text", "text": m.Content}
				if m.CacheControl != nil {
					block["cache_control"] = m.CacheControl
					systemMarked = true
				}
				systemBlocks = append(systemBlocks, block)
			}
		case "user", "":
			if m.Content != "" {
				block := map[string]any{"type": "text", "text": m.Content}
				if m.CacheControl != nil {
					block["cache_control"] = m.CacheControl
				}
				add("user", block)
			}
		case "assistant":
			var blocks []any
			if m.Reasoning != "" || m.ReasoningSignature != "" {
				block := map[string]any{
					"type":     "thinking",
					"thinking": m.Reasoning,
				}
				if m.ReasoningSignature != "" {
					block["signature"] = m.ReasoningSignature
				}
				blocks = append(blocks, block)
			}
			if m.Content != "" {
				block := map[string]any{"type": "text", "text": m.Content}
				if m.CacheControl != nil {
					block["cache_control"] = m.CacheControl
				}
				blocks = append(blocks, block)
			}
			for _, tc := range m.ToolCalls {
				block := map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Name,
					"input": anthropicToolInput(tc.Arguments),
				}
				if tc.CacheControl != nil {
					block["cache_control"] = tc.CacheControl
				}
				blocks = append(blocks, block)
			}
			add("assistant", blocks...)
		case "tool":
			block := map[string]any{
				"type":        "tool_result",
				"tool_use_id": m.ToolCallID,
				"content":     m.Content,
			}
			if m.ToolError {
				block["is_error"] = true
			}
			if cc := firstMarker(m.ToolResultCacheControl, m.CacheControl); cc != nil {
				block["cache_control"] = cc
			}
			add("user", block)
		default:
			if m.Content != "" {
				block := map[string]any{"type": "text", "text": m.Content}
				if m.CacheControl != nil {
					block["cache_control"] = m.CacheControl
				}
				add("user", block)
			}
		}
	}
	messages := make([]any, 0, len(turns))
	for _, t := range turns {
		blocks := t.blocks
		if t.role == "user" {
			results := make([]any, 0, len(blocks))
			others := make([]any, 0, len(blocks))
			for _, b := range blocks {
				if bm, ok := b.(map[string]any); ok && strVal(bm, "type") == "tool_result" {
					results = append(results, b)
				} else {
					others = append(others, b)
				}
			}
			blocks = append(results, others...)
		}
		if len(blocks) == 0 {
			continue
		}
		messages = append(messages, map[string]any{"role": t.role, "content": blocks})
	}
	payload["messages"] = messages
	if systemMarked {
		payload["system"] = systemBlocks
	} else if len(systemParts) > 0 {
		payload["system"] = strings.Join(systemParts, "\n\n")
	}
	if len(req.Tools) > 0 {
		tools := make([]any, 0, len(req.Tools))
		for _, t := range req.Tools {
			if t.Name == "" {
				continue
			}
			item := map[string]any{
				"name":         t.Name,
				"input_schema": schemaOrDefault(t.Parameters),
			}
			if t.Description != "" {
				item["description"] = t.Description
			}
			tools = append(tools, item)
		}
		if len(tools) > 0 {
			payload["tools"] = tools
			if choice := encodeAnthropicToolChoice(req.ToolChoice); choice != nil {
				payload["tool_choice"] = choice
			}
		}
	}
	applyAnthropicReasoning(payload, req.Reasoning)
	return payload
}

func encodeAnthropicToolChoice(choice ToolChoice) any {
	switch choice.Mode {
	case "auto":
		return map[string]any{"type": "auto"}
	case "required":
		return map[string]any{"type": "any"}
	case "none":
		return map[string]any{"type": "none"}
	case "tool":
		if choice.Name != "" {
			return map[string]any{"type": "tool", "name": choice.Name}
		}
	}
	return nil
}

func anthropicToolInput(arguments string) any {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return map[string]any{}
	}
	var v any
	if err := json.Unmarshal([]byte(trimmed), &v); err == nil {
		if obj, ok := v.(map[string]any); ok {
			return obj
		}
	}
	return map[string]any{"value": arguments}
}

func decodeResponsesRequest(raw map[string]any) (*Request, error) {
	req := &Request{
		Model:       strVal(raw, "model"),
		MaxTokens:   intVal(raw, "max_output_tokens"),
		Temperature: floatPtr(raw, "temperature"),
		TopP:        floatPtr(raw, "top_p"),
		Stream:      boolVal(raw, "stream"),
		Reasoning:   decodeResponsesReasoning(raw),
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = intVal(raw, "max_tokens")
	}
	if instructions := valueToText(raw["instructions"]); instructions != "" {
		req.Messages = append(req.Messages, Message{Role: "system", Content: instructions})
	}
	switch input := raw["input"].(type) {
	case string:
		if input != "" {
			req.Messages = append(req.Messages, Message{Role: "user", Content: input})
		}
	case []any:
		pendingReasoning := ""
		pendingSignature := ""
		newAssistant := false
		attachReasoning := func(msg *Message) {
			if pendingReasoning == "" && pendingSignature == "" {
				return
			}
			if pendingReasoning != "" {
				if msg.Reasoning == "" {
					msg.Reasoning = pendingReasoning
				} else {
					msg.Reasoning = pendingReasoning + msg.Reasoning
				}
			}
			if msg.ReasoningSignature == "" {
				msg.ReasoningSignature = pendingSignature
			}
			pendingReasoning = ""
			pendingSignature = ""
		}
		for _, item := range input {
			m, ok := item.(map[string]any)
			if !ok {
				if s, ok := item.(string); ok && s != "" {
					req.Messages = append(req.Messages, Message{Role: "user", Content: s})
				}
				continue
			}
			typ := strVal(m, "type")
			switch typ {
			case "function_call":
				callID := strVal(m, "call_id")
				if callID == "" {
					callID = "call_" + randomHex(12)
				}
				call := ToolCall{
					ID:        callID,
					Name:      strVal(m, "name"),
					Arguments: valueToString(m["arguments"]),
				}
				if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "assistant" && !newAssistant {
					attachReasoning(&req.Messages[n-1])
					req.Messages[n-1].ToolCalls = append(req.Messages[n-1].ToolCalls, call)
				} else {
					msg := Message{Role: "assistant", ToolCalls: []ToolCall{call}}
					attachReasoning(&msg)
					req.Messages = append(req.Messages, msg)
				}
				newAssistant = false
			case "function_call_output":
				req.Messages = append(req.Messages, Message{
					Role:       "tool",
					ToolCallID: strVal(m, "call_id"),
					Content:    valueToText(m["output"]),
				})
				newAssistant = false
			case "reasoning":
				text := textFromContent(m["content"])
				if text == "" {
					text = textFromContent(m["summary"])
				}
				pendingReasoning += text
				if sig := valueToText(m["encrypted_content"]); sig != "" {
					pendingSignature = sig
				} else if sig := valueToText(m["signature"]); sig != "" {
					pendingSignature = sig
				}
				if (text != "" || pendingSignature != "") && len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "assistant" {
					newAssistant = true
				}
			case "item_reference":
			default:
				role := strVal(m, "role")
				if role == "developer" {
					role = "system"
				}
				if role == "" {
					if typ == "" || typ == "message" {
						role = "user"
					} else {
						continue
					}
				}
				text := textFromContent(m["content"])
				reasoning := strVal(m, "reasoning_content")
				if reasoning == "" {
					reasoning = strVal(m, "reasoning")
				}
				if text != "" || role == "assistant" {
					msg := Message{Role: role, Content: text, Reasoning: reasoning, ReasoningSignature: reasoningSignature(m)}
					if role == "assistant" {
						attachReasoning(&msg)
					} else if pendingReasoning != "" || pendingSignature != "" {
						if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "assistant" {
							attachReasoning(&req.Messages[n-1])
						} else {
							pendingReasoning = ""
							pendingSignature = ""
						}
					}
					req.Messages = append(req.Messages, msg)
					newAssistant = false
				} else {
					pendingReasoning = ""
					pendingSignature = ""
				}
			}
		}
		if pendingReasoning != "" && len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "assistant" {
			attachReasoning(&req.Messages[len(req.Messages)-1])
		}
	}
	for _, item := range sliceVal(raw, "tools") {
		tm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		typ := strVal(tm, "type")
		if typ != "" && typ != "function" {
			continue
		}
		fn := mapVal(tm, "function")
		if fn == nil {
			fn = tm
		}
		name := strVal(fn, "name")
		if name == "" {
			continue
		}
		req.Tools = append(req.Tools, Tool{
			Name:        name,
			Description: strVal(fn, "description"),
			Parameters:  schemaOrDefault(rawJSON(fn["parameters"])),
		})
	}
	req.ToolChoice = decodeOpenAIToolChoice(raw["tool_choice"])
	return req, nil
}

func textFromContent(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var b strings.Builder
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					b.WriteString(text)
					continue
				}
				if content, ok := m["content"]; ok {
					b.WriteString(textFromContent(content))
				}
				continue
			}
			if s, ok := item.(string); ok {
				b.WriteString(s)
			}
		}
		return b.String()
	case map[string]any:
		if text, ok := x["text"].(string); ok {
			return text
		}
		if content, ok := x["content"]; ok {
			return textFromContent(content)
		}
	}
	return ""
}

func anthropicText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var b strings.Builder
		for _, item := range x {
			if m, ok := item.(map[string]any); ok {
				typ := strVal(m, "type")
				if typ == "" || typ == "text" {
					b.WriteString(strVal(m, "text"))
				}
			}
		}
		return b.String()
	case map[string]any:
		if typ := strVal(x, "type"); typ == "" || typ == "text" {
			return strVal(x, "text")
		}
	}
	return ""
}

func reasoningSignature(m map[string]any) string {
	if sig := valueToText(m["encrypted_content"]); sig != "" {
		return sig
	}
	if sig := valueToText(m["reasoning_signature"]); sig != "" {
		return sig
	}
	return valueToText(m["signature"])
}
