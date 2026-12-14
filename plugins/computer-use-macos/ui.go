package main

import (
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func renderComputerView(req sdui.ViewRequest, ctrl *computerController) *sdui.UIResponse {
	isSettings := req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:")

	perms := ctrl.CurrentPermissions()
	ctrl.mu.RLock()
	enabled := ctrl.enabled
	autoAllow := ctrl.autoAllowApps
	allowSensitive := ctrl.allowSensitiveApps
	platform := ctrl.platform
	selfTestMsg := ctrl.lastSelfTest
	selfTestOK := ctrl.lastSelfTestOK
	selfTestAt := ctrl.lastSelfTestAt
	shotData := ctrl.lastScreenshotData
	ctrl.mu.RUnlock()

	policies := ctrl.ListPolicies()
	cachedApps := ctrl.CachedApps()
	audit := ctrl.recentAudit(15)

	// Overall readiness badge for the primary card header (1:1 aligned with reference design).
	cardBadge := sdui.Bi("需要授予权限", "Permissions required")
	cardBadgeTone := sdui.ToneWarning
	switch {
	case !perms.Supported:
		cardBadge = sdui.Bi("仅支持 macOS", "macOS only")
		cardBadgeTone = sdui.ToneNeutral
	case !enabled:
		cardBadge = sdui.Bi("已停用", "Paused")
		cardBadgeTone = sdui.ToneNeutral
	case perms.Ready():
		cardBadge = sdui.Bi("已就绪", "Ready")
		cardBadgeTone = sdui.ToneSuccess
	}

	// Primary Meso Card: 电脑控制（macOS） — core switches + macOS Accessibility & Screen Recording permissions.
	enableSubtitle := sdui.Bi(
		"需要先在下方开启 macOS 辅助功能与录屏权限，关闭后立即全局急停。",
		"Requires macOS Accessibility and Screen Recording permissions below. Turning off engages an instant kill switch.",
	)
	if perms.Ready() {
		enableSubtitle = sdui.Bi(
			"允许智能体在已授权的桌面应用中识别界面并执行点击、输入、滚动与截图，关闭即急停。",
			"Allow agents to inspect and control authorized desktop apps. Turning off engages an instant kill switch.",
		)
	} else if !perms.Supported {
		enableSubtitle = sdui.Bi(
			"电脑控制目前仅支持 macOS 设备。",
			"Computer Use is currently supported on macOS devices only.",
		)
	}

	coreChildren := []sdui.UINode{
		switchRow(
			"cu-sw-enabled",
			"enabled",
			sdui.Bi("启用电脑控制", "Enable Computer Use"),
			enableSubtitle,
			enabled,
			"toggle_enabled",
		),
		sdui.Divider("cu-div-1"),
		switchRow(
			"cu-sw-auto-allow",
			"auto_allow_apps",
			sdui.Bi("自动允许桌面应用", "Auto-allow desktop apps"),
			sdui.Bi(
				"跳过逐应用授权提示（终端、密码管理器和系统设置仍会被拦截）。",
				"Skip per-app authorization prompts (terminals, password managers, and System Settings remain blocked).",
			),
			autoAllow,
			"toggle_auto_allow",
		),
	}

	if perms.Supported {
		permHeader := sdui.Row("cu-perm-hdr", 8, "between", "center",
			sdui.TextL("cu-perm-title", sdui.Bi("macOS 系统权限", "macOS Permissions"), 13, "medium", false, ""),
			sdui.ButtonL("cu-btn-check-perms", sdui.Bi("检测权限", "Check Permissions"), "secondary", "check_permissions"),
		)
		axRow := permissionInsetRow(
			"cu-perm-ax",
			sdui.Bi("辅助功能", "Accessibility"),
			sdui.Bi("必需：用于识别桌面应用界面元素并执行点击、输入操作。", "Required: inspect UI elements and perform click/type actions in desktop apps."),
			perms.Accessibility,
			"open_perm_accessibility",
		)
		srRow := permissionInsetRow(
			"cu-perm-sr",
			sdui.Bi("录屏与系统录音", "Screen & System Audio Recording"),
			sdui.Bi("用于截取应用窗口画面，帮助智能体视觉识别。", "Used to capture application window screenshots for visual understanding."),
			perms.ScreenRecording,
			"open_perm_screen",
		)
		coreChildren = append(coreChildren,
			sdui.Divider("cu-div-2"),
			permHeader,
			axRow,
			srRow,
		)
	}

	coreCard := tonalCard(
		"cu-core-card",
		sdui.Bi("电脑控制（macOS）", "Computer Use (macOS)"),
		nil,
		cardBadge,
		cardBadgeTone,
		coreChildren...,
	)

	// Card 2: Application Access Control (Running Apps Discovery + Rules + Revoke + Advanced Guardrail).
	policyKeys := sortedAppKeys(policies)
	allowedCount, deniedCount := 0, 0
	for _, k := range policyKeys {
		if policies[k] == appPolicyAllow {
			allowedCount++
		} else if policies[k] == appPolicyDeny {
			deniedCount++
		}
	}

	appControlChildren := []sdui.UINode{
		sdui.InputL(
			"cu-in-app",
			"app",
			sdui.Bi("添加应用名称或 Bundle ID", "Add App Name or Bundle ID"),
			sdui.Bi("例如 Safari、Notes 或 com.apple.Safari", "e.g. Safari, Notes, or com.apple.Safari"),
			"",
		),
		sdui.Row("cu-pol-btns", 8, "start", "center",
			sdui.ButtonL("cu-btn-allow", sdui.Bi("允许控制", "Allow App"), "primary", "allow_app"),
			sdui.ButtonL("cu-btn-deny", sdui.Bi("明确禁止", "Deny App"), "secondary", "deny_app"),
			sdui.ButtonL("cu-btn-scan-apps", sdui.Bi("扫描运行中应用", "Scan Running Apps"), "secondary", "scan_running_apps"),
		),
	}

	if len(cachedApps) > 0 {
		maxShow := len(cachedApps)
		if maxShow > 12 {
			maxShow = 12
		}
		scanRows := make([]sdui.UINode, 0, maxShow+1)
		scanRows = append(scanRows, sdui.TextL(
			"cu-scan-hdr",
			sdui.Bi(fmt.Sprintf("已探测运行中应用（%d）", len(cachedApps)), fmt.Sprintf("Detected Running Apps (%d)", len(cachedApps))),
			12, "medium", true, "",
		))
		for i := 0; i < maxShow; i++ {
			app := cachedApps[i]
			targetKey := app.Name
			if strings.TrimSpace(app.BundleID) != "" {
				targetKey = app.BundleID
			}
			normName := normalizeAppKey(app.Name)
			normBundle := normalizeAppKey(app.BundleID)
			pol, hasPol := policies[normBundle]
			if !hasPol {
				pol, hasPol = policies[normName]
			}
			sens := isSensitiveApp(app.Name, app.BundleID)

			sub := app.BundleID
			if app.WindowTitle != "" {
				if sub != "" {
					sub += " · " + app.WindowTitle
				} else {
					sub = app.WindowTitle
				}
			}
			if sub == "" {
				sub = fmt.Sprintf("PID %d", app.PID)
			}

			rightControls := make([]sdui.UINode, 0, 3)
			switch {
			case sens && !allowSensitive:
				rightControls = append(rightControls, sdui.BadgeL(fmt.Sprintf("cu-scan-b-%d", i), sdui.Bi("受保护", "Protected"), sdui.ToneWarning))
			case hasPol && pol == appPolicyAllow:
				rightControls = append(rightControls,
					sdui.BadgeL(fmt.Sprintf("cu-scan-b-%d", i), sdui.Bi("已允许", "Allowed"), sdui.ToneSuccess),
					sdui.ButtonL(fmt.Sprintf("cu-scan-rev-%d", i), sdui.Bi("撤销", "Revoke"), "danger_compact", "revoke_app:"+firstNonEmpty(matchingPolicyKey(policies, normBundle, normName), normalizeAppKey(targetKey))),
				)
			case hasPol && pol == appPolicyDeny:
				rightControls = append(rightControls,
					sdui.BadgeL(fmt.Sprintf("cu-scan-b-%d", i), sdui.Bi("已禁止", "Denied"), sdui.ToneDanger),
					sdui.ButtonL(fmt.Sprintf("cu-scan-rev-%d", i), sdui.Bi("撤销", "Revoke"), "danger_compact", "revoke_app:"+firstNonEmpty(matchingPolicyKey(policies, normBundle, normName), normalizeAppKey(targetKey))),
				)
			default:
				if autoAllow && !sens {
					rightControls = append(rightControls, sdui.BadgeL(fmt.Sprintf("cu-scan-b-%d", i), sdui.Bi("自动放行", "Auto"), sdui.ToneAccent))
				}
				rightControls = append(rightControls,
					sdui.ButtonL(fmt.Sprintf("cu-scan-allow-%d", i), sdui.Bi("允许", "Allow"), "secondary", "allow_app:"+targetKey),
					sdui.ButtonL(fmt.Sprintf("cu-scan-deny-%d", i), sdui.Bi("禁止", "Deny"), "ghost", "deny_app:"+targetKey),
				)
			}

			scanRows = append(scanRows, sdui.Inset(fmt.Sprintf("cu-scan-item-%d", i),
				sdui.Row(fmt.Sprintf("cu-scan-row-%d", i), 10, "between", "center",
					sdui.UINode{
						ID:    fmt.Sprintf("cu-scan-info-%d", i),
						Kind:  sdui.NodeColumn,
						Props: map[string]any{"grow": true, "gap": 2},
						Children: []sdui.UINode{
							sdui.TextL(fmt.Sprintf("cu-scan-name-%d", i), app.Name, 12.5, "medium", false, ""),
							sdui.TextL(fmt.Sprintf("cu-scan-sub-%d", i), sub, 11, "", true, ""),
						},
					},
					sdui.UINode{
						ID:       fmt.Sprintf("cu-scan-acts-%d", i),
						Kind:     sdui.NodeRow,
						Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true},
						Children: rightControls,
					},
				),
			))
		}
		appControlChildren = append(appControlChildren, sdui.Divider("cu-div-scan"))
		appControlChildren = append(appControlChildren, scanRows...)
	}

	// Configured Always-Allowed / Explicitly-Denied Apps list with one-click Revoke.
	appControlChildren = append(appControlChildren, sdui.Divider("cu-div-rules"))
	if len(policyKeys) == 0 {
		emptySub := sdui.Bi(
			"当前为默认拒绝模式：仅已加入白名单的应用可被操控；或在上方开启「自动允许桌面应用」。",
			"Fail-closed by default: only allowlisted apps can be controlled, or enable Auto-allow desktop apps above.",
		)
		if autoAllow {
			emptySub = sdui.Bi(
				"当前已开启「自动允许桌面应用」，常规桌面应用可直接受控；你仍可在此手动禁止指定应用。",
				"Auto-allow is enabled for standard apps; you can still explicitly deny specific apps here.",
			)
		}
		appControlChildren = append(appControlChildren, sdui.EmptyState(
			"cu-rules-empty",
			sdui.Bi("暂无自定义应用规则", "No custom app rules yet"),
			emptySub,
		))
	} else {
		appControlChildren = append(appControlChildren, sdui.TextL(
			"cu-rules-hdr",
			sdui.Bi(fmt.Sprintf("已配置应用规则（允许 %d · 禁止 %d）", allowedCount, deniedCount), fmt.Sprintf("Configured Rules (%d allowed · %d denied)", allowedCount, deniedCount)),
			12, "medium", true, "",
		))
		for idx, k := range policyKeys {
			pol := policies[k]
			bLbl := sdui.Bi("已禁止", "Denied")
			bTone := sdui.ToneDanger
			if pol == appPolicyAllow {
				bLbl = sdui.Bi("始终允许", "Always allowed")
				bTone = sdui.ToneSuccess
			}
			appControlChildren = append(appControlChildren, sdui.Inset(fmt.Sprintf("cu-rule-item-%d", idx),
				sdui.Row(fmt.Sprintf("cu-rule-row-%d", idx), 10, "between", "center",
					sdui.UINode{
						ID:   fmt.Sprintf("cu-rule-key-%d", idx),
						Kind: sdui.NodeText,
						Props: map[string]any{
							"text":   k,
							"size":   12.5,
							"weight": "medium",
							"mono":   true,
							"grow":   true,
						},
					},
					sdui.UINode{
						ID:    fmt.Sprintf("cu-rule-acts-%d", idx),
						Kind:  sdui.NodeRow,
						Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
						Children: []sdui.UINode{
							sdui.BadgeL(fmt.Sprintf("cu-rule-badge-%d", idx), bLbl, bTone),
							sdui.ButtonL(fmt.Sprintf("cu-rule-rev-%d", idx), sdui.Bi("撤销", "Revoke"), "danger_compact", "revoke_app:"+k),
						},
					},
				),
			))
		}
	}

	// Collapsible Advanced Security section (sensitive app guardrail kept safely collapsed by default).
	appControlChildren = append(appControlChildren,
		sdui.Divider("cu-div-adv"),
		sdui.Collapsible(
			"cu-adv-security",
			sdui.Bi("高级安全保护（敏感系统与密码应用）", "Advanced Security (Sensitive System & Password Apps)"),
			false,
			sdui.TextL(
				"cu-adv-note",
				sdui.Bi(
					"默认强制拦截终端（Terminal / iTerm2 / Warp / Ghostty）、密码管理器（1Password / Bitwarden / 钥匙串访问）与系统设置，即使开启「自动允许桌面应用」也不会放行。",
					"Terminals (Terminal, iTerm2, Warp, Ghostty), password managers (1Password, Bitwarden, Keychain Access), and System Settings are hard-blocked even when Auto-allow is enabled.",
				),
				11.5, "", true, "",
			),
			switchRow(
				"cu-sw-allow-sensitive",
				"allow_sensitive_apps",
				sdui.Bi("允许手动授权敏感系统/密码类应用", "Allow manually authorizing sensitive system/password apps"),
				sdui.Bi(
					"仅建议高级调试时临时开启；开启后仍需在上方逐个手动加入白名单才会生效。",
					"Recommended only for advanced debugging; sensitive apps still require an explicit allowlist rule.",
				),
				allowSensitive,
				"toggle_allow_sensitive",
			),
		),
	)

	appAccessCard := tonalCard(
		"cu-policy-card",
		sdui.Bi("应用访问控制", "Application Access Control"),
		sdui.Bi("扫描本机桌面应用并按应用名称或 Bundle ID 精细授予、禁止或一键撤销控制权限", "Discover running apps and grant, deny, or revoke control per macOS app or Bundle ID"),
		fmt.Sprintf("%d", len(policyKeys)),
		sdui.ToneAccent,
		appControlChildren...,
	)

	// Card 3: Diagnostics Self-Test & Real-Time Action Audit Trail.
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
			map[string]any{"text": a.Action, "weight": "medium"},
			map[string]any{"text": a.App, "mono": true},
			map[string]any{"text": strings.ToUpper(a.Status), "badge": true, "tone": string(stTone)},
			map[string]any{"text": a.Detail, "muted": true},
		})
	}

	diagActions := []sdui.UINode{
		sdui.ButtonL("cu-btn-selftest", sdui.Bi("权限与截屏自检", "Run Self-Test"), "secondary", "run_self_test"),
	}
	if len(audit) > 0 {
		diagActions = append(diagActions, sdui.ButtonL("cu-btn-clear-audit", sdui.Bi("清空记录", "Clear Log"), "ghost", "clear_audit"))
	}
	if isSettings {
		diagActions = append(diagActions, sdui.ButtonL("cu-btn-open-page", sdui.Bi("打开完整工作台", "Open Workbench"), "ghost", "open_workbench"))
	}

	diagChildren := []sdui.UINode{
		sdui.Row("cu-diag-acts", 8, "start", "center", diagActions...),
	}
	if selfTestMsg != "" {
		stTone := sdui.ToneWarning
		stBadge := sdui.Bi("需处理", "Action needed")
		if selfTestOK {
			stTone = sdui.ToneSuccess
			stBadge = sdui.Bi("自检通过", "Healthy")
		}
		diagChildren = append(diagChildren, sdui.Inset("cu-selftest-res",
			sdui.Row("cu-selftest-row", 10, "between", "center",
				sdui.UINode{
					ID:    "cu-selftest-col",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("cu-selftest-txt", selfTestMsg, 12, "medium", false, stTone),
						sdui.TextL("cu-selftest-ts", sdui.Bi("最近检测："+selfTestAt.Local().Format("15:04:05"), "Last checked: "+selfTestAt.Local().Format("15:04:05")), 11, "", true, ""),
					},
				},
				sdui.BadgeL("cu-selftest-badge", stBadge, stTone),
			),
		))
	}
	if shotData != "" {
		diagChildren = append(diagChildren, sdui.Image("cu-selftest-shot", shotData, map[string]any{
			"max_height": 180,
			"caption":    sdui.Bi("录屏权限自检截屏预览（640×360 区域）", "Screen Recording self-test preview (640×360 region)"),
		}, ""))
	}
	diagChildren = append(diagChildren, sdui.DataTableL(
		"cu-audit-table",
		[]any{
			sdui.Bi("时间", "Time"),
			sdui.Bi("动作", "Action"),
			sdui.Bi("目标应用", "App"),
			sdui.Bi("结果", "Status"),
			sdui.Bi("详情", "Detail"),
		},
		auditRows,
		map[string]any{
			"compact":        isSettings,
			"column_weights": []float64{0.8, 0.9, 1.1, 0.8, 1.6},
			"column_aligns":  []string{"left", "left", "left", "center", "left"},
			"empty_title":    sdui.Bi("暂无电脑控制操作记录", "No computer actions recorded yet"),
			"empty_subtitle": sdui.Bi("当智能体调用电脑控制动作或运行自检时，完整审计记录会实时显示在此", "Authorized actions and diagnostics will appear here in real time"),
		},
	))

	diagCard := tonalCard(
		"cu-audit-card",
		sdui.Bi("联调自检与操作审计", "Diagnostics & Action Audit"),
		sdui.Bi("验证辅助功能/录屏链路，并追踪 apps · state · screenshot · click · type · key · scroll · drag · steps 全部动作", "Verify Accessibility/Screen Recording and audit all desktop actions"),
		fmt.Sprintf("%d", len(audit)),
		sdui.ToneNeutral,
		diagChildren...,
	)

	// Settings Tab View: clean, calm 3-card stack without redundant PageHeader (Settings already renders the plugin header).
	if isSettings {
		root := sdui.Column("cu-settings-root", 14,
			coreCard,
			appAccessCard,
			diagCard,
		)
		return &sdui.UIResponse{Root: &root}
	}

	// Full-Page Workbench View (`/computer` or `/desktop`).
	statusLabel := sdui.Bi("已就绪", "READY")
	statusTone := sdui.ToneSuccess
	killBtnLabel := sdui.Bi("紧急暂停控制", "Pause (Kill Switch)")
	killVariant := "secondary"
	if !enabled {
		statusLabel = sdui.Bi("已暂停", "PAUSED")
		statusTone = sdui.ToneWarning
		killBtnLabel = sdui.Bi("恢复电脑控制", "Resume Control")
		killVariant = "primary"
	} else if perms.Supported && !perms.Ready() {
		statusLabel = sdui.Bi("待授权", "NEEDS PERMS")
		statusTone = sdui.ToneWarning
	}

	permCount := 0
	if perms.Accessibility {
		permCount++
	}
	if perms.ScreenRecording {
		permCount++
	}
	permTone := sdui.ToneWarning
	if permCount == 2 {
		permTone = sdui.ToneSuccess
	}

	root := sdui.Column("cu-root", 16,
		sdui.PageHeader(
			"cu-hdr",
			sdui.Bi("macOS 电脑控制", "macOS Computer Use"),
			sdui.Bi("纯 Go 零 CGO 原生桌面自动化，内置辅助功能与录屏权限管理、应用授权门禁与一键急停开关", "Zero-CGO macOS automation with Accessibility & Screen Recording diagnostics, app access control, and instant kill switch"),
			sdui.ButtonL("cu-hdr-check", sdui.Bi("检测权限", "Check Permissions"), "secondary", "check_permissions"),
			sdui.ButtonL("cu-kill-btn", killBtnLabel, killVariant, "toggle_kill_switch"),
		),
		sdui.Grid("cu-kpis", 3, 12,
			sdui.KpiL("cu-kpi-state", sdui.Bi("控制状态", "Control State"), statusLabel, sdui.Bi("运行平台："+platform, "Platform: "+platform), statusTone),
			sdui.KpiL("cu-kpi-perms", sdui.Bi("系统权限", "macOS Permissions"), fmt.Sprintf("%d / 2", permCount), sdui.Bi("辅助功能 · 录屏与系统录音", "Accessibility · Screen Recording"), permTone),
			sdui.KpiL("cu-kpi-apps", sdui.Bi("应用授权规则", "Per-App Rules"), fmt.Sprintf("%d", len(policyKeys)), sdui.Bi("敏感系统应用强制保护", "Sensitive apps hard-guarded"), sdui.ToneAccent),
		),
		coreCard,
		appAccessCard,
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

func permissionInsetRow(id string, title, desc any, granted bool, openActionID string) sdui.UINode {
	badgeLbl := sdui.Bi("未开启", "Not granted")
	badgeTone := sdui.ToneNeutral
	if granted {
		badgeLbl = sdui.Bi("已开启", "Granted")
		badgeTone = sdui.ToneSuccess
	}
	rightChildren := []sdui.UINode{
		sdui.BadgeL(id+"-badge", badgeLbl, badgeTone),
	}
	if !granted {
		rightChildren = append(rightChildren, sdui.ButtonL(id+"-open", sdui.Bi("前往开启", "Open Settings"), "secondary", openActionID))
	} else {
		rightChildren = append(rightChildren, sdui.ButtonL(id+"-open", sdui.Bi("查看设置", "Settings"), "ghost", openActionID))
	}
	return sdui.Inset(id,
		sdui.Row(id+"-row", 12, "between", "center",
			sdui.UINode{
				ID:    id + "-info",
				Kind:  sdui.NodeColumn,
				Props: map[string]any{"grow": true, "gap": 2},
				Children: []sdui.UINode{
					sdui.TextL(id+"-title", title, 13, "medium", false, ""),
					sdui.TextL(id+"-desc", desc, 11.5, "", true, ""),
				},
			},
			sdui.UINode{
				ID:       id + "-acts",
				Kind:     sdui.NodeRow,
				Props:    map[string]any{"gap": 8, "align": "center", "fit_content": true},
				Children: rightChildren,
			},
		),
	)
}

func matchingPolicyKey(policies map[string]appPolicy, keys ...string) string {
	for _, k := range keys {
		if k != "" {
			if _, ok := policies[k]; ok {
				return k
			}
		}
	}
	return ""
}
