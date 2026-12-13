package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	root "github.com/eomecon/silphium"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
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

func TestSchemaDefinesWhatPlanRequires(t *testing.T) {
	migrations, err := root.Migrations()
	if err != nil {
		t.Fatalf("Migrations: %v", err)
	}
	if len(migrations) == 0 {
		t.Fatal("no schema migrations embedded")
	}

	var joined strings.Builder
	for _, migration := range migrations {
		statements := SplitStatements(migration.SQL)
		if len(statements) == 0 {
			t.Errorf("%s produced no statements", migration.Name)
		}
		for _, stmt := range statements {
			upper := strings.ToUpper(stmt)
			if strings.HasPrefix(upper, "USE ") {
				continue // selecting ns/db is idempotent on its own
			}
			// Idempotent means IF NOT EXISTS or OVERWRITE: the first skips
			// what exists, the second rewrites it to the same definition.
			if strings.Contains(stmt, "IF NOT EXISTS") || strings.Contains(stmt, "OVERWRITE") {
				continue
			}
			// A guarded backfill is idempotent for the same reason: WHERE ...
			// IS NONE touches only rows that were never filled, so a second run
			// changes nothing. It is the only UPDATE form allowed here.
			if strings.HasPrefix(upper, "UPDATE ") && strings.Contains(stmt, "IS NONE") {
				continue
			}
			t.Errorf("%s: statement is not idempotent: %s", migration.Name, stmt)
		}
		joined.WriteString(migration.SQL)
		joined.WriteString("\n")
	}
	all := joined.String()

	required := []string{
		"session", "turn", "attach", "run_event", "memory", "doc",
		"derived_from", "cites", "about",
		"DEFINE ANALYZER IF NOT EXISTS zh", "DEFINE ANALYZER IF NOT EXISTS en",
		"turn_content_ft", "memory_content_ft", "doc_title_ft", "doc_body_ft",
		"turn_session_seq", "memory_dedupe",
		// run_event.type must accept the tool events; 0003's IF NOT EXISTS
		// could not widen it on an existing database, 0004 does.
		"DEFINE FIELD OVERWRITE type ON run_event",
		"DEFINE FIELD IF NOT EXISTS interrupted ON turn TYPE bool",
	}
	for _, want := range required {
		if !strings.Contains(all, want) {
			t.Errorf("schema does not mention %q", want)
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

	first, err := s.AppendTurn(ctx, session.ID, "user", "第一句", false)
	if err != nil {
		t.Fatalf("AppendTurn user: %v", err)
	}
	second, err := s.AppendTurn(ctx, session.ID, "assistant", "第二句", false)
	if err != nil {
		t.Fatalf("AppendTurn assistant: %v", err)
	}
	third, err := s.AppendTurn(ctx, session.ID, "assistant", "半截", true)
	if err != nil {
		t.Fatalf("AppendTurn interrupted: %v", err)
	}
	if first.Seq != 1 || second.Seq != 2 || third.Seq != 3 {
		t.Fatalf("seq = %d, %d, %d; want 1, 2, 3", first.Seq, second.Seq, third.Seq)
	}
	if third.Interrupted != true {
		t.Fatalf("interrupted turn decoded as %+v", third)
	}

	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 3 || turns[0].Content != "第一句" || turns[2].Content != "半截" || !turns[2].Interrupted {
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

	// The interrupted reply is an audit row: it must not come back as context.
	recent, err := s.ContextTurns(ctx, session.ID, 1)
	if err != nil {
		t.Fatalf("ContextTurns: %v", err)
	}
	if len(recent) != 1 || recent[0].Content != "第二句" {
		t.Fatalf("ContextTurns = %+v", recent)
	}
}

// TestAppendTurnConcurrent checks that writers racing for the same seq settle
// through the unique index instead of losing turns: every goroutine must get a
// distinct seq.
func TestAppendTurnConcurrent(t *testing.T) {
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
	session, err := s.CreateSession(ctx, "并发会话")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	const writers = 8
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		go func(i int) {
			_, err := s.AppendTurn(ctx, session.ID, "user", "并发", false)
			errs <- err
		}(i)
	}
	for i := 0; i < writers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("AppendTurn: %v", err)
		}
	}

	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != writers {
		t.Fatalf("got %d turns, want %d: %+v", len(turns), writers, turns)
	}
	for i, turn := range turns {
		if turn.Seq != i+1 {
			t.Fatalf("turn %d has seq %d, want %d", i, turn.Seq, i+1)
		}
	}
}

// TestAppendWithRetry pins the retry shape: one conflict is retried, a second
// one is reported as ErrSeqConflict, and any other error is never retried.
func TestAppendWithRetry(t *testing.T) {
	t.Run("retries once", func(t *testing.T) {
		calls := 0
		turn, err := appendWithRetry(func() (Turn, error) {
			calls++
			if calls == 1 {
				return Turn{}, fmt.Errorf("%w: boom", ErrSeqConflict)
			}
			return Turn{Seq: 7}, nil
		})
		if err != nil {
			t.Fatalf("appendWithRetry: %v", err)
		}
		if calls != 2 || turn.Seq != 7 {
			t.Fatalf("calls = %d, turn = %+v", calls, turn)
		}
	})

	t.Run("gives up after the retry", func(t *testing.T) {
		calls := 0
		_, err := appendWithRetry(func() (Turn, error) {
			calls++
			return Turn{}, fmt.Errorf("%w: boom", ErrSeqConflict)
		})
		if !errors.Is(err, ErrSeqConflict) {
			t.Fatalf("error = %v, want ErrSeqConflict", err)
		}
		if calls != 2 {
			t.Fatalf("calls = %d, want 2", calls)
		}
	})

	t.Run("does not retry other errors", func(t *testing.T) {
		calls := 0
		real := errors.New("连接断了")
		_, err := appendWithRetry(func() (Turn, error) {
			calls++
			return Turn{}, real
		})
		if !errors.Is(err, real) {
			t.Fatalf("error = %v, want %v", err, real)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
	})
}

// TestIsSeqConflict pins the server wording the retry depends on.
func TestIsSeqConflict(t *testing.T) {
	conflict := &surrealdb.QueryError{
		Message: "Database index `turn_session_seq` already contains [session:x, 7], with record `turn:y`",
	}
	if !isSeqConflict(conflict) {
		t.Fatalf("unique index violation not recognised: %v", conflict)
	}
	if !isSeqConflict(fmt.Errorf("query failed: %w", conflict)) {
		t.Fatal("wrapped unique index violation not recognised")
	}
	others := []error{
		nil,
		errors.New("Found field 'interrupted', but no such field exists for table 'turn'"),
		errors.New("Database index `memory_dedupe` already contains [x], with record `memory:y`"),
	}
	for _, err := range others {
		if isSeqConflict(err) {
			t.Fatalf("%v misread as a seq conflict", err)
		}
	}
}

func envOrTest(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
