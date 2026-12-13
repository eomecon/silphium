package extract

import (
	"context"
	"strings"
	"testing"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/llm"
	"github.com/eomecon/silphium/internal/store"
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
				// core.Candidate now carries a slice (Tags), so it is not
				// comparable; the parsed fields are what this test pins.
				if got[i].Scope != tc.want[i].Scope || got[i].Type != tc.want[i].Type || got[i].Content != tc.want[i].Content {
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

// archiveTurns is the transcript an archive request is built from.
func archiveTurns() []store.Turn {
	return []store.Turn{
		{ID: "turn:1", Seq: 1, Role: "user", Content: "会话要能按 id 回去"},
		{ID: "turn:2", Seq: 2, Role: "assistant", Content: "分三批：身份、可见、回收"},
	}
}

// TestArchiveSummaryParsesJSON: the ordinary answer, one paragraph plus a
// candidate.
func TestArchiveSummaryParsesJSON(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: `{
		"summary": "讨论会话设计，确定了身份、可见、回收三批的划分。",
		"candidates": [{"scope":"project","type":"decision","content":"会话按 id 恢复，退出时打印恢复命令"}]
	}`}}}
	summary, candidates, err := New(client, "").ArchiveSummary(context.Background(), archiveTurns())
	if err != nil {
		t.Fatalf("ArchiveSummary: %v", err)
	}
	if !strings.Contains(summary, "三批") {
		t.Fatalf("summary = %q", summary)
	}
	if len(candidates) != 1 || candidates[0].Type != "decision" || !strings.Contains(candidates[0].Content, "恢复命令") {
		t.Fatalf("candidates = %+v", candidates)
	}
	if client.calls != 1 {
		t.Fatalf("calls = %d, want 1", client.calls)
	}
}

// TestArchiveSummaryToleratesFence: models wrap JSON in a code block; the parse
// must not need a retry for that.
func TestArchiveSummaryToleratesFence(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: "```json\n" + `{
		"summary": "讨论分层是否合理。",
		"candidates": []
	}` + "\n```"}}}
	summary, candidates, err := New(client, "").ArchiveSummary(context.Background(), archiveTurns())
	if err != nil {
		t.Fatalf("ArchiveSummary: %v", err)
	}
	if !strings.Contains(summary, "分层") {
		t.Fatalf("summary = %q", summary)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidates = %+v, want none", candidates)
	}
	if client.calls != 1 {
		t.Fatalf("a fenced answer was retried: %d calls", client.calls)
	}
}

// TestArchiveSummaryRetriesOnce: an unparseable first answer gets one retry,
// same discipline as the per-turn path.
func TestArchiveSummaryRetriesOnce(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{
		{Text: "这个会话主要讲了会话设计。"},
		{Text: `{"summary":"会话设计讨论。","candidates":[]}`},
	}}
	summary, _, err := New(client, "").ArchiveSummary(context.Background(), archiveTurns())
	if err != nil {
		t.Fatalf("ArchiveSummary: %v", err)
	}
	if !strings.Contains(summary, "会话设计") {
		t.Fatalf("summary = %q", summary)
	}
	if client.calls != 2 {
		t.Fatalf("calls = %d, want 2", client.calls)
	}
}

// TestArchiveSummaryReportsFailure: unlike per-turn extraction, a failed archive
// is an error, because the caller has to skip the session rather than release it
// unlabelled.
func TestArchiveSummaryReportsFailure(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{
		{Code: "upstream", Message: "连接被重置"},
		{Code: "upstream", Message: "连接被重置"},
	}}
	summary, candidates, err := New(client, "").ArchiveSummary(context.Background(), archiveTurns())
	if err == nil {
		t.Fatalf("error = nil, summary = %q, candidates = %+v", summary, candidates)
	}
	if !strings.Contains(err.Error(), "连接被重置") {
		t.Fatalf("error = %v", err)
	}
	if summary != "" || candidates != nil {
		t.Fatalf("a failed archive returned data: %q %+v", summary, candidates)
	}

	// Two prose answers exhaust the retry and are reported, not swallowed.
	prose := &fakeCompleter{replies: []llm.Reply{{Text: "不是 JSON"}, {Text: "还不是 JSON"}}}
	if _, _, err := New(prose, "").ArchiveSummary(context.Background(), archiveTurns()); err == nil {
		t.Fatal("two unparseable answers were accepted")
	}
	if prose.calls != 2 {
		t.Fatalf("calls = %d, want the one retry to have happened", prose.calls)
	}
}

// TestArchiveSummaryRejectsEmptySession: nothing to summarise is an error, not an
// empty string a caller could mistake for a short summary.
func TestArchiveSummaryRejectsEmptySession(t *testing.T) {
	client := &fakeCompleter{replies: []llm.Reply{{Text: "{}"}}}
	_, _, err := New(client, "").ArchiveSummary(context.Background(), nil)
	if err == nil {
		t.Fatal("an empty session was archived")
	}
	if client.calls != 0 {
		t.Fatalf("an empty session still hit the model: %d calls", client.calls)
	}
}

// TestArchiveTranscriptSkipsPurgedTurns: a released turn's placeholder is not
// content, so it must not be fed back to the model.
func TestArchiveTranscriptSkipsPurgedTurns(t *testing.T) {
	turns := []store.Turn{
		{Seq: 1, Role: "user", Content: "真话"},
		{Seq: 2, Role: "assistant", Content: "[已释放 2026-12-13，原 12 字]"},
	}
	got := archiveTranscript(turns)
	if !strings.Contains(got, "用户：真话") {
		t.Fatalf("transcript = %q", got)
	}
	if strings.Contains(got, "已释放") {
		t.Fatalf("placeholder leaked into the transcript: %q", got)
	}
}
