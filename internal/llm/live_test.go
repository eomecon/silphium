package llm

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestLiveStream talks to the real gateway. It never runs as part of the normal
// suite: set SILPHIUM_TEST_LIVE=1 to run it by hand.
//
//	SILPHIUM_TEST_LIVE=1 go test -run TestLiveStream -v ./internal/llm
func TestLiveStream(t *testing.T) {
	if os.Getenv("SILPHIUM_TEST_LIVE") == "" {
		t.Skip("SILPHIUM_TEST_LIVE 未设置，跳过真实网关测试")
	}

	cfg, err := FromEnv()
	if err != nil {
		t.Fatalf("FromEnv: %v", err)
	}
	client := NewOpenAI(cfg)

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()

	ch, err := client.Stream(ctx, Request{
		Messages: []Message{{Role: "user", Content: "reply OK"}},
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}

	var (
		text   strings.Builder
		deltas int
		done   bool
	)
	for chunk := range ch {
		t.Logf("chunk: text=%q done=%v code=%q message=%q", chunk.Text, chunk.Done, chunk.Code, chunk.Message)
		if chunk.Code != "" {
			t.Fatalf("网关返回错误: %s: %s", chunk.Code, chunk.Message)
		}
		if chunk.Text != "" {
			deltas++
			text.WriteString(chunk.Text)
		}
		if chunk.Done {
			done = true
		}
	}
	t.Logf("model=%s deltas=%d reply=%q", cfg.Model, deltas, text.String())
	if !done {
		t.Fatal("没有收到 Done 分片")
	}
	if strings.TrimSpace(text.String()) == "" {
		t.Fatal("回复为空")
	}
}
