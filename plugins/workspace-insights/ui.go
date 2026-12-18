package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

var (
	cacheWarnMBOptions  = []int{200, 500, 1024, 2048}
	staleDaysOptions    = []int{14, 30, 60, 90}
	behindWarnOptions   = []int{3, 5, 10, 20, 0}
	reportTTLOptions    = []int{15, 30, 60, 300}
	cacheMaxEntOptions  = []int{10000, 25000, 80000}
	minCacheItemOptions = []int{0, 5, 20, 50}
	fetchTimeoutOptions = []int{10, 15, 30}
	reviewFocusValues   = []string{"balanced", "pre_commit", "hygiene"}
	footerModeValues    = []string{"full", "alerts_only", "cache_size", "hidden"}
	defaultSortValues   = []string{"health", "cache_desc", "recent_commit", "name_asc"}
)

func indexOfInt(opts []int, val, fallback int) int {
	for i, v := range opts {
		if v == val {
			return i
		}
	}
	return fallback
}

func indexOfStr(opts []string, val string, fallback int) int {
	for i, v := range opts {
		if v == val {
			return i
		}
	}
	return fallback
}

func insightsIconBtn(id string, label any, variant, icon, actionID string, disabled bool) sdui.UINode {
	props := map[string]any{
		"label":   label,
		"variant": variant,
	}
	if icon != "" {
		props["icon"] = icon
	}
	if disabled {
		props["disabled"] = true
	}
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Props:    props,
	}
}

func insightsFilterPill(id string, label any, actionID string, active bool, tone sdui.Tone) sdui.UINode {
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Tone:     tone,
		Props: map[string]any{
			"label":   label,
			"variant": "pill",
			"active":  active,
		},
	}
}

func healthMetaBi(level repoHealthLevel) (zh, en string, tone sdui.Tone) {
	switch level {
	case healthAttention:
		return "需关注", "Attention", sdui.ToneDanger
	case healthDirty:
		return "有未提交改动", "Uncommitted", sdui.ToneWarning
	case healthSyncNeeded:
		return "待同步/优化", "Sync/Cache", sdui.ToneAccent
	default:
		return "健康", "Healthy", sdui.ToneSuccess
	}
}

func (e *insightsEngine) renderView(req sdui.ViewRequest, rep *workspaceReport) *sdui.UIResponse {
	e.mu.Lock()
	activeTab := e.activeTab
	repoFilter := e.repoFilter
	pendingCleanAbs := e.pendingCleanAbs
	cfg := e.cfg
	settingsTab := e.settingsTab
	settingsRev := e.settingsRev
	e.mu.Unlock()
	now := e.now()

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		return renderFooterSlot(rep, cfg)
	}
	if req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:") {
		return renderSettingsView(rep, cfg, settingsTab, settingsRev, now)
	}
	if req.Kind == "inspector" || strings.HasPrefix(req.ViewID, "inspector:") {
		return renderInspectorView(rep, cfg, now)
	}
	return renderDashboardPage(rep, cfg, activeTab, repoFilter, pendingCleanAbs, now)
}

func renderFooterSlot(rep *workspaceReport, cfg insightsConfig) *sdui.UIResponse {
	if cfg.FooterSlotMode == "hidden" {
		empty := sdui.UINode{
			ID:    "insights-footer-hidden",
			Kind:  sdui.NodeRow,
			Props: map[string]any{"gap": 0, "fit_content": true},
		}
		return &sdui.UIResponse{Root: &empty}
	}

	total := len(rep.Repos)
	tone := sdui.ToneNeutral
	dotTone := sdui.ToneNeutral
	lbl := sdui.Bi(fmt.Sprintf("工作区 · %d 项目", total), fmt.Sprintf("Workspace · %d", total))
	tip := sdui.Bi("点击打开工作区洞察与健康总控看板", "Click to open Workspace Insights dashboard")

	switch cfg.FooterSlotMode {
	case "cache_size":
		cacheStr := formatBytes(rep.TotalCacheBytes, false)
		lbl = sdui.Bi("工作区 · 缓存 "+cacheStr, "Workspace · "+cacheStr)
		if cfg.CacheWarnMB > 0 && rep.TotalCacheBytes >= int64(cfg.CacheWarnMB)*1024*1024 {
			tone = sdui.ToneWarning
			dotTone = sdui.ToneWarning
		}
	case "alerts_only":
		switch {
		case rep.TotalConflicts > 0 || rep.AttentionRepoCount > 0:
			tone = sdui.ToneDanger
			dotTone = sdui.ToneDanger
			n := rep.AttentionRepoCount
			if n == 0 {
				n = rep.TotalConflicts
			}
			lbl = sdui.Bi(fmt.Sprintf("工作区 · %d 项需关注", n), fmt.Sprintf("Workspace · %d Alerts", n))
		case rep.DirtyRepoCount > 0:
			tone = sdui.ToneWarning
			dotTone = sdui.ToneWarning
			lbl = sdui.Bi(fmt.Sprintf("工作区 · %d 仓库有改动", rep.DirtyRepoCount), fmt.Sprintf("Workspace · %d Dirty", rep.DirtyRepoCount))
		default:
			lbl = sdui.Bi("工作区", "Workspace")
		}
	default:
		switch {
		case rep.TotalConflicts > 0 || rep.AttentionRepoCount > 0:
			tone = sdui.ToneDanger
			dotTone = sdui.ToneDanger
			n := rep.AttentionRepoCount
			if n == 0 {
				n = rep.TotalConflicts
			}
			lbl = sdui.Bi(fmt.Sprintf("工作区 · %d 项需关注", n), fmt.Sprintf("Workspace · %d Alerts", n))
		case rep.DirtyRepoCount > 0:
			tone = sdui.ToneWarning
			dotTone = sdui.ToneWarning
			lbl = sdui.Bi(fmt.Sprintf("工作区 · %d 仓库有改动", rep.DirtyRepoCount), fmt.Sprintf("Workspace · %d Dirty", rep.DirtyRepoCount))
		case rep.SyncRepoCount > 0:
			tone = sdui.ToneAccent
			dotTone = sdui.ToneAccent
			lbl = sdui.Bi(fmt.Sprintf("工作区 · ↑%d ↓%d", rep.TotalAhead, rep.TotalBehind), fmt.Sprintf("Workspace · ↑%d ↓%d", rep.TotalAhead, rep.TotalBehind))
		case total > 0:
			tone = sdui.ToneSuccess
			dotTone = sdui.ToneSuccess
			lbl = sdui.Bi(fmt.Sprintf("工作区 · %d 仓库健康", total), fmt.Sprintf("Workspace · %d Healthy", total))
		}
	}

	root := sdui.CapsuleButtonL("insights-footer-btn", lbl, "open_insights_page", dotTone, tip, tone)
	return &sdui.UIResponse{Root: &root}
}

func renderInspectorView(rep *workspaceReport, cfg insightsConfig, now time.Time) *sdui.UIResponse {
	var children []sdui.UINode

	// Find active repo (matching current worktree) or first repo.
	var activeRepo *repoInsight
	for i := range rep.Repos {
		if rep.Repos[i].IsActive {
			activeRepo = &rep.Repos[i]
			break
		}
	}
	if activeRepo == nil && len(rep.Repos) > 0 {
		activeRepo = &rep.Repos[0]
	}

	// Top quick toolbar
	children = append(children, sdui.Row("ins-insp-bar", 6, "between", "center",
		sdui.TextL("ins-insp-title", sdui.Bi("工作区健康速览", "Workspace Health"), 12.5, "semibold", false, ""),
		sdui.UINode{
			ID:    "ins-insp-bar-acts",
			Kind:  sdui.NodeRow,
			Props: map[string]any{"gap": 6, "align": "center", "fit_content": true},
			Children: []sdui.UINode{
				insightsIconBtn("ins-insp-ref", sdui.Bi("刷新", "Refresh"), "ghost", "refresh", "refresh_insights", false),
				insightsIconBtn("ins-insp-open", sdui.Bi("完整看板", "Dashboard"), "secondary", "external_link", "open_insights_page", false),
			},
		},
	))

	// Compact 2x2 KPI strip
	dirtyTone := sdui.ToneSuccess
	if rep.TotalConflicts > 0 {
		dirtyTone = sdui.ToneDanger
	} else if rep.DirtyRepoCount > 0 {
		dirtyTone = sdui.ToneWarning
	}
	cacheTone := sdui.ToneNeutral
	if cfg.CacheWarnMB > 0 && rep.TotalCacheBytes >= int64(cfg.CacheWarnMB)*1024*1024 {
		cacheTone = sdui.ToneWarning
	}
	children = append(children, sdui.Grid("ins-insp-kpis", 2, 8,
		sdui.KpiL(
			"ins-kpi-dirty",
			sdui.Bi("未提交改动", "Uncommitted"),
			sdui.Bi(fmt.Sprintf("%d / %d", rep.DirtyRepoCount, len(rep.Repos)), fmt.Sprintf("%d / %d", rep.DirtyRepoCount, len(rep.Repos))),
			sdui.Bi(fmt.Sprintf("%d 修改 · %d 未跟踪", rep.TotalModified, rep.TotalUntracked), fmt.Sprintf("%d mod · %d untracked", rep.TotalModified, rep.TotalUntracked)),
			dirtyTone,
		),
		sdui.KpiL(
			"ins-kpi-cache",
			sdui.Bi("可回收缓存", "Reclaimable Cache"),
			formatBytes(rep.TotalCacheBytes, false),
			sdui.Bi(fmt.Sprintf("%d 个构建目录", rep.TotalCacheDirs), fmt.Sprintf("%d cache dirs", rep.TotalCacheDirs)),
			cacheTone,
		),
	))

	// Focused Active Repo Card
	if activeRepo != nil {
		r := *activeRepo
		hZh, hEn, hTone := healthMetaBi(r.Health)
		var rows []sdui.UINode
		if !r.NonGit {
			syncDesc := sdui.Bi("与远程一致", "In sync")
			syncTone := sdui.ToneSuccess
			if r.Ahead > 0 || r.Behind > 0 {
				syncDesc = sdui.Bi(fmt.Sprintf("↑%d 待推送 · ↓%d 落后", r.Ahead, r.Behind), fmt.Sprintf("↑%d ahead · ↓%d behind", r.Ahead, r.Behind))
				syncTone = sdui.ToneAccent
				if cfg.BehindWarnCommits > 0 && r.Behind >= cfg.BehindWarnCommits {
					syncTone = sdui.ToneDanger
				}
			}
			rows = append(rows,
				sdui.KeyValueL("ins-act-br", sdui.Bi("当前分支", "Branch"), r.CurrentBranch, true, sdui.ToneAccent, true),
				sdui.KeyValueL("ins-act-sync", sdui.Bi("远程同步", "Sync"), syncDesc, false, syncTone, true),
			)
			dirtyVal := sdui.Bi("工作树干净", "Clean working tree")
			dTone := sdui.ToneSuccess
			if r.DirtyTotal() > 0 {
				dirtyVal = sdui.Bi(
					fmt.Sprintf("暂存 %d · 修改 %d · 未跟踪 %d", r.StagedCount, r.ModifiedCount, r.UntrackedCount),
					fmt.Sprintf("%d staged · %d mod · %d new", r.StagedCount, r.ModifiedCount, r.UntrackedCount),
				)
				dTone = sdui.ToneWarning
				if r.ConflictCount > 0 {
					dTone = sdui.ToneDanger
				}
			}
			rows = append(rows, sdui.KeyValueL("ins-act-dirty", sdui.Bi("变更状态", "Changes"), dirtyVal, false, dTone, true))
			if r.LastCommitHash != "" {
				ageZh, ageEn := formatRelativeCommitAge(r.LastCommitUnix, now)
				rows = append(rows, sdui.KeyValueL(
					"ins-act-commit",
					sdui.Bi("最近提交", "Last Commit"),
					sdui.Bi(fmt.Sprintf("%s · %s", r.LastCommitHash, ageZh), fmt.Sprintf("%s · %s", r.LastCommitHash, ageEn)),
					true,
					sdui.ToneNeutral,
					true,
				))
			}
		}
		rows = append(rows, sdui.KeyValueL("ins-act-stack", sdui.Bi("技术栈", "Stack"), strings.Join(r.Stacks, " · "), false, sdui.ToneNeutral, r.CacheBytes > 0))
		if r.CacheBytes > 0 {
			rows = append(rows, sdui.KeyValueL("ins-act-cache", sdui.Bi("可清理缓存", "Cache Size"), formatBytes(r.CacheBytes, r.CacheCapped), true, sdui.ToneWarning, false))
		}

		actBtns := []sdui.UINode{}
		if !r.NonGit {
			actBtns = append(actBtns, insightsIconBtn("ins-act-fetch", sdui.Bi("Fetch", "Fetch"), "secondary", "refresh", fmt.Sprintf("fetch_repo:%d", r.Index), false))
		}
		actBtns = append(actBtns, insightsIconBtn("ins-act-review", sdui.Bi("AI 审查", "AI Review"), "primary", "sparkles", fmt.Sprintf("review_repo:%d", r.Index), false))
		if r.PreviewDocRel != "" {
			actBtns = append(actBtns, insightsIconBtn("ins-act-doc", sdui.Bi("文档", "Docs"), "ghost", "file", fmt.Sprintf("open_doc:%d", r.Index), false))
		}
		rows = append(rows, sdui.UINode{
			ID:       "ins-act-btns",
			Kind:     sdui.NodeRow,
			Props:    map[string]any{"gap": 6, "align": "center", "wrap": true},
			Children: actBtns,
		})

		sub := sdui.Bi("当前活跃工作区", "Active workspace")
		if !r.IsActive {
			sub = sdui.Bi("工作区重点项目", "Primary project")
		}
		children = append(children, sdui.CardL("ins-active-card", r.Name, sub, sdui.Bi(hZh, hEn), hTone, rows...))
	}

	// All repos compact health list
	if len(rep.Repos) == 0 {
		children = append(children, sdui.CardL("ins-empty-card", nil, nil, nil, "",
			sdui.EmptyState("ins-empty", sdui.Bi("暂无已注册项目", "No projects registered"), sdui.Bi("在左侧栏添加 Git 仓库或文件夹后自动开启健康体检", "Add a folder or Git repo in the sidebar to begin diagnostics")),
		))
	} else {
		listItems := make([]sdui.UINode, 0, min(len(rep.Repos), 12))
		limit := min(len(rep.Repos), 12)
		for i := 0; i < limit; i++ {
			r := rep.Repos[i]
			_, _, hTone := healthMetaBi(r.Health)
			metaParts := []string{}
			if !r.NonGit {
				metaParts = append(metaParts, r.CurrentBranch)
				if r.DirtyTotal() > 0 {
					metaParts = append(metaParts, fmt.Sprintf("%d 改动", r.DirtyTotal()))
				}
				if r.Ahead > 0 {
					metaParts = append(metaParts, fmt.Sprintf("↑%d", r.Ahead))
				}
				if r.Behind > 0 {
					metaParts = append(metaParts, fmt.Sprintf("↓%d", r.Behind))
				}
			}
			if r.CacheBytes >= 100*1024*1024 {
				metaParts = append(metaParts, formatBytes(r.CacheBytes, r.CacheCapped))
			}
			listItems = append(listItems, sdui.UINode{
				ID:       fmt.Sprintf("ins-list-%d", i),
				Kind:     sdui.NodeListItem,
				ActionID: fmt.Sprintf("review_repo:%d", r.Index),
				Props: map[string]any{
					"title":               r.Name,
					"subtitle":            strings.Join(r.Stacks, " · "),
					"meta":                strings.Join(metaParts, " · "),
					"dot_tone":            string(hTone),
					"dense":               true,
					"selected":            r.IsActive,
					"secondary_action_id": "open_insights_page",
					"secondary_icon":      "chevron_right",
				},
			})
		}
		children = append(children, sdui.CardL(
			"ins-all-card",
			sdui.Bi("全部项目状态", "All Workspaces"),
			sdui.Bi("点击项目快速生成 AI 体检提示词", "Click a project to inspect with AI"),
			fmt.Sprintf("%d", len(rep.Repos)),
			sdui.ToneNeutral,
			listItems...,
		))
	}

	root := sdui.Column("insights-inspector-root", 12, children...)
	return &sdui.UIResponse{Root: &root}
}

func renderDashboardPage(
	rep *workspaceReport,
	cfg insightsConfig,
	activeTab int,
	repoFilter int,
	pendingCleanAbs string,
	now time.Time,
) *sdui.UIResponse {
	// 1. Page Header
	header := sdui.PageHeader(
		"insights-hdr",
		sdui.Bi("工作区洞察", "Workspace Insights"),
		sdui.Bi(
			"多仓库 Git 健康度体检、可回收构建缓存审计与工程规范总览，支持批量 Fetch、安全清理与一键 AI 审查",
			"Multi-repo Git health diagnostics, regenerable build-cache audit, stack & hygiene inventory with batch fetch and AI review",
		),
		insightsIconBtn("insights-refresh-btn", sdui.Bi("刷新扫描", "Rescan"), "secondary", "refresh", "refresh_insights", false),
		insightsIconBtn("insights-fetch-all-btn", sdui.Bi("批量 Fetch", "Fetch All"), "secondary", "branch", "fetch_all", rep.GitCount == 0),
		insightsIconBtn("insights-copy-report-btn", sdui.Bi("复制报告", "Copy Report"), "primary", "copy", "copy_report", len(rep.Repos) == 0),
	)

	// 2. 4 High-Signal KPI Cards
	dirtyTone := sdui.ToneSuccess
	dirtyHeadline := sdui.Bi("全部干净", "All Clean")
	if rep.DirtyRepoCount > 0 {
		dirtyTone = sdui.ToneWarning
		if rep.TotalConflicts > 0 {
			dirtyTone = sdui.ToneDanger
		}
		dirtyHeadline = sdui.Bi(fmt.Sprintf("%d 个仓库", rep.DirtyRepoCount), fmt.Sprintf("%d Repos", rep.DirtyRepoCount))
	}
	dirtyCap := sdui.Bi(
		fmt.Sprintf("修改 %d · 未跟踪 %d · 冲突 %d", rep.TotalModified, rep.TotalUntracked, rep.TotalConflicts),
		fmt.Sprintf("%d modified · %d untracked · %d conflicts", rep.TotalModified, rep.TotalUntracked, rep.TotalConflicts),
	)

	syncTone := sdui.ToneSuccess
	syncVal := sdui.Bi("已同步", "In Sync")
	if rep.TotalAhead > 0 || rep.TotalBehind > 0 {
		syncTone = sdui.ToneAccent
		if rep.TotalBehind >= 5 {
			syncTone = sdui.ToneDanger
		}
		syncVal = sdui.Bi(fmt.Sprintf("↑%d · ↓%d", rep.TotalAhead, rep.TotalBehind), fmt.Sprintf("↑%d · ↓%d", rep.TotalAhead, rep.TotalBehind))
	}
	syncCap := sdui.Bi(
		fmt.Sprintf("%d 个仓库待同步 · Stash %d 份", rep.SyncRepoCount, rep.TotalStashes),
		fmt.Sprintf("%d repos to sync · %d stashes", rep.SyncRepoCount, rep.TotalStashes),
	)

	cacheTone := sdui.ToneNeutral
	warnThresholdBytes := int64(cfg.CacheWarnMB) * 1024 * 1024
	if rep.TotalCacheBytes >= warnThresholdBytes && warnThresholdBytes > 0 {
		cacheTone = sdui.ToneWarning
	}
	cacheCap := sdui.Bi(
		fmt.Sprintf("扫描自 %d 个可再生缓存目录", rep.TotalCacheDirs),
		fmt.Sprintf("Across %d regenerable cache dirs", rep.TotalCacheDirs),
	)
	if !cfg.ScanCaches {
		cacheCap = sdui.Bi("已在设置中关闭缓存扫描", "Cache scanning disabled in settings")
	}

	kpis := sdui.Grid("insights-kpis", 4, 12,
		sdui.KpiL(
			"ins-kpi-repos",
			sdui.Bi("工作区项目", "Workspaces"),
			fmt.Sprintf("%d", len(rep.Repos)),
			sdui.Bi(
				fmt.Sprintf("%d Git · %d 目录 · %d Worktree", rep.GitCount, rep.FolderCount, rep.TotalWorktrees),
				fmt.Sprintf("%d Git · %d Folders · %d Worktrees", rep.GitCount, rep.FolderCount, rep.TotalWorktrees),
			),
			sdui.ToneAccent,
		),
		sdui.KpiL("ins-kpi-dirty", sdui.Bi("未提交改动", "Uncommitted"), dirtyHeadline, dirtyCap, dirtyTone),
		sdui.KpiL("ins-kpi-sync", sdui.Bi("远程同步", "Remote Sync"), syncVal, syncCap, syncTone),
		sdui.KpiL("ins-kpi-cache", sdui.Bi("可回收缓存", "Reclaimable Cache"), formatBytes(rep.TotalCacheBytes, false), cacheCap, cacheTone),
	)

	// 3. Primary 3-Tab Switcher
	navSeg := sdui.Segmented(
		"insights-main-tabs",
		"insights_tab",
		[]any{
			sdui.Bi(fmt.Sprintf("仓库健康总览 (%d)", len(rep.Repos)), fmt.Sprintf("Repo Health (%d)", len(rep.Repos))),
			sdui.Bi(fmt.Sprintf("缓存与空间审计 (%s)", formatBytes(rep.TotalCacheBytes, false)), fmt.Sprintf("Cache Audit (%s)", formatBytes(rep.TotalCacheBytes, false))),
			sdui.Bi(fmt.Sprintf("技术栈与工程规范 (%d)", len(rep.StackCounts)), fmt.Sprintf("Stacks & Hygiene (%d)", len(rep.StackCounts))),
		},
		activeTab,
		"switch_tab",
	)
	scanHint := sdui.TextL(
		"insights-scan-time",
		sdui.Bi(
			fmt.Sprintf("上次扫描 %s · 对话中可输入 /insights 快速体检", rep.ScannedAt.Format("15:04:05")),
			fmt.Sprintf("Scanned %s · Use /insights in chat anytime", rep.ScannedAt.Format("15:04:05")),
		),
		11.5,
		"regular",
		true,
		"",
	)
	navBar := sdui.UINode{
		ID:       "insights-nav-bar",
		Kind:     sdui.NodeRow,
		Props:    map[string]any{"gap": 10, "justify": "between", "align": "center", "wrap": true},
		Children: []sdui.UINode{navSeg, scanHint},
	}

	children := []sdui.UINode{header, kpis, navBar}

	if len(rep.Repos) == 0 {
		children = append(children, sdui.CardL("insights-empty-card", nil, nil, nil, "",
			sdui.EmptyState(
				"insights-empty-state",
				sdui.Bi("暂未添加任何项目目录", "No projects registered yet"),
				sdui.Bi("在 MyCode 左侧栏打开任意文件夹或 Git 仓库后，这里将自动呈现 Git 健康状态、构建缓存占比与技术栈规范体检", "Open a folder or Git repository in MyCode to view Git health, cache audits, and stack hygiene here"),
				insightsIconBtn("insights-empty-ref", sdui.Bi("重新扫描", "Rescan"), "secondary", "refresh", "refresh_insights", false),
			),
		))
	} else {
		switch activeTab {
		case 1:
			children = append(children, renderCacheAuditTab(rep, cfg, pendingCleanAbs)...)
		case 2:
			children = append(children, renderStackHygieneTab(rep, cfg, now)...)
		default:
			children = append(children, renderRepoHealthTab(rep, cfg, repoFilter, now)...)
		}
	}

	root := sdui.Column("insights-page-root", 14, children...)
	return &sdui.UIResponse{Root: &root}
}

func renderRepoHealthTab(rep *workspaceReport, cfg insightsConfig, repoFilter int, now time.Time) []sdui.UINode {
	warnBytes := int64(cfg.CacheWarnMB) * 1024 * 1024
	var dirtyC, syncC, cacheC, cleanC int
	for _, r := range rep.Repos {
		if r.DirtyTotal() > 0 || r.ConflictCount > 0 {
			dirtyC++
		}
		if r.NeedsSync() || r.StashCount > 0 {
			syncC++
		}
		if warnBytes > 0 && r.CacheBytes >= warnBytes {
			cacheC++
		}
		if r.Health == healthClean {
			cleanC++
		}
	}

	filterRow := sdui.UINode{
		ID:    "insights-repo-filters",
		Kind:  sdui.NodeRow,
		Props: map[string]any{"gap": 6, "align": "center", "wrap": true},
		Children: []sdui.UINode{
			insightsFilterPill("ins-f-0", sdui.Bi(fmt.Sprintf("全部 %d", len(rep.Repos)), fmt.Sprintf("All %d", len(rep.Repos))), "filter_repos:0", repoFilter == 0, sdui.ToneAccent),
			insightsFilterPill("ins-f-1", sdui.Bi(fmt.Sprintf("有改动 %d", dirtyC), fmt.Sprintf("Dirty %d", dirtyC)), "filter_repos:1", repoFilter == 1, sdui.ToneWarning),
			insightsFilterPill("ins-f-2", sdui.Bi(fmt.Sprintf("待同步/Stash %d", syncC), fmt.Sprintf("Sync/Stash %d", syncC)), "filter_repos:2", repoFilter == 2, sdui.ToneAccent),
			insightsFilterPill("ins-f-3", sdui.Bi(fmt.Sprintf("缓存较大 %d", cacheC), fmt.Sprintf("Heavy Cache %d", cacheC)), "filter_repos:3", repoFilter == 3, sdui.ToneDanger),
			insightsFilterPill("ins-f-4", sdui.Bi(fmt.Sprintf("纯健康 %d", cleanC), fmt.Sprintf("Healthy %d", cleanC)), "filter_repos:4", repoFilter == 4, sdui.ToneSuccess),
		},
	}

	filtered := make([]repoInsight, 0, len(rep.Repos))
	for _, r := range rep.Repos {
		switch repoFilter {
		case 1:
			if r.DirtyTotal() == 0 && r.ConflictCount == 0 {
				continue
			}
		case 2:
			if !r.NeedsSync() && r.StashCount == 0 {
				continue
			}
		case 3:
			if warnBytes <= 0 || r.CacheBytes < warnBytes {
				continue
			}
		case 4:
			if r.Health != healthClean {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	// Sort according to user preference in settings.
	sort.SliceStable(filtered, func(i, j int) bool {
		switch cfg.DefaultSort {
		case "cache_desc":
			if filtered[i].CacheBytes != filtered[j].CacheBytes {
				return filtered[i].CacheBytes > filtered[j].CacheBytes
			}
			return strings.ToLower(filtered[i].Name) < strings.ToLower(filtered[j].Name)
		case "recent_commit":
			if filtered[i].LastCommitUnix != filtered[j].LastCommitUnix {
				return filtered[i].LastCommitUnix > filtered[j].LastCommitUnix
			}
			return strings.ToLower(filtered[i].Name) < strings.ToLower(filtered[j].Name)
		case "name_asc":
			return strings.ToLower(filtered[i].Name) < strings.ToLower(filtered[j].Name)
		default:
			if filtered[i].IsActive != filtered[j].IsActive {
				return filtered[i].IsActive
			}
			if filtered[i].Health != filtered[j].Health {
				return filtered[i].Health > filtered[j].Health
			}
			return filtered[i].DirtyTotal() > filtered[j].DirtyTotal()
		}
	})

	out := []sdui.UINode{filterRow}
	if len(filtered) == 0 {
		out = append(out, sdui.CardL("insights-filter-empty", nil, nil, nil, "",
			sdui.EmptyState(
				"insights-filter-empty-state",
				sdui.Bi("当前筛选条件下没有匹配项目", "No repositories match this filter"),
				sdui.Bi("切换其他筛选条件或点击显示全部项目", "Switch filter or show all repositories"),
				sdui.ButtonL("ins-f-reset", sdui.Bi("显示全部项目", "Show All"), "secondary", "filter_repos:0"),
			),
		))
		return out
	}

	limit := min(len(filtered), 24)
	for i := 0; i < limit; i++ {
		out = append(out, renderRepoDiagnosticCard(filtered[i], cfg, now))
	}
	return out
}

func renderRepoDiagnosticCard(r repoInsight, cfg insightsConfig, now time.Time) sdui.UINode {
	hZh, hEn, hTone := healthMetaBi(r.Health)
	badges := []sdui.UINode{
		sdui.StatusPillL(fmt.Sprintf("rc-st-%d", r.Index), sdui.Bi(hZh, hEn), hTone),
	}
	if r.IsActive {
		badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-act-%d", r.Index), sdui.Bi("当前活跃", "Active"), sdui.ToneAccent))
	}
	if r.NonGit {
		badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-kind-%d", r.Index), sdui.Bi("普通目录", "Folder"), sdui.ToneNeutral))
	} else {
		badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-br-%d", r.Index), r.CurrentBranch, sdui.ToneNeutral))
		if r.Ahead > 0 {
			badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-ah-%d", r.Index), fmt.Sprintf("↑%d", r.Ahead), sdui.ToneAccent))
		}
		if r.Behind > 0 {
			bTone := sdui.ToneWarning
			if cfg.BehindWarnCommits > 0 && r.Behind >= cfg.BehindWarnCommits {
				bTone = sdui.ToneDanger
			}
			badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-bh-%d", r.Index), fmt.Sprintf("↓%d", r.Behind), bTone))
		}
		if r.StashCount > 0 {
			badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-stsh-%d", r.Index), fmt.Sprintf("Stash %d", r.StashCount), sdui.ToneNeutral))
		}
		if r.WorktreeCount > 0 {
			badges = append(badges, sdui.BadgeL(fmt.Sprintf("rc-wt-%d", r.Index), fmt.Sprintf("%d Worktree", r.WorktreeCount), sdui.ToneNeutral))
		}
	}
	if r.CacheBytes > 0 {
		cTone := sdui.ToneNeutral
		if cfg.CacheWarnMB > 0 && r.CacheBytes >= int64(cfg.CacheWarnMB)*1024*1024 {
			cTone = sdui.ToneWarning
		}
		badges = append(badges, sdui.BadgeL(
			fmt.Sprintf("rc-cache-%d", r.Index),
			sdui.Bi("缓存 "+formatBytes(r.CacheBytes, r.CacheCapped), "Cache "+formatBytes(r.CacheBytes, r.CacheCapped)),
			cTone,
		))
	}

	stackLabel := strings.Join(r.Stacks, " · ")
	if r.GoVersion != "" {
		stackLabel = strings.Replace(stackLabel, "Go", "Go "+r.GoVersion, 1)
	}
	if r.PkgManager != "" {
		stackLabel += " (" + r.PkgManager + ")"
	}

	topRow := sdui.Row(fmt.Sprintf("rc-top-%d", r.Index), 10, "between", "center",
		sdui.UINode{
			ID:    fmt.Sprintf("rc-title-wrap-%d", r.Index),
			Kind:  sdui.NodeRow,
			Props: map[string]any{"gap": 6, "align": "center", "grow": true, "wrap": true},
			Children: append([]sdui.UINode{
				sdui.TextL(fmt.Sprintf("rc-name-%d", r.Index), r.Name, 14, "semibold", false, ""),
			}, badges...),
		},
		sdui.TextL(fmt.Sprintf("rc-stack-%d", r.Index), stackLabel, 11.5, "regular", true, ""),
	)

	cardChildren := []sdui.UINode{topRow}

	// Compact live diagnostic inset (dirty summary + last commit)
	var diagLines []sdui.UINode
	if !r.NonGit {
		if r.DirtyTotal() > 0 {
			parts := []string{}
			if r.ConflictCount > 0 {
				parts = append(parts, fmt.Sprintf("冲突 %d", r.ConflictCount))
			}
			if r.StagedCount > 0 {
				parts = append(parts, fmt.Sprintf("已暂存 %d", r.StagedCount))
			}
			if r.ModifiedCount > 0 {
				parts = append(parts, fmt.Sprintf("已修改 %d", r.ModifiedCount))
			}
			if r.UntrackedCount > 0 {
				parts = append(parts, fmt.Sprintf("未跟踪 %d", r.UntrackedCount))
			}
			sample := ""
			if len(r.DirtyFiles) > 0 {
				sample = " — " + strings.Join(r.DirtyFiles[:min(len(r.DirtyFiles), 3)], ", ")
				if len(r.DirtyFiles) > 3 {
					sample += " …"
				}
			}
			dTone := sdui.ToneWarning
			if r.ConflictCount > 0 {
				dTone = sdui.ToneDanger
			}
			diagLines = append(diagLines, sdui.TextL(
				fmt.Sprintf("rc-dirty-txt-%d", r.Index),
				sdui.Bi("未提交改动："+strings.Join(parts, " · ")+sample, "Uncommitted: "+strings.Join(parts, " · ")+sample),
				11.5,
				"medium",
				false,
				dTone,
			))
		}
		if r.LastCommitHash != "" {
			ageZh, ageEn := formatRelativeCommitAge(r.LastCommitUnix, now)
			diagLines = append(diagLines, sdui.TextL(
				fmt.Sprintf("rc-log-%d", r.Index),
				sdui.Bi(
					fmt.Sprintf("最近提交 %s · %s · %s", r.LastCommitHash, ageZh, truncateRunes(r.LastCommitSubject, 64)),
					fmt.Sprintf("Last commit %s · %s · %s", r.LastCommitHash, ageEn, truncateRunes(r.LastCommitSubject, 64)),
				),
				11.5,
				"regular",
				true,
				"",
			))
		}
	}
	if len(r.Issues) > 0 {
		diagLines = append(diagLines, sdui.TextL(
			fmt.Sprintf("rc-issues-%d", r.Index),
			sdui.Bi("体检提醒："+strings.Join(r.Issues, " · "), "Diagnostics: "+strings.Join(r.Issues, " · ")),
			11.5,
			"regular",
			false,
			sdui.ToneDanger,
		))
	}
	if len(diagLines) > 0 {
		cardChildren = append(cardChildren, sdui.Inset(fmt.Sprintf("rc-diag-%d", r.Index), diagLines...))
	}

	// Footer: path + actionable buttons
	actions := []sdui.UINode{}
	if !r.NonGit {
		actions = append(actions, insightsIconBtn(fmt.Sprintf("rc-fetch-%d", r.Index), sdui.Bi("Fetch", "Fetch"), "secondary", "refresh", fmt.Sprintf("fetch_repo:%d", r.Index), false))
	}
	actions = append(actions, insightsIconBtn(fmt.Sprintf("rc-rev-%d", r.Index), sdui.Bi("AI 审查", "AI Review"), "secondary", "sparkles", fmt.Sprintf("review_repo:%d", r.Index), false))
	if r.PreviewDocRel != "" {
		actions = append(actions, insightsIconBtn(fmt.Sprintf("rc-doc-%d", r.Index), sdui.Bi("查看文档", "Docs"), "ghost", "file", fmt.Sprintf("open_doc:%d", r.Index), false))
	}
	if r.RemoteURL != "" {
		actions = append(actions, insightsIconBtn(fmt.Sprintf("rc-rem-%d", r.Index), sdui.Bi("远程库", "Remote"), "ghost", "external_link", fmt.Sprintf("open_remote:%d", r.Index), false))
	}
	actions = append(actions, insightsIconBtn(fmt.Sprintf("rc-cp-%d", r.Index), sdui.Bi("复制路径", "Copy Path"), "ghost", "copy", fmt.Sprintf("copy_path:%d", r.Index), false))
	if r.CacheBytes > 0 {
		actions = append(actions, insightsIconBtn(fmt.Sprintf("rc-gocache-%d", r.Index), sdui.Bi("去清理缓存", "Clean Cache"), "ghost", "trash", "goto_cache_tab", false))
	}

	cardChildren = append(cardChildren, sdui.UINode{
		ID:    fmt.Sprintf("rc-foot-%d", r.Index),
		Kind:  sdui.NodeRow,
		Props: map[string]any{"gap": 10, "justify": "between", "align": "center", "wrap": true},
		Children: []sdui.UINode{
			sdui.UINode{
				ID:   fmt.Sprintf("rc-path-%d", r.Index),
				Kind: sdui.NodeText,
				Props: map[string]any{
					"text":        r.Path,
					"size":        11.0,
					"mono":        true,
					"muted":       true,
					"single_line": true,
				},
			},
			{
				ID:       fmt.Sprintf("rc-acts-%d", r.Index),
				Kind:     sdui.NodeRow,
				Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true, "wrap": true},
				Children: actions,
			},
		},
	})

	return sdui.CardL(fmt.Sprintf("repo-card-%d", r.Index), nil, nil, nil, "", cardChildren...)
}

func renderCacheAuditTab(rep *workspaceReport, cfg insightsConfig, pendingCleanAbs string) []sdui.UINode {
	if !cfg.ScanCaches {
		return []sdui.UINode{
			sdui.CardL("insights-cache-off", nil, nil, nil, "",
				sdui.EmptyState(
					"insights-cache-off-state",
					sdui.Bi("缓存体积扫描已关闭", "Build cache scanning is disabled"),
					sdui.Bi("可在「设置 → 插件 → 工作区洞察」中开启可再生缓存目录扫描", "Enable regenerable cache scanning in Settings -> Plugins -> Workspace Insights"),
				),
			),
		}
	}
	if len(rep.AllCaches) == 0 {
		return []sdui.UINode{
			sdui.CardL("insights-cache-empty", nil, nil, nil, "",
				sdui.EmptyState(
					"insights-cache-empty-state",
					sdui.Bi("未检测到可清理的构建缓存", "No regenerable build caches detected"),
					sdui.Bi("当前已注册工作区非常干净，没有占用空间的 node_modules、dist、build 或 target 缓存目录", "Your registered workspaces have no detected node_modules, dist, build, or target caches"),
				),
			),
		}
	}

	// Bar chart: top repos by reclaimable cache size
	type repoCacheSum struct {
		name   string
		bytes  int64
		capped bool
		dirs   int
	}
	var perRepo []repoCacheSum
	for _, r := range rep.Repos {
		if r.CacheBytes > 0 {
			perRepo = append(perRepo, repoCacheSum{name: r.Name, bytes: r.CacheBytes, capped: r.CacheCapped, dirs: len(r.Caches)})
		}
	}
	sort.Slice(perRepo, func(i, j int) bool { return perRepo[i].bytes > perRepo[j].bytes })
	barItems := make([]sdui.BarChartItem, 0, min(len(perRepo), 10))
	warnBytes := int64(cfg.CacheWarnMB) * 1024 * 1024
	for i := 0; i < min(len(perRepo), 10); i++ {
		rc := perRepo[i]
		tone := sdui.ToneAccent
		if warnBytes > 0 && rc.bytes >= warnBytes {
			tone = sdui.ToneWarning
		}
		barItems = append(barItems, sdui.BarChartItem{
			Label:      rc.name,
			Value:      float64(rc.bytes) / (1024 * 1024),
			ValueLabel: formatBytes(rc.bytes, rc.capped),
			Sublabel:   sdui.Bi(fmt.Sprintf("%d 目录", rc.dirs), fmt.Sprintf("%d dirs", rc.dirs)),
			Tone:       tone,
			Highlight:  i == 0,
		})
	}

	chartCard := sdui.CardL(
		"insights-cache-chart-card",
		sdui.Bi("各项目可回收缓存分布", "Reclaimable Cache by Project"),
		sdui.Bi("仅统计白名单内的可再生构建产物与依赖缓存，绝不触碰源码、.git 或 .env 文件", "Only whitelisted regenerable build artifacts & dependency caches — never touches source code, .git, or .env"),
		formatBytes(rep.TotalCacheBytes, false),
		sdui.ToneWarning,
		sdui.BarChart("insights-cache-bar", "horizontal", 0, barItems, sdui.Bi("暂无缓存数据", "No cache data")),
	)

	// Detailed cleanable directory rows (two-step confirmation per item)
	limit := min(len(rep.AllCaches), 20)
	dirNodes := make([]sdui.UINode, 0, limit*2)
	for i := 0; i < limit; i++ {
		item := rep.AllCaches[i]
		if i > 0 {
			dirNodes = append(dirNodes, sdui.Divider(fmt.Sprintf("cache-div-%d", i)))
		}
		isPending := pendingCleanAbs != "" && pendingCleanAbs == item.AbsPath
		sizeStr := formatBytes(item.SizeBytes, item.Capped)

		var rightBtns []sdui.UINode
		if item.Protected {
			rightBtns = append(rightBtns,
				sdui.BadgeL(fmt.Sprintf("cache-prot-%d", i), sdui.Bi("已保护", "Protected"), sdui.ToneNeutral),
			)
		} else if isPending {
			rightBtns = append(rightBtns,
				sdui.ButtonL(fmt.Sprintf("cache-can-%d", i), sdui.Bi("取消", "Cancel"), "ghost", "cancel_cleanup"),
				insightsIconBtn(fmt.Sprintf("cache-ok-%d", i), sdui.Bi("确认释放 "+sizeStr, "Confirm Free "+sizeStr), "danger", "trash", fmt.Sprintf("confirm_cleanup:%d", i), false),
			)
		} else {
			rightBtns = append(rightBtns,
				insightsIconBtn(fmt.Sprintf("cache-ask-%d", i), sdui.Bi("清理", "Clean"), "danger_outline", "trash", fmt.Sprintf("ask_cleanup:%d", i), false),
			)
		}

		dirNodes = append(dirNodes, sdui.Row(fmt.Sprintf("cache-row-%d", i), 10, "between", "center",
			sdui.UINode{
				ID:    fmt.Sprintf("cache-info-%d", i),
				Kind:  sdui.NodeColumn,
				Props: map[string]any{"grow": true, "gap": 2},
				Children: []sdui.UINode{
					sdui.UINode{
						ID:    fmt.Sprintf("cache-head-%d", i),
						Kind:  sdui.NodeRow,
						Props: map[string]any{"gap": 6, "align": "center", "wrap": true},
						Children: []sdui.UINode{
							sdui.TextL(fmt.Sprintf("cache-name-%d", i), item.RepoName+" / "+item.RelPath, 13, "semibold", false, ""),
							sdui.BadgeL(fmt.Sprintf("cache-cat-%d", i), item.Category, sdui.ToneNeutral),
							sdui.BadgeL(fmt.Sprintf("cache-sz-%d", i), sizeStr, sdui.ToneWarning),
						},
					},
					sdui.UINode{
						ID:   fmt.Sprintf("cache-abs-%d", i),
						Kind: sdui.NodeText,
						Props: map[string]any{
							"text":        item.AbsPath,
							"size":        10.5,
							"mono":        true,
							"muted":       true,
							"single_line": true,
						},
					},
				},
			},
			sdui.UINode{
				ID:       fmt.Sprintf("cache-acts-%d", i),
				Kind:     sdui.NodeRow,
				Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true},
				Children: rightBtns,
			},
		))
	}

	listCard := sdui.CardL(
		"insights-cache-list-card",
		sdui.Bi("可清理缓存明细（需二次确认）", "Cleanable Cache Directories (Two-Step Confirm)"),
		sdui.Bi("清理后下次构建或安装依赖时将自动重新生成", "Safely regenerated on next build or dependency install"),
		fmt.Sprintf("%d", len(rep.AllCaches)),
		sdui.ToneNeutral,
		dirNodes...,
	)

	return []sdui.UINode{chartCard, listCard}
}

func renderStackHygieneTab(rep *workspaceReport, cfg insightsConfig, now time.Time) []sdui.UINode {
	// 1. Tech Stack Distribution Horizontal Bar Chart
	type stackKV struct {
		name  string
		count int
	}
	var stacks []stackKV
	for k, v := range rep.StackCounts {
		stacks = append(stacks, stackKV{name: k, count: v})
	}
	sort.Slice(stacks, func(i, j int) bool {
		if stacks[i].count != stacks[j].count {
			return stacks[i].count > stacks[j].count
		}
		return stacks[i].name < stacks[j].name
	})

	barItems := make([]sdui.BarChartItem, 0, min(len(stacks), 12))
	for i := 0; i < min(len(stacks), 12); i++ {
		barItems = append(barItems, sdui.BarChartItem{
			Label:      stacks[i].name,
			Value:      float64(stacks[i].count),
			ValueLabel: sdui.Bi(fmt.Sprintf("%d 个项目", stacks[i].count), fmt.Sprintf("%d repos", stacks[i].count)),
			Tone:       sdui.ToneAccent,
			Highlight:  i == 0,
		})
	}

	stackCard := sdui.CardL(
		"insights-stack-chart-card",
		sdui.Bi("全工作区技术栈分布", "Workspace Tech Stack Distribution"),
		sdui.Bi("自动探测 Go / Node / TS / React / Vue / Rust / Python / Swift / Android / Docker 等工程特征", "Auto-detected across Go, Node/TS, React, Vue, Rust, Python, Swift, Android, Docker & more"),
		sdui.Bi(fmt.Sprintf("%d 种技术栈", len(stacks)), fmt.Sprintf("%d Stacks", len(stacks))),
		sdui.ToneAccent,
		sdui.BarChart("insights-stack-bar", "horizontal", 0, barItems, sdui.Bi("暂未检测到明确技术栈", "No stacks detected")),
	)

	// 2. Engineering Hygiene Matrix Table (README / CI / AI Rules / Build / Recent Activity)
	rows := make([][]any, 0, len(rep.Repos))
	var readmeCount, ciCount, aiRuleCount int
	for _, r := range rep.Repos {
		if r.HasREADME {
			readmeCount++
		}
		if r.HasCI {
			ciCount++
		}
		if r.HasAIRules {
			aiRuleCount++
		}
		checkCell := func(enabled, ok bool) map[string]any {
			if !enabled {
				return map[string]any{"text": "·", "muted": true}
			}
			if ok {
				return map[string]any{"text": "✓", "tone": string(sdui.ToneSuccess)}
			}
			return map[string]any{"text": "—", "muted": true}
		}
		ageZh, ageEn := formatRelativeCommitAge(r.LastCommitUnix, now)
		if r.NonGit || r.LastCommitUnix == 0 {
			ageZh, ageEn = "—", "—"
		}
		score, total := r.HygieneScore(cfg)
		scoreTone := sdui.ToneSuccess
		if total > 1 && score*2 <= total {
			scoreTone = sdui.ToneWarning
		}
		rows = append(rows, []any{
			map[string]any{"text": r.Name, "weight": "medium"},
			map[string]any{"text": strings.Join(r.Stacks, " · "), "muted": true},
			checkCell(cfg.CheckREADME, r.HasREADME),
			checkCell(cfg.CheckCI, r.HasCI),
			checkCell(cfg.CheckAIRules, r.HasAIRules),
			map[string]any{"text": fmt.Sprintf("%d/%d", score, total), "tone": string(scoreTone)},
			map[string]any{"text": sdui.Bi(ageZh, ageEn), "muted": true},
		})
	}

	hygieneSummary := sdui.Bi(
		fmt.Sprintf("README %d/%d · CI %d/%d · AI 规则(AGENTS/CLAUDE.md) %d/%d", readmeCount, len(rep.Repos), ciCount, len(rep.Repos), aiRuleCount, len(rep.Repos)),
		fmt.Sprintf("README %d/%d · CI %d/%d · AI Rules %d/%d", readmeCount, len(rep.Repos), ciCount, len(rep.Repos), aiRuleCount, len(rep.Repos)),
	)

	hygieneTable := sdui.DataTableL(
		"insights-repo-table",
		[]any{
			sdui.Bi("项目", "Project"),
			sdui.Bi("技术栈", "Stack"),
			"README",
			"CI",
			sdui.Bi("AI 规则", "AI Rules"),
			sdui.Bi("规范分", "Score"),
			sdui.Bi("最近提交", "Activity"),
		},
		rows,
		map[string]any{
			"column_weights": []float64{1.2, 1.5, 0.55, 0.45, 0.65, 0.55, 0.85},
			"column_aligns":  []string{"left", "left", "center", "center", "center", "center", "right"},
			"empty_title":    sdui.Bi("暂无项目数据", "No projects"),
		},
	)

	hygieneCard := sdui.CardL(
		"insights-hygiene-card",
		sdui.Bi("工程规范与 AI 协作就绪度体检", "Engineering Hygiene & AI-Readiness Matrix"),
		hygieneSummary,
		fmt.Sprintf("%d", len(rep.Repos)),
		sdui.ToneNeutral,
		hygieneTable,
	)

	return []sdui.UINode{stackCard, hygieneCard}
}
