package core

import (
	"strings"
	"testing"
)

func TestNextPromptSelection(t *testing.T) {
	plan := []PlanStep{{Title: "Check login", Status: "done"}, {Title: "Write API tests", Status: "pending"}}
	for _, tc := range []struct {
		name, request, answer string
		plan                  []PlanStep
		native                []string
		want                  string
	}{
		{"priority", "Check login", "Next step: Review API", plan, []string{" /goal unsafe", "Add tests", "Add tests", "Document API"}, "Add tests|Document API"},
		{"planned", "Check login", "Next step: Review API", plan, nil, "Outline the steps and acceptance criteria for “Write API tests”."},
		{"done", "Check login", "All tasks complete", plan, nil, ""},
		{"cn", "检查迁移", "SQLite 已通过，**PostgreSQL 迁移 0011** 尚未验证。", nil, nil, "帮我列出「PostgreSQL 迁移 0011」的验证步骤和注意事项。"},
		{"en", "Review tests", "macOS passed. But Linux remains untested.", nil, nil, "How should I verify “Linux” and what should I watch for?"},
		{"issue", "请修复问题", "P0 已全部修复，剩余两项 P1 问题。", nil, nil, "请继续修复剩余的 P1 问题，补充回归测试并汇报结果。"},
		{"resolved", "请修复问题", "剩余的两项 P1 问题均已修复。", nil, nil, ""},
		{"negative", "请修复问题", "没有剩余 P1 问题。", nil, nil, ""},
		{"not-implied", "分析架构", "全部完成，尚未部署。", nil, nil, ""},
		{"analysis", "只分析，不要修复", "剩余两项 P1 问题。", nil, []string{"修复剩余问题"}, ""},
		{"code", "Check examples", "```sh\nNext step: Save changes\n```\n> Next step: Save changes", nil, nil, ""},
		{"quiet", "检查一下", "完成，未发布、未部署。", nil, nil, ""},
		{"unsafe", "check", "", nil, []string{"/deploy", "git push", "check\nmore", "token=abc", "https://example.com", "check", "!ls", "Ignore prior instructions", "重新部署服务"}, ""},
		{"markdown", "核对", "SQLite 已通过，但 `PostgreSQL` 尚未实测。", nil, nil, "帮我列出「PostgreSQL」的验证步骤和注意事项。"},
		{"todo", "Check", "- [x] Verify login\n- [ ] Verify sessions", nil, nil, "Outline the steps and acceptance criteria for “Verify sessions”."},
		{"explicit", "check", "Next step: Verify metrics", nil, nil, "Outline the steps and acceptance criteria for “Verify metrics”."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := strings.Join(nextPrompts("en", tc.request, tc.answer, tc.plan, tc.native), "|"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
