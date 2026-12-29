package store

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	root "github.com/eomecon/silphium"
	"github.com/eomecon/silphium/internal/core"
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
			// REMOVE ... IF EXISTS drops the object when present and is a no-op
			// when already gone, so re-applying the migration is idempotent.
			if strings.HasPrefix(upper, "REMOVE ") && strings.Contains(upper, "IF EXISTS") {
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
		"doc_chunk_text_ft", "DEFINE TABLE IF NOT EXISTS doc_chunk",
		"turn_session_seq", "memory_dedupe",
		// run_event.type must accept the tool events; 0003's IF NOT EXISTS
		// could not widen it on an existing database, 0004 does.
		"DEFINE FIELD OVERWRITE type ON run_event",
		"DEFINE FIELD IF NOT EXISTS interrupted ON turn TYPE bool",
		// 0011: the injection record on the turn and on the task_run of the
		// same turn. Missing here would mean the record was never wired.
		"DEFINE FIELD IF NOT EXISTS memories ON turn TYPE array<record<memory>>",
		"DEFINE FIELD IF NOT EXISTS memories ON task_run TYPE array<record<memory>>",
		// 0018: SDLC control plane tables and their key fields/indexes.
		"DEFINE TABLE IF NOT EXISTS work_item SCHEMAFULL",
		"DEFINE TABLE IF NOT EXISTS stage_run SCHEMAFULL",
		"DEFINE TABLE IF NOT EXISTS dispatch SCHEMAFULL",
		"DEFINE TABLE IF NOT EXISTS dispatch_event SCHEMAFULL",
		"DEFINE TABLE IF NOT EXISTS prompt_version SCHEMAFULL",
		"DEFINE FIELD IF NOT EXISTS prompt_text ON dispatch TYPE string",
		"DEFINE INDEX IF NOT EXISTS dispatch_event_dispatch_seq ON dispatch_event FIELDS dispatch, seq UNIQUE",
		"DEFINE INDEX IF NOT EXISTS prompt_version_hash ON prompt_version FIELDS template, hash UNIQUE",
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

	session, err := s.CreateSession(ctx, "测试会话", "")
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
	session, err := s.CreateSession(ctx, "并发会话", "")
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

// pruneTestStore opens the integration store and applies the schema, or skips.
func pruneTestStore(t *testing.T) (*Store, context.Context) {
	t.Helper()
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
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	if _, err := s.ApplySchema(ctx); err != nil {
		t.Fatalf("ApplySchema: %v", err)
	}
	return s, ctx
}

// oldSessionFixture creates a session with turns and backdates its last
// activity, so prune sees it as abandoned without waiting a week.
func oldSessionFixture(t *testing.T, s *Store, ctx context.Context, title string, turns int) Session {
	t.Helper()
	session, err := s.CreateSession(ctx, title, "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	for i := 0; i < turns; i++ {
		if _, err := s.AppendTurn(ctx, session.ID, "user", fmt.Sprintf("第 %d 句", i+1), false); err != nil {
			t.Fatalf("AppendTurn: %v", err)
		}
	}
	// 2020 is older than any cutoff a test uses, and older than every real row
	// in the shared test database.
	if _, err := surrealdb.Query[any](ctx, s.db,
		`UPDATE type::record($sid) SET last_active_at = d'2020-01-01T00:00:00Z';`,
		map[string]any{"sid": session.ID}); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	return session
}

// findResult picks one session out of a pass.
func findResult(results []PruneResult, sessionID string) (PruneResult, bool) {
	for _, result := range results {
		if result.SessionID == sessionID {
			return result, true
		}
	}
	return PruneResult{}, false
}

// TestPruneSessionsDryRunChangesNothing: the default pass lists what would go;
// the turns and the session must be untouched, and no file may appear.
func TestPruneSessionsDryRunChangesNothing(t *testing.T) {
	s, ctx := pruneTestStore(t)
	t.Chdir(t.TempDir())

	session := oldSessionFixture(t, s, ctx, "prune dry-run", 2)

	results, err := s.PruneSessions(ctx, 30*24*time.Hour, false, true, nil)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	result, ok := findResult(results, session.ID)
	if !ok {
		t.Fatalf("dry run did not list %s: %+v", session.ID, results)
	}
	if result.Turns != 2 || result.Archived || result.Exported != "" || result.Error != "" {
		t.Fatalf("dry-run result = %+v", result)
	}

	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	for _, turn := range turns {
		if turn.Content == "" || strings.HasPrefix(turn.Content, "[已释放") {
			t.Fatalf("dry run rewrote a turn: %+v", turn)
		}
	}
	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if loaded.Archived {
		t.Fatal("dry run archived the session")
	}
	if _, err := os.Stat(filepath.Join(archiveDir, archiveFile(session.ID))); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote an archive file: %v", err)
	}
}

// TestPruneSessionsApplyPurgesAndArchives: the real pass exports first, then
// replaces the content with a placeholder and marks the session archived. The
// rows themselves survive, so references stay valid.
func TestPruneSessionsApplyPurgesAndArchives(t *testing.T) {
	s, ctx := pruneTestStore(t)
	t.Chdir(t.TempDir())

	session := oldSessionFixture(t, s, ctx, "prune apply", 2)

	results, err := s.PruneSessions(ctx, 30*24*time.Hour, true, true, nil)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	result, ok := findResult(results, session.ID)
	if !ok {
		t.Fatalf("apply did not touch %s: %+v", session.ID, results)
	}
	if result.Error != "" || !result.Archived || result.Exported == "" {
		t.Fatalf("apply result = %+v", result)
	}

	// The backup exists and holds the original text.
	file, err := os.Open(result.Exported)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer func() { _ = gz.Close() }()
	body, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read archive: %v", err)
	}
	if !strings.Contains(string(body), "第 1 句") || !strings.Contains(string(body), `"created_at"`) {
		t.Fatalf("archive body = %q", body)
	}

	// Rows survive with a placeholder that keeps the original length.
	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want the rows kept", len(turns))
	}
	for _, turn := range turns {
		if !strings.HasPrefix(turn.Content, "[已释放 ") || !strings.HasSuffix(turn.Content, "字]") {
			t.Fatalf("turn content = %q, want the placeholder", turn.Content)
		}
	}
	if turns[0].Seq != 1 || turns[0].Role != "user" || turns[0].CreatedAt.IsZero() {
		t.Fatalf("turn identity fields were lost: %+v", turns[0])
	}

	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if !loaded.Archived || loaded.ArchivedAt == nil {
		t.Fatalf("session = %+v, want archived with a timestamp", loaded)
	}

	// A second pass must not find it again: archived rows are out of scope.
	results, err = s.PruneSessions(ctx, 30*24*time.Hour, true, true, nil)
	if err != nil {
		t.Fatalf("second PruneSessions: %v", err)
	}
	if _, found := findResult(results, session.ID); found {
		t.Fatalf("an archived session came back: %+v", results)
	}
}

// TestPruneSessionsSkipsWhenExportFails: without a backup nothing is released —
// the session is reported and left alone, and the pass keeps going.
func TestPruneSessionsSkipsWhenExportFails(t *testing.T) {
	s, ctx := pruneTestStore(t)
	dir := t.TempDir()
	t.Chdir(dir)
	// A regular file named "var" makes MkdirAll("var/archive") fail.
	if err := os.WriteFile(filepath.Join(dir, "var"), []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	session := oldSessionFixture(t, s, ctx, "prune export failure", 1)

	results, err := s.PruneSessions(ctx, 30*24*time.Hour, true, true, nil)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	result, ok := findResult(results, session.ID)
	if !ok {
		t.Fatalf("session not reported: %+v", results)
	}
	if !strings.Contains(result.Error, "导出失败") {
		t.Fatalf("result = %+v, want an export failure", result)
	}
	if result.Archived {
		t.Fatal("a session was released without its backup")
	}

	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	for _, turn := range turns {
		if !strings.HasPrefix(turn.Content, "第 ") {
			t.Fatalf("content was released anyway: %+v", turn)
		}
	}
	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if loaded.Archived {
		t.Fatal("the session was archived without its backup")
	}
}

// TestPruneSessionsDisabled pins --older-than 0: no query, no work.
func TestPruneSessionsDisabled(t *testing.T) {
	s, ctx := pruneTestStore(t)
	results, err := s.PruneSessions(ctx, 0, true, true, nil)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("results = %+v, want none", results)
	}
}

// fakeArchiver records what the store asked for and answers with a scripted
// archive. It has no database behind it: the point is the store's orchestration
// around the summary, not the memory write.
type fakeArchiver struct {
	summary    string
	candidates []core.Candidate
	err        error
	proposeErr error

	// seenTurns keeps every call: a pass also picks up old rows other tests
	// left behind, so one archive call is not necessarily this session's.
	seenTurns [][]Turn
	proposed  []core.Candidate
}

func (f *fakeArchiver) ArchiveSummary(_ context.Context, turns []Turn) (string, []core.Candidate, error) {
	f.seenTurns = append(f.seenTurns, turns)
	if f.err != nil {
		return "", nil, f.err
	}
	return f.summary, f.candidates, nil
}

func (f *fakeArchiver) Propose(_ context.Context, c core.Candidate) (string, error) {
	if f.proposeErr != nil {
		return "", f.proposeErr
	}
	f.proposed = append(f.proposed, c)
	return "memory:" + c.Content, nil
}

// TestPruneSessionsWritesArchivedSummary: with a summarizer, the session row
// keeps one paragraph about what it was, and the candidates it produced carry the
// archived-session tag and the last turn as their source.
func TestPruneSessionsWritesArchivedSummary(t *testing.T) {
	s, ctx := pruneTestStore(t)
	t.Chdir(t.TempDir())

	session := oldSessionFixture(t, s, ctx, "prune summary", 2)
	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}

	archiver := &fakeArchiver{
		summary: "讨论了会话设计，做到第一批：身份与恢复命令。",
		candidates: []core.Candidate{
			{Scope: "project", Type: "decision", Content: "会话按 id 恢复，退出时打印恢复命令"},
			{Scope: "person", Type: "preference", Content: "回复要短，结论先行"},
		},
	}

	results, err := s.PruneSessions(ctx, 30*24*time.Hour, true, true, archiver)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	result, ok := findResult(results, session.ID)
	if !ok {
		t.Fatalf("session not reported: %+v", results)
	}
	if result.Error != "" || !result.Archived {
		t.Fatalf("result = %+v", result)
	}
	if result.SummaryLen != utf8.RuneCountInString(archiver.summary) {
		t.Fatalf("SummaryLen = %d, want %d", result.SummaryLen, utf8.RuneCountInString(archiver.summary))
	}
	if result.Candidates != 2 {
		t.Fatalf("Candidates = %d, want 2", result.Candidates)
	}
	sawFullSession := false
	for _, seen := range archiver.seenTurns {
		if len(seen) == len(turns) {
			sawFullSession = true
		}
	}
	if !sawFullSession {
		t.Fatalf("summarizer never saw the %d-turn session: %+v", len(turns), archiver.seenTurns)
	}

	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if loaded.ArchivedSummary == nil || *loaded.ArchivedSummary != archiver.summary {
		t.Fatalf("archived_summary = %v", loaded.ArchivedSummary)
	}
	if !loaded.Archived || loaded.ArchivedAt == nil {
		t.Fatalf("session = %+v, want archived", loaded)
	}

	// The pass may also pick up old rows other tests left behind, so the
	// assertions are scoped to this session by its last turn.
	lastTurn := turns[len(turns)-1].ID
	mine := 0
	for _, candidate := range archiver.proposed {
		if candidate.SourceTurn != lastTurn {
			continue
		}
		mine++
		if !containsTag(candidate.Tags, archivedSessionTag) {
			t.Fatalf("tags = %v, want %q", candidate.Tags, archivedSessionTag)
		}
	}
	if mine != 2 {
		t.Fatalf("candidates anchored to %s = %d, want 2 (all proposals: %+v)", lastTurn, mine, archiver.proposed)
	}
}

// TestPruneSessionsSkipsWhenTheSummaryFails: a release without its summary would
// lose the only record of what the session was about, so the session stays.
func TestPruneSessionsSkipsWhenTheSummaryFails(t *testing.T) {
	s, ctx := pruneTestStore(t)
	t.Chdir(t.TempDir())

	session := oldSessionFixture(t, s, ctx, "prune summary failure", 1)
	archiver := &fakeArchiver{err: errors.New("模型拒绝: upstream: 连接被重置")}

	results, err := s.PruneSessions(ctx, 30*24*time.Hour, true, true, archiver)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	result, ok := findResult(results, session.ID)
	if !ok {
		t.Fatalf("session not reported: %+v", results)
	}
	if !strings.Contains(result.Error, "归档摘要失败") || !strings.Contains(result.Error, "连接被重置") {
		t.Fatalf("result = %+v", result)
	}
	if result.Archived {
		t.Fatal("a session was released without its summary")
	}

	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if loaded.Archived || loaded.ArchivedSummary != nil {
		t.Fatalf("session = %+v, want it untouched", loaded)
	}
	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	for _, turn := range turns {
		if strings.HasPrefix(turn.Content, "[已释放") {
			t.Fatalf("content was released anyway: %+v", turn)
		}
	}
}

// TestPruneSessionsWithoutSummarizerLeavesNoSummary: nil is the documented
// "no model" shape, and it must not invent a summary or a candidate.
func TestPruneSessionsWithoutSummarizerLeavesNoSummary(t *testing.T) {
	s, ctx := pruneTestStore(t)
	t.Chdir(t.TempDir())

	session := oldSessionFixture(t, s, ctx, "prune no model", 1)
	results, err := s.PruneSessions(ctx, 30*24*time.Hour, true, true, nil)
	if err != nil {
		t.Fatalf("PruneSessions: %v", err)
	}
	result, ok := findResult(results, session.ID)
	if !ok || !result.Archived || result.Error != "" {
		t.Fatalf("result = %+v", result)
	}
	if result.SummaryLen != 0 || result.Candidates != 0 {
		t.Fatalf("result = %+v, want no summary", result)
	}
	loaded, err := s.Session(ctx, session.ID)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if loaded.ArchivedSummary != nil {
		t.Fatalf("archived_summary = %v, want nil", loaded.ArchivedSummary)
	}
}

// containsTag reports whether the tag list holds want.
func containsTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

// TestWriteArchive pins the file name and the JSONL shape.
func TestWriteArchive(t *testing.T) {
	t.Chdir(t.TempDir())
	turns := []Turn{
		{Seq: 1, Role: "user", Content: "问题", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{Seq: 2, Role: "assistant", Content: "回答", CreatedAt: time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)},
	}
	path, err := writeArchive("session:abc", turns)
	if err != nil {
		t.Fatalf("writeArchive: %v", err)
	}
	if path != filepath.Join(archiveDir, "session:abc.jsonl.gz") {
		t.Fatalf("path = %q", path)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = file.Close() }()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer func() { _ = gz.Close() }()
	scanner := bufio.NewScanner(gz)
	var lines []archivedTurn
	for scanner.Scan() {
		var line archivedTurn
		if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
			t.Fatalf("line %q: %v", scanner.Text(), err)
		}
		lines = append(lines, line)
	}
	if len(lines) != 2 || lines[0].Content != "问题" || lines[1].Seq != 2 {
		t.Fatalf("lines = %+v", lines)
	}
	if lines[0].CreatedAt.IsZero() {
		t.Fatalf("created_at missing: %+v", lines[0])
	}
}
