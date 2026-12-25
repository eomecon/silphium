package service

import (
	"net/url"
	"strings"
)

const (
	// BailianTokenPlanBaseURL is the OpenAI-compatible endpoint for Aliyun
	// Bailian Token Plan.
	BailianTokenPlanBaseURL = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
	// BailianTokenPlanConsoleURL is the personal Token Plan page in the
	// Bailian console.
	BailianTokenPlanConsoleURL = "https://bailian.console.aliyun.com/cn-beijing/subscription/token-plan/personal"
)

// IsBailianTokenPlanBaseURL reports whether raw points at the Bailian Token
// Plan inference domain.
func IsBailianTokenPlanBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "token-plan.cn-beijing.maas.aliyuncs.com" ||
		(strings.HasPrefix(host, "token-plan.") && strings.HasSuffix(host, ".maas.aliyuncs.com"))
}

// IsBailianTokenPlanKey reports whether raw has the Token Plan API key prefix.
func IsBailianTokenPlanKey(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), "sk-sp-")
}

// IsBailianTokenPlanProvider reports whether a provider is configured for
// Bailian Token Plan, based on its base URL or API key prefix.
func IsBailianTokenPlanProvider(p ProviderConfig) bool {
	p = p.Normalized()
	return IsBailianTokenPlanBaseURL(p.BaseURL) || IsBailianTokenPlanKey(p.APIKey)
}
