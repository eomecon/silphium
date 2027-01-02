package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Completer is the non-streaming half of the model client. Extraction needs one
// short answer and no partial output, so it depends on this instead of Client;
// OpenAI implements both.
type Completer interface {
	Complete(ctx context.Context, req Request) (Reply, error)
}

// Reply is one non-streaming answer. As with Chunk, an upstream failure arrives
// as Code+Message on a successful call, while the returned error means the
// request never started.
type Reply struct {
	Text    string
	Code    string
	Message string
	// Usage is the token accounting the endpoint reported for this reply
	// (zero when the endpoint sent none). Callers that bill or attribute
	// usage read it after a successful Complete.
	Usage Usage
}

// CodeBadResponse means the endpoint answered 2xx without a usable completion.
const CodeBadResponse = "bad_response"

// completePayload is the request body. stream is left out: a body that says
// stream=false is not the same thing to every gateway.
type completePayload struct {
	Model       string        `json:"model"`
	Messages    []wireMessage `json:"messages"`
	Temperature *float64      `json:"temperature,omitempty"`
}

// completeResponse is the reply shape; error covers both a 2xx with an error
// object and the usual choices list.
type completeResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Error *streamError `json:"error"`
	Usage *wireUsage   `json:"usage"`
}

// Complete implements Completer.
func (c *OpenAI) Complete(ctx context.Context, req Request) (Reply, error) {
	model := req.Model
	if model == "" {
		model = c.cfg.Model
	}
	switch {
	case c.cfg.BaseURL == "":
		return Reply{}, errors.New("llm: 未配置 base URL")
	case model == "":
		return Reply{}, errors.New("llm: 未指定 model")
	case len(req.Messages) == 0:
		return Reply{}, errors.New("llm: 消息列表为空")
	}

	payload := completePayload{Model: model, Temperature: req.Temperature}
	for _, m := range req.Messages {
		payload.Messages = append(payload.Messages, wireMessage{Role: m.Role, Content: m.Content})
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return Reply{}, fmt.Errorf("llm: 编码请求失败: %w", err)
	}

	timeout := c.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	url := strings.TrimRight(c.cfg.BaseURL, "/") + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return Reply{}, fmt.Errorf("llm: 构造请求失败: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Reply{}, fmt.Errorf("llm: 请求已取消: %w", ctxErr)
		}
		return Reply{}, fmt.Errorf("llm: 连接 %s 失败: %w", c.cfg.BaseURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return Reply{Code: StatusCode(resp.StatusCode), Message: readErrorBody(resp.Body)}, nil
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		if reqCtx.Err() != nil {
			return Reply{Code: CodeTimeout, Message: "读取响应超时或中断"}, nil
		}
		return Reply{Code: CodeBadResponse, Message: "读响应体失败: " + err.Error()}, nil
	}

	var parsed completeResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Reply{Code: CodeBadResponse, Message: "解析响应失败: " + err.Error()}, nil
	}
	if parsed.Error != nil {
		return Reply{Code: CodeUpstreamError, Message: upstreamMessage(*parsed.Error)}, nil
	}
	if len(parsed.Choices) == 0 {
		return Reply{Code: CodeBadResponse, Message: "响应里没有 choices"}, nil
	}
	return Reply{Text: parsed.Choices[0].Message.Content, Usage: parsed.Usage.canonical()}, nil
}

// maxBody bounds a non-streaming response. 4 MiB is far more than a memory
// extraction answer and keeps a runaway endpoint from filling memory.
const maxBody = 4 << 20
