package bot

import (
	"testing"

	"github.com/eomecon/silphium/internal/sdlc"
)

func TestClassifyIntent(t *testing.T) {
	cases := []struct {
		text string
		want sdlc.WorkItemType
	}{
		{"登录接口报错 500，无法加载", sdlc.TypeBugfix},
		{"修复 README 拼写错误", sdlc.TypeBugfix},
		{"Fix crash when config is missing", sdlc.TypeBugfix},
		{"新增导出 Markdown 功能", sdlc.TypeFeature},
		{"Add dark mode support", sdlc.TypeFeature},
		{"随便看看", sdlc.TypeFeature},
	}
	for _, tc := range cases {
		got := ClassifyIntent(tc.text)
		if got.Type != tc.want {
			t.Fatalf("ClassifyIntent(%q) = %s, want %s (reasons %v)", tc.text, got.Type, tc.want, got.Reasons)
		}
		if got.Workflow != string(got.Type) {
			t.Fatalf("workflow mismatch: %+v", got)
		}
		if got.Confidence < 0.3 || got.Confidence > 0.95 {
			t.Fatalf("confidence out of range: %+v", got)
		}
	}
}

func TestBuiltinBotsCoverRoles(t *testing.T) {
	roles := map[sdlc.BotRole]bool{}
	for _, b := range BuiltinBots() {
		if b.Key == "" || b.SystemPrompt == "" || b.DriverProfileKey == "" {
			t.Fatalf("incomplete bot: %+v", b)
		}
		roles[b.Role] = true
	}
	for _, role := range []sdlc.BotRole{sdlc.RoleCoordinator, sdlc.RoleDeveloper, sdlc.RoleReviewer, sdlc.RoleTester} {
		if !roles[role] {
			t.Fatalf("missing builtin bot for role %s", role)
		}
	}
}
