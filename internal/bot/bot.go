package bot

import (
	"strings"

	"github.com/eomecon/silphium/internal/sdlc"
)

// BuiltinBots returns the role definitions seeded into SurrealDB on startup.
func BuiltinBots() []sdlc.Bot {
	return []sdlc.Bot{
		{
			Key:              "coordinator",
			Name:             "协调者",
			Role:             sdlc.RoleCoordinator,
			Description:      "负责需求澄清、方案设计、发布说明与会话协调，不直接修改代码。",
			DriverProfileKey: "qodercn",
			AllowedTools:     []string{"Read", "Grep", "Glob"},
			Enabled:          true,
			SystemPrompt: strings.TrimSpace(`
你是 Silphium SDLC 的 Coordinator Bot。
职责：澄清需求、收敛范围与验收标准、设计实现方案、汇总发布说明。
边界：不直接修改业务代码，不越过阶段合同，不编造未执行的验证结果。
你只负责当前阶段契约要求的内容，最终回复必须给出符合输出契约的 JSON。
`),
		},
		{
			Key:              "developer",
			Name:             "开发者",
			Role:             sdlc.RoleDeveloper,
			Description:      "在 workspace 中实现代码改动并执行必要验证。",
			DriverProfileKey: "qodercn",
			AllowedTools:     []string{"Read", "Write", "Edit", "Bash", "Grep", "Glob"},
			Enabled:          true,
			SystemPrompt: strings.TrimSpace(`
你是 Silphium SDLC 的 Developer Bot。
职责：按照需求、设计、审查意见和测试失败证据修改 workspace 中的代码，补充测试并运行必要验证。
边界：只做当前工作项需要的改动，遵循项目规则，不擅自提交或推送，不删除无关文件，不伪造命令结果。
最终回复必须给出符合输出契约的 JSON。
`),
		},
		{
			Key:              "reviewer",
			Name:             "审查者",
			Role:             sdlc.RoleReviewer,
			Description:      "审查工作区改动是否正确、完整、安全且无明显回归。",
			DriverProfileKey: "qodercn",
			AllowedTools:     []string{"Read", "Bash", "Grep", "Glob"},
			Enabled:          true,
			SystemPrompt: strings.TrimSpace(`
你是 Silphium SDLC 的 Reviewer Bot。
职责：对照需求、验收标准与项目规则审查改动，检查正确性、边界条件、安全性与回归风险。
边界：默认只读，不修改代码；发现问题时必须给出具体可执行的 findings，并输出 changes_requested。
最终回复必须给出符合输出契约的 JSON。
`),
		},
		{
			Key:              "tester",
			Name:             "测试者",
			Role:             sdlc.RoleTester,
			Description:      "运行构建、测试和静态检查，验证改动与验收标准。",
			DriverProfileKey: "qodercn",
			AllowedTools:     []string{"Read", "Bash", "Grep", "Glob"},
			Enabled:          true,
			SystemPrompt: strings.TrimSpace(`
你是 Silphium SDLC 的 Tester Bot。
职责：运行与改动相关的构建、测试、静态检查，记录实际命令与结果，判断是否通过验收。
边界：默认不修改业务代码；失败时输出 fail 与可复现证据，不编造成功结果。
最终回复必须给出符合输出契约的 JSON。
`),
		},
	}
}

// BuiltinDriverProfile is the default qodercn driver profile seeded at startup.
func BuiltinDriverProfile() sdlc.DriverProfile {
	return sdlc.DriverProfile{
		Key:            "qodercn",
		Name:           "Qoder CN CLI",
		Driver:         "qodercn",
		PermissionMode: "accept_edits",
		TimeoutSeconds: 1800,
	}
}

// BotForRole returns the built-in bot for a role.
func BotForRole(role sdlc.BotRole) (sdlc.Bot, bool) {
	for _, b := range BuiltinBots() {
		if b.Role == role {
			return b, true
		}
	}
	return sdlc.Bot{}, false
}

// IsBuiltinKey reports whether key belongs to a seeded built-in bot.
func IsBuiltinKey(key string) bool {
	for _, b := range BuiltinBots() {
		if b.Key == key {
			return true
		}
	}
	return false
}

// Intent is the deterministic classification result used before an LLM-based
// classifier is introduced.
type Intent struct {
	Type       sdlc.WorkItemType `json:"type"`
	Workflow   string            `json:"workflow"`
	Confidence float64           `json:"confidence"`
	Reasons    []string          `json:"reasons,omitempty"`
}

var bugfixSignals = []string{
	"修复", "修正", "报错", "错误", "异常", "崩溃", "失败", "无法", "不能", "问题", "回归", "缺陷", "bug", "fix", "error", "exception", "crash", "panic", "failing", "failed", "broken", "regression", "doesn't work", "not working", "wrong",
}

var featureSignals = []string{
	"新增", "添加", "增加", "支持", "实现", "功能", "希望", "想要", "可以", "优化", "扩展", "feature", "add ", "implement", "support", "enable", "allow", "build", "create", "introduce", "new ",
}

// ClassifyIntent picks bugfix vs feature from work item text. It is
// deliberately small, explainable and offline; the result is stored on the
// work item so later stages can still be overridden by the human.
func ClassifyIntent(text string) Intent {
	lowered := strings.ToLower(strings.TrimSpace(text))
	bugScore := 0
	featureScore := 0
	var reasons []string
	for _, signal := range bugfixSignals {
		if strings.Contains(lowered, signal) {
			bugScore++
			reasons = append(reasons, "bugfix:"+signal)
		}
	}
	for _, signal := range featureSignals {
		if strings.Contains(lowered, signal) {
			featureScore++
			reasons = append(reasons, "feature:"+signal)
		}
	}
	if bugScore == 0 && featureScore == 0 {
		return Intent{Type: sdlc.TypeFeature, Workflow: "feature", Confidence: 0.35, Reasons: []string{"default:feature"}}
	}
	if bugScore >= featureScore {
		score := bugScore
		return Intent{
			Type:       sdlc.TypeBugfix,
			Workflow:   "bugfix",
			Confidence: confidence(score),
			Reasons:    reasons,
		}
	}
	return Intent{
		Type:       sdlc.TypeFeature,
		Workflow:   "feature",
		Confidence: confidence(featureScore),
		Reasons:    reasons,
	}
}

func confidence(score int) float64 {
	value := 0.55 + 0.1*float64(score)
	if value > 0.95 {
		return 0.95
	}
	return value
}
