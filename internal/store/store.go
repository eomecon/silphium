// Package store is the only place in silphium that speaks SurrealQL. It wraps
// the SurrealDB client, applies the schema, and exposes sessions and turns as
// plain Go values so the rest of the program can be rewritten against another
// engine later.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	surrealdb "github.com/surrealdb/surrealdb.go/v2"
	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

var (
	// ErrSessionNotFound is returned when a session id does not exist.
	ErrSessionNotFound = errors.New("会话不存在")
	// ErrNoSession is returned when no session has been created yet.
	ErrNoSession = errors.New("还没有任何会话")
)

// Config is how to reach the database. Zero values fall back to the local
// development defaults.
type Config struct {
	Endpoint  string
	Username  string
	Password  string
	Namespace string
	Database  string
}

func (c Config) withDefaults() Config {
	if c.Endpoint == "" {
		c.Endpoint = "ws://127.0.0.1:8000"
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
	Archived  bool
}

// Turn is one appended message. It is never updated.
type Turn struct {
	ID        string
	SessionID string
	Seq       int
	Role      string
	Content   string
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

	db, err := surrealdb.FromEndpointURLString(ctx, cfg.Endpoint)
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
func (s *Store) CreateSession(ctx context.Context, title string) (Session, error) {
	if title == "" {
		title = "新会话"
	}
	rows, err := list[sessionRow](ctx, s.db,
		`CREATE session SET title = $title, created_at = time::now(), archived = false;`,
		map[string]any{"title": title})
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
		`SELECT id, title, created_at, archived FROM type::record($sid);`,
		map[string]any{"sid": id})
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, ErrSessionNotFound
	}
	return rows[0].session(), nil
}

// LatestSession returns the most recently created session.
func (s *Store) LatestSession(ctx context.Context) (Session, error) {
	rows, err := list[sessionRow](ctx, s.db,
		`SELECT id, title, created_at, archived FROM session WHERE archived = false ORDER BY created_at DESC LIMIT 1;`,
		nil)
	if err != nil {
		return Session{}, err
	}
	if len(rows) == 0 {
		return Session{}, ErrNoSession
	}
	return rows[0].session(), nil
}

// AppendTurn adds one turn, choosing the next seq inside the database so the
// unique index on (session, seq) is the source of truth.
func (s *Store) AppendTurn(ctx context.Context, sessionID, role, content string) (Turn, error) {
	rows, err := list[turnRow](ctx, s.db, `
		CREATE turn SET
			session = type::record($sid),
			seq = ((SELECT VALUE seq FROM turn WHERE session = type::record($sid) ORDER BY seq DESC LIMIT 1)[0] ?? 0) + 1,
			role = $role,
			content = $content,
			created_at = time::now();`,
		map[string]any{"sid": sessionID, "role": role, "content": content})
	if err != nil {
		return Turn{}, err
	}
	if len(rows) == 0 {
		return Turn{}, fmt.Errorf("追加 turn 没有返回记录")
	}
	return rows[0].turn(), nil
}

// Turns returns every turn of a session in seq order.
func (s *Store) Turns(ctx context.Context, sessionID string) ([]Turn, error) {
	return s.turns(ctx, sessionID, 0)
}

// RecentTurns returns at most n of the newest turns, oldest first.
func (s *Store) RecentTurns(ctx context.Context, sessionID string, n int) ([]Turn, error) {
	if n <= 0 {
		return nil, fmt.Errorf("n 必须大于 0")
	}
	return s.turns(ctx, sessionID, n)
}

func (s *Store) turns(ctx context.Context, sessionID string, limit int) ([]Turn, error) {
	query := `SELECT id, session, seq, role, content, created_at FROM turn WHERE session = type::record($sid) ORDER BY seq ASC;`
	vars := map[string]any{"sid": sessionID}
	if limit > 0 {
		query = `SELECT id, session, seq, role, content, created_at FROM turn WHERE session = type::record($sid) ORDER BY seq DESC LIMIT $limit;`
		vars["limit"] = limit
	}

	rows, err := list[turnRow](ctx, s.db, query, vars)
	if err != nil {
		return nil, err
	}

	turns := make([]Turn, 0, len(rows))
	for _, row := range rows {
		turns = append(turns, row.turn())
	}
	if limit > 0 {
		// The query walked backwards to keep the newest n rows.
		for i, j := 0, len(turns)-1; i < j; i, j = i+1, j-1 {
			turns[i], turns[j] = turns[j], turns[i]
		}
	}
	return turns, nil
}

// row types mirror the schema and are decoded straight from SurrealDB.

type sessionRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Title     string           `json:"title"`
	CreatedAt time.Time        `json:"created_at"`
	Archived  bool             `json:"archived"`
}

func (r sessionRow) session() Session {
	return Session{
		ID:        recordID(r.ID),
		Title:     r.Title,
		CreatedAt: r.CreatedAt,
		Archived:  r.Archived,
	}
}

type turnRow struct {
	ID        *models.RecordID `json:"id,omitempty"`
	Session   *models.RecordID `json:"session"`
	Seq       int              `json:"seq"`
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	CreatedAt time.Time        `json:"created_at"`
}

func (r turnRow) turn() Turn {
	return Turn{
		ID:        recordID(r.ID),
		SessionID: recordID(r.Session),
		Seq:       r.Seq,
		Role:      r.Role,
		Content:   r.Content,
		CreatedAt: r.CreatedAt,
	}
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
