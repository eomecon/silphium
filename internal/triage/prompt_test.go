package triage

import (
	"strings"
	"testing"
)

func TestParseGenerationPlainAndFenced(t *testing.T) {
	raw := `{"category":"数据库连接地址","category_def":"问地址","evidence":[{"type":"cmdb","ref_id":"ci:db_prod","note":"主库"}],"draft":"生产库地址是 10.0.0.8:3306。","verdict":"YES"}`
	g, err := parseGeneration(raw)
	if err != nil {
		t.Fatalf("parseGeneration: %v", err)
	}
	if g.Category != "数据库连接地址" || g.Verdict != "yes" || len(g.Evidence) != 1 || g.Evidence[0].RefID != "ci:db_prod" {
		t.Fatalf("unexpected parse: %+v", g)
	}

	fenced := "```json\n" + raw + "\n```"
	if g, err := parseGeneration(fenced); err != nil || g.Category != "数据库连接地址" {
		t.Fatalf("fenced parse: %+v %v", g, err)
	}
	prose := "好的，结果如下：\n" + raw + "\n希望有帮助。"
	if g, err := parseGeneration(prose); err != nil || g.Verdict != "yes" {
		t.Fatalf("prose-wrapped parse: %+v %v", g, err)
	}
}

func TestParseGenerationRejectsNonJSON(t *testing.T) {
	for _, in := range []string{"", "我觉得是数据库问题", "{not json}", "[]"} {
		if _, err := parseGeneration(in); err == nil {
			t.Errorf("parseGeneration(%q) should fail", in)
		}
	}
}

func TestResolveEvidenceUsesStoreValuesNotModel(t *testing.T) {
	pool := []candidate{
		{Evidence: Evidence{Type: EvidenceCMDB, RefID: "ci:db_prod", Title: "prod mysql", Value: "address=10.0.0.8:3306", Version: "2027-01-01T03:00:00Z"}},
		{Evidence: Evidence{Type: EvidenceMemory, RefID: "memory:m1", Title: "记忆 · person/fact", Value: "记得地址是 10.0.0.8:3306", Version: "sha256:abc"}},
	}
	picks := []GenerationEvidence{
		{Type: "cmdb", RefID: "ci:db_prod", Note: "主库地址"},
		{Type: "cmdb", RefID: "ci:ghost", Note: "编造的"},
		{Type: "cmdb", RefID: "ci:db_prod", Note: "重复"},
	}
	evidence, missing := resolveEvidence(picks, pool)
	if len(evidence) != 2 {
		t.Fatalf("evidence = %+v, want 2 (deduped)", evidence)
	}
	if evidence[0].Value != "address=10.0.0.8:3306" || evidence[0].Version != "2027-01-01T03:00:00Z" || evidence[0].Note != "主库地址" || evidence[0].Title != "prod mysql" {
		t.Errorf("resolved evidence[0] = %+v", evidence[0])
	}
	if evidence[1].RefID != "ci:ghost" || evidence[1].Value != "" {
		t.Errorf("missing ref should be kept empty: %+v", evidence[1])
	}
	if len(missing) != 1 || missing[0] != "cmdb:ci:ghost" {
		t.Errorf("missing = %v", missing)
	}
}

func TestBuildMessagesContainsEventAndCandidates(t *testing.T) {
	ev := Event{Kind: "im_private", SenderName: "张三", Title: "数据库连接地址是什么", Body: "生产库地址发我一下"}
	pool := []candidate{{Evidence: Evidence{Type: EvidenceCMDB, RefID: "ci:db_prod", Title: "prod mysql", Value: "address=10.0.0.8:3306", Version: "v1"}}}
	known := []CategoryDef{{Category: "数据库连接地址", CategoryDef: "问某个环境数据库的地址或端口"}}
	msgs := buildMessages(ev, pool, known)
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("messages shape: %+v", msgs)
	}
	user := msgs[1].Content
	for _, want := range []string{"数据库连接地址是什么", "ref_id=ci:db_prod", "address=10.0.0.8:3306", "已有归类", "数据库连接地址：问某个环境数据库的地址或端口"} {
		if !strings.Contains(user, want) {
			t.Errorf("user prompt missing %q", want)
		}
	}
	// OA approval is described as handling advice, not an answer draft.
	if !strings.Contains(triageSystemPrompt, "处理建议") {
		t.Errorf("system prompt should mention OA handling advice")
	}
}
