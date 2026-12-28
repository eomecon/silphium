package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

func isolateConfigHome(t *testing.T, remoteURL, token string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SILPHIUM_BASE_URL", "")
	t.Setenv("SILPHIUM_API_KEY", "")
	t.Setenv("SILPHIUM_MODEL", "")
	t.Setenv("SILPHIUM_TIMEOUT", "")
	cfg := service.DefaultConfig()
	cfg.Gateway.URL = remoteURL
	cfg.Gateway.Token = token
	if err := service.SaveConfig(service.ConfigPath(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
}

// A remote client must keep using the configured gateway.url even when the
// /health probe fails; falling back to 127.0.0.1:20188 would make chat dial the
// wrong machine. When gateway.default_model is empty, /v1/models supplies one.
func TestLLMFromEnvRemoteGatewayUsesConfiguredAddressAndModel(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case "/v1/models":
			if got := r.Header.Get("Authorization"); got != "Bearer secret-token" {
				t.Errorf("Authorization = %q, want bearer token", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"data":   []map[string]any{{"id": "remote-model"}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	isolateConfigHome(t, ts.URL, "secret-token")

	cfg, err := llmFromEnv()
	if err != nil {
		t.Fatalf("llmFromEnv: %v", err)
	}
	if cfg.BaseURL != ts.URL+"/v1" {
		t.Fatalf("BaseURL = %q, want remote %q", cfg.BaseURL, ts.URL+"/v1")
	}
	if cfg.APIKey != "secret-token" {
		t.Fatalf("APIKey = %q, want gateway token", cfg.APIKey)
	}
	if cfg.Model != "remote-model" {
		t.Fatalf("Model = %q, want remote-model from /v1/models", cfg.Model)
	}
}

func TestChatUsesRemoteGateway(t *testing.T) {
	isolateConfigHome(t, "https://remote.example", "")
	t.Setenv("SILPHIUM_ENDPOINT", "")
	if !chatUsesRemoteGateway(false) {
		t.Fatal("configured gateway.url should enable remote client chat")
	}
	if chatUsesRemoteGateway(true) {
		t.Fatal("explicit --endpoint should keep the database path")
	}
	t.Setenv("SILPHIUM_ENDPOINT", "ws://127.0.0.1:20180")
	if chatUsesRemoteGateway(false) {
		t.Fatal("explicit SILPHIUM_ENDPOINT should keep the database path")
	}
}

func TestFileChatStoreSessionsAndTurnsPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat", "sessions.json")
	s, err := newFileChatStore(path)
	if err != nil {
		t.Fatalf("newFileChatStore: %v", err)
	}
	ctx := context.Background()
	sess, err := s.CreateSession(ctx, "", "/tmp/project")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.Title != "新会话" || sess.Path != "/tmp/project" {
		t.Fatalf("session = %+v", sess)
	}
	u, err := s.AppendTurn(ctx, sess.ID, "user", "hello", false)
	if err != nil || u.Seq != 1 {
		t.Fatalf("user turn = %+v, err=%v", u, err)
	}
	a, err := s.AppendTurn(ctx, sess.ID, "assistant", "partial", true)
	if err != nil || a.Seq != 2 {
		t.Fatalf("assistant turn = %+v, err=%v", a, err)
	}
	if _, err := s.AppendTurn(ctx, sess.ID, "user", "again", false); err != nil {
		t.Fatalf("AppendTurn: %v", err)
	}
	if err := s.SetSessionTitle(ctx, sess.ID, "标题"); err != nil {
		t.Fatalf("SetSessionTitle: %v", err)
	}
	if err := s.SetTurnMemories(ctx, u.ID, []string{"mem:1"}); err != nil {
		t.Fatalf("SetTurnMemories: %v", err)
	}

	// All turns stay in the audit list, while interrupted replies are skipped
	// from what gets replayed to the model.
	all, err := s.Turns(ctx, sess.ID)
	if err != nil || len(all) != 3 || all[0].Memories[0] != "mem:1" {
		t.Fatalf("Turns = %+v, err=%v", all, err)
	}
	ctxTurns, err := s.ContextTurns(ctx, sess.ID, 10)
	if err != nil || len(ctxTurns) != 2 || ctxTurns[1].Content != "again" {
		t.Fatalf("ContextTurns = %+v, err=%v", ctxTurns, err)
	}
	replay, err := s.ReplayTurns(ctx, sess.ID)
	if err != nil || len(replay) != 2 {
		t.Fatalf("ReplayTurns = %+v, err=%v", replay, err)
	}

	// Reload from disk: the same session and turns are still there.
	reloaded, err := newFileChatStore(path)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	got, err := reloaded.SessionByRef(ctx, strings.TrimPrefix(sess.ID, "session:")[:4])
	if err != nil {
		t.Fatalf("SessionByRef: %v", err)
	}
	if got.ID != sess.ID || got.Title != "标题" || got.Path != "/tmp/project" {
		t.Fatalf("reloaded session = %+v", got)
	}
	latest, err := reloaded.LatestSession(ctx)
	if err != nil || latest.ID != sess.ID {
		t.Fatalf("LatestSession = %+v, err=%v", latest, err)
	}
	list, err := reloaded.Sessions(ctx, 10)
	if err != nil || len(list) != 1 || list[0].Turns != 3 {
		t.Fatalf("Sessions = %+v, err=%v", list, err)
	}

	if err := reloaded.DeleteSession(ctx, sess.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := reloaded.LatestSession(ctx); !errors.Is(err, store.ErrNoSession) {
		t.Fatalf("LatestSession after delete err = %v, want ErrNoSession", err)
	}
}

func TestFileChatStoreSessionByRefExactAndAmbiguous(t *testing.T) {
	s, err := newFileChatStore(filepath.Join(t.TempDir(), "sessions.json"))
	if err != nil {
		t.Fatalf("newFileChatStore: %v", err)
	}
	ctx := context.Background()
	if _, err := s.SessionByRef(ctx, "missing"); err == nil || errors.Is(err, store.ErrSessionNotFound) {
		t.Fatalf("SessionByRef missing err = %v", err)
	}
	if _, err := s.AppendTurn(ctx, "session:nope", "user", "x", false); !errors.Is(err, store.ErrSessionNotFound) {
		t.Fatalf("AppendTurn missing session err = %v, want ErrSessionNotFound", err)
	}
	if err := s.SetSessionTitle(ctx, "session:nope", "x"); !errors.Is(err, store.ErrSessionNotFound) {
		t.Fatalf("SetSessionTitle missing session err = %v, want ErrSessionNotFound", err)
	}
}
