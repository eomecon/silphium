package protocol

import (
	"encoding/json"
	"strings"
)

const (
	OpenAI    = "openai"
	Anthropic = "anthropic"
	Responses = "responses"
)

func UpstreamProtocol(apiType string) string {
	if strings.EqualFold(strings.TrimSpace(apiType), Anthropic) {
		return Anthropic
	}
	return OpenAI
}

func InboundProtocol(path string) string {
	switch path {
	case "/v1/messages":
		return Anthropic
	case "/v1/responses":
		return Responses
	default:
		return OpenAI
	}
}

func UpstreamPath(upstream string) string {
	if upstream == Anthropic {
		return "/v1/messages"
	}
	return "/v1/chat/completions"
}

func NeedsBridge(client, upstream string) bool {
	return client != upstream
}

type Request struct {
	Model       string
	Messages    []Message
	MaxTokens   int
	Temperature *float64
	TopP        *float64
	Stream      bool
	Stop        []string
	Tools       []Tool
	ToolChoice  ToolChoice
	Reasoning   ReasoningConfig
}

type ReasoningConfig struct {
	Enabled          *bool
	Effort           string
	Budget           *int
	PreserveThinking *bool
	Display          string
	Type             string
}

type Message struct {
	Role                   string
	Content                string
	ToolCalls              []ToolCall
	ToolCallID             string
	Name                   string
	Reasoning              string
	ReasoningSignature     string
	ToolError              bool
	CacheControl           map[string]any
	ToolResultCacheControl map[string]any
}

type ToolCall struct {
	ID           string
	Name         string
	Arguments    string
	CacheControl map[string]any
}

type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

type ToolChoice struct {
	Mode string
	Name string
}

type ToolCallDelta struct {
	Index     int
	ID        string
	Type      string
	Name      string
	Arguments string
}

type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CachedTokens     int
	CacheWriteTokens int
	ReasoningTokens  int
}

type Response struct {
	ID                 string
	Model              string
	Content            string
	Reasoning          string
	ReasoningSignature string
	ToolCalls          []ToolCall
	Finish             string
	Usage              Usage
}

type Chunk struct {
	ID                 string
	Model              string
	Content            string
	Reasoning          string
	ReasoningSignature string
	ToolCalls          []ToolCallDelta
}

type StreamResult struct {
	ID           string
	Model        string
	FinishReason string
	Usage        *Usage
}
