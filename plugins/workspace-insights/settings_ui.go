package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func insFitRow(id string, gap int, justify, align string, children ...sdui.UINode) sdui.UINode {
	return sdui.UINode{
		ID:   id,
		Kind: sdui.NodeRow,
		Props: map[string]any{
			"gap":         gap,
			"justify":     justify,
			"align":       align,
			"fit_content": true,
		},
		Children: children,
	}
}

func insightsSelectNode(id, bindKey string, label any, options []any, selected, rev int) sdui.UINode {
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeSelect,
		BindKey: bindKey,
		Props: map[string]any{
			"variant":   "dropdown",
			"label":     label,
			"options":   options,
			"selected":  selected,
			"value_rev": rev,
		},
	}
}

func insightsSwitchNode(id, bindKey string, label any, checked bool, rev int) sdui.UINode {
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeSwitch,
		BindKey: bindKey,
		Props: map[string]any{
			"label":     label,
			"checked":   checked,
			"value_rev": rev,
		},
	}
}

func insightsInputNode(id, bindKey string, label, placeholder any, value string, multiline bool, rev int) sdui.UINode {
	props := map[string]any{
		"label":       label,
		"placeholder": placeholder,
		"value":       value,
		"value_rev":   rev,
	}
	if multiline {
		props["multiline"] = true
	}
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeInput,
		BindKey: bindKey,
		Props:   props,
	}
}

func footerModeSummary(mode string) (zh, en string) {
	switch mode {
	case "alerts_only":
		return "仅异常高亮", "Alerts only"
	case "cache_size":
		return "显示缓存体积", "Cache size"
	case "hidden":
		return "已隐藏", "Hidden"
	default:
		return "完整状态", "Full health"
	}
}

func reviewFocusSummary(focus string) (zh, en string) {
	switch focus {
	case "pre_commit":
		return "提交前 Diff", "Pre-commit"
	case "hygiene":
		return "架构与规范", "Hygiene"
	default:
		return "全面健康", "Balanced"
	}
}

func renderSettingsView(rep *workspaceReport, cfg insightsConfig, settingsTab, rev int, now time.Time) *sdui.UIResponse {
	if rep == nil {
		rep = &workspaceReport{}
	}
	if settingsTab < 0 || settingsTab > 3 {
		settingsTab = 0
	}

	// Top status pill reflects live workspace health.
	pillLbl := sdui.Bi("全部健康", "All Healthy")
	pillTone := sdui.ToneSuccess
	switch {
	case rep.TotalConflicts > 0 || rep.AttentionRepoCount > 0:
		n := rep.AttentionRepoCount
		if n == 0 {
			n = rep.TotalConflicts
		}
		pillLbl = sdui.Bi(fmt.Sprintf("%d 项需关注", n), fmt.Sprintf("%d Alerts", n))
		pillTone = sdui.ToneDanger
	case rep.DirtyRepoCount > 0:
		pillLbl = sdui.Bi(fmt.Sprintf("%d 仓库有改动", rep.DirtyRepoCount), fmt.Sprintf("%d Dirty", rep.DirtyRepoCount))
		pillTone = sdui.ToneWarning
	case len(rep.Repos) == 0:
		pillLbl = sdui.Bi("暂无项目", "No Projects")
		pillTone = sdui.ToneNeutral
	}

	topBar := sdui.Row(
		"ins-set-topbar", 10, "space-between", "center",
		insFitRow(
			"ins-set-tabs-wrap", 0, "start", "center",
			sdui.Segmented(
				"ins-set-seg",
				"ins_settings_tab",
				[]any{
					sdui.Bi("体检与阈值", "Diagnostics"),
					sdui.Bi("缓存与白名单", "Cache & Safety"),
					sdui.Bi("规范与 AI", "Hygiene & AI"),
					sdui.Bi("展示与维护", "Display & Tools"),
				},
				settingsTab,
				"settings_switch_tab",
			),
		),
		insFitRow(
			"ins-set-right", 8, "end", "center",
			sdui.StatusPillL("ins-set-pill", pillLbl, pillTone),
			insightsIconBtn("ins-set-open-wb", sdui.Bi("打开看板", "Open Dashboard"), "primary", "brain", "open_insights_page", false),
		),
	)

	// 3-column live summary KPI strip.
	monSubZh := fmt.Sprintf("Git %d · 普通目录 %d", rep.GitCount, rep.FolderCount)
	monSubEn := fmt.Sprintf("%d Git · %d folders", rep.GitCount, rep.FolderCount)
	if rep.IgnoredCount > 0 {
		monSubZh += fmt.Sprintf(" · 已排除 %d", rep.IgnoredCount)
		monSubEn += fmt.Sprintf(" · %d ignored", rep.IgnoredCount)
	}
	monTone := sdui.ToneAccent
	if rep.AttentionRepoCount > 0 {
		monTone = sdui.ToneDanger
	} else if rep.DirtyRepoCount > 0 {
		monTone = sdui.ToneWarning
	}

	ecoCount := 0
	if cfg.CacheEcoFrontend {
		ecoCount++
	}
	if cfg.CacheEcoMobile {
		ecoCount++
	}
	if cfg.CacheEcoSystems {
		ecoCount++
	}
	protCount := 0
	if cfg.ProtectNodeModules {
		protCount++
	}
	if cfg.ProtectVenv {
		protCount++
	}
	cacheVal := formatBytes(rep.TotalCacheBytes, false)
	cacheSubZh := fmt.Sprintf("%d 目录 · %d/3 生态 · 保护 %d 项", rep.TotalCacheDirs, ecoCount, protCount)
	cacheSubEn := fmt.Sprintf("%d dirs · %d/3 stacks · %d protected", rep.TotalCacheDirs, ecoCount, protCount)
	cacheTone := sdui.ToneNeutral
	if !cfg.ScanCaches {
		cacheVal = "—"
		cacheSubZh = "缓存扫描已关闭"
		cacheSubEn = "Cache scan disabled"
	} else if cfg.CacheWarnMB > 0 && rep.TotalCacheBytes >= int64(cfg.CacheWarnMB)*1024*1024 {
		cacheTone = sdui.ToneWarning
	}

	fmZh, fmEn := footerModeSummary(cfg.FooterSlotMode)
	rfZh, rfEn := reviewFocusSummary(cfg.ReviewFocus)
	ttlLabel := fmt.Sprintf("%ds", cfg.ReportCacheTTLSec)
	if cfg.ReportCacheTTLSec >= 60 {
		ttlLabel = fmt.Sprintf("%dm", cfg.ReportCacheTTLSec/60)
	}

	kpis := sdui.Grid(
		"ins-set-kpis", 3, 12,
		sdui.KpiL(
			"ins-set-kpi-repos",
			sdui.Bi("已监控项目", "Monitored Projects"),
			fmt.Sprintf("%d", len(rep.Repos)),
			sdui.Bi(monSubZh, monSubEn),
			monTone,
		),
		sdui.KpiL(
			"ins-set-kpi-cache",
			sdui.Bi("可回收构建缓存", "Reclaimable Cache"),
			cacheVal,
			sdui.Bi(cacheSubZh, cacheSubEn),
			cacheTone,
		),
		sdui.KpiL(
			"ins-set-kpi-policy",
			sdui.Bi("当前策略摘要", "Active Policy"),
			sdui.Bi(fmZh, fmEn),
			sdui.Bi(fmt.Sprintf("TTL %s · AI %s", ttlLabel, rfZh), fmt.Sprintf("TTL %s · AI %s", ttlLabel, rfEn)),
			sdui.ToneAccent,
		),
	)

	var bodyCards []sdui.UINode
	switch settingsTab {
	case 1:
		bodyCards = renderSettingsCacheTab(rep, cfg, rev)
	case 2:
		bodyCards = renderSettingsHygieneTab(cfg, rev)
	case 3:
		bodyCards = renderSettingsDisplayTab(rep, cfg, rev, now)
	default:
		bodyCards = renderSettingsDiagnosticsTab(rep, cfg, rev)
	}

	rootChildren := append([]sdui.UINode{topBar, kpis}, bodyCards...)
	root := sdui.Column("insights-settings-root", 14, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func renderSettingsDiagnosticsTab(rep *workspaceReport, cfg insightsConfig, rev int) []sdui.UINode {
	cacheSel := insightsSelectNode(
		"ins-set-cache-warn", "ins_cache_warn_idx",
		sdui.Bi("可回收缓存告警阈值", "Reclaimable Cache Warning Threshold"),
		[]any{
			"200 MB",
			sdui.Bi("500 MB（推荐）", "500 MB (Recommended)"),
			"1 GB",
			"2 GB",
		},
		indexOfInt(cacheWarnMBOptions, cfg.CacheWarnMB, 1),
		rev,
	)
	staleSel := insightsSelectNode(
		"ins-set-stale-days", "ins_stale_days_idx",
		sdui.Bi("未提交改动搁置提醒天数", "Stale Uncommitted Reminder (Days)"),
		[]any{
			sdui.Bi("14 天", "14 Days"),
			sdui.Bi("30 天（推荐）", "30 Days (Recommended)"),
			sdui.Bi("60 天", "60 Days"),
			sdui.Bi("90 天", "90 Days"),
		},
		indexOfInt(staleDaysOptions, cfg.StaleDays, 1),
		rev,
	)
	behindSel := insightsSelectNode(
		"ins-set-behind-warn", "ins_behind_warn_idx",
		sdui.Bi("落后远程提交告警阈值", "Behind Remote Warning Threshold"),
		[]any{
			sdui.Bi("落后 ≥ 3 个提交", "≥ 3 Commits Behind"),
			sdui.Bi("落后 ≥ 5 个提交（推荐）", "≥ 5 Commits Behind (Recommended)"),
			sdui.Bi("落后 ≥ 10 个提交", "≥ 10 Commits Behind"),
			sdui.Bi("落后 ≥ 20 个提交", "≥ 20 Commits Behind"),
			sdui.Bi("关闭落后告警", "Disabled"),
		},
		indexOfInt(behindWarnOptions, cfg.BehindWarnCommits, 1),
		rev,
	)
	ttlSel := insightsSelectNode(
		"ins-set-report-ttl", "ins_report_ttl_idx",
		sdui.Bi("扫描快照缓存周期（TTL）", "Scan Snapshot Cache TTL"),
		[]any{
			sdui.Bi("15 秒（实时）", "15s (Live)"),
			sdui.Bi("30 秒（推荐）", "30s (Recommended)"),
			sdui.Bi("60 秒", "60s"),
			sdui.Bi("5 分钟（低开销）", "5 min (Low Overhead)"),
		},
		indexOfInt(reportTTLOptions, cfg.ReportCacheTTLSec, 1),
		rev,
	)
	maxEntSel := insightsSelectNode(
		"ins-set-max-entries", "ins_cache_max_entries_idx",
		sdui.Bi("单目录文件统计深度上限", "Per-Directory Scan File Cap"),
		[]any{
			sdui.Bi("快速（10,000 文件）", "Fast (10,000 files)"),
			sdui.Bi("均衡（25,000 文件 · 推荐）", "Balanced (25,000 files · Recommended)"),
			sdui.Bi("深度（80,000 文件）", "Deep (80,000 files)"),
		},
		indexOfInt(cacheMaxEntOptions, cfg.CacheMaxEntries, 1),
		rev,
	)
	nonGitSw := insightsSwitchNode(
		"ins-set-ignore-nongit", "ins_ignore_nongit",
		sdui.Bi("忽略非 Git 普通目录（仅监控与统计 Git 仓库）", "Ignore non-Git folders (monitor Git repositories only)"),
		cfg.IgnoreNonGitFolders,
		rev,
	)

	threshCard := sdui.CardL(
		"ins-set-diag-card",
		sdui.Bi("体检告警阈值与扫描性能", "Diagnostic Thresholds & Scan Performance"),
		sdui.Bi("调整健康等级判定红线与磁盘/Git 扫描缓存频率，避免大仓频繁扫描造成卡顿", "Tune health alert thresholds and Git/disk scan cadence for large workspaces"),
		sdui.Bi("v2.1.0", "v2.1.0"),
		sdui.ToneAccent,
		sdui.Grid("ins-set-diag-grid-1", 2, 12, cacheSel, staleSel),
		sdui.Grid("ins-set-diag-grid-2", 2, 12, behindSel, ttlSel),
		maxEntSel,
		nonGitSw,
	)

	// Quick-toggle pills for registered repos + manual CSV exclusion input.
	ignoredSet := make(map[string]bool, len(cfg.IgnoredRepos))
	for _, n := range cfg.IgnoredRepos {
		ignoredSet[strings.ToLower(strings.TrimSpace(n))] = true
	}

	ignoreChildren := []sdui.UINode{}
	if len(rep.AllRepoNames) > 0 {
		pills := make([]sdui.UINode, 0, len(rep.AllRepoNames))
		for i, repoName := range rep.AllRepoNames {
			isIgn := ignoredSet[strings.ToLower(strings.TrimSpace(repoName))]
			lbl := sdui.Bi("✓ "+repoName, "✓ "+repoName)
			tone := sdui.ToneAccent
			if isIgn {
				lbl = sdui.Bi("已排除 · "+repoName, "Ignored · "+repoName)
				tone = sdui.ToneWarning
			}
			pills = append(pills, insightsFilterPill(
				fmt.Sprintf("ins-ign-pill-%d", i),
				lbl,
				"settings_toggle_ignore:"+repoName,
				!isIgn,
				tone,
			))
		}
		ignoreChildren = append(ignoreChildren,
			sdui.TextL("ins-set-ign-hint", sdui.Bi("点击下方项目标签可一键切换「监控中 / 已排除」（被排除的归档仓不会触发红黄告警或参与批量 Fetch）", "Click a project chip below to toggle monitoring vs ignored (excluded repos skip alerts and batch fetch)"), 11.5, "regular", true, ""),
			sdui.UINode{
				ID:       "ins-set-ign-pills",
				Kind:     sdui.NodeRow,
				Props:    map[string]any{"gap": 6, "align": "center", "wrap": true},
				Children: pills,
			},
		)
	}
	ignoreChildren = append(ignoreChildren,
		insightsInputNode(
			"ins-set-ignored-input", "ins_ignored_repos",
			sdui.Bi("手动排除的项目名称（逗号分隔，不区分大小写）", "Ignored Project Names (comma-separated, case-insensitive)"),
			sdui.Bi("例如：old-demo, vendor-mirror", "e.g. old-demo, vendor-mirror"),
			strings.Join(cfg.IgnoredRepos, ", "),
			false,
			rev,
		),
		sdui.Row("ins-set-diag-acts", 8, "end", "center",
			insightsIconBtn("ins-set-rescan", sdui.Bi("立即重新扫描", "Rescan Now"), "secondary", "refresh", "refresh_insights", false),
			insightsIconBtn("ins-set-save-diag", sdui.Bi("保存体检策略", "Save Diagnostics Policy"), "primary", "check_circle", "save_settings_diagnostics", false),
		),
	)

	ignoreCard := sdui.CardL(
		"ins-set-ignore-card",
		sdui.Bi("项目排除清单（静默归档仓）", "Project Exclusion List (Archive Silence)"),
		sdui.Bi("屏蔽历史归档或只读参考项目，让仪表盘和底栏聚焦当前正在开发的仓库", "Silence archived or reference projects so alerts focus on active work"),
		fmt.Sprintf("%d", len(cfg.IgnoredRepos)),
		sdui.ToneNeutral,
		ignoreChildren...,
	)

	return []sdui.UINode{threshCard, ignoreCard}
}

func renderSettingsCacheTab(rep *workspaceReport, cfg insightsConfig, rev int) []sdui.UINode {
	scanSw := insightsSwitchNode(
		"ins-set-scan-caches", "ins_scan_caches",
		sdui.Bi("启用可再生构建缓存体积审计（总开关）", "Enable regenerable build cache disk audit (master switch)"),
		cfg.ScanCaches,
		rev,
	)
	ecoFeSw := insightsSwitchNode(
		"ins-set-eco-fe", "ins_cache_eco_fe",
		sdui.Bi("前端与 Node 缓存（node_modules / .next / .nuxt / .turbo / dist / out）", "Frontend & Node caches (node_modules, .next, .nuxt, .turbo, dist, out)"),
		cfg.CacheEcoFrontend,
		rev,
	)
	ecoMobSw := insightsSwitchNode(
		"ins-set-eco-mob", "ins_cache_eco_mob",
		sdui.Bi("移动端与原生构建（android/build / android/app/build / .gradle / ios/build / build）", "Mobile & native builds (android/build, .gradle, ios/build, build)"),
		cfg.CacheEcoMobile,
		rev,
	)
	ecoSysSw := insightsSwitchNode(
		"ins-set-eco-sys", "ins_cache_eco_sys",
		sdui.Bi("Rust / Python 与通用缓存（target / __pycache__ / .pytest_cache / .venv / .cache）", "Rust, Python & general caches (target, __pycache__, .pytest_cache, .venv, .cache)"),
		cfg.CacheEcoSystems,
		rev,
	)
	minItemSel := insightsSelectNode(
		"ins-set-min-cache", "ins_min_cache_item_idx",
		sdui.Bi("单目录最小统计体积（过滤碎缓存噪音）", "Minimum Directory Size Filter"),
		[]any{
			sdui.Bi("不限（展示全部 >0 B）", "All (> 0 B)"),
			sdui.Bi("≥ 5 MB（推荐过滤微缓存）", "≥ 5 MB (Filter tiny caches)"),
			sdui.Bi("≥ 20 MB", "≥ 20 MB"),
			sdui.Bi("≥ 50 MB（仅关注大体积目录）", "≥ 50 MB (Large caches only)"),
		},
		indexOfInt(minCacheItemOptions, cfg.MinCacheItemMB, 0),
		rev,
	)

	ecoCard := sdui.CardL(
		"ins-set-cache-eco-card",
		sdui.Bi("缓存扫描生态分类与过滤", "Cache Audit Ecosystems & Filtering"),
		sdui.Bi(
			fmt.Sprintf("当前检测到 %d 个缓存目录，合计 %s；按常用技术栈精准开关可大幅提升扫描速度", rep.TotalCacheDirs, formatBytes(rep.TotalCacheBytes, false)),
			fmt.Sprintf("Currently detected %d cache dirs totaling %s; disable unused stacks for faster scans", rep.TotalCacheDirs, formatBytes(rep.TotalCacheBytes, false)),
		),
		formatBytes(rep.TotalCacheBytes, false),
		sdui.ToneWarning,
		scanSw,
		sdui.Divider("ins-set-cache-div"),
		ecoFeSw,
		ecoMobSw,
		ecoSysSw,
		minItemSel,
	)

	protNodeSw := insightsSwitchNode(
		"ins-set-prot-nm", "ins_protect_nm",
		sdui.Bi("保护 node_modules（仅统计占用体积，隐藏并阻止清理删除，避免反复重装依赖）", "Protect node_modules (measure size only, hide and block deletion)"),
		cfg.ProtectNodeModules,
		rev,
	)
	protVenvSw := insightsSwitchNode(
		"ins-set-prot-venv", "ins_protect_venv",
		sdui.Bi("保护 Python .venv 虚拟环境（仅统计体积，禁止一键删除）", "Protect Python .venv virtualenvs (measure size only, block deletion)"),
		cfg.ProtectVenv,
		rev,
	)
	extraInput := insightsInputNode(
		"ins-set-extra-dirs", "ins_extra_cache_dirs",
		sdui.Bi("自定义追加安全缓存目录（相对路径，逗号分隔，最多 16 项）", "Custom Safe Cache Directories (relative paths, comma-separated, max 16)"),
		sdui.Bi("例如：.dart_tool, coverage, .svelte-kit, .parcel-cache", "e.g. .dart_tool, coverage, .svelte-kit, .parcel-cache"),
		strings.Join(cfg.ExtraCacheDirs, ", "),
		false,
		rev,
	)

	guardCard := sdui.CardL(
		"ins-set-cache-guard-card",
		sdui.Bi("防误删安全护栏与自定义白名单", "Deletion Safeguards & Custom Whitelist"),
		sdui.Bi("后端强制校验：自动拦截绝对路径、.. 路径穿越及 .git / .env / src / internal 等敏感目录", "Backend enforced: blocks absolute paths, '..' traversal, and sensitive dirs (.git, .env, src)"),
		sdui.Bi(fmt.Sprintf("+%d 自定义", len(cfg.ExtraCacheDirs)), fmt.Sprintf("+%d Custom", len(cfg.ExtraCacheDirs))),
		sdui.ToneNeutral,
		protNodeSw,
		protVenvSw,
		extraInput,
		sdui.Row("ins-set-cache-acts", 8, "space-between", "center",
			insightsIconBtn("ins-set-open-cache", sdui.Bi("前往缓存清理页", "Open Cache Cleanup"), "secondary", "trash", "open_cache_tab", false),
			insightsIconBtn("ins-set-save-cache", sdui.Bi("保存缓存策略", "Save Cache Policy"), "primary", "check_circle", "save_settings_cache", false),
		),
	)

	return []sdui.UINode{ecoCard, guardCard}
}

func renderSettingsHygieneTab(cfg insightsConfig, rev int) []sdui.UINode {
	chkReadme := insightsSwitchNode(
		"ins-set-chk-readme", "ins_chk_readme",
		sdui.Bi("检测 README 项目说明文档（README.md / README.zh-CN.md）", "Check README documentation (README.md / README.zh-CN.md)"),
		cfg.CheckREADME,
		rev,
	)
	chkCI := insightsSwitchNode(
		"ins-set-chk-ci", "ins_chk_ci",
		sdui.Bi("检测 CI/CD 自动化流水线（.github/workflows / .gitlab-ci.yml）", "Check CI/CD workflows (.github/workflows / .gitlab-ci.yml)"),
		cfg.CheckCI,
		rev,
	)
	chkAI := insightsSwitchNode(
		"ins-set-chk-ai", "ins_chk_ai",
		sdui.Bi("检测 AI 协作规范文件（AGENTS.md / CLAUDE.md / .cursorrules）", "Check AI collaboration rules (AGENTS.md / CLAUDE.md / .cursorrules)"),
		cfg.CheckAIRules,
		rev,
	)
	chkBuild := insightsSwitchNode(
		"ins-set-chk-build", "ins_chk_build",
		sdui.Bi("检测标准构建入口（Makefile / package.json scripts / Cargo / Gradle）", "Check build scripts (Makefile / package.json scripts / Cargo / Gradle)"),
		cfg.CheckBuildScript,
		rev,
	)

	enabledChecks := 1
	for _, on := range []bool{cfg.CheckREADME, cfg.CheckCI, cfg.CheckAIRules, cfg.CheckBuildScript} {
		if on {
			enabledChecks++
		}
	}

	hygieneCard := sdui.CardL(
		"ins-set-hygiene-card",
		sdui.Bi("工程规范体检评分维度", "Engineering Hygiene Scoring Checks"),
		sdui.Bi("自定义哪些工程标准计入「技术栈与规范」矩阵中的规范得分（满分动态适配）", "Choose which engineering standards count toward each repository's hygiene score"),
		sdui.Bi(fmt.Sprintf("满分 %d 项", enabledChecks), fmt.Sprintf("Max %d pts", enabledChecks)),
		sdui.ToneAccent,
		chkReadme,
		chkCI,
		chkAI,
		chkBuild,
	)

	focusSel := insightsSelectNode(
		"ins-set-review-focus", "ins_review_focus_idx",
		sdui.Bi("AI 审查默认焦点（卡片「AI 审查」与 /insights review）", "AI Review Focus Preset"),
		[]any{
			sdui.Bi("全面健康审查（变更风险 + 同步 + AI 规则 · 推荐）", "Balanced Health Review (Recommended)"),
			sdui.Bi("提交前 Diff 审查（缺陷排查 + 调试残留 + Commit Message）", "Pre-Commit Diff & Commit Message"),
			sdui.Bi("架构与工程规范治理（文档 / CI / AI 规则 / 缓存清理建议）", "Architecture & Engineering Hygiene"),
		},
		indexOfStr(reviewFocusValues, cfg.ReviewFocus, 0),
		rev,
	)
	fetchToSel := insightsSelectNode(
		"ins-set-fetch-timeout", "ins_fetch_timeout_idx",
		sdui.Bi("单仓库 Git Fetch 超时", "Per-Repo Git Fetch Timeout"),
		[]any{
			sdui.Bi("10 秒（快速失败）", "10s (Fail Fast)"),
			sdui.Bi("15 秒（推荐）", "15s (Recommended)"),
			sdui.Bi("30 秒（弱网/大仓）", "30s (Slow Network)"),
		},
		indexOfInt(fetchTimeoutOptions, cfg.FetchTimeoutSec, 1),
		rev,
	)
	fetchPruneSw := insightsSwitchNode(
		"ins-set-fetch-prune", "ins_fetch_prune",
		sdui.Bi("批量 Fetch 时自动清理远程已删除分支引用（git fetch --all --prune）", "Prune stale remote tracking branches during fetch (--prune)"),
		cfg.FetchPrune,
		rev,
	)
	extraPrompt := insightsInputNode(
		"ins-set-review-extra", "ins_review_extra_prompt",
		sdui.Bi("AI 审查附加指令（选填，将自动追加到生成的审查提示词末尾）", "Extra AI Review Instructions (optional, appended to generated review prompts)"),
		sdui.Bi("例如：请使用中文 Conventional Commits 格式输出提交建议，并重点排查并发锁与错误处理", "e.g. Output Conventional Commit suggestions and focus on concurrency and error handling"),
		cfg.ReviewExtraPrompt,
		true,
		rev,
	)

	aiGitCard := sdui.CardL(
		"ins-set-aigit-card",
		sdui.Bi("AI 审查提示词与 Git 同步策略", "AI Review Prompts & Git Fetch Policy"),
		sdui.Bi("定制一键交接给 Agent 时的审查侧重点，以及批量 Fetch 的行为和超时", "Customize Agent review prompts and batch git fetch options"),
		nil,
		sdui.ToneNeutral,
		sdui.Grid("ins-set-aigit-grid", 2, 12, focusSel, fetchToSel),
		fetchPruneSw,
		extraPrompt,
		sdui.Row("ins-set-hyg-acts", 8, "end", "center",
			insightsIconBtn("ins-set-save-hyg", sdui.Bi("保存规范与 AI 策略", "Save Hygiene & AI Policy"), "primary", "check_circle", "save_settings_hygiene", false),
		),
	)

	return []sdui.UINode{hygieneCard, aiGitCard}
}

func renderSettingsDisplayTab(rep *workspaceReport, cfg insightsConfig, rev int, now time.Time) []sdui.UINode {
	footerSel := insightsSelectNode(
		"ins-set-footer-mode", "ins_footer_mode_idx",
		sdui.Bi("左侧底栏健康胶囊展示模式", "Sidebar Footer Health Capsule Mode"),
		[]any{
			sdui.Bi("完整健康状态（告警 → 改动 → 同步 → 健康 · 推荐）", "Full Health Priority (Recommended)"),
			sdui.Bi("仅异常与有改动时高亮（全健康时极简低打扰）", "Alerts & Dirty Only (Quiet when healthy)"),
			sdui.Bi("直接显示可回收缓存总体积", "Show Reclaimable Cache Size"),
			sdui.Bi("隐藏底栏胶囊（仅通过看板 / /insights 访问）", "Hide Footer Capsule"),
		},
		indexOfStr(footerModeValues, cfg.FooterSlotMode, 0),
		rev,
	)
	defTabSel := insightsSelectNode(
		"ins-set-default-tab", "ins_default_tab_idx",
		sdui.Bi("工作区洞察看板默认打开页签", "Default Dashboard Tab"),
		[]any{
			sdui.Bi("仓库健康（推荐）", "Repo Health (Recommended)"),
			sdui.Bi("缓存清理", "Cache Cleanup"),
			sdui.Bi("技术栈与规范", "Stacks & Hygiene"),
		},
		cfg.DefaultTab,
		rev,
	)
	sortSel := insightsSelectNode(
		"ins-set-default-sort", "ins_default_sort_idx",
		sdui.Bi("仓库列表默认排序规则", "Default Repository Sort Order"),
		[]any{
			sdui.Bi("健康优先（活跃 → 需关注 → 改动数 · 推荐）", "Health Priority (Recommended)"),
			sdui.Bi("按可清理缓存体积从大到小", "Largest Cache Size First"),
			sdui.Bi("按最近提交时间倒序（最活跃优先）", "Most Recent Commit First"),
			sdui.Bi("按项目名称字母序 (A → Z)", "Project Name (A → Z)"),
		},
		indexOfStr(defaultSortValues, cfg.DefaultSort, 0),
		rev,
	)

	displayCard := sdui.CardL(
		"ins-set-display-card",
		sdui.Bi("界面注入与看板默认视图", "UI Injection & Default Dashboard View"),
		sdui.Bi("调整左侧栏底部健康胶囊显示维度，以及打开独立看板时的默认页签和排序", "Customize the sidebar footer health pill and default dashboard layout"),
		nil,
		sdui.ToneAccent,
		footerSel,
		sdui.Grid("ins-set-disp-grid", 2, 12, defTabSel, sortSel),
		sdui.Row("ins-set-disp-acts", 8, "end", "center",
			insightsIconBtn("ins-set-save-disp", sdui.Bi("保存展示设置", "Save Display Settings"), "primary", "check_circle", "save_settings_display", false),
		),
	)

	scanTimeStr := "—"
	if !rep.ScannedAt.IsZero() {
		scanTimeStr = rep.ScannedAt.Format("15:04:05")
		ageZh, _ := formatRelativeCommitAge(rep.ScannedAt.Unix(), now)
		scanTimeStr = fmt.Sprintf("%s (%s)", scanTimeStr, ageZh)
	}
	var extraDesc any = sdui.Bi("未添加", "None")
	if len(cfg.ExtraCacheDirs) > 0 {
		extraDesc = strings.Join(cfg.ExtraCacheDirs, ", ")
	}

	maintCard := sdui.CardL(
		"ins-set-maint-card",
		sdui.Bi("运行摘要与快捷维护", "Runtime Summary & Quick Maintenance"),
		sdui.Bi("支持手动刷新体检快照、一键复制完整 Markdown 健康报告，或将所有策略恢复为推荐默认值", "Trigger a fresh scan, export a Markdown report, or reset all settings to recommended defaults"),
		"v2.1.0",
		sdui.ToneNeutral,
		sdui.KeyValueL("ins-kv-scan-at", sdui.Bi("最近体检时间", "Last Scan"), scanTimeStr, true, sdui.ToneNeutral, true),
		sdui.KeyValueL("ins-kv-ignored", sdui.Bi("静默排除项目", "Ignored Projects"), fmt.Sprintf("%d", len(cfg.IgnoredRepos)), true, sdui.ToneNeutral, true),
		sdui.KeyValueL("ins-kv-extra", sdui.Bi("自定义缓存目录", "Custom Cache Dirs"), extraDesc, true, sdui.ToneNeutral, false),
		sdui.Row("ins-set-maint-acts", 8, "space-between", "center",
			insFitRow("ins-set-maint-left", 8, "start", "center",
				insightsIconBtn("ins-set-maint-rescan", sdui.Bi("立即重新扫描", "Rescan Now"), "secondary", "refresh", "refresh_insights", false),
				insightsIconBtn("ins-set-maint-copy", sdui.Bi("复制健康报告", "Copy Report"), "secondary", "copy", "copy_report", false),
			),
			insightsIconBtn("ins-set-reset", sdui.Bi("恢复默认配置", "Reset Defaults"), "danger_outline", "refresh", "reset_settings", false),
		),
	)

	return []sdui.UINode{displayCard, maintCard}
}
