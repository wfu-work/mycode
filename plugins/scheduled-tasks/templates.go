package main

import "github.com/wfu/mycode/sdk/plugin-go/sdui"

type taskTemplate struct {
	ID           string
	TitleZh      string
	TitleEn      string
	BadgeZh      string
	BadgeEn      string
	SummaryZh    string
	SummaryEn    string
	Kind         ScheduleKind
	ScheduleSpec string
	PromptZh     string
	PromptEn     string
	Tone         sdui.Tone
}

type schedulePreset struct {
	ID      string
	LabelZh string
	LabelEn string
	Spec    string
}

var builtinTaskTemplates = []taskTemplate{
	{
		ID:           "daily-brief",
		TitleZh:      "每日代码巡检与晨报",
		TitleEn:      "Daily Code Digest & Risk Check",
		BadgeZh:      "工作日 09:00",
		BadgeEn:      "Weekdays 09:00",
		SummaryZh:    "汇总过去 24 小时的 Git 提交、高风险改动、新增 TODO 与潜在回退点，生成一页晨报。",
		SummaryEn:    "Summarize commits from the last 24h, highlight risky diffs, new TODOs, and pending follow-ups.",
		Kind:         ScheduleCron,
		ScheduleSpec: "0 9 * * 1-5",
		PromptZh:     "请检查当前仓库过去 24 小时的 git log 与未提交变更：1）按模块汇总主要改动；2）指出可能影响稳定性的高风险变更或遗漏测试；3）列出今天建议优先处理的 3 件事，用简洁的中文 Markdown 输出。",
		PromptEn:     "Inspect git log and working tree changes from the past 24h: 1) summarize key changes by module; 2) flag risky edits or missing test coverage; 3) list top 3 priorities for today in concise Markdown.",
		Tone:         sdui.ToneAccent,
	},
	{
		ID:           "ci-health",
		TitleZh:      "核心测试与静态检查巡检",
		TitleEn:      "Core Test & Vet Health Patrol",
		BadgeZh:      "每 4 小时",
		BadgeEn:      "Every 4h",
		SummaryZh:    "定时运行核心单元测试与静态检查，全部通过时仅简要打勾，失败时输出根因与修复建议。",
		SummaryEn:    "Run core unit tests and static analysis periodically; stay quiet on green and diagnose failures on red.",
		Kind:         ScheduleEvery,
		ScheduleSpec: "4h",
		PromptZh:     "请运行当前项目的核心单元测试与静态检查（如 go test / go vet 或对应测试脚本）：若全部通过，仅用 2 句话汇报耗时与通过包数；若有失败，列出失败用例、关键报错堆栈并给出最小修复建议。",
		PromptEn:     "Run the project's core unit tests and linter/vet checks. If green, report duration and package count in 2 lines. If failing, list failing tests, root-cause clues, and minimal fix suggestions.",
		Tone:         sdui.ToneSuccess,
	},
	{
		ID:           "dep-audit",
		TitleZh:      "依赖安全与过时版本审计",
		TitleEn:      "Dependency & Security Audit",
		BadgeZh:      "每周一 10:00",
		BadgeEn:      "Mon 10:00",
		SummaryZh:    "每周巡检 go.mod / package.json 依赖更新与已知安全公告，按紧急度分级给出升级建议。",
		SummaryEn:    "Weekly scan of outdated dependencies and known advisories, grouped by urgency and breaking-change risk.",
		Kind:         ScheduleCron,
		ScheduleSpec: "0 10 * * 1",
		PromptZh:     "请检查当前仓库的依赖清单（如 go.mod / package.json）：1）识别存在已知安全风险或长期过时的直接依赖；2）区分小版本安全升级与破坏性大版本升级；3）给出可直接执行的升级命令建议（不要直接修改文件）。",
		PromptEn:     "Audit dependency manifests (e.g. go.mod / package.json): 1) identify outdated or vulnerable direct dependencies; 2) separate safe minor/patch bumps from major upgrades; 3) suggest concrete upgrade commands without editing files.",
		Tone:         sdui.ToneWarning,
	},
	{
		ID:           "branch-clean",
		TitleZh:      "PR、分支与 Worktree 清理提醒",
		TitleEn:      "PR, Branch & Worktree Hygiene",
		BadgeZh:      "每周五 17:30",
		BadgeEn:      "Fri 17:30",
		SummaryZh:    "梳理已合并但未删除的本地分支、过期 worktree 与长期未更新的改动，保持仓库整洁。",
		SummaryEn:    "List merged local branches, stale worktrees, and long-lived unmerged drafts to keep the repo tidy.",
		Kind:         ScheduleCron,
		ScheduleSpec: "30 17 * * 5",
		PromptZh:     "请检查当前仓库的本地分支、git worktree 列表与 stash 记录：1）列出已合并到主分支、可安全清理的分支；2）列出超过 7 天未活跃的 worktree 或遗忘的 stash；3）仅输出清理清单与参考命令，不要自动执行删除。",
		PromptEn:     "Inspect local branches, git worktrees, and stashes: 1) list merged branches safe to prune; 2) flag worktrees or stashes inactive for >7 days; 3) output a cleanup checklist and commands without deleting anything.",
		Tone:         sdui.ToneNeutral,
	},
	{
		ID:           "weekly-changelog",
		TitleZh:      "周报与 Changelog 自动草拟",
		TitleEn:      "Weekly Summary & Changelog Draft",
		BadgeZh:      "每周五 16:00",
		BadgeEn:      "Fri 16:00",
		SummaryZh:    "按新增功能、缺陷修复、性能优化自动整理本周提交记录，同时核对 README 文档是否同步。",
		SummaryEn:    "Group this week's commits into Features, Fixes, and Polish, and check whether docs/README need updates.",
		Kind:         ScheduleCron,
		ScheduleSpec: "0 16 * * 5",
		PromptZh:     "请汇总本周（最近 7 天）的 Git 提交记录：1）按「新增功能 / 问题修复 / 体验与架构优化」分类生成可直接发给团队的周报与 Changelog 草稿；2）检查 README 或核心文档是否有明显过时内容需要补充。",
		PromptEn:     "Summarize Git commits from the past 7 days: 1) draft a team weekly update and Changelog grouped by Features, Fixes, and Improvements; 2) check if README or docs are out of sync.",
		Tone:         sdui.ToneAccent,
	},
	{
		ID:           "oneshot-follow",
		TitleZh:      "单次延时复查与验收提醒",
		TitleEn:      "One-Shot Follow-Up Check",
		BadgeZh:      "单次 · 1 小时后",
		BadgeEn:      "Once · in 1h",
		SummaryZh:    "适合发版、迁移或长任务后 1 小时自动复查构建状态、错误日志或残留待办，执行一次即自动结束。",
		SummaryEn:    "Great for checking build/deploy health or leftover TODOs 1 hour after shipping; auto-disables after running once.",
		Kind:         ScheduleAt,
		ScheduleSpec: "+1h",
		PromptZh:     "请复查当前工作区最新的代码状态、待提交改动与近期测试/日志输出，确认刚完成的变更没有遗留报错或未清理的调试代码，并给出简明验收结论。",
		PromptEn:     "Follow up on the latest workspace status, uncommitted changes, and recent test/log output to verify no lingering errors or debug code remain, and provide a concise verification summary.",
		Tone:         sdui.ToneSuccess,
	},
}

func presetsForKind(kind ScheduleKind) []schedulePreset {
	switch kind {
	case ScheduleEvery:
		return []schedulePreset{
			{ID: "every-15m", LabelZh: "每 15 分钟", LabelEn: "Every 15m", Spec: "15m"},
			{ID: "every-30m", LabelZh: "每 30 分钟", LabelEn: "Every 30m", Spec: "30m"},
			{ID: "every-1h", LabelZh: "每 1 小时", LabelEn: "Every 1h", Spec: "1h"},
			{ID: "every-4h", LabelZh: "每 4 小时", LabelEn: "Every 4h", Spec: "4h"},
			{ID: "every-1d", LabelZh: "每天 (24h)", LabelEn: "Daily (1d)", Spec: "1d"},
		}
	case ScheduleAt:
		return []schedulePreset{
			{ID: "at-30m", LabelZh: "30 分钟后", LabelEn: "In 30m", Spec: "+30m"},
			{ID: "at-1h", LabelZh: "1 小时后", LabelEn: "In 1h", Spec: "+1h"},
			{ID: "at-3h", LabelZh: "3 小时后", LabelEn: "In 3h", Spec: "+3h"},
			{ID: "at-1800", LabelZh: "今日/明日 18:00", LabelEn: "Next 18:00", Spec: "18:00"},
			{ID: "at-0900", LabelZh: "下次 09:00", LabelEn: "Next 09:00", Spec: "09:00"},
		}
	default:
		return []schedulePreset{
			{ID: "cron-daily-9", LabelZh: "每天 09:00", LabelEn: "Daily 09:00", Spec: "0 9 * * *"},
			{ID: "cron-weekday-930", LabelZh: "工作日 09:30", LabelEn: "Weekdays 09:30", Spec: "30 9 * * 1-5"},
			{ID: "cron-weekday-18", LabelZh: "工作日 18:00", LabelEn: "Weekdays 18:00", Spec: "0 18 * * 1-5"},
			{ID: "cron-mon-10", LabelZh: "每周一 10:00", LabelEn: "Mon 10:00", Spec: "0 10 * * 1"},
			{ID: "cron-fri-17", LabelZh: "每周五 17:00", LabelEn: "Fri 17:00", Spec: "0 17 * * 5"},
			{ID: "cron-hourly", LabelZh: "每小时整点", LabelEn: "Hourly (:00)", Spec: "0 * * * *"},
		}
	}
}

func findTemplateByID(id string) (taskTemplate, bool) {
	for _, tpl := range builtinTaskTemplates {
		if tpl.ID == id {
			return tpl, true
		}
	}
	return taskTemplate{}, false
}
