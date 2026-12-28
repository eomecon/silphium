package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
	"github.com/eomecon/silphium/internal/tools"
	"github.com/eomecon/silphium/internal/transport/cli"
)

// fileChatStore is the fallback session store used by a remote-Gateway client
// whose Gateway does not expose the database proxy (an older host). A client
// machine has no local SurrealDB, so chat history lives in one small JSON file
// under ~/.silphium/chat/ instead of dialing 127.0.0.1:20180. It implements the
// same terminal-facing Store contract as *store.Store for sessions and turns;
// long-term memory, compaction and database-backed audit stay disabled because
// they live in the Gateway host's SurrealDB.
type fileChatStore struct {
	mu   sync.Mutex
	path string
	cfg  store.Config
	data fileChatData
}

type fileChatData struct {
	Sessions []*fileChatSession `json:"sessions"`
}

type fileChatSession struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	Path         string         `json:"path,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	LastActiveAt time.Time      `json:"last_active_at"`
	Archived     bool           `json:"archived,omitempty"`
	Turns        []fileChatTurn `json:"turns,omitempty"`
}

type fileChatTurn struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id"`
	Seq         int       `json:"seq"`
	Role        string    `json:"role"`
	Content     string    `json:"content"`
	Interrupted bool      `json:"interrupted,omitempty"`
	Memories    []string  `json:"memories,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

func defaultRemoteChatStorePath() string {
	return filepath.Join(service.HomeDir(), ".silphium", "chat", "sessions.json")
}

func newFileChatStore(path string) (*fileChatStore, error) {
	if strings.TrimSpace(path) == "" {
		path = defaultRemoteChatStorePath()
	}
	s := &fileChatStore{
		path: path,
		cfg: store.Config{
			Endpoint:  "file:" + path,
			Namespace: "local",
			Database:  "chat",
		},
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("读取本地会话文件 %s 失败: %w", path, err)
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.data); err != nil {
		return nil, fmt.Errorf("解析本地会话文件 %s 失败: %w", path, err)
	}
	return s, nil
}

func newRecordID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is practically impossible; fall back to the clock
		// so a session can still be created.
		return fmt.Sprintf("%s:%x", prefix, time.Now().UnixNano())
	}
	return prefix + ":" + hex.EncodeToString(b[:])
}

func (s *fileChatSession) session() store.Session {
	la := s.LastActiveAt
	return store.Session{
		ID:           s.ID,
		Title:        s.Title,
		Path:         s.Path,
		CreatedAt:    s.CreatedAt,
		LastActiveAt: &la,
		Archived:     s.Archived,
	}
}

func (t fileChatTurn) turn() store.Turn {
	return store.Turn{
		ID:          t.ID,
		SessionID:   t.SessionID,
		Seq:         t.Seq,
		Role:        t.Role,
		Content:     t.Content,
		Interrupted: t.Interrupted,
		Memories:    append([]string(nil), t.Memories...),
		CreatedAt:   t.CreatedAt,
	}
}

func (s *fileChatStore) saveLocked() error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(&s.data, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sessions-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.path)
}

func (s *fileChatStore) findSessionLocked(id string) *fileChatSession {
	for _, sess := range s.data.Sessions {
		if sess.ID == id {
			return sess
		}
	}
	return nil
}

func (s *fileChatStore) Config() store.Config { return s.cfg }

func (s *fileChatStore) Health(context.Context) error { return nil }

func (s *fileChatStore) Version(context.Context) (string, error) { return "local-file", nil }

func (s *fileChatStore) SchemaStatus(context.Context) (store.SchemaStatus, error) {
	return store.SchemaStatus{}, nil
}

func (s *fileChatStore) CreateSession(_ context.Context, title, path string) (store.Session, error) {
	if title == "" {
		title = "新会话"
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := &fileChatSession{
		ID:           newRecordID("session"),
		Title:        title,
		Path:         path,
		CreatedAt:    now,
		LastActiveAt: now,
	}
	s.data.Sessions = append(s.data.Sessions, sess)
	if err := s.saveLocked(); err != nil {
		return store.Session{}, err
	}
	return sess.session(), nil
}

func (s *fileChatStore) LatestSession(context.Context) (store.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *fileChatSession
	for _, sess := range s.data.Sessions {
		if sess.Archived {
			continue
		}
		if latest == nil || sess.LastActiveAt.After(latest.LastActiveAt) {
			latest = sess
		}
	}
	if latest == nil {
		return store.Session{}, store.ErrNoSession
	}
	return latest.session(), nil
}

func (s *fileChatStore) Turns(_ context.Context, sessionID string) ([]store.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.findSessionLocked(sessionID)
	if sess == nil {
		return nil, nil
	}
	return fileTurns(sess.Turns), nil
}

func (s *fileChatStore) ContextTurns(_ context.Context, sessionID string, n int) ([]store.Turn, error) {
	if n <= 0 {
		return nil, fmt.Errorf("n 必须大于 0")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.findSessionLocked(sessionID)
	if sess == nil {
		return nil, nil
	}
	replay := make([]store.Turn, 0, len(sess.Turns))
	for _, t := range sess.Turns {
		if t.Interrupted {
			continue
		}
		replay = append(replay, t.turn())
	}
	if len(replay) > n {
		replay = replay[len(replay)-n:]
	}
	return replay, nil
}

func (s *fileChatStore) ReplayTurns(_ context.Context, sessionID string) ([]store.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.findSessionLocked(sessionID)
	if sess == nil {
		return nil, nil
	}
	replay := make([]store.Turn, 0, len(sess.Turns))
	for _, t := range sess.Turns {
		if t.Interrupted {
			continue
		}
		replay = append(replay, t.turn())
	}
	return replay, nil
}

func (s *fileChatStore) AppendTurn(_ context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.findSessionLocked(sessionID)
	if sess == nil {
		return store.Turn{}, store.ErrSessionNotFound
	}
	seq := 1
	for _, t := range sess.Turns {
		if t.Seq >= seq {
			seq = t.Seq + 1
		}
	}
	now := time.Now()
	rec := fileChatTurn{
		ID:          newRecordID("turn"),
		SessionID:   sessionID,
		Seq:         seq,
		Role:        role,
		Content:     content,
		Interrupted: interrupted,
		CreatedAt:   now,
	}
	sess.Turns = append(sess.Turns, rec)
	sess.LastActiveAt = now
	if err := s.saveLocked(); err != nil {
		return store.Turn{}, err
	}
	return rec.turn(), nil
}

func (s *fileChatStore) SetTurnMemories(_ context.Context, turnID string, memories []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.data.Sessions {
		for i := range sess.Turns {
			if sess.Turns[i].ID == turnID {
				sess.Turns[i].Memories = append([]string(nil), memories...)
				return s.saveLocked()
			}
		}
	}
	return nil
}

func (s *fileChatStore) SessionByRef(_ context.Context, ref string) (store.Session, error) {
	key := strings.TrimPrefix(strings.TrimSpace(ref), "session:")
	if key == "" {
		return store.Session{}, fmt.Errorf("会话引用为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if exact := s.findSessionLocked("session:" + key); exact != nil {
		return exact.session(), nil
	}
	var matches []*fileChatSession
	for _, sess := range s.data.Sessions {
		if strings.HasPrefix(strings.TrimPrefix(sess.ID, "session:"), key) {
			matches = append(matches, sess)
		}
	}
	switch len(matches) {
	case 0:
		return store.Session{}, fmt.Errorf("没有会话匹配 %q", ref)
	case 1:
		return matches[0].session(), nil
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].CreatedAt.After(matches[j].CreatedAt) })
	const shown = 5
	ids := make([]string, 0, shown)
	for _, sess := range matches {
		if len(ids) == shown {
			break
		}
		ids = append(ids, sess.ID)
	}
	return store.Session{}, fmt.Errorf("%w：%q 匹配到 %d 个会话（%s），请写完整 id",
		store.ErrSessionAmbiguous, ref, len(matches), strings.Join(ids, "、"))
}

func (s *fileChatStore) SetSessionTitle(_ context.Context, id, title string) error {
	if title == "" {
		title = "新会话"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.findSessionLocked(id)
	if sess == nil {
		return store.ErrSessionNotFound
	}
	sess.Title = title
	return s.saveLocked()
}

func (s *fileChatStore) DeleteSession(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sess := range s.data.Sessions {
		if sess.ID == id {
			s.data.Sessions = append(s.data.Sessions[:i], s.data.Sessions[i+1:]...)
			return s.saveLocked()
		}
	}
	return store.ErrSessionNotFound
}

func (s *fileChatStore) Sessions(_ context.Context, limit int) ([]store.SessionSummary, error) {
	if limit <= 0 {
		limit = store.DefaultSessionListLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sorted := append([]*fileChatSession(nil), s.data.Sessions...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].LastActiveAt.After(sorted[j].LastActiveAt)
	})
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	out := make([]store.SessionSummary, 0, len(sorted))
	for _, sess := range sorted {
		last := sess.LastActiveAt
		if last.IsZero() {
			last = sess.CreatedAt
		}
		out = append(out, store.SessionSummary{
			ID:           sess.ID,
			Title:        sess.Title,
			Path:         sess.Path,
			CreatedAt:    sess.CreatedAt,
			LastActiveAt: last,
			Turns:        len(sess.Turns),
			Archived:     sess.Archived,
		})
	}
	return out, nil
}

func fileTurns(in []fileChatTurn) []store.Turn {
	out := make([]store.Turn, 0, len(in))
	for _, t := range in {
		out = append(out, t.turn())
	}
	return out
}

// chatUsesRemoteGateway reports whether `silphium chat` should run in
// remote-client mode. An explicit --endpoint or SILPHIUM_ENDPOINT means the
// caller chose a database connection, so the local SurrealDB path still wins;
// otherwise a configured shared gateway.url means this machine is a client.
func chatUsesRemoteGateway(endpointExplicit bool) bool {
	if endpointExplicit || strings.TrimSpace(os.Getenv("SILPHIUM_ENDPOINT")) != "" {
		return false
	}
	base, _, ok := remoteGatewayConfig()
	return ok && base != ""
}

// runRemoteChat serves `silphium chat` on a machine that only uses a remote
// Gateway. Sessions live in the local JSON file, the model calls go to the
// configured remote Gateway, and no local SurrealDB or local Gateway is
// touched.
func runRemoteChat(ctx context.Context, opts cli.ChatOptions, maxTurns int, plain, echoOnly bool, echoDelay time.Duration, yes bool, stdinTTY, stdoutTTY bool) error {
	s, err := newFileChatStore(defaultRemoteChatStorePath())
	if err != nil {
		return err
	}
	app := &cli.App{Store: s, In: os.Stdin, Out: os.Stdout, MaxTurns: maxTurns}
	if echoOnly {
		echo := core.NewEcho()
		echo.Delay = echoDelay
		app.Core = echo
		return app.Chat(ctx, opts)
	}
	if !plain && stdinTTY && stdoutTTY {
		return runTUIWith(ctx, app, opts, yes, wireRemoteModel)
	}
	var approve func(context.Context, tools.Approval) (tools.Decision, error)
	if !yes {
		approve = app.DispatchPrompt()
	}
	if _, err := wireRemoteModel(app, approve); err != nil {
		return err
	}
	if !plain {
		_, _ = fmt.Fprintf(os.Stdout, "检测到 %s 不是终端，使用行模式（--plain 可强制行模式）。\n", nonTerminalSides(stdinTTY, stdoutTTY))
	}
	return app.Chat(ctx, opts)
}

// probeRemoteDBProxy reports whether the remote Gateway exposes the database
// proxy and can reach its local SurrealDB. ok=false with authFailure=true is a
// token/configuration error the caller should surface; other failures mean an
// older or temporarily unavailable Gateway that should fall back to the local
// file session store.
func probeRemoteDBProxy(ctx context.Context, base, token string) (ok, authFailure bool, reason string) {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	url := strings.TrimRight(base, "/") + store.RemoteDBProxyPath + "/health"
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		return false, false, err.Error()
	}
	if token != "" {
		req.Header.Set("X-Silphium-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	switch resp.StatusCode {
	case http.StatusOK:
		return true, false, ""
	case http.StatusUnauthorized, http.StatusForbidden:
		return false, true, fmt.Sprintf("HTTP %d，请检查 gateway.token 或重新执行 silphium login", resp.StatusCode)
	default:
		return false, false, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
}

// wireRemoteModel attaches the remote model client and local tool runner to a
// fallback remote-client chat app. When the remote Gateway supports the
// database proxy, chat uses the normal store-backed path instead and this
// minimal wiring is not used.
func wireRemoteModel(app *cli.App, approve func(context.Context, tools.Approval) (tools.Decision, error)) (llm.Config, error) {
	cfg, err := llmFromEnv()
	if err != nil {
		return cfg, err
	}
	client := llm.NewOpenAI(cfg)
	chatCore := core.NewChat(client)
	app.Core = chatCore
	app.Model, app.Endpoint = cfg.Model, cfg.BaseURL

	runner := tools.NewHeronRunner(cfg.BaseURL, cfg.APIKey, cfg.Model)
	chatCore.Tools = tools.NewRegistry(tools.RegistryConfig{
		Runner:   runner,
		ExecRoot: envOr("SILPHIUM_EXEC_ROOT", ""),
		Approve:  approve,
		OnEvent:  cli.ToolEventPrinter(app.Out),
	})
	return cfg, nil
}
