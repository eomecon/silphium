package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	root "github.com/eomecon/silphium"
)

func TestSplitStatements(t *testing.T) {
	src := `-- leading comment
DEFINE TABLE IF NOT EXISTS a SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS x ON a TYPE string;

# hash comment
DEFINE INDEX IF NOT EXISTS a_x ON a FIELDS x;
`
	got := SplitStatements(src)
	if len(got) != 3 {
		t.Fatalf("got %d statements, want 3: %q", len(got), got)
	}
	for i, want := range []string{"DEFINE TABLE", "DEFINE FIELD", "DEFINE INDEX"} {
		if !strings.HasPrefix(got[i], want) {
			t.Fatalf("statement %d = %q, want prefix %q", i, got[i], want)
		}
		if !strings.HasSuffix(got[i], ";") {
			t.Fatalf("statement %d = %q, missing trailing semicolon", i, got[i])
		}
	}
}

func TestSchemaV1DefinesWhatPlanRequires(t *testing.T) {
	statements := SplitStatements(root.SchemaV1)
	joined := strings.Join(statements, "\n")

	required := []string{
		"session", "turn", "attach", "run_event", "memory", "doc",
		"derived_from", "cites", "about",
		"DEFINE ANALYZER IF NOT EXISTS zh", "DEFINE ANALYZER IF NOT EXISTS en",
		"turn_content_ft", "memory_content_ft", "doc_title_ft", "doc_body_ft",
		"turn_session_seq", "memory_dedupe",
	}
	for _, want := range required {
		if !strings.Contains(joined, want) {
			t.Errorf("schema does not mention %q", want)
		}
	}

	for _, stmt := range statements {
		if strings.HasPrefix(strings.ToUpper(stmt), "USE ") {
			continue // selecting ns/db is idempotent on its own
		}
		if !strings.Contains(stmt, "IF NOT EXISTS") {
			t.Errorf("statement is not idempotent: %s", stmt)
		}
	}
}

// Integration test: set SILPHIUM_TEST_ENDPOINT (and optionally
// SILPHIUM_TEST_USER/PASS) to run against a real server. It creates and reads
// its own session, then leaves the data in place; turn tables are append-only
// by design.
func TestStoreRoundTrip(t *testing.T) {
	endpoint := os.Getenv("SILPHIUM_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("SILPHIUM_TEST_ENDPOINT 未设置，跳过集成测试")
	}

	ctx := context.Background()
	cfg := Config{
		Endpoint:  endpoint,
		Username:  envOrTest("SILPHIUM_TEST_USER", "root"),
		Password:  envOrTest("SILPHIUM_TEST_PASS", "root"),
		Namespace: "silphium_test",
		Database:  "main",
	}
	s, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close(ctx) }()

	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}

	status, err := s.SchemaStatus(ctx)
	if err != nil {
		t.Fatalf("SchemaStatus: %v", err)
	}
	if !status.Ready() {
		t.Fatalf("schema incomplete: %+v", status)
	}

	session, err := s.CreateSession(ctx, "测试会话")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	first, err := s.AppendTurn(ctx, session.ID, "user", "第一句")
	if err != nil {
		t.Fatalf("AppendTurn user: %v", err)
	}
	second, err := s.AppendTurn(ctx, session.ID, "assistant", "第二句")
	if err != nil {
		t.Fatalf("AppendTurn assistant: %v", err)
	}
	if first.Seq != 1 || second.Seq != 2 {
		t.Fatalf("seq = %d, %d; want 1, 2", first.Seq, second.Seq)
	}

	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 || turns[0].Content != "第一句" || turns[1].Content != "第二句" {
		t.Fatalf("Turns = %+v", turns)
	}

	latest, err := s.LatestSession(ctx)
	if err != nil {
		t.Fatalf("LatestSession: %v", err)
	}
	if latest.ID != session.ID {
		t.Fatalf("LatestSession = %s, want %s", latest.ID, session.ID)
	}

	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if loaded.Title != "测试会话" || loaded.Archived {
		t.Fatalf("Session = %+v", loaded)
	}
	if _, err := s.Session(ctx, "session:doesnotexist"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("Session(missing) error = %v, want ErrSessionNotFound", err)
	}

	recent, err := s.RecentTurns(ctx, session.ID, 1)
	if err != nil {
		t.Fatalf("RecentTurns: %v", err)
	}
	if len(recent) != 1 || recent[0].Content != "第二句" {
		t.Fatalf("RecentTurns = %+v", recent)
	}
}

func envOrTest(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
