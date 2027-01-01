package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/sdlc"
	"github.com/eomecon/silphium/internal/service"
	"github.com/eomecon/silphium/internal/store"
)

const (
	chatAgentPermissionMode = "bypass_permissions"
	chatAgentThinking       = "adaptive"
	chatAgentPromptLimit    = 256 * 1024
	chatAgentResponseLimit  = 128 * 1024
	chatAgentToolUILimit    = 4000
)

type chatAgentRun struct {
	prompt        string
	model         string
	cwd           string
	messagesCount int
	scope         string
	actor         driver.Actor
	skills        []driver.Skill
	mcp           []driver.MCP
}

type chatAgentToolCall struct {
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Input map[string]any `json:"input,omitempty"`
}

type chatAgentOutcome struct {
	run               chatAgentRun
	text              string
	status            driver.RunStatus
	err               string
	toolCalls         []chatAgentToolCall
	events            []debugEvent
	usage             map[string]any
	reasoningRedacted bool
	startedAt         time.Time
	firstTextAt       time.Time
	finishedAt        time.Time
}

type debugCallRecorder interface {
	RecordDebugCall(ctx context.Context, call store.DebugCall) error
}

func (s *Server) chatUsesAgent(sess store.Session) bool {
	if s.agent == nil {
		return false
	}
	profile := strings.TrimSpace(sess.CLIProfile)
	return profile == "" || profile == "qodercn"
}

func (s *Server) prepareChatAgentRun(ctx context.Context, sess store.Session, userTurn store.Turn) (chatAgentRun, error) {
	turns, err := s.store.ContextTurns(ctx, sess.ID, 20)
	if err != nil {
		return chatAgentRun{}, err
	}
	turns = withoutTurn(turns, userTurn.ID)

	summary, _, err := s.store.LockedSummary(ctx, sess.ID)
	if err != nil {
		return chatAgentRun{}, err
	}

	messages := make([]core.Message, 0, len(turns))
	for _, t := range turns {
		messages = append(messages, core.Message{Role: t.Role, Content: t.Content})
	}

	// Recall memories and knowledge-base snippets together; snippets are
	// optional background and share the prompt budget with memories.
	bg, err := s.recallChatBackground(ctx, userTurn.Content, "gateway_agent")
	if err != nil {
		return chatAgentRun{}, err
	}
	if s.memory != nil {
		s.recordTurnMemories(ctx, userTurn.ID, bg.memories)
		s.logInjected(ctx, sess, userTurn, userTurn.Content, bg.memories)
	}
	skills, mcp, err := s.chatAgentTools(ctx)
	if err != nil {
		return chatAgentRun{}, err
	}

	prompt := core.RenderAgentPrompt(core.Input{
		Executor:    llm.ExecutorQoderCN,
		TurnID:      userTurn.ID,
		SessionID:   sess.ID,
		ProjectPath: sess.Path,
		Text:        userTurn.Content,
		History:     messages,
		Summary:     summary.Content,
		Memories:    bg.memories,
		Docs:        bg.docs,
	})

	model := strings.TrimSpace(sess.Model)
	if model == "" {
		model = service.GatewayVirtualModel
	}

	cwd := ""
	if path := strings.TrimSpace(sess.Path); path != "" {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			cwd = filepath.Clean(path)
		}
	}
	if cwd == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cwd = home
		}
	}

	return chatAgentRun{
		prompt:        prompt,
		model:         model,
		cwd:           cwd,
		messagesCount: len(messages) + 1,
		scope:         "chat-" + sess.ID,
		actor:         driver.Actor{SessionID: sess.ID, TurnID: userTurn.ID},
		skills:        skills,
		mcp:           mcp,
	}, nil
}

// chatToolStore is the SDLC skill/MCP surface Web chat shares with agents.
// Optional: a store that does not implement it runs chat without tools.
type chatToolStore interface {
	MCPServers(ctx context.Context) ([]sdlc.MCPServer, error)
	SDLCSkill(ctx context.Context, key string) (sdlc.Skill, error)
}

// chatAgentTools returns the enabled MCP servers plus the built-in
// silphium-kb, silphium-repo and silphium-db skills when they are installed. Web chat uses the same tools as SDLC bots so KB
// governance does not depend on which front end started the turn.
func (s *Server) chatAgentTools(ctx context.Context) ([]driver.Skill, []driver.MCP, error) {
	src, ok := s.store.(chatToolStore)
	if !ok {
		return nil, nil, nil
	}
	var skills []driver.Skill
	for _, key := range []string{driver.SilphiumKBSkillKey, driver.SilphiumRepoSkillKey, driver.SilphiumDBSkillKey} {
		sk, err := src.SDLCSkill(ctx, key)
		switch {
		case err == nil:
			if dir := strings.TrimSpace(sk.Path); dir != "" {
				skills = append(skills, driver.Skill{Key: sk.Key, Dir: dir})
			}
		case !errors.Is(err, store.ErrSDLCNotFound):
			return nil, nil, err
		}
	}
	rows, err := src.MCPServers(ctx)
	if err != nil {
		return nil, nil, err
	}
	mcp := make([]driver.MCP, 0, len(rows))
	for _, row := range rows {
		if !row.Enabled {
			continue
		}
		mcp = append(mcp, driver.MCP{
			Key: row.Key, Transport: row.Transport, Command: row.Command,
			Args: append([]string(nil), row.Args...), URL: row.URL,
			Env: row.Env, Headers: row.Headers,
		})
	}
	return skills, mcp, nil
}

func (s *Server) streamAgentChatTurn(w http.ResponseWriter, r *http.Request, sess store.Session, userTurn store.Turn) {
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
	run, err := s.prepareChatAgentRun(ctx, sess, userTurn)
	if err != nil {
		s.writeSSEError(w, flusher, err)
		return
	}

	emit := func(event string, payload map[string]any) {
		s.writeSSEEvent(w, flusher, event, payload)
	}
	outcome := s.executeChatAgent(ctx, sess, userTurn, run, emit)

	if outcome.status == driver.RunCompleted {
		assistantTurn, err := s.store.AppendTurn(ctx, sess.ID, "assistant", outcome.text, false)
		if err != nil {
			s.writeSSEError(w, flusher, err)
			return
		}
		s.writeSSEEvent(w, flusher, "turn_end", map[string]any{
			"turn_id": assistantTurn.ID,
			"seq":     assistantTurn.Seq,
		})
		s.attributeReply(ctx, sess, userTurn, outcome.text)
		s.scheduleExtraction(sess, userTurn, outcome.text)
	} else {
		message := outcome.err
		if message == "" {
			message = "Agent 运行失败"
		}
		s.writeSSEEvent(w, flusher, "error", map[string]any{"message": message})
	}

	s.writeSSEEvent(w, flusher, "done", map[string]any{})
}

func (s *Server) syncAgentChatTurn(w http.ResponseWriter, r *http.Request, sess store.Session, userTurn store.Turn) {
	ctx := r.Context()
	run, err := s.prepareChatAgentRun(ctx, sess, userTurn)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, err.Error())
		return
	}
	outcome := s.executeChatAgent(ctx, sess, userTurn, run, nil)
	if outcome.status != driver.RunCompleted {
		message := outcome.err
		if message == "" {
			message = "Agent 运行失败"
		}
		writeAPIError(w, http.StatusBadGateway, message)
		return
	}

	assistantTurn, err := s.store.AppendTurn(ctx, sess.ID, "assistant", outcome.text, false)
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

func (s *Server) executeChatAgent(
	ctx context.Context,
	sess store.Session,
	userTurn store.Turn,
	run chatAgentRun,
	emit func(event string, payload map[string]any),
) (out chatAgentOutcome) {
	out = chatAgentOutcome{run: run, startedAt: time.Now()}
	defer func() {
		out.finishedAt = time.Now()
		s.recordChatAgentDebug(out, sess, userTurn)
	}()

	events, err := s.agent.Run(ctx, driver.Request{
		Prompt:         run.prompt,
		Cwd:            run.cwd,
		Model:          run.model,
		Thinking:       chatAgentThinking,
		PermissionMode: chatAgentPermissionMode,
		Skills:         run.skills,
		MCP:            run.mcp,
		ConfigScope:    run.scope,
		Actor:          run.actor,
	})
	if err != nil {
		out.status = driver.RunFailed
		out.err = err.Error()
		return out
	}

	var assistantContent strings.Builder
	var resultText string
	var resultErr string
	var runError string
	var seq int
	toolNames := map[string]string{}
	addEvent := func(eventType string, payload map[string]any) {
		seq++
		out.events = append(out.events, debugEvent{
			Seq:       seq,
			Type:      eventType,
			Payload:   payload,
			CreatedAt: time.Now().UTC(),
		})
	}

	for ev := range events {
		switch ev.Type {
		case driver.EventThinking:
			out.reasoningRedacted = true
		case driver.EventTextDelta, driver.EventText:
			if ev.Text == "" {
				continue
			}
			if out.firstTextAt.IsZero() {
				out.firstTextAt = time.Now()
			}
			assistantContent.WriteString(ev.Text)
			addEvent("text", map[string]any{"text": ev.Text})
			if emit != nil {
				emit("delta", map[string]any{"content": ev.Text})
			}
		case driver.EventToolCall:
			id := ev.ToolUseID
			name := strings.TrimSpace(ev.ToolName)
			if id != "" {
				toolNames[id] = name
			}
			input := cloneAnyMap(ev.Input)
			if stripReasoningMap(input) {
				out.reasoningRedacted = true
			}
			out.toolCalls = append(out.toolCalls, chatAgentToolCall{ID: id, Name: name, Input: input})
			payload := map[string]any{"id": id, "name": name}
			if len(input) > 0 {
				payload["input"] = input
			}
			addEvent(string(driver.EventToolCall), payload)
			if emit != nil {
				emit("tool_call", payload)
			}
		case driver.EventToolResult:
			name := strings.TrimSpace(ev.ToolName)
			if name == "" {
				name = toolNames[ev.ToolUseID]
			}
			payload := map[string]any{
				"id":   ev.ToolUseID,
				"name": name,
			}
			if ev.Output != "" {
				payload["output"] = ev.Output
			}
			if ev.Error != "" {
				payload["error"] = ev.Error
			}
			addEvent(string(driver.EventToolResult), payload)
			if emit != nil {
				uiPayload := map[string]any{
					"id":     ev.ToolUseID,
					"name":   name,
					"output": truncateRunes(ev.Output, chatAgentToolUILimit),
				}
				if ev.Error != "" {
					uiPayload["error"] = ev.Error
				}
				emit("tool_result", uiPayload)
			}
		case driver.EventResult:
			if ev.Status != "" {
				out.status = ev.Status
			}
			if ev.Error != "" {
				resultErr = ev.Error
			}
			if len(ev.Usage) > 0 {
				out.usage = ev.Usage
			}
			if ev.Text != "" {
				resultText = ev.Text
			}
			payload := map[string]any{}
			if ev.Status != "" {
				payload["status"] = string(ev.Status)
			}
			if ev.Error != "" {
				payload["error"] = ev.Error
			}
			if len(ev.Usage) > 0 {
				payload["usage"] = ev.Usage
			}
			if len(payload) > 0 {
				addEvent(string(driver.EventResult), payload)
			}
		case driver.EventError:
			if runError == "" {
				runError = ev.Error
			}
			if ev.Error != "" {
				addEvent(string(driver.EventError), map[string]any{"error": ev.Error})
			}
		case driver.EventRunFinished:
			if ev.Status != "" {
				out.status = ev.Status
			}
			if ev.Error != "" && runError == "" {
				runError = ev.Error
			}
		}
	}

	if assistantContent.Len() == 0 && resultText != "" {
		if out.firstTextAt.IsZero() {
			out.firstTextAt = time.Now()
		}
		assistantContent.WriteString(resultText)
		addEvent("text", map[string]any{"text": resultText})
		if emit != nil {
			emit("delta", map[string]any{"content": resultText})
		}
	}

	runErr := runError
	if runErr == "" {
		runErr = resultErr
	}
	if out.status == "" {
		if runErr != "" {
			out.status = driver.RunFailed
		} else {
			out.status = driver.RunCompleted
		}
	}
	if runErr != "" && out.status == driver.RunCompleted {
		out.status = driver.RunFailed
	}
	out.text = assistantContent.String()
	if out.status != driver.RunCompleted {
		out.err = runErr
		if out.err == "" {
			out.err = "Agent 运行失败"
		}
	}
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Server) recordChatAgentDebug(outcome chatAgentOutcome, sess store.Session, userTurn store.Turn) {
	if s.debugStore == nil {
		return
	}
	recorder, ok := s.debugStore.(debugCallRecorder)
	if !ok {
		return
	}

	rawEvents, _ := json.Marshal(outcome.events)
	rawResponse := string(rawEvents)
	rawResponseTruncated := false
	if utf8.RuneCountInString(rawResponse) > chatAgentResponseLimit {
		rawResponse = truncateRunes(rawResponse, chatAgentResponseLimit)
		rawResponseTruncated = true
	}
	rawRequest := outcome.run.prompt
	requestTruncated := false
	if utf8.RuneCountInString(rawRequest) > chatAgentPromptLimit {
		rawRequest = truncateRunes(rawRequest, chatAgentPromptLimit)
		requestTruncated = true
	}

	toolCallsJSON := ""
	if len(outcome.toolCalls) > 0 {
		type debugToolCall struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		calls := make([]debugToolCall, 0, len(outcome.toolCalls))
		for _, call := range outcome.toolCalls {
			args, _ := json.Marshal(call.Input)
			calls = append(calls, debugToolCall{
				ID:        call.ID,
				Name:      call.Name,
				Arguments: string(args),
			})
		}
		encoded, _ := json.Marshal(calls)
		toolCallsJSON = string(encoded)
	}

	promptTokens, completionTokens, totalTokens, cachedTokens, cacheWriteTokens := splitDebugUsage(outcome.usage)
	status := driver.RunCompleted
	if outcome.status != "" {
		status = outcome.status
	}
	latencyMS := outcome.finishedAt.Sub(outcome.startedAt).Milliseconds()
	var ttftMS int64
	if !outcome.firstTextAt.IsZero() && !outcome.firstTextAt.Before(outcome.startedAt) {
		ttftMS = outcome.firstTextAt.Sub(outcome.startedAt).Milliseconds()
	}

	call := store.DebugCall{
		CreatedAt:         outcome.startedAt.UTC(),
		Executor:          llm.ExecutorQoderCN,
		SessionID:         sess.ID,
		TurnID:            userTurn.ID,
		Model:             outcome.run.model,
		Endpoint:          "qoderclicn",
		Status:            string(status),
		ErrorMessage:      outcome.err,
		LatencyMS:         latencyMS,
		TTFTMS:            ttftMS,
		PromptChars:       utf8.RuneCountInString(outcome.run.prompt),
		MessagesCount:     outcome.run.messagesCount,
		OutputChars:       utf8.RuneCountInString(outcome.text),
		ToolCallCount:     len(outcome.toolCalls),
		PromptTokens:      promptTokens,
		CompletionTokens:  completionTokens,
		TotalTokens:       totalTokens,
		CachedTokens:      cachedTokens,
		CacheWriteTokens:  cacheWriteTokens,
		RawRequest:        rawRequest,
		RawResponse:       rawResponse,
		OutputText:        outcome.text,
		ToolCallsJSON:     toolCallsJSON,
		RequestTruncated:  requestTruncated,
		ResponseTruncated: rawResponseTruncated,
		ReasoningRedacted: outcome.reasoningRedacted,
	}

	recCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = recorder.RecordDebugCall(recCtx, call)
}

func splitDebugUsage(usage map[string]any) (prompt, completion, total, cached, cacheWrite int) {
	if len(usage) == 0 {
		return 0, 0, 0, 0, 0
	}
	prompt = usageNumber(usage, "prompt_tokens", "input_tokens")
	completion = usageNumber(usage, "completion_tokens", "output_tokens")
	total = usageNumber(usage, "total_tokens")
	if total == 0 {
		total = prompt + completion
	}
	cached = usageNumber(usage, "prompt_cache_hit_tokens", "cached_tokens", "cache_read_input_tokens", "cache_read_tokens")
	cacheWrite = usageNumber(usage, "cache_write_tokens", "cache_creation_input_tokens")
	if details, ok := usage["prompt_tokens_details"].(map[string]any); ok {
		if cached == 0 {
			cached = usageNumber(details, "cached_tokens")
		}
		if cacheWrite == 0 {
			cacheWrite = usageNumber(details, "cache_write_tokens")
		}
	}
	return prompt, completion, total, cached, cacheWrite
}
