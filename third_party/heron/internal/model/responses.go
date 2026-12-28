package model

import "errors"
import "github.com/eomecon/heron/internal/jsonx"
import "io"
import "net/http"
import "strconv"
import "strings"
import "time"
import "github.com/eomecon/heron/internal/action"
import "github.com/eomecon/heron/internal/msg"

// Responses is a client for the OpenAI Responses API (/v1/responses).
// The wire shape differs from chat/completions in four places: the endpoint,
// a flat tool schema, item-based input/output instead of role messages, and
// token counts under "usage.input_tokens"/"output_tokens".
type Responses struct {
	cfg    Config
	client *http.Client
}

// NewResponses builds a Responses client.
func NewResponses(cfg Config, getenv func(string) string) *Responses {
	cfg = resolveConfig(cfg, getenv)
	return &Responses{
		cfg:    cfg,
		client: &http.Client{Timeout: time.Duration(cfg.TimeoutSecs) * time.Second},
	}
}

// Name returns the configured model name.
func (r *Responses) Name() string {
	return r.cfg.Name
}

// TemplateVars exposes config values to prompt templates.
func (r *Responses) TemplateVars() map[string]any {
	return map[string]any{
		"model_name": r.cfg.Name,
		"model_cost": 0.0,
	}
}

// Query sends the conversation and returns one assistant turn.
// The returned message keeps the raw response object so history can be
// replayed: FlattenMessages expands it back into output items.
func (r *Responses) Query(msgs []msg.Message) (msg.Message, error) {
	payload := map[string]any{
		"model": r.cfg.Name,
		"input": action.FlattenMessages(msgs),
		"tools": []any{action.ResponsesTool()},
	}
	if r.cfg.Temperature > 0 {
		payload["temperature"] = r.cfg.Temperature
	}
	if r.cfg.MaxTokens > 0 {
		payload["max_output_tokens"] = r.cfg.MaxTokens
	}

	raw, err := postJSON(r.client, r.cfg, "/responses", payload)
	if err != nil {
		return nil, err
	}
	var resp responsesBody
	if e := jsonx.Unmarshal(raw, &resp); e != nil {
		return nil, errors.New("decoding response: " + e.Error())
	}

	cost := r.price(resp.Usage)
	assistant := msg.Message{
		"role":    "assistant",
		"content": resp.textContent(),
		"object":  "response",
		"output":  resp.Output,
	}
	assistant["extra"] = map[string]any{
		"cost":          cost,
		"usage":         usageMapResponses(resp.Usage),
		"finish_reason": resp.finishReason(),
		"timestamp":     float64(time.Now().UnixNano()) / 1e9,
		"status":        resp.Status,
	}
	return assistant, nil
}

type responsesBody struct {
	Object           string           `json:"object"`
	Status           string           `json:"status"`
	Output           []map[string]any `json:"output"`
	IncompleteDetail struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage struct {
		InputTokens        int `json:"input_tokens"`
		OutputTokens       int `json:"output_tokens"`
		TotalTokens        int `json:"total_tokens"`
		InputTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

// textContent joins every output_text part. Reasoning items are skipped.
func (b responsesBody) textContent() string {
	parts := make([]string, 0, 2)
	for _, item := range b.Output {
		if t, _ := item["type"].(string); t != "message" {
			continue
		}
		content, _ := item["content"].([]any)
		for _, part := range content {
			pm, ok := part.(map[string]any)
			if !ok {
				continue
			}
			if pt, _ := pm["type"].(string); pt == "output_text" {
				if s, ok := pm["text"].(string); ok {
					parts = append(parts, s)
				}
			}
		}
	}
	return strings.Join(parts, "\n")
}

// finishReason maps the Responses status onto the chat/completions vocabulary
// so one format-error template works for both transports.
func (b responsesBody) finishReason() string {
	if b.Status != "incomplete" {
		return b.Status
	}
	if b.IncompleteDetail.Reason == "max_output_tokens" {
		return "length"
	}
	return b.Status
}

func usageMapResponses(u struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}) map[string]any {
	return map[string]any{
		"prompt_tokens":     u.InputTokens,
		"completion_tokens": u.OutputTokens,
		"total_tokens":      u.TotalTokens,
		"cached_tokens":     u.InputTokensDetails.CachedTokens,
	}
}

func (r *Responses) price(u struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}) float64 {
	return float64(u.InputTokens)*r.cfg.PriceInput/1e6 + float64(u.OutputTokens)*r.cfg.PriceOutput/1e6
}

// Serialize records the transport config in the trajectory.
func (r *Responses) Serialize() map[string]any {
	return map[string]any{
		"info": map[string]any{
			"config": map[string]any{
				"model": map[string]any{
					"name":        r.cfg.Name,
					"base_url":    r.cfg.BaseURL,
					"max_tokens":  r.cfg.MaxTokens,
					"temperature": r.cfg.Temperature,
				},
				"model_type": "heron/internal/model.Responses",
			},
		},
	}
}

// postJSON is the shared request/retry path for both transports.
func postJSON(client *http.Client, cfg Config, path string, payload any) ([]byte, error) {
	body, err := jsonx.Marshal(payload)
	if err != nil {
		return nil, errors.New("encoding request: " + err.Error())
	}
	url := strings.TrimRight(cfg.BaseURL, "/") + path
	var lastErr error
	for attempt := 0; attempt < cfg.MaxRetries+1; attempt++ {
		if attempt > 0 {
			time.Sleep(backoffFor(attempt))
		}
		raw, retryable, e := doOnce(client, cfg, url, body)
		if e == nil {
			return raw, nil
		}
		lastErr = e
		if !retryable {
			return nil, e
		}
	}
	return nil, lastErr
}

func doOnce(client *http.Client, cfg Config, url string, body []byte) ([]byte, bool, error) {
	req, err := http.NewRequest("POST", url, strings.NewReader(string(body)))
	if err != nil {
		return nil, false, errors.New("building request: " + err.Error())
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	for _, h := range cfg.ExtraHeaders {
		k, v, ok := strings.Cut(h, ":")
		if ok {
			req.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, true, errors.New("request failed: " + err.Error())
	}
	defer resp.Body.Close()
	raw, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, true, errors.New("reading response: " + readErr.Error())
	}

	if resp.StatusCode == 200 {
		return raw, false, nil
	}
	detail := strings.TrimSpace(string(raw))
	if len(detail) > 800 {
		detail = detail[:800] + "..."
	}
	retryable := resp.StatusCode == 429 || resp.StatusCode >= 500
	return nil, retryable, errors.New("http " + strconv.Itoa(resp.StatusCode) + ": " + detail)
}
