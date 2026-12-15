package main

import (
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func fitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
	props := map[string]any{"gap": gap, "fit_content": true}
	if justify != "" {
		props["justify"] = justify
	}
	if align != "" {
		props["align"] = align
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeRow, Props: props, Children: children}
}

func kpiCard(id string, label any, value string, delta, caption any, tone sdui.Tone) sdui.UINode {
	props := map[string]any{"label": label, "value": value}
	if delta != nil {
		props["delta"] = delta
	}
	if caption != nil {
		props["caption"] = caption
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeKpiMetric, Tone: tone, Props: props}
}

func switchRow(id, bindKey string, label, subtitle any, checked bool) sdui.UINode {
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeSwitch,
		BindKey: bindKey,
		Props: map[string]any{
			"label":    label,
			"subtitle": subtitle,
			"checked":  checked,
		},
	}
}

func (tp *trackerPlugin) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	if req.Kind == "inspector" || strings.HasPrefix(req.ViewID, "inspector:") {
		return tp.renderInspector()
	}
	return tp.renderSettingsPage(req)
}

func (tp *trackerPlugin) renderSettingsPage(req sdui.ViewRequest) *sdui.UIResponse {
	tp.mu.RLock()
	uiSt := tp.ui
	feat := tp.features
	hideDemos := tp.hideDemos
	sources := make(map[sourceKind]sourceConfig, len(tp.sources))
	for k, v := range tp.sources {
		sources[k] = v
	}
	remoteCounts := make(map[sourceKind]int, len(tp.remoteRecords))
	for k, list := range tp.remoteRecords {
		remoteCounts[k] = len(list)
	}
	localCount := len(tp.localRecords)
	recs := tp.allRecordsLocked()
	configuredRemote, enabledRemote := tp.activeRemoteSourcesLocked()
	tp.mu.RUnlock()

	if !isValidSource(uiSt.SelectedSource) {
		uiSt.SelectedSource = sourceGitHub
	}

	issueCount, prCount, activeCount, demoCount := 0, 0, 0, 0
	for _, r := range recs {
		if r.Kind == "pr" {
			prCount++
		} else {
			issueCount++
		}
		if isActiveStatus(r.Status) {
			activeCount++
		}
		if r.IsDemo {
			demoCount++
		}
	}

	var children []sdui.UINode
	if req.Kind != "settings" {
		children = append(children, sdui.PageHeader(
			"lt-hdr",
			sdui.Bi("工单追踪", "Issue Tracker"),
			sdui.Bi("一站式连接 Linear、GitHub、GitLab 与本地工单库，在对话中随时通过 @issue / @pr 挂载需求上下文", "Connect Linear, GitHub, GitLab, or local tickets for @issue / @pr context mentions"),
		))
	}

	// Top status pill + 4-tab switcher + Sync All button
	pillText := sdui.Bi(fmt.Sprintf("本地模式 · %d 条", len(recs)), fmt.Sprintf("Local · %d items", len(recs)))
	pillTone := sdui.ToneNeutral
	if enabledRemote > 0 {
		pillText = sdui.Bi(fmt.Sprintf("已接入 %d 个平台 · %d 条", enabledRemote, len(recs)), fmt.Sprintf("%d Source(s) · %d items", enabledRemote, len(recs)))
		pillTone = sdui.ToneSuccess
	} else if demoCount > 0 && localCount == 0 {
		pillText = sdui.Bi(fmt.Sprintf("示例模式 · %d 条", demoCount), fmt.Sprintf("Demo · %d items", demoCount))
		pillTone = sdui.ToneAccent
	} else if localCount > 0 {
		pillText = sdui.Bi(fmt.Sprintf("本地工单 · %d 条", localCount), fmt.Sprintf("Local · %d items", localCount))
		pillTone = sdui.ToneSuccess
	}

	children = append(children, sdui.Row(
		"tr-top-nav", 10, "space-between", "center",
		fitRow(
			"tr-top-left", 0, "start", "center",
			sdui.Segmented(
				"tr-tab-seg",
				"tr_active_tab",
				[]any{
					sdui.Bi("数据源配置", "Sources"),
					sdui.Bi(fmt.Sprintf("工单列表 (%d)", len(recs)), fmt.Sprintf("Issues (%d)", len(recs))),
					sdui.Bi("增强能力", "Features"),
					sdui.Bi("使用指南", "Guide"),
				},
				uiSt.ActiveTab,
				"switch_tab",
			),
		),
		fitRow(
			"tr-top-right", 8, "end", "center",
			sdui.StatusPillL("tr-status-pill", pillText, pillTone),
			sdui.UINode{
				ID:       "tr-sync-all-btn",
				Kind:     sdui.NodeButton,
				ActionID: "sync_all",
				Props: map[string]any{
					"label":    sdui.Bi("立即同步", "Sync Now"),
					"variant":  "secondary",
					"icon":     "refresh",
					"disabled": enabledRemote == 0,
				},
			},
		),
	))

	if strings.TrimSpace(uiSt.LastNotice) != "" {
		children = append(children, sdui.Inset(
			"tr-notice-banner",
			sdui.Row(
				"tr-notice-row", 8, "space-between", "center",
				sdui.TextL("tr-notice-txt", uiSt.LastNotice, 12, "medium", false, uiSt.LastNoticeTone),
				sdui.UINode{
					ID:       "tr-notice-dismiss",
					Kind:     sdui.NodeButton,
					ActionID: "dismiss_notice",
					Props:    map[string]any{"label": sdui.Bi("关闭", "Dismiss"), "variant": "ghost"},
				},
			),
		))
	}

	switch uiSt.ActiveTab {
	case 1:
		children = append(children, tp.renderRecordsTab(uiSt, recs, issueCount, prCount, activeCount, demoCount, hideDemos))
	case 2:
		children = append(children, tp.renderFeaturesTab(feat))
	case 3:
		children = append(children, tp.renderGuideTab(enabledRemote, localCount))
	default:
		children = append(children, tp.renderSourcesTab(uiSt, sources, remoteCounts, localCount, configuredRemote, enabledRemote, len(recs), issueCount, prCount, activeCount, feat))
	}

	root := sdui.Column("linear-tracker-settings-root", 14, children...)
	return &sdui.UIResponse{Root: &root}
}

func (tp *trackerPlugin) renderSourcesTab(
	uiSt uiState,
	sources map[sourceKind]sourceConfig,
	remoteCounts map[sourceKind]int,
	localCount, configuredRemote, enabledRemote, totalRecs, issueCount, prCount, activeCount int,
	feat featureConfig,
) sdui.UINode {
	// 3 clean, non-truncating KPI cards
	modeVal := "本地 / 示例"
	modeTone := sdui.ToneAccent
	var modeDelta any = sdui.Bi("开箱即用", "Ready")
	if enabledRemote > 0 {
		modeVal = fmt.Sprintf("%d 个远端源", enabledRemote)
		modeTone = sdui.ToneSuccess
		modeDelta = sdui.Bi("已同步", "Connected")
	} else if configuredRemote > 0 {
		modeVal = fmt.Sprintf("%d 个已暂停", configuredRemote)
		modeTone = sdui.ToneWarning
		modeDelta = sdui.Bi("待启用", "Paused")
	} else if localCount > 0 {
		modeVal = "本地工单库"
		modeTone = sdui.ToneSuccess
		modeDelta = sdui.Bi("离线持久化", "Offline")
	}

	toolCount := 0
	if feat.RenderTestReports {
		toolCount++
	}
	if feat.RenderSQLTables {
		toolCount++
	}
	if feat.RenderJSONTables {
		toolCount++
	}

	kpis := sdui.Grid(
		"tr-kpis", 3, 10,
		kpiCard(
			"tr-k1",
			sdui.Bi("数据源状态", "Data Sources"),
			modeVal,
			modeDelta,
			sdui.Bi("支持 Linear · GitHub · GitLab · 本地", "Linear · GitHub · GitLab · Local"),
			modeTone,
		),
		kpiCard(
			"tr-k2",
			sdui.Bi("可引用条目", "Quotable Items"),
			fmt.Sprintf("%d", totalRecs),
			sdui.Bi(fmt.Sprintf("%d 进行中", activeCount), fmt.Sprintf("%d active", activeCount)),
			sdui.Bi(fmt.Sprintf("%d 个工单 (@issue) · %d 个 PR (@pr)", issueCount, prCount), fmt.Sprintf("%d issues · %d PRs", issueCount, prCount)),
			sdui.ToneAccent,
		),
		kpiCard(
			"tr-k3",
			sdui.Bi("卡片增强引擎", "Rich Tool Cards"),
			fmt.Sprintf("%d / 3 开启", toolCount),
			sdui.Bi("@issue · @pr", "@issue · @pr"),
			sdui.Bi("测试报告 · SQL 表格 · JSON 表格", "Test reports · SQL & JSON tables"),
			sdui.ToneSuccess,
		),
	)

	// Left rail: 4 platform brand pills with full-color logos, concise taglines, and live counts
	railItems := make([]sdui.UINode, 0, len(allSources))
	for _, meta := range allSources {
		cfg := sources[meta.ID]
		cnt := remoteCounts[meta.ID]
		if meta.ID == sourceLocal {
			cnt = localCount
		}
		props := map[string]any{
			"title":     sdui.Bi(meta.NameZH, meta.NameEN),
			"subtitle":  sdui.Bi(meta.TaglineZH, meta.TaglineEN),
			"icon":      meta.Icon,
			"icon_size": 26.0,
			"variant":   "channel_pill",
			"selected":  uiSt.SelectedSource == meta.ID,
		}
		if cnt > 0 {
			props["meta"] = fmt.Sprintf("%d", cnt)
			props["meta_badge"] = true
		}
		if meta.ID == sourceLocal {
			if localCount > 0 {
				props["dot_tone"] = string(sdui.ToneSuccess)
			}
		} else if cfg.isConfigured(meta.ID) && cfg.Enabled {
			if cfg.LastStatus == "error" {
				props["dot_tone"] = string(sdui.ToneDanger)
			} else {
				props["dot_tone"] = string(sdui.ToneSuccess)
			}
		} else if cfg.isConfigured(meta.ID) {
			props["dot_tone"] = string(sdui.ToneWarning)
		}
		railItems = append(railItems, sdui.UINode{
			ID:       "tr-rail-" + string(meta.ID),
			Kind:     sdui.NodeListItem,
			ActionID: "select_source:" + string(meta.ID),
			Tone:     sdui.ToneAccent,
			Props:    props,
		})
	}
	leftRail := sdui.Column("tr-rail", 8, railItems...)

	// Right pane: active source config card + setup guide card
	meta := sourceMetaByID(uiSt.SelectedSource)
	cfg := sources[meta.ID]
	syncedCnt := remoteCounts[meta.ID]
	if meta.ID == sourceLocal {
		syncedCnt = localCount
	}
	editing := uiSt.EditingSource == meta.ID || !cfg.isConfigured(meta.ID) || meta.ID == sourceLocal

	rightPane := sdui.Column(
		"tr-detail-pane", 12,
		tp.renderSourceCard(meta, cfg, syncedCnt, editing),
		renderSourceGuideCard(meta),
	)

	split := sdui.UINode{
		ID:   "tr-split-workspace",
		Kind: sdui.NodeSplitPane,
		Props: map[string]any{
			"left_width": 192.0,
			"gap":        14.0,
		},
		Children: []sdui.UINode{leftRail, rightPane},
	}

	return sdui.Column("tr-sources-tab", 14, kpis, split)
}

func (tp *trackerPlugin) renderSourceCard(meta sourceMeta, cfg sourceConfig, syncedCount int, editing bool) sdui.UINode {
	idSuffix := string(meta.ID)
	badgeTxt := sdui.Bi("未配置", "Not Configured")
	badgeTone := sdui.ToneNeutral
	if meta.ID == sourceLocal {
		badgeTxt = sdui.Bi(fmt.Sprintf("已存 %d 条", syncedCount), fmt.Sprintf("%d Saved", syncedCount))
		badgeTone = sdui.ToneSuccess
	} else if cfg.isConfigured(meta.ID) && cfg.Enabled {
		if cfg.LastStatus == "error" {
			badgeTxt = sdui.Bi("同步异常", "Sync Error")
			badgeTone = sdui.ToneDanger
		} else {
			badgeTxt = sdui.Bi(fmt.Sprintf("已启用 · %d 条", syncedCount), fmt.Sprintf("Active · %d", syncedCount))
			badgeTone = sdui.ToneSuccess
		}
	} else if cfg.isConfigured(meta.ID) {
		badgeTxt = sdui.Bi("已暂停", "Paused")
		badgeTone = sdui.ToneWarning
	}

	var body []sdui.UINode

	if meta.ID == sourceLocal {
		prefix := strings.TrimSpace(cfg.Target)
		if prefix == "" {
			prefix = "LOCAL"
		}
		body = append(body,
			sdui.Grid(
				"tr-local-metrics", 2, 10,
				sdui.Inset(
					"tr-local-m1",
					sdui.TextL("tr-local-m1-l", sdui.Bi("本地工单数量", "Local Tickets"), 11, "regular", true, ""),
					sdui.TextL("tr-local-m1-v", fmt.Sprintf("%d 条", syncedCount), 14, "semibold", false, sdui.ToneAccent),
				),
				sdui.Inset(
					"tr-local-m2",
					sdui.TextL("tr-local-m2-l", sdui.Bi("存储方式", "Storage"), 11, "regular", true, ""),
					sdui.TextL("tr-local-m2-v", sdui.Bi("本地持久化 KV（离线可用）", "Local KV (Offline Ready)"), 12.5, "medium", false, sdui.ToneSuccess),
				),
			),
			sdui.UINode{
				ID:      "tr-in-target-local",
				Kind:    sdui.NodeInput,
				BindKey: "tr_target_local",
				Props: map[string]any{
					"label":       sdui.Bi(meta.TargetLabelZH, meta.TargetLabelEN),
					"placeholder": meta.TargetPlaceholder,
					"value":       prefix,
				},
			},
			sdui.TextL("tr-local-hint", sdui.Bi(meta.TargetHelpZH, meta.TargetHelpEN), 11.5, "regular", true, ""),
			sdui.Row(
				"tr-local-actions", 8, "space-between", "center",
				sdui.UINode{
					ID:       "tr-local-open-list",
					Kind:     sdui.NodeButton,
					ActionID: "open_create_local",
					Props:    map[string]any{"label": sdui.Bi("去新建本地工单", "New Local Ticket"), "variant": "secondary", "icon": "plus"},
				},
				sdui.UINode{
					ID:       "tr-local-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_source:local",
					Props:    map[string]any{"label": sdui.Bi("保存前缀", "Save Prefix"), "variant": "accent", "icon": "check_circle"},
				},
			),
		)
		cardBody := append([]sdui.UINode{
			sdui.TextL("tr-desc-local", sdui.Bi(meta.DescZH, meta.DescEN), 12, "regular", true, ""),
		}, body...)
		card := sdui.CardL(
			"tr-card-local",
			sdui.Bi(meta.NameZH, meta.NameEN),
			sdui.Bi(meta.TaglineZH+" · 加密 KV 存储", meta.TaglineEN+" · Local KV"),
			badgeTxt,
			badgeTone,
			cardBody...,
		)
		card.Props["icon"] = meta.Icon
		card.Props["icon_size"] = 30.0
		card.Props["header_divider"] = true
		return card
	}

	if !editing && cfg.isConfigured(meta.ID) {
		lastSyncStr := "尚未同步"
		lastSyncTone := sdui.ToneNeutral
		if !cfg.LastSyncAt.IsZero() {
			if cfg.LastStatus == "ok" {
				lastSyncStr = cfg.LastSyncAt.Local().Format("01-02 15:04:05") + fmt.Sprintf(" · %d 条", cfg.LastCount)
				lastSyncTone = sdui.ToneSuccess
			} else {
				lastSyncStr = cfg.LastSyncAt.Local().Format("01-02 15:04:05") + " · 失败"
				lastSyncTone = sdui.ToneDanger
			}
		}
		targetDisplay := strings.TrimSpace(cfg.Target)
		if targetDisplay == "" {
			targetDisplay = "全部团队"
		}
		tokDisplay := "未设置（公开匿名）"
		if strings.TrimSpace(cfg.APIToken) != "" {
			tokDisplay = maskSecret(cfg.APIToken)
		}

		body = append(body,
			sdui.Grid(
				"tr-ov-grid-"+idSuffix, 2, 10,
				sdui.Inset(
					"tr-ov-target-"+idSuffix,
					sdui.TextL("tr-ov-target-l-"+idSuffix, sdui.Bi(meta.TargetLabelZH, meta.TargetLabelEN), 11, "regular", true, ""),
					sdui.TextL("tr-ov-target-v-"+idSuffix, targetDisplay, 13, "semibold", false, ""),
				),
				sdui.Inset(
					"tr-ov-sync-"+idSuffix,
					sdui.TextL("tr-ov-sync-l-"+idSuffix, sdui.Bi("最近同步", "Last Sync"), 11, "regular", true, ""),
					sdui.TextL("tr-ov-sync-v-"+idSuffix, lastSyncStr, 12.5, "medium", false, lastSyncTone),
				),
			),
			sdui.KeyValueRow("tr-ov-token-"+idSuffix, "API 令牌", tokDisplay, true, sdui.ToneNeutral),
			sdui.KeyValueRow("tr-ov-host-"+idSuffix, "允许域名白名单", meta.Host, true, sdui.ToneNeutral),
		)
		if strings.TrimSpace(cfg.AccountInfo) != "" {
			body = append(body, sdui.KeyValueRow("tr-ov-acct-"+idSuffix, "连接验证", cfg.AccountInfo, false, sdui.ToneSuccess))
		}
		if cfg.LastStatus == "error" && strings.TrimSpace(cfg.LastError) != "" {
			body = append(body, sdui.Inset(
				"tr-ov-err-"+idSuffix,
				sdui.TextL("tr-ov-err-t-"+idSuffix, "最近错误："+cfg.LastError, 11.5, "medium", false, sdui.ToneDanger),
			))
		}

		toggleLbl := sdui.Bi("暂停", "Pause")
		if !cfg.Enabled {
			toggleLbl = sdui.Bi("启用", "Enable")
		}
		body = append(body,
			sdui.Row(
				"tr-ov-actions-"+idSuffix, 8, "space-between", "center",
				fitRow(
					"tr-ov-left-"+idSuffix, 4, "start", "center",
					sdui.UINode{
						ID:       "tr-edit-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "edit_source:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("编辑配置", "Edit"), "variant": "ghost", "icon": "edit"},
					},
					sdui.UINode{
						ID:       "tr-toggle-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "toggle_source:" + idSuffix,
						Props:    map[string]any{"label": toggleLbl, "variant": "ghost", "icon": "power"},
					},
				),
				fitRow(
					"tr-ov-right-"+idSuffix, 8, "end", "center",
					sdui.UINode{
						ID:       "tr-test-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "test_source:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("测试连接", "Test"), "variant": "secondary", "icon": "plug"},
					},
					sdui.UINode{
						ID:       "tr-sync-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "sync_source:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("拉取同步", "Sync"), "variant": "accent", "icon": "refresh"},
					},
					sdui.UINode{
						ID:       "tr-clear-" + idSuffix,
						Kind:     sdui.NodeButton,
						ActionID: "remove_source:" + idSuffix,
						Props:    map[string]any{"label": sdui.Bi("移除", "Remove"), "variant": "danger_outline"},
					},
				),
			),
		)
	} else {
		tokPlaceholder := meta.TokenPlaceholder
		if strings.TrimSpace(cfg.APIToken) != "" {
			tokPlaceholder = "留空保留已保存令牌：" + maskSecret(cfg.APIToken)
		}
		defaultEnabled := true
		if cfg.isConfigured(meta.ID) {
			defaultEnabled = cfg.Enabled
		}
		limitVal := fmt.Sprintf("%d", cfg.effectiveLimit())

		body = append(body,
			sdui.UINode{
				ID:      "tr-in-target-" + idSuffix,
				Kind:    sdui.NodeInput,
				BindKey: "tr_target_" + idSuffix,
				Props: map[string]any{
					"label":       sdui.Bi(meta.TargetLabelZH, meta.TargetLabelEN),
					"placeholder": meta.TargetPlaceholder,
					"value":       cfg.Target,
				},
			},
			sdui.TextL("tr-in-target-help-"+idSuffix, sdui.Bi(meta.TargetHelpZH, meta.TargetHelpEN), 11.5, "regular", true, ""),
			sdui.UINode{
				ID:      "tr-in-token-" + idSuffix,
				Kind:    sdui.NodeSecretInput,
				BindKey: "tr_token_" + idSuffix,
				Props: map[string]any{
					"label":       sdui.Bi(meta.TokenLabelZH, meta.TokenLabelEN),
					"placeholder": tokPlaceholder,
					"value":       "",
				},
			},
			sdui.UINode{
				ID:      "tr-in-limit-" + idSuffix,
				Kind:    sdui.NodeInput,
				BindKey: "tr_limit_" + idSuffix,
				Props: map[string]any{
					"label":       sdui.Bi("单次同步条目上限（1–100）", "Max Items per Sync (1–100)"),
					"placeholder": "25",
					"value":       limitVal,
				},
			},
			switchRow(
				"tr-in-closed-"+idSuffix,
				"tr_closed_"+idSuffix,
				sdui.Bi("同时拉取已关闭 / 已完成条目", "Include closed / completed items"),
				sdui.Bi("默认仅同步开放中或进行中的工单与 PR，减少无关干扰", "Only fetches open/active items by default"),
				cfg.IncludeClosed,
			),
			switchRow(
				"tr-in-enabled-"+idSuffix,
				"tr_en_"+idSuffix,
				sdui.Bi("启用该数据源", "Enable this source"),
				sdui.Bi("启用后同步的条目会出现在 @issue / @pr 自动补全与右侧「工单」面板中", "Synced items appear in @issue / @pr autocomplete and the Issues Inspector"),
				defaultEnabled,
			),
		)

		if cfg.LastStatus == "error" && strings.TrimSpace(cfg.LastError) != "" {
			body = append(body, sdui.Inset(
				"tr-form-err-"+idSuffix,
				sdui.TextL("tr-form-err-t-"+idSuffix, "上次错误："+cfg.LastError, 11.5, "medium", false, sdui.ToneDanger),
			))
		}

		var btns []sdui.UINode
		if cfg.isConfigured(meta.ID) {
			btns = append(btns, sdui.UINode{
				ID:       "tr-cancel-" + idSuffix,
				Kind:     sdui.NodeButton,
				ActionID: "cancel_edit",
				Props:    map[string]any{"label": sdui.Bi("取消", "Cancel"), "variant": "ghost"},
			})
		}
		btns = append(btns,
			sdui.UINode{
				ID:       "tr-form-test-" + idSuffix,
				Kind:     sdui.NodeButton,
				ActionID: "test_source:" + idSuffix,
				Props:    map[string]any{"label": sdui.Bi("测试连接", "Test"), "variant": "secondary", "icon": "plug"},
			},
			sdui.UINode{
				ID:       "tr-form-save-sync-" + idSuffix,
				Kind:     sdui.NodeButton,
				ActionID: "save_and_sync:" + idSuffix,
				Props:    map[string]any{"label": sdui.Bi("保存并同步", "Save & Sync"), "variant": "accent", "icon": "refresh"},
			},
		)

		body = append(body, sdui.Row(
			"tr-form-actions-"+idSuffix, 8, "end", "center",
			btns...,
		))
	}

	cardBody := append([]sdui.UINode{
		sdui.TextL("tr-desc-"+idSuffix, sdui.Bi(meta.DescZH, meta.DescEN), 12, "regular", true, ""),
	}, body...)
	card := sdui.CardL(
		"tr-card-"+idSuffix,
		sdui.Bi(meta.NameZH, meta.NameEN),
		sdui.Bi(meta.Host+" · "+meta.TaglineZH, meta.Host+" · "+meta.TaglineEN),
		badgeTxt,
		badgeTone,
		cardBody...,
	)
	card.Props["icon"] = meta.Icon
	card.Props["icon_size"] = 30.0
	card.Props["header_divider"] = true
	return card
}

func renderSourceGuideCard(meta sourceMeta) sdui.UINode {
	lines := make([]sdui.UINode, 0, len(meta.GuideStepsZH))
	for i := range meta.GuideStepsZH {
		en := meta.GuideStepsZH[i]
		if i < len(meta.GuideStepsEN) {
			en = meta.GuideStepsEN[i]
		}
		lines = append(lines, sdui.TextL(
			fmt.Sprintf("tr-guide-%s-%d", meta.ID, i),
			sdui.Bi(meta.GuideStepsZH[i], en),
			12,
			"regular",
			true,
			"",
		))
	}
	return sdui.CardL(
		"tr-guide-card-"+string(meta.ID),
		sdui.Bi(meta.GuideTitleZH, meta.GuideTitleEN),
		nil,
		sdui.Bi("外连域名："+meta.Host, "Host: "+meta.Host),
		sdui.ToneNeutral,
		lines...,
	)
}

func (tp *trackerPlugin) renderRecordsTab(uiSt uiState, recs []trackerRecord, issueCount, prCount, activeCount, demoCount int, hideDemos bool) sdui.UINode {
	filter := uiSt.ListFilter
	if filter == "" {
		filter = "all"
	}
	query := strings.ToLower(strings.TrimSpace(uiSt.SearchQuery))

	var filtered []trackerRecord
	for _, r := range recs {
		switch filter {
		case "issue":
			if r.Kind != "issue" {
				continue
			}
		case "pr":
			if r.Kind != "pr" {
				continue
			}
		case "active":
			if !isActiveStatus(r.Status) {
				continue
			}
		}
		if query != "" {
			hay := strings.ToLower(r.ID + " " + r.Title + " " + r.Description + " " + r.Status + " " + r.Assignee)
			if !strings.Contains(hay, query) {
				continue
			}
		}
		filtered = append(filtered, r)
	}

	var children []sdui.UINode

	// Toolbar row 1: filter pills + New Local Ticket toggle + Demo toggle
	createBtnLabel := sdui.Bi("新建本地工单", "New Local Ticket")
	if uiSt.ShowCreateForm {
		createBtnLabel = sdui.Bi("收起新建表单", "Hide Form")
	}
	var rightBtns []sdui.UINode
	if demoCount > 0 {
		rightBtns = append(rightBtns, sdui.UINode{
			ID:       "tr-hide-demos-btn",
			Kind:     sdui.NodeButton,
			ActionID: "toggle_demos",
			Props:    map[string]any{"label": sdui.Bi("隐藏示例", "Hide Samples"), "variant": "ghost"},
		})
	} else if hideDemos && len(recs) == 0 {
		rightBtns = append(rightBtns, sdui.UINode{
			ID:       "tr-show-demos-btn",
			Kind:     sdui.NodeButton,
			ActionID: "toggle_demos",
			Props:    map[string]any{"label": sdui.Bi("恢复内置示例", "Restore Samples"), "variant": "ghost"},
		})
	}
	rightBtns = append(rightBtns, sdui.UINode{
		ID:       "tr-toggle-create-btn",
		Kind:     sdui.NodeButton,
		ActionID: "toggle_create_form",
		Props:    map[string]any{"label": createBtnLabel, "variant": "accent", "icon": "plus"},
	})

	toolbar := sdui.Column(
		"tr-list-toolbar", 8,
		sdui.Row(
			"tr-list-filters-row", 8, "space-between", "center",
			fitRow(
				"tr-list-pills", 6, "start", "center",
				sdui.PillButton("tr-flt-all", fmt.Sprintf("全部 (%d)", len(recs)), "list_filter:all", filter == "all", sdui.ToneAccent),
				sdui.PillButton("tr-flt-issue", fmt.Sprintf("工单 (%d)", issueCount), "list_filter:issue", filter == "issue", sdui.ToneAccent),
				sdui.PillButton("tr-flt-pr", fmt.Sprintf("PR/MR (%d)", prCount), "list_filter:pr", filter == "pr", sdui.ToneAccent),
				sdui.PillButton("tr-flt-active", fmt.Sprintf("进行中 (%d)", activeCount), "list_filter:active", filter == "active", sdui.ToneSuccess),
			),
			fitRow("tr-list-acts", 6, "end", "center", rightBtns...),
		),
		sdui.Row(
			"tr-list-search-row", 8, "space-between", "center",
			sdui.UINode{
				ID:      "tr-list-search-input",
				Kind:    sdui.NodeInput,
				BindKey: "tr_search_query",
				Props: map[string]any{
					"placeholder": "按编号、标题或关键词筛选工单与 PR...",
					"value":       uiSt.SearchQuery,
					"grow":        true,
				},
			},
			sdui.UINode{
				ID:       "tr-list-search-go",
				Kind:     sdui.NodeButton,
				ActionID: "apply_search",
				Props:    map[string]any{"label": sdui.Bi("筛选", "Filter"), "variant": "secondary", "icon": "search"},
			},
		),
	)

	children = append(children, toolbar)

	// Optional inline create-local-ticket card
	if uiSt.ShowCreateForm {
		children = append(children, sdui.CardL(
			"tr-create-card",
			sdui.Bi("新建本地工单 / PR 备忘", "Create Local Ticket"),
			sdui.Bi("保存到本地加密 KV，立即可在对话中通过 @issue 或 @pr 引用", "Stored in local KV and immediately quotable via @issue or @pr"),
			sdui.Bi("离线可用", "Offline"),
			sdui.ToneSuccess,
			sdui.Row(
				"tr-new-type-row", 12, "start", "center",
				fitRow(
					"tr-new-kind-wrap", 6, "start", "center",
					sdui.TextL("tr-new-kind-lbl", sdui.Bi("类型", "Type"), 12, "medium", true, ""),
					sdui.Segmented("tr-new-kind-seg", "tr_new_kind", []any{sdui.Bi("工单 (@issue)", "Issue"), sdui.Bi("合并请求 (@pr)", "PR")}, uiSt.CreateKindIdx, "set_create_kind"),
				),
				fitRow(
					"tr-new-prio-wrap", 6, "start", "center",
					sdui.TextL("tr-new-prio-lbl", sdui.Bi("优先级", "Priority"), 12, "medium", true, ""),
					sdui.Segmented("tr-new-prio-seg", "tr_new_prio", []any{"High", "Medium", "Low"}, uiSt.CreatePrioIdx, "set_create_prio"),
				),
			),
			sdui.Row(
				"tr-new-id-title-row", 8, "start", "center",
				sdui.UINode{
					ID:      "tr-new-id",
					Kind:    sdui.NodeInput,
					BindKey: "tr_new_id",
					Props: map[string]any{
						"label":       sdui.Bi("编号（留空自动生成）", "ID (Auto if empty)"),
						"placeholder": "如 LOCAL-1",
						"value":       "",
						"width":       140.0,
					},
				},
				sdui.UINode{
					ID:      "tr-new-title",
					Kind:    sdui.NodeInput,
					BindKey: "tr_new_title",
					Props: map[string]any{
						"label":       sdui.Bi("标题（必填）", "Title (Required)"),
						"placeholder": "例如：修复登录态过期未自动刷新问题",
						"value":       "",
						"grow":        true,
					},
				},
			),
			sdui.UINode{
				ID:      "tr-new-desc",
				Kind:    sdui.NodeInput,
				BindKey: "tr_new_desc",
				Props: map[string]any{
					"label":       sdui.Bi("详细背景 / 验收标准（可选，@引用时会一起发给 Agent）", "Context / Acceptance Criteria (Sent to Agent on @mention)"),
					"placeholder": "补充复现步骤、涉及文件路径或接口约定...",
					"value":       "",
				},
			},
			sdui.Row(
				"tr-new-btns", 8, "end", "center",
				sdui.UINode{
					ID:       "tr-new-cancel",
					Kind:     sdui.NodeButton,
					ActionID: "toggle_create_form",
					Props:    map[string]any{"label": sdui.Bi("取消", "Cancel"), "variant": "ghost"},
				},
				sdui.UINode{
					ID:       "tr-new-submit",
					Kind:     sdui.NodeButton,
					ActionID: "create_local_ticket",
					Props:    map[string]any{"label": sdui.Bi("创建并保存", "Create Ticket"), "variant": "accent", "icon": "check_circle"},
				},
			),
		))
	}

	// Ticket list card
	if len(filtered) == 0 {
		children = append(children, sdui.EmptyState(
			"tr-list-empty",
			"暂无匹配的工单条目",
			"可以在「数据源配置」中同步 Linear / GitHub / GitLab，或点击上方「新建本地工单」直接添加。",
			sdui.UINode{
				ID:       "tr-empty-new-btn",
				Kind:     sdui.NodeButton,
				ActionID: "toggle_create_form",
				Props:    map[string]any{"label": sdui.Bi("新建本地工单", "New Local Ticket"), "variant": "accent", "icon": "plus"},
			},
		))
	} else {
		rowNodes := make([]sdui.UINode, 0, len(filtered))
		for _, rec := range filtered {
			mentionToken := "@" + rec.Kind + ":" + rec.ID
			statusTone := sdui.ToneNeutral
			if isActiveStatus(rec.Status) {
				statusTone = sdui.ToneSuccess
			} else if strings.EqualFold(rec.Status, "done") || strings.EqualFold(rec.Status, "merged") {
				statusTone = sdui.ToneAccent
			}
			srcTone := sdui.ToneNeutral
			if rec.IsDemo {
				srcTone = sdui.ToneWarning
			} else if rec.Source == sourceLocal {
				srcTone = sdui.ToneSuccess
			}

			var rowActs []sdui.UINode
			rowActs = append(rowActs,
				sdui.UINode{
					ID:       "tr-copy-" + rec.ID,
					Kind:     sdui.NodeButton,
					ActionID: "copy_mention:" + rec.Kind + ":" + rec.ID,
					Props:    map[string]any{"label": mentionToken, "variant": "subtle", "icon": "copy"},
				},
			)
			if !rec.IsDemo {
				rowActs = append(rowActs,
					sdui.UINode{
						ID:       "tr-cycle-" + rec.ID,
						Kind:     sdui.NodeButton,
						ActionID: "cycle_status:" + rec.ID,
						Props:    map[string]any{"label": sdui.Bi("切换状态", "Cycle"), "variant": "ghost"},
					},
				)
			}
			if rec.Source == sourceLocal && !rec.IsDemo {
				rowActs = append(rowActs,
					sdui.UINode{
						ID:       "tr-del-" + rec.ID,
						Kind:     sdui.NodeButton,
						ActionID: "delete_local:" + rec.ID,
						Props:    map[string]any{"label": sdui.Bi("删除", "Delete"), "variant": "ghost", "icon": "trash"},
						Tone:     sdui.ToneDanger,
					},
				)
			}

			metaParts := []string{rec.Priority}
			if strings.TrimSpace(rec.Assignee) != "" {
				metaParts = append(metaParts, "@"+rec.Assignee)
			}
			if strings.TrimSpace(rec.Description) != "" {
				metaParts = append(metaParts, truncateText(rec.Description, 90))
			}

			rowNodes = append(rowNodes, sdui.Inset(
				"tr-rec-card-"+rec.ID,
				sdui.Row(
					"tr-rec-top-"+rec.ID, 8, "space-between", "center",
					fitRow(
						"tr-rec-badges-"+rec.ID, 6, "start", "center",
						sdui.Badge("tr-rec-src-"+rec.ID, sourceLabelZH(rec.Source, rec.IsDemo), srcTone),
						sdui.Badge("tr-rec-st-"+rec.ID, rec.Status, statusTone),
						sdui.TextL("tr-rec-title-"+rec.ID, rec.ID+" · "+rec.Title, 12.5, "semibold", false, ""),
					),
					fitRow("tr-rec-acts-"+rec.ID, 4, "end", "center", rowActs...),
				),
				sdui.TextL("tr-rec-meta-"+rec.ID, strings.Join(metaParts, " · "), 11.5, "regular", true, ""),
			))
		}
		children = append(children, sdui.CardL(
			"tr-list-card",
			sdui.Bi("当前可用工单与 PR", "Available Issues & PRs"),
			sdui.Bi("点击右侧引用胶囊即可复制 @issue / @pr 标签，或在聊天框输入 @issue 直接检索挂载", "Click the tag button to copy @issue / @pr, or type @issue directly in the chat composer"),
			fmt.Sprintf("%d / %d", len(filtered), len(recs)),
			sdui.ToneNeutral,
			rowNodes...,
		))
	}

	return sdui.Column("tr-records-tab", 12, children...)
}

func (tp *trackerPlugin) renderFeaturesTab(feat featureConfig) sdui.UINode {
	styleIdx := 0
	switch feat.PromptStyle {
	case "concise":
		styleIdx = 1
	case "checklist":
		styleIdx = 2
	}

	mentionCard := sdui.CardL(
		"tr-feat-mention-card",
		sdui.Bi("对话内 @mention 上下文引用", "Chat @mention Context Providers"),
		sdui.Bi("控制在聊天输入框输入 @issue 或 @pr 时自动补全与点击右侧面板插入的提示词风格", "Control @issue / @pr composer autocomplete and Inspector prompt insertion format"),
		sdui.Bi("实时生效", "Live"),
		sdui.ToneAccent,
		switchRow(
			"tr-sw-issue-mention",
			"tr_feat_issue",
			sdui.Bi("启用 @issue 工单引用", "Enable @issue mentions"),
			sdui.Bi("在对话输入框键入 @issue 或 @issue:关键词 时检索已同步和本地工单", "Search synced and local issues when typing @issue in chat"),
			feat.EnableIssueMention,
		),
		switchRow(
			"tr-sw-pr-mention",
			"tr_feat_pr",
			sdui.Bi("启用 @pr 合并请求引用", "Enable @pr mentions"),
			sdui.Bi("在对话输入框键入 @pr 检索 GitHub Pull Request 与 GitLab Merge Request", "Search GitHub PRs and GitLab MRs when typing @pr in chat"),
			feat.EnablePRMention,
		),
		sdui.Row(
			"tr-prompt-style-row", 12, "space-between", "center",
			sdui.Column(
				"tr-prompt-style-desc", 2,
				sdui.TextL("tr-ps-l", sdui.Bi("面板「插入 →」提示词模板", "Inspector Insert Prompt Template"), 12.5, "medium", false, ""),
				sdui.TextL("tr-ps-s", sdui.Bi("点击右侧工单面板条目的「插入 →」时自动填充的指令详细程度", "Choose how detailed the inserted prompt is when clicking an Inspector item"), 11.5, "regular", true, ""),
			),
			fitRow(
				"tr-ps-seg-wrap", 0, "end", "center",
				sdui.Segmented(
					"tr-prompt-style-seg",
					"tr_prompt_style",
					[]any{
						sdui.Bi("完整上下文", "Detailed"),
						sdui.Bi("简洁引用", "Concise"),
						sdui.Bi("含排查清单", "Checklist"),
					},
					styleIdx,
					"",
				),
			),
		),
	)

	rendererCard := sdui.CardL(
		"tr-feat-renderer-card",
		sdui.Bi("工具输出结构化卡片增强", "Structured Tool Output Renderers"),
		sdui.Bi("当 Agent 执行测试命令或数据库/JSON 查询时，自动把纯文本 stdout 转换为直观 KPI 卡片与数据表格", "Automatically turns raw test and SQL/JSON tool outputs into native KPI & table cards"),
		sdui.Bi("对话卡片", "Chat Cards"),
		sdui.ToneSuccess,
		switchRow(
			"tr-sw-test-report",
			"tr_feat_tests",
			sdui.Bi("测试报告卡片（go test / pytest）", "Test Report Cards (go test / pytest)"),
			sdui.Bi("识别测试结果输出，自动展示通过/失败/跳过 KPI、通过率进度条与用例耗时表", "Extracts pass/fail/skip metrics, pass-rate bar, and test case table"),
			feat.RenderTestReports,
		),
		switchRow(
			"tr-sw-sql-table",
			"tr_feat_sql",
			sdui.Bi("SQL 管道表格卡片（psql / sqlite）", "SQL Pipe Tables (psql / sqlite)"),
			sdui.Bi("识别 `col1 | col2` 管道分隔查询输出并渲染为对齐的原生数据表格", "Parses pipe-delimited SQL output into native tables"),
			feat.RenderSQLTables,
		),
		switchRow(
			"tr-sw-json-table",
			"tr_feat_json",
			sdui.Bi("JSON 数组表格卡片", "JSON Array Tables"),
			sdui.Bi("识别 `[{...}]` 结构化 JSON 数组输出（≤ 8 列）并自动转为多列表格", "Converts JSON object arrays (<= 8 columns) into structured tables"),
			feat.RenderJSONTables,
		),
	)

	actions := sdui.Row(
		"tr-feat-actions", 8, "end", "center",
		sdui.UINode{
			ID:       "tr-feat-reset",
			Kind:     sdui.NodeButton,
			ActionID: "reset_features",
			Props:    map[string]any{"label": sdui.Bi("恢复默认", "Reset Defaults"), "variant": "ghost"},
		},
		sdui.UINode{
			ID:       "tr-feat-save",
			Kind:     sdui.NodeButton,
			ActionID: "save_features",
			Props:    map[string]any{"label": sdui.Bi("保存能力配置", "Save Features"), "variant": "accent", "icon": "check_circle"},
		},
	)

	return sdui.Column("tr-features-tab", 12, mentionCard, rendererCard, actions)
}

func (tp *trackerPlugin) renderGuideTab(enabledRemote, localCount int) sdui.UINode {
	statusTip := "当前正在使用内置示例工单（ENG-142 / ENG-156 / PR #88），无需配置即可直接在对话中输入 @issue 测试体验！"
	if enabledRemote > 0 {
		statusTip = fmt.Sprintf("已接入 %d 个远端工单平台，直接回到任意对话输入 @issue 或打开右侧「工单」面板即可开始使用。", enabledRemote)
	} else if localCount > 0 {
		statusTip = fmt.Sprintf("本地工单库已保存 %d 条工单，可随时在任意对话通过 @issue 挂载给 Agent。", localCount)
	}

	stepsCard := sdui.CardL(
		"tr-guide-steps-card",
		sdui.Bi("3 步快速上手工单追踪", "Quick Start in 3 Steps"),
		sdui.Bi(statusTip, "Follow these 3 steps to link issues and PRs directly to your coding agent."),
		sdui.Bi("新手必看", "Quickstart"),
		sdui.ToneAccent,
		sdui.Inset(
			"tr-gs-1",
			sdui.TextL("tr-gs-1-t", sdui.Bi("第 1 步 · 准备工单数据源（可选）", "Step 1 · Connect a Source (Optional)"), 12.5, "semibold", false, ""),
			sdui.TextL("tr-gs-1-d", sdui.Bi("在「数据源配置」接入 Linear / GitHub / GitLab（GitHub 公开仓库免 Token），或直接在「工单列表」新建离线本地工单。", "Connect Linear, GitHub, or GitLab in Sources (public GitHub repos need no token), or create offline local tickets."), 12, "regular", true, ""),
		),
		sdui.Inset(
			"tr-gs-2",
			sdui.TextL("tr-gs-2-t", sdui.Bi("第 2 步 · 在聊天框用 @issue / @pr 秒引用上下文", "Step 2 · Quote via @issue / @pr in Chat"), 12.5, "semibold", false, ""),
			sdui.TextL("tr-gs-2-d", sdui.Bi("在任意对话输入框键入 @issue 或 @pr，弹窗会按编号/标题模糊搜索；选中后自动挂载完整工单描述、状态、优先级与负责人给 Agent。", "Type @issue or @pr in the chat composer to fuzzy-search and attach full ticket details to your prompt."), 12, "regular", true, ""),
		),
		sdui.Inset(
			"tr-gs-3",
			sdui.TextL("tr-gs-3-t", sdui.Bi("第 3 步 · 用右侧「工单」面板一键发任务 + 自动美化测试/SQL 输出", "Step 3 · Use Right Inspector + Auto Rich Tool Cards"), 12.5, "semibold", false, ""),
			sdui.TextL("tr-gs-3-d", sdui.Bi("展开主界面右侧面板并切到「工单」页签，点击任意条目的「插入 →」自动生成开发提示词；当 Agent 运行 go test / pytest / psql 时，聊天里会自动展示通过率卡片与表格。", "Open the right panel → Issues tab and click Insert → on any item. Running go test / pytest / psql automatically renders KPI & table cards in chat."), 12, "regular", true, ""),
		),
	)

	syntaxTable := sdui.CardL(
		"tr-guide-syntax-card",
		sdui.Bi("常用 @mention 引用语法速查", "@mention Syntax Cheat Sheet"),
		sdui.Bi("在任意聊天输入框中直接键入以下前缀触发工单检索弹窗", "Type any prefix below in the chat composer to trigger issue autocomplete"),
		nil,
		sdui.ToneNeutral,
		sdui.DataTable(
			"tr-syntax-tbl",
			[]string{"输入语法", "作用说明", "示例"},
			[][]string{
				{"@issue", "列出全部可引用工单", "@issue"},
				{"@issue:<关键词>", "按编号、标题或描述搜索工单", "@issue:JWT / @issue:ENG-142"},
				{"@pr", "列出开放中的 Pull / Merge Request", "@pr"},
				{"@pr:<编号或标题>", "按编号或标题搜索合并请求", "@pr:88 / @pr:auth"},
			},
		),
	)

	cardsTable := sdui.CardL(
		"tr-guide-cards-card",
		sdui.Bi("工具输出卡片自动增强清单", "Automatic Tool Output Card Renderers"),
		sdui.Bi("无需额外操作，当 Agent 执行匹配工具时自动接管渲染（可在「增强能力」中按需关闭）", "Triggered automatically on matching tool output (toggleable in Features)"),
		nil,
		sdui.ToneNeutral,
		sdui.DataTable(
			"tr-cards-tbl",
			[]string{"工具 / 命令", "识别格式", "渲染效果"},
			[][]string{
				{"go test / bash", "--- PASS / FAIL / SKIP", "通过/失败/跳过 KPI + 通过率进度条 + 耗时表"},
				{"pytest / bash", "test_x.py::test_fn PASSED", "测试报告 KPI + 用例结果明细表"},
				{"psql / sqlite / sql", "col1 | col2 + ---+---", "自动对齐的原生 SQL 结果表格"},
				{"query / bash", "[{\"id\":1,...}] JSON 数组", "自动提取列头的结构化数据表格"},
			},
		),
	)

	return sdui.Column("tr-guide-tab", 12, stepsCard, syntaxTable, cardsTable)
}

func (tp *trackerPlugin) renderInspector() *sdui.UIResponse {
	tp.mu.RLock()
	recs := tp.allRecordsLocked()
	filter := tp.ui.InspectorFilter
	_, enabledRemote := tp.activeRemoteSourcesLocked()
	tp.mu.RUnlock()

	if filter == "" {
		filter = "all"
	}

	inProgress := 0
	for _, rec := range recs {
		if isActiveStatus(rec.Status) {
			inProgress++
		}
	}

	var items []sdui.UINode
	for _, rec := range recs {
		switch filter {
		case "issue":
			if rec.Kind != "issue" {
				continue
			}
		case "pr":
			if rec.Kind != "pr" {
				continue
			}
		case "active":
			if !isActiveStatus(rec.Status) {
				continue
			}
		}
		srcTag := sourceLabelZH(rec.Source, rec.IsDemo)
		sub := fmt.Sprintf("[%s] %s · %s", srcTag, rec.Status, rec.Priority)
		if strings.TrimSpace(rec.Assignee) != "" {
			sub += " · @" + rec.Assignee
		}
		items = append(items, sdui.ListItemL(
			"issue-row-"+rec.ID,
			rec.ID+" · "+rec.Title,
			sub,
			sdui.Bi("插入 →", "Insert →"),
			sdui.ToneAccent,
			"insert_issue:"+rec.ID,
			nil,
		))
	}

	var listBody []sdui.UINode
	listBody = append(listBody, sdui.Row(
		"lin-insp-toolbar", 6, "space-between", "center",
		fitRow(
			"lin-insp-filters", 4, "start", "center",
			sdui.PillButton("lin-if-all", "全部", "insp_filter:all", filter == "all", sdui.ToneAccent),
			sdui.PillButton("lin-if-issue", "工单", "insp_filter:issue", filter == "issue", sdui.ToneAccent),
			sdui.PillButton("lin-if-pr", "PR", "insp_filter:pr", filter == "pr", sdui.ToneAccent),
			sdui.PillButton("lin-if-active", "进行中", "insp_filter:active", filter == "active", sdui.ToneSuccess),
		),
		sdui.UINode{
			ID:       "lin-insp-sync",
			Kind:     sdui.NodeButton,
			ActionID: "sync_all",
			Props: map[string]any{
				"label":    sdui.Bi("同步", "Sync"),
				"variant":  "ghost",
				"icon":     "refresh",
				"disabled": enabledRemote == 0,
			},
		},
	))
	if len(items) == 0 {
		listBody = append(listBody, sdui.TextL(
			"lin-insp-empty",
			sdui.Bi("当前筛选下暂无条目，可在「设置 → 插件设置 → 工单追踪」同步平台或新建本地工单。", "No matching items. Configure a source or add local tickets in Settings → Issue Tracker."),
			11.5, "regular", true, "",
		))
	} else {
		listBody = append(listBody, items...)
	}

	root := sdui.Column("linear-inspector-root", 12,
		sdui.Grid("linear-kpis", 2, 10,
			sdui.KpiL("lin-kpi-total", sdui.Bi("已追踪条目", "Tracked"), fmt.Sprintf("%d", len(recs)), sdui.Bi("Issue 与合并请求", "Issues & MRs"), sdui.ToneAccent),
			sdui.KpiL("lin-kpi-active", sdui.Bi("进行中", "Active"), fmt.Sprintf("%d", inProgress), sdui.Bi("点击条目快速引用", "Click item to quote"), sdui.ToneSuccess),
		),
		sdui.CardL(
			"linear-list-card",
			sdui.Bi("工作区议题与合并请求", "Workspace Issues & MRs"),
			sdui.Bi("点击「插入 →」填充任务提示词，或在聊天框直接输入 @issue / @pr 搜索引用", "Click Insert → or type @issue / @pr in chat"),
			fmt.Sprintf("%d", len(items)),
			sdui.ToneNeutral,
			listBody...,
		),
	)
	return &sdui.UIResponse{Root: &root}
}
