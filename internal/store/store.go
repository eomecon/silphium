// Package store is the only place in silphium that speaks SurrealQL. It wraps
// the SurrealDB client, applies the schema, and exposes sessions and turns as
// plain Go values so the rest of the program can be rewritten against another
// engine later.
package store

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

var (
	// ErrSessionNotFound is returned when a session id does not exist.
	ErrSessionNotFound = errors.New("会话不存在")
	// ErrNoSession is returned when no session has been created yet.
	ErrNoSession = errors.New("还没有任何会话")
	// ErrSessionAmbiguous is returned when a session reference matches more
	// than one session: a prefix is a convenience, not an identity.
	ErrSessionAmbiguous = errors.New("会话前缀不唯一")
	// ErrSeqConflict is returned when two writers picked the same (session, seq)
	// and the retry did not settle it either.
	ErrSeqConflict = errors.New("会话内 seq 冲突")
)

// Config is how to reach the database. Zero values fall back to the local
// development defaults.
type Config struct {
	Endpoint  string
	Username  string
	Password  string
	Namespace string
	Database  string
	// GatewayURL, when non-empty, routes all database traffic through the
	// Gateway's authenticated database proxy (<GatewayURL>/api/remote/db)
	// instead of dialing Endpoint. The Gateway host signs in to its own
	// SurrealDB with its own credentials and selects its own namespace and
	// database, so Username/Password/Namespace/Database are ignored in this
	// mode apart from being shown in Config().
	GatewayURL   string
	GatewayToken string
}

func (c Config) withDefaults() Config {
	if strings.TrimSpace(c.GatewayURL) != "" {
		c.Endpoint = RemoteDBProxyURL(c.GatewayURL)
	} else if c.Endpoint == "" {
		c.Endpoint = "ws://127.0.0.1:20180"
	}
	if c.Namespace == "" {
		c.Namespace = "silphium"
	}
	if c.Database == "" {
		c.Database = "main"
	}
	return c
}

// Session is one conversation.
type Session struct {
	ID        string
	Title     string
	CreatedAt time.Time
	// LastActiveAt is when the conversation last moved: the newest turn, or
	// creation when nobody spoke. It is what the session list sorts by, because
	// created_at only says when the row was born.
	LastActiveAt *time.Time
	Archived     bool
	// ArchivedAt is when the session was released. nil while it is live.
	ArchivedAt *time.Time
	// ArchivedSummary is what the conversation was about, written when its
	// turns were released. nil for a live session, or for one released without
	// a model.
	ArchivedSummary *string

	// CompactVersion is the context version: the version of history the model
	// has seen. It is bumped by a compaction event, a manual /compact, a stub
	// event, a legacy-tail adoption and (M3) session recycle. It is not the
	// same number as conversation_summary.version.
	CompactVersion int
	// CompactVersionAt is when CompactVersion last changed; nil for backfilled
	// rows (0012 sets it to NONE).
	CompactVersionAt *time.Time
	// CompactVersionReason is compress | stub | manual | recycle | legacy.
	CompactVersionReason string
	// LastSentVersion is the context version carried by the last complete
	// reply (M3); nil until then.
	LastSentVersion *int

	// CLIProfile is the CLI integration this session uses (qodercn, claude, ...).
	// Empty means the gateway default.
	CLIProfile string
	// Model is the model this session uses. Empty means the gateway default.
	Model string
	// Path is the project directory bound to this session. Empty means chat-only.
	Path string
	// WorkspaceID is the workspace this session belongs to.
	WorkspaceID string
}

// Workspace is a project container with optional directory binding.
// Unbound workspaces are chat-only; bound workspaces can run agents.
type Workspace struct {
	ID        string
	Name      string
	Path      string // empty means chat-only
	CreatedAt time.Time
	UpdatedAt time.Time
}

// SessionSummary is one row of the session list: identity, size, and when it
// was last spoken in. Turns is what tells an empty shell from a session worth
// reopening.
type SessionSummary struct {
	ID           string
	Title        string
	CLIProfile   string
	Model        string
	Path         string
	CreatedAt    time.Time
	LastActiveAt time.Time
	Turns        int
	Archived     bool
}

// Turn is one appended message. It is never updated.
type Turn struct {
	ID        string
	SessionID string
	Seq       int
	Role      string
	Content   string
	// Interrupted marks an assistant reply that was cut short (model error,
	// Ctrl-C, killed process). The row is kept for audit but never replayed as
	// context: a half answer must not pass as a complete one.
	Interrupted bool
	// Memories are the memory rows that were in this turn's prompt, in the order
	// they were rendered. Written after the core has assembled the prompt (see
	// SetTurnMemories), and empty on the assistant turn: the injection belongs
	// to the turn whose prompt carried it.
	Memories  []string
	CreatedAt time.Time
}

// Store is a thin wrapper around one SurrealDB connection.
type Store struct {
	db  *surrealdb.DB
	cfg Config
}

// Open connects, signs in, and selects the namespace and database.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	cfg = cfg.withDefaults()

	viaGateway := strings.TrimSpace(cfg.GatewayURL) != ""
	var db *surrealdb.DB
	var err error
	if viaGateway {
		db, err = openViaGateway(ctx, cfg)
	} else {
		db, err = surrealdb.FromEndpointURLString(ctx, cfg.Endpoint)
		if err != nil {
			return nil, fmt.Errorf("连接 %s 失败: %w", cfg.Endpoint, err)
		}
		if cfg.Username != "" {
			auth := &surrealdb.Auth{Username: cfg.Username, Password: cfg.Password}
			if _, err := db.SignIn(ctx, auth); err != nil {
				_ = db.Close(ctx)
				return nil, fmt.Errorf("登录失败: %w", err)
			}
		}
	}
	if err != nil {
		return nil, err
	}

	if err := db.Use(ctx, cfg.Namespace, cfg.Database); err != nil {
		_ = db.Close(ctx)
		return nil, fmt.Errorf("选择 namespace/database 失败: %w", err)
	}

	return &Store{db: db, cfg: cfg}, nil
}

// Close closes the connection.
func (s *Store) Close(ctx context.Context) error {
	return s.db.Close(ctx)
}

// Config returns the resolved connection settings.
func (s *Store) Config() Config {
	return s.cfg
}

// Health checks that the server answers.
func (s *Store) Health(ctx context.Context) error {
	return s.db.Health(ctx)
}

// Version returns the server version string.
func (s *Store) Version(ctx context.Context) (string, error) {
	v, err := s.db.Version(ctx)
	if err != nil {
		return "", err
	}
	return v.Version, nil
}

// CreateSession creates a session and returns it.
func (s *Store) CreateSession(ctx context.Context, title string, path string) (Session, error) {
	if title == "" {
		title = "新会话"
	}
	params := map[string]any{"title": title}
	query := `CREATE session SET title = $title, created_at = time::now(), last_active_at = time::now(), archived = false`
	if path != "" {
		query += `, path = $path`
		params["path"] = path
	}
	query += `;`
	rows, err := list[sessionRow](ctx, s.db, query, params)
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, fmt.Errorf("创建会话没有返回记录")
	}
	return rows[0].session(), nil
}

// Session loads one session by record id (for example "session:abc").
func (s *Store) Session(ctx context.Context, id string) (Session, error) {
	rows, err := list[sessionRow](ctx, s.db,
		`SELECT id, title, created_at, last_active_at, archived, archived_at, archived_summary, compact_version, compact_version_at, compact_version_reason, last_sent_version, cli_profile, model, path FROM type::record($sid);`,
		map[string]any{"sid": id})
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, ErrSessionNotFound
	}
	return rows[0].session(), nil
}

// SessionByRef loads a session from what a human would type: a full record id
// ("session:abc"), the bare id ("abc"), or a unique prefix ("ab"). An exact id
// wins over a prefix, so "session:abc" keeps meaning that one session even when
// "session:abcdef" also exists; a prefix that matches several sessions is
// ErrSessionAmbiguous rather than a guess.
func (s *Store) SessionByRef(ctx context.Context, ref string) (Session, error) {
	key := strings.TrimPrefix(strings.TrimSpace(ref), "session:")
	if key == "" {
		return Session{}, fmt.Errorf("会话引用为空")
	}

	exact, err := s.Session(ctx, "session:"+key)
	switch {
	case err == nil:
		return exact, nil
	case !errors.Is(err, ErrSessionNotFound):
		return Session{}, err
	}

	rows, err := list[sessionRow](ctx, s.db,
		`SELECT id, title, created_at, last_active_at, archived, archived_at, archived_summary, compact_version, compact_version_at, compact_version_reason, last_sent_version, cli_profile, model, path FROM session WHERE string::starts_with(meta::id(id), $prefix) ORDER BY created_at DESC;`,
		map[string]any{"prefix": key})
	if err != nil {
		return Session{}, err
	}
	switch len(rows) {
	case 0:
		return Session{}, fmt.Errorf("没有会话匹配 %q", ref)
	case 1:
		return rows[0].session(), nil
	}

	// Name the candidates, capped: a two-letter prefix can match the whole
	// table, and a wall of ids reads as a crash.
	const shown = 5
	ids := make([]string, 0, shown)
	for _, row := range rows {
		if len(ids) == shown {
			break
		}
		ids = append(ids, row.session().ID)
	}
	return Session{}, fmt.Errorf("%w：%q 匹配到 %d 个会话（%s），请写完整 id",
		ErrSessionAmbiguous, ref, len(rows), strings.Join(ids, "、"))
}

// SetSessionTitle renames a session. Callers check the current title
// themselves: this is the unconditional setter.
func (s *Store) SetSessionTitle(ctx context.Context, id, title string) error {
	if title == "" {
		title = "新会话"
	}
	rows, err := list[sessionRow](ctx, s.db,
		`UPDATE type::record($sid) SET title = $title RETURN AFTER;`,
		map[string]any{"sid": id, "title": title})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrSessionNotFound
	}
	return nil
}

// UpdateSessionChat updates the CLI profile and/or model for a session.
// Empty strings are ignored (not cleared).
func (s *Store) UpdateSessionChat(ctx context.Context, id, cliProfile, model string) (Session, error) {
	sets := []string{}
	params := map[string]any{"sid": id}
	if cliProfile != "" {
		sets = append(sets, "cli_profile = $cli_profile")
		params["cli_profile"] = cliProfile
	}
	if model != "" {
		sets = append(sets, "model = $model")
		params["model"] = model
	}
	if len(sets) == 0 {
		// Nothing to update, just return current session.
		return s.Session(ctx, id)
	}
	query := fmt.Sprintf(`UPDATE type::record($sid) SET %s RETURN AFTER;`, strings.Join(sets, ", "))
	rows, err := list[sessionRow](ctx, s.db, query, params)
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, ErrSessionNotFound
	}
	return rows[0].session(), nil
}

// UpdateSessionPath updates the project directory for a session.
// An empty path clears the binding (chat-only mode).
func (s *Store) UpdateSessionPath(ctx context.Context, id, path string) (Session, error) {
	params := map[string]any{"sid": id, "path": path}
	query := `UPDATE type::record($sid) SET path = $path RETURN AFTER;`
	rows, err := list[sessionRow](ctx, s.db, query, params)
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, ErrSessionNotFound
	}
	return rows[0].session(), nil
}

// DeleteSession removes one session row. Turns are not touched: the only caller
// deletes a session that never had a turn, and history is append-only on
// purpose.
func (s *Store) DeleteSession(ctx context.Context, id string) error {
	rows, err := list[sessionRow](ctx, s.db,
		`DELETE type::record($sid) RETURN BEFORE;`,
		map[string]any{"sid": id})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrSessionNotFound
	}
	return nil
}

// LatestSession returns the session spoken in most recently. The order is
// last_active_at, not created_at: "resume the last one" means the conversation
// that moved last, and a session started days ago and used a minute ago is the
// one the user means.
func (s *Store) LatestSession(ctx context.Context) (Session, error) {
	rows, err := list[sessionRow](ctx, s.db,
		`SELECT id, title, created_at, last_active_at, archived, archived_at, compact_version, compact_version_at, compact_version_reason, last_sent_version, cli_profile, model, path FROM session WHERE archived = false ORDER BY last_active_at DESC LIMIT 1;`,
		nil)
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, ErrNoSession
	}
	return rows[0].session(), nil
}

// DefaultSessionListLimit is how many sessions Sessions returns when the caller
// has no opinion. A list is read on one screen; anything past that is a search.
const DefaultSessionListLimit = 20

// Sessions returns the session list, most recently active first. The turn count
// comes back with each row in the same statement: a list of titles with no size
// cannot tell an empty shell from a conversation worth reopening, and a second
// query per row would make the list O(n) round trips.
func (s *Store) Sessions(ctx context.Context, limit int) ([]SessionSummary, error) {
	if limit <= 0 {
		limit = DefaultSessionListLimit
	}
	rows, err := list[sessionListRow](ctx, s.db, `
		SELECT id, title, cli_profile, model, path, created_at, last_active_at, archived,
		       (SELECT count() FROM turn WHERE session = $parent.id GROUP ALL)[0].count AS turns
		FROM session ORDER BY last_active_at DESC LIMIT $limit;`,
		map[string]any{"limit": limit})
	if err != nil {
		return nil, err
	}
	sessions := make([]SessionSummary, 0, len(rows))
	for _, row := range rows {
		sessions = append(sessions, row.summary())
	}
	return sessions, nil
}

// ArchiveSummarizer condenses a session before its turns are released, and keeps
// what it decided is worth remembering. Both halves are the same job — the model
// proposes, the memory layer stores — so one interface carries both, and a store
// without a model passes nil.
type ArchiveSummarizer interface {
	ArchiveSummary(ctx context.Context, turns []Turn) (string, []core.Candidate, error)
	Propose(ctx context.Context, c core.Candidate) (string, error)
}

// PruneResult is what happened to one session during a prune pass. Error is set
// when that session was skipped; the rest of the pass still runs.
type PruneResult struct {
	SessionID string
	Title     string
	Turns     int
	Exported  string // path of the JSONL backup, empty when nothing was written
	Archived  bool   // whether the session was marked archived
	Error     string // why this session was skipped, empty on success
	// SummaryLen is the length of the archived summary, in runes. Zero means
	// either no summarizer was configured or the session had nothing to say.
	SummaryLen int
	// Candidates is how many memories the archive proposed.
	Candidates int
}

// DefaultPruneAfter is the release threshold the plan settled on: a session
// untouched for a week is not remembered by anyone.
const DefaultPruneAfter = 168 * time.Hour

// archiveDir is where a prune writes its JSONL backups, relative to the working
// directory. gzip keeps a conversation to tens of KB.
const archiveDir = "var/archive"

// PruneSessions releases sessions whose last activity is older than olderThan.
//
// Turns are never deleted: their content is replaced by a placeholder and
// purged_at is stamped, so memory.source_turn, conversation_summary.to_seq and
// /history keep pointing at a row that still exists. A dry run (apply=false)
// changes nothing and writes nothing — including no export, because a dry run
// that leaves files behind is not dry.
//
// One session failing does not stop the pass, so a single unreadable session
// cannot hold the other ninety-nine in the database.
func (s *Store) PruneSessions(ctx context.Context, olderThan time.Duration, apply, export bool, summarizer ArchiveSummarizer) ([]PruneResult, error) {
	if olderThan <= 0 {
		return nil, nil
	}
	cutoff := time.Now().Add(-olderThan)
	rows, err := list[sessionRow](ctx, s.db, `
		SELECT id, title, created_at, last_active_at, archived, archived_at, compact_version, compact_version_at, compact_version_reason, last_sent_version, cli_profile, model, path FROM session
		WHERE archived = false AND (last_active_at ?? created_at) < $cutoff
		ORDER BY last_active_at ASC;`,
		map[string]any{"cutoff": cutoff})
	if err != nil {
		return nil, fmt.Errorf("查询待释放会话失败: %w", err)
	}

	results := make([]PruneResult, 0, len(rows))
	for _, row := range rows {
		result := s.pruneSession(ctx, row.session(), apply, export, summarizer)
		results = append(results, result)
	}
	return results, nil
}

// pruneSession is one row of the pass: export, summarise, then release. Order is
// the safety property — the content is on disk before the model reads it, and it
// is still there if the model or the release fails.
func (s *Store) pruneSession(ctx context.Context, session Session, apply, export bool, summarizer ArchiveSummarizer) PruneResult {
	result := PruneResult{SessionID: session.ID, Title: session.Title}

	turns, err := s.Turns(ctx, session.ID)
	if err != nil {
		result.Error = fmt.Sprintf("读取轮次失败: %v", err)
		return result
	}
	result.Turns = len(turns)
	if !apply {
		return result
	}

	if export && len(turns) > 0 {
		path, err := writeArchive(session.ID, turns)
		if err != nil {
			// Nothing is released without a backup: that is the whole point of
			// exporting first.
			result.Error = fmt.Sprintf("导出失败: %v", err)
			return result
		}
		result.Exported = path
	}

	// The summary is the only thing that survives a release, so a failure here
	// skips the session instead of releasing it unlabelled. Nil summarizer means
	// no model is configured (echo mode), and skipping is the expected shape.
	summary := ""
	if summarizer != nil && len(turns) > 0 {
		summary, err = s.archiveSummary(ctx, summarizer, session, turns, &result)
		if err != nil {
			result.Error = fmt.Sprintf("归档摘要失败: %v", err)
			return result
		}
	}

	if err := s.purgeTurns(ctx, session.ID, turns); err != nil {
		result.Error = fmt.Sprintf("释放正文失败: %v", err)
		return result
	}
	if err := s.archiveSession(ctx, session.ID, summary); err != nil {
		result.Error = fmt.Sprintf("标记归档失败: %v", err)
		return result
	}
	result.Archived = true
	return result
}

// archiveSummary asks for the summary and writes the candidates it produced.
// It fills result.SummaryLen and result.Candidates as it goes, so a failure
// still reports how far it got.
func (s *Store) archiveSummary(ctx context.Context, summarizer ArchiveSummarizer, session Session, turns []Turn, result *PruneResult) (string, error) {
	summary, candidates, err := summarizer.ArchiveSummary(ctx, turns)
	if err != nil {
		return "", err
	}
	result.SummaryLen = utf8.RuneCountInString(summary)

	// The last turn is the anchor: a candidate's source should be the end of the
	// conversation it came from, which is also where a reader lands.
	lastTurn := ""
	if len(turns) > 0 {
		lastTurn = turns[len(turns)-1].ID
	}
	for _, candidate := range candidates {
		candidate.SourceTurn = lastTurn
		candidate.Tags = append(candidate.Tags, archivedSessionTag)
		if _, err := summarizer.Propose(ctx, candidate); err != nil {
			return "", fmt.Errorf("写入候选失败: %w", err)
		}
		result.Candidates++
	}
	return summary, nil
}

// archivedSessionTag marks a memory that came from a released session. It is how
// /memo and a query tell these apart from what a live turn proposed.
const archivedSessionTag = "archived-session"

// purgeTurns replaces every turn's content with a placeholder that keeps the
// original length. purged_at IS NONE makes the statement idempotent: a second
// pass finds nothing to rewrite, so the length is never counted twice.
//
// One statement per turn because the placeholder carries that turn's own size;
// a session is a handful of rows, and this runs once, when it is released.
func (s *Store) purgeTurns(ctx context.Context, sessionID string, turns []Turn) error {
	today := time.Now().Format("2006-01-02")
	for _, turn := range turns {
		placeholder := fmt.Sprintf("[已释放 %s，原 %d 字]", today, utf8.RuneCountInString(turn.Content))
		if _, err := list[turnRow](ctx, s.db,
			`UPDATE type::record($tid) SET content = $content, purged_at = time::now()
			 WHERE purged_at IS NONE RETURN AFTER;`,
			map[string]any{"tid": turn.ID, "content": placeholder}); err != nil {
			return err
		}
	}
	return nil
}

// archiveSession flips the session to archived and records the summary that
// replaces what the content used to say. The filter in PruneSessions already
// excluded archived rows, so this is a plain write.
func (s *Store) archiveSession(ctx context.Context, sessionID, summary string) error {
	query := `UPDATE type::record($sid) SET archived = true, archived_at = time::now() RETURN AFTER;`
	vars := map[string]any{"sid": sessionID}
	if summary != "" {
		query = `UPDATE type::record($sid) SET archived = true, archived_at = time::now(),
			archived_summary = $summary RETURN AFTER;`
		vars["summary"] = summary
	}
	rows, err := list[sessionRow](ctx, s.db, query, vars)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return ErrSessionNotFound
	}
	return nil
}

// writeArchive stores one session's turns as gzipped JSONL and returns the path.
// One line per turn, the four fields a reader needs to rebuild the transcript.
func writeArchive(sessionID string, turns []Turn) (string, error) {
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(archiveDir, archiveFile(sessionID))
	file, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()

	gz := gzip.NewWriter(file)
	encoder := json.NewEncoder(gz)
	for _, turn := range turns {
		line := archivedTurn{
			Seq:       turn.Seq,
			Role:      turn.Role,
			Content:   turn.Content,
			CreatedAt: turn.CreatedAt,
		}
		if err := encoder.Encode(line); err != nil {
			_ = gz.Close()
			return "", err
		}
	}
	if err := gz.Close(); err != nil {
		return "", err
	}
	return path, nil
}

// archiveFile turns a record id into a file name. The colon stays: it is legal
// on every platform silphium ships to, and keeping the id verbatim is what makes
// the file findable from the session row.
func archiveFile(sessionID string) string {
	return sessionID + ".jsonl.gz"
}

// archivedTurn is one exported line.
type archivedTurn struct {
	Seq       int       `json:"seq"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}

// AppendTurn adds one turn and returns it. seq comes from a read-then-write in
// the database, so two writers can pick the same value; then the unique index on
// (session, seq) rejects the loser and one retry settles it. Any other failure
// is reported as is, so callers can tell a race from a real error with
// errors.Is(err, ErrSeqConflict).
func (s *Store) AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (Turn, error) {
	turn, err := appendWithRetry(func() (Turn, error) {
		return s.appendTurn(ctx, sessionID, role, content, interrupted)
	})
	if err != nil {
		return turn, err
	}
	// Best effort, and after the turn is already stored: the list sorts by this
	// field, so a missed update sorts one session early, while failing the
	// append would throw away a turn the user watched arrive.
	_ = s.touchSession(ctx, sessionID)
	return turn, nil
}

// SetTurnMemories records which memories were in a turn's prompt. It is a
// separate write because the set is only known once the core has assembled the
// prompt, which is after the turn row exists.
//
// The task_run rows of the same turn are backfilled in the same call. A run can
// be created while the turn is still being generated, before this write lands;
// copying at create time alone would leave that run with an empty list, so the
// update covers both orders.
func (s *Store) SetTurnMemories(ctx context.Context, turnID string, memories []string) error {
	refs := recordRefs(memories)
	vars := map[string]any{"id": turnID, "memories": refs}
	if _, err := list[turnRow](ctx, s.db,
		`UPDATE type::record($id) SET memories = array::map($memories, |$m| type::record($m));`, vars); err != nil {
		return fmt.Errorf("记录 turn 注入的记忆失败: %w", err)
	}
	if _, err := list[taskRunRow](ctx, s.db,
		`UPDATE task_run SET memories = array::map($memories, |$m| type::record($m)) WHERE turn = type::record($id);`, vars); err != nil {
		return fmt.Errorf("把注入的记忆同步到 task_run 失败: %w", err)
	}
	return nil
}

// touchSession marks the session as active now. It is deliberately unexported:
// activity is a side effect of writing a turn, not an operation of its own.
func (s *Store) touchSession(ctx context.Context, sessionID string) error {
	_, err := list[sessionRow](ctx, s.db,
		`UPDATE type::record($sid) SET last_active_at = time::now();`,
		map[string]any{"sid": sessionID})
	return err
}

// appendWithRetry tolerates one lost race on (session, seq): the loser re-reads
// the max seq and tries once more. Any other failure is returned unchanged, so
// errors.Is(err, ErrSeqConflict) stays the way to tell a race from a real error.
func appendWithRetry(create func() (Turn, error)) (Turn, error) {
	const attempts = 2
	var conflict error
	for attempt := 0; attempt < attempts; attempt++ {
		turn, err := create()
		if err == nil {
			return turn, nil
		}
		if !errors.Is(err, ErrSeqConflict) {
			return Turn{}, err
		}
		conflict = err
	}
	return Turn{}, fmt.Errorf("追加 turn 失败，%d 次仍冲突: %w", attempts, conflict)
}

func (s *Store) appendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (Turn, error) {
	rows, err := list[turnRow](ctx, s.db, `
		CREATE turn SET
			session = type::record($sid),
			seq = ((SELECT VALUE seq FROM turn WHERE session = type::record($sid) ORDER BY seq DESC LIMIT 1)[0] ?? 0) + 1,
			role = $role,
			content = $content,
			interrupted = $interrupted,
			memories = [],
			created_at = time::now();`,
		map[string]any{"sid": sessionID, "role": role, "content": content, "interrupted": interrupted})
	if err != nil {
		if isSeqConflict(err) {
			return Turn{}, fmt.Errorf("%w: %v", ErrSeqConflict, err)
		}
		return Turn{}, fmt.Errorf("追加 turn 失败: %w", err)
	}
	if len(rows) == 0 {
		return Turn{}, fmt.Errorf("追加 turn 没有返回记录")
	}
	return rows[0].turn(), nil
}

// seqConflictIndex is the unique index AppendTurn races on, and
// seqConflictMarker is how SurrealDB 4.0 words the violation:
//
//	Database index `turn_session_seq` already contains [session:x, 7], with record `turn:y`
const (
	seqConflictIndex  = "turn_session_seq"
	seqConflictMarker = "already contains"
)

// isSeqConflict reports whether err is that index rejecting a duplicate seq.
// The SDK only hands back a *surrealdb.QueryError carrying the server text, so
// matching on it is the only signal available.
func isSeqConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	var qe *surrealdb.QueryError
	if errors.As(err, &qe) {
		msg = qe.Message
	}
	return strings.Contains(msg, seqConflictIndex) && strings.Contains(msg, seqConflictMarker)
}

// Turns returns every turn of a session in seq order, including interrupted
// replies: the table is the audit trail.
func (s *Store) Turns(ctx context.Context, sessionID string) ([]Turn, error) {
	return s.turns(ctx, sessionID, 0, false)
}

// ContextTurns returns at most n of the newest replayable turns, oldest first.
// Interrupted replies are skipped: they stay in the table for the human, not for
// the model.
func (s *Store) ContextTurns(ctx context.Context, sessionID string, n int) ([]Turn, error) {
	if n <= 0 {
		return nil, fmt.Errorf("n 必须大于 0")
	}
	return s.turns(ctx, sessionID, n, true)
}

func (s *Store) turns(ctx context.Context, sessionID string, limit int, replayOnly bool) ([]Turn, error) {
	where := "session = type::record($sid)"
	if replayOnly {
		where += " AND interrupted = false"
	}
	order, limitClause := "ASC", ""
	vars := map[string]any{"sid": sessionID}
	if limit > 0 {
		// Walk backwards to keep the newest n rows, then flip below.
		order, limitClause = "DESC", " LIMIT $limit"
		vars["limit"] = limit
	}

	query := fmt.Sprintf(
		"SELECT id, session, seq, role, content, interrupted, memories, created_at FROM turn WHERE %s ORDER BY seq %s%s;",
		where, order, limitClause)
	rows, err := list[turnRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, err
	}

	turns := make([]Turn, 0, len(rows))
	for _, row := range rows {
		turns = append(turns, row.turn())
	}
	if limit > 0 {
		for i, j := 0, len(turns)-1; i < j; i, j = i+1, j-1 {
			turns[i], turns[j] = turns[j], turns[i]
		}
	}
	return turns, nil
}

// row types mirror the schema and are decoded straight from SurrealDB.

type sessionRow struct {
	ID              *models.RecordID `json:"id,omitempty"`
	Title           string           `json:"title"`
	CreatedAt       time.Time        `json:"created_at"`
	LastActiveAt    *time.Time       `json:"last_active_at"`
	Archived        bool             `json:"archived"`
	ArchivedAt      *time.Time       `json:"archived_at"`
	ArchivedSummary *string          `json:"archived_summary"`

	CompactVersion       int        `json:"compact_version"`
	CompactVersionAt     *time.Time `json:"compact_version_at"`
	CompactVersionReason *string    `json:"compact_version_reason"`
	LastSentVersion      *int       `json:"last_sent_version"`

	CLIProfile string `json:"cli_profile"`
	Model      string `json:"model"`
	Path       string `json:"path"`
}

func (r sessionRow) session() Session {
	out := Session{
		ID:              recordID(r.ID),
		Title:           r.Title,
		CreatedAt:       r.CreatedAt,
		LastActiveAt:    r.LastActiveAt,
		Archived:        r.Archived,
		ArchivedAt:      r.ArchivedAt,
		ArchivedSummary: r.ArchivedSummary,

		CompactVersion:   r.CompactVersion,
		CompactVersionAt: r.CompactVersionAt,
		LastSentVersion:  r.LastSentVersion,

		CLIProfile: r.CLIProfile,
		Model:      r.Model,
		Path:       r.Path,
	}
	if r.CompactVersionReason != nil {
		out.CompactVersionReason = *r.CompactVersionReason
	}
	return out
}

// sessionListRow is one row of the list query: a session plus its turn count,
// which the database computes per row.
type sessionListRow struct {
	ID           *models.RecordID `json:"id,omitempty"`
	Title        string           `json:"title"`
	CLIProfile   string           `json:"cli_profile"`
	Model        string           `json:"model"`
	Path         string           `json:"path"`
	CreatedAt    time.Time        `json:"created_at"`
	LastActiveAt *time.Time       `json:"last_active_at"`
	Archived     bool             `json:"archived"`
	// Turns is a pointer because a session with no turn counts to null in the
	// subquery, and null must read as zero rather than as a decode failure.
	Turns *int `json:"turns"`
}

func (r sessionListRow) summary() SessionSummary {
	summary := SessionSummary{
		ID:         recordID(r.ID),
		Title:      r.Title,
		CLIProfile: r.CLIProfile,
		Model:      r.Model,
		Path:       r.Path,
		CreatedAt:  r.CreatedAt,
		Archived:   r.Archived,
	}
	// A row that predates last_active_at still belongs in the list; its creation
	// time is the honest fallback, matching the schema backfill.
	if r.LastActiveAt != nil {
		summary.LastActiveAt = *r.LastActiveAt
	} else {
		summary.LastActiveAt = r.CreatedAt
	}
	if r.Turns != nil {
		summary.Turns = *r.Turns
	}
	return summary
}

type turnRow struct {
	ID          *models.RecordID   `json:"id,omitempty"`
	Session     *models.RecordID   `json:"session"`
	Seq         int                `json:"seq"`
	Role        string             `json:"role"`
	Content     string             `json:"content"`
	Interrupted bool               `json:"interrupted"`
	Memories    []*models.RecordID `json:"memories"`
	CreatedAt   time.Time          `json:"created_at"`
}

func (r turnRow) turn() Turn {
	memories := make([]string, 0, len(r.Memories))
	for _, id := range r.Memories {
		memories = append(memories, recordID(id))
	}
	return Turn{
		ID:          recordID(r.ID),
		SessionID:   recordID(r.Session),
		Seq:         r.Seq,
		Role:        r.Role,
		Content:     r.Content,
		Interrupted: r.Interrupted,
		Memories:    memories,
		CreatedAt:   r.CreatedAt,
	}
}

// recordRefs normalises bare row ids the way a human types them ("abc") into
// what type::record accepts ("memory:abc"). An id that already has a table, or
// is empty, is passed through unchanged.
func recordRefs(ids []string) []string {
	refs := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if !strings.Contains(id, ":") {
			id = "memory:" + id
		}
		refs = append(refs, id)
	}
	return refs
}

func recordID(id *models.RecordID) string {
	if id == nil {
		return ""
	}
	return fmt.Sprintf("%s:%v", id.Table, id.ID)
}

// single sends one statement and decodes its result.
func single[T any](ctx context.Context, db *surrealdb.DB, query string, vars map[string]any) (T, error) {
	var zero T
	res, err := surrealdb.Query[T](ctx, db, query, vars)
	if err != nil {
		return zero, err
	}
	if res == nil || len(*res) == 0 {
		return zero, fmt.Errorf("查询没有返回结果")
	}
	r := (*res)[0]
	if r.Status != "OK" {
		return zero, fmt.Errorf("查询失败: %s", r.Status)
	}
	return r.Result, nil
}

// list sends one statement and decodes its result as a slice.
func list[T any](ctx context.Context, db *surrealdb.DB, query string, vars map[string]any) ([]T, error) {
	return single[[]T](ctx, db, query, vars)
}

// QueryMany is the seam for packages that own tables of their own (memory,
// ops): it runs one statement on this connection and decodes the rows, so the
// SDK, the auth and the error shape stay in one place instead of being copied.
func QueryMany[T any](ctx context.Context, s *Store, query string, vars map[string]any) ([]T, error) {
	return list[T](ctx, s.db, query, vars)
}

// QueryRaw is the transaction seam for those same packages: it runs multiple
// statements on this connection and fills each statement's raw result.
func QueryRaw(ctx context.Context, s *Store, queries *[]surrealdb.QueryStmt) error {
	return surrealdb.QueryRaw(ctx, s.db, queries)
}
