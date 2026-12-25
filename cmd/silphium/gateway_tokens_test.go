package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eomecon/silphium/internal/gateway"
	"github.com/eomecon/silphium/internal/service"
)

func TestGatewayTokensCLI(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := service.GatewayTokensPath()

	// Empty list is not an error.
	if err := runGatewayTokens([]string{"list"}); err != nil {
		t.Fatalf("list empty: %v", err)
	}
	if err := runGatewayTokens([]string{"revoke", "missing"}); err == nil {
		t.Error("revoking a missing id should error")
	}
	if err := runGatewayTokens(nil); err == nil {
		t.Error("missing subcommand should error")
	}
	if err := runGatewayTokens([]string{"bogus"}); err == nil {
		t.Error("unknown subcommand should error")
	}

	// Seed a tokens file as the gateway would.
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"tokens":[{"id":"abcd1234","name":"laptop","hash":"deadbeef","created_at":"2026-12-25T10:00:00Z"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runGatewayTokens([]string{"list"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if err := runGatewayTokens([]string{"revoke", "abcd"}); err != nil {
		t.Fatalf("revoke prefix: %v", err)
	}
	records, err := gateway.ListTokens(path)
	if err != nil || len(records) != 0 {
		t.Errorf("tokens after revoke = %v, %v; want empty", records, err)
	}
}
