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
	// BailianCodingPlanBaseURL is the OpenAI-compatible endpoint for Aliyun
	// Bailian Coding Plan.
	BailianCodingPlanBaseURL = "https://coding.dashscope.aliyuncs.com/v1"
	// BailianCodingPlanConsoleURL is the Coding Plan page in the Bailian
	// console.
	BailianCodingPlanConsoleURL = "https://bailian.console.aliyun.com/cn-beijing/subscription/coding-plan"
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

// IsBailianCodingPlanBaseURL reports whether raw points at the Bailian Coding
// Plan inference domain.
func IsBailianCodingPlanBaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return strings.ToLower(u.Hostname()) == "coding.dashscope.aliyuncs.com"
}

// IsBailianTokenPlanKey reports whether raw has the Bailian plan API key
// prefix. Token Plan and Coding Plan both use this prefix.
func IsBailianTokenPlanKey(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), "sk-sp-")
}

// IsBailianCodingPlanProvider reports whether a provider is configured for
// Bailian Coding Plan.
func IsBailianCodingPlanProvider(p ProviderConfig) bool {
	p = p.Normalized()
	return IsBailianCodingPlanBaseURL(p.BaseURL)
}

// IsBailianTokenPlanProvider reports whether a provider is configured for
// Bailian Token Plan, based on its base URL or API key prefix.
func IsBailianTokenPlanProvider(p ProviderConfig) bool {
	p = p.Normalized()
	if IsBailianCodingPlanBaseURL(p.BaseURL) {
		return false
	}
	return IsBailianTokenPlanBaseURL(p.BaseURL) || IsBailianTokenPlanKey(p.APIKey)
}
