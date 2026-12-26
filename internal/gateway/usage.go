package gateway

import (
	"bytes"
	"encoding/json"

	"github.com/eomecon/silphium/internal/protocol"
)

type rawUsageDetails struct {
	CachedTokens     int `json:"cached_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

type rawOpenAIUsage struct {
	PromptTokens         int              `json:"prompt_tokens"`
	CompletionTokens     int              `json:"completion_tokens"`
	TotalTokens          int              `json:"total_tokens"`
	PromptCacheHitTokens int              `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails  *rawUsageDetails `json:"prompt_tokens_details"`
	InputTokens          int              `json:"input_tokens"`
	OutputTokens         int              `json:"output_tokens"`
	InputTokensDetails   *rawUsageDetails `json:"input_tokens_details"`
}

func (u *rawOpenAIUsage) canonical() protocol.Usage {
	if u == nil {
		return protocol.Usage{}
	}
	if u.InputTokens > 0 || u.OutputTokens > 0 {
		cached, cacheWrite := 0, 0
		if d := u.InputTokensDetails; d != nil {
			cached = d.CachedTokens
			cacheWrite = d.CacheWriteTokens
		}
		total := u.InputTokens + u.OutputTokens
		return protocol.Usage{
			PromptTokens:     u.InputTokens,
			CompletionTokens: u.OutputTokens,
			TotalTokens:      total,
			CachedTokens:     cached,
			CacheWriteTokens: cacheWrite,
		}
	}
	cached, cacheWrite := 0, 0
	if d := u.PromptTokensDetails; d != nil {
		cached = d.CachedTokens
		cacheWrite = d.CacheWriteTokens
	}
	if cached == 0 {
		cached = u.PromptCacheHitTokens
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return protocol.Usage{
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      total,
		CachedTokens:     cached,
		CacheWriteTokens: cacheWrite,
	}
}

type rawAnthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

func hasUsage(u protocol.Usage) bool {
	return u.PromptTokens > 0 || u.CompletionTokens > 0 || u.CachedTokens > 0 || u.CacheWriteTokens > 0
}

func extractResponseUsage(upstream string, body []byte) protocol.Usage {
	if len(body) == 0 {
		return protocol.Usage{}
	}
	if resp, err := protocol.DecodeResponse(upstream, body); err == nil && hasUsage(resp.Usage) {
		return resp.Usage
	}
	var raw struct {
		Usage    *rawOpenAIUsage `json:"usage"`
		Response *struct {
			Usage *rawOpenAIUsage `json:"usage"`
		} `json:"response"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return protocol.Usage{}
	}
	if raw.Usage != nil {
		return raw.Usage.canonical()
	}
	if raw.Response != nil && raw.Response.Usage != nil {
		return raw.Response.Usage.canonical()
	}
	return protocol.Usage{}
}

type sseUsageSniffer struct {
	upstream string

	line []byte
	data []byte

	openAIUsage protocol.Usage

	anthropicInput  int
	anthropicOutput int
	anthropicRead   int
	anthropicWrite  int
	anthropicSeen   bool
}

func newSSEUsageSniffer(upstream string) *sseUsageSniffer {
	return &sseUsageSniffer{upstream: upstream}
}

func (s *sseUsageSniffer) Write(p []byte) (int, error) {
	s.line = append(s.line, p...)
	for {
		idx := bytes.IndexByte(s.line, '\n')
		if idx < 0 {
			break
		}
		line := s.line[:idx]
		s.line = s.line[idx+1:]
		s.consumeLine(line)
	}
	return len(p), nil
}

func (s *sseUsageSniffer) consumeLine(line []byte) {
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		s.flushEvent()
		return
	}
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	value := bytes.TrimPrefix(line, []byte("data:"))
	if len(value) > 0 && value[0] == ' ' {
		value = value[1:]
	}
	if len(s.data) > 0 {
		s.data = append(s.data, '\n')
	}
	s.data = append(s.data, value...)
}

func (s *sseUsageSniffer) flushEvent() {
	data := bytes.TrimSpace(s.data)
	s.data = s.data[:0]
	if len(data) == 0 || bytes.Equal(data, []byte("[DONE]")) {
		return
	}
	if s.upstream == protocol.Anthropic {
		s.consumeAnthropicEvent(data)
		return
	}
	s.consumeOpenAIEvent(data)
}

func (s *sseUsageSniffer) consumeOpenAIEvent(data []byte) {
	var ev struct {
		Usage    *rawOpenAIUsage `json:"usage"`
		Response *struct {
			Usage *rawOpenAIUsage `json:"usage"`
		} `json:"response"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return
	}
	var raw *rawOpenAIUsage
	if ev.Usage != nil {
		raw = ev.Usage
	} else if ev.Response != nil {
		raw = ev.Response.Usage
	}
	if raw == nil {
		return
	}
	if u := raw.canonical(); hasUsage(u) {
		s.openAIUsage = u
	}
}

func (s *sseUsageSniffer) consumeAnthropicEvent(data []byte) {
	var ev struct {
		Type    string `json:"type"`
		Message *struct {
			Usage *rawAnthropicUsage `json:"usage"`
		} `json:"message"`
		Usage *rawAnthropicUsage `json:"usage"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return
	}
	switch ev.Type {
	case "message_start":
		if ev.Message != nil && ev.Message.Usage != nil {
			u := ev.Message.Usage
			s.anthropicInput = u.InputTokens
			s.anthropicOutput = u.OutputTokens
			s.anthropicRead = u.CacheReadInputTokens
			s.anthropicWrite = u.CacheCreationInputTokens
			s.anthropicSeen = true
		}
	case "message_delta":
		if ev.Usage != nil {
			u := ev.Usage
			if u.InputTokens > 0 {
				s.anthropicInput = u.InputTokens
			}
			if u.OutputTokens > 0 {
				s.anthropicOutput = u.OutputTokens
			}
			if u.CacheReadInputTokens > 0 {
				s.anthropicRead = u.CacheReadInputTokens
			}
			if u.CacheCreationInputTokens > 0 {
				s.anthropicWrite = u.CacheCreationInputTokens
			}
			s.anthropicSeen = true
		}
	}
}

func (s *sseUsageSniffer) Usage() protocol.Usage {
	s.flushEvent()
	if s.upstream != protocol.Anthropic {
		return s.openAIUsage
	}
	if !s.anthropicSeen {
		return protocol.Usage{}
	}
	input := s.anthropicInput + s.anthropicRead + s.anthropicWrite
	return protocol.Usage{
		PromptTokens:     input,
		CompletionTokens: s.anthropicOutput,
		TotalTokens:      input + s.anthropicOutput,
		CachedTokens:     s.anthropicRead,
		CacheWriteTokens: s.anthropicWrite,
	}
}

const maxUsageCaptureBytes = 4 << 20

type usageBuffer struct {
	buf       []byte
	truncated bool
}

func (b *usageBuffer) Write(p []byte) (int, error) {
	if !b.truncated {
		if len(b.buf)+len(p) > maxUsageCaptureBytes {
			b.truncated = true
			b.buf = nil
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

func (b *usageBuffer) Bytes() []byte {
	if b.truncated {
		return nil
	}
	return b.buf
}
