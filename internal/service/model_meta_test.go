package service

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestNormalizeBillingAliases(t *testing.T) {
	cases := map[string]string{
		"":              "",
		"auto":          "",
		"coding":        BillingCodingPlan,
		"Coding-Plan":   BillingCodingPlan,
		"codingplan":    BillingCodingPlan,
		"token":         BillingPostpaid,
		"Token Plan":    BillingPostpaid,
		"pay-as-you-go": BillingPostpaid,
		"metered":       BillingPostpaid,
		"ON_DEMAND":     BillingPostpaid,
		"unknown-plan":  "unknown_plan",
	}
	for input, want := range cases {
		if got := NormalizeBilling(input); got != want {
			t.Errorf("NormalizeBilling(%q) = %q, want %q", input, got, want)
		}
	}
	for _, input := range []string{"", "token_plan", "payg", "unknown-plan", "Token Plan"} {
		if got := BillingClass(input); got != BillingPostpaid {
			t.Errorf("BillingClass(%q) = %q, want %q", input, got, BillingPostpaid)
		}
	}
	if got := BillingClass("Coding Plan"); got != BillingCodingPlan {
		t.Errorf("BillingClass(coding plan) = %q, want %q", got, BillingCodingPlan)
	}
}

func TestModelMetadataNormalizedAndValidate(t *testing.T) {
	meta := ModelMetadata{
		Billing:       "Coding-Plan",
		Capabilities:  []string{"coding", "long", "function_calling", "code", " "},
		ContextWindow: 128000,
		Quality:       4,
		Cost:          2,
		Priority:      50,
	}
	got := meta.Normalized()
	wantCaps := []string{CapabilityCode, CapabilityLongContext, CapabilityTools}
	if got.Billing != BillingCodingPlan {
		t.Errorf("billing = %q, want %q", got.Billing, BillingCodingPlan)
	}
	if !reflect.DeepEqual(got.Capabilities, wantCaps) {
		t.Errorf("capabilities = %v, want %v", got.Capabilities, wantCaps)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("Validate valid metadata: %v", err)
	}

	invalid := []ModelMetadata{
		{Billing: "mystery"},
		{Capabilities: []string{"telepathy"}},
		{ContextWindow: -1},
		{Quality: 6},
		{Quality: -1},
		{Cost: 6},
		{Cost: -1},
		{Priority: 101},
		{Priority: -1},
	}
	for _, m := range invalid {
		if err := m.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", m)
		}
	}
}

func TestEffectiveBilling(t *testing.T) {
	if got := EffectiveBilling(BillingCodingPlan, ModelMetadata{}); got != BillingCodingPlan {
		t.Errorf("provider fallback = %q, want coding_plan", got)
	}
	if got := EffectiveBilling(BillingCodingPlan, ModelMetadata{Billing: BillingPostpaid}); got != BillingPostpaid {
		t.Errorf("model override = %q, want postpaid", got)
	}
	if got := EffectiveBilling("Token Plan", ModelMetadata{}); got != BillingPostpaid {
		t.Errorf("normalized provider billing = %q, want postpaid", got)
	}
}

func TestNormalizeModelMetaDropsEmptyEntries(t *testing.T) {
	got := NormalizeModelMeta(map[string]ModelMetadata{
		" model-a ": {Billing: "coding-plan", Capabilities: []string{"tool", "tools"}},
		"empty":     {},
		"  ":        {Quality: 3},
	})
	want := map[string]ModelMetadata{
		"model-a": {Billing: BillingCodingPlan, Capabilities: []string{CapabilityTools}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("NormalizeModelMeta = %+v, want %+v", got, want)
	}
	if NormalizeModelMeta(map[string]ModelMetadata{"x": {}}) != nil {
		t.Error("all-empty metadata should normalize to nil")
	}
}

func TestGatewayConfigValidatesModelMetadata(t *testing.T) {
	base := func() GatewayConfig {
		return GatewayConfig{
			AutoRoute: true,
			Providers: []ProviderConfig{{
				Name:    "alpha",
				BaseURL: "https://alpha.example/v1",
				Models:  []string{"m1"},
			}},
		}
	}
	valid := base()
	valid.Providers[0].Billing = BillingCodingPlan
	valid.Providers[0].ModelMeta = map[string]ModelMetadata{
		"m1": {Capabilities: []string{CapabilityCode}, ContextWindow: 128000, Quality: 4, Priority: 10},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*ProviderConfig)
	}{
		{name: "invalid provider billing", mutate: func(p *ProviderConfig) { p.Billing = "mystery" }},
		{name: "invalid model metadata", mutate: func(p *ProviderConfig) {
			p.ModelMeta = map[string]ModelMetadata{"m1": {Quality: 9}}
		}},
		{name: "unknown model_meta entry", mutate: func(p *ProviderConfig) {
			p.ModelMeta = map[string]ModelMetadata{"ghost": {Quality: 1}}
		}},
	}
	for _, tc := range cases {
		cfg := base()
		tc.mutate(&cfg.Providers[0])
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: Validate = nil, want error", tc.name)
		}
	}
}

func TestAutoRouteConfigRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	cfg := DefaultConfig()
	cfg.Gateway.AutoRoute = true
	cfg.Gateway.DefaultModel = "m1"
	cfg.Gateway.Providers = []ProviderConfig{{
		Name:    "alpha",
		BaseURL: "https://alpha.example/v1",
		APIKey:  "k",
		Models:  []string{"m1", "m2"},
		Billing: "Coding-Plan",
		ModelMeta: map[string]ModelMetadata{
			"m1": {Capabilities: []string{"coding"}, ContextWindow: 128000, Quality: 4, Cost: 1, Priority: 20},
			"m2": {Billing: "pay-as-you-go"},
		},
	}}
	if err := cfg.Gateway.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	gw := loaded.Gateway
	if !gw.AutoRoute {
		t.Error("auto_route not persisted")
	}
	if len(gw.Providers) != 1 {
		t.Fatalf("providers = %d, want 1", len(gw.Providers))
	}
	p := gw.Providers[0].Normalized()
	if p.Billing != BillingCodingPlan {
		t.Errorf("billing = %q, want coding_plan", p.Billing)
	}
	m1, ok := p.ModelMeta["m1"]
	if !ok {
		t.Fatalf("model_meta missing m1: %+v", p.ModelMeta)
	}
	if m1.ContextWindow != 128000 || m1.Quality != 4 || m1.Cost != 1 || m1.Priority != 20 ||
		!reflect.DeepEqual(m1.Capabilities, []string{CapabilityCode}) {
		t.Errorf("m1 metadata = %+v", m1)
	}
	m2, ok := p.ModelMeta["m2"]
	if !ok || m2.Billing != BillingPostpaid {
		t.Errorf("m2 metadata = %+v, want postpaid billing", m2)
	}
}
