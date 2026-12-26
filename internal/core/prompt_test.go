package core

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderAgentPromptFramesContextAndHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo-project") + string(filepath.Separator)
	got := RenderAgentPrompt(Input{
		ProjectPath: path,
		Summary:     "之前聊过发布流程",
		History: []Message{
			{Role: "user", Content: "早"},
			{Role: "assistant", Content: "早，什么事"},
		},
		Text: "请执行 ls",
		Memories: []Item{
			{
				ID:            "m1",
				Scope:         "project",
				Type:          "fact",
				Content:       "构建用 make update-local",
				Status:        "adopted",
				SourceSession: "s0",
				SourceSeq:     1,
				SourceTurn:    "user",
			},
			{ID: "c1", Scope: "project", Type: "fact", Content: "未确认候选", Status: "candidate"},
		},
	})

	markers := []string{
		"<project_context>\n{",
		`"project": "demo-project"`,
		summaryHeader + "\n\n之前聊过发布流程",
		"<user>\n早\n</user>",
		"<assistant>\n早，什么事\n</assistant>",
		memoryHeader + "\n\n- [m1]（project/fact，来自 会话 s0 第 1 轮 user）：构建用 make update-local\n\n请执行 ls\n</user>",
	}
	pos := 0
	for _, marker := range markers {
		idx := strings.Index(got[pos:], marker)
		if idx < 0 {
			t.Fatalf("prompt missing marker %q in order at %d:\n%s", marker, pos, got)
		}
		pos += idx + len(marker)
	}
	if strings.Contains(got, "未确认候选") {
		t.Fatalf("prompt included unconfirmed candidate:\n%s", got)
	}
	if !strings.HasPrefix(got, "<project_context>") {
		t.Fatalf("project context should open the prompt:\n%s", got)
	}
}

func TestRenderAgentPromptWithoutMemoryOrHistory(t *testing.T) {
	got := RenderAgentPrompt(Input{Text: "hello"})
	if got != "<user>\nhello\n</user>" {
		t.Fatalf("prompt = %q", got)
	}
}
