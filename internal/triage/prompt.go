package triage

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eomecon/silphium/internal/llm"
)

// GenerationEvidence is one evidence pick from the model: it only names a
// candidate and explains why it is relevant. Value / version are never taken
// from the model.
type GenerationEvidence struct {
	Type  string `json:"type"`
	RefID string `json:"ref_id"`
	Note  string `json:"note"`
}

// Generation is the model's structured answer.
type Generation struct {
	Category    string               `json:"category"`
	CategoryDef string               `json:"category_def"`
	Evidence    []GenerationEvidence `json:"evidence"`
	Draft       string               `json:"draft"`
	Verdict     string               `json:"verdict"`
}

const (
	promptBodyMaxRunes      = 4000
	promptCandidateValueMax = 500
)

var kindLabels = map[string]string{
	"im_private":  "钉钉私聊消息",
	"im_group_at": "钉钉群聊 @我",
	"im_group":    "钉钉群聊消息",
	"oa_approval": "待我处理的 OA 审批",
	"mail":        "新邮件",
}

const triageSystemPrompt = `你是 silphium 的事件研判助手。给你一条钉钉事件，以及一组从记忆、CMDB、知识库检索出来的候选依据。
你只做判读：归类、选依据、起草答复、给出判定。只输出一个 JSON 对象，不要输出任何其它文字。

JSON 字段：
- "category"：归类名（2–12 个字）。
- "category_def"：归类的一句话定义。
- "evidence"：数组，每项 {"type": "memory|cmdb|kb", "ref_id": "候选里的 ref_id", "note": "为什么引用它"}。只能从「候选依据」里选，不得编造 ref_id；最多 5 条；没有合适依据就留空数组。
- "draft"：面向发问人的答复草稿（私聊 / 群 @我 / 邮件）；事件是 OA 审批时写处理建议（建议同意 / 建议拒绝 + 理由）。只根据依据里的事实写；依据里没有的具体值（IP、端口、域名、版本号、路径）不要写进草稿。没有依据就如实说明不知道。
- "verdict"："yes" 表示有依据且草稿切题答到了问题（审批则是依据与处理建议切题、有据地回应了这次审批），且至少带一条依据；"no" 表示没有依据，或者这不是要回答 / 处理的事；"unknown" 表示拿不准。

归类规则：优先从「已有归类」里选一个最接近的；都不贴切时才提出新归类。`

// formatSegmentMessage renders one segment message as "[时间] 发送人：正文".
func formatSegmentMessage(m Message) string {
	who := m.SenderName
	if who == "" {
		who = "某人"
	}
	return fmt.Sprintf("[%s] %s：%s", m.OccurredAt.UTC().Format("2006-01-02 15:04"), who, m.Body)
}

func labelFor(kind string) string {
	if l, ok := kindLabels[kind]; ok {
		return l
	}
	return kind
}

// buildMessages renders the model input: the event, the known categories and
// the evidence candidates (with their code-read values), then asks for the
// JSON answer.
func buildMessages(ev Event, pool []candidate, known []CategoryDef) []llm.Message {
	var b strings.Builder

	b.WriteString("## 事件\n")
	fmt.Fprintf(&b, "类型：%s\n", labelFor(ev.Kind))
	if ev.SenderName != "" {
		fmt.Fprintf(&b, "发送人：%s\n", ev.SenderName)
	}
	if ev.ConversationName != "" {
		fmt.Fprintf(&b, "会话：%s\n", ev.ConversationName)
	}
	if ev.Title != "" {
		fmt.Fprintf(&b, "标题：%s\n", ev.Title)
	}
	if ev.Kind == "oa_approval" && ev.OAState != "" {
		fmt.Fprintf(&b, "审批状态：%s\n", ev.OAState)
	}
	if len(ev.Messages) > 0 {
		// IM 事件是一段会话：按时间逐条列出整段消息（每条带发送人和时间）。
		fmt.Fprintf(&b, "正文（一段会话，共 %d 条，按时间顺序）：\n", len(ev.Messages))
		used := 0
		for _, m := range ev.Messages {
			line := formatSegmentMessage(m)
			if used+len([]rune(line)) > promptBodyMaxRunes {
				b.WriteString("…（后续消息过长，已截断）\n")
				break
			}
			b.WriteString(line)
			b.WriteString("\n")
			used += len([]rune(line))
		}
	} else {
		body := clipRunes(ev.Body, promptBodyMaxRunes)
		if body == "" {
			body = "（无正文）"
		}
		b.WriteString("正文：\n")
		b.WriteString(body)
	}
	b.WriteString("\n")

	b.WriteString("## 已有归类\n")
	if len(known) == 0 {
		b.WriteString("（暂无）\n")
	} else {
		for _, k := range known {
			fmt.Fprintf(&b, "- %s：%s\n", k.Category, k.CategoryDef)
		}
	}
	b.WriteString("\n")

	b.WriteString("## 候选依据\n")
	if len(pool) == 0 {
		b.WriteString("（无候选依据）\n")
	} else {
		for i, c := range pool {
			fmt.Fprintf(&b, "%d. type=%s ref_id=%s\n   title：%s\n   version：%s\n   value：%s\n",
				i+1, c.Type, c.RefID, c.Title, c.Version, clipRunes(c.Value, promptCandidateValueMax))
		}
	}
	b.WriteString("\n请输出 JSON。")

	return []llm.Message{
		{Role: "system", Content: triageSystemPrompt},
		{Role: "user", Content: b.String()},
	}
}

// parseGeneration decodes the model's JSON answer. Fences and prose around one
// JSON object are tolerated; anything that is not a JSON object fails.
func parseGeneration(text string) (Generation, error) {
	body := strings.TrimSpace(text)
	if strings.HasPrefix(body, "```") {
		if idx := strings.IndexByte(body, '\n'); idx >= 0 {
			body = body[idx+1:]
		}
		body = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(body), "```"))
	}
	start := strings.IndexByte(body, '{')
	end := strings.LastIndexByte(body, '}')
	if start < 0 || end <= start {
		return Generation{}, fmt.Errorf("输出不是 JSON 对象")
	}
	var g Generation
	if err := json.Unmarshal([]byte(body[start:end+1]), &g); err != nil {
		return Generation{}, fmt.Errorf("JSON 解析失败: %v", err)
	}
	g.Category = strings.TrimSpace(g.Category)
	g.CategoryDef = strings.TrimSpace(g.CategoryDef)
	g.Draft = strings.TrimSpace(g.Draft)
	g.Verdict = strings.ToLower(strings.TrimSpace(g.Verdict))
	for i := range g.Evidence {
		g.Evidence[i].Type = strings.TrimSpace(g.Evidence[i].Type)
		g.Evidence[i].RefID = strings.TrimSpace(g.Evidence[i].RefID)
		g.Evidence[i].Note = strings.TrimSpace(g.Evidence[i].Note)
	}
	return g, nil
}
