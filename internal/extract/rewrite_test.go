package extract

import (
	"context"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/llm"
)

func TestMergeReadsContentObject(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{
		{Text: "```json\n{\"content\":\"中文文档统一使用全角标点符号\"}\n```"},
	}}
	e := New(client, "small")

	content, ok := e.Merge(context.Background(), []string{"中文文档用中文标点", "所有中文文档要用全角标点"}, "person", "preference")
	if !ok {
		t.Fatal("Merge reported failure on a valid answer")
	}
	if content != "中文文档统一使用全角标点符号" {
		t.Fatalf("content = %q", content)
	}
	if client.calls != 1 {
		t.Fatalf("model calls = %d, want 1", client.calls)
	}
}

// TestMergeRetriesOnceThenSkips: a rewrite is optional work; a model that
// cannot produce the shape must leave the cluster alone, not write prose into a
// memory row.
func TestMergeRetriesOnceThenSkips(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{
		{Text: "合并结果：中文文档统一使用全角标点"},
		{Text: "还是不是 JSON"},
	}}
	e := New(client, "small")
	if _, ok := e.Merge(context.Background(), []string{"a", "b"}, "person", "fact"); ok {
		t.Fatal("Merge accepted a non-JSON answer")
	}
	if client.calls != 2 {
		t.Fatalf("model calls = %d, want 2 (one retry)", client.calls)
	}

	// The retry path: the second answer is usable.
	client = &fakeCompleter{replies: []llm.Reply{
		{Text: "中文文档统一使用全角标点"},
		{Text: `{"content":"中文文档统一使用全角标点符号"}`},
	}}
	e = New(client, "small")
	content, ok := e.Merge(context.Background(), []string{"a", "b"}, "person", "fact")
	if !ok || content != "中文文档统一使用全角标点符号" {
		t.Fatalf("retry path: ok=%v content=%q", ok, content)
	}
}

func TestConclusionKeepsOneCandidate(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{
		{Text: `[{"scope":"project","type":"decision","content":"README 安装步骤改为 curl 一行安装"},
		         {"scope":"project","type":"fact","content":"跑了一次 go test"}]`},
	}}
	e := New(client, "small")
	got := e.Conclusion(context.Background(), "把 README 改成 curl 安装", "done", "README.md 已更新")
	if len(got) != 1 {
		t.Fatalf("conclusions = %d, want 1: one run has one end state", len(got))
	}
	if !strings.Contains(got[0].Content, "curl") {
		t.Fatalf("conclusion = %+v", got[0])
	}
}

func TestConclusionEmptyWhenNothingLearned(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: `[]`}}}
	e := New(client, "small")
	if got := e.Conclusion(context.Background(), "跑一下 go test", "done", "ok"); len(got) != 0 {
		t.Fatalf("a read-only run produced candidates: %+v", got)
	}
}

// TestConclusionPromptIgnoresTheTrajectory: only the instruction, the state and
// the tail of the output reach the model. The middle of a run is process.
func TestConclusionPromptIgnoresTheTrajectory(t *testing.T) {
	var seen llm.Request
	client := &recordingCompleter{reply: `[]`, seen: &seen}
	e := New(client, "small")
	e.Conclusion(context.Background(), "改 README", "done", strings.Repeat("x", 2000))

	if len(seen.Messages) < 2 {
		t.Fatalf("messages = %+v", seen.Messages)
	}
	body := seen.Messages[len(seen.Messages)-1].Content
	if len([]rune(body)) > conclusionOutputRunes+200 {
		t.Fatalf("prompt carries %d runes, more than the output tail allows", len([]rune(body)))
	}
	if strings.Contains(body, "趋向") {
		t.Fatal("unexpected content")
	}
}

// recordingCompleter captures the request and returns one scripted answer.
type recordingCompleter struct {
	reply string
	seen  *llm.Request
}

func (r *recordingCompleter) Complete(_ context.Context, req llm.Request) (llm.Reply, error) {
	*r.seen = req
	return llm.Reply{Text: r.reply}, nil
}
