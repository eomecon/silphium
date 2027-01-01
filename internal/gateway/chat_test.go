package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/store"
)

type fakeChatStore struct {
	sessions       []store.SessionSummary
	sessionsErr    error
	byID           map[string]store.Session
	sessionErr     error
	createErr      error
	deleteErr      error
	updateChatErr  error
	updatePathErr  error
	turnsBySession map[string][]store.Turn
	turnsErr       error
	contextErr     error
	appendErr      error
	appendRoleErr  map[string]error
	turnMemories   map[string][]string
	setMemoriesErr error
	mcpServers     []sdlc.MCPServer
	mcpErr         error
	skill          sdlc.Skill
	skills         map[string]sdlc.Skill
	skillErr       error
	summary        store.Summary
	summaryErr     error
	nextID         int
}

func newFakeChatStore() *fakeChatStore {
	return &fakeChatStore{
		byID:           map[string]store.Session{},
		turnsBySession: map[string][]store.Turn{},
		appendRoleErr:  map[string]error{},
		nextID:         1,
	}
}

func (f *fakeChatStore) Sessions(ctx context.Context, limit int) ([]store.SessionSummary, error) {
	if f.sessionsErr != nil {
		return nil, f.sessionsErr
	}
	return f.sessions, nil
}

func (f *fakeChatStore) Session(ctx context.Context, id string) (store.Session, error) {
	if f.sessionErr != nil {
		return store.Session{}, f.sessionErr
	}
	sess, ok := f.byID[id]
	if !ok {
		return store.Session{}, store.ErrSessionNotFound
	}
	return sess, nil
}

func (f *fakeChatStore) CreateSession(ctx context.Context, title string, path string) (store.Session, error) {
	if f.createErr != nil {
		return store.Session{}, f.createErr
	}
	id := "sess-new"
	sess := store.Session{
		ID:        id,
		Title:     title,
		Path:      path,
		CreatedAt: time.Now(),
	}
	f.byID[id] = sess
	return sess, nil
}

func (f *fakeChatStore) DeleteSession(ctx context.Context, id string) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.byID[id]; !ok {
		return store.ErrSessionNotFound
	}
	delete(f.byID, id)
	return nil
}

func (f *fakeChatStore) UpdateSessionChat(ctx context.Context, id, cliProfile, model string) (store.Session, error) {
	if f.updateChatErr != nil {
		return store.Session{}, f.updateChatErr
	}
	sess, ok := f.byID[id]
	if !ok {
		return store.Session{}, store.ErrSessionNotFound
	}
	if cliProfile != "" {
		sess.CLIProfile = cliProfile
	}
	if model != "" {
		sess.Model = model
	}
	f.byID[id] = sess
	return sess, nil
}

func (f *fakeChatStore) UpdateSessionPath(ctx context.Context, id, path string) (store.Session, error) {
	if f.updatePathErr != nil {
		return store.Session{}, f.updatePathErr
	}
	sess, ok := f.byID[id]
	if !ok {
		return store.Session{}, store.ErrSessionNotFound
	}
	sess.Path = path
	f.byID[id] = sess
	return sess, nil
}

func (f *fakeChatStore) Turns(ctx context.Context, sessionID string) ([]store.Turn, error) {
	if f.turnsErr != nil {
		return nil, f.turnsErr
	}
	if _, ok := f.byID[sessionID]; !ok {
		return nil, store.ErrSessionNotFound
	}
	return f.turnsBySession[sessionID], nil
}

func (f *fakeChatStore) ContextTurns(ctx context.Context, sessionID string, limit int) ([]store.Turn, error) {
	if f.contextErr != nil {
		return nil, f.contextErr
	}
	return f.turnsBySession[sessionID], nil
}

func (f *fakeChatStore) AppendTurn(ctx context.Context, sessionID, role, content string, interrupted bool) (store.Turn, error) {
	if err := f.appendRoleErr[role]; err != nil {
		return store.Turn{}, err
	}
	if f.appendErr != nil {
		return store.Turn{}, f.appendErr
	}
	turns := f.turnsBySession[sessionID]
	turn := store.Turn{
		ID:        "turn-" + role,
		SessionID: sessionID,
		Seq:       len(turns) + 1,
		Role:      role,
		Content:   content,
		CreatedAt: time.Now(),
	}
	f.turnsBySession[sessionID] = append(turns, turn)
	return turn, nil
}

func (f *fakeChatStore) LockedSummary(ctx context.Context, sessionID string) (store.Summary, bool, error) {
	if f.summaryErr != nil {
		return store.Summary{}, false, f.summaryErr
	}
	return f.summary, f.summary.Content != "", nil
}

func (f *fakeChatStore) SetTurnMemories(ctx context.Context, turnID string, memories []string) error {
	if f.setMemoriesErr != nil {
		return f.setMemoriesErr
	}
	if f.turnMemories == nil {
		f.turnMemories = map[string][]string{}
	}
	f.turnMemories[turnID] = append([]string(nil), memories...)
	return nil
}

func (f *fakeChatStore) MCPServers(ctx context.Context) ([]sdlc.MCPServer, error) {
	if f.mcpErr != nil {
		return nil, f.mcpErr
	}
	return f.mcpServers, nil
}

func (f *fakeChatStore) SDLCSkill(ctx context.Context, key string) (sdlc.Skill, error) {
	if f.skillErr != nil {
		return sdlc.Skill{}, f.skillErr
	}
	if f.skills != nil {
		if sk, ok := f.skills[key]; ok {
			return sk, nil
		}
		return sdlc.Skill{}, store.ErrSDLCNotFound
	}
	if f.skill.Key == "" || f.skill.Key != key {
		return sdlc.Skill{}, store.ErrSDLCNotFound
	}
	return f.skill, nil
}

type fakeChatCore struct {
	events []core.Event
	err    error
	input  core.Input
}

func (f *fakeChatCore) Run(ctx context.Context, in core.Input) (<-chan core.Event, error) {
	f.input = in
	if f.err != nil {
		return nil, f.err
	}
	ch := make(chan core.Event, len(f.events))
	for _, ev := range f.events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

type fakeChatMemory struct {
	items []core.Item
	err   error
}

func (f *fakeChatMemory) Recall(ctx context.Context, q core.Query) ([]core.Item, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.items, nil
}

func newChatTestServer(st ChatStore, c core.Core, mem ChatMemory) *Server {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	s.SetChatDeps(st, c, mem)
	return s
}

func doChatRequest(h http.Handler, method, target, body string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if mutate != nil {
		mutate(req)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestChatSessionsRequiresStore(t *testing.T) {
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodGet, "/api/chat/sessions"},
		{http.MethodPost, "/api/chat/sessions"},
		{http.MethodGet, "/api/chat/sessions/s1"},
		{http.MethodPatch, "/api/chat/sessions/s1"},
		{http.MethodDelete, "/api/chat/sessions/s1"},
		{http.MethodGet, "/api/chat/sessions/s1/turns"},
		{http.MethodPost, "/api/chat/sessions/s1/turns"},
	} {
		w := doChatRequest(s.routes(), tc.method, tc.path, `{}`, nil)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s status = %d, want 503", tc.method, tc.path, w.Code)
		}
	}
}

func TestChatHandlerMethodNotAllowedDirect(t *testing.T) {
	st := newFakeChatStore()
	s := newChatTestServer(st, nil, nil)

	w := httptest.NewRecorder()
	s.handleChatSessions(w, httptest.NewRequest(http.MethodPut, "/api/chat/sessions", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("sessions PUT status = %d, want 405", w.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/chat/sessions/s1", nil)
	req.SetPathValue("id", "s1")
	w = httptest.NewRecorder()
	s.handleChatSession(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("session POST status = %d, want 405", w.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/chat/sessions/s1/turns", nil)
	req.SetPathValue("id", "s1")
	w = httptest.NewRecorder()
	s.handleChatTurns(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("turns DELETE status = %d, want 405", w.Code)
	}
}

func TestListChatSessions(t *testing.T) {
	st := newFakeChatStore()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for i := 0; i < 5; i++ {
		st.sessions = append(st.sessions, store.SessionSummary{
			ID:           "s" + string(rune('0'+i)),
			Title:        "t",
			CLIProfile:   "qodercn",
			Model:        "m",
			Path:         "/tmp",
			CreatedAt:    base.Add(time.Duration(i) * time.Hour),
			LastActiveAt: base,
			Turns:        i,
			Archived:     i%2 == 1,
		})
	}
	s := newChatTestServer(st, nil, nil)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/chat/sessions?limit=2&offset=1", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Sessions []chatSession `json:"sessions"`
		Total    int           `json:"total"`
		Limit    int           `json:"limit"`
		Offset   int           `json:"offset"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Total != 3 || out.Limit != 2 || out.Offset != 1 || len(out.Sessions) != 2 {
		t.Fatalf("unexpected list response: %+v", out)
	}
	if out.Sessions[0].ID != "s2" || out.Sessions[1].ID != "s4" {
		t.Fatalf("unexpected page ids: %+v", out.Sessions)
	}

	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions?archived=true&limit=999", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("archived list status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Total != 2 || len(out.Sessions) != 2 || out.Limit != 200 {
		t.Fatalf("unexpected archived list: %+v", out)
	}

	// Invalid query parameters fall back to defaults.
	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions?limit=abc&offset=xyz", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("invalid params status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Limit != 50 || out.Offset != 0 {
		t.Fatalf("expected defaults, got limit=%d offset=%d", out.Limit, out.Offset)
	}

	st.sessionsErr = errors.New("boom")
	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("sessions error status = %d, want 500", w.Code)
	}
}

func TestCreateChatSession(t *testing.T) {
	st := newFakeChatStore()
	s := newChatTestServer(st, nil, nil)
	h := s.routes()
	dir := t.TempDir()

	w := doChatRequest(h, http.MethodPost, "/api/chat/sessions", `{"title":"hello","cli_profile":"qodercn","model":"m","path":"`+dir+`"}`, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body=%s", w.Code, w.Body.String())
	}
	var sess chatSession
	if err := json.Unmarshal(w.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if sess.ID != "sess-new" || sess.Title != "hello" || sess.CLIProfile != "qodercn" || sess.Model != "m" || sess.Path != dir {
		t.Fatalf("unexpected created session: %+v", sess)
	}

	// Cross-origin rejected.
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions", `{}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin create status = %d, want 403", w.Code)
	}

	for _, body := range []string{
		`{`,
		`{"path":"` + filepath.Join(dir, "missing") + `"}`,
		`{"cli_profile":"unknown"}`,
	} {
		w = doChatRequest(h, http.MethodPost, "/api/chat/sessions", body, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("create %s status = %d, want 400", body, w.Code)
		}
	}

	st.createErr = errors.New("create failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions", `{}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("create store error status = %d, want 500", w.Code)
	}

	st.createErr = nil
	st.updateChatErr = errors.New("update failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions", `{"cli_profile":"qodercn"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("create update error status = %d, want 500", w.Code)
	}
}

func TestGetAndDeleteChatSession(t *testing.T) {
	st := newFakeChatStore()
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	active := created.Add(time.Hour)
	st.byID["s1"] = store.Session{
		ID:           "s1",
		Title:        "T",
		CreatedAt:    created,
		LastActiveAt: &active,
		Archived:     true,
		CLIProfile:   "qodercn",
		Model:        "m",
		Path:         "/tmp",
	}
	st.byID["s2"] = store.Session{ID: "s2", CreatedAt: created}
	s := newChatTestServer(st, nil, nil)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/chat/sessions/s1", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get status = %d", w.Code)
	}
	var sess chatSession
	if err := json.Unmarshal(w.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if sess.ID != "s1" || !sess.Archived || !sess.LastActiveAt.Equal(active) {
		t.Fatalf("unexpected session: %+v", sess)
	}

	// Missing LastActiveAt falls back to CreatedAt.
	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions/s2", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get s2 status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !sess.LastActiveAt.Equal(created) {
		t.Fatalf("last active = %v, want %v", sess.LastActiveAt, created)
	}

	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions/missing", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("get missing status = %d, want 404", w.Code)
	}

	st.sessionErr = errors.New("db down")
	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions/s1", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("get error status = %d, want 500", w.Code)
	}
	st.sessionErr = nil

	w = doChatRequest(h, http.MethodDelete, "/api/chat/sessions/s2", "", func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin delete status = %d, want 403", w.Code)
	}

	w = doChatRequest(h, http.MethodDelete, "/api/chat/sessions/s2", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body=%s", w.Code, w.Body.String())
	}

	w = doChatRequest(h, http.MethodDelete, "/api/chat/sessions/s2", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("delete missing status = %d, want 404", w.Code)
	}

	st.deleteErr = errors.New("delete failed")
	w = doChatRequest(h, http.MethodDelete, "/api/chat/sessions/s1", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("delete error status = %d, want 500", w.Code)
	}

	// Direct handlers with empty path values.
	w = httptest.NewRecorder()
	s.handleChatSession(w, httptest.NewRequest(http.MethodGet, "/api/chat/sessions/", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing id session status = %d, want 400", w.Code)
	}
	w = httptest.NewRecorder()
	s.handleChatTurns(w, httptest.NewRequest(http.MethodGet, "/api/chat/sessions//turns", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing id turns status = %d, want 400", w.Code)
	}
	w = httptest.NewRecorder()
	s.updateChatSession(w, httptest.NewRequest(http.MethodPatch, "/api/chat/sessions/", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("missing id update status = %d, want 400", w.Code)
	}
}

func TestUpdateChatSession(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1", Title: "T", CreatedAt: time.Now()}
	st.turnsBySession["s1"] = []store.Turn{{ID: "t1"}, {ID: "t2"}}
	s := newChatTestServer(st, nil, nil)
	h := s.routes()
	dir := t.TempDir()

	w := doChatRequest(h, http.MethodPatch, "/api/chat/sessions/s1", `{"path":"`+dir+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("patch status = %d, body=%s", w.Code, w.Body.String())
	}
	var sess chatSession
	if err := json.Unmarshal(w.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if sess.Path != dir || sess.TurnCount != 2 {
		t.Fatalf("unexpected patched session: %+v", sess)
	}

	w = doChatRequest(h, http.MethodPatch, "/api/chat/sessions/s1", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", w.Code)
	}
	w = doChatRequest(h, http.MethodPatch, "/api/chat/sessions/s1", `{"path":"`+filepath.Join(dir, "nope")+`"}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad path status = %d, want 400", w.Code)
	}
	w = doChatRequest(h, http.MethodPatch, "/api/chat/sessions/s1", `{"path":"`+dir+`"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin patch status = %d, want 403", w.Code)
	}
	w = doChatRequest(h, http.MethodPatch, "/api/chat/sessions/missing", `{}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("patch missing status = %d, want 404", w.Code)
	}
	st.updatePathErr = errors.New("update failed")
	w = doChatRequest(h, http.MethodPatch, "/api/chat/sessions/s1", `{}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("patch error status = %d, want 500", w.Code)
	}

	// Method not allowed direct.
	req := httptest.NewRequest(http.MethodGet, "/api/chat/sessions/s1", nil)
	req.SetPathValue("id", "s1")
	w = httptest.NewRecorder()
	s.updateChatSession(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("update GET status = %d, want 405", w.Code)
	}
}

func TestListChatTurns(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1"}
	for i := 1; i <= 5; i++ {
		st.turnsBySession["s1"] = append(st.turnsBySession["s1"], store.Turn{
			ID:        "t",
			SessionID: "s1",
			Seq:       i,
			Role:      "user",
			Content:   "c",
			Memories:  []string{"m1"},
			CreatedAt: time.Now(),
		})
	}
	s := newChatTestServer(st, nil, nil)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/chat/sessions/s1/turns?limit=2", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("turns status = %d, body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Turns   []chatTurn `json:"turns"`
		HasMore bool       `json:"has_more"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Turns) != 2 || out.Turns[0].Seq != 4 || out.Turns[1].Seq != 5 || out.HasMore {
		t.Fatalf("unexpected turns: %+v", out)
	}
	if len(out.Turns[0].Memories) != 1 || out.Turns[0].Memories[0] != "m1" {
		t.Fatalf("memories not preserved: %+v", out.Turns[0])
	}

	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions/s1/turns?before_seq=4&limit=999", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("before_seq status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Turns) != 3 || !out.HasMore {
		t.Fatalf("unexpected before_seq result: %+v", out)
	}

	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions/missing/turns", "", nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing session turns status = %d, want 404", w.Code)
	}
	st.turnsErr = errors.New("turns failed")
	w = doChatRequest(h, http.MethodGet, "/api/chat/sessions/s1/turns", "", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("turns error status = %d, want 500", w.Code)
	}
}

func TestCreateChatTurnValidation(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1"}
	s := newChatTestServer(st, nil, nil)
	h := s.routes()

	w := doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":""}`, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("empty content status = %d, want 400", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hi"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin turn status = %d, want 403", w.Code)
	}
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/missing/turns", `{"content":"hi"}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing session status = %d, want 404", w.Code)
	}
	st.sessionErr = errors.New("session lookup failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hi"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("session error status = %d, want 500", w.Code)
	}
	st.sessionErr = nil
	st.appendErr = errors.New("append failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hi"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("append user error status = %d, want 500", w.Code)
	}
	st.appendErr = nil
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hi","stream":false}`, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil core status = %d, want 503", w.Code)
	}
}

func TestSyncChatTurn(t *testing.T) {
	dir := t.TempDir()
	newServer := func() (*fakeChatStore, *fakeChatCore, *fakeChatMemory, *Server, http.Handler) {
		st := newFakeChatStore()
		active := time.Now()
		st.byID["s1"] = store.Session{ID: "s1", Path: dir, CreatedAt: active, LastActiveAt: &active}
		st.turnsBySession["s1"] = []store.Turn{{Seq: 1, Role: "user", Content: "prev"}}
		st.summary = store.Summary{Content: "earlier summary"}
		c := &fakeChatCore{events: []core.Event{
			{Type: core.EventTextDelta, Text: "hel"},
			{Type: core.EventTextDelta, Text: "lo"},
			{Type: core.EventMemoryProposed, Payload: json.RawMessage(`{"Content":"cand","SourceTurn":"t9"}`)},
			{Type: core.EventRunEnd, State: core.RunDone},
		}}
		mem := &fakeChatMemory{items: []core.Item{{ID: "m1", Content: "remembered"}}}
		s := newChatTestServer(st, c, mem)
		return st, c, mem, s, s.routes()
	}

	st, c, mem, _, h := newServer()
	w := doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("sync status = %d, body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Turn chatTurn `json:"turn"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Turn.Role != "assistant" || out.Turn.Content != "hello" {
		t.Fatalf("unexpected turn: %+v", out.Turn)
	}
	turns := st.turnsBySession["s1"]
	if len(turns) != 3 || turns[1].Role != "user" || turns[2].Role != "assistant" {
		t.Fatalf("unexpected stored turns: %+v", turns)
	}
	if c.input.Summary != "earlier summary" || len(c.input.Memories) != 1 || len(c.input.History) != 1 || c.input.ProjectPath != dir {
		t.Fatalf("unexpected core input: %+v", c.input)
	}
	if c.input.History[0].Content != "prev" {
		t.Fatalf("current user turn duplicated in history: %+v", c.input.History)
	}
	if len(mem.items) != 1 {
		t.Fatal("memory not consulted")
	}
	if got := st.turnMemories["turn-user"]; len(got) != 1 || got[0] != "m1" {
		t.Fatalf("turn memories = %+v, want [m1]", st.turnMemories)
	}

	// Context assembly errors.
	st, _, _, _, h = newServer()
	st.contextErr = errors.New("ctx failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("context error status = %d, want 500", w.Code)
	}

	st, _, _, _, h = newServer()
	st.summaryErr = errors.New("summary failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("summary error status = %d, want 500", w.Code)
	}

	_, _, mem, _, h = newServer()
	mem.err = errors.New("recall failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("recall error status = %d, want 500", w.Code)
	}

	_, c, _, _, h = newServer()
	c.err = errors.New("run failed to start")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("run error status = %d, want 500", w.Code)
	}

	_, c, _, _, h = newServer()
	c.events = []core.Event{
		{Type: core.EventTextDelta, Text: "partial"},
		{Type: core.EventError, Message: "model broke"},
	}
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("core error status = %d, want 502", w.Code)
	}

	_, c, _, _, h = newServer()
	c.events = []core.Event{{Type: core.EventRunEnd, State: core.RunFailed, Message: "failed run"}}
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusBadGateway {
		t.Fatalf("failed run status = %d, want 502", w.Code)
	}

	st, _, _, _, h = newServer()
	st.appendRoleErr["assistant"] = errors.New("assistant append failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":false}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("append assistant error status = %d, want 500", w.Code)
	}
}

type nonFlushingWriter struct {
	header http.Header
	body   strings.Builder
	status int
}

func (w *nonFlushingWriter) Header() http.Header { return w.header }
func (w *nonFlushingWriter) WriteHeader(status int) {
	w.status = status
}
func (w *nonFlushingWriter) Write(p []byte) (int, error) { return w.body.Write(p) }

func TestStreamChatTurn(t *testing.T) {
	dir := t.TempDir()
	newServer := func() (*fakeChatStore, *fakeChatCore, *fakeChatMemory, *Server, http.Handler) {
		st := newFakeChatStore()
		st.byID["s1"] = store.Session{ID: "s1", Path: dir}
		st.turnsBySession["s1"] = []store.Turn{{Seq: 1, Role: "user", Content: "prev"}}
		st.summary = store.Summary{Content: "sum"}
		c := &fakeChatCore{events: []core.Event{
			{Type: core.EventTextDelta, Text: "hi"},
			{Type: core.EventMemoryProposed, Payload: json.RawMessage(`{"Content":"cand","SourceTurn":"t7"}`)},
			{Type: core.EventMemoryProposed, Payload: json.RawMessage(`{`)},
			{Type: core.EventRunEnd, State: core.RunDone},
		}}
		mem := &fakeChatMemory{items: []core.Item{{ID: "m1", Content: "remembered"}}}
		s := newChatTestServer(st, c, mem)
		return st, c, mem, s, s.routes()
	}

	st, c, _, _, h := newServer()
	w := doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stream status = %d, body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		"event: delta",
		`"content":"hi"`,
		"event: memory",
		`"id":"t7"`,
		"event: turn_end",
		"event: done",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("stream missing %q:\n%s", want, body)
		}
	}
	if got := w.Header().Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content-type = %q", got)
	}
	if len(st.turnsBySession["s1"]) != 3 || st.turnsBySession["s1"][2].Content != "hi" {
		t.Fatalf("assistant turn not stored: %+v", st.turnsBySession["s1"])
	}
	if c.input.Summary != "sum" || len(c.input.Memories) != 1 || c.input.ProjectPath != dir || len(c.input.History) != 1 {
		t.Fatalf("unexpected core input: %+v", c.input)
	}
	if got := st.turnMemories["turn-user"]; len(got) != 1 || got[0] != "m1" {
		t.Fatalf("turn memories = %+v, want [m1]", st.turnMemories)
	}

	// Explicit stream=true with core failure events.
	st, c, _, _, h = newServer()
	c.events = []core.Event{
		{Type: core.EventError, Message: "model error"},
		{Type: core.EventRunEnd, State: core.RunFailed, Message: "failed run"},
	}
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello","stream":true}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("stream error status = %d", w.Code)
	}
	body = w.Body.String()
	if !strings.Contains(body, "event: error") || !strings.Contains(body, `"message":"model error"`) || !strings.Contains(body, "event: done") {
		t.Fatalf("unexpected error stream:\n%s", body)
	}
	if len(st.turnsBySession["s1"]) != 2 {
		t.Fatalf("failed run should not append assistant turn: %+v", st.turnsBySession["s1"])
	}

	// Context assembly failures inside the stream become SSE errors.
	st, _, _, _, h = newServer()
	st.contextErr = errors.New("ctx failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello"}`, nil)
	if !strings.Contains(w.Body.String(), "event: error") || !strings.Contains(w.Body.String(), "ctx failed") {
		t.Fatalf("context error stream:\n%s", w.Body.String())
	}

	st, _, _, _, h = newServer()
	st.summaryErr = errors.New("summary failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello"}`, nil)
	if !strings.Contains(w.Body.String(), "summary failed") {
		t.Fatalf("summary error stream:\n%s", w.Body.String())
	}

	_, _, mem, _, h := newServer()
	mem.err = errors.New("recall failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello"}`, nil)
	if !strings.Contains(w.Body.String(), "recall failed") {
		t.Fatalf("recall error stream:\n%s", w.Body.String())
	}

	_, c, _, _, h = newServer()
	c.err = errors.New("run failed to start")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello"}`, nil)
	if !strings.Contains(w.Body.String(), "run failed to start") {
		t.Fatalf("run error stream:\n%s", w.Body.String())
	}

	st, _, _, _, h = newServer()
	st.appendRoleErr["assistant"] = errors.New("assistant append failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/sessions/s1/turns", `{"content":"hello"}`, nil)
	if !strings.Contains(w.Body.String(), "assistant append failed") {
		t.Fatalf("append error stream:\n%s", w.Body.String())
	}

	// A writer without http.Flusher fails before streaming starts.
	_, _, _, s, _ := newServer()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/sessions/s1/turns", strings.NewReader(`{"content":"hello"}`))
	req.SetPathValue("id", "s1")
	nw := &nonFlushingWriter{header: http.Header{}}
	s.createChatTurn(nw, req, "s1")
	if nw.status != http.StatusInternalServerError {
		t.Fatalf("non-flusher status = %d, want 500", nw.status)
	}
}

func TestChatCLIProfilesAndSwitch(t *testing.T) {
	st := newFakeChatStore()
	st.byID["s1"] = store.Session{ID: "s1", CLIProfile: "qodercn"}
	s := newChatTestServer(st, nil, nil)
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/chat/cli-profiles", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("profiles status = %d", w.Code)
	}
	var profiles struct {
		Profiles []cliProfile `json:"profiles"`
		Current  string       `json:"current"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &profiles); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(profiles.Profiles) != 1 || profiles.Profiles[0].ID != "qodercn" || profiles.Current != "qodercn" {
		t.Fatalf("unexpected profiles: %+v", profiles)
	}

	w = httptest.NewRecorder()
	s.handleChatCLIProfiles(w, httptest.NewRequest(http.MethodPost, "/api/chat/cli-profiles", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("profiles POST status = %d, want 405", w.Code)
	}

	w = httptest.NewRecorder()
	s.handleChatSwitchCLI(w, httptest.NewRequest(http.MethodGet, "/api/chat/switch-cli", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("switch GET status = %d, want 405", w.Code)
	}

	for _, body := range []string{
		`{`,
		`{"session_id":"s1"}`,
		`{"session_id":"s1","cli_profile":"bogus"}`,
	} {
		w = doChatRequest(h, http.MethodPost, "/api/chat/switch-cli", body, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("switch %s status = %d, want 400", body, w.Code)
		}
	}

	w = doChatRequest(h, http.MethodPost, "/api/chat/switch-cli", `{"session_id":"s1","cli_profile":"qodercn"}`, func(r *http.Request) {
		r.Header.Set("Origin", "http://evil.example")
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin switch status = %d, want 403", w.Code)
	}

	w = doChatRequest(h, http.MethodPost, "/api/chat/switch-cli", `{"session_id":"missing","cli_profile":"qodercn"}`, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("switch missing status = %d, want 404", w.Code)
	}

	st.updateChatErr = errors.New("update failed")
	w = doChatRequest(h, http.MethodPost, "/api/chat/switch-cli", `{"session_id":"s1","cli_profile":"qodercn"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("switch error status = %d, want 500", w.Code)
	}
	st.updateChatErr = nil

	w = doChatRequest(h, http.MethodPost, "/api/chat/switch-cli", `{"session_id":"s1","cli_profile":"qodercn"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("switch status = %d, body=%s", w.Code, w.Body.String())
	}
	if st.byID["s1"].CLIProfile != "qodercn" {
		t.Fatalf("cli profile not updated: %+v", st.byID["s1"])
	}
}

func TestResolveDirectoryAndListDirectory(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.Mkdir(filepath.Join(home, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got, err := resolveDirectory("~"); err != nil || got != filepath.Clean(home) {
		t.Fatalf("resolve ~ = %q, %v", got, err)
	}
	if got, err := resolveDirectory("~/sub"); err != nil || got != filepath.Join(home, "sub") {
		t.Fatalf("resolve ~/sub = %q, %v", got, err)
	}
	if got, err := resolveDirectory(dir); err != nil || got != dir {
		t.Fatalf("resolve dir = %q, %v", got, err)
	}
	if _, err := resolveDirectory(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error for missing dir")
	}
	if _, err := resolveDirectory(file); err == nil {
		t.Fatal("expected error for non-directory")
	}

	// Prepare a listing with hidden entries, a directory, and a file.
	if err := os.Mkdir(filepath.Join(dir, "zeta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "Alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".hidden"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewServer(newTestConfig("http://127.0.0.1:1"))
	h := s.routes()

	w := doChatRequest(h, http.MethodGet, "/api/chat/directories?path="+dir, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("list dir status = %d, body=%s", w.Code, w.Body.String())
	}
	var out struct {
		Path    string     `json:"path"`
		Entries []dirEntry `json:"entries"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Path != dir || len(out.Entries) != 3 {
		t.Fatalf("unexpected listing: %+v", out)
	}
	if !out.Entries[0].IsDir || out.Entries[0].Name != "Alpha" || !out.Entries[1].IsDir || out.Entries[1].Name != "zeta" || out.Entries[2].IsDir {
		t.Fatalf("unexpected entry order: %+v", out.Entries)
	}

	// Default path is the home directory.
	w = doChatRequest(h, http.MethodGet, "/api/chat/directories", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("default dir status = %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Path != filepath.Clean(home) || len(out.Entries) != 1 || out.Entries[0].Name != "sub" {
		t.Fatalf("unexpected default listing: %+v", out)
	}

	w = doChatRequest(h, http.MethodGet, "/api/chat/directories?path="+filepath.Join(dir, "missing"), "", nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing dir status = %d, want 400", w.Code)
	}
}

func TestBuildChatCoreAndSessionLastActive(t *testing.T) {
	s := NewServer(newTestConfig(""))
	if c := s.BuildChatCore(); c != nil {
		t.Fatal("expected nil core without providers")
	}

	cfg := newTestConfig("http://127.0.0.1:1")
	s = NewServer(cfg)
	if c := s.BuildChatCore(); c != nil {
		t.Fatal("expected nil core without default model")
	}

	cfg.DefaultModel = "test-model"
	cfg.Providers[0].Models = []string{"test-model"}
	s = NewServer(cfg)
	if c := s.BuildChatCore(); c == nil {
		t.Fatal("expected core with configured provider and default model")
	}

	cfg.DefaultModel = "missing-model"
	s = NewServer(cfg)
	if c := s.BuildChatCore(); c != nil {
		t.Fatal("expected nil core for unresolved model")
	}

	now := time.Now()
	if got := sessionLastActive(store.Session{CreatedAt: now}); !got.Equal(now) {
		t.Fatalf("sessionLastActive fallback = %v", got)
	}
	later := now.Add(time.Hour)
	if got := sessionLastActive(store.Session{CreatedAt: now, LastActiveAt: &later}); !got.Equal(later) {
		t.Fatalf("sessionLastActive = %v", got)
	}

	// SetChatDeps wires all dependencies.
	st := newFakeChatStore()
	c := &fakeChatCore{}
	mem := &fakeChatMemory{}
	s.SetChatDeps(st, c, mem)
	if s.store != st || s.core != c || s.memory != mem {
		t.Fatal("SetChatDeps did not assign dependencies")
	}
}
