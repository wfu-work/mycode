package main

import (
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func fitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
	r := sdui.Row(id, gap, justify, align, children...)
	r.Props["fit_content"] = true
	r.Props["wrap"] = true
	return r
}

func kpiCard(id string, label, value, delta, caption any, tone sdui.Tone) sdui.UINode {
	props := map[string]any{
		"label": label,
		"value": value,
	}
	if delta != nil {
		props["delta"] = delta
	}
	if caption != nil {
		props["caption"] = caption
	}
	return sdui.UINode{
		ID:    id,
		Kind:  sdui.NodeKpiMetric,
		Tone:  tone,
		Props: props,
	}
}

func renderMobileSyncView(req sdui.ViewRequest, st gatewayStatus, activeTab int) *sdui.UIResponse {
	// Sidebar footer slot: ultra-compact live pill
	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		if !st.Running && !st.RelayRunning {
			pill := sdui.StatusPillL("ms-footer-pill", sdui.Bi("手机同步 · 未开启", "Mobile Off"), sdui.ToneNeutral)
			return &sdui.UIResponse{Root: &pill}
		}
		label := sdui.Bi(fmt.Sprintf("手机同步 · %d 台", len(st.Devices)), fmt.Sprintf("Mobile · %d dev", len(st.Devices)))
		if st.RelayRunning {
			label = sdui.Bi(fmt.Sprintf("中转在线 · %d 台", len(st.Devices)), fmt.Sprintf("Relay On · %d dev", len(st.Devices)))
		}
		pill := sdui.StatusPillL("ms-footer-pill", label, sdui.ToneSuccess)
		return &sdui.UIResponse{Root: &pill}
	}

	if activeTab < 0 || activeTab > 2 {
		activeTab = 0
	}

	// Unified connection posture summary
	postureVal := sdui.Bi("待启动", "Standby")
	postureTone := sdui.ToneNeutral
	var postureDelta any = sdui.Bi("零开放端口", "Zero Ports")
	var postureCap any = sdui.Bi("可按需开启局域网或中转隧道", "Enable LAN or Relay when needed")

	switch {
	case st.RelayRunning && st.Running:
		postureVal = sdui.Bi("中转 + 局域网", "Relay + LAN")
		postureTone = sdui.ToneSuccess
		postureDelta = "WSS + LAN"
		postureCap = fmt.Sprintf("%s · %s", nonEmptyOr(st.RelayHostID, "relay"), nonEmptyOr(st.ListenAddr, ":8420"))
	case st.RelayRunning:
		postureVal = sdui.Bi("中转已连接", "Relay Online")
		postureTone = sdui.ToneSuccess
		postureDelta = "WSS + yamux"
		postureCap = nonEmptyOr(st.RelayHostID, "MyCode Server")
	case st.Running:
		postureVal = sdui.Bi("局域网运行中", "LAN Listening")
		postureTone = sdui.ToneSuccess
		postureDelta = sdui.Bi("局域网", "LAN")
		postureCap = nonEmptyOr(st.ListenAddr, "0.0.0.0:8420")
	case st.RelayState == "connecting" || st.RelayState == "reconnecting":
		postureVal = sdui.Bi("中转连接中", "Connecting")
		postureTone = sdui.ToneAccent
		postureDelta = "WSS"
		postureCap = nonEmptyOr(st.RelayServerURL, "MyCode Server")
	case st.LastError != "" || st.RelayState == "auth_error":
		postureVal = sdui.Bi("连接异常", "Error")
		postureTone = sdui.ToneDanger
		postureDelta = sdui.Bi("需排查", "Attention")
		postureCap = nonEmptyOr(st.RelayError, st.LastError)
	}

	// Active preferred route & effective URL
	prefKey := strings.ToLower(nonEmptyOr(st.PreferredNetwork, "auto"))
	routeName := map[string]sdui.LocalizedText{
		"auto":      sdui.Bi("自动优选", "Auto"),
		"relay":     sdui.Bi("自建中转", "Relay"),
		"custom":    sdui.Bi("自定义转发", "Custom"),
		"tailscale": sdui.Bi("Tailscale", "Tailscale"),
		"lan":       sdui.Bi("局域网", "LAN"),
	}[prefKey]
	if len(routeName) == 0 {
		upper := strings.ToUpper(prefKey)
		routeName = sdui.Bi(upper, upper)
	}

	activeChannelDelta := sdui.Bi("未就绪", "Idle")
	activeChannelTone := sdui.ToneNeutral
	switch {
	case st.PairingURL != "" && st.RelayURL != "" && st.PairingURL == st.RelayURL:
		activeChannelDelta = sdui.Bi("中转通道", "Via Relay")
		activeChannelTone = sdui.ToneSuccess
	case st.PairingURL != "" && st.CustomURL != "" && st.PairingURL == st.CustomURL:
		activeChannelDelta = sdui.Bi("自定义转发", "Via Custom")
		activeChannelTone = sdui.ToneAccent
	case st.PairingURL != "" && st.TailscaleURL != "" && st.PairingURL == st.TailscaleURL:
		activeChannelDelta = sdui.Bi("Tailscale", "Via TS")
		activeChannelTone = sdui.ToneAccent
	case st.PairingURL != "":
		activeChannelDelta = sdui.Bi("局域网直连", "Via LAN")
		activeChannelTone = sdui.ToneAccent
	}

	var activeURLCap any = sdui.Bi("启动局域网或绑定中转后自动生成", "Enable LAN or bind Relay to generate")
	if strings.TrimSpace(st.PairingURL) != "" {
		activeURLCap = strings.TrimSpace(st.PairingURL)
	}

	pushReady := 0
	for _, d := range st.Devices {
		if d.HasMyPush || d.HasAPNS || d.HasLiveToken {
			pushReady++
		}
	}
	var devDelta any
	if pushReady > 0 {
		devDelta = sdui.Bi(fmt.Sprintf("%d 推送就绪", pushReady), fmt.Sprintf("%d Push Ready", pushReady))
	}
	devTone := sdui.ToneNeutral
	if len(st.Devices) > 0 {
		devTone = sdui.ToneSuccess
	}

	var rootChildren []sdui.UINode
	if req.Kind != "settings" {
		rootChildren = append(rootChildren, sdui.PageHeader(
			"ms-hdr",
			sdui.Bi("手机远程同步与中转网关", "Mobile Sync & Relay Gateway"),
			sdui.Bi("连接手机端 mycode-app 与自建 MyCode Server 中转，支持二维码配对、8 位解锁码与跨外网反向隧道", "Pair mobile apps and connect outbound to MyCode Server over WSS+yamux with zero open ports"),
		))
	}

	// 1. Unified 3-Card Telemetry Strip
	rootChildren = append(rootChildren, sdui.Grid(
		"ms-kpis", 3, 12,
		kpiCard("ms-kpi-state", sdui.Bi("远程连接态势", "Connection State"), postureVal, postureDelta, postureCap, postureTone),
		kpiCard("ms-kpi-route", sdui.Bi("当前入口链路", "Active Route"), routeName, activeChannelDelta, activeURLCap, activeChannelTone),
		kpiCard("ms-kpi-devs", sdui.Bi("已授权设备", "Paired Devices"), fmt.Sprintf("%d", len(st.Devices)), devDelta, sdui.Bi("SHA-256 哈希令牌 · 0600 本地存储", "SHA-256 hashed tokens · 0600 local store"), devTone),
	))

	// 2. Clean 3-Tab Navigation Bar (zero-overlap responsibilities: Pairing | Relay & Network | Devices)
	lanToggleLbl := sdui.Bi("开启局域网", "Start LAN")
	if st.Running {
		lanToggleLbl = sdui.Bi("停止局域网", "Stop LAN")
	}

	topBar := sdui.Row(
		"ms-top-nav", 10, "between", "center",
		fitRow(
			"ms-tabs-wrap", 0, "start", "center",
			sdui.Segmented(
				"ms-tabs",
				"ms_tab",
				[]any{
					sdui.Bi("本机配对", "Host Pairing"),
					sdui.Bi("中转与网络", "Relay & Network"),
					sdui.Bi(fmt.Sprintf("已配对设备 (%d)", len(st.Devices)), fmt.Sprintf("Devices (%d)", len(st.Devices))),
				},
				activeTab,
				"switch_tab",
			),
		),
		fitRow(
			"ms-top-actions", 8, "end", "center",
			sdui.StatusPillL("ms-status-pill", postureVal, postureTone),
			sdui.ButtonL("ms-btn-toggle", lanToggleLbl, "secondary", "toggle_sync"),
		),
	)
	topBar.Props["wrap"] = true
	rootChildren = append(rootChildren, topBar)

	// 3. Active Tab Content (strictly orthogonal across tabs)
	switch activeTab {
	case 1:
		rootChildren = append(rootChildren, renderRelayNetworkTab(st)...)
	case 2:
		rootChildren = append(rootChildren, renderPairedDevicesTab(st)...)
	default:
		rootChildren = append(rootChildren, renderPairConnectTab(st, activeChannelDelta, activeChannelTone)...)
	}

	root := sdui.Column("ms-root", 14, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func renderPairConnectTab(st gatewayStatus, activeChannelBadge any, activeChannelTone sdui.Tone) []sdui.UINode {
	var activeURL any = sdui.Bi("尚未开启（请开启局域网或配置自建中转）", "Inactive (start LAN or connect Relay)")
	urlTone := sdui.ToneNeutral
	if strings.TrimSpace(st.PairingURL) != "" {
		activeURL = strings.TrimSpace(st.PairingURL)
		urlTone = sdui.ToneAccent
	}

	codeVal := nonEmptyOr(st.PairingCode, "—")
	codeTone := sdui.ToneNeutral
	if st.PairingCode != "" {
		codeTone = sdui.ToneSuccess
	}

	qrBtnLabel := sdui.Bi("显示二维码", "Show QR Code")
	if st.ShowQR {
		qrBtnLabel = sdui.Bi("隐藏二维码", "Hide QR Code")
	}

	actionChildren := []sdui.UINode{
		sdui.ButtonL("ms-btn-qr", qrBtnLabel, "primary", "toggle_qr"),
		sdui.ButtonL("ms-btn-copy-code", sdui.Bi("复制解锁码", "Copy Code"), "secondary", "copy_code"),
		sdui.ButtonL("ms-btn-copy", sdui.Bi("复制地址", "Copy URL"), "secondary", "copy_url"),
		sdui.ButtonL("ms-btn-refresh", sdui.Bi("刷新解锁码", "Refresh Code"), "ghost", "refresh_code"),
	}
	if !st.RelayRunning {
		actionChildren = append(actionChildren, sdui.ButtonL("ms-btn-goto-relay", sdui.Bi("配置外网中转 ›", "Setup Relay ›"), "ghost", "go_tab:1"))
	}
	actionRow := sdui.Row("ms-pair-actions", 8, "start", "center", actionChildren...)
	actionRow.Props["wrap"] = true

	pairCardChildren := []sdui.UINode{
		sdui.Inset(
			"ms-cred-inset",
			withCopyable(sdui.KeyValueL("ms-kv-url", sdui.Bi("当前连接地址", "Connection URL"), activeURL, true, urlTone, true), st.PairingURL),
			withCopyable(sdui.KeyValueL("ms-kv-code", sdui.Bi("本机 8 位解锁码（10 分钟有效）", "8-Char Host Unlock Code (10m)"), codeVal, true, codeTone, false), st.PairingCode),
		),
		actionRow,
		sdui.TextL(
			"ms-pair-hint",
			sdui.Bi("用于手机端 mycode-app 扫码配对，或解锁 MyCode Server「轻量工作台」；访问令牌仅保存在访问端本地。", "Use this host code to pair mycode-app or unlock MyCode Server Web Workspace; tokens stay strictly local."),
			11.5, "regular", true, "",
		),
	}

	if st.LastError != "" {
		pairCardChildren = append(pairCardChildren, sdui.TextL("ms-err-text", st.LastError, 12, "medium", false, sdui.ToneDanger))
	}

	if st.ShowQR && st.QRDataURI != "" {
		qrBox := sdui.Column(
			"ms-qr-wrap", 10,
			sdui.Image("ms-qr-img", st.QRDataURI, map[string]any{
				"alt":    "MyCode Mobile Pairing QR",
				"width":  210,
				"height": 210,
				"fit":    "contain",
			}, ""),
			sdui.TextL("ms-qr-cap", sdui.Bi("使用手机端 MyCode App 扫码即可一键配对", "Scan with MyCode Mobile App to pair instantly"), 11.5, "regular", true, ""),
			sdui.ButtonL("ms-btn-copy-uri", sdui.Bi("复制配对 URI", "Copy Pairing URI"), "ghost", "copy_uri"),
		)
		qrBox.Props["align"] = "center"
		qrBox.Props["pad_y"] = 8
		pairCardChildren = append(pairCardChildren, sdui.Inset("ms-qr-inset", qrBox))
	}

	pairCard := sdui.CardL(
		"ms-lan-card",
		sdui.Bi("本机配对与解锁凭证", "Host Pairing & Unlock Credentials"),
		sdui.Bi("手机 App 扫码或 Web 工作台输入解锁码即可安全直连当前工作区", "Scan from mobile or enter the unlock code in Web Workspace to connect"),
		activeChannelBadge,
		activeChannelTone,
		pairCardChildren...,
	)
	pairCard.Props["variant"] = "tonal"

	// Compact 1-row preferred route picker (no duplicate 4-row transport table here!)
	routeIdx := 0
	switch strings.ToLower(strings.TrimSpace(st.PreferredNetwork)) {
	case "relay":
		routeIdx = 1
	case "custom":
		routeIdx = 2
	case "tailscale":
		routeIdx = 3
	case "lan":
		routeIdx = 4
	}

	routeCard := sdui.CardL(
		"ms-route-card",
		sdui.Bi("二维码与配对首选通道", "Preferred Pairing Route"),
		sdui.Bi("自动优选顺序：自建中转 › 自定义转发 › Tailscale › 局域网；具体通道请在「中转与网络」中配置", "Auto order: Relay › Custom › Tailscale › LAN — configure transports in Relay & Network"),
		nil,
		"",
		sdui.Segmented(
			"ms-route-seg",
			"ms_route",
			[]any{
				sdui.Bi("自动优选", "Auto"),
				sdui.Bi("自建中转", "Relay"),
				sdui.Bi("自定义", "Custom"),
				"Tailscale",
				sdui.Bi("局域网", "LAN"),
			},
			routeIdx,
			"pick_route",
		),
	)

	return []sdui.UINode{pairCard, routeCard}
}

func renderRelayNetworkTab(st gatewayStatus) []sdui.UINode {
	var relayChildren []sdui.UINode

	// Onboarding / Re-bind form nodes
	onboardBtns := sdui.Row(
		"ms-relay-onboard-btns", 8, "start", "center",
		sdui.ButtonL("ms-btn-relay-pair", sdui.Bi("接入码一键绑定", "Bind Pairing Code"), "primary", "pair_relay_code"),
		sdui.ButtonL("ms-btn-relay-oauth", sdui.Bi("浏览器一键授权", "Authorize in Browser"), "secondary", "oauth_relay"),
	)
	onboardBtns.Props["wrap"] = true

	secretInput := sdui.UINode{
		ID:      "ms-in-relay-secret",
		Kind:    sdui.NodeSecretInput,
		BindKey: "relay_secret",
		Props: map[string]any{
			"label":       sdui.Bi("独立设备密钥 mcs_（可选）", "Per-Host Secret mcs_ (Optional)"),
			"placeholder": sdui.Bi("已通过接入码或浏览器授权保存时请留空", "Leave blank if paired automatically"),
		},
	}

	advManual := sdui.Collapsible(
		"ms-relay-adv",
		sdui.Bi("高级手动配置（独立密钥 mcs_ 与自定义主机 ID）", "Advanced Manual Setup (mcs_ Secret & Custom Host ID)"),
		false,
		sdui.Grid(
			"ms-relay-adv-grid", 2, 12,
			secretInput,
			sdui.InputL("ms-in-relay-host", "relay_host_id", sdui.Bi("自定义主机标识（可选）", "Custom Host ID (Optional)"), sdui.Bi("留空自动分配 host-xxx", "Leave blank to auto-assign"), st.RelayHostID),
		),
		sdui.Row(
			"ms-relay-btns", 8, "start", "center",
			sdui.ButtonL("ms-btn-relay-apply", sdui.Bi("保存手动中转配置", "Save Manual Relay Config"), "secondary", "apply_relay"),
		),
	)

	onboardGrid := sdui.Grid(
		"ms-relay-grid", 2, 12,
		sdui.InputL(
			"ms-in-relay-url",
			"relay_url",
			sdui.Bi("MyCode Server 地址", "MyCode Server URL"),
			sdui.Bi("例如 http://127.0.0.1:8421 或 https://relay.example.com", "http://127.0.0.1:8421 or https://relay.example.com"),
			nonEmptyOr(st.RelayServerURL, st.RelayURL),
		),
		sdui.InputL(
			"ms-in-relay-code",
			"relay_pair_code",
			sdui.Bi("服务器设备接入码 (XXXX-XXXX)", "Server Device Pairing Code (XXXX-XXXX)"),
			sdui.Bi("在 MyCode Server「+ 添加设备」页获取", "From MyCode Server Add Device page"),
			"",
		),
	)

	if st.RelayRunning {
		// Connected state: crisp live status card; fold re-bind & manual setup cleanly
		telStateVal := sdui.Bi("已暂停", "Paused")
		telTone := sdui.ToneNeutral
		telToggleLbl := sdui.Bi("开启 Token 上报", "Enable Token Sync")
		if st.TelemetryEnabled {
			telToggleLbl = sdui.Bi("暂停 Token 上报", "Pause Token Sync")
			switch st.TelemetryState {
			case "synced":
				if st.TelemetryLastSync != "" {
					telStateVal = sdui.Bi(
						fmt.Sprintf("已同步 · %d 桶 (%s)", st.TelemetryBuckets, st.TelemetryLastSync),
						fmt.Sprintf("Synced · %d buckets (%s)", st.TelemetryBuckets, st.TelemetryLastSync),
					)
				} else {
					telStateVal = sdui.Bi(
						fmt.Sprintf("已同步 · %d 桶", st.TelemetryBuckets),
						fmt.Sprintf("Synced · %d buckets", st.TelemetryBuckets),
					)
				}
				telTone = sdui.ToneSuccess
			case "syncing":
				telStateVal = sdui.Bi("同步中…", "Syncing…")
				telTone = sdui.ToneAccent
			case "plugin_disabled":
				telStateVal = sdui.Bi("服务端未启用 Token 统计插件", "Token Analytics disabled on server")
				telTone = sdui.ToneNeutral
			case "auth_error", "error":
				telStateVal = sdui.Bi("上报异常", "Sync Error")
				telTone = sdui.ToneWarning
			default:
				telStateVal = sdui.Bi("待上报（每 5 分钟）", "Scheduled (every 5m)")
				telTone = sdui.ToneAccent
			}
		}

		relaySummaryBtns := fitRow(
			"ms-relay-ctrl-btns", 8, "start", "center",
			sdui.ButtonL("ms-btn-relay-toggle", relayToggleLabel(st), "secondary", "toggle_relay"),
			sdui.ButtonL("ms-btn-copy-relay", sdui.Bi("复制中转入口", "Copy Relay URL"), "ghost", "copy_relay_url"),
			sdui.ButtonL("ms-btn-tel-sync", sdui.Bi("立即同步 Token", "Sync Tokens Now"), "ghost", "sync_telemetry_now"),
			sdui.ButtonL("ms-btn-tel-toggle", telToggleLbl, "ghost", "toggle_telemetry"),
		)
		relayChildren = append(relayChildren,
			sdui.Inset(
				"ms-relay-live-inset",
				withCopyable(sdui.KeyValueL("ms-kv-relay-srv", sdui.Bi("中转服务器", "Relay Server"), nonEmptyOr(st.RelayServerURL, "—"), true, sdui.ToneNeutral, true), st.RelayServerURL),
				withCopyable(sdui.KeyValueL("ms-kv-relay-entry", sdui.Bi("公网访问入口", "Public Relay Entry"), nonEmptyOr(st.RelayURL, "—"), true, sdui.ToneAccent, true), st.RelayURL),
				withCopyable(sdui.KeyValueL("ms-kv-relay-hid", sdui.Bi("中转主机标识", "Relay Host ID"), nonEmptyOr(st.RelayHostID, "—"), true, sdui.ToneNeutral, false), st.RelayHostID),
				sdui.KeyValueL("ms-kv-tel-state", sdui.Bi("跨设备 Token 汇总上报", "Token Usage Rollup Sync"), telStateVal, false, telTone, false),
			),
			relaySummaryBtns,
			sdui.TextL(
				"ms-tel-privacy-hint",
				sdui.Bi("Token 上报仅传输按小时/天聚合的纯数值用量与估算费用（覆盖本地 CLI 日志与 MyCode 会话），绝不包含任何提示词或代码。", "Token rollup sync uploads numeric UTC hour/day counters only (CLI logs + MyCode sessions) — zero prompts or code."),
				11.5, "regular", true, "",
			),
			sdui.Collapsible(
				"ms-relay-rebind",
				sdui.Bi("更换中转服务器或修改高级配置", "Switch Relay Server or Advanced Config"),
				false,
				onboardGrid,
				onboardBtns,
				advManual,
			),
		)
	} else {
		// Disconnected / onboarding state: show bind form directly
		if strings.TrimSpace(st.RelayServerURL) != "" || strings.TrimSpace(st.RelayURL) != "" {
			savedRelaySrv := nonEmptyOr(st.RelayServerURL, st.RelayURL)
			relayChildren = append(relayChildren,
				sdui.Inset(
					"ms-relay-live-inset",
					withCopyable(sdui.KeyValueL("ms-kv-relay-srv", sdui.Bi("已保存中转服务器", "Saved Relay Server"), savedRelaySrv, true, sdui.ToneNeutral, true), savedRelaySrv),
					withCopyable(sdui.KeyValueL("ms-kv-relay-hid", sdui.Bi("中转主机标识", "Relay Host ID"), nonEmptyOr(st.RelayHostID, "—"), true, sdui.ToneNeutral, false), st.RelayHostID),
				),
				fitRow(
					"ms-relay-ctrl-btns", 8, "start", "center",
					sdui.ButtonL("ms-btn-relay-toggle", relayToggleLabel(st), "secondary", "toggle_relay"),
				),
			)
		}
		if st.RelayError != "" {
			relayChildren = append(relayChildren, sdui.TextL("ms-relay-err", st.RelayError, 12, "medium", false, sdui.ToneDanger))
		}
		relayChildren = append(relayChildren,
			onboardGrid,
			onboardBtns,
			sdui.TextL(
				"ms-relay-tip",
				sdui.Bi("绑定后永久 mcs_ 密钥以 0600 权限保存在本机，重启自动重连，无需开启局域网端口。", "Binding stores your permanent mcs_ key locally (0600) and reconnects automatically without opening inbound ports."),
				11.5, "regular", true, "",
			),
			advManual,
		)
	}

	relayCard := sdui.CardL(
		"ms-relay-card",
		sdui.Bi("自建 MyCode Server 中转隧道（推荐跨外网）", "Self-Hosted MyCode Server Relay (Recommended)"),
		sdui.Bi("主动发起 WSS + yamux 加密反向隧道，无需公网 IP 与端口映射", "Outbound encrypted WSS + yamux reverse tunnel — zero inbound firewall ports needed"),
		relayStateText(st),
		relayStateTone(st),
		relayChildren...,
	)
	relayCard.Props["variant"] = "tonal"

	// Secondary Card: LAN Listener, Tailscale & Custom Forwarding
	var lanVal any = sdui.Bi("未启动", "Stopped")
	lanCopyVal := ""
	lanTone := sdui.ToneNeutral
	lanActionLbl := sdui.Bi("开启局域网", "Start LAN")
	if st.Running {
		lanCopyVal = nonEmptyOr(st.LANURL, st.ListenAddr)
		lanVal = lanCopyVal
		lanTone = sdui.ToneSuccess
		lanActionLbl = sdui.Bi("停止局域网", "Stop LAN")
	}

	var tsValue any = sdui.Bi("未检测到", "Not Detected")
	tsTone := sdui.ToneNeutral
	if st.TailscaleURL != "" {
		tsValue = st.TailscaleURL
		tsTone = sdui.ToneSuccess
	}

	listenAddrVal := nonEmptyOr(st.ListenAddr, "0.0.0.0:8420")

	wanCard := sdui.CardL(
		"ms-wan-card",
		sdui.Bi("局域网监听、Tailscale 与自定义端口转发", "LAN Listener, Tailscale & Custom Forwarding"),
		sdui.Bi("适合同 Wi-Fi 低延迟直连、Tailscale 组网或自有公网反代域名", "For same-Wi-Fi LAN direct sync, Tailscale tailnet, or custom port forwarding"),
		nil,
		"",
		sdui.Inset(
			"ms-direct-inset",
			sdui.Row("ms-lan-direct-row", 8, "between", "center",
				withCopyable(sdui.KeyValuePill("ms-kv-lan-state", sdui.Bi("局域网实时同步", "Local LAN Sync"), lanVal, lanTone, false), lanCopyVal),
				sdui.ButtonL("ms-btn-lan-toggle-card", lanActionLbl, "secondary", "toggle_sync"),
			),
			sdui.Divider("ms-direct-div"),
			sdui.Row("ms-ts-row", 8, "between", "center",
				withCopyable(sdui.KeyValuePill("ms-kv-ts", sdui.Bi("Tailscale 组网", "Tailscale Tailnet"), tsValue, tsTone, false), st.TailscaleURL),
				sdui.ButtonL("ms-btn-ts", sdui.Bi("重新检测", "Re-detect"), "secondary", "detect_tailscale"),
			),
		),
		sdui.InputL(
			"ms-in-custom",
			"custom_sync_url",
			sdui.Bi("自定义外部地址 / 端口转发", "Custom External URL / Port Forwarding"),
			sdui.Bi("例如 https://home.example.com 或 1.2.3.4:18420", "https://home.example.com or 1.2.3.4:18420"),
			st.CustomURL,
		),
		sdui.Row("ms-custom-btns", 8, "start", "center",
			sdui.ButtonL("ms-btn-custom-apply", sdui.Bi("应用地址", "Apply Address"), "secondary", "apply_custom_url"),
			sdui.ButtonL("ms-btn-custom-clear", sdui.Bi("清空", "Clear"), "ghost", "clear_custom_url"),
		),
		sdui.Collapsible(
			"ms-lan-adv",
			sdui.Bi("高级监听地址与端口（默认 0.0.0.0:8420）", "Advanced Listen Address & Port (default 0.0.0.0:8420)"),
			false,
			sdui.InputL("ms-in-listen-addr", "listen_addr", sdui.Bi("监听地址与端口", "Listen Address"), "0.0.0.0:8420", listenAddrVal),
			sdui.Row("ms-listen-btns", 8, "start", "center",
				sdui.ButtonL("ms-btn-listen-apply", sdui.Bi("应用监听端口", "Apply Listen Address"), "secondary", "apply_listen_addr"),
			),
		),
	)

	return []sdui.UINode{relayCard, wanCard}
}

func renderPairedDevicesTab(st gatewayStatus) []sdui.UINode {
	var children []sdui.UINode
	if len(st.Devices) == 0 {
		children = append(children, sdui.EmptyState(
			"ms-devices-empty",
			sdui.Bi("暂未配对任何移动或工作台设备", "No Paired Devices Yet"),
			sdui.Bi("前往「本机配对」展示二维码或复制本机 8 位解锁码，即可连接手机端 MyCode App 或轻量工作台。", "Switch to Host Pairing to show a QR code or copy the 8-char host unlock code."),
			sdui.ButtonL("ms-empty-go-pair", sdui.Bi("前往本机配对", "Go to Host Pairing"), "primary", "go_tab:0"),
		))
	} else {
		rows := make([]sdui.UINode, 0, len(st.Devices)*2)
		for i, d := range st.Devices {
			if i > 0 {
				rows = append(rows, sdui.Divider(fmt.Sprintf("ms-dev-div-%d", i)))
			}
			pushTxt := sdui.Bi("未注册推送", "No Push")
			pushTone := sdui.ToneNeutral
			if d.HasAPNS || d.HasLiveToken {
				pushTxt = sdui.Bi("APNs 已就绪", "APNs Ready")
				pushTone = sdui.ToneSuccess
			}
			if d.HasMyPush {
				pushTxt = pushLabels["bound"]
				pushTone = sdui.ToneSuccess
			}
			controls := []sdui.UINode{sdui.BadgeL("ms-dev-push-"+d.ID, pushTxt, pushTone)}
			if d.HasMyPush {
				controls = append(controls, sdui.ButtonL("ms-dev-test-"+d.ID, pushLabels["test"], "secondary", "mypush_test:"+d.ID))
			}
			controls = append(controls, sdui.ButtonL("ms-dev-revoke-"+d.ID, sdui.Bi("撤销授权", "Revoke"), "danger_compact", "revoke:"+d.ID))
			lastSeen := d.LastSeenAt.Format("01-02 15:04")
			row := sdui.Row(
				"ms-dev-row-"+d.ID, 10, "between", "center",
				sdui.Column(
					"ms-dev-info-"+d.ID, 3,
					sdui.TextL("ms-dev-name-"+d.ID, nonEmptyOr(d.Name, d.ID), 13, "semibold", false, ""),
					sdui.TextL(
						"ms-dev-meta-"+d.ID,
						sdui.Bi(fmt.Sprintf("ID: %s  ·  最近活跃 %s", d.ID, lastSeen), fmt.Sprintf("ID: %s  ·  Last seen %s", d.ID, lastSeen)),
						11.5, "regular", true, "",
					),
				),
				fitRow(
					"ms-dev-right-"+d.ID, 8, "end", "center",
					controls...,
				),
			)
			row.Props["wrap"] = true
			rows = append(rows, row)
		}
		children = append(children, sdui.Inset("ms-devs-inset", rows...))
	}

	devCard := sdui.CardL(
		"ms-devices-card",
		sdui.Bi("已授权移动与工作台设备", "Authorized Mobile & Workspace Devices"),
		sdui.Bi("设备凭证仅以 SHA-256 哈希保存于本机 0600 文件 remote-devices.json，撤销后即刻断开访问权限", "Tokens are stored locally as SHA-256 hashes (0600); revoking immediately invalidates access"),
		sdui.Bi(fmt.Sprintf("%d 台", len(st.Devices)), fmt.Sprintf("%d", len(st.Devices))),
		sdui.ToneNeutral,
		children...,
	)
	devCard.Props["variant"] = "tonal"

	return []sdui.UINode{devCard}
}

func qrToggleLabel(showing bool) string {
	if showing {
		return "Hide QR"
	}
	return "Show QR"
}

func nonEmptyOr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func relayStateText(st gatewayStatus) sdui.LocalizedText {
	switch st.RelayState {
	case "connected":
		return sdui.Bi("已连接", "Connected")
	case "connecting":
		return sdui.Bi("连接中…", "Connecting…")
	case "reconnecting":
		return sdui.Bi("重连中…", "Reconnecting…")
	case "auth_error":
		return sdui.Bi("鉴权失败", "Auth Error")
	default:
		if st.OAuthPending {
			return sdui.Bi("等待浏览器授权…", "Awaiting OAuth…")
		}
		return sdui.Bi("未连接", "Disconnected")
	}
}

func relayStateTone(st gatewayStatus) sdui.Tone {
	switch st.RelayState {
	case "connected":
		return sdui.ToneSuccess
	case "connecting", "reconnecting":
		return sdui.ToneAccent
	case "auth_error":
		return sdui.ToneDanger
	default:
		if st.OAuthPending {
			return sdui.ToneAccent
		}
		return sdui.ToneNeutral
	}
}

func relayToggleLabel(st gatewayStatus) sdui.LocalizedText {
	if st.RelayRunning || st.RelayState == "connecting" || st.RelayState == "reconnecting" {
		return sdui.Bi("断开中转", "Disconnect Relay")
	}
	return sdui.Bi("连接中转", "Connect Relay")
}

func withCopyable(node sdui.UINode, raw string) sdui.UINode {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "—" || trimmed == "-" {
		return node
	}
	if node.Props == nil {
		node.Props = map[string]any{}
	}
	node.Props["copyable"] = true
	node.Props["copy_text"] = trimmed
	return node
}

// Mirrors settings.mypush.* in the host catalogs for the standalone sidecar.
var pushLabels = map[string]sdui.LocalizedText{
	"bound": {
		"en":      "MyPush paired",
		"zh-Hans": "MyPush 已绑定",
		"zh-Hant": "MyPush 已綁定",
		"ja":      "MyPush 連携済み",
		"ko":      "MyPush 연결됨",
		"es":      "MyPush vinculado",
		"fr":      "MyPush associé",
		"de":      "MyPush gekoppelt",
	},
	"test": {
		"en":      "Send test",
		"zh-Hans": "发送测试",
		"zh-Hant": "傳送測試",
		"ja":      "テスト送信",
		"ko":      "테스트 전송",
		"es":      "Enviar prueba",
		"fr":      "Envoyer un test",
		"de":      "Test senden",
	},
	"testQueued": {
		"en":      "MyPush accepted the test. Open MyCode on the phone to sync now.",
		"zh-Hans": "MyPush 已受理测试，打开手机端 MyCode 即可立即同步。",
		"zh-Hant": "MyPush 已接受測試，開啟手機上的 MyCode 即可立即同步。",
		"ja":      "テストを受け付けました。スマホで MyCode を開くと同期します。",
		"ko":      "테스트 접수됨. 휴대폰에서 MyCode를 열어 동기화하세요.",
		"es":      "Prueba aceptada. Abre MyCode en el móvil para sincronizar.",
		"fr":      "Test accepté. Ouvrez MyCode sur le téléphone pour synchroniser.",
		"de":      "Test angenommen. Zum Synchronisieren MyCode am Telefon öffnen.",
	},
	"testFailed": {
		"en":      "Check MyPush settings and pairing, then retry in 5 seconds.",
		"zh-Hans": "请检查 MyPush 配置和手机绑定，5 秒后重试。",
		"zh-Hant": "請檢查 MyPush 設定和手機綁定，5 秒後重試。",
		"ja":      "MyPush 設定と連携を確認し、5 秒後に再試行してください。",
		"ko":      "MyPush 설정과 연결을 확인하고 5초 후 다시 시도하세요.",
		"es":      "Revisa la configuración y vinculación de MyPush y reintenta en 5 s.",
		"fr":      "Vérifiez les réglages et l’association MyPush puis réessayez dans 5 s.",
		"de":      "MyPush-Einstellungen und Kopplung prüfen, nach 5 s erneut versuchen.",
	},
}
