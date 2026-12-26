package service

import (
	"fmt"
	"sort"
	"strings"
)

const (
	BillingCodingPlan = "coding_plan"
	BillingPostpaid   = "postpaid"

	CapabilityChat        = "chat"
	CapabilityCode        = "code"
	CapabilityReasoning   = "reasoning"
	CapabilityLongContext = "long_context"
	CapabilityVision      = "vision"
	CapabilityTools       = "tools"
)

// ModelMetadata describes how the router may use a model. Zero values mean
// "unknown": the model stays eligible and contributes no preference.
type ModelMetadata struct {
	Billing       string   `toml:"billing,omitempty" json:"billing,omitempty"`
	Capabilities  []string `toml:"capabilities,omitempty" json:"capabilities,omitempty"`
	ContextWindow int      `toml:"context_window,omitempty" json:"context_window,omitempty"`
	Quality       int      `toml:"quality,omitempty" json:"quality,omitempty"`
	Cost          int      `toml:"cost,omitempty" json:"cost,omitempty"`
	Priority      int      `toml:"priority,omitempty" json:"priority,omitempty"`
}

// NormalizeBilling maps accepted spellings to one of the canonical billing
// types. Unknown non-empty values are lowercased and left for validation to
// reject.
func NormalizeBilling(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	v = strings.NewReplacer("-", "_", " ", "_").Replace(v)
	switch v {
	case "", "auto":
		return ""
	case "coding", "coding_plan", "codingplan", "plan_coding":
		return BillingCodingPlan
	case "postpaid", "post_paid", "token", "token_plan", "tokenplan", "plan_token",
		"payg", "pay_as_you_go", "payasyougo", "metered", "usage", "on_demand", "ondemand":
		return BillingPostpaid
	default:
		return v
	}
}

func normalizeCapability(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	v = strings.NewReplacer("-", "_", " ", "_").Replace(v)
	switch v {
	case "long", "long_context", "longcontext":
		return CapabilityLongContext
	case "tool", "tools", "function_calling", "function":
		return CapabilityTools
	case "coding":
		return CapabilityCode
	default:
		return v
	}
}

func validCapability(v string) bool {
	switch v {
	case CapabilityChat, CapabilityCode, CapabilityReasoning, CapabilityLongContext, CapabilityVision, CapabilityTools:
		return true
	default:
		return false
	}
}

// Normalized trims and deduplicates metadata values.
func (m ModelMetadata) Normalized() ModelMetadata {
	m.Billing = NormalizeBilling(m.Billing)
	if len(m.Capabilities) > 0 {
		seen := make(map[string]struct{}, len(m.Capabilities))
		caps := make([]string, 0, len(m.Capabilities))
		for _, raw := range m.Capabilities {
			c := normalizeCapability(raw)
			if c == "" {
				continue
			}
			if _, ok := seen[c]; ok {
				continue
			}
			seen[c] = struct{}{}
			caps = append(caps, c)
		}
		m.Capabilities = caps
	}
	return m
}

func (m ModelMetadata) IsZero() bool {
	m = m.Normalized()
	return m.Billing == "" && len(m.Capabilities) == 0 && m.ContextWindow == 0 &&
		m.Quality == 0 && m.Cost == 0 && m.Priority == 0
}

// Validate checks metadata ranges and enum values. Empty fields are allowed.
func (m ModelMetadata) Validate() error {
	m = m.Normalized()
	if m.Billing != "" && !ValidBilling(m.Billing) {
		return fmt.Errorf("unsupported billing %q (want %s or %s)", m.Billing, BillingCodingPlan, BillingPostpaid)
	}
	for _, c := range m.Capabilities {
		if !validCapability(c) {
			return fmt.Errorf("unsupported capability %q", c)
		}
	}
	if m.ContextWindow < 0 {
		return fmt.Errorf("context_window must be >= 0")
	}
	if m.Quality < 0 || m.Quality > 5 {
		return fmt.Errorf("quality must be between 0 and 5")
	}
	if m.Cost < 0 || m.Cost > 5 {
		return fmt.Errorf("cost must be between 0 and 5")
	}
	if m.Priority < 0 || m.Priority > 100 {
		return fmt.Errorf("priority must be between 0 and 100")
	}
	return nil
}

// ValidBilling reports whether billing is a canonical billing value.
func ValidBilling(billing string) bool {
	switch billing {
	case BillingCodingPlan, BillingPostpaid:
		return true
	default:
		return false
	}
}

// BillingClass collapses billing values into the two routing classes:
// coding_plan is preferred while healthy; unmarked and postpaid values are postpaid.
func BillingClass(billing string) string {
	if NormalizeBilling(billing) == BillingCodingPlan {
		return BillingCodingPlan
	}
	return BillingPostpaid
}

// EffectiveBilling resolves model-level billing first, then the provider default.
func EffectiveBilling(providerBilling string, m ModelMetadata) string {
	if b := NormalizeBilling(m.Billing); b != "" {
		return b
	}
	return NormalizeBilling(providerBilling)
}

// NormalizeModelMeta trims keys and drops empty entries.
func NormalizeModelMeta(meta map[string]ModelMetadata) map[string]ModelMetadata {
	if len(meta) == 0 {
		return nil
	}
	out := make(map[string]ModelMetadata, len(meta))
	for rawModel, rawMeta := range meta {
		model := strings.TrimSpace(rawModel)
		if model == "" {
			continue
		}
		m := rawMeta.Normalized()
		if m.IsZero() {
			continue
		}
		out[model] = m
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SortedModelMetaKeys is used by validation and display for deterministic output.
func SortedModelMetaKeys(meta map[string]ModelMetadata) []string {
	keys := make([]string, 0, len(meta))
	for k := range meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
