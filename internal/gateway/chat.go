package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
)

// chatSession is the JSON shape for session list/detail responses.
type chatSession struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	CLIProfile   string    `json:"cli_profile,omitempty"`
	Model        string    `json:"model,omitempty"`
	Path         string    `json:"path,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	LastActiveAt time.Time `json:"last_active_at"`
	TurnCount    int       `json:"turn_count"`
	Archived     bool      `json:"archived"`
}

// chatTurn is the JSON shape for a single turn.
type chatTurn struct {
	ID        string    `json:"id"`
	Seq       int       `json:"seq"`
	Role      string    `json:"role"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
	Memories  []string  `json:"memories,omitempty"`
}

// createSessionRequest is the JSON body for POST /api/chat/sessions.
type createSessionRequest struct {
	Title      string `json:"title,omitempty"`
	CLIProfile string `json:"cli_profile,omitempty"`
	Model      string `json:"model,omitempty"`
	Path       string `json:"path,omitempty"`
}

// turnRequest is the JSON body for POST /api/chat/sessions/:id/turns.
type turnRequest struct {
	Content string `json:"content"`
	Stream  *bool  `json:"stream,omitempty"` // default true
}

// switchCLIRequest is the JSON body for POST /api/chat/switch-cli.
type switchCLIRequest struct {
	SessionID  string `json:"session_id"`
	CLIProfile string `json:"cli_profile"`
}

// updateSessionRequest is the JSON body for PATCH /api/chat/sessions/{id}.
type updateSessionRequest struct {
	Path string `json:"path"`
}

// dirEntry is one item in a directory listing.
type dirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
}

// cliProfile describes one available CLI integration.
type cliProfile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Available  bool   `json:"available"`
	ConfigPath string `json:"config_path,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// handleChatSessions lists sessions with pagination and filtering.
func (s *Server) handleChatSessions(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "chat storage not configured")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.listChatSessions(w, r)
	case http.MethodPost:
		s.createChatSession(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// listChatSessions returns paginated session list.
func (s *Server) listChatSessions(w http.ResponseWriter, r *http.Request) {
	limit := parseIntParam(r, "limit", 50)
	if limit > 200 {
		limit = 200
	}
	offset := parseIntParam(r, "offset", 0)
	archived := r.URL.Query().Get("archived") == "true"

	ctx := r.Context()
	sessions, err := s.store.Sessions(ctx, limit+offset)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Filter by archived status.
	filtered := make([]store.SessionSummary, 0, len(sessions))
	for _, sess := range sessions {
		if sess.Archived == archived {
			filtered = append(filtered, sess)
		}
	}

	// Apply offset and limit.
	start := offset
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	page := filtered[start:end]

	result := make([]chatSession, 0, len(page))
	for _, sess := range page {
		result = append(result, chatSession{
			ID:           sess.ID,
			Title:        sess.Title,
			CLIProfile:   sess.CLIProfile,
			Model:        sess.Model,
			Path:         sess.Path,
			CreatedAt:    sess.CreatedAt,
			LastActiveAt: sess.LastActiveAt,
			TurnCount:    sess.Turns,
			Archived:     sess.Archived,
		})
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"sessions": result,
		"total":    len(filtered),
		"limit":    limit,
		"offset":   offset,
	})
}

// createChatSession creates a new session.
func (s *Server) createChatSession(w http.ResponseWriter, r *http.Request) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req createSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	path := strings.TrimSpace(req.Path)
	if path != "" {
		resolved, err := resolveDirectory(path)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		path = resolved
	}
	if req.CLIProfile != "" && !isKnownCLIProfile(req.CLIProfile) {
		writeAPIError(w, http.StatusBadRequest, "unknown cli_profile")
		return
	}

	ctx := r.Context()
	sess, err := s.store.CreateSession(ctx, req.Title, path)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Update CLI profile and model if provided.
	if req.CLIProfile != "" || req.Model != "" {
		_, err = s.store.UpdateSessionChat(ctx, sess.ID, req.CLIProfile, req.Model)
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
		sess.CLIProfile = req.CLIProfile
		sess.Model = req.Model
	}

	writeAPIJSON(w, http.StatusCreated, chatSession{
		ID:           sess.ID,
		Title:        sess.Title,
		CLIProfile:   sess.CLIProfile,
		Model:        sess.Model,
		Path:         sess.Path,
		CreatedAt:    sess.CreatedAt,
		LastActiveAt: sessionLastActive(sess),
	})
}

// handleChatSession handles GET/DELETE for a specific session.
func (s *Server) handleChatSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "missing session id")
		return
	}
	if s.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "chat storage not configured")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.getChatSession(w, r, id)
	case http.MethodDelete:
		if !requireSameOrigin(w, r) {
			return
		}
		s.deleteChatSession(w, r, id)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// getChatSession returns session details.
func (s *Server) getChatSession(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	sess, err := s.store.Session(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "session not found")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeAPIJSON(w, http.StatusOK, chatSession{
		ID:           sess.ID,
		Title:        sess.Title,
		CLIProfile:   sess.CLIProfile,
		Model:        sess.Model,
		Path:         sess.Path,
		CreatedAt:    sess.CreatedAt,
		LastActiveAt: sessionLastActive(sess),
		Archived:     sess.Archived,
	})
}

// deleteChatSession deletes a session.
func (s *Server) deleteChatSession(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	if err := s.store.DeleteSession(ctx, id); err != nil {
		if errors.Is(err, store.ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "session not found")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"id":      id,
	})
}

// handleChatTurns handles GET/POST for session turns.
func (s *Server) handleChatTurns(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "missing session id")
		return
	}
	if s.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "chat storage not configured")
		return
	}

	switch r.Method {
	case http.MethodGet:
		s.listChatTurns(w, r, id)
	case http.MethodPost:
		s.createChatTurn(w, r, id)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// listChatTurns returns paginated turn history.
func (s *Server) listChatTurns(w http.ResponseWriter, r *http.Request, id string) {
	limit := parseIntParam(r, "limit", 100)
	if limit > 500 {
		limit = 500
	}
	beforeSeq := parseIntParam(r, "before_seq", 0)

	ctx := r.Context()
	turns, err := s.store.Turns(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "session not found")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Apply before_seq filter.
	if beforeSeq > 0 {
		filtered := make([]store.Turn, 0, len(turns))
		for _, t := range turns {
			if t.Seq < beforeSeq {
				filtered = append(filtered, t)
			}
		}
		turns = filtered
	}

	// Apply limit from the end.
	if len(turns) > limit {
		turns = turns[len(turns)-limit:]
	}

	result := make([]chatTurn, 0, len(turns))
	for _, t := range turns {
		memories := append(make([]string, 0, len(t.Memories)), t.Memories...)
		result = append(result, chatTurn{
			ID:        t.ID,
			Seq:       t.Seq,
			Role:      t.Role,
			Content:   t.Content,
			CreatedAt: t.CreatedAt,
			Memories:  memories,
		})
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"turns":    result,
		"has_more": beforeSeq > 0,
	})
}

// createChatTurn sends a message and gets a response, optionally streaming via SSE.
func (s *Server) createChatTurn(w http.ResponseWriter, r *http.Request, id string) {
	if !requireSameOrigin(w, r) {
		return
	}
	var req turnRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Content == "" {
		writeAPIError(w, http.StatusBadRequest, "content is required")
		return
	}

	stream := true
	if req.Stream != nil {
		stream = *req.Stream
	}

	ctx := r.Context()

	// Verify session exists.
	sess, err := s.store.Session(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "session not found")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Append user turn.
	userTurn, err := s.store.AppendTurn(ctx, id, "user", req.Content, false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	useAgent := s.chatUsesAgent(sess)
	if !useAgent && s.core == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "chat core not configured")
		return
	}

	if useAgent {
		if stream {
			s.streamAgentChatTurn(w, r, sess, userTurn)
		} else {
			s.syncAgentChatTurn(w, r, sess, userTurn)
		}
		return
	}

	if stream {
		s.streamChatTurn(w, r, sess, userTurn)
	} else {
		s.syncChatTurn(w, r, sess, userTurn)
	}
}

// withoutTurn drops one row from a history window. The current user turn is
// stored before the model runs but delivered through Input.Text, never twice.
func withoutTurn(turns []store.Turn, id string) []store.Turn {
	out := make([]store.Turn, 0, len(turns))
	for _, turn := range turns {
		if turn.ID == id {
			continue
		}
		out = append(out, turn)
	}
	return out
}

// recordTurnMemories stores which memories this turn's prompt carried. It is
// best effort: a missed write only shortens the L0 attribution denominator,
// it must not fail a reply the user already asked for.
func (s *Server) recordTurnMemories(ctx context.Context, turnID string, memories []core.Item) {
	ids := make([]string, 0, len(memories))
	for _, item := range memories {
		if item.ID != "" {
			ids = append(ids, item.ID)
		}
	}
	_ = s.store.SetTurnMemories(context.WithoutCancel(ctx), turnID, ids)
}

// streamChatTurn streams the assistant response via SSE.
func (s *Server) streamChatTurn(w http.ResponseWriter, r *http.Request, sess store.Session, userTurn store.Turn) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAPIError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	if s.debugObs != nil {
		ctx = llm.WithObserver(ctx, s.debugObs)
	}

	// Assemble context. The user turn was appended before this handler ran;
	// it travels as Input.Text, so replaying it here would send it twice.
	turns, err := s.store.ContextTurns(ctx, sess.ID, 20)
	if err != nil {
		s.writeSSEError(w, flusher, err)
		return
	}
	turns = withoutTurn(turns, userTurn.ID)

	summary, _, err := s.store.LockedSummary(ctx, sess.ID)
	if err != nil {
		s.writeSSEError(w, flusher, err)
		return
	}

	messages := make([]core.Message, 0, len(turns))
	for _, t := range turns {
		messages = append(messages, core.Message{
			Role:    t.Role,
			Content: t.Content,
		})
	}

	// Recall memories and knowledge-base snippets together; snippets are
	// optional background and share the prompt budget with memories.
	bg, err := s.recallChatBackground(ctx, userTurn.Content, "gateway_chat")
	if err != nil {
		s.writeSSEError(w, flusher, err)
		return
	}
	if s.memory != nil {
		s.recordTurnMemories(ctx, userTurn.ID, bg.memories)
		s.logInjected(ctx, sess, userTurn, userTurn.Content, bg.memories)
	}

	input := core.Input{
		Executor:    llm.ExecutorChatWeb,
		TurnID:      userTurn.ID,
		SessionID:   sess.ID,
		ProjectPath: sess.Path,
		Text:        userTurn.Content,
		History:     messages,
		Summary:     summary.Content,
		Memories:    bg.memories,
		Docs:        bg.docs,
	}

	// Run core and stream events.
	events, err := s.core.Run(ctx, input)
	if err != nil {
		s.writeSSEError(w, flusher, err)
		return
	}

	var assistantContent strings.Builder
	for ev := range events {
		switch ev.Type {
		case core.EventTextDelta:
			assistantContent.WriteString(ev.Text)
			s.writeSSEEvent(w, flusher, "delta", map[string]any{
				"content": ev.Text,
			})
		case core.EventMemoryProposed:
			var cand core.Candidate
			if err := json.Unmarshal(ev.Payload, &cand); err == nil {
				s.writeSSEEvent(w, flusher, "memory", map[string]any{
					"id":      cand.SourceTurn,
					"content": cand.Content,
				})
			}
		case core.EventRunEnd:
			if ev.State == core.RunDone {
				assistantTurn, err := s.store.AppendTurn(ctx, sess.ID, "assistant", assistantContent.String(), false)
				if err != nil {
					s.writeSSEError(w, flusher, err)
					return
				}
				s.writeSSEEvent(w, flusher, "turn_end", map[string]any{
					"turn_id": assistantTurn.ID,
					"seq":     assistantTurn.Seq,
				})
				s.attributeReply(ctx, sess, userTurn, assistantContent.String())
				s.scheduleExtraction(sess, userTurn, assistantContent.String())
			} else {
				s.writeSSEEvent(w, flusher, "error", map[string]any{
					"message": ev.Message,
				})
			}
		case core.EventError:
			s.writeSSEEvent(w, flusher, "error", map[string]any{
				"message": ev.Message,
			})
		}
	}

	s.writeSSEEvent(w, flusher, "done", map[string]any{})
}

// syncChatTurn returns the full assistant response without streaming.
func (s *Server) syncChatTurn(w http.ResponseWriter, r *http.Request, sess store.Session, userTurn store.Turn) {
	ctx := r.Context()
	if s.debugObs != nil {
		ctx = llm.WithObserver(ctx, s.debugObs)
	}

	// Assemble context. The user turn was appended before this handler ran;
	// it travels as Input.Text, so replaying it here would send it twice.
	turns, err := s.store.ContextTurns(ctx, sess.ID, 20)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	turns = withoutTurn(turns, userTurn.ID)

	summary, _, err := s.store.LockedSummary(ctx, sess.ID)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	messages := make([]core.Message, 0, len(turns))
	for _, t := range turns {
		messages = append(messages, core.Message{
			Role:    t.Role,
			Content: t.Content,
		})
	}

	// Recall memories and knowledge-base snippets together; snippets are
	// optional background and share the prompt budget with memories.
	bg, err := s.recallChatBackground(ctx, userTurn.Content, "gateway_chat")
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.memory != nil {
		s.recordTurnMemories(ctx, userTurn.ID, bg.memories)
		s.logInjected(ctx, sess, userTurn, userTurn.Content, bg.memories)
	}

	input := core.Input{
		Executor:    llm.ExecutorChatWeb,
		TurnID:      userTurn.ID,
		SessionID:   sess.ID,
		ProjectPath: sess.Path,
		Text:        userTurn.Content,
		History:     messages,
		Summary:     summary.Content,
		Memories:    bg.memories,
		Docs:        bg.docs,
	}

	// Run core and collect events.
	events, err := s.core.Run(ctx, input)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var assistantContent strings.Builder
	var runFailed string
	for ev := range events {
		switch ev.Type {
		case core.EventTextDelta:
			assistantContent.WriteString(ev.Text)
		case core.EventRunEnd:
			if ev.State != core.RunDone {
				runFailed = ev.Message
			}
		case core.EventError:
			runFailed = ev.Message
		}
	}

	if runFailed != "" {
		writeAPIError(w, http.StatusBadGateway, runFailed)
		return
	}

	// Append assistant turn.
	assistantTurn, err := s.store.AppendTurn(ctx, sess.ID, "assistant", assistantContent.String(), false)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.attributeReply(ctx, sess, userTurn, assistantTurn.Content)
	s.scheduleExtraction(sess, userTurn, assistantTurn.Content)

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"turn": chatTurn{
			ID:        assistantTurn.ID,
			Seq:       assistantTurn.Seq,
			Role:      assistantTurn.Role,
			Content:   assistantTurn.Content,
			CreatedAt: assistantTurn.CreatedAt,
		},
	})
}

// writeSSEEvent writes one SSE event.
func (s *Server) writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, event string, data any) {
	jsonData, _ := json.Marshal(data)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, jsonData)
	flusher.Flush()
}

// writeSSEError writes an error event and closes the stream.
func (s *Server) writeSSEError(w http.ResponseWriter, flusher http.Flusher, err error) {
	s.writeSSEEvent(w, flusher, "error", map[string]any{
		"message": err.Error(),
	})
}

// handleChatCLIProfiles lists available CLI profiles.
func (s *Server) handleChatCLIProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// For now, only qodercn is available.
	profiles := []cliProfile{
		{
			ID:         "qodercn",
			Name:       "Qoder CN",
			Available:  true,
			ConfigPath: "~/.qoder-cn/settings.json",
		},
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"profiles": profiles,
		"current":  "qodercn",
	})
}

// isKnownCLIProfile reports whether id is a supported CLI integration.
func isKnownCLIProfile(id string) bool {
	return id == "qodercn"
}

// handleChatSwitchCLI switches the CLI profile for a session.
func (s *Server) handleChatSwitchCLI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}

	var req switchCLIRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.SessionID == "" || req.CLIProfile == "" {
		writeAPIError(w, http.StatusBadRequest, "session_id and cli_profile are required")
		return
	}
	if !isKnownCLIProfile(req.CLIProfile) {
		writeAPIError(w, http.StatusBadRequest, "unknown cli_profile")
		return
	}

	ctx := r.Context()
	_, err := s.store.UpdateSessionChat(ctx, req.SessionID, req.CLIProfile, "")
	if err != nil {
		if errors.Is(err, store.ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "session not found")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"session_id":  req.SessionID,
		"cli_profile": req.CLIProfile,
	})
}

// updateChatSession updates a session's fields (currently only path).
func (s *Server) updateChatSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeAPIError(w, http.StatusBadRequest, "missing session id")
		return
	}
	if s.store == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "chat storage not configured")
		return
	}
	if r.Method != http.MethodPatch {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireSameOrigin(w, r) {
		return
	}

	var req updateSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	path := strings.TrimSpace(req.Path)
	if path != "" {
		resolved, err := resolveDirectory(path)
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, err.Error())
			return
		}
		path = resolved
	}

	ctx := r.Context()
	sess, err := s.store.UpdateSessionPath(ctx, id, path)
	if err != nil {
		if errors.Is(err, store.ErrSessionNotFound) {
			writeAPIError(w, http.StatusNotFound, "session not found")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

	turnCount := 0
	if turns, err := s.store.Turns(ctx, id); err == nil {
		turnCount = len(turns)
	}

	writeAPIJSON(w, http.StatusOK, chatSession{
		ID:           sess.ID,
		Title:        sess.Title,
		CLIProfile:   sess.CLIProfile,
		Model:        sess.Model,
		Path:         sess.Path,
		CreatedAt:    sess.CreatedAt,
		LastActiveAt: sessionLastActive(sess),
		TurnCount:    turnCount,
		Archived:     sess.Archived,
	})
}

// parseIntParam parses an integer query parameter with a default.
func parseIntParam(r *http.Request, key string, def int) int {
	val := r.URL.Query().Get(key)
	if val == "" {
		return def
	}
	var n int
	if _, err := fmt.Sscanf(val, "%d", &n); err != nil {
		return def
	}
	return n
}

// sessionLastActive returns the last active time of a session, falling back to
// the creation time when the pointer is nil.
func sessionLastActive(sess store.Session) time.Time {
	if sess.LastActiveAt != nil {
		return *sess.LastActiveAt
	}
	return sess.CreatedAt
}

// resolveDirectory validates that path names an existing directory and returns
// its cleaned absolute form. Errors are safe to show to the user.
func resolveDirectory(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", errors.New("目录不存在或无法访问")
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, path[2:])
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("目录不存在或无法访问")
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", errors.New("目录不存在或无法访问")
	}
	if !info.IsDir() {
		return "", errors.New("路径不是目录")
	}
	return filepath.Clean(abs), nil
}

// listDirectory lists the contents of a directory path.
func (s *Server) listDirectory(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			writeAPIError(w, http.StatusBadRequest, "无法读取目录")
			return
		}
		path = home
	}

	resolved, err := resolveDirectory(path)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, err.Error())
		return
	}

	entries, err := os.ReadDir(resolved)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "无法读取目录")
		return
	}

	result := make([]dirEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		result = append(result, dirEntry{
			Name:  name,
			Path:  filepath.Join(resolved, name),
			IsDir: entry.IsDir(),
		})
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].IsDir != result[j].IsDir {
			return result[i].IsDir
		}
		return strings.ToLower(result[i].Name) < strings.ToLower(result[j].Name)
	})

	writeAPIJSON(w, http.StatusOK, map[string]any{
		"path":    resolved,
		"entries": result,
	})
}
