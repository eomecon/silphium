package service

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddingEndpointDisabledByDefault(t *testing.T) {
	cfg := DefaultConfig()
	if _, ok := cfg.EmbeddingEndpoint(); ok {
		t.Fatal("default config must keep semantic recall off")
	}
	off := &Config{Embedding: EmbeddingConfig{Provider: "none", BaseURL: "http://x/v1", Model: "m"}}
	if _, ok := off.EmbeddingEndpoint(); ok {
		t.Fatal("provider none must disable semantic recall")
	}
}

func TestEmbeddingEndpointExplicitAndFallback(t *testing.T) {
	cfg := &Config{
		Embedding: EmbeddingConfig{
			Provider: "openai",
			BaseURL:  " https://embed.example/v1 ",
			APIKey:   " k ",
			Model:    " text-embedding-3-small ",
		},
	}
	ep, ok := cfg.EmbeddingEndpoint()
	if !ok || ep.BaseURL != "https://embed.example/v1" || ep.APIKey != "k" || ep.Model != "text-embedding-3-small" {
		t.Fatalf("explicit endpoint = %+v ok=%v", ep, ok)
	}

	// No base_url: reuse the gateway provider that lists the model.
	cfg = &Config{
		Gateway: GatewayConfig{Providers: []ProviderConfig{
			{Name: "first", BaseURL: "https://first.example/v1", APIKey: "k1", Models: []string{"chat"}},
			{Name: "embed", BaseURL: "https://embed.example/v1", APIKey: "k2", Models: []string{"bge-m3"}},
		}},
		Embedding: EmbeddingConfig{Model: "bge-m3"},
	}
	ep, ok = cfg.EmbeddingEndpoint()
	if !ok || ep.BaseURL != "https://embed.example/v1" || ep.APIKey != "k2" {
		t.Fatalf("fallback endpoint = %+v ok=%v", ep, ok)
	}

	// Model not listed anywhere: reuse the first enabled provider.
	cfg.Embedding = EmbeddingConfig{Model: "unlisted-model"}
	ep, ok = cfg.EmbeddingEndpoint()
	if !ok || ep.BaseURL != "https://first.example/v1" || ep.APIKey != "k1" {
		t.Fatalf("first-provider fallback = %+v ok=%v", ep, ok)
	}

	// No provider at all and no base_url: disabled, not an error.
	cfg = &Config{Embedding: EmbeddingConfig{Model: "m"}}
	if _, ok := cfg.EmbeddingEndpoint(); ok {
		t.Fatal("expected disabled without any endpoint")
	}
}

func TestEmbeddingConfigValidate(t *testing.T) {
	if err := (EmbeddingConfig{Provider: "anthropic"}).Validate(); err == nil {
		t.Fatal("unknown provider must be rejected")
	}
	if err := (EmbeddingConfig{Provider: "openai", MinSimilarity: 1.5}).Validate(); err == nil {
		t.Fatal("min_similarity > 1 must be rejected")
	}
	if err := (EmbeddingConfig{Provider: "openai", MinSimilarity: 0.5}).Validate(); err != nil {
		t.Fatalf("valid embedding config rejected: %v", err)
	}
}

func TestEmbeddingConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := DefaultConfig()
	cfg.Embedding = EmbeddingConfig{Provider: "openai", BaseURL: "https://embed.example/v1", Model: "bge-m3", MinSimilarity: 0.4}
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if loaded.Embedding.Model != "bge-m3" || loaded.Embedding.BaseURL != "https://embed.example/v1" ||
		loaded.Embedding.MinSimilarity != 0.4 || !strings.EqualFold(loaded.Embedding.Provider, "openai") {
		t.Fatalf("embedding section did not round-trip: %+v", loaded.Embedding)
	}
}
