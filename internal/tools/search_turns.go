package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/store"
)

// TurnSearcher is the slice of the history store the search tool needs. Keeping
// it an interface lets the tool be tested without a database.
type TurnSearcher interface {
	SearchTurns(ctx context.Context, sessionID, query string, fromSeq, toSeq int, role string, limit int) ([]store.TurnHit, error)
}

// SearchTurns is a read-only tool that full-text searches the raw conversation
// history. It is the way back to text compaction folded away: the summary in the
// prompt says "更早的原文可用 search_turns 取回", and this is that tool.
//
// It is deliberately separate from recall_memory: recall_memory searches
// adopted long-term memories (short, human-confirmed); this searches the raw
// turns (long, unprocessed). Two questions, two tools, one purpose each.
type SearchTurns struct {
	turns TurnSearcher
	// session resolves the current session id when the call omits one.
	session func() string
}

// NewSearchTurns returns a search_turns tool backed by the given history.
func NewSearchTurns(turns TurnSearcher, session func() string) *SearchTurns {
	return &SearchTurns{turns: turns, session: session}
}

// Name implements Tool.
func (s *SearchTurns) Name() string { return "search_turns" }

// Description implements Tool.
func (s *SearchTurns) Description() string {
	return "在原始对话历史里做全文检索，取回较早轮次的原文（被压缩掉的中间段也能取回）。按关键词命中，可按会话、轮次区间、角色过滤。查长期记忆用 recall_memory，查原始对话用这个。"
}

// Capability implements Tool.
func (s *SearchTurns) Capability() string { return "read" }

// Parameters implements Tool.
func (s *SearchTurns) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "要检索的原文关键词或短语"},
			"session": {"type": "string", "description": "会话 id；省略则用当前会话"},
			"from_seq": {"type": "integer", "description": "起始轮次（含），可选", "minimum": 0},
			"to_seq": {"type": "integer", "description": "结束轮次（含），可选", "minimum": 0},
			"role": {"type": "string", "description": "只看某个角色：user 或 assistant"},
			"limit": {"type": "integer", "description": "最多返回几轮，默认 5", "minimum": 1, "maximum": 50},
			"max_chars": {"type": "integer", "description": "单条片段最大字符数，默认 800", "minimum": 100, "maximum": 4000}
		},
		"required": ["query"]
	}`)
}

// searchTurnsArgs is the JSON shape the model sends.
type searchTurnsArgs struct {
	Query    string `json:"query"`
	Session  string `json:"session"`
	FromSeq  int    `json:"from_seq"`
	ToSeq    int    `json:"to_seq"`
	Role     string `json:"role"`
	Limit    int    `json:"limit"`
	MaxChars int    `json:"max_chars"`
}

// Execute implements Tool.
func (s *SearchTurns) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var parsed searchTurnsArgs
	if err := json.Unmarshal(args, &parsed); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	query := strings.TrimSpace(parsed.Query)
	if query == "" {
		return "", fmt.Errorf("query 为空")
	}
	role := strings.ToLower(strings.TrimSpace(parsed.Role))
	if role != "" && role != "user" && role != "assistant" {
		return "", fmt.Errorf("role 只能是 user 或 assistant")
	}

	session := strings.TrimSpace(parsed.Session)
	if session == "" && s.session != nil {
		session = s.session()
	}
	if session == "" {
		return "", fmt.Errorf("没有可检索的会话，请指定 session")
	}

	limit := parsed.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}
	maxChars := parsed.MaxChars
	if maxChars <= 0 {
		maxChars = 800
	}
	if maxChars > 4000 {
		maxChars = 4000
	}

	hits, err := s.turns.SearchTurns(ctx, session, query, parsed.FromSeq, parsed.ToSeq, role, limit)
	if err != nil {
		return "", fmt.Errorf("检索失败: %w", err)
	}
	if len(hits) == 0 {
		return "没有找到匹配的对话。可以换个关键词，或去掉区间/角色限制。", nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "找到 %d 轮相关对话（会话 %s）：\n\n", len(hits), session)
	for i, hit := range hits {
		fmt.Fprintf(&b, "%d. %s 第 %d 轮\n", i+1, roleName(hit.Role), hit.Seq)
		b.WriteString(clipSnippet(hit.Content, maxChars))
		b.WriteString("\n")
		if i < len(hits)-1 {
			b.WriteString("\n")
		}
	}
	return b.String(), nil
}

// roleName renders a turn role the way the model reads it.
func roleName(role string) string {
	switch role {
	case "user":
		return "用户"
	case "assistant":
		return "助手"
	default:
		return role
	}
}

// clipSnippet shortens one hit to max runes, telling the model it was cut.
func clipSnippet(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + fmt.Sprintf("…（已截断，共 %d 字符）", len(runes))
}
