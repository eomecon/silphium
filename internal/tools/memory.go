package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/core"
)

// RecallMemory is a read-only tool that searches adopted memories by query.
// It returns top matches with source session and turn, so the model can
// reference what it remembered and where it came from.
type RecallMemory struct {
	memory Memory
}

// Memory is the slice of the memory layer the tool needs.
type Memory interface {
	Recall(ctx context.Context, q core.Query) ([]core.Item, error)
}

// NewRecallMemory returns a RecallMemory tool backed by the given memory.
func NewRecallMemory(m Memory) *RecallMemory {
	return &RecallMemory{memory: m}
}

// Name implements Tool.
func (r *RecallMemory) Name() string {
	return "recall_memory"
}

// Description implements Tool.
func (r *RecallMemory) Description() string {
	return "Search adopted memories by query. Returns top matches with source session and turn."
}

// Parameters implements Tool.
func (r *RecallMemory) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "Search query"},
			"scope": {"type": "string", "description": "Optional scope filter (person or project)"},
			"limit": {"type": "integer", "description": "Max results (default 5)"}
		},
		"required": ["query"]
	}`)
}

// Capability implements Tool.
func (r *RecallMemory) Capability() string {
	return "read"
}

// recallArgs is the JSON shape the model sends.
type recallArgs struct {
	Query string `json:"query"`
	Scope string `json:"scope"`
	Limit int    `json:"limit"`
}

// Execute implements Tool.
func (r *RecallMemory) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var parsed recallArgs
	if err := json.Unmarshal(args, &parsed); err != nil {
		return "", fmt.Errorf("参数解析失败: %w", err)
	}
	if strings.TrimSpace(parsed.Query) == "" {
		return "", fmt.Errorf("query 为空")
	}

	limit := parsed.Limit
	if limit <= 0 {
		limit = 5
	}

	q := core.Query{
		Text:   parsed.Query,
		Limit:  limit,
		Source: "memory_tool",
	}
	if parsed.Scope != "" {
		q.Scopes = []string{parsed.Scope}
	}

	items, err := r.memory.Recall(ctx, q)
	if err != nil {
		return "", fmt.Errorf("检索失败: %w", err)
	}
	if len(items) == 0 {
		return "没有找到相关记忆。", nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "找到 %d 条相关记忆：\n\n", len(items))
	for i, item := range items {
		fmt.Fprintf(&b, "%d. [%s] %s/%s\n", i+1, item.ID, item.Scope, item.Type)
		fmt.Fprintf(&b, "   %s\n", item.Content)
		if item.SourceSession != "" && item.SourceSeq > 0 {
			fmt.Fprintf(&b, "   来源: 会话 %s 第 %d 轮\n", item.SourceSession, item.SourceSeq)
		}
		if i < len(items)-1 {
			b.WriteString("\n")
		}
	}
	return b.String(), nil
}
