package service

import "testing"

func TestBailianTokenPlanDetection(t *testing.T) {
	baseURLs := map[string]bool{
		BailianTokenPlanBaseURL: true,
		"https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/":    true,
		"https://token-plan.cn-beijing.maas.aliyuncs.com":                        true,
		"https://token-plan.ap-southeast-1.maas.aliyuncs.com/compatible-mode/v1": true,
		"https://dashscope.aliyuncs.com/compatible-mode/v1":                      false,
		"https://token-plan.example.com/compatible-mode/v1":                      false,
		"": false,
	}
	for raw, want := range baseURLs {
		if got := IsBailianTokenPlanBaseURL(raw); got != want {
			t.Errorf("IsBailianTokenPlanBaseURL(%q) = %v, want %v", raw, got, want)
		}
	}

	if !IsBailianTokenPlanKey("sk-sp-abc") {
		t.Error("sk-sp- key should be detected as Token Plan")
	}
	if IsBailianTokenPlanKey("sk-abc") {
		t.Error("ordinary sk- key should not be detected as Token Plan")
	}

	p := ProviderConfig{Name: "bailian", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", APIKey: "sk-sp-abc"}
	if !IsBailianTokenPlanProvider(p) {
		t.Error("Token Plan key should mark provider as Token Plan")
	}
	p.APIKey = "sk-abc"
	if IsBailianTokenPlanProvider(p) {
		t.Error("regular provider should not be marked as Token Plan")
	}
}

func TestBailianCodingPlanDetection(t *testing.T) {
	baseURLs := map[string]bool{
		BailianCodingPlanBaseURL:                            true,
		"https://coding.dashscope.aliyuncs.com/v1/":         true,
		"https://coding.dashscope.aliyuncs.com":             true,
		"https://dashscope.aliyuncs.com/compatible-mode/v1": false,
		BailianTokenPlanBaseURL:                             false,
		"https://coding.example.com/v1":                     false,
		"":                                                  false,
	}
	for raw, want := range baseURLs {
		if got := IsBailianCodingPlanBaseURL(raw); got != want {
			t.Errorf("IsBailianCodingPlanBaseURL(%q) = %v, want %v", raw, got, want)
		}
	}

	coding := ProviderConfig{Name: "coding-plan-bailian", BaseURL: BailianCodingPlanBaseURL, APIKey: "sk-sp-abc"}
	if !IsBailianCodingPlanProvider(coding) {
		t.Error("Coding Plan endpoint should mark provider as Coding Plan")
	}
	if IsBailianTokenPlanProvider(coding) {
		t.Error("Coding Plan key and endpoint must not be classified as Token Plan")
	}
}
