package store

import (
	"context"
	"fmt"
	"os"
	"testing"
)

// TestSearchTurnsFullTextAndRange is the integration contract for search_turns:
// a keyword finds the turn that said it, a missing keyword finds nothing, and a
// seq range limits the hits to that window. Gated on SILPHIUM_TEST_ENDPOINT like
// the other database tests.
func TestSearchTurnsFullTextAndRange(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}

	ctx := context.Background()
	s, err := Open(ctx, Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()

	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	session, err := s.CreateSession(ctx, "检索会话", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Ten turns. Turn 3 carries the one convention; every turn carries "进度"
	// so a range search over 5-8 has something to match in the window.
	for i := 1; i <= 10; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		content := fmt.Sprintf("第 %d 轮：进度更新。", i)
		if i == 3 {
			content = "约定：中文文档用全角标点，commit 用中文。进度照旧。"
		}
		if _, err := s.AppendTurn(ctx, session.ID, role, content, false); err != nil {
			t.Fatalf("AppendTurn %d: %v", i, err)
		}
	}

	t.Run("keyword hits the turn that said it", func(t *testing.T) {
		hits, err := s.SearchTurns(ctx, session.ID, "约定", 0, 0, "", 5)
		if err != nil {
			t.Fatalf("SearchTurns: %v", err)
		}
		if len(hits) != 1 {
			t.Fatalf("hits = %+v, want exactly the turn 3", hits)
		}
		if hits[0].Seq != 3 || hits[0].Role != "user" {
			t.Fatalf("hit = %+v, want seq 3 user", hits[0])
		}
		if hits[0].SessionID != session.ID {
			t.Fatalf("hit session = %q, want %q", hits[0].SessionID, session.ID)
		}
	})

	t.Run("missing keyword returns nothing", func(t *testing.T) {
		hits, err := s.SearchTurns(ctx, session.ID, "完全不存在的词", 0, 0, "", 5)
		if err != nil {
			t.Fatalf("SearchTurns: %v", err)
		}
		if len(hits) != 0 {
			t.Fatalf("hits = %+v, want none", hits)
		}
	})

	t.Run("range limits to the window", func(t *testing.T) {
		hits, err := s.SearchTurns(ctx, session.ID, "进度", 5, 8, "", 20)
		if err != nil {
			t.Fatalf("SearchTurns: %v", err)
		}
		if len(hits) == 0 {
			t.Fatal("range 5-8 found nothing; the probe word should match every turn")
		}
		for _, hit := range hits {
			if hit.Seq < 5 || hit.Seq > 8 {
				t.Fatalf("range 5-8 returned seq %d: %+v", hit.Seq, hits)
			}
		}
	})
}
