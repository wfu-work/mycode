package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func (u *customizePlugin) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	u.mu.RLock()
	cfg := u.cfg
	uiSt := u.ui
	u.mu.RUnlock()

	patches := cfg.buildPatches()

	var children []sdui.UINode
	if req.Kind != "settings" {
		children = append(children, sdui.PageHeader(
			"uc-hdr",
			sdui.Bi("界面定制", "UI Customize"),
			sdui.Bi("可视化定制 MyCode 全局强调色、品牌标识、侧边栏分区与新建对话欢迎页，实时热生效", "Customize MyCode accent themes, brand identity, sidebar layout, and welcome screen live"),
		))
	}

	pillText := sdui.Bi("默认外观", "Default Look")
	pillTone := sdui.ToneNeutral
	if len(patches) > 0 {
		pillText = sdui.Bi(fmt.Sprintf("已生效 %d 项", len(patches)), fmt.Sprintf("%d Active", len(patches)))
		pillTone = sdui.ToneSuccess
	}

	children = append(children, sdui.Row(
		"uc-top-nav", 10, "space-between", "center",
		fitRow(
			"uc-top-left", 0, "start", "center",
			sdui.Segmented(
				"uc-tab-seg",
				"uc_active_tab",
				[]any{
					sdui.Bi("品牌与主题", "Brand & Theme"),
					sdui.Bi("侧边栏定制", "Sidebar"),
					sdui.Bi("欢迎页定制", "Welcome"),
					sdui.Bi(fmt.Sprintf("生效清单 (%d)", len(patches)), fmt.Sprintf("Patches (%d)", len(patches))),
				},
				uiSt.ActiveTab,
				"switch_tab",
			),
		),
		fitRow(
			"uc-top-right", 8, "end", "center",
			sdui.StatusPillL("uc-status-pill", pillText, pillTone),
			sdui.UINode{
				ID:       "uc-reset-all",
				Kind:     sdui.NodeButton,
				ActionID: "reset_all",
				Props: map[string]any{
					"label":    sdui.Bi("恢复默认", "Reset All"),
					"variant":  "secondary",
					"icon":     "refresh",
					"disabled": len(patches) == 0,
				},
			},
		),
	))

	switch uiSt.ActiveTab {
	case 1:
		children = append(children, u.renderSidebarTab(cfg))
	case 2:
		children = append(children, u.renderWelcomeTab(cfg))
	case 3:
		children = append(children, u.renderPatchesTab(patches))
	default:
		children = append(children, u.renderBrandThemeTab(cfg, patches))
	}

	root := sdui.Column("ui-customize-root", 14, children...)
	return &sdui.UIResponse{Root: &root}
}

func (u *customizePlugin) renderBrandThemeTab(cfg customizeConfig, patches []sdui.UIPatch) sdui.UINode {
	preset := presetByID(cfg.AccentPreset)
	lHex, dHex := cfg.effectiveAccents()
	hexDelta := preset.DisplayHex
	if cfg.AccentPreset == "custom" {
		if lHex != "" {
			hexDelta = lHex
		} else {
			hexDelta = "Custom"
		}
	}

	brandVal := strings.TrimSpace(cfg.AppName)
	if brandVal == "" {
		brandVal = "MyCode"
	}
	footerDisp := strings.TrimSpace(cfg.FooterText)
	if footerDisp == "" {
		footerDisp = "本地服务"
	}

	k2Tone := sdui.ToneNeutral
	var k2Delta any = sdui.Bi("默认态", "Default")
	if len(patches) > 0 {
		k2Tone = sdui.ToneSuccess
		k2Delta = sdui.Bi("实时生效", "Live")
	}

	kpis := sdui.Grid(
		"uc-kpis", 3, 10,
		kpiCard(
			"uc-k1",
			sdui.Bi("当前强调色", "Accent Theme"),
			sdui.Bi(preset.NameZH, preset.NameEN),
			hexDelta,
			sdui.Bi("作用于开关、高亮、焦点框与链接", "Switches, badges, focus rings & links"),
			sdui.ToneAccent,
		),
		kpiCard(
			"uc-k2",
			sdui.Bi("已生效定制", "Active Overrides"),
			fmt.Sprintf("%d 项", len(patches)),
			k2Delta,
			sdui.Bi("开启安全模式可随时一键绕过", "Safe Mode bypasses all patches instantly"),
			k2Tone,
		),
		kpiCard(
			"uc-k3",
			sdui.Bi("品牌与底部标识", "Brand Identity"),
			truncateRunes(brandVal, 14),
			nil,
			sdui.Bi("左下角标识："+truncateRunes(footerDisp, 14), "Footer: "+truncateRunes(footerDisp, 14)),
			sdui.ToneNeutral,
		),
	)

	// Accent preset selector chips (instant hot-apply on click!)
	presetOpts := make([]any, 0, len(accentPresets))
	for _, p := range accentPresets {
		presetOpts = append(presetOpts, sdui.Bi(p.NameZH, p.NameEN))
	}

	customLightVal := cfg.AccentLight
	customDarkVal := cfg.AccentDark
	if cfg.AccentPreset != "custom" {
		customLightVal = lHex
		customDarkVal = dHex
	}

	themeCard := sdui.UINode{
		ID:   "uc-theme-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("全局主题强调色", "Global Accent Color"),
			"subtitle": sdui.Bi("点击下方色系芯片即可实时预览，同时保留浅色/深色高对比度护眼底色；也支持填写自定义 HEX 色值。", "Click any preset chip to apply live across switches, highlights, and links while keeping crisp monochrome surfaces."),
		},
		Children: []sdui.UINode{
			sdui.Select(
				"uc-accent-sel",
				"uc_accent_preset",
				sdui.Bi("精选主题色系（点击立即生效）", "Curated Accent Palettes (Live Apply)"),
				presetOpts,
				presetIndexByID(cfg.AccentPreset),
				"pick_accent",
			),
			sdui.Grid(
				"uc-hex-grid", 2, 12,
				sdui.UINode{
					ID:      "uc-hex-light",
					Kind:    sdui.NodeInput,
					BindKey: "uc_hex_light",
					Props: map[string]any{
						"label":       sdui.Bi("浅色模式强调色（HEX，可选）", "Light Mode Accent (HEX)"),
						"placeholder": "#007AFF",
						"value":       customLightVal,
					},
				},
				sdui.UINode{
					ID:      "uc-hex-dark",
					Kind:    sdui.NodeInput,
					BindKey: "uc_hex_dark",
					Props: map[string]any{
						"label":       sdui.Bi("深色模式强调色（HEX，可选）", "Dark Mode Accent (HEX)"),
						"placeholder": "#3D8BFF",
						"value":       customDarkVal,
					},
				},
			),
			sdui.Inset(
				"uc-scenarios-box",
				sdui.Row(
					"uc-scenarios-row", 10, "space-between", "center",
					sdui.Column(
						"uc-scen-copy", 2,
						sdui.TextL("uc-scen-t", sdui.Bi("一键场景预设", "One-Click Workspace Presets"), 12.5, "semibold", false, ""),
						sdui.TextL("uc-scen-s", sdui.Bi("快速套用极简专注或团队工作台风格，之后仍可逐项微调。", "Apply a curated visual layout in one click; tweak individual fields anytime."), 11.5, "regular", true, ""),
					),
					fitRow(
						"uc-scen-btns", 8, "end", "center",
						sdui.UINode{
							ID:       "uc-scen-zen",
							Kind:     sdui.NodeButton,
							ActionID: "apply_preset:zen",
							Props:    map[string]any{"label": sdui.Bi("极简禅模式", "Zen Minimal"), "variant": "secondary"},
						},
						sdui.UINode{
							ID:       "uc-scen-studio",
							Kind:     sdui.NodeButton,
							ActionID: "apply_preset:studio",
							Props:    map[string]any{"label": sdui.Bi("工作台模式", "Studio Mode"), "variant": "secondary"},
						},
					),
				),
			),
		},
	}

	brandCard := sdui.UINode{
		ID:   "uc-brand-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("品牌名称与底部状态文案", "Brand Title & Sidebar Footer"),
			"subtitle": sdui.Bi("自定义窗口标题与侧边栏左下角状态标识（留空恢复默认「MyCode」与「本地服务」，超长文本会自动省略防遮挡）。", "Customize window title and sidebar footer label (blank restores defaults; long labels clip cleanly)."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"uc-brand-grid", 2, 12,
				sdui.UINode{
					ID:      "uc-in-appname",
					Kind:    sdui.NodeInput,
					BindKey: "uc_app_name",
					Props: map[string]any{
						"label":       sdui.Bi("窗口品牌名称（留空默认 MyCode）", "App Window Title"),
						"placeholder": "例如：MyCode Studio",
						"value":       cfg.AppName,
					},
				},
				sdui.UINode{
					ID:      "uc-in-footer",
					Kind:    sdui.NodeInput,
					BindKey: "uc_footer_text",
					Props: map[string]any{
						"label":       sdui.Bi("侧栏左下角状态文案（建议 ≤ 10 字）", "Sidebar Footer Label"),
						"placeholder": "例如：本地引擎 / Studio（留空默认「本地服务」）",
						"value":       cfg.FooterText,
					},
				},
			),
			sdui.Row(
				"uc-brand-acts", 8, "end", "center",
				sdui.UINode{
					ID:       "uc-brand-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_brand",
					Props:    map[string]any{"label": sdui.Bi("应用品牌与主题", "Apply Brand & Theme"), "variant": "accent", "icon": "check_circle"},
				},
			),
		},
	}

	return sdui.Column("uc-brand-tab", 12, kpis, themeCard, brandCard)
}

func (u *customizePlugin) renderSidebarTab(cfg customizeConfig) sdui.UINode {
	sectionsCard := sdui.UINode{
		ID:   "uc-sb-sec-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("侧边栏分区显隐与重命名", "Sidebar Sections Visibility & Labels"),
			"subtitle": sdui.Bi("按个人工作流精简侧栏分区或自定义分区标题，保存后左侧边栏立即更新。", "Hide unused sidebar sections or customize their display titles live."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"uc-sb-proj-grid", 2, 12,
				sdui.UINode{
					ID:      "uc-sb-ren-proj",
					Kind:    sdui.NodeInput,
					BindKey: "uc_ren_projects",
					Props: map[string]any{
						"label":       sdui.Bi("「项目」分区自定义名称", "Projects Section Title"),
						"placeholder": "默认：项目（例如：工作空间 / 仓库）",
						"value":       cfg.RenameProjects,
					},
				},
				sdui.UINode{
					ID:      "uc-sb-ren-chats",
					Kind:    sdui.NodeInput,
					BindKey: "uc_ren_chats",
					Props: map[string]any{
						"label":       sdui.Bi("「对话」分区自定义名称", "Chats Section Title"),
						"placeholder": "默认：对话（例如：快速会话）",
						"value":       cfg.RenameChats,
					},
				},
			),
			{
				ID:      "uc-sb-ren-pinned",
				Kind:    sdui.NodeInput,
				BindKey: "uc_ren_pinned",
				Props: map[string]any{
					"label":       sdui.Bi("「置顶」分区自定义名称", "Pinned Section Title"),
					"placeholder": "默认：置顶（例如：星标会话）",
					"value":       cfg.RenamePinned,
				},
			},
			switchRow(
				"uc-sb-hide-chats",
				"uc_hide_chats",
				sdui.Bi("隐藏独立「对话」分区", "Hide standalone Chats section"),
				sdui.Bi("仅使用项目目录会话时开启，减少侧栏底部重复列表", "Keep the sidebar focused strictly on project repositories"),
				cfg.HideChats,
			),
			switchRow(
				"uc-sb-hide-pinned",
				"uc_hide_pinned",
				sdui.Bi("隐藏「置顶」分区", "Hide Pinned section"),
				sdui.Bi("关闭后不再在侧栏顶部单独展示置顶会话区", "Hide pinned threads block at the top of the sidebar"),
				cfg.HidePinned,
			),
			switchRow(
				"uc-sb-hide-proj",
				"uc_hide_projects",
				sdui.Bi("隐藏「项目」分区", "Hide Projects section"),
				sdui.Bi("仅使用轻量对话模式时可隐藏项目目录树", "Hide the repository tree when using quick chats only"),
				cfg.HideProjects,
			),
		},
	}

	navCard := sdui.UINode{
		ID:   "uc-sb-nav-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("侧栏顶部快捷导航", "Sidebar Top Navigation"),
			"subtitle": sdui.Bi("自定义顶部入口文案或收起不常用的快捷入口（设置与插件中心受安全保护始终可访问）。", "Rename top navigation entries or hide optional plugin shortcuts."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"uc-sb-nav-grid", 2, 12,
				sdui.UINode{
					ID:      "uc-sb-nav-new",
					Kind:    sdui.NodeInput,
					BindKey: "uc_ren_new_chat",
					Props: map[string]any{
						"label":       sdui.Bi("「新对话」按钮文案", "New Chat Button Label"),
						"placeholder": "默认：新对话（例如：新建任务）",
						"value":       cfg.RenameNewChat,
					},
				},
				sdui.UINode{
					ID:      "uc-sb-nav-plug",
					Kind:    sdui.NodeInput,
					BindKey: "uc_ren_plugins",
					Props: map[string]any{
						"label":       sdui.Bi("「插件中心」按钮文案", "Plugin Center Label"),
						"placeholder": "默认：插件中心（例如：扩展市场）",
						"value":       cfg.RenamePlugins,
					},
				},
			),
			switchRow(
				"uc-sb-hide-sched",
				"uc_hide_scheduled",
				sdui.Bi("隐藏侧栏「定时任务」入口", "Hide Scheduled Tasks shortcut"),
				sdui.Bi("隐藏后仍可通过 ⌘K 命令面板或设置页访问定时任务", "Still accessible via ⌘K Command Palette or Settings"),
				cfg.HideScheduled,
			),
			sdui.Row(
				"uc-sb-save-row", 8, "end", "center",
				sdui.UINode{
					ID:       "uc-sb-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_sidebar",
					Props:    map[string]any{"label": sdui.Bi("应用侧边栏定制", "Apply Sidebar Changes"), "variant": "accent", "icon": "check_circle"},
				},
			),
		},
	}

	return sdui.Column("uc-sidebar-tab", 12, sectionsCard, navCard)
}

func (u *customizePlugin) renderWelcomeTab(cfg customizeConfig) sdui.UINode {
	heroCard := sdui.UINode{
		ID:   "uc-wel-hero-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("新建对话欢迎页布局", "Welcome Screen Layout"),
			"subtitle": sdui.Bi("定制每次点击「新对话」时中央画布显示的标题、副标题以及是否展示快捷提示与快捷键条。", "Personalize the blank new-chat canvas greeting and minimal Zen toggles."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"uc-wel-text-grid", 2, 12,
				sdui.UINode{
					ID:      "uc-wel-title",
					Kind:    sdui.NodeInput,
					BindKey: "uc_wel_title",
					Props: map[string]any{
						"label":       sdui.Bi("欢迎页主标题（留空使用智能默认）", "Welcome Heading"),
						"placeholder": "例如：今天想构建什么？",
						"value":       cfg.WelcomeTitle,
					},
				},
				sdui.UINode{
					ID:      "uc-wel-sub",
					Kind:    sdui.NodeInput,
					BindKey: "uc_wel_subtitle",
					Props: map[string]any{
						"label":       sdui.Bi("欢迎页副标题（留空使用系统说明）", "Welcome Subtitle"),
						"placeholder": "例如：直接描述需求，支持跨仓库修改与自动验证",
						"value":       cfg.WelcomeSubtitle,
					},
				},
			),
			switchRow(
				"uc-wel-hide-prompts",
				"uc_hide_prompts",
				sdui.Bi("隐藏 4 张快捷提示卡片（极简禅模式）", "Hide starter prompt cards (Zen Mode)"),
				sdui.Bi("开启后新建对话画布仅保留标题与输入框，视野更纯净", "Show only the heading and prompt composer on new tabs"),
				cfg.HidePrompts,
			),
			switchRow(
				"uc-wel-hide-keys",
				"uc_hide_shortcuts",
				sdui.Bi("隐藏底部快捷键提示条（⌘K / ⌃` / ⌘D）", "Hide bottom keyboard shortcut hints"),
				sdui.Bi("熟悉常用快捷键后可隐藏底部键帽提示", "Remove keycap hints below the prompt cards"),
				cfg.HideShortcuts,
			),
		},
	}

	promptsCard := sdui.UINode{
		ID:   "uc-wel-prompts-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("自定义 2×2 快捷提示词卡片", "Custom 2×2 Starter Prompts"),
			"subtitle": sdui.Bi("将高频开发指令固定到新建对话首页，点击卡片即可一键填入输入框（留空保持默认文案）。", "Pin your 4 most-used prompts to every new chat screen (leave blank for defaults)."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"uc-wel-p-grid1", 2, 12,
				sdui.UINode{
					ID:      "uc-wel-p1",
					Kind:    sdui.NodeInput,
					BindKey: "uc_prompt_1",
					Props: map[string]any{
						"label":       sdui.Bi("快捷卡片 #1（蓝色盾牌）", "Prompt Card #1"),
						"placeholder": "例如：审查当前未提交改动并检查边界风险",
						"value":       cfg.Prompt1,
					},
				},
				sdui.UINode{
					ID:      "uc-wel-p2",
					Kind:    sdui.NodeInput,
					BindKey: "uc_prompt_2",
					Props: map[string]any{
						"label":       sdui.Bi("快捷卡片 #2（琥珀放大镜）", "Prompt Card #2"),
						"placeholder": "例如：梳理本仓库核心架构与调用链路",
						"value":       cfg.Prompt2,
					},
				},
			),
			sdui.Grid(
				"uc-wel-p-grid2", 2, 12,
				sdui.UINode{
					ID:      "uc-wel-p3",
					Kind:    sdui.NodeInput,
					BindKey: "uc_prompt_3",
					Props: map[string]any{
						"label":       sdui.Bi("快捷卡片 #3（翡翠扳手）", "Prompt Card #3"),
						"placeholder": "例如：运行全量单测并定位修复失败用例",
						"value":       cfg.Prompt3,
					},
				},
				sdui.UINode{
					ID:      "uc-wel-p4",
					Kind:    sdui.NodeInput,
					BindKey: "uc_prompt_4",
					Props: map[string]any{
						"label":       sdui.Bi("快捷卡片 #4（紫罗兰星标）", "Prompt Card #4"),
						"placeholder": "例如：为本次改动生成结构化 PR 说明与变更日志",
						"value":       cfg.Prompt4,
					},
				},
			),
			sdui.Row(
				"uc-wel-save-row", 8, "end", "center",
				sdui.UINode{
					ID:       "uc-wel-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_welcome",
					Props:    map[string]any{"label": sdui.Bi("应用欢迎页定制", "Apply Welcome Changes"), "variant": "accent", "icon": "check_circle"},
				},
			),
		},
	}

	return sdui.Column("uc-welcome-tab", 12, heroCard, promptsCard)
}

func (u *customizePlugin) renderPatchesTab(patches []sdui.UIPatch) sdui.UINode {
	rows := make([][]any, 0, len(patches))
	for _, p := range patches {
		opLbl, opTone := formatPatchOp(p.Op)
		rows = append(rows, []any{
			map[string]any{"text": p.ID, "mono": true, "weight": "medium"},
			map[string]any{"text": strings.TrimPrefix(p.Target, "v1:"), "mono": true, "muted": true},
			map[string]any{"text": opLbl, "badge": true, "tone": string(opTone)},
			map[string]any{"text": p.Description},
		})
	}

	return sdui.CardL(
		"uc-patches-card",
		sdui.Bi("当前生效的声明式 UI 补丁", "Active Declarative UI Patches"),
		sdui.Bi("所有定制均通过受保护的 Arc UI Patch 协议热注入宿主；在「插件中心」开启安全模式或点击右上角「恢复默认」即可瞬间还原。", "Every customization compiles to validated Arc UIPatch rules. Enable Safe Mode or click Reset All to restore defaults anytime."),
		fmt.Sprintf("%d", len(patches)),
		sdui.ToneAccent,
		sdui.DataTableL(
			"uc-patches-table",
			[]any{
				sdui.Bi("补丁 ID", "Patch ID"),
				sdui.Bi("目标区域", "Target"),
				sdui.Bi("操作类型", "Operation"),
				sdui.Bi("生效说明", "Effect"),
			},
			rows,
			map[string]any{
				"column_weights": []any{1.15, 1.0, 0.75, 1.8},
				"compact":        true,
				"empty_title":    sdui.Bi("当前为系统默认外观", "Using default MyCode appearance"),
				"empty_subtitle": sdui.Bi("前往「品牌与主题」「侧边栏定制」或「欢迎页定制」修改任意选项即可实时生效。", "Customize colors, sidebar labels, or welcome prompts in the tabs above to see live patches here."),
			},
		),
	)
}

func (u *customizePlugin) handleUIEvent(ctx context.Context, ev sdui.UIEvent) *sdui.UIResponse {
	viewReq := sdui.ViewRequest{ViewID: "settings:customize", Kind: "settings", Route: "customize"}
	var toast *sdui.ToastMessage
	refresh := false

	strVal := func(k string) string {
		if ev.FormValues == nil {
			return ""
		}
		if v, ok := ev.FormValues[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	intVal := func(k string, fallback int) int {
		if ev.FormValues == nil {
			return fallback
		}
		switch v := ev.FormValues[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case string:
			if x, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return x
			}
		}
		return fallback
	}
	boolVal := func(k string, fallback bool) bool {
		if ev.FormValues == nil {
			return fallback
		}
		if v, ok := ev.FormValues[k].(bool); ok {
			return v
		}
		return fallback
	}

	switch {
	case ev.ActionID == "switch_tab":
		idx := intVal("uc_active_tab", 0)
		if idx >= 0 && idx <= 3 {
			u.mu.Lock()
			u.ui.ActiveTab = idx
			u.mu.Unlock()
		}

	case ev.ActionID == "pick_accent":
		idx := intVal("uc_accent_preset", 0)
		if idx >= 0 && idx < len(accentPresets) {
			p := accentPresets[idx]
			u.mu.Lock()
			u.cfg.AccentPreset = p.ID
			if p.ID != "custom" {
				u.cfg.AccentLight = p.LightHex
				u.cfg.AccentDark = p.DarkHex
			}
			u.mu.Unlock()
			u.savePersisted(ctx)
			refresh = true
			toast = sdui.ToastBi("已切换主题强调色："+p.NameZH, "Accent theme switched to "+p.NameEN, sdui.ToneSuccess)
		}

	case ev.ActionID == "save_brand":
		rawL := strVal("uc_hex_light")
		rawD := strVal("uc_hex_dark")
		normL, okL := normalizeHex(rawL)
		normD, okD := normalizeHex(rawD)
		if !okL || !okD {
			toast = sdui.ToastBi("色值格式不正确，请使用 6 位十六进制颜色（如 #007AFF）", "Invalid hex color; use #RRGGBB format (e.g. #007AFF)", sdui.ToneWarning)
			break
		}
		u.mu.Lock()
		u.cfg.AppName = strVal("uc_app_name")
		u.cfg.FooterText = strVal("uc_footer_text")
		curPreset := presetByID(u.cfg.AccentPreset)
		if (normL != "" && normL != curPreset.LightHex) || (normD != "" && normD != curPreset.DarkHex) {
			u.cfg.AccentPreset = "custom"
			u.cfg.AccentLight = normL
			u.cfg.AccentDark = normD
		} else if normL == "" && normD == "" && u.cfg.AccentPreset == "custom" {
			u.cfg.AccentPreset = "default"
			u.cfg.AccentLight = ""
			u.cfg.AccentDark = ""
		}
		u.mu.Unlock()
		u.savePersisted(ctx)
		refresh = true
		toast = sdui.ToastBi("品牌与主题定制已实时生效", "Brand & theme changes applied live", sdui.ToneSuccess)

	case ev.ActionID == "apply_preset:zen":
		u.mu.Lock()
		u.cfg.AccentPreset = "slate"
		u.cfg.AccentLight = "#3F3F46"
		u.cfg.AccentDark = "#A1A1AA"
		u.cfg.HideChats = true
		u.cfg.HidePrompts = true
		u.cfg.HideShortcuts = true
		u.mu.Unlock()
		u.savePersisted(ctx)
		refresh = true
		toast = sdui.ToastBi("已套用「极简禅模式」预设", "Applied Zen Minimal preset", sdui.ToneSuccess)

	case ev.ActionID == "apply_preset:studio":
		u.mu.Lock()
		u.cfg.AccentPreset = "violet"
		u.cfg.AccentLight = "#6D28D9"
		u.cfg.AccentDark = "#A78BFA"
		u.cfg.AppName = "MyCode Studio"
		u.cfg.FooterText = "Studio"
		u.cfg.HideChats = false
		u.cfg.HidePrompts = false
		u.cfg.HideShortcuts = false
		u.cfg.RenameProjects = "工作空间"
		u.cfg.RenameNewChat = "新建任务"
		u.mu.Unlock()
		u.savePersisted(ctx)
		refresh = true
		toast = sdui.ToastBi("已套用「工作台模式」预设", "Applied Studio Mode preset", sdui.ToneSuccess)

	case ev.ActionID == "save_sidebar":
		u.mu.Lock()
		u.cfg.RenameProjects = strVal("uc_ren_projects")
		u.cfg.RenameChats = strVal("uc_ren_chats")
		u.cfg.RenamePinned = strVal("uc_ren_pinned")
		u.cfg.HideProjects = boolVal("uc_hide_projects", u.cfg.HideProjects)
		u.cfg.HideChats = boolVal("uc_hide_chats", u.cfg.HideChats)
		u.cfg.HidePinned = boolVal("uc_hide_pinned", u.cfg.HidePinned)
		u.cfg.RenameNewChat = strVal("uc_ren_new_chat")
		u.cfg.RenamePlugins = strVal("uc_ren_plugins")
		u.cfg.HideScheduled = boolVal("uc_hide_scheduled", u.cfg.HideScheduled)
		u.mu.Unlock()
		u.savePersisted(ctx)
		refresh = true
		toast = sdui.ToastBi("侧边栏定制已实时生效", "Sidebar layout updated live", sdui.ToneSuccess)

	case ev.ActionID == "save_welcome":
		u.mu.Lock()
		u.cfg.WelcomeTitle = strVal("uc_wel_title")
		u.cfg.WelcomeSubtitle = strVal("uc_wel_subtitle")
		u.cfg.HidePrompts = boolVal("uc_hide_prompts", u.cfg.HidePrompts)
		u.cfg.HideShortcuts = boolVal("uc_hide_shortcuts", u.cfg.HideShortcuts)
		u.cfg.Prompt1 = strVal("uc_prompt_1")
		u.cfg.Prompt2 = strVal("uc_prompt_2")
		u.cfg.Prompt3 = strVal("uc_prompt_3")
		u.cfg.Prompt4 = strVal("uc_prompt_4")
		u.mu.Unlock()
		u.savePersisted(ctx)
		refresh = true
		toast = sdui.ToastBi("欢迎页定制已实时生效", "Welcome screen updated live", sdui.ToneSuccess)

	case ev.ActionID == "reset_all":
		u.mu.Lock()
		u.cfg = defaultCustomizeConfig()
		u.mu.Unlock()
		u.savePersisted(ctx)
		refresh = true
		toast = sdui.ToastBi("已一键恢复 MyCode 默认外观", "Restored default MyCode appearance", sdui.ToneNeutral)
	}

	resp := u.renderView(viewReq)
	resp.Toast = toast
	if refresh {
		resp.RefreshHost = []string{"patches", "theme"}
	}
	return resp
}

func formatPatchOp(op sdui.PatchOp) (any, sdui.Tone) {
	switch op {
	case sdui.PatchOverrideTheme:
		return sdui.Bi("主题覆写", "Theme"), sdui.ToneAccent
	case sdui.PatchRenameItem:
		return sdui.Bi("文案重命名", "Rename"), sdui.ToneSuccess
	case sdui.PatchHideItem:
		return sdui.Bi("区域隐藏", "Hide"), sdui.ToneWarning
	default:
		return string(op), sdui.ToneNeutral
	}
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if maxLen <= 0 || len(r) <= maxLen {
		return string(r)
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-1]) + "…"
}

func fitRow(id string, gap float64, justify, align string, children ...sdui.UINode) sdui.UINode {
	props := map[string]any{
		"gap":         gap,
		"fit_content": true,
	}
	if justify != "" {
		props["justify"] = justify
	}
	if align != "" {
		props["align"] = align
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeRow, Props: props, Children: children}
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
	return sdui.UINode{ID: id, Kind: sdui.NodeKpiMetric, Tone: tone, Props: props}
}

func switchRow(id, bindKey string, label, subtitle any, checked bool) sdui.UINode {
	props := map[string]any{
		"label":   label,
		"checked": checked,
	}
	if subtitle != nil {
		props["subtitle"] = subtitle
	}
	return sdui.UINode{
		ID:      id,
		Kind:    sdui.NodeSwitch,
		BindKey: bindKey,
		Props:   props,
	}
}
