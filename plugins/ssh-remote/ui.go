package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func renderSSHView(ctx context.Context, req sdui.ViewRequest, eng *sshEngine) *sdui.UIResponse {
	isSettings := req.Kind == "settings" || strings.HasPrefix(req.ViewID, "settings:")
	isInspector := req.Kind == "inspector" || strings.HasPrefix(req.ViewID, "inspector:")

	snap := eng.Snapshot(ctx)

	if isInspector {
		return renderSSHInspector(snap, eng)
	}

	activeTunnelCount := len(snap.ActiveTunnels)
	reachableCount := 0
	for _, h := range snap.Hosts {
		if p, ok := snap.Probes[h.ID]; ok && p.Reachable {
			reachableCount++
		}
	}

	// Overall status badge for Card 1.
	heroBadge := sdui.Bi("暂未配置主机", "No hosts configured")
	heroTone := sdui.ToneNeutral
	switch {
	case activeTunnelCount > 0:
		heroBadge = sdui.Bi(
			fmt.Sprintf("活跃隧道 %d 条 · %d 台主机", activeTunnelCount, len(snap.Hosts)),
			fmt.Sprintf("%d Active Tunnels · %d Hosts", activeTunnelCount, len(snap.Hosts)),
		)
		heroTone = sdui.ToneSuccess
	case reachableCount > 0:
		heroBadge = sdui.Bi(
			fmt.Sprintf("在线 %d / %d 台主机", reachableCount, len(snap.Hosts)),
			fmt.Sprintf("%d / %d Online", reachableCount, len(snap.Hosts)),
		)
		heroTone = sdui.ToneSuccess
	case len(snap.Hosts) > 0:
		heroBadge = sdui.Bi(
			fmt.Sprintf("已配置 %d 台主机", len(snap.Hosts)),
			fmt.Sprintf("%d Hosts Configured", len(snap.Hosts)),
		)
		heroTone = sdui.ToneAccent
	}

	// Local SSH Agent & ~/.ssh/config status inset.
	agentBadge := sdui.Bi("Agent 未检测到", "Agent unavailable")
	agentTone := sdui.ToneWarning
	agentDesc := sdui.Bi(
		"未检测到 SSH_AUTH_SOCK；可使用下方私钥文件认证或先在终端运行 ssh-add。",
		"SSH_AUTH_SOCK not detected; use a key file or run ssh-add in your terminal.",
	)
	if snap.LocalEnv.AgentAvailable {
		if snap.LocalEnv.AgentKeyCount > 0 {
			agentBadge = sdui.Bi(fmt.Sprintf("已加载 %d 把密钥", snap.LocalEnv.AgentKeyCount), fmt.Sprintf("%d Keys Loaded", snap.LocalEnv.AgentKeyCount))
			agentTone = sdui.ToneSuccess
			agentDesc = sdui.Bi("SSH Agent 已就绪，支持免密连接与跳板机认证转发。", "SSH Agent ready for key-based auth and jump hosts.")
		} else {
			agentBadge = sdui.Bi("Agent 已连接（0 密钥）", "Agent live (0 keys)")
			agentTone = sdui.ToneNeutral
			agentDesc = sdui.Bi("SSH Agent 运行中但尚未加载密钥；可使用本地私钥或运行 ssh-add。", "SSH Agent is running with 0 keys loaded; use an identity file or run ssh-add.")
		}
	}
	if len(snap.LocalEnv.LocalKeys) > 0 {
		keyPreview := strings.Join(snap.LocalEnv.LocalKeys[:min(len(snap.LocalEnv.LocalKeys), 3)], ", ")
		agentDesc = sdui.Bi(
			fmt.Sprintf("%s 本机私钥：%s", agentDesc["zh-Hans"], keyPreview),
			fmt.Sprintf("%s Local keys: %s", agentDesc["en"], keyPreview),
		)
	}

	cfgBadge := sdui.Bi("未发现配置", "Not found")
	cfgTone := sdui.ToneNeutral
	cfgDesc := sdui.Bi("未找到 ~/.ssh/config，可直接在下方手动添加远程开发主机。", "~/.ssh/config not found; add remote dev hosts manually below.")
	if snap.LocalEnv.ConfigExists {
		cfgBadge = sdui.Bi(fmt.Sprintf("发现 %d 台主机", snap.LocalEnv.ConfigHostCount), fmt.Sprintf("%d Hosts Found", snap.LocalEnv.ConfigHostCount))
		cfgTone = sdui.ToneAccent
		cfgDesc = sdui.Bi("支持递归解析 Include 子配置、ProxyJump 跳板机与私钥路径，一键增量合并。", "Supports recursive Include files, ProxyJump, and IdentityFile with deduplicated merge.")
	}

	// Preferred terminal selector.
	termOpts := []string{"auto", "ghostty", "iterm", "warp", "terminal"}
	termLabels := []any{
		sdui.Bi("自动", "Auto"),
		"Ghostty",
		"iTerm2",
		"Warp",
		"Terminal",
	}
	termIdx := 0
	for i, opt := range termOpts {
		if strings.EqualFold(snap.PreferredTerminal, opt) {
			termIdx = i
			break
		}
	}

	formToggleLabel := sdui.Bi("高级表单添加", "Advanced Form")
	if snap.ShowHostForm && snap.EditingHostID == "" {
		formToggleLabel = sdui.Bi("收起表单", "Hide Form")
	}

	overviewChildren := []sdui.UINode{
		sdui.Inset("ssh-env-agent",
			sdui.Row("ssh-env-agent-row", 12, "between", "center",
				sdui.UINode{
					ID:    "ssh-env-agent-info",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("ssh-env-agent-t", sdui.Bi("本机 SSH Agent 与私钥", "Local SSH Agent & Keys"), 13, "medium", false, ""),
						sdui.TextL("ssh-env-agent-d", agentDesc, 11.5, "", true, ""),
					},
				},
				sdui.UINode{
					ID:    "ssh-env-agent-acts",
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
					Children: []sdui.UINode{
						sdui.BadgeL("ssh-env-agent-b", agentBadge, agentTone),
						sdui.ButtonL("ssh-btn-refresh-env", sdui.Bi("刷新检测", "Refresh"), "secondary", "refresh_env"),
					},
				},
			),
		),
		sdui.Inset("ssh-env-cfg",
			sdui.Row("ssh-env-cfg-row", 12, "between", "center",
				sdui.UINode{
					ID:    "ssh-env-cfg-info",
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL("ssh-env-cfg-t", sdui.Bi("OpenSSH 配置（~/.ssh/config）", "OpenSSH Config (~/.ssh/config)"), 13, "medium", false, ""),
						sdui.TextL("ssh-env-cfg-d", cfgDesc, 11.5, "", true, ""),
					},
				},
				sdui.UINode{
					ID:    "ssh-env-cfg-acts",
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 8, "align": "center", "fit_content": true},
					Children: []sdui.UINode{
						sdui.BadgeL("ssh-env-cfg-b", cfgBadge, cfgTone),
						sdui.ButtonL("ssh-btn-import-cfg", sdui.Bi("导入 ~/.ssh/config", "Import ~/.ssh/config"), "secondary", "import_ssh_config"),
					},
				},
			),
		),
		sdui.Row("ssh-term-row", 12, "between", "center",
			sdui.UINode{
				ID:    "ssh-term-info",
				Kind:  sdui.NodeColumn,
				Props: map[string]any{"grow": true, "gap": 2},
				Children: []sdui.UINode{
					sdui.TextL("ssh-term-t", sdui.Bi("默认 SSH 终端", "Default SSH Terminal"), 13, "medium", false, ""),
					sdui.TextL("ssh-term-d", sdui.Bi("点击主机「终端」按钮时自动拉起的本机终端应用。", "Local terminal app launched when clicking Terminal on a host."), 11.5, "", true, ""),
				},
			},
			sdui.Segmented("ssh-seg-term", "preferred_terminal_idx", termLabels, termIdx, "set_preferred_terminal"),
		),
		sdui.Divider("ssh-div-quick"),
		sdui.InputL(
			"ssh-in-quick",
			"quick_spec",
			sdui.Bi("快速添加远程开发机", "Quick Add Remote Dev Host"),
			sdui.Bi("例如 ubuntu@10.0.0.42:22 或 ~/.ssh/config 主机别名", "e.g. ubuntu@10.0.0.42:22 or SSH host alias"),
			"",
		),
		sdui.Row("ssh-quick-btns", 8, "start", "center",
			sdui.ButtonL("ssh-btn-quick-add", sdui.Bi("快速添加", "Quick Add"), "primary", "quick_add_host"),
			sdui.ButtonL("ssh-btn-toggle-form", formToggleLabel, "secondary", "toggle_host_form"),
		),
	}

	if snap.ShowHostForm {
		overviewChildren = append(overviewChildren, buildHostEditorForm(snap))
	}

	overviewCard := tonalCard(
		"ssh-overview-card",
		sdui.Bi("SSH 远程开发", "SSH Remote Dev"),
		sdui.Bi("连接远程 Linux/macOS 开发机，支持智能配置导入、环境体检、多端口转发与 mycode-serve 托管", "Manage remote Linux/macOS dev hosts, smart ~/.ssh/config import, health checkup, multi-port tunnels, and mycode-serve"),
		heroBadge,
		heroTone,
		overviewChildren...,
	)

	// Card 2: Managed Hosts List + Selected Host Detail Workbench.
	hostsCard := buildHostsCard(snap, eng)

	// Card 3: Audit Trail.
	auditCard := buildAuditCard(snap, isSettings)

	if isSettings {
		root := sdui.Column("ssh-settings-root", 14,
			overviewCard,
			hostsCard,
			auditCard,
		)
		return &sdui.UIResponse{Root: &root}
	}

	// Full-page Workbench View (`/ssh`).
	agentKpi := sdui.Bi("未检测到", "Unavailable")
	agentKpiTone := sdui.ToneWarning
	if snap.LocalEnv.AgentAvailable {
		agentKpi = sdui.Bi(fmt.Sprintf("%d 把密钥", snap.LocalEnv.AgentKeyCount), fmt.Sprintf("%d Keys", snap.LocalEnv.AgentKeyCount))
		agentKpiTone = sdui.ToneSuccess
	}
	root := sdui.Column("ssh-page-root", 16,
		sdui.PageHeader(
			"ssh-hdr",
			sdui.Bi("SSH 远程开发", "SSH Remote Dev"),
			sdui.Bi("集中管理远程开发主机、多端口加密隧道、远端工具链体检与 mycode-serve 无头服务", "Manage remote dev machines, multi-port encrypted tunnels, toolchain diagnostics, and headless mycode-serve"),
			sdui.ButtonL("ssh-hdr-import", sdui.Bi("导入 ~/.ssh/config", "Import Config"), "secondary", "import_ssh_config"),
			sdui.ButtonL("ssh-hdr-add", sdui.Bi("新建主机", "New Host"), "primary", "open_new_host_form"),
		),
		sdui.Grid("ssh-kpis", 3, 12,
			sdui.KpiL("ssh-kpi-hosts", sdui.Bi("远程主机", "Remote Hosts"), fmt.Sprintf("%d", len(snap.Hosts)), sdui.Bi(fmt.Sprintf("已探测在线 %d 台", reachableCount), fmt.Sprintf("%d online", reachableCount)), sdui.ToneAccent),
			sdui.KpiL("ssh-kpi-tunnels", sdui.Bi("活跃加密隧道", "Active Tunnels"), fmt.Sprintf("%d", activeTunnelCount), sdui.Bi("本地 127.0.0.1 端口映射", "Loopback 127.0.0.1 forwards"), sdui.ToneSuccess),
			sdui.KpiL("ssh-kpi-agent", sdui.Bi("SSH Agent", "SSH Agent"), agentKpi, sdui.Bi(fmt.Sprintf("发现 %d 个本地私钥", len(snap.LocalEnv.LocalKeys)), fmt.Sprintf("%d local keys", len(snap.LocalEnv.LocalKeys))), agentKpiTone),
		),
		overviewCard,
		hostsCard,
		auditCard,
	)
	return &sdui.UIResponse{Root: &root}
}

func buildHostEditorForm(snap EngineSnapshot) sdui.UINode {
	var editing HostEntry
	isEdit := false
	if snap.EditingHostID != "" {
		for _, h := range snap.Hosts {
			if h.ID == snap.EditingHostID {
				editing = h.Normalized()
				isEdit = true
				break
			}
		}
	}
	portVal := "22"
	servePortVal := fmt.Sprintf("%d", defaultServePort)
	serveDirVal := defaultRemoteDir
	authIdx := 0
	if isEdit {
		portVal = fmt.Sprintf("%d", editing.Port)
		servePortVal = fmt.Sprintf("%d", editing.RemoteServePort)
		serveDirVal = editing.RemoteServeDir
		if editing.Auth == "key" {
			authIdx = 1
		}
	}
	title := sdui.Bi("新建远程开发机", "Add Remote Dev Host")
	if isEdit {
		title = sdui.Bi("编辑主机 · "+editing.Name, "Edit Host · "+editing.Name)
	}
	keyHint := "~/.ssh/id_ed25519"
	if len(snap.LocalEnv.LocalKeys) > 0 {
		keyHint = snap.LocalEnv.LocalKeys[0]
	}

	return sdui.Inset("ssh-host-form",
		sdui.TextL("ssh-form-title", title, 13, "semibold", false, ""),
		sdui.Grid("ssh-form-g1", 2, 10,
			sdui.InputL("ssh-f-name", "host_name", sdui.Bi("显示名称 / 别名", "Display Name / Alias"), sdui.Bi("例如 gpu-dev-01", "e.g. gpu-dev-01"), editing.Name),
			sdui.InputL("ssh-f-addr", "host_addr", sdui.Bi("主机地址（IP 或域名）", "Host / IP / Alias"), sdui.Bi("例如 100.64.0.12 或 dev.example.com", "e.g. 100.64.0.12"), editing.Host),
		),
		sdui.Grid("ssh-form-g2", 2, 10,
			sdui.InputL("ssh-f-user", "host_user", sdui.Bi("登录用户名", "Username"), sdui.Bi("例如 ubuntu / root / dev", "e.g. ubuntu"), editing.User),
			sdui.InputL("ssh-f-port", "host_port", sdui.Bi("SSH 端口", "SSH Port"), "22", portVal),
		),
		sdui.Grid("ssh-form-g3", 2, 10,
			sdui.InputL("ssh-f-pj", "host_proxyjump", sdui.Bi("跳板机 ProxyJump（可选）", "ProxyJump (optional)"), sdui.Bi("例如 ops@bastion.internal:22", "e.g. ops@bastion:22"), editing.ProxyJump),
			sdui.InputL("ssh-f-wd", "host_workdir", sdui.Bi("默认工作目录（可选）", "Default WorkDir (optional)"), sdui.Bi("例如 ~/projects/mycode", "e.g. ~/projects"), editing.RemoteWorkDir),
		),
		sdui.Row("ssh-form-auth-row", 12, "between", "center",
			sdui.TextL("ssh-form-auth-lbl", sdui.Bi("认证方式", "Authentication"), 12.5, "medium", false, ""),
			sdui.Segmented("ssh-f-auth", "host_auth_idx", []any{
				sdui.Bi("SSH Agent", "SSH Agent"),
				sdui.Bi("私钥文件", "Key File"),
			}, authIdx, "noop_auth_mode"),
		),
		sdui.Grid("ssh-form-g4", 2, 10,
			sdui.InputL("ssh-f-key", "host_identity", sdui.Bi("私钥文件路径（可选）", "IdentityFile Path (optional)"), keyHint, editing.IdentityFile),
			sdui.InputL("ssh-f-notes", "host_notes", sdui.Bi("标签 / 备注（可选）", "Notes (optional)"), sdui.Bi("例如 A100 训练机 · 内网", "e.g. Staging API box"), editing.Notes),
		),
		sdui.Grid("ssh-form-g5", 2, 10,
			sdui.InputL("ssh-f-sdir", "host_servedir", sdui.Bi("远端 mycode-serve 目录", "Remote mycode-serve Dir"), defaultRemoteDir, serveDirVal),
			sdui.InputL("ssh-f-sport", "host_serve_port", sdui.Bi("远端 mycode-serve 端口", "Remote mycode-serve Port"), "9420", servePortVal),
		),
		switchRow(
			"ssh-f-fwd-agent",
			"host_forward_agent",
			sdui.Bi("启用 Agent 转发（ForwardAgent）", "Enable Agent Forwarding (ForwardAgent)"),
			sdui.Bi("允许在远端开发机内复用本机 SSH Agent 拉取 Git 仓库。", "Allows git/ssh inside the remote host to reuse your local SSH Agent."),
			editing.ForwardAgent,
			"noop_fwd_agent",
		),
		sdui.Row("ssh-form-btns", 8, "end", "center",
			sdui.ButtonL("ssh-btn-cancel-form", sdui.Bi("取消", "Cancel"), "ghost", "cancel_host_form"),
			sdui.ButtonL("ssh-btn-save-form", sdui.Bi("保存主机", "Save Host"), "primary", "save_host_form"),
		),
	)
}

func buildHostsCard(snap EngineSnapshot, eng *sshEngine) sdui.UINode {
	children := make([]sdui.UINode, 0, len(snap.Hosts)+4)

	if len(snap.Hosts) == 0 {
		children = append(children, sdui.EmptyState(
			"ssh-hosts-empty",
			sdui.Bi("暂未配置 SSH 远程开发机", "No SSH remote dev hosts yet"),
			sdui.Bi("可在上方快速输入 user@host:22 添加，或一键导入本机 ~/.ssh/config", "Quick-add user@host:22 above or import hosts from ~/.ssh/config"),
			sdui.ButtonL("ssh-empty-import", sdui.Bi("导入 ~/.ssh/config", "Import ~/.ssh/config"), "secondary", "import_ssh_config"),
			sdui.ButtonL("ssh-empty-new", sdui.Bi("高级表单添加", "Add with Form"), "primary", "open_new_host_form"),
		))
		return tonalCard(
			"ssh-hosts-card",
			sdui.Bi("远程开发主机", "Remote Dev Hosts"),
			sdui.Bi("点击主机展开环境体检、多端口转发规则与 mycode-serve 托管面板", "Select a host to inspect toolchain health, port forwards, and mycode-serve"),
			"0",
			sdui.ToneNeutral,
			children...,
		)
	}

	var selectedHost *HostEntry
	for idx := range snap.Hosts {
		h := snap.Hosts[idx]
		isSelected := h.ID == snap.SelectedHostID
		if isSelected {
			cp := h
			selectedHost = &cp
		}

		probe, hasProbe := snap.Probes[h.ID]
		activeCount := eng.tunnels.HostActiveCount(h.ID)

		stBadge := sdui.Bi("未探测", "Not probed")
		stTone := sdui.ToneNeutral
		if hasProbe {
			if probe.Reachable {
				stBadge = sdui.Bi(fmt.Sprintf("在线 · %dms", probe.LatencyMs), fmt.Sprintf("Online · %dms", probe.LatencyMs))
				stTone = sdui.ToneSuccess
			} else {
				stBadge = sdui.Bi("连接失败", "Unreachable")
				stTone = sdui.ToneDanger
			}
		}

		metaBadges := []sdui.UINode{
			sdui.TextL(fmt.Sprintf("ssh-h-name-%d", idx), h.Name, 13, "semibold", false, ""),
			sdui.BadgeL(fmt.Sprintf("ssh-h-st-%d", idx), stBadge, stTone),
		}
		if hasProbe && probe.Reachable && probe.OS != "" {
			metaBadges = append(metaBadges, sdui.BadgeL(fmt.Sprintf("ssh-h-os-%d", idx), probe.OS+"/"+probe.Arch, sdui.ToneNeutral))
		}
		if h.ProxyJump != "" {
			metaBadges = append(metaBadges, sdui.BadgeL(fmt.Sprintf("ssh-h-pj-%d", idx), "via "+h.ProxyJump, sdui.ToneNeutral))
		}
		if activeCount > 0 {
			metaBadges = append(metaBadges, sdui.BadgeL(
				fmt.Sprintf("ssh-h-tun-%d", idx),
				sdui.Bi(fmt.Sprintf("%d 隧道", activeCount), fmt.Sprintf("%d tunnels", activeCount)),
				sdui.ToneAccent,
			))
		}

		subParts := []string{h.DisplayEndpoint()}
		if h.RemoteWorkDir != "" {
			subParts = append(subParts, h.RemoteWorkDir)
		}
		if h.Notes != "" {
			subParts = append(subParts, h.Notes)
		}

		selBtnVariant := "ghost"
		selBtnLabel := sdui.Bi("管理", "Manage")
		if isSelected {
			selBtnVariant = "accent"
			selBtnLabel = sdui.Bi("当前选中", "Selected")
		}

		children = append(children, sdui.Inset(fmt.Sprintf("ssh-host-item-%d", idx),
			sdui.Row(fmt.Sprintf("ssh-host-row-%d", idx), 10, "between", "center",
				sdui.UINode{
					ID:    fmt.Sprintf("ssh-host-left-%d", idx),
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 4},
					Children: []sdui.UINode{
						sdui.UINode{
							ID:       fmt.Sprintf("ssh-host-title-row-%d", idx),
							Kind:     sdui.NodeRow,
							Props:    map[string]any{"gap": 6, "align": "center", "wrap": true},
							Children: metaBadges,
						},
						sdui.UINode{
							ID:    fmt.Sprintf("ssh-host-sub-%d", idx),
							Kind:  sdui.NodeText,
							Props: map[string]any{"text": strings.Join(subParts, " · "), "size": 11.5, "mono": true, "muted": true},
						},
					},
				},
				sdui.UINode{
					ID:    fmt.Sprintf("ssh-host-acts-%d", idx),
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 6, "align": "center", "fit_content": true, "wrap": true},
					Children: []sdui.UINode{
						sdui.ButtonL(fmt.Sprintf("ssh-h-sel-%d", idx), selBtnLabel, selBtnVariant, "select_host:"+h.ID),
						sdui.ButtonL(fmt.Sprintf("ssh-h-probe-%d", idx), sdui.Bi("诊断", "Probe"), "secondary", "probe_host:"+h.ID),
						sdui.ButtonL(fmt.Sprintf("ssh-h-term-%d", idx), sdui.Bi("终端", "Terminal"), "secondary", "open_terminal:"+h.ID),
						sdui.ButtonL(fmt.Sprintf("ssh-h-edit-%d", idx), sdui.Bi("编辑", "Edit"), "ghost", "edit_host:"+h.ID),
						sdui.ButtonL(fmt.Sprintf("ssh-h-rm-%d", idx), sdui.Bi("移除", "Remove"), "danger_compact", "remove_host:"+h.ID),
					},
				},
			),
		))
	}

	if selectedHost != nil {
		children = append(children, sdui.Divider("ssh-div-detail"))
		children = append(children, buildSelectedHostDetail(*selectedHost, snap, eng))
	}

	return tonalCard(
		"ssh-hosts-card",
		sdui.Bi("远程开发主机", "Remote Dev Hosts"),
		sdui.Bi("支持一键诊断环境、多端口加密转发、mycode-serve 托管与本机终端直连", "Probe remote environments, forward multiple ports, deploy mycode-serve, or launch a local terminal"),
		fmt.Sprintf("%d", len(snap.Hosts)),
		sdui.ToneAccent,
		children...,
	)
}

func buildSelectedHostDetail(h HostEntry, snap EngineSnapshot, eng *sshEngine) sdui.UINode {
	tunnelCount := len(h.Tunnels)
	tabOpts := []any{
		sdui.Bi("环境体检", "Environment"),
		sdui.Bi(fmt.Sprintf("端口转发 (%d)", tunnelCount), fmt.Sprintf("Port Forwards (%d)", tunnelCount)),
		sdui.Bi("mycode-serve 托管", "mycode-serve"),
	}
	tabIdx := snap.DetailTab
	if tabIdx < 0 || tabIdx > 2 {
		tabIdx = 0
	}

	var body sdui.UINode
	switch tabIdx {
	case 1:
		body = buildHostTunnelsPanel(h, eng)
	case 2:
		body = buildHostServePanel(h, snap, eng)
	default:
		body = buildHostEnvPanel(h, snap)
	}

	return sdui.Column("ssh-detail-wrap", 10,
		sdui.Row("ssh-detail-hdr", 10, "between", "center",
			sdui.UINode{
				ID:    "ssh-detail-title-col",
				Kind:  sdui.NodeColumn,
				Props: map[string]any{"grow": true, "gap": 2},
				Children: []sdui.UINode{
					sdui.TextL("ssh-detail-t", sdui.Bi("主机控制台 · "+h.Name, "Host Console · "+h.Name), 13.5, "semibold", false, ""),
					sdui.UINode{
						ID:    "ssh-detail-ep",
						Kind:  sdui.NodeText,
						Props: map[string]any{"text": h.DisplayEndpoint(), "size": 11.5, "mono": true, "muted": true},
					},
				},
			},
			sdui.Segmented("ssh-detail-tabs", "detail_tab_idx", tabOpts, tabIdx, "set_detail_tab"),
		),
		body,
	)
}

func buildHostEnvPanel(h HostEntry, snap EngineSnapshot) sdui.UINode {
	probe, hasProbe := snap.Probes[h.ID]
	sshCmd, _ := h.BuildInteractiveSSHCommand()

	if !hasProbe {
		return sdui.Inset("ssh-env-unprobed",
			sdui.Column("ssh-env-unprobed-col", 8,
				sdui.TextL("ssh-env-unprobed-t", sdui.Bi("尚未对 "+h.Name+" 运行环境体检", "No checkup run for "+h.Name+" yet"), 13, "medium", false, ""),
				sdui.TextL("ssh-env-unprobed-d", sdui.Bi("单次 SSH 往返即可获取远端 OS/架构、CPU/内存/磁盘、开发工具链（git/docker/go/node/python3/claude/codex）与 mycode-serve 状态。", "A single SSH round-trip inspects OS/arch, CPU/RAM/disk, dev toolchains, and mycode-serve."), 11.5, "", true, ""),
				sdui.Row("ssh-env-unprobed-acts", 8, "start", "center",
					sdui.ButtonL("ssh-btn-run-probe", sdui.Bi("立即环境体检", "Run Environment Checkup"), "primary", "probe_host:"+h.ID),
					sdui.ButtonL("ssh-btn-copy-cmd0", sdui.Bi("复制 SSH 命令", "Copy SSH Command"), "secondary", "copy_ssh_cmd:"+h.ID),
				),
			),
		)
	}

	if !probe.Reachable {
		return sdui.Inset("ssh-env-err",
			sdui.Column("ssh-env-err-col", 8,
				sdui.Row("ssh-env-err-hdr", 8, "between", "center",
					sdui.TextL("ssh-env-err-t", sdui.Bi("SSH 连接失败", "SSH Connection Failed"), 13, "semibold", false, sdui.ToneDanger),
					sdui.BadgeL("ssh-env-err-b", sdui.Bi(fmt.Sprintf("%dms", probe.LatencyMs), fmt.Sprintf("%dms", probe.LatencyMs)), sdui.ToneDanger),
				),
				sdui.UINode{
					ID:    "ssh-env-err-msg",
					Kind:  sdui.NodeText,
					Props: map[string]any{"text": probe.Error, "size": 11.5, "mono": true, "muted": false},
					Tone:  sdui.ToneDanger,
				},
				sdui.Row("ssh-env-err-acts", 8, "start", "center",
					sdui.ButtonL("ssh-btn-retry-probe", sdui.Bi("重试诊断", "Retry Probe"), "secondary", "probe_host:"+h.ID),
					sdui.ButtonL("ssh-btn-copy-cmd1", sdui.Bi("复制 SSH 命令", "Copy SSH Command"), "ghost", "copy_ssh_cmd:"+h.ID),
				),
			),
		)
	}

	memText := "-"
	if probe.MemTotalMB > 0 {
		if probe.MemUsedMB > 0 {
			memText = fmt.Sprintf("%.1f / %.1f GB", float64(probe.MemUsedMB)/1024.0, float64(probe.MemTotalMB)/1024.0)
		} else {
			memText = fmt.Sprintf("%.1f GB", float64(probe.MemTotalMB)/1024.0)
		}
	}
	cpuMem := fmt.Sprintf("%d cores · %s", probe.CPUCores, memText)
	if probe.CPUCores == 0 {
		cpuMem = memText
	}

	toolRows := make([][]any, 0, len(probedToolNames))
	for _, ti := range sortedToolInfos(probe.Tools) {
		stCell := map[string]any{"text": sdui.Bi("未安装", "Missing"), "badge": true, "tone": string(sdui.ToneNeutral)}
		verText := "-"
		if ti.Installed {
			stCell = map[string]any{"text": sdui.Bi("已就绪", "Ready"), "badge": true, "tone": string(sdui.ToneSuccess)}
			if ti.Version != "" {
				verText = ti.Version
			} else {
				verText = "installed"
			}
		}
		toolRows = append(toolRows, []any{
			map[string]any{"text": ti.Name, "mono": true, "weight": "medium"},
			map[string]any{"text": verText, "mono": true, "muted": !ti.Installed},
			stCell,
		})
	}

	return sdui.Column("ssh-env-ok", 10,
		sdui.Inset("ssh-env-specs",
			sdui.KeyValueL("ssh-kv-os", sdui.Bi("系统平台", "Platform"), fmt.Sprintf("%s/%s · %s", probe.OS, probe.Arch, firstNonEmpty(probe.Kernel, probe.Hostname)), true, sdui.ToneNeutral, false),
			sdui.KeyValueL("ssh-kv-cpu", sdui.Bi("CPU / 内存", "CPU / Memory"), cpuMem, true, sdui.ToneNeutral, true),
			sdui.KeyValueL("ssh-kv-disk", sdui.Bi("主目录磁盘", "Home Disk"), firstNonEmpty(probe.DiskFree, "-"), true, sdui.ToneNeutral, true),
			sdui.KeyValueL("ssh-kv-load", sdui.Bi("系统负载 / 延迟", "Load / Latency"), fmt.Sprintf("%s · %dms", firstNonEmpty(probe.LoadAvg, "-"), probe.LatencyMs), true, sdui.ToneSuccess, true),
		),
		sdui.DataTableL(
			"ssh-tools-table",
			[]any{sdui.Bi("开发工具", "Dev Tool"), sdui.Bi("版本", "Version"), sdui.Bi("状态", "Status")},
			toolRows,
			map[string]any{
				"compact":        true,
				"column_weights": []float64{1.1, 1.4, 0.8},
				"column_aligns":  []string{"left", "left", "right"},
			},
		),
		sdui.Inset("ssh-cmd-preview",
			sdui.Row("ssh-cmd-row", 10, "between", "center",
				sdui.UINode{
					ID:    "ssh-cmd-txt",
					Kind:  sdui.NodeText,
					Props: map[string]any{"text": sshCmd, "size": 11, "mono": true, "muted": true, "grow": true},
				},
				sdui.UINode{
					ID:    "ssh-cmd-acts",
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 6, "align": "center", "fit_content": true},
					Children: []sdui.UINode{
						sdui.ButtonL("ssh-btn-copy-cmd", sdui.Bi("复制命令", "Copy"), "secondary", "copy_ssh_cmd:"+h.ID),
						sdui.ButtonL("ssh-btn-reprobe", sdui.Bi("重新检测", "Re-probe"), "ghost", "probe_host:"+h.ID),
					},
				},
			),
		),
	)
}

func buildHostTunnelsPanel(h HostEntry, eng *sshEngine) sdui.UINode {
	children := []sdui.UINode{
		sdui.Row("ssh-pf-presets", 6, "start", "center",
			sdui.TextL("ssh-pf-preset-lbl", sdui.Bi("常用快捷添加：", "Presets:"), 11.5, "medium", true, ""),
			sdui.ButtonL("ssh-pf-p3000", "+ Web :3000", "secondary", "preset_tunnel:"+h.ID+":Web:3000"),
			sdui.ButtonL("ssh-pf-p5173", "+ Vite :5173", "secondary", "preset_tunnel:"+h.ID+":Vite:5173"),
			sdui.ButtonL("ssh-pf-p8080", "+ API :8080", "secondary", "preset_tunnel:"+h.ID+":API:8080"),
			sdui.ButtonL("ssh-pf-p9420", "+ Serve :9420", "secondary", fmt.Sprintf("preset_tunnel:%s:MyCode Serve:%d", h.ID, h.Normalized().RemoteServePort)),
		),
		sdui.Inset("ssh-pf-add-box",
			sdui.Grid("ssh-pf-add-grid", 3, 8,
				sdui.InputL("ssh-pf-in-lbl", "pf_label", sdui.Bi("规则名称", "Label"), sdui.Bi("例如 前端服务", "e.g. Dev Server"), ""),
				sdui.InputL("ssh-pf-in-loc", "pf_local_port", sdui.Bi("本地端口（0=自动）", "Local Port (0=auto)"), "0", ""),
				sdui.InputL("ssh-pf-in-rem", "pf_remote_port", sdui.Bi("远端端口", "Remote Port"), "3000", ""),
			),
			sdui.Row("ssh-pf-add-act", 8, "end", "center",
				sdui.ButtonL("ssh-pf-btn-add", sdui.Bi("添加转发规则", "Add Forward Rule"), "primary", "add_tunnel:"+h.ID),
			),
		),
	}

	if len(h.Tunnels) == 0 {
		children = append(children, sdui.EmptyState(
			"ssh-pf-empty",
			sdui.Bi("该主机暂无端口转发规则", "No port forward rules for this host"),
			sdui.Bi("点击上方快捷预设或自定义添加本地加密隧道，即可在浏览器中直接访问远端服务", "Use a preset above or add a custom rule to securely map remote ports to 127.0.0.1"),
		))
	} else {
		for idx, rule := range h.Tunnels {
			st := eng.tunnels.Status(h.ID, rule.ID)
			localPortDisp := "auto"
			if st.Running && st.LocalPort > 0 {
				localPortDisp = fmt.Sprintf("%d", st.LocalPort)
			} else if rule.LocalPort > 0 {
				localPortDisp = fmt.Sprintf("%d", rule.LocalPort)
			}
			mappingText := fmt.Sprintf("127.0.0.1:%s → %s:%d", localPortDisp, firstNonEmpty(rule.RemoteHost, defaultRemoteTarget), rule.RemotePort)

			badge := sdui.Bi("已停止", "Stopped")
			badgeTone := sdui.ToneNeutral
			toggleLbl := sdui.Bi("开启隧道", "Start")
			toggleVar := "secondary"
			if st.Running {
				badge = sdui.Bi("转发中", "Active")
				badgeTone = sdui.ToneSuccess
				toggleLbl = sdui.Bi("断开", "Stop")
				toggleVar = "ghost"
			} else if st.LastError != "" {
				badge = sdui.Bi("异常断开", "Error")
				badgeTone = sdui.ToneDanger
			}

			acts := []sdui.UINode{
				sdui.BadgeL(fmt.Sprintf("ssh-pf-b-%d", idx), badge, badgeTone),
				sdui.ButtonL(fmt.Sprintf("ssh-pf-tog-%d", idx), toggleLbl, toggleVar, "toggle_tunnel:"+h.ID+":"+rule.ID),
			}
			if st.Running && st.LocalURL != "" {
				acts = append(acts,
					sdui.ButtonL(fmt.Sprintf("ssh-pf-open-%d", idx), sdui.Bi("打开", "Open"), "ghost", "open_tunnel_url:"+h.ID+":"+rule.ID),
					sdui.ButtonL(fmt.Sprintf("ssh-pf-copy-%d", idx), sdui.Bi("复制", "Copy"), "ghost", "copy_tunnel_url:"+h.ID+":"+rule.ID),
				)
			}
			acts = append(acts, sdui.ButtonL(fmt.Sprintf("ssh-pf-rm-%d", idx), sdui.Bi("删除", "Delete"), "danger_compact", "remove_tunnel:"+h.ID+":"+rule.ID))

			children = append(children, sdui.Inset(fmt.Sprintf("ssh-pf-row-box-%d", idx),
				sdui.Row(fmt.Sprintf("ssh-pf-row-%d", idx), 10, "between", "center",
					sdui.UINode{
						ID:    fmt.Sprintf("ssh-pf-info-%d", idx),
						Kind:  sdui.NodeColumn,
						Props: map[string]any{"grow": true, "gap": 2},
						Children: []sdui.UINode{
							sdui.TextL(fmt.Sprintf("ssh-pf-name-%d", idx), rule.Label, 12.5, "medium", false, ""),
							sdui.UINode{
								ID:    fmt.Sprintf("ssh-pf-map-%d", idx),
								Kind:  sdui.NodeText,
								Props: map[string]any{"text": mappingText, "size": 11.5, "mono": true, "muted": true},
							},
						},
					},
					sdui.UINode{
						ID:       fmt.Sprintf("ssh-pf-acts-%d", idx),
						Kind:     sdui.NodeRow,
						Props:    map[string]any{"gap": 6, "align": "center", "fit_content": true, "wrap": true},
						Children: acts,
					},
				),
			))
		}
	}

	return sdui.Column("ssh-pf-panel", 10, children...)
}

func buildHostServePanel(h HostEntry, snap EngineSnapshot, eng *sshEngine) sdui.UINode {
	norm := h.Normalized()
	probe, hasProbe := snap.Probes[h.ID]
	serveBin := strings.TrimRight(norm.RemoteServeDir, "/") + "/mycode-serve"

	depStatus := sdui.Bi("未知（请先探测或部署）", "Unknown (probe or deploy first)")
	depTone := sdui.ToneNeutral
	if hasProbe && probe.Reachable {
		if probe.ServeSHA256 != "" {
			depStatus = sdui.Bi("已部署 · "+shortSHA(probe.ServeSHA256), "Deployed · "+shortSHA(probe.ServeSHA256))
			depTone = sdui.ToneSuccess
		} else {
			depStatus = sdui.Bi("尚未部署", "Not deployed")
			depTone = sdui.ToneWarning
		}
	}

	runStatus := sdui.Bi("未运行", "Stopped")
	runTone := sdui.ToneNeutral
	if probe.ServeRunning {
		runStatus = sdui.Bi(fmt.Sprintf("运行中 · PID %d (127.0.0.1:%d)", probe.ServePID, norm.RemoteServePort), fmt.Sprintf("Running · PID %d (127.0.0.1:%d)", probe.ServePID, norm.RemoteServePort))
		runTone = sdui.ToneSuccess
	}

	children := []sdui.UINode{
		sdui.Inset("ssh-serve-status",
			sdui.KeyValueL("ssh-sv-path", sdui.Bi("远端安装路径", "Remote Binary"), serveBin, true, sdui.ToneNeutral, false),
			sdui.KeyValuePill("ssh-sv-dep", sdui.Bi("二进制部署状态", "Deployment"), depStatus, depTone, true),
			sdui.KeyValuePill("ssh-sv-run", sdui.Bi("后台服务状态", "Daemon State"), runStatus, runTone, true),
		),
		sdui.Row("ssh-serve-acts", 8, "start", "center",
			sdui.ButtonL("ssh-sv-btn-deploy", sdui.Bi("一键部署 / 更新", "Deploy / Update"), "primary", "deploy_serve:"+h.ID),
			sdui.ButtonL("ssh-sv-btn-start", sdui.Bi("启动服务", "Start Serve"), "secondary", "start_serve:"+h.ID),
			sdui.ButtonL("ssh-sv-btn-stop", sdui.Bi("停止服务", "Stop Serve"), "ghost", "stop_serve:"+h.ID),
			sdui.ButtonL("ssh-sv-btn-tun", sdui.Bi(fmt.Sprintf("转发 :%d", norm.RemoteServePort), fmt.Sprintf("Forward :%d", norm.RemoteServePort)), "secondary", "forward_serve:"+h.ID),
			sdui.ButtonL("ssh-sv-btn-log", sdui.Bi("查看日志", "Fetch Log"), "ghost", "fetch_serve_log:"+h.ID),
		),
		sdui.Collapsible(
			"ssh-serve-bin-adv",
			sdui.Bi("自定义本地 mycode-serve 二进制路径（可选）", "Custom Local mycode-serve Binary Path (optional)"),
			false,
			sdui.InputL(
				"ssh-in-serve-bin",
				"local_serve_bin",
				sdui.Bi("本地预编译二进制路径", "Local Binary Path"),
				sdui.Bi("留空自动匹配 bin/mycode-serve-<os>-<arch> 或 PATH", "Leave blank to auto-detect bin/mycode-serve-<os>-<arch> or PATH"),
				snap.LocalServeBin,
			),
			sdui.Row("ssh-sv-bin-save-row", 8, "end", "center",
				sdui.ButtonL("ssh-sv-bin-save", sdui.Bi("保存路径", "Save Path"), "secondary", "save_local_serve_bin"),
			),
		),
	}

	if logText := strings.TrimSpace(snap.ServeLogs[h.ID]); logText != "" {
		children = append(children, sdui.UINode{
			ID:   "ssh-serve-log-code",
			Kind: sdui.NodeCodeBlock,
			Props: map[string]any{
				"language": "log",
				"code":     logText,
			},
		})
	}
	return sdui.Column("ssh-serve-panel", 10, children...)
}

func buildAuditCard(snap EngineSnapshot, isSettings bool) sdui.UINode {
	limit := min(len(snap.Audit), 15)
	rows := make([][]any, 0, limit)
	for i := 0; i < limit; i++ {
		a := snap.Audit[i]
		tone := sdui.ToneSuccess
		switch strings.ToLower(a.Status) {
		case "error":
			tone = sdui.ToneDanger
		case "warn":
			tone = sdui.ToneWarning
		}
		rows = append(rows, []any{
			map[string]any{"text": a.Timestamp.Local().Format("15:04:05"), "mono": true, "muted": true},
			map[string]any{"text": a.Host, "weight": "medium"},
			map[string]any{"text": a.Action, "mono": true},
			map[string]any{"text": a.Detail, "muted": true},
			map[string]any{"text": strings.ToUpper(a.Status), "badge": true, "tone": string(tone)},
		})
	}

	acts := []sdui.UINode{}
	if len(snap.Audit) > 0 {
		acts = append(acts, sdui.ButtonL("ssh-btn-clear-audit", sdui.Bi("清空记录", "Clear Log"), "ghost", "clear_audit"))
	}
	if isSettings {
		acts = append(acts, sdui.ButtonL("ssh-btn-open-wb", sdui.Bi("打开完整工作台", "Open Workbench"), "ghost", "open_workbench"))
	}

	children := make([]sdui.UINode, 0, 2)
	if len(acts) > 0 {
		children = append(children, sdui.Row("ssh-audit-acts", 8, "start", "center", acts...))
	}
	children = append(children, sdui.DataTableL(
		"ssh-audit-table",
		[]any{
			sdui.Bi("时间", "Time"),
			sdui.Bi("主机", "Host"),
			sdui.Bi("操作", "Action"),
			sdui.Bi("详情", "Detail"),
			sdui.Bi("状态", "Status"),
		},
		rows,
		map[string]any{
			"compact":        isSettings,
			"column_weights": []float64{0.75, 1.0, 0.85, 1.8, 0.7},
			"column_aligns":  []string{"left", "left", "left", "left", "right"},
			"empty_title":    sdui.Bi("暂无 SSH 操作记录", "No SSH operations recorded yet"),
			"empty_subtitle": sdui.Bi("添加主机、导入配置、探测环境或开关加密隧道后，审计记录会实时显示在此", "Host probes, config imports, tunnel toggles, and deploys will appear here"),
		},
	))

	return tonalCard(
		"ssh-audit-card",
		sdui.Bi("连接与操作审计", "Connection & Activity Audit"),
		sdui.Bi("记录 SSH 探测、加密隧道启停、配置导入与远端服务部署轨迹", "Audit trail of host diagnostics, tunnels, imports, and remote service deploys"),
		fmt.Sprintf("%d", len(snap.Audit)),
		sdui.ToneNeutral,
		children...,
	)
}

func renderSSHInspector(snap EngineSnapshot, eng *sshEngine) *sdui.UIResponse {
	active := snap.ActiveTunnels
	kpiVal := sdui.Bi(fmt.Sprintf("%d 主机 · %d 隧道", len(snap.Hosts), len(active)), fmt.Sprintf("%d Hosts · %d Tunnels", len(snap.Hosts), len(active)))
	kpiTone := sdui.ToneNeutral
	if len(active) > 0 {
		kpiTone = sdui.ToneSuccess
	} else if len(snap.Hosts) > 0 {
		kpiTone = sdui.ToneAccent
	}

	hostNodes := make([]sdui.UINode, 0, len(snap.Hosts))
	for i, h := range snap.Hosts {
		p, ok := snap.Probes[h.ID]
		tone := sdui.ToneNeutral
		if ok {
			if p.Reachable {
				tone = sdui.ToneSuccess
			} else {
				tone = sdui.ToneDanger
			}
		}
		hostNodes = append(hostNodes, sdui.Inset(fmt.Sprintf("ssh-insp-h-%d", i),
			sdui.Row(fmt.Sprintf("ssh-insp-hr-%d", i), 8, "between", "center",
				sdui.UINode{
					ID:    fmt.Sprintf("ssh-insp-hi-%d", i),
					Kind:  sdui.NodeColumn,
					Props: map[string]any{"grow": true, "gap": 2},
					Children: []sdui.UINode{
						sdui.TextL(fmt.Sprintf("ssh-insp-hn-%d", i), h.Name, 12.5, "medium", false, tone),
						sdui.UINode{
							ID:    fmt.Sprintf("ssh-insp-he-%d", i),
							Kind:  sdui.NodeText,
							Props: map[string]any{"text": h.DisplayEndpoint(), "size": 11, "mono": true, "muted": true},
						},
					},
				},
				sdui.UINode{
					ID:    fmt.Sprintf("ssh-insp-ha-%d", i),
					Kind:  sdui.NodeRow,
					Props: map[string]any{"gap": 4, "align": "center", "fit_content": true},
					Children: []sdui.UINode{
						sdui.ButtonL(fmt.Sprintf("ssh-insp-ht-%d", i), sdui.Bi("终端", "Term"), "secondary", "open_terminal:"+h.ID),
						sdui.ButtonL(fmt.Sprintf("ssh-insp-hc-%d", i), sdui.Bi("复制", "Copy"), "ghost", "copy_ssh_cmd:"+h.ID),
					},
				},
			),
		))
	}
	if len(hostNodes) == 0 {
		hostNodes = append(hostNodes, sdui.EmptyState(
			"ssh-insp-empty",
			sdui.Bi("暂无远程开发机", "No SSH hosts"),
			sdui.Bi("点击下方打开工作台添加或导入主机", "Open Workbench to add or import SSH hosts"),
		))
	}

	tunnelRows := make([][]any, 0, len(active))
	for _, t := range active {
		tunnelRows = append(tunnelRows, []any{
			map[string]any{"text": t.Label, "weight": "medium"},
			map[string]any{"text": t.LocalURL, "mono": true},
		})
	}

	root := sdui.Column("ssh-insp-root", 12,
		sdui.KpiL("ssh-insp-kpi", sdui.Bi("SSH 远程开发", "SSH Remote Dev"), kpiVal, sdui.Bi("快速连终端 · 查看加密隧道", "Quick terminal & live tunnels"), kpiTone),
		sdui.Row("ssh-insp-acts", 8, "start", "center",
			sdui.ButtonL("ssh-insp-refresh", sdui.Bi("刷新", "Refresh"), "secondary", "refresh_env"),
			sdui.ButtonL("ssh-insp-open", sdui.Bi("打开工作台", "Workbench"), "ghost", "open_workbench"),
		),
		tonalCard(
			"ssh-insp-hosts",
			sdui.Bi("主机列表", "Hosts"),
			nil,
			fmt.Sprintf("%d", len(snap.Hosts)),
			sdui.ToneAccent,
			hostNodes...,
		),
		tonalCard(
			"ssh-insp-tunnels",
			sdui.Bi("活跃端口转发", "Active Forwards"),
			nil,
			fmt.Sprintf("%d", len(active)),
			sdui.ToneSuccess,
			sdui.DataTableL(
				"ssh-insp-t-table",
				[]any{sdui.Bi("规则", "Rule"), sdui.Bi("本地地址", "Local URL")},
				tunnelRows,
				map[string]any{
					"compact":        true,
					"column_weights": []float64{1.0, 1.5},
					"column_aligns":  []string{"left", "right"},
					"empty_title":    sdui.Bi("当前无活跃隧道", "No active tunnels"),
					"empty_subtitle": sdui.Bi("在设置页或工作台开启端口转发后会实时显示", "Start a port forward in Settings or Workbench"),
				},
			),
		),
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
