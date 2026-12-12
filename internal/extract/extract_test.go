package extract

import (
	"context"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
)

// fakeCompleter replays scripted answers.
type fakeCompleter struct {
	replies []llm.Reply
	models  []string
	calls   int
}

func (f *fakeCompleter) Complete(_ context.Context, req llm.Request) (llm.Reply, error) {
	f.models = append(f.models, req.Model)
	reply := f.replies[len(f.replies)-1]
	if f.calls < len(f.replies) {
		reply = f.replies[f.calls]
	}
	f.calls++
	return reply, nil
}

func TestCandidatesParsesStrictJSON(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: `[
		{"scope":"person","type":"preference","content":"中文文档统一使用中文标点"},
		{"scope":"project","type":"decision","content":"发布只在周四进行"}
	]`}}}
	e := New(client, "")

	got := e.Candidates(context.Background(), "我们约定……", "好的")
	if len(got) != 2 {
		t.Fatalf("candidates = %+v", got)
	}
	if got[0].Scope != "person" || got[0].Type != "preference" || !strings.Contains(got[0].Content, "中文标点") {
		t.Fatalf("first candidate = %+v", got[0])
	}
	if client.calls != 1 {
		t.Fatalf("calls = %d, want 1", client.calls)
	}
	if client.models[0] != DefaultModel {
		t.Fatalf("model = %q, want the small default", client.models[0])
	}
}

func TestCandidatesAcceptsEmptyArray(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: "[]"}}}
	got := New(client, "").Candidates(context.Background(), "今天天气不错", "是呀")
	if len(got) != 0 {
		t.Fatalf("candidates = %+v", got)
	}
	if client.calls != 1 {
		t.Fatalf("calls = %d, want 1", client.calls)
	}
}

func TestCandidatesRetriesOnceThenGivesUp(t *testing.T) {
	t.Run("second try is valid", func(t *testing.T) {
		client := &fakeCompleter{replies: []llm.Reply{
			{Text: "这是结果：{\"scope\":\"person\"}"},
			{Text: `[{"scope":"person","type":"fact","content":"用户的项目叫 silphium"}]`},
		}}
		got := New(client, "small").Candidates(context.Background(), "我的项目叫 silphium", "记住了")
		if len(got) != 1 || !strings.Contains(got[0].Content, "silphium") {
			t.Fatalf("candidates = %+v", got)
		}
		if client.calls != 2 {
			t.Fatalf("calls = %d, want 2", client.calls)
		}
	})

	t.Run("twice invalid is dropped", func(t *testing.T) {
		client := &fakeCompleter{replies: []llm.Reply{
			{Text: "not json at all"},
			{Text: "still not json"},
		}}
		var logs []string
		e := New(client, "small")
		e.Logf = func(format string, args ...any) { logs = append(logs, format) }
		got := e.Candidates(context.Background(), "我们约定……", "好的")
		if len(got) != 0 {
			t.Fatalf("candidates = %+v", got)
		}
		if client.calls != 2 {
			t.Fatalf("calls = %d, want 2 (one retry)", client.calls)
		}
		if len(logs) != 2 {
			t.Fatalf("logs = %v, want a line per failure", logs)
		}
	})
}

func TestCandidatesUpstreamErrorIsSilent(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Code: "HTTP_500", Message: "boom"}}}
	got := New(client, "small").Candidates(context.Background(), "我们约定……", "好的")
	if len(got) != 0 {
		t.Fatalf("candidates = %+v", got)
	}
	if client.calls != 1 {
		t.Fatalf("calls = %d, want 1: an upstream error is not a parse failure", client.calls)
	}
}

func TestCandidatesSkipsEmptyReply(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: "[]"}}}
	if got := New(client, "").Candidates(context.Background(), "你好", "   "); got != nil {
		t.Fatalf("candidates = %+v", got)
	}
	if client.calls != 0 {
		t.Fatal("an empty assistant reply should not reach the model")
	}
}

func TestParseRules(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want []core.Candidate
	}{
		{
			name: "fenced array",
			in:   "```json\n[{\"scope\":\"person\",\"type\":\"fact\",\"content\":\"记住我\"}]\n```",
			want: []core.Candidate{{Scope: "person", Type: "fact", Content: "记住我"}},
		},
		{
			name: "unknown scope is dropped",
			in:   `[{"scope":"company","type":"fact","content":"不该进来"}]`,
			want: nil,
		},
		{
			name: "unknown type becomes fact",
			in:   `[{"scope":"person","type":"mood","content":"喜欢短回复"}]`,
			want: []core.Candidate{{Scope: "person", Type: "fact", Content: "喜欢短回复"}},
		},
		{
			name: "duplicates collapse",
			in:   `[{"scope":"person","type":"fact","content":"同一句"},{"scope":"person","type":"fact","content":"同一句"}]`,
			want: []core.Candidate{{Scope: "person", Type: "fact", Content: "同一句"}},
		},
		{
			name: "empty content is dropped",
			in:   `[{"scope":"person","type":"fact","content":"   "}]`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parse(tc.in)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("item %d = %+v, want %+v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestFromTextsExtractsPreCompress: the on_pre_compress hook uses the same
// strict-JSON discipline as Candidates, but feeds a whole transcript.
func TestFromTexts(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: `[
		{"scope":"person","type":"preference","content":"中文文档统一使用全角标点"}
	]`}}}
	got := New(client, "").FromTexts(context.Background(),
		[]string{"用户 (seq 3): 约定：中文文档用全角标点\n助手 (seq 4): 好的"})
	if len(got) != 1 || !strings.Contains(got[0].Content, "全角标点") {
		t.Fatalf("candidates = %+v", got)
	}
	if client.calls != 1 {
		t.Fatalf("calls = %d, want 1", client.calls)
	}

	// Empty input never reaches the model.
	client.calls = 0
	if c := New(client, "").FromTexts(context.Background(), []string{"   "}); c != nil {
		t.Fatalf("empty texts produced candidates = %+v", c)
	}
	if client.calls != 0 {
		t.Fatalf("an empty transcript still hit the model: %d calls", client.calls)
	}
}
