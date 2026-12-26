package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eomecon/silphium/internal/core"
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
	ID         string    `json:"id"`
	Seq        int       `json:"seq"`
	Role       string    `json:"role"`
	Content    string    `json:"content"`
	CreatedAt  time.Time `json:"created_at"`
	Memories   []string  `json:"memories,omitempty"`
}

// createSessionRequest is the JSON body for POST /api/chat/sessions.
type createSessionRequest struct {
	Title      string `json:"title,omitempty"`
	CLIProfile string `json:"cli_profile,omitempty"`
	Model      string `json:"model,omitempty"`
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
	var req createSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	ctx := r.Context()
	sess, err := s.store.CreateSession(ctx, req.Title)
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
		memories := make([]string, 0, len(t.Memories))
		for _, m := range t.Memories {
			memories = append(memories, m)
		}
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

	if s.core == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "chat core not configured")
		return
	}

	if stream {
		s.streamChatTurn(w, r, sess, userTurn)
	} else {
		s.syncChatTurn(w, r, sess, userTurn)
	}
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

	// Assemble context.
	turns, err := s.store.ContextTurns(ctx, sess.ID, 20)
	if err != nil {
		s.writeSSEError(w, flusher, err)
		return
	}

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

	// Recall memories.
	var memories []core.Item
	if s.memory != nil {
		memories, err = s.memory.Recall(ctx, core.Query{
			Text:  userTurn.Content,
			Limit: 5,
		})
		if err != nil {
			s.writeSSEError(w, flusher, err)
			return
		}
	}

	input := core.Input{
		SessionID: sess.ID,
		Text:      userTurn.Content,
		History:   messages,
		Summary:   summary.Content,
		Memories:  memories,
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

	// Assemble context.
	turns, err := s.store.ContextTurns(ctx, sess.ID, 20)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}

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

	// Recall memories.
	var memories []core.Item
	if s.memory != nil {
		memories, err = s.memory.Recall(ctx, core.Query{
			Text:  userTurn.Content,
			Limit: 5,
		})
		if err != nil {
			writeAPIError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	input := core.Input{
		SessionID: sess.ID,
		Text:      userTurn.Content,
		History:   messages,
		Summary:   summary.Content,
		Memories:  memories,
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
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, jsonData)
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

// handleChatSwitchCLI switches the CLI profile for a session.
func (s *Server) handleChatSwitchCLI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
