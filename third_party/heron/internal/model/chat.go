package model

import "errors"
import "github.com/eomecon/heron/internal/jsonx"
import "math/rand"
import "net/http"
import "time"
import "github.com/eomecon/heron/internal/action"
import "github.com/eomecon/heron/internal/msg"

// Config is everything the transport needs. Prices are USD per 1M tokens.
type Config struct {
	Name         string   `yaml:"name"`
	BaseURL      string   `yaml:"base_url"`
	APIKeyEnv    string   `yaml:"api_key_env"`
	APIKey       string   `yaml:"api_key"`
	Temperature  float64  `yaml:"temperature"`
	MaxTokens    int      `yaml:"max_tokens"`
	Transport    string   `yaml:"transport"`
	TimeoutSecs  int      `yaml:"timeout_secs"`
	MaxRetries   int      `yaml:"max_retries"`
	PriceInput   float64  `yaml:"price_input"`
	PriceOutput  float64  `yaml:"price_output"`
	ExtraHeaders []string `yaml:"extra_headers"`
}

// Chat is an OpenAI-compatible chat/completions client with bash tool calling.
// It is stateless: cost, call counts and messages live in the agent.
type Chat struct {
	cfg    Config
	client *http.Client
}

// resolveConfig applies transport defaults and resolves the API key.
// Shared by both transports so they cannot drift apart.
func resolveConfig(cfg Config, getenv func(string) string) Config {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	if cfg.TimeoutSecs <= 0 {
		cfg.TimeoutSecs = 180
	}
	if cfg.MaxRetries <= 0 {
		cfg.MaxRetries = 2
	}
	key := cfg.APIKey
	if key == "" && cfg.APIKeyEnv != "" {
		key = getenv(cfg.APIKeyEnv)
	}
	if key == "" {
		key = getenv("OPENAI_API_KEY")
	}
	cfg.APIKey = key
	return cfg
}

// backoffFor is exponential with jitter, capped so a retry storm stays sane.
func backoffFor(attempt int) time.Duration {
	base := 500 * (1 << (attempt - 1))
	if base > 8000 {
		base = 8000
	}
	return time.Duration(base)*time.Millisecond + time.Duration(rand.Intn(250))*time.Millisecond
}

// NewChat builds a client, resolving the API key from the environment.
func NewChat(cfg Config, getenv func(string) string) *Chat {
	cfg = resolveConfig(cfg, getenv)
	return &Chat{
		cfg:    cfg,
		client: &http.Client{Timeout: time.Duration(cfg.TimeoutSecs) * time.Second},
	}
}

// Name returns the configured model name.
func (c *Chat) Name() string {
	return c.cfg.Name
}

// TemplateVars exposes config values to prompt templates.
func (c *Chat) TemplateVars() map[string]any {
	return map[string]any{
		"model_name": c.cfg.Name,
		"model_cost": 0.0,
	}
}

// Query sends the conversation and returns one assistant message with
// parsed actions and cost already attached to extra.
func (c *Chat) Query(msgs []msg.Message) (msg.Message, error) {
	payload := map[string]any{
		"model":    c.cfg.Name,
		"messages": msg.WireAll(msgs),
		"tools":    []any{bashToolSchema()},
	}
	if c.cfg.Temperature > 0 {
		payload["temperature"] = c.cfg.Temperature
	}
	if c.cfg.MaxTokens > 0 {
		payload["max_tokens"] = c.cfg.MaxTokens
	}

	raw, err := postJSON(c.client, c.cfg, "/chat/completions", payload)
	if err != nil {
		return nil, err
	}
	var resp chatResponse
	if e := jsonx.Unmarshal(raw, &resp); e != nil {
		return nil, errors.New("decoding response: " + e.Error())
	}
	if len(resp.Choices) == 0 {
		return nil, errors.New("response carried no choices")
	}
	choice := resp.Choices[0]

	cost := c.price(resp.Usage)
	assistant := msg.NewMessage("assistant", choice.Message.Content, nil).
		WithExtra("cost", cost).
		WithExtra("usage", usageMap(resp.Usage)).
		WithExtra("finish_reason", choice.FinishReason).
		WithExtra("timestamp", float64(time.Now().UnixNano())/1e9)
	if len(choice.Message.ToolCalls) > 0 {
		assistant["tool_calls"] = toolCallsWire(choice.Message.ToolCalls)
		assistant = assistant.WithExtra("tool_calls", choice.Message.ToolCalls)
	}
	return assistant, nil
}

// ToolCalls pulls the typed tool calls back out of a message.
func ToolCalls(m msg.Message) []action.ToolCall {
	if v, ok := m.Extra()["tool_calls"].([]action.ToolCall); ok {
		return v
	}
	return nil
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	PromptDetails    struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   string            `json:"content"`
			ToolCalls []action.ToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage Usage `json:"usage"`
}

func usageMap(u Usage) map[string]any {
	return map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"total_tokens":      u.TotalTokens,
		"cached_tokens":     u.PromptDetails.CachedTokens,
	}
}

func (c *Chat) price(u Usage) float64 {
	return float64(u.PromptTokens)*c.cfg.PriceInput/1e6 + float64(u.CompletionTokens)*c.cfg.PriceOutput/1e6
}

func toolCallsWire(calls []action.ToolCall) []map[string]any {
	out := make([]map[string]any, 0, len(calls))
	for _, tc := range calls {
		out = append(out, map[string]any{
			"id":   tc.ID,
			"type": "function",
			"function": map[string]any{
				"name":      tc.Function.Name,
				"arguments": tc.Function.Arguments,
			},
		})
	}
	return out
}

// bashToolSchema is the one tool the model may call.
func bashToolSchema() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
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
		},
	}
}

// Serialize records the transport config in the trajectory.
func (c *Chat) Serialize() map[string]any {
	return map[string]any{
		"info": map[string]any{
			"config": map[string]any{
				"model": map[string]any{
					"name":        c.cfg.Name,
					"base_url":    c.cfg.BaseURL,
					"max_tokens":  c.cfg.MaxTokens,
					"temperature": c.cfg.Temperature,
				},
				"model_type": "heron/internal/model.Chat",
			},
		},
	}
}
