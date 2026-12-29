package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Embedder turns text into vectors for the semantic recall route. Embed must
// return one vector per input text, in input order; Model names the vector
// space, so a row embedded under another model is recomputed instead of
// compared across incompatible spaces.
type Embedder interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Model() string
}

// maxEmbedRunes bounds each text sent to the embedder so one long memory cannot
// exceed a provider's input limit or turn a single recall into a large bill.
const maxEmbedRunes = 2000

// HTTPEmbedder calls an OpenAI-compatible POST /embeddings endpoint. It is the
// only embedder shipped in-tree: OpenAI, DashScope compatible-mode, Ollama and
// most self-hosted gateways all speak this shape, and the standard library is
// enough to talk to it without adding a provider SDK to the binary.
type HTTPEmbedder struct {
	endpoint string
	apiKey   string
	model    string
	client   *http.Client
}

// NewHTTPEmbedder builds an embedder for baseURL (e.g. https://host/v1).
func NewHTTPEmbedder(baseURL, apiKey, model string) *HTTPEmbedder {
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint != "" && !strings.HasSuffix(endpoint, "/embeddings") {
		endpoint += "/embeddings"
	}
	return &HTTPEmbedder{
		endpoint: endpoint,
		apiKey:   strings.TrimSpace(apiKey),
		model:    strings.TrimSpace(model),
		client:   &http.Client{Timeout: 20 * time.Second},
	}
}

// Model implements Embedder.
func (e *HTTPEmbedder) Model() string { return e.model }

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Embed implements Embedder.
func (e *HTTPEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if e.endpoint == "" || e.model == "" {
		return nil, errors.New("embedding 端点或模型未配置")
	}
	body, err := json.Marshal(embedRequest{Model: e.model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf("编码 embedding 请求失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("构造 embedding 请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用 embedding 接口失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("读取 embedding 响应失败: %w", err)
	}
	var decoded embedResponse
	if err := json.Unmarshal(raw, &decoded); err != nil {
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("embedding 接口返回 %s: %s", resp.Status, bodySnippet(raw))
		}
		return nil, fmt.Errorf("解析 embedding 响应失败: %w", err)
	}
	if decoded.Error != nil && decoded.Error.Message != "" {
		return nil, fmt.Errorf("embedding 接口报错: %s", decoded.Error.Message)
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("embedding 接口返回 %s: %s", resp.Status, bodySnippet(raw))
	}
	if len(decoded.Data) != len(texts) {
		return nil, fmt.Errorf("embedding 返回 %d 条，请求了 %d 条", len(decoded.Data), len(texts))
	}
	// Servers that populate index may return data out of order; servers that
	// omit it leave every index at zero, in which case the order is already the
	// request order and must not be shuffled.
	indexed := false
	for i := range decoded.Data {
		if decoded.Data[i].Index != 0 {
			indexed = true
			break
		}
	}
	if indexed {
		sort.SliceStable(decoded.Data, func(i, j int) bool { return decoded.Data[i].Index < decoded.Data[j].Index })
	}
	out := make([][]float32, len(texts))
	for i := range decoded.Data {
		if len(decoded.Data[i].Embedding) == 0 {
			return nil, fmt.Errorf("embedding 第 %d 条为空", i)
		}
		vec := make([]float32, len(decoded.Data[i].Embedding))
		for j, v := range decoded.Data[i].Embedding {
			vec[j] = float32(v)
		}
		out[i] = vec
	}
	return out, nil
}

// bodySnippet keeps an error message readable without echoing a whole body.
func bodySnippet(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if utf8.RuneCountInString(text) > 200 {
		text = string([]rune(text)[:200]) + "…"
	}
	return text
}

// truncateEmbedInput trims and bounds the text handed to the embedder.
func truncateEmbedInput(text string) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= maxEmbedRunes {
		return text
	}
	return string([]rune(text)[:maxEmbedRunes])
}

// cosine returns the cosine similarity of two vectors; zero for mismatched
// dimensions or a zero vector, which simply fails the similarity threshold.
func cosine(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

func toFloat64(vec []float32) []float64 {
	out := make([]float64, len(vec))
	for i, v := range vec {
		out[i] = float64(v)
	}
	return out
}
