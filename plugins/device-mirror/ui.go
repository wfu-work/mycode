package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func renderMobileUseView(ctx context.Context, req sdui.ViewRequest, eng *mirrorEngine, ctrl *mobileController) *sdui.UIResponse {
	isSettings := req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:")

	ctrl.LoadPersisted(ctx)
	tc := ctrl.CurrentToolchain(ctx)

	ctrl.mu.RLock()
	agentEnabled := ctrl.agentControlEnabled
	autoAllow := ctrl.autoAllowApps
	allowSensitive := ctrl.allowSensitiveApps
	allowUnsafeURLs := ctrl.allowUnsafeURLs
	selfTestMsg := ctrl.lastSelfTest
	selfTestOK := ctrl.lastSelfTestOK
	selfTestAt := ctrl.lastSelfTestAt
	cachedApps := append([]InstalledApp(nil), ctrl.cachedApps...)
	cachedAppsDev := ctrl.cachedAppsDevice
	ctrl.mu.RUnlock()

	eng.mu.Lock()
	devs := append([]Device(nil), eng.devices...)
	eng.mu.Unlock()

	onlineCount := 0
	for _, d := range devs {
		if d.State == stateRunning {
			onlineCount++
		}
	}

	policies := ctrl.ListPolicies()
	policyKeys := sortedPolicyKeys(policies)
	audit := ctrl.recentAudit(15)

	// Overall readiness badge.
	cardBadge := sdui.Bi("待配置工具链", "Setup required")
	cardBadgeTone := sdui.ToneWarning
	switch {
	case !agentEnabled:
		cardBadge = sdui.Bi("已暂停（急停）", "Paused (Kill Switch)")
		cardBadgeTone = sdui.ToneWarning
	case tc.ADB || tc.Simctl:
		if onlineCount > 0 {
			cardBadge = sdui.Bi(fmt.Sprintf("已就绪 · %d 台在线", onlineCount), fmt.Sprintf("Ready · %d online", onlineCount))
			cardBadgeTone = sdui.ToneSuccess
		} else {
			cardBadge = sdui.Bi("驱动就绪 · 等待设备", "Drivers ready · No device")
			cardBadgeTone = sdui.ToneAccent
		}
	}

	// Card 1: Core Mobile Use controls + Toolchain diagnostics.
	adbDesc := sdui.Bi("未检测到 adb（请安装 Android Platform Tools）", "adb not found (install Android Platform Tools)")
	if tc.ADB {
		adbDesc = sdui.Bi("支持 Android 真机/模拟器 UI 无障碍树 @ref、点击、输入、装包与日志。", "Android real/emulator UI accessibility tree @ref, tap, input, install & logcat.")
	}
	simDesc := sdui.Bi("未检测到 Xcode simctl（仅 macOS 支持）", "Xcode simctl not found (macOS only)")
	if tc.Simctl {
		simDesc = sdui.Bi("支持 iOS Simulator 实时镜像、截屏、App 装卸启动与系统日志。", "iOS Simulator live mirror, screenshots, app lifecycle & logs.")
	}
	iosExtBadge := sdui.Bi("可选增强", "Optional")
	iosExtTone := sdui.ToneNeutral
	iosExtDesc := sdui.Bi(
		"本机未检测到 idb 或 mobilecli。安装 MIT 开源 idb 后可解锁 iOS Simulator 触摸与 UI 树。",
		"Neither idb nor mobilecli detected on PATH. Install MIT idb to unlock iOS Simulator touch & UI tree.",
	)
	if tc.IDB || tc.MobileCLI {
		var found []string
		if tc.IDB {
			found = append(found, "idb")
		}
		if tc.MobileCLI {
			found = append(found, "mobilecli")
		}
		iosExtBadge = sdui.Bi("已加速", "Accelerated")
		iosExtTone = sdui.ToneSuccess
		iosExtDesc = sdui.Bi(
			fmt.Sprintf("已自动探测本机可选后端：%s，iOS 触摸交互与无障碍树已解锁。", strings.Join(found, " + ")),
			fmt.Sprintf("Detected optional local backend(s): %s — iOS touch & accessibility tree unlocked.", strings.Join(found, " + ")),
		)
	}

	coreCard := tonalCard(
		"mu-core-card",
		sdui.Bi("手机操控（Mobile Use）", "Mobile Use"),
		sdui.Bi("通过 MyCode 统一 MCP 注入层，向所有 Coding Agent 暴露安全可控的移动端自动化能力", "Unified pure-Go mobile automation exposed to all MyCode coding agents via session MCP"),
		cardBadge,
		cardBadgeTone,
		switchRow(
			"mu-sw-enabled",
			"agent_control_enabled",
			sdui.Bi("启用 Agent 手机操控", "Enable Agent Mobile Control"),
			sdui.Bi("关闭后立即触发全局急停，拦截所有 Agent 操控指令（右侧栏人工镜像仍可查看）。", "Turning off engages an instant kill switch for all agent mutations while keeping manual mirror viewing."),
			agentEnabled,
			"toggle_agent_control",
		),
		sdui.Divider("mu-div-1"),
		switchRow(
			"mu-sw-auto-allow",
			"auto_allow_apps",
			sdui.Bi("自动允许常规测试应用", "Auto-allow standard apps"),
			sdui.Bi("跳过普通开发 App 的逐包名授权（系统设置、钱包、支付、密码管理器等敏感应用仍强制受保护）。", "Skip per-package allowlisting for dev apps (Settings, Wallet, Payment, and Password managers stay hard-blocked)."),
			autoAllow,
			"toggle_auto_allow_apps",
		),
		sdui.Divider("mu-div-2"),
		switchRow(
			"mu-sw-unsafe-url",
			"allow_unsafe_urls",
			sdui.Bi("允许自定义 URL Scheme（Deep Link）", "Allow custom URL schemes (Deep Links)"),
			sdui.Bi("默认仅放行 http:// 与 https://，开启后允许 Agent 打开 myapp:// 等自定义协议。", "Defaults to http:// and https:// only; enable to allow custom app deep-link schemes."),
			allowUnsafeURLs,
			"toggle_unsafe_urls",
		),
		sdui.Divider("mu-div-3"),
		sdui.Row("mu-tc-hdr", 8, "between", "center",
			sdui.TextL("mu-tc-title", sdui.Bi("本地驱动与工具链探测", "Local Driver & Toolchain"), 13, "medium", false, ""),
			sdui.ButtonL("mu-btn-probe", sdui.Bi("重新检测", "Re-probe"), "secondary", "probe_toolchain"),
		),
		driverInsetRow("mu-drv-adb", "Android ADB", adbDesc, tc.ADB),
		driverInsetRow("mu-drv-simctl", "Xcode iOS simctl", simDesc, tc.Simctl),
		sdui.Inset("mu-drv-ext",
			sdui.Row("mu-drv-ext-row", 12, "between", "center",
				sdui.UINode{
					ID:    "mu-drv-ext-info",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("mu-drv-ext-title", sdui.Bi("iOS 交互增强（idb / mobilecli）", "iOS Interactive Bridge (idb / mobilecli)"), 13, "medium", false, ""),
						sdui.TextL("mu-drv-ext-desc", iosExtDesc, 11.5, "", true, ""),
					},
				},
				sdui.BadgeL("mu-drv-ext-badge", iosExtBadge, iosExtTone),
			),
		),
	)

	// Card 2: App Access Control & Sensitive App Guardrail.
	appChildren := []sdui.UINode{
		sdui.InputL(
			"mu-in-pkg",
			"package_name",
			sdui.Bi("添加应用包名或 Bundle ID", "Add Package Name or Bundle ID"),
			sdui.Bi("例如 com.xiaoxi.mycode 或 com.example.app", "e.g. com.xiaoxi.mycode or com.example.app"),
			"",
		),
		sdui.Row("mu-pol-btns", 8, "start", "center",
			sdui.ButtonL("mu-btn-allow", sdui.Bi("允许控制", "Allow App"), "primary", "allow_app"),
			sdui.ButtonL("mu-btn-deny", sdui.Bi("明确禁止", "Deny App"), "secondary", "deny_app"),
			sdui.ButtonL("mu-btn-scan-apps", sdui.Bi("扫描当前设备应用", "Scan Device Apps"), "secondary", "scan_device_apps"),
		),
		sdui.Divider("mu-div-sens"),
		switchRow(
			"mu-sw-sensitive",
			"allow_sensitive_apps",
			sdui.Bi("允许覆盖敏感应用护栏（高风险）", "Allow Sensitive App Override (High Risk)"),
			sdui.Bi("开启后且将对应包名加入下方白名单，Agent 才可启动或清除系统设置/支付/钱包等敏感应用。", "Only when enabled AND explicitly allowlisted below can agents manage Settings, Wallet, Payment, or Password apps."),
			allowSensitive,
			"toggle_allow_sensitive",
		),
	}

	if len(cachedApps) > 0 {
		maxShow := len(cachedApps)
		if maxShow > 10 {
			maxShow = 10
		}
		scanNodes := make([]sdui.UINode, 0, maxShow+1)
		scanNodes = append(scanNodes, sdui.TextL(
			"mu-scan-hdr",
			sdui.Bi(fmt.Sprintf("已扫描设备 %s 应用（显示前 %d / %d）", cachedAppsDev, maxShow, len(cachedApps)), fmt.Sprintf("Scanned Apps on %s (%d of %d)", cachedAppsDev, maxShow, len(cachedApps))),
			12, "medium", true, "",
		))
		for i := 0; i < maxShow; i++ {
			app := cachedApps[i]
			norm := normalizePkgKey(app.PackageName)
			pol, hasPol := policies[norm]
			sens := isSensitiveMobileApp(norm)
			rightActs := make([]sdui.UINode, 0, 3)
			switch {
			case sens && !allowSensitive:
				rightActs = append(rightActs, sdui.BadgeL(fmt.Sprintf("mu-scan-b-%d", i), sdui.Bi("受保护", "Protected"), sdui.ToneWarning))
			case hasPol && pol == appPolicyAllow:
				rightActs = append(rightActs,
					sdui.BadgeL(fmt.Sprintf("mu-scan-b-%d", i), sdui.Bi("已允许", "Allowed"), sdui.ToneSuccess),
					sdui.ButtonL(fmt.Sprintf("mu-scan-rev-%d", i), sdui.Bi("撤销", "Revoke"), "danger_compact", "revoke_app:"+norm),
				)
			case hasPol && pol == appPolicyDeny:
				rightActs = append(rightActs,
					sdui.BadgeL(fmt.Sprintf("mu-scan-b-%d", i), sdui.Bi("已禁止", "Denied"), sdui.ToneDanger),
					sdui.ButtonL(fmt.Sprintf("mu-scan-rev-%d", i), sdui.Bi("撤销", "Revoke"), "danger_compact", "revoke_app:"+norm),
				)
			default:
				rightActs = append(rightActs,
					sdui.ButtonL(fmt.Sprintf("mu-scan-allow-%d", i), sdui.Bi("允许", "Allow"), "secondary", "allow_app:"+app.PackageName),
					sdui.ButtonL(fmt.Sprintf("mu-scan-deny-%d", i), sdui.Bi("禁止", "Deny"), "ghost", "deny_app:"+app.PackageName),
				)
			}
			scanNodes = append(scanNodes, sdui.Inset(fmt.Sprintf("mu-scan-item-%d", i),
				sdui.Row(fmt.Sprintf("mu-scan-row-%d", i), 10, "between", "center",
					sdui.UINode{
						ID:    fmt.Sprintf("mu-scan-info-%d", i),
						Kind:  sdui.NodeColumn,
						Props: map[string]any{"grow": true, "gap": 2},
						Children: []sdui.UINode{
							sdui.TextL(fmt.Sprintf("mu-scan-name-%d", i), app.AppName, 12.5, "medium", false, ""),
							sdui.TextL(fmt.Sprintf("mu-scan-pkg-%d", i), app.PackageName, 11, "", true, ""),
						},
					},
					sdui.UINode{
						ID:       fmt.Sprintf("mu-scan-acts-%d", i),
						Kind:     sdui.NodeRow,
						Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true},
						Children: rightActs,
					},
				),
			))
		}
		appChildren = append(appChildren, sdui.Divider("mu-div-scan"))
		appChildren = append(appChildren, scanNodes...)
	}

	appChildren = append(appChildren, sdui.Divider("mu-div-rules"))
	if len(policyKeys) == 0 {
		appChildren = append(appChildren, sdui.EmptyState(
			"mu-rules-empty",
			sdui.Bi("暂无自定义应用规则", "No custom app rules yet"),
			sdui.Bi("系统设置、支付、钱包和密码管理器默认处于强保护状态；你可在此按包名精确放行或禁止。", "Settings, Wallet, Payment, and Password managers are protected by default; add explicit package rules here."),
		))
	} else {
		for i, k := range policyKeys {
			pol := policies[k]
			bLbl := sdui.Bi("已禁止", "Denied")
			bTone := sdui.ToneDanger
			if pol == appPolicyAllow {
				bLbl = sdui.Bi("已允许", "Allowed")
				bTone = sdui.ToneSuccess
			}
			appChildren = append(appChildren, sdui.Inset(fmt.Sprintf("mu-rule-%d", i),
				sdui.Row(fmt.Sprintf("mu-rule-row-%d", i), 10, "between", "center",
					sdui.TextL(fmt.Sprintf("mu-rule-key-%d", i), k, 12.5, "medium", false, ""),
					sdui.UINode{
						ID:    fmt.Sprintf("mu-rule-acts-%d", i),
						Kind:  sdui.NodeRow,
						Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
						Children: []sdui.UINode{
							sdui.BadgeL(fmt.Sprintf("mu-rule-b-%d", i), bLbl, bTone),
							sdui.ButtonL(fmt.Sprintf("mu-rule-rev-%d", i), sdui.Bi("移除", "Remove"), "danger_compact", "revoke_app:"+k),
						},
					},
				),
			))
		}
	}

	appAccessCard := tonalCard(
		"mu-app-card",
		sdui.Bi("应用访问门禁与护栏", "App Access Control & Guardrails"),
		sdui.Bi("控制 Agent 对指定包名的启动、强杀、清数据与卸载权限", "Control which mobile apps agents may launch, terminate, clear, or uninstall"),
		fmt.Sprintf("%d", len(policyKeys)),
		sdui.ToneNeutral,
		appChildren...,
	)

	// Card 3: Diagnostics & Action Audit.
	diagChildren := []sdui.UINode{
		sdui.Row("mu-diag-btns", 8, "start", "center",
			sdui.ButtonL("mu-btn-selftest", sdui.Bi("运行链路自检", "Run Self-Test"), "secondary", "run_self_test"),
			sdui.ButtonL("mu-btn-rescan", sdui.Bi("刷新设备列表", "Refresh Devices"), "ghost", "refresh_devices"),
		),
	}
	if selfTestMsg != "" {
		stTone := sdui.ToneWarning
		if selfTestOK {
			stTone = sdui.ToneSuccess
		}
		stamp := ""
		if !selfTestAt.IsZero() {
			stamp = selfTestAt.Local().Format("15:04:05") + " · "
		}
		diagChildren = append(diagChildren, sdui.Inset("mu-selftest-res",
			sdui.TextL("mu-selftest-txt", stamp+selfTestMsg, 12, "medium", false, stTone),
		))
	}

	auditRows := make([][]any, 0, len(audit))
	for _, a := range audit {
		stTone := sdui.ToneNeutral
		switch a.Status {
		case "ok":
			stTone = sdui.ToneSuccess
		case "blocked", "warn":
			stTone = sdui.ToneWarning
		case "error":
			stTone = sdui.ToneDanger
		}
		auditRows = append(auditRows, []any{
			map[string]any{"text": a.Timestamp.Local().Format("15:04:05"), "mono": true, "muted": true},
			map[string]any{"text": a.Action, "mono": true},
			map[string]any{"text": firstNonEmptyStr(a.Device, "—"), "mono": true, "muted": true},
			map[string]any{"text": strings.ToUpper(a.Status), "badge": true, "tone": string(stTone)},
			map[string]any{"text": firstNonEmptyStr(a.Detail, a.Target, "—")},
		})
	}
	diagChildren = append(diagChildren, sdui.DataTableL(
		"mu-audit-table",
		[]any{
			sdui.Bi("时间", "Time"),
			sdui.Bi("动作", "Action"),
			sdui.Bi("设备", "Device"),
			sdui.Bi("状态", "Status"),
			sdui.Bi("详情", "Detail"),
		},
		auditRows,
		map[string]any{
			"compact":        true,
			"column_weights": []float64{0.75, 0.95, 1.1, 0.75, 1.65},
			"column_aligns":  []string{"left", "left", "left", "center", "left"},
			"empty_title":    sdui.Bi("暂无手机操控审计记录", "No mobile actions recorded yet"),
			"empty_subtitle": sdui.Bi("当任意 Agent 通过 MyCode MCP 调用 mobile_* 工具时，完整记录会实时展示在此", "Agent mobile_* MCP calls and diagnostics will appear here in real time"),
		},
	))

	diagCard := tonalCard(
		"mu-audit-card",
		sdui.Bi("链路自检与实时审计", "Diagnostics & Action Audit"),
		sdui.Bi("追踪 devices · elements(@ref) · screenshot · tap · swipe · type · batch · apps · logs 全部操作", "Audit all mobile automation RPCs across all connected coding agents"),
		fmt.Sprintf("%d", len(audit)),
		sdui.ToneNeutral,
		diagChildren...,
	)

	// Live Device Mirror Preview Card (framed inside a realistic smartphone shell).
	mirrorTree := eng.buildTreeWithOptions(isSettings)
	mirrorBadge := sdui.Bi("未连接设备", "No device")
	mirrorBadgeTone := sdui.ToneNeutral
	if onlineCount > 0 {
		mirrorBadge = sdui.Bi(fmt.Sprintf("%d 台在线", onlineCount), fmt.Sprintf("%d online", onlineCount))
		mirrorBadgeTone = sdui.ToneSuccess
	}
	mirrorCard := tonalCard(
		"mu-mirror-card",
		sdui.Bi("实时手机预览与快捷操控", "Live Device Preview & Controls"),
		sdui.Bi("点击手机屏幕即可直接交互，Agent 通过 MCP 执行的每一步动作也会实时同步到此画面", "Tap or swipe directly on the live phone frame; agent MCP actions stream here in real time"),
		mirrorBadge,
		mirrorBadgeTone,
		mirrorTree.Children...,
	)

	if isSettings {
		root := sdui.Column("mu-settings-root", 14,
			mirrorCard,
			coreCard,
			appAccessCard,
			diagCard,
		)
		return &sdui.UIResponse{Root: &root}
	}

	// Full-page Mobile Use Workbench (`/mobile` or `/device`).
	statusLabel := sdui.Bi("已就绪", "READY")
	statusTone := sdui.ToneSuccess
	killLbl := sdui.Bi("紧急暂停操控", "Pause (Kill Switch)")
	killVariant := "secondary"
	if !agentEnabled {
		statusLabel = sdui.Bi("已急停", "PAUSED")
		statusTone = sdui.ToneWarning
		killLbl = sdui.Bi("恢复 Agent 操控", "Resume Control")
		killVariant = "primary"
	} else if !tc.ADB && !tc.Simctl {
		statusLabel = sdui.Bi("缺少驱动", "NO DRIVERS")
		statusTone = sdui.ToneWarning
	}

	devTone := sdui.ToneNeutral
	if onlineCount > 0 {
		devTone = sdui.ToneSuccess
	}

	root := sdui.Column("mu-page-root", 16,
		sdui.PageHeader(
			"mu-hdr",
			sdui.Bi("手机操控与镜像", "Mobile Use & Device Mirror"),
			sdui.Bi("纯 Go 零 CGO 移动端自动化工作台：面向全部 Agent 统一注入 mobile_* MCP 工具，内置 @ref 无障碍树、坐标映射、应用护栏与实时镜像联动", "Zero-CGO mobile automation workbench unified across all MyCode agents via MCP, with @ref accessibility trees, guardrails, and live mirroring"),
			sdui.ButtonL("mu-hdr-test", sdui.Bi("链路自检", "Self-Test"), "secondary", "run_self_test"),
			sdui.ButtonL("mu-hdr-kill", killLbl, killVariant, "toggle_agent_control"),
		),
		sdui.Grid("mu-kpis", 3, 12,
			sdui.KpiL("mu-kpi-state", sdui.Bi("操控状态", "Control State"), statusLabel, sdui.Bi("运行平台："+tc.Platform, "Platform: "+tc.Platform), statusTone),
			sdui.KpiL("mu-kpi-devs", sdui.Bi("在线设备", "Online Devices"), fmt.Sprintf("%d / %d", onlineCount, len(devs)), sdui.Bi("Android 真机/模拟器 · iOS Simulator", "Android · iOS Simulator"), devTone),
			sdui.KpiL("mu-kpi-rules", sdui.Bi("应用护栏规则", "App Rules"), fmt.Sprintf("%d", len(policyKeys)), sdui.Bi("敏感系统/支付应用强保护", "Sensitive apps hard-guarded"), sdui.ToneAccent),
		),
		mirrorCard,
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

func driverInsetRow(id, title string, desc any, available bool) sdui.UINode {
	badgeLbl := sdui.Bi("未检测到", "Not found")
	badgeTone := sdui.ToneNeutral
	if available {
		badgeLbl = sdui.Bi("已就绪", "Ready")
		badgeTone = sdui.ToneSuccess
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
			sdui.BadgeL(id+"-badge", badgeLbl, badgeTone),
		),
	)
}
