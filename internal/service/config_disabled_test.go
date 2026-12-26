package service

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestProviderConfigDisabledRoundTrip(t *testing.T) {
	cfg := &Config{
		Gateway: GatewayConfig{
			Providers: []ProviderConfig{{
				Name:           "alpha",
				BaseURL:        "https://alpha.example/v1",
				APIType:        "openai",
				Models:         []string{"m1", "m2", "m3"},
				Disabled:       true,
				DisabledModels: []string{" m2 ", "m2", "", "m1"},
			}},
		},
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(loaded.Gateway.Providers) != 1 {
		t.Fatalf("providers = %+v", loaded.Gateway.Providers)
	}
	got := loaded.Gateway.Providers[0].Normalized()
	if !got.Disabled {
		t.Fatal("disabled flag was not preserved")
	}
	if want := []string{"m2", "m1"}; !reflect.DeepEqual(got.DisabledModels, want) {
		t.Fatalf("disabled_models = %#v, want %#v", got.DisabledModels, want)
	}
	if !got.ModelDisabled("m1") || !got.ModelDisabled("m2") || !got.ModelDisabled("m3") {
		t.Fatal("disabled provider must disable every model")
	}
	got.Disabled = false
	if !got.ModelDisabled("m1") || !got.ModelDisabled("m2") {
		t.Fatal("disabled_models must disable listed models")
	}
	if got.ModelDisabled("m3") {
		t.Fatal("unlisted model should remain enabled")
	}
	if err := loaded.Gateway.Validate(); err != nil {
		t.Fatalf("Validate round-tripped config: %v", err)
	}
}
