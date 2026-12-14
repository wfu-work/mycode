package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func renderBrowserView(ctx context.Context, req sdui.ViewRequest, eng *browserEngine) *sdui.UIResponse {
	isSettings := req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:")
	isInspector := req.Kind == "inspector" || strings.HasPrefix(req.ViewID, "inspector:")

	st := eng.CurrentStatus(ctx)
	eng.mu.RLock()
	cfg := eng.cfg
	selfTestMsg := eng.lastSelfTest
	selfTestOK := eng.lastTestOK
	selfTestAt := eng.lastTestAt
	lastTabs := append([]TabInfo(nil), eng.lastTabs...)
	eng.mu.RUnlock()

	policies := eng.ListOriginPolicies()
	policyKeys := sortedOrigins(policies)
	audit := eng.recentAudit(15)

	// Compact inspector panel view (Right Sidebar).
	if isInspector {
		polRows := make([][]any, 0, len(policyKeys))
		for _, origin := range policyKeys {
			p := policies[origin]
			cell := map[string]any{"text": sdui.Bi("拦截", "DENY"), "badge": true, "tone": string(sdui.ToneDanger)}
			if p == policyAllow {
				cell = map[string]any{"text": sdui.Bi("放行", "ALLOW"), "badge": true, "tone": string(sdui.ToneSuccess)}
			}
			polRows = append(polRows, []any{
				map[string]any{"text": origin, "mono": true},
				cell,
			})
		}
		chanVal := sdui.Bi("无头就绪", "Headless Ready")
		chanTone := sdui.ToneAccent
		if st.ExtensionConnected {
			chanVal = sdui.Bi("扩展已连接", "Extension Live")
			chanTone = sdui.ToneSuccess
		} else if !st.HeadlessReady {
			chanVal = sdui.Bi("待配置", "Setup Needed")
			chanTone = sdui.ToneWarning
		}
		root := sdui.Column("browser-insp-root", 12,
			sdui.KpiL("b-insp-mode", sdui.Bi("浏览器通道", "Browser Channel"), chanVal, sdui.Bi("扩展 · 无头 Chromium", "Extension · Headless CDP"), chanTone),
			sdui.Row("b-insp-acts", 8, "start", "center",
				sdui.ButtonL("b-insp-refresh", sdui.Bi("刷新检测", "Refresh"), "secondary", "refresh_status"),
				sdui.ButtonL("b-insp-open", sdui.Bi("打开工作台", "Workbench"), "ghost", "open_workbench"),
			),
			tonalCard(
				"b-insp-pol",
				sdui.Bi("站点授权规则", "Origin Policies"),
				sdui.Bi("自动放行："+boolZhEn(st.AutoAllowSites), "Auto-allow: "+boolEn(st.AutoAllowSites)),
				fmt.Sprintf("%d", len(policyKeys)),
				sdui.ToneNeutral,
				sdui.DataTableL(
					"b-insp-table",
					[]any{sdui.Bi("站点源", "Origin"), sdui.Bi("策略", "Policy")},
					polRows,
					map[string]any{
						"compact":        true,
						"column_weights": []float64{2.0, 0.8},
						"column_aligns":  []string{"left", "right"},
						"empty_title":    sdui.Bi("暂无自定义站点规则", "No custom origin rules"),
						"empty_subtitle": sdui.Bi("可在设置页添加白/黑名单或开启自动放行", "Manage allow/deny lists in Settings → Browser Use"),
					},
				),
			),
		)
		return &sdui.UIResponse{Root: &root}
	}

	// Overall status badge matching the reference screenshot (`未安装扩展` / `扩展已连接` / `无头已就绪`).
	cardBadge := sdui.Bi("未安装扩展", "Extension not installed")
	cardBadgeTone := sdui.ToneNeutral
	switch {
	case st.ExtensionConnected:
		cardBadge = sdui.Bi("扩展已连接", "Extension connected")
		cardBadgeTone = sdui.ToneSuccess
	case st.NativeHost.Registered && st.HeadlessEnabled && st.HeadlessReady:
		cardBadge = sdui.Bi("无头已就绪 · 等待扩展", "Headless ready · Awaiting extension")
		cardBadgeTone = sdui.ToneAccent
	case st.HeadlessEnabled && st.HeadlessReady:
		cardBadge = sdui.Bi("未安装扩展 · 无头可用", "No extension · Headless ready")
		cardBadgeTone = sdui.ToneNeutral
	}

	extSub := sdui.Bi(
		"请先在下方加载 MyCode 浏览器扩展并注册原生主机，连接后即可开启复用真实登录态。",
		"Install the bundled MyCode Chrome extension and register the Native Host below to control your live tabs.",
	)
	if st.ExtensionConnected {
		extSub = sdui.Bi(
			"Chrome 扩展已连接，可直接操作你当前浏览器中的标签页并复用已登录会话。",
			"Chrome extension connected — agents can operate tabs in your browser with existing sessions.",
		)
	}

	headlessSub := sdui.Bi(
		"在后台运行独立的无头 Chromium，无需浏览器扩展。（未检测到本机 Chrome/Chromium）",
		"Run an isolated headless Chromium in the background without an extension. (No local Chromium detected)",
	)
	if st.ManagedHeadless {
		headlessSub = sdui.Bi(
			fmt.Sprintf("在后台运行独立的无头 Chromium，无需浏览器扩展。（托管实例运行中 · %s）", st.ActiveCDPEndpoint),
			fmt.Sprintf("Running isolated headless Chromium in the background. (Managed instance active · %s)", st.ActiveCDPEndpoint),
		)
	} else if st.LocalChromium.Found {
		headlessSub = sdui.Bi(
			fmt.Sprintf("在后台运行独立的无头 Chromium，无需浏览器扩展。（%s 已就绪）", st.LocalChromium.Name),
			fmt.Sprintf("Run an isolated headless Chromium in the background without an extension. (%s ready)", st.LocalChromium.Name),
		)
	} else if st.HeadlessReady {
		headlessSub = sdui.Bi(
			fmt.Sprintf("在后台运行独立的无头 Chromium，无需浏览器扩展。（外部 CDP 已就绪 · %s）", st.ActiveCDPEndpoint),
			fmt.Sprintf("Connected to external headless Chromium CDP endpoint (%s).", st.ActiveCDPEndpoint),
		)
	}

	// Native Host & Bundled Chrome MV3 Extension inset rows (1:1 inspired by reference design).
	extDirShort := st.NativeHost.ExtensionDir
	if extDirShort == "" {
		extDirShort = "~/Library/Application Support/MyCode/browser-extension"
	}
	extBadge := sdui.Bi("已就绪", "Ready to load")
	extBadgeTone := sdui.ToneNeutral
	if st.ExtensionConnected {
		extBadge = sdui.Bi("已连接", "Connected")
		extBadgeTone = sdui.ToneSuccess
	}

	hostBadge := sdui.Bi("未注册", "Not registered")
	hostBadgeTone := sdui.ToneNeutral
	hostBtnLbl := sdui.Bi("注册原生主机", "Register Native Host")
	hostDesc := sdui.Bi(
		fmt.Sprintf("在该设备的 Chrome、Edge、Brave、Arc 和 Chromium 中注册 %s 原生主机。", nativeHostName),
		fmt.Sprintf("Register %s Native Messaging Host with Chrome, Edge, Brave, Arc, and Chromium on this device.", nativeHostName),
	)
	if st.NativeHost.Registered {
		hostBadge = sdui.Bi("已注册", "Registered")
		hostBadgeTone = sdui.ToneSuccess
		hostBtnLbl = sdui.Bi("重新注册原生主机", "Re-register Native Host")
		if len(st.NativeHost.Browsers) > 0 {
			joined := strings.Join(st.NativeHost.Browsers, " / ")
			hostDesc = sdui.Bi(
				fmt.Sprintf("已为 %s 注册 %s 原生主机（内置扩展 ID：%s）。", joined, nativeHostName, builtinExtensionID),
				fmt.Sprintf("Registered %s for %s (built-in Extension ID: %s).", nativeHostName, joined, builtinExtensionID),
			)
		}
	}

	coreCard := tonalCard(
		"b-core-card",
		sdui.Bi("浏览器操作", "Browser Use"),
		nil,
		cardBadge,
		cardBadgeTone,
		switchRow(
			"b-sw-user-browser",
			"user_browser_enabled",
			sdui.Bi("操作你的浏览器（Chrome 扩展）", "Operate your browser (Chrome Extension)"),
			extSub,
			st.UserBrowserEnabled,
			"toggle_user_browser",
		),
		sdui.Divider("b-div-1"),
		switchRow(
			"b-sw-headless",
			"headless_browser_enabled",
			sdui.Bi("无头浏览器（Chromium）", "Headless Browser (Chromium)"),
			headlessSub,
			st.HeadlessEnabled,
			"toggle_headless_browser",
		),
		sdui.Divider("b-div-2"),
		switchRow(
			"b-sw-auto-allow",
			"auto_allow_sites",
			sdui.Bi("自动允许网站访问", "Auto-allow website origins"),
			sdui.Bi(
				"跳过常规 http/https 站点的逐次确认弹窗（黑名单站点与 file://、chrome:// 等高危协议仍会被拦截）。",
				"Skip per-site confirmation prompts for http/https origins (denied sites and file://, chrome:// remain blocked).",
			),
			st.AutoAllowSites,
			"toggle_auto_allow_sites",
		),
		sdui.Divider("b-div-3"),
		sdui.Row("b-ext-hdr", 8, "between", "center",
			sdui.TextL("b-ext-title", sdui.Bi("Chrome 扩展与原生主机", "Chrome Extension & Native Host"), 13, "medium", false, ""),
			sdui.ButtonL("b-btn-refresh", sdui.Bi("刷新检测", "Refresh"), "secondary", "refresh_status"),
		),
		sdui.Inset("b-inset-ext",
			sdui.Row("b-inset-ext-row", 12, "between", "center",
				sdui.UINode{
					ID:    "b-inset-ext-info",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("b-inset-ext-t", sdui.Bi("MyCode 浏览器扩展（Chrome MV3）", "MyCode Browser Extension (Chrome MV3)"), 13, "medium", false, ""),
						sdui.TextL("b-inset-ext-d", sdui.Bi(
							"已内置释放至本地目录；打开 chrome://extensions 开启「开发者模式」后选择「加载已解压的扩展程序」即可自动连接。",
							"Bundled locally. Open chrome://extensions, enable Developer Mode, and Load unpacked from this folder.",
						), 11.5, "", true, ""),
						sdui.UINode{
							ID:    "b-inset-ext-path",
							Kind:  sdui.NodeText,
							Props: map[string]any{"text": extDirShort, "size": 11, "mono": true, "muted": true},
						},
					},
				},
				sdui.UINode{
					ID:    "b-inset-ext-acts",
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 6, "align": "center", "fit_content": true, "wrap": true},
					Children: []sdui.UINode{
						sdui.BadgeL("b-ext-badge", extBadge, extBadgeTone),
						sdui.ButtonL("b-btn-open-ext", sdui.Bi("打开扩展目录", "Open Extension Folder"), "secondary", "open_extension_folder"),
						sdui.ButtonL("b-btn-copy-exturl", sdui.Bi("复制扩展页地址", "Copy chrome://extensions"), "ghost", "copy_extensions_url"),
					},
				},
			),
		),
		sdui.Inset("b-inset-host",
			sdui.Row("b-inset-host-row", 12, "between", "center",
				sdui.UINode{
					ID:    "b-inset-host-info",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("b-inset-host-t", sdui.Bi("Chrome 扩展原生主机", "Chrome Extension Native Host"), 13, "medium", false, ""),
						sdui.TextL("b-inset-host-d", hostDesc, 11.5, "", true, ""),
					},
				},
				sdui.UINode{
					ID:    "b-inset-host-acts",
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
					Children: []sdui.UINode{
						sdui.BadgeL("b-host-badge", hostBadge, hostBadgeTone),
						sdui.ButtonL("b-btn-reg-host", hostBtnLbl, "secondary", "register_native_host"),
					},
				},
			),
		),
	)

	// Card 2: Site Access Control (Allow/Deny Origins + One-Click Revoke + Collapsible Advanced Config).
	allowedCount, deniedCount := 0, 0
	for _, k := range policyKeys {
		if policies[k] == policyAllow {
			allowedCount++
		} else if policies[k] == policyDeny {
			deniedCount++
		}
	}

	policyChildren := []sdui.UINode{
		sdui.InputL(
			"b-in-origin",
			"origin",
			sdui.Bi("添加站点源（支持域名或完整 URL）", "Add Site Origin (hostname or URL)"),
			sdui.Bi("例如 https://github.com 或 http://localhost:3000", "e.g. https://github.com or http://localhost:3000"),
			"",
		),
		sdui.Row("b-pol-btns", 8, "start", "center",
			sdui.ButtonL("b-btn-allow", sdui.Bi("允许访问", "Allow Site"), "primary", "allow_origin"),
			sdui.ButtonL("b-btn-deny", sdui.Bi("禁止访问", "Block Site"), "secondary", "deny_origin"),
		),
		sdui.Divider("b-div-rules"),
	}

	if len(policyKeys) == 0 {
		policyChildren = append(policyChildren, sdui.EmptyState(
			"b-rules-empty",
			sdui.Bi("暂无自定义站点规则", "No custom site rules yet"),
			sdui.Bi("高危协议（file://、chrome://、javascript:）始终强制拦截", "Unsafe schemes (file://, chrome://, javascript:) are always blocked"),
		))
	} else {
		policyChildren = append(policyChildren, sdui.TextL(
			"b-rules-hdr",
			sdui.Bi(fmt.Sprintf("已配置站点规则（允许 %d · 禁止 %d）", allowedCount, deniedCount), fmt.Sprintf("Configured Site Rules (%d allowed · %d blocked)", allowedCount, deniedCount)),
			12, "medium", true, "",
		))
		for idx, orig := range policyKeys {
			pol := policies[orig]
			bLbl := sdui.Bi("已禁止", "Blocked")
			bTone := sdui.ToneDanger
			if pol == policyAllow {
				bLbl = sdui.Bi("始终允许", "Always allowed")
				bTone = sdui.ToneSuccess
			}
			policyChildren = append(policyChildren, sdui.Inset(fmt.Sprintf("b-rule-item-%d", idx),
				sdui.Row(fmt.Sprintf("b-rule-row-%d", idx), 10, "between", "center",
					sdui.UINode{
						ID:   fmt.Sprintf("b-rule-key-%d", idx),
						Kind: sdui.NodeText,
						Props: map[string]any{
							"text":   orig,
							"size":   12.5,
							"weight": "medium",
							"mono":   true,
							"grow":   true,
						},
					},
					sdui.UINode{
						ID:    fmt.Sprintf("b-rule-acts-%d", idx),
						Kind:  sdui.NodeRow,
						Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
						Children: []sdui.UINode{
							sdui.BadgeL(fmt.Sprintf("b-rule-b-%d", idx), bLbl, bTone),
							sdui.ButtonL(fmt.Sprintf("b-rule-rev-%d", idx), sdui.Bi("撤销", "Revoke"), "danger_compact", "revoke_origin:"+orig),
						},
					},
				),
			))
		}
	}

	defPolIdx := 0
	switch cfg.DefaultPolicy {
	case policyAllow:
		defPolIdx = 1
	case policyDeny:
		defPolIdx = 2
	}
	policyChildren = append(policyChildren,
		sdui.Divider("b-div-adv"),
		sdui.Collapsible(
			"b-adv-config",
			sdui.Bi("高级连接与安全策略设置", "Advanced Connection & Policy Settings"),
			false,
			sdui.Row("b-adv-defpol-row", 12, "between", "center",
				sdui.UINode{
					ID:    "b-adv-defpol-info",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("b-adv-defpol-t", sdui.Bi("未知域名默认策略", "Unknown Origin Default Policy"), 12.5, "medium", false, ""),
						sdui.TextL("b-adv-defpol-d", sdui.Bi("关闭「自动允许网站访问」时对未命中规则站点的处理方式。", "Applied when Auto-allow is off and no site rule matches."), 11.5, "", true, ""),
					},
				},
				sdui.Segmented("b-seg-defpol", "default_policy_idx", []any{
					sdui.Bi("逐次询问", "Ask"),
					sdui.Bi("默认放行", "Allow"),
					sdui.Bi("默认拒绝", "Deny"),
				}, defPolIdx, "set_default_policy"),
			),
			sdui.Grid("b-adv-endpoints", 2, 10,
				sdui.InputL("b-in-ext-url", "extension_bridge_url", sdui.Bi("扩展桥接地址", "Extension Bridge URL"), "http://127.0.0.1:9333", cfg.ExtensionURL),
				sdui.InputL("b-in-cdp-ep", "cdp_endpoint", sdui.Bi("自定义 CDP 端点", "Custom CDP Endpoint"), "http://127.0.0.1:9222", cfg.CDPEndpoint),
			),
			sdui.InputL(
				"b-in-extra-ids",
				"extra_extension_ids",
				sdui.Bi("额外允许的 Chrome 扩展 ID（可选，逗号分隔）", "Extra Chrome Extension IDs (optional, comma-separated)"),
				sdui.Bi("留空则自动信任内置扩展 ID："+builtinExtensionID, "Leave blank to use built-in ID: "+builtinExtensionID),
				strings.Join(cfg.ExtraExtensionIDs, ", "),
			),
			sdui.Row("b-adv-save-row", 8, "end", "center",
				sdui.ButtonL("b-btn-save-adv", sdui.Bi("保存高级配置", "Save Advanced Config"), "secondary", "save_advanced_config"),
			),
		),
	)

	policyCard := tonalCard(
		"b-policy-card",
		sdui.Bi("站点访问控制", "Site Access Control"),
		sdui.Bi("按 Origin 精细配置允许或禁止访问的网站，高危内置协议始终拦截", "Manage always-allowed and blocked origins; unsafe browser schemes remain blocked"),
		fmt.Sprintf("%d", len(policyKeys)),
		sdui.ToneAccent,
		policyChildren...,
	)

	// Card 3: Diagnostics, Managed Headless Control & Live Audit Trail.
	auditRows := make([][]any, 0, len(audit))
	for _, a := range audit {
		stTone := sdui.ToneSuccess
		low := strings.ToLower(a.Status)
		if strings.Contains(low, "deny") || strings.Contains(low, "err") || strings.Contains(low, "block") {
			stTone = sdui.ToneDanger
		} else if strings.Contains(low, "warn") {
			stTone = sdui.ToneWarning
		}
		auditRows = append(auditRows, []any{
			map[string]any{"text": a.Timestamp.Local().Format("15:04:05"), "mono": true, "muted": true},
			map[string]any{"text": a.Mode, "mono": true},
			map[string]any{"text": a.Action, "weight": "medium"},
			map[string]any{"text": a.Origin, "mono": true, "muted": true},
			map[string]any{"text": strings.ToUpper(a.Status), "badge": true, "tone": string(stTone)},
		})
	}

	headlessToggleLbl := sdui.Bi("启动托管无头浏览器", "Start Managed Headless")
	if st.ManagedHeadless {
		headlessToggleLbl = sdui.Bi("停止托管无头浏览器", "Stop Managed Headless")
	}
	diagActions := []sdui.UINode{
		sdui.ButtonL("b-btn-selftest", sdui.Bi("连接与标签页自检", "Run Connection Self-Test"), "secondary", "run_self_test"),
	}
	if st.HeadlessEnabled && (st.LocalChromium.Found || st.ManagedHeadless) {
		diagActions = append(diagActions, sdui.ButtonL("b-btn-managed-hl", headlessToggleLbl, "secondary", "toggle_managed_headless"))
	}
	if len(audit) > 0 {
		diagActions = append(diagActions, sdui.ButtonL("b-btn-clear-audit", sdui.Bi("清空记录", "Clear Log"), "ghost", "clear_audit"))
	}
	if isSettings {
		diagActions = append(diagActions, sdui.ButtonL("b-btn-open-wb", sdui.Bi("打开完整工作台", "Open Workbench"), "ghost", "open_workbench"))
	}

	diagChildren := []sdui.UINode{
		sdui.Row("b-diag-acts", 8, "start", "center", diagActions...),
	}
	if selfTestMsg != "" {
		stTone := sdui.ToneWarning
		stBadge := sdui.Bi("需配置", "Needs setup")
		if selfTestOK {
			stTone = sdui.ToneSuccess
			stBadge = sdui.Bi("通道正常", "Healthy")
		}
		diagChildren = append(diagChildren, sdui.Inset("b-selftest-res",
			sdui.Row("b-selftest-row", 10, "between", "center",
				sdui.UINode{
					ID:    "b-selftest-col",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("b-selftest-txt", selfTestMsg, 12, "medium", false, stTone),
						sdui.TextL("b-selftest-ts", sdui.Bi("最近检测："+selfTestAt.Local().Format("15:04:05"), "Last checked: "+selfTestAt.Local().Format("15:04:05")), 11, "", true, ""),
					},
				},
				sdui.BadgeL("b-selftest-b", stBadge, stTone),
			),
		))
	}
	if len(lastTabs) > 0 {
		tabRows := make([][]any, 0, min(len(lastTabs), 6))
		for i := 0; i < len(lastTabs) && i < 6; i++ {
			t := lastTabs[i]
			tabRows = append(tabRows, []any{
				map[string]any{"text": firstNonEmptyStr(t.Title, "(untitled)"), "weight": "medium"},
				map[string]any{"text": t.URL, "mono": true, "muted": true},
			})
		}
		diagChildren = append(diagChildren, sdui.DataTableL(
			"b-tabs-table",
			[]any{sdui.Bi("当前活动标签页", "Open Tab"), sdui.Bi("URL", "URL")},
			tabRows,
			map[string]any{
				"compact":        true,
				"column_weights": []float64{1.2, 2.0},
				"column_aligns":  []string{"left", "left"},
			},
		))
	}
	diagChildren = append(diagChildren, sdui.DataTableL(
		"b-audit-table",
		[]any{
			sdui.Bi("时间", "Time"),
			sdui.Bi("通道", "Mode"),
			sdui.Bi("操作", "Action"),
			sdui.Bi("站点", "Origin"),
			sdui.Bi("结果", "Status"),
		},
		auditRows,
		map[string]any{
			"compact":        isSettings,
			"column_weights": []float64{0.8, 0.8, 1.0, 1.6, 0.8},
			"column_aligns":  []string{"left", "left", "left", "left", "right"},
			"empty_title":    sdui.Bi("暂无浏览器操作记录", "No browser actions recorded yet"),
			"empty_subtitle": sdui.Bi("当智能体调用浏览器工具或运行自检时，完整审计记录会实时显示在此", "Browser automation calls and diagnostics will appear here in real time"),
		},
	))

	diagCard := tonalCard(
		"b-audit-card",
		sdui.Bi("联调自检与操作审计", "Diagnostics & Action Audit"),
		sdui.Bi("探测扩展桥接与无头 CDP 连接状态，实时审计页面访问与交互动作", "Probe extension bridge / headless CDP connectivity and audit browser actions"),
		fmt.Sprintf("%d", len(audit)),
		sdui.ToneNeutral,
		diagChildren...,
	)

	// Settings Tab View: crisp 3-card stack without duplicate PageHeader.
	if isSettings {
		root := sdui.Column("browser-settings-root", 14,
			coreCard,
			policyCard,
			diagCard,
		)
		return &sdui.UIResponse{Root: &root}
	}

	// Full-Page Workbench View (`/browser` or `/browser-use`).
	modeVal := sdui.Bi("扩展 + 无头", "Ext + Headless")
	if st.UserBrowserEnabled && !st.HeadlessEnabled {
		modeVal = sdui.Bi("仅 Chrome 扩展", "Extension Only")
	} else if !st.UserBrowserEnabled && st.HeadlessEnabled {
		modeVal = sdui.Bi("仅无头模式", "Headless Only")
	} else if !st.UserBrowserEnabled && !st.HeadlessEnabled {
		modeVal = sdui.Bi("已停用", "Disabled")
	}

	hostKpiVal := sdui.Bi("未注册", "Unregistered")
	hostKpiTone := sdui.ToneWarning
	if st.ExtensionConnected {
		hostKpiVal = sdui.Bi("扩展已连接", "Connected")
		hostKpiTone = sdui.ToneSuccess
	} else if st.NativeHost.Registered {
		hostKpiVal = sdui.Bi(fmt.Sprintf("已注册 %d 浏览器", len(st.NativeHost.Browsers)), fmt.Sprintf("%d Browsers", len(st.NativeHost.Browsers)))
		hostKpiTone = sdui.ToneAccent
	}

	root := sdui.Column("browser-page-root", 16,
		sdui.PageHeader(
			"browser-hdr",
			sdui.Bi("浏览器操作", "Browser Use"),
			sdui.Bi("双通道驱动（内置 Chrome MV3 扩展 + 托管无头 Chromium CDP），支持原生主机一键注册与站点级授权审计", "Dual-mode browser control (bundled Chrome MV3 extension + managed headless Chromium) with Native Host setup and origin policies"),
			sdui.ButtonL("b-hdr-refresh", sdui.Bi("刷新检测", "Refresh"), "secondary", "refresh_status"),
			sdui.ButtonL("b-hdr-test", sdui.Bi("连接自检", "Self-Test"), "primary", "run_self_test"),
		),
		sdui.Grid("browser-kpis", 3, 12,
			sdui.KpiL("b-kpi-mode", sdui.Bi("执行通道", "Execution Channel"), modeVal, sdui.Bi("优先扩展，自动降级无头", "Extension › Headless fallback"), sdui.ToneAccent),
			sdui.KpiL("b-kpi-host", sdui.Bi("原生主机与扩展", "Extension & Host"), hostKpiVal, sdui.Bi(nativeHostName, nativeHostName), hostKpiTone),
			sdui.KpiL("b-kpi-origins", sdui.Bi("站点授权规则", "Site Rules"), fmt.Sprintf("%d", len(policyKeys)), sdui.Bi("自动放行："+boolZhEn(st.AutoAllowSites), "Auto-allow: "+boolEn(st.AutoAllowSites)), sdui.ToneSuccess),
		),
		coreCard,
		policyCard,
		diagCard,
	)
	return &sdui.UIResponse{Root: &root}
}

func tonalCard(id string, title, subtitle, badge any, badgeTone sdui.Tone, children ...sdui.UINode) sdui.UINode {
	props := map[string]any{
		"gap":            10,
		"variant":        "tonal",
		"header_divider": true,
	}
	if title != nil {
		props["title"] = title
	}
	if subtitle != nil {
		props["subtitle"] = subtitle
	}
	if badge != nil {
		props["badge"] = badge
		if badgeTone != "" {
			props["badge_tone"] = string(badgeTone)
		}
	}
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeCard,
		Props:    props,
		Children: children,
	}
}

func switchRow(id, bindKey string, label, subtitle any, checked bool, actionID string) sdui.UINode {
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeSwitch,
		BindKey:  bindKey,
		ActionID: actionID,
		Props: map[string]any{
			"label":    label,
			"subtitle": subtitle,
			"checked":  checked,
		},
	}
}

func boolZhEn(v bool) string {
	if v {
		return "已开启"
	}
	return "已关闭"
}

func boolEn(v bool) string {
	if v {
		return "On"
	}
	return "Off"
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
