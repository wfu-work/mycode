package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func formInt(form map[string]any, key string) (int, bool) {
	if form == nil {
		return 0, false
	}
	v, ok := form[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	default:
		return 0, false
	}
}

func formBool(form map[string]any, key string, fallback bool) bool {
	if form == nil {
		return fallback
	}
	if b, ok := form[key].(bool); ok {
		return b
	}
	return fallback
}

func formString(form map[string]any, key string) (string, bool) {
	if form == nil {
		return "", false
	}
	v, ok := form[key]
	if !ok || v == nil {
		return "", false
	}
	if s, ok := v.(string); ok {
		return s, true
	}
	return "", false
}

func buildRepoReviewPrompt(r repoInsight, cfg insightsConfig) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("请对项目 `%s`（路径：`%s`", r.Name, r.Path))
	if !r.NonGit {
		b.WriteString(fmt.Sprintf("，分支：`%s`", r.CurrentBranch))
	}
	switch cfg.ReviewFocus {
	case "pre_commit":
		b.WriteString("）进行提交前 Diff 审查：\n")
		if r.DirtyTotal() > 0 {
			b.WriteString(fmt.Sprintf("1. 重点审查当前 %d 处未提交改动（暂存 %d / 修改 %d / 未跟踪 %d / 冲突 %d）", r.DirtyTotal(), r.StagedCount, r.ModifiedCount, r.UntrackedCount, r.ConflictCount))
			if len(r.DirtyFiles) > 0 {
				b.WriteString("，示例文件：" + strings.Join(r.DirtyFiles, ", "))
			}
			b.WriteString("。请逐项指出潜在 Bug、边界条件、调试残留代码，并生成可直接使用的 Commit Message。\n")
		} else {
			b.WriteString("1. 当前工作区暂无未提交改动，请检查最近一次提交的改动质量与潜在回归风险。\n")
		}
		if r.Ahead > 0 || r.Behind > 0 {
			b.WriteString(fmt.Sprintf("2. 远程同步状态为 ↑%d 待推送 / ↓%d 落后，请评估 rebase / merge 冲突风险。\n", r.Ahead, r.Behind))
		}
	case "hygiene":
		b.WriteString("）进行架构与工程规范治理审查：\n")
		score, total := r.HygieneScore(cfg)
		b.WriteString(fmt.Sprintf("1. 当前工程规范体检得分为 %d/%d（技术栈：%s）。请检查 README、CI 工作流、构建脚本及目录结构中缺失或可优化的规范项。\n", score, total, strings.Join(r.Stacks, " / ")))
		if cfg.CheckAIRules && !r.HasAIRules {
			b.WriteString("2. 该仓库尚未配置 AGENTS.md / CLAUDE.md AI 协作规范，请结合当前代码结构生成一份精简实用的规范草案。\n")
		}
		if r.CacheBytes > 0 {
			b.WriteString(fmt.Sprintf("3. 当前检测到约 %s 可再生构建缓存，请检查 .gitignore 与构建产物目录是否合理。\n", formatBytes(r.CacheBytes, r.CacheCapped)))
		}
	default:
		b.WriteString("）进行一次快速健康审查：\n")
		if r.DirtyTotal() > 0 {
			b.WriteString(fmt.Sprintf("1. 当前存在 %d 处未提交改动（暂存 %d / 修改 %d / 未跟踪 %d / 冲突 %d）", r.DirtyTotal(), r.StagedCount, r.ModifiedCount, r.UntrackedCount, r.ConflictCount))
			if len(r.DirtyFiles) > 0 {
				b.WriteString("，示例文件：" + strings.Join(r.DirtyFiles, ", "))
			}
			b.WriteString("。请检查变更风险、遗留调试代码，并给出清晰的提交建议与 Commit Message。\n")
		} else {
			b.WriteString("1. 当前工作树干净，请结合最近提交与项目结构指出可改进的工程健康点。\n")
		}
		if r.Ahead > 0 || r.Behind > 0 {
			b.WriteString(fmt.Sprintf("2. 远程同步状态为 ↑%d 待推送 / ↓%d 落后，请提醒合并或推送风险。\n", r.Ahead, r.Behind))
		}
		if cfg.CheckAIRules && !r.HasAIRules {
			b.WriteString("3. 该仓库尚未配置 AGENTS.md / CLAUDE.md 协作规范，如适合请给出精简草案建议。\n")
		}
	}
	if extra := strings.TrimSpace(cfg.ReviewExtraPrompt); extra != "" {
		b.WriteString("\n补充审查要求：\n")
		b.WriteString(extra)
		b.WriteString("\n")
	}
	return b.String()
}

func (e *insightsEngine) handleUIEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	act := strings.TrimSpace(ev.ActionID)
	viewReq := sdui.ViewRequest{ViewID: ev.ViewID}
	switch {
	case strings.HasPrefix(ev.ViewID, "settings:"):
		viewReq.Kind = "settings"
	case strings.HasPrefix(ev.ViewID, "inspector:"):
		viewReq.Kind = "inspector"
	case strings.HasPrefix(ev.ViewID, "slot:"):
		viewReq.Kind = "slot"
		viewReq.SlotID = sdui.SlotSidebarFooterWidgets
	default:
		viewReq.Kind = "page"
		viewReq.Route = "insights"
	}

	switch {
	case act == "open_insights_page":
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{
				PluginID: "mycode-workspace-insights",
				Route:    "insights",
			},
		}, nil

	case act == "open_cache_tab":
		e.mu.Lock()
		e.activeTab = 1
		e.tabInitialized = true
		e.pendingCleanAbs = ""
		e.mu.Unlock()
		return &sdui.UIResponse{
			OpenPluginTab: &sdui.PluginTabTarget{
				PluginID: "mycode-workspace-insights",
				Route:    "insights",
				Reload:   true,
			},
		}, nil

	case act == "settings_switch_tab":
		if idx, ok := formInt(ev.FormValues, "ins_settings_tab"); ok && idx >= 0 && idx <= 3 {
			e.mu.Lock()
			e.settingsTab = idx
			e.mu.Unlock()
		}
		rep := e.getReport(ctx, false)
		return e.renderView(viewReq, rep), nil

	case strings.HasPrefix(act, "settings_toggle_ignore:"):
		repoName := strings.TrimSpace(strings.TrimPrefix(act, "settings_toggle_ignore:"))
		cur := e.loadConfig(ctx)
		if repoName != "" {
			next := cur
			lowTarget := strings.ToLower(repoName)
			found := false
			kept := make([]string, 0, len(cur.IgnoredRepos)+1)
			for _, item := range cur.IgnoredRepos {
				if strings.ToLower(strings.TrimSpace(item)) == lowTarget {
					found = true
					continue
				}
				kept = append(kept, item)
			}
			var toast *sdui.ToastMessage
			if found {
				next.IgnoredRepos = kept
				toast = sdui.ToastBi("已恢复监控项目："+repoName, "Resumed monitoring: "+repoName, sdui.ToneSuccess)
			} else {
				next.IgnoredRepos = append(kept, repoName)
				toast = sdui.ToastBi("已排除项目："+repoName, "Ignored project: "+repoName, sdui.ToneNeutral)
			}
			e.saveConfig(ctx, next)
			fresh := e.getReport(ctx, true)
			resp := e.renderView(viewReq, fresh)
			resp.RefreshHost = []string{"sidebar_footer"}
			resp.Toast = toast
			return resp, nil
		}
		rep := e.getReport(ctx, false)
		return e.renderView(viewReq, rep), nil

	case act == "refresh_insights":
		e.mu.Lock()
		e.pendingCleanAbs = ""
		e.mu.Unlock()
		rep := e.getReport(ctx, true)
		resp := e.renderView(viewReq, rep)
		resp.Toast = sdui.ToastBi(
			fmt.Sprintf("已完成工作区体检（%d 个项目，%d 个有改动，%s 可清理缓存）", len(rep.Repos), rep.DirtyRepoCount, formatBytes(rep.TotalCacheBytes, false)),
			fmt.Sprintf("Workspace refreshed (%d projects, %d dirty, %s cache)", len(rep.Repos), rep.DirtyRepoCount, formatBytes(rep.TotalCacheBytes, false)),
			sdui.ToneSuccess,
		)
		return resp, nil

	case act == "switch_tab":
		if idx, ok := formInt(ev.FormValues, "insights_tab"); ok && idx >= 0 && idx <= 2 {
			e.mu.Lock()
			e.activeTab = idx
			e.pendingCleanAbs = ""
			e.mu.Unlock()
		}
		rep := e.getReport(ctx, false)
		return e.renderView(viewReq, rep), nil

	case act == "goto_cache_tab":
		e.mu.Lock()
		e.activeTab = 1
		e.pendingCleanAbs = ""
		e.mu.Unlock()
		rep := e.getReport(ctx, false)
		return e.renderView(viewReq, rep), nil

	case strings.HasPrefix(act, "filter_repos:"):
		if idx, err := strconv.Atoi(strings.TrimPrefix(act, "filter_repos:")); err == nil && idx >= 0 && idx <= 4 {
			e.mu.Lock()
			e.repoFilter = idx
			e.mu.Unlock()
		}
		rep := e.getReport(ctx, false)
		return e.renderView(viewReq, rep), nil

	case act == "copy_report":
		rep := e.getReport(ctx, false)
		md := buildMarkdownHealthReport(rep, e.now())
		return &sdui.UIResponse{
			CopyText: md,
			Toast:    sdui.ToastBi("已复制 Markdown 工作区健康报告", "Copied Markdown workspace health report", sdui.ToneSuccess),
		}, nil

	case act == "fetch_all":
		cfg := e.loadConfig(ctx)
		rep := e.getReport(ctx, false)
		okCount, failCount := 0, 0
		for _, r := range rep.Repos {
			if r.NonGit {
				continue
			}
			if err := e.fetchRepo(ctx, r, cfg); err != nil {
				failCount++
			} else {
				okCount++
			}
		}
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"workspace"}
		if failCount > 0 {
			resp.Toast = sdui.ToastBi(
				fmt.Sprintf("批量 Fetch 完成：成功 %d · 失败 %d（可能离线或无远程）", okCount, failCount),
				fmt.Sprintf("Batch fetch: %d ok · %d failed", okCount, failCount),
				sdui.ToneWarning,
			)
		} else {
			resp.Toast = sdui.ToastBi(
				fmt.Sprintf("已同步 %d 个 Git 仓库远程状态", okCount),
				fmt.Sprintf("Fetched %d Git repositories", okCount),
				sdui.ToneSuccess,
			)
		}
		return resp, nil

	case strings.HasPrefix(act, "fetch_repo:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "fetch_repo:"))
		cfg := e.loadConfig(ctx)
		rep := e.getReport(ctx, false)
		if err != nil || idx < 0 || idx >= len(rep.Repos) {
			return &sdui.UIResponse{Toast: sdui.ToastBi("未找到目标仓库", "Repository not found", sdui.ToneWarning)}, nil
		}
		target := rep.Repos[idx]
		if fErr := e.fetchRepo(ctx, target, cfg); fErr != nil {
			return &sdui.UIResponse{
				Toast: sdui.ToastBi(
					fmt.Sprintf("Fetch %s 失败：%s", target.Name, truncateRunes(fErr.Error(), 60)),
					fmt.Sprintf("Fetch %s failed: %s", target.Name, truncateRunes(fErr.Error(), 60)),
					sdui.ToneDanger,
				),
			}, nil
		}
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"workspace"}
		resp.Toast = sdui.ToastBi("已同步 "+target.Name+" 远程分支状态", "Fetched "+target.Name, sdui.ToneSuccess)
		return resp, nil

	case strings.HasPrefix(act, "copy_path:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "copy_path:"))
		rep := e.getReport(ctx, false)
		if err == nil && idx >= 0 && idx < len(rep.Repos) {
			r := rep.Repos[idx]
			return &sdui.UIResponse{
				CopyText: r.Path,
				Toast:    sdui.ToastBi("已复制路径："+r.Name, "Copied path: "+r.Name, sdui.ToneSuccess),
			}, nil
		}
		return &sdui.UIResponse{}, nil

	case strings.HasPrefix(act, "open_doc:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "open_doc:"))
		rep := e.getReport(ctx, false)
		if err == nil && idx >= 0 && idx < len(rep.Repos) {
			r := rep.Repos[idx]
			if r.PreviewDocRel != "" {
				return &sdui.UIResponse{
					OpenFilePreview: &sdui.FilePreviewTarget{
						Path: filepath.Join(r.Path, filepath.FromSlash(r.PreviewDocRel)),
						Line: 1,
					},
				}, nil
			}
		}
		return &sdui.UIResponse{Toast: sdui.ToastBi("该项目未检测到可预览文档", "No previewable doc found", sdui.ToneNeutral)}, nil

	case strings.HasPrefix(act, "open_remote:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "open_remote:"))
		rep := e.getReport(ctx, false)
		if err == nil && idx >= 0 && idx < len(rep.Repos) && rep.Repos[idx].RemoteURL != "" {
			return &sdui.UIResponse{OpenExternalURL: rep.Repos[idx].RemoteURL}, nil
		}
		return &sdui.UIResponse{Toast: sdui.ToastBi("未检测到可打开的远程仓库主页", "No web remote URL found", sdui.ToneNeutral)}, nil

	case strings.HasPrefix(act, "review_repo:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "review_repo:"))
		cfg := e.loadConfig(ctx)
		rep := e.getReport(ctx, false)
		if err == nil && idx >= 0 && idx < len(rep.Repos) {
			r := rep.Repos[idx]
			return &sdui.UIResponse{
				InsertPrompt: buildRepoReviewPrompt(r, cfg),
				Toast:        sdui.ToastBi("已填入 "+r.Name+" 的 AI 审查提示词", "Inserted AI review prompt for "+r.Name, sdui.ToneAccent),
			}, nil
		}
		return &sdui.UIResponse{}, nil

	case strings.HasPrefix(act, "ask_cleanup:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "ask_cleanup:"))
		rep := e.getReport(ctx, false)
		if err == nil && idx >= 0 && idx < len(rep.AllCaches) {
			e.mu.Lock()
			e.pendingCleanAbs = rep.AllCaches[idx].AbsPath
			e.mu.Unlock()
		}
		return e.renderView(viewReq, rep), nil

	case act == "cancel_cleanup":
		e.mu.Lock()
		e.pendingCleanAbs = ""
		e.mu.Unlock()
		rep := e.getReport(ctx, false)
		return e.renderView(viewReq, rep), nil

	case strings.HasPrefix(act, "confirm_cleanup:"):
		idx, err := strconv.Atoi(strings.TrimPrefix(act, "confirm_cleanup:"))
		cfg := e.loadConfig(ctx)
		rep := e.getReport(ctx, false)
		if err != nil || idx < 0 || idx >= len(rep.AllCaches) {
			return &sdui.UIResponse{Toast: sdui.ToastBi("目标缓存目录已失效，请刷新", "Cache directory no longer present", sdui.ToneWarning)}, nil
		}
		target := rep.AllCaches[idx]
		verified, vErr := verifySafeCacheTarget(rep.Repos, target.AbsPath, cfg)
		if vErr != nil {
			return &sdui.UIResponse{
				Toast: sdui.ToastBi("安全拦截："+vErr.Error(), "Blocked: "+vErr.Error(), sdui.ToneDanger),
			}, nil
		}
		if rmErr := e.cache.RemoveCacheDir(verified.AbsPath); rmErr != nil {
			return &sdui.UIResponse{
				Toast: sdui.ToastBi("清理失败："+rmErr.Error(), "Cleanup failed: "+rmErr.Error(), sdui.ToneDanger),
			}, nil
		}
		e.mu.Lock()
		e.pendingCleanAbs = ""
		e.mu.Unlock()
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"sidebar_footer"}
		resp.Toast = sdui.ToastBi(
			fmt.Sprintf("已安全清理 %s/%s，释放 %s", verified.RepoName, verified.RelPath, formatBytes(target.SizeBytes, target.Capped)),
			fmt.Sprintf("Cleaned %s/%s, freed %s", verified.RepoName, verified.RelPath, formatBytes(target.SizeBytes, target.Capped)),
			sdui.ToneSuccess,
		)
		return resp, nil

	case act == "save_settings_diagnostics", act == "save_settings":
		cur := e.loadConfig(ctx)
		next := cur
		if idx, ok := formInt(ev.FormValues, "ins_cache_warn_idx"); ok && idx >= 0 && idx < len(cacheWarnMBOptions) {
			next.CacheWarnMB = cacheWarnMBOptions[idx]
		}
		if idx, ok := formInt(ev.FormValues, "ins_stale_days_idx"); ok && idx >= 0 && idx < len(staleDaysOptions) {
			next.StaleDays = staleDaysOptions[idx]
		}
		if idx, ok := formInt(ev.FormValues, "ins_behind_warn_idx"); ok && idx >= 0 && idx < len(behindWarnOptions) {
			next.BehindWarnCommits = behindWarnOptions[idx]
		}
		if idx, ok := formInt(ev.FormValues, "ins_report_ttl_idx"); ok && idx >= 0 && idx < len(reportTTLOptions) {
			next.ReportCacheTTLSec = reportTTLOptions[idx]
		}
		if idx, ok := formInt(ev.FormValues, "ins_cache_max_entries_idx"); ok && idx >= 0 && idx < len(cacheMaxEntOptions) {
			next.CacheMaxEntries = cacheMaxEntOptions[idx]
		}
		next.IgnoreNonGitFolders = formBool(ev.FormValues, "ins_ignore_nongit", cur.IgnoreNonGitFolders)
		if rawIgn, ok := formString(ev.FormValues, "ins_ignored_repos"); ok {
			next.IgnoredRepos = parseCSVTokens(rawIgn)
		}
		// Backwards-compatible legacy save_settings payload support.
		if act == "save_settings" {
			next.ScanCaches = formBool(ev.FormValues, "ins_scan_caches", cur.ScanCaches)
		}
		e.saveConfig(ctx, next)
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"sidebar_footer"}
		resp.Toast = sdui.ToastBi("已保存体检阈值与扫描策略", "Saved diagnostics & scan policy", sdui.ToneSuccess)
		return resp, nil

	case act == "save_settings_cache":
		cur := e.loadConfig(ctx)
		next := cur
		next.ScanCaches = formBool(ev.FormValues, "ins_scan_caches", cur.ScanCaches)
		next.CacheEcoFrontend = formBool(ev.FormValues, "ins_cache_eco_fe", cur.CacheEcoFrontend)
		next.CacheEcoMobile = formBool(ev.FormValues, "ins_cache_eco_mob", cur.CacheEcoMobile)
		next.CacheEcoSystems = formBool(ev.FormValues, "ins_cache_eco_sys", cur.CacheEcoSystems)
		next.ProtectNodeModules = formBool(ev.FormValues, "ins_protect_nm", cur.ProtectNodeModules)
		next.ProtectVenv = formBool(ev.FormValues, "ins_protect_venv", cur.ProtectVenv)
		if idx, ok := formInt(ev.FormValues, "ins_min_cache_item_idx"); ok && idx >= 0 && idx < len(minCacheItemOptions) {
			next.MinCacheItemMB = minCacheItemOptions[idx]
		}
		droppedUnsafe := 0
		if rawExtra, ok := formString(ev.FormValues, "ins_extra_cache_dirs"); ok {
			tokens := parseCSVTokens(rawExtra)
			safe := sanitizeExtraCacheDirs(tokens)
			droppedUnsafe = len(tokens) - len(safe)
			next.ExtraCacheDirs = safe
		}
		e.saveConfig(ctx, next)
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"sidebar_footer"}
		if droppedUnsafe > 0 {
			resp.Toast = sdui.ToastBi(
				fmt.Sprintf("已保存缓存策略（自动拦截 %d 项不安全或敏感目录）", droppedUnsafe),
				fmt.Sprintf("Saved cache policy (filtered %d unsafe path(s))", droppedUnsafe),
				sdui.ToneWarning,
			)
		} else {
			resp.Toast = sdui.ToastBi("已保存缓存清理与白名单策略", "Saved cache audit & whitelist policy", sdui.ToneSuccess)
		}
		return resp, nil

	case act == "save_settings_hygiene":
		cur := e.loadConfig(ctx)
		next := cur
		next.CheckREADME = formBool(ev.FormValues, "ins_chk_readme", cur.CheckREADME)
		next.CheckCI = formBool(ev.FormValues, "ins_chk_ci", cur.CheckCI)
		next.CheckAIRules = formBool(ev.FormValues, "ins_chk_ai", cur.CheckAIRules)
		next.CheckBuildScript = formBool(ev.FormValues, "ins_chk_build", cur.CheckBuildScript)
		if idx, ok := formInt(ev.FormValues, "ins_review_focus_idx"); ok && idx >= 0 && idx < len(reviewFocusValues) {
			next.ReviewFocus = reviewFocusValues[idx]
		}
		if idx, ok := formInt(ev.FormValues, "ins_fetch_timeout_idx"); ok && idx >= 0 && idx < len(fetchTimeoutOptions) {
			next.FetchTimeoutSec = fetchTimeoutOptions[idx]
		}
		next.FetchPrune = formBool(ev.FormValues, "ins_fetch_prune", cur.FetchPrune)
		if rawExtra, ok := formString(ev.FormValues, "ins_review_extra_prompt"); ok {
			next.ReviewExtraPrompt = strings.TrimSpace(rawExtra)
		}
		e.saveConfig(ctx, next)
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.Toast = sdui.ToastBi("已保存工程规范与 AI 审查策略", "Saved engineering hygiene & AI review policy", sdui.ToneSuccess)
		return resp, nil

	case act == "save_settings_display":
		cur := e.loadConfig(ctx)
		next := cur
		if idx, ok := formInt(ev.FormValues, "ins_footer_mode_idx"); ok && idx >= 0 && idx < len(footerModeValues) {
			next.FooterSlotMode = footerModeValues[idx]
		}
		if idx, ok := formInt(ev.FormValues, "ins_default_tab_idx"); ok && idx >= 0 && idx <= 2 {
			next.DefaultTab = idx
		}
		if idx, ok := formInt(ev.FormValues, "ins_default_sort_idx"); ok && idx >= 0 && idx < len(defaultSortValues) {
			next.DefaultSort = defaultSortValues[idx]
		}
		e.saveConfig(ctx, next)
		e.mu.Lock()
		e.activeTab = next.DefaultTab
		e.tabInitialized = true
		e.mu.Unlock()
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"sidebar_footer"}
		resp.Toast = sdui.ToastBi("已保存界面注入与展示偏好", "Saved display & injection preferences", sdui.ToneSuccess)
		return resp, nil

	case act == "reset_settings":
		def := defaultInsightsConfig()
		e.saveConfig(ctx, def)
		e.mu.Lock()
		e.activeTab = def.DefaultTab
		e.tabInitialized = true
		e.mu.Unlock()
		fresh := e.getReport(ctx, true)
		resp := e.renderView(viewReq, fresh)
		resp.RefreshHost = []string{"sidebar_footer"}
		resp.Toast = sdui.ToastBi("已恢复工作区洞察默认配置", "Reset Workspace Insights settings to defaults", sdui.ToneSuccess)
		return resp, nil
	}

	return &sdui.UIResponse{}, nil
}

func (e *insightsEngine) handleSlashCommand(ctx context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
	arg := strings.TrimSpace(req.Args)
	low := strings.ToLower(arg)

	if arg == "" {
		return &sidecar.ComposerCommandInvokeResponse{
			Handled: true,
			OpenPluginTab: &sdui.PluginTabTarget{
				PluginID: "mycode-workspace-insights",
				Route:    "insights",
			},
		}, nil
	}

	if low == "fetch" {
		cfg := e.loadConfig(ctx)
		rep := e.getReport(ctx, false)
		okC := 0
		for _, r := range rep.Repos {
			if !r.NonGit && e.fetchRepo(ctx, r, cfg) == nil {
				okC++
			}
		}
		e.invalidateCache()
		return &sidecar.ComposerCommandInvokeResponse{
			Handled: true,
			Toast:   sdui.ToastBi(fmt.Sprintf("已批量 Fetch %d 个 Git 仓库", okC), fmt.Sprintf("Fetched %d Git repos", okC), sdui.ToneSuccess),
			OpenPluginTab: &sdui.PluginTabTarget{
				PluginID: "mycode-workspace-insights",
				Route:    "insights",
				Reload:   true,
			},
		}, nil
	}

	cfg := e.loadConfig(ctx)
	rep := e.getReport(ctx, true)
	if low == "review" {
		// Target active worktree repo or first dirty repo.
		for _, r := range rep.Repos {
			if r.IsActive || (req.WorktreePath != "" && strings.HasPrefix(filepath.Clean(req.WorktreePath), filepath.Clean(r.Path))) {
				return &sidecar.ComposerCommandInvokeResponse{
					Handled: true,
					Prompt:  buildRepoReviewPrompt(r, cfg),
				}, nil
			}
		}
		for _, r := range rep.Repos {
			if r.DirtyTotal() > 0 {
				return &sidecar.ComposerCommandInvokeResponse{
					Handled: true,
					Prompt:  buildRepoReviewPrompt(r, cfg),
				}, nil
			}
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled: true,
			Prompt:  "请基于以下工作区实时体检快照，帮我排查潜在风险与优化优先级：\n\n" + buildMarkdownHealthReport(rep, e.now()),
		}, nil
	}

	// Match a specific repo by name substring
	for _, r := range rep.Repos {
		if strings.EqualFold(r.Name, arg) || strings.Contains(strings.ToLower(r.Name), low) {
			return &sidecar.ComposerCommandInvokeResponse{
				Handled: true,
				Prompt:  buildRepoReviewPrompt(r, cfg),
			}, nil
		}
	}

	return &sidecar.ComposerCommandInvokeResponse{
		Handled: true,
		Toast:   sdui.ToastBi("未匹配到项目「"+arg+"」，已为你打开工作区洞察看板", "Repo not found; opening Workspace Insights", sdui.ToneNeutral),
		OpenPluginTab: &sdui.PluginTabTarget{
			PluginID: "mycode-workspace-insights",
			Route:    "insights",
		},
	}, nil
}

func buildServer(in io.Reader, out io.Writer, readerOverride workspaceReader) *sidecar.Server {
	return buildServerWithDeps(in, out, readerOverride, nil, nil, nil)
}

func buildServerWithDeps(
	in io.Reader,
	out io.Writer,
	readerOverride workspaceReader,
	kvOverride kvStore,
	gitOverride gitRunner,
	cacheOverride cacheInspector,
) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	var rd workspaceReader = srv.Host()
	if readerOverride != nil {
		rd = readerOverride
	}
	var kv kvStore = srv.Host()
	if kvOverride != nil {
		kv = kvOverride
	}

	eng := newInsightsEngine(rd, kv, gitOverride, cacheOverride)

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			rep := eng.getReport(ctx, false)
			return eng.renderView(req, rep), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			return eng.handleUIEvent(ctx, ev)
		},
	)
	srv.HandleComposerCommand(func(ctx context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		return eng.handleSlashCommand(ctx, req)
	})
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	_ = srv.Serve(context.Background())
}
