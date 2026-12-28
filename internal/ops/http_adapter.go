package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

type httpResponseResult struct {
	StatusCode          int
	Body                []byte
	MediaType           string
	Duration            time.Duration
	TimedOut            bool
	OutputLimitExceeded bool
}

func performHTTPRequest(ctx context.Context, e *Executor, prep *preparedStep, headers http.Header) (httpResponseResult, error) {
	if !networkAllowed(prep.profile, prep.resolved.Adapter) {
		return httpResponseResult{}, execError(ErrorKindNetworkDenied, "网络访问被 profile policy 或 adapter network 策略拒绝")
	}
	timeout := prep.timeout
	if timeout <= 0 {
		timeout = defaultSandboxTimeout
	}
	maxBytes := prep.maxOutput
	if maxBytes <= 0 {
		maxBytes = DefaultEvidenceMaxBytes
	}
	start := time.Now()
	timeoutCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(timeoutCtx, prep.method, prep.targetURL, nil)
	if err != nil {
		return httpResponseResult{}, execError(ErrorKindInvalidAdapter, fmt.Sprintf("构造 HTTP 请求失败: %v", err))
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	client := e.opts.HTTPClient
	if client == nil {
		client = &http.Client{
			Transport: http.DefaultTransport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return httpResponseResult{Duration: time.Since(start)}, classifyHTTPError(ctx, timeoutCtx, err, timeout)
	}
	defer func() { _ = resp.Body.Close() }()
	result := httpResponseResult{
		StatusCode: resp.StatusCode,
		MediaType:  resp.Header.Get("Content-Type"),
	}
	if result.MediaType == "" {
		result.MediaType = "text/plain"
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	result.Duration = time.Since(start)
	if readErr != nil {
		result.Body = body
		return result, classifyHTTPError(ctx, timeoutCtx, readErr, timeout)
	}
	if len(body) > maxBytes {
		result.Body = body[:maxBytes]
		result.OutputLimitExceeded = true
		return result, execError(ErrorKindOutputLimit, fmt.Sprintf("HTTP 响应超过上限 %d 字节，已截断并终止", maxBytes))
	}
	result.Body = body
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return result, execError(ErrorKindHTTPStatus, fmt.Sprintf("HTTP 状态码 %d", resp.StatusCode))
	}
	return result, nil
}

func classifyHTTPError(parent, timeoutCtx context.Context, err error, timeout time.Duration) *ExecutionError {
	if parent.Err() != nil {
		return execError(ErrorKindCanceled, "HTTP 请求已取消")
	}
	if errors.Is(timeoutCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return execError(ErrorKindTimeout, fmt.Sprintf("HTTP 请求超时（%s）", timeout))
	}
	return execError(ErrorKindHTTPError, fmt.Sprintf("HTTP 请求失败: %v", err))
}
