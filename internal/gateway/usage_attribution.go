package gateway

import (
	"context"
	"net/http"
	"strings"

	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/protocol"
)

// Usage feature labels recorded on gateway_usage.feature. The model page and
// the exported monthly report map them to words: 对话 / 研判 / 周报 / 自动任务.
const (
	FeatureChat   = "chat"
	FeatureTriage = "triage"
	FeatureReport = "report"
	FeatureAuto   = "auto"
)

// featureHeader lets a proxied client declare what the request is for, so a
// one-off script calling /v1/messages can be attributed to 周报 or 自动任务
// instead of 对话. Unknown values are ignored (recorded as chat).
const featureHeader = "X-Silphium-Feature"

func validUsageFeature(feature string) bool {
	switch feature {
	case FeatureChat, FeatureTriage, FeatureReport, FeatureAuto:
		return true
	default:
		return false
	}
}

// requestFeature returns the feature label for a proxied request: the
// X-Silphium-Feature header when it names a known feature, otherwise chat.
// The header is consumed so it never reaches an upstream provider.
func requestFeature(r *http.Request) string {
	feature := strings.ToLower(strings.TrimSpace(r.Header.Get(featureHeader)))
	r.Header.Del(featureHeader)
	if validUsageFeature(feature) {
		return feature
	}
	return FeatureChat
}

// featureCompleter wraps a background model client (triage and, later, the
// weekly report and automatic tasks) and records each successful call as a
// gateway usage row: caller local, the feature it was built for, and the
// provider / account / vendor the call actually ran on.
type featureCompleter struct {
	s        *Server
	inner    llm.Completer
	feature  string
	provider string
	account  string
	vendor   string
	model    string
}

// Complete implements llm.Completer.
func (c featureCompleter) Complete(ctx context.Context, req llm.Request) (llm.Reply, error) {
	reply, err := c.inner.Complete(ctx, req)
	if err != nil || reply.Code != "" {
		return reply, err
	}
	u := reply.Usage
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.TotalTokens == 0 {
		return reply, nil
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = c.model
	}
	c.s.persistUsage(RequestRecord{
		Endpoint: "background/" + c.feature,
		Vendor:   c.vendor,
		Model:    model,
		Provider: c.provider,
		Account:  c.account,
		Caller:   callerLocal,
		Feature:  c.feature,
		Usage: protocol.Usage{
			PromptTokens:     u.PromptTokens,
			CompletionTokens: u.CompletionTokens,
			TotalTokens:      u.TotalTokens,
			CachedTokens:     u.CachedTokens,
			CacheWriteTokens: u.CacheWriteTokens,
		},
	})
	return reply, nil
}
