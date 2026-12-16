package mycodeui

import (
	"fmt"
	"strings"

	"mycode/internal/components"
	"mycode/internal/contract/plugin"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const pluginCenterModeDevGuide = "dev-guide"

// OpenPluginDevGuide opens the dedicated full-page Plugin Development Guide
// inside Plugin Center so developers can browse architecture, starter templates,
// SDUI primitives, permissions, and packaging commands directly in MyCode.
func (a *App) OpenPluginDevGuide() {
	a.OpenPluginCenter()
	st := a.ensurePluginCenterState()
	st.detailCatalogEntry = nil
	st.devGuideTabSig.Set(0)
	st.detailModeSig.Set(pluginCenterModeDevGuide)
	if st.devGuideScroll != nil {
		st.devGuideScroll.ScrollTo(0, 0)
	}
	a.markChat()
}

func (a *App) devGuideText(zh, en string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(a.lang())), "zh") {
		return zh
	}
	return en
}

func (a *App) renderPluginDevGuidePage(pal components.Palette, st *pluginCenterState) {
	c := ui.Current()
	bar := c.TitleBar()
	topH := func() s.Length { return s.Px(max(float32(42), bar.Get().Height)) }
	tp := mesoPluginTilePalette()

	if st.devGuideScroll == nil {
		st.devGuideScroll = ui.NewScrollState()
	}
	scrollSt := st.devGuideScroll
	scrollHovered := ui.NewSignal(false)

	ui.Column().Key("plug-dev-guide-page").Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(pal.Background),
		components.PageEnterTransition,
	).Children(func() {
		// 1. Breadcrumb Back Header (reusing Plugin Detail top bar chrome)
		a.renderPluginDetailTopBar(pal, topH, a.t("plugins.devGuideTitle"), func() {
			components.Badge(tp.indigoBg, tp.indigoFg, "Go SDK 1.24+")
			components.Badge(tp.emeraldBg, tp.emeraldFg, ".mcpkg")
			if a.Plugins != nil {
				components.PrimaryButton(pal, a.t("plugins.installPlugin"), icons.plus).
					Key("dev-guide-top-install").
					OnClick(func() { a.openPluginInstallModal(0) })
			}
		})

		// 2. Scrollable Guide Viewport with thin & short floating scrollbar
		scrollWrap := ui.Box().
			Key("dev-guide-scroll-wrap").
			Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).
			OnHover(func(in bool) { scrollHovered.Set(in) })
		wrapSize := scrollWrap.Size()

		scrollWrap.Children(func() {
			ui.ScrollView().
				Key("plug-dev-guide-scroll").
				TrackScroll(scrollSt).
				Scrollbars(false).
				Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Padding(16, 28, 40, 28),
				).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Column().Key("plug-dev-guide-content").Style(s.Width(s.Fill), s.MaxWidth(1040), s.Gap(16)).Children(func() {
						// Hero Banner
						a.renderDevGuideHero(pal, tp)

						// 5-Tab Section Switcher
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
							components.Segmented(pal, st.devGuideTabSig, false,
								a.t("plugins.devGuideTabQuickStart"),
								a.t("plugins.devGuideTabRuntimes"),
								a.t("plugins.devGuideTabSDUI"),
								a.t("plugins.devGuideTabPermissions"),
								a.t("plugins.devGuideTabPackaging"),
							)
						})

						// Active Tab Body
						ui.Dynamic(func() {
							_ = a.sig.locale.Get()
							tab := st.devGuideTabSig.Get()
							switch tab {
							case 1:
								a.renderDevGuideRuntimesTab(pal, tp)
							case 2:
								a.renderDevGuideSDUITab(pal, tp)
							case 3:
								a.renderDevGuidePermissionsTab(pal, tp)
							case 4:
								a.renderDevGuidePackagingTab(pal, tp)
							default:
								a.renderDevGuideQuickStartTab(pal, st, tp)
							}
						})
					})
				})
			})

			components.SlimVerticalScrollbar(pal, "dev-guide-slim-bar", scrollSt, func() float32 {
				return wrapSize.Get().Height
			}, scrollHovered)
		})
	})
}

func (a *App) renderDevGuideHero(pal components.Palette, tp pluginTilePalette) {
	components.Card(pal).Key("dev-guide-hero").Style(
		components.SettingsGroupSurface(pal),
		s.Radius(14),
		s.Padding(18, 20),
		s.Gap(12),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(14), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(260)).Children(func() {
				components.AppIconTile(icons.fileCode, tp.blueBg, tp.blueFg, 44)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(a.t("plugins.devGuideTitle")).Style(
						s.FontSize(17),
						s.FontWeight(components.WeightSemibold),
						s.LetterSpacing(components.TrackingHeading),
						s.TextColor(pal.Text),
					)
					ui.Text(a.t("plugins.devGuideSubtitle")).Style(
						s.FontSize(12.5),
						s.LineHeight(1.45),
						s.TextColor(pal.TextSecondary),
					)
				})
			})
		})

		ui.Row().Style(s.Gap(7), s.Wrap(true), s.Align(s.Center)).Children(func() {
			components.Badge(tp.blueBg, tp.blueFg, a.devGuideText("零 WebView · 原生 SDUI", "Zero WebView · Native SDUI"))
			components.Badge(tp.indigoBg, tp.indigoFg, "JSON-RPC 2.0 / Wasm / ACP")
			components.Badge(tp.emeraldBg, tp.emeraldFg, a.devGuideText("Ed25519 验签 + 最小权限", "Ed25519 Signed · Least Privilege"))
			components.Badge(tp.violetBg, tp.violetFg, a.devGuideText("桌面端 + 手机端同步渲染", "Desktop + Mobile Sync"))
		})
	})
}

// --- Tab 0: Quick Start ---

func (a *App) renderDevGuideQuickStartTab(pal components.Palette, st *pluginCenterState, tp pluginTilePalette) {
	ui.Column().Key("dev-guide-tab-quickstart").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		// 4-Step Visual Workflow Strip
		steps := []struct {
			num   string
			icon  *ui.SVG
			bg    s.Color
			fg    s.Color
			title string
			desc  string
		}{
			{
				num:   "01",
				icon:  icons.file,
				bg:    tp.blueBg,
				fg:    tp.blueFg,
				title: a.devGuideText("创建清单 manifest.json", "Create manifest.json"),
				desc:  a.devGuideText("声明插件 ID、名称、运行时类型、所需权限与界面插槽或独立页面。", "Declare plugin ID, localized name, runtime kind, permissions, and UI pages or slots."),
			},
			{
				num:   "02",
				icon:  icons.fileCode,
				bg:    tp.indigoBg,
				fg:    tp.indigoFg,
				title: a.devGuideText("编写逻辑或声明配置", "Implement Logic or Spec"),
				desc:  a.devGuideText("使用 Go SDK（或任意支持 stdio JSON-RPC 的语言）返回 SDUI 界面与响应事件。", "Use Go SDK (or any language speaking stdio JSON-RPC) to return SDUI trees and handle events."),
			},
			{
				num:   "03",
				icon:  icons.terminalBox,
				bg:    tp.violetBg,
				fg:    tp.violetFg,
				title: a.devGuideText("打包与 Ed25519 签名", "Pack & Ed25519 Sign"),
				desc:  a.devGuideText("通过 tools/pluginpack 一键交叉编译、生成 SHA-256 摘要并输出 .mcpkg 归档包。", "Run tools/pluginpack to cross-compile, hash payloads, sign canonical JSON, and emit .mcpkg."),
			},
			{
				num:   "04",
				icon:  icons.plus,
				bg:    tp.emeraldBg,
				fg:    tp.emeraldFg,
				title: a.devGuideText("安装、授权与热调试", "Install, Grant & Debug"),
				desc:  a.devGuideText("点击「安装 .mcpkg…」或使用 mycode plugin install 导入，插件详情页可实时查看日志。", "Import via \"Install .mcpkg…\" or mycode plugin install, and inspect live logs in Plugin Detail."),
			},
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Wrap(true)).Children(func() {
			for _, step := range steps {
				stItem := step
				components.Card(pal).Key("dg-step-"+stItem.num).Style(
					components.SettingsGroupSurface(pal),
					s.Grow(1),
					s.MinWidth(210),
					s.Radius(12),
					s.Padding(14, 15),
					s.Gap(8),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween)).Children(func() {
						components.AppIconTile(stItem.icon, stItem.bg, stItem.fg, 28)
						ui.Text("STEP "+stItem.num).Style(
							s.Font(pal.EffectiveMonoFont()),
							s.FontSize(10.5),
							s.FontWeight(components.WeightSemibold),
							s.TextColor(pal.TextMuted),
						)
					})
					ui.Text(stItem.title).Style(
						s.FontSize(13),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
					)
					ui.Text(stItem.desc).Style(
						s.FontSize(11.5),
						s.LineHeight(1.5),
						s.TextColor(pal.TextSecondary),
					)
				})
			}
		})

		// Directory Layout Card
		a.renderDevGuideSectionCard(pal, "dg-dir-layout",
			a.devGuideText("标准插件目录结构", "Standard Plugin Directory Layout"),
			a.devGuideText("每个插件都是一个独立子目录，根目录必须包含 manifest.json；Sidecar / Wasm 插件可附带源码或预编译产物。", "Each plugin lives in a self-contained folder with manifest.json at the root plus optional source or prebuilt binaries."),
			func() {
				a.renderDevGuideCodeBlock(pal, "dg-code-tree", "Directory Tree", a.devGuideText(
					`plugins/my-hello-plugin/
├── manifest.json        # 必填：插件元数据、运行时、权限、页面/插槽声明
├── go.mod               # Sidecar / Wasm Go 插件模块定义
├── main.go              # Sidecar stdio JSON-RPC 2.0 入口（任意语言均可）
└── brand.svg            # 可选：自定义 Agent 图标（仅 acp_spec / agent 插件）`,
					`plugins/my-hello-plugin/
├── manifest.json        # Required: metadata, runtime, permissions, pages/slots
├── go.mod               # Go module for Sidecar / Wasm plugins
├── main.go              # Sidecar stdio JSON-RPC 2.0 entrypoint (any language works)
└── brand.svg            # Optional: custom Agent icon (acp_spec / agent plugins)`,
				))
			},
		)

		// Interactive Starter Template Picker
		a.renderDevGuideSectionCard(pal, "dg-starter-tpl",
			a.devGuideText("最小可运行模板（一键复制）", "Minimal Starter Templates (Copy-Ready)"),
			a.devGuideText("按扩展场景切换模板，直接复制即可开始开发你自己的 MyCode 插件。", "Switch template by plugin kind and copy straight into your project."),
			func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					components.Segmented(pal, st.devGuideTplSig, false,
						a.t("plugins.devGuideTplSidecar"),
						a.t("plugins.devGuideTplACP"),
						a.t("plugins.devGuideTplUIPatch"),
					)
				})

				ui.Dynamic(func() {
					_ = a.sig.locale.Get()
					switch st.devGuideTplSig.Get() {
					case 1:
						ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							ui.Text(a.devGuideText(
								"零二进制声明式接入：只需一份 manifest.json（和可选 brand.svg）即可将任意支持 ACP 协议的 CLI Agent 接入对话与模型选择器。",
								"Zero-binary integration: ship only manifest.json (plus optional brand.svg) to mount any ACP-compatible CLI agent.",
							)).Style(s.FontSize(12), s.LineHeight(1.5), s.TextColor(pal.TextSecondary))
							a.renderDevGuideCodeBlock(pal, "dg-tpl-acp-manifest", "manifest.json (acp_spec)", devGuideACPManifestSnippet)
						})
					case 2:
						ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							ui.Text(a.devGuideText(
								"纯声明式界面定制：无需编译二进制文件，即可声明品牌配色、页脚文案或隐藏/重命名侧边栏导航项，安全模式下自动旁路。",
								"Declarative UI customization with zero binary: override accent colors, footer text, or rename/hide sidebar items with Safe Mode rollback.",
							)).Style(s.FontSize(12), s.LineHeight(1.5), s.TextColor(pal.TextSecondary))
							a.renderDevGuideCodeBlock(pal, "dg-tpl-uipatch-manifest", "manifest.json (ui_patch)", devGuideUIPatchManifestSnippet)
						})
					default:
						ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
							ui.Text(a.devGuideText(
								"推荐通用方案：基于 Go SDK（github.com/wfu/mycode/sdk/plugin-go）编写 L2 Sidecar 插件，支持原生 SDUI 页面、插槽、KV 持久化与按需休眠（lazy_activation）。",
								"Recommended general runtime: write an L2 Sidecar with the Go SDK (github.com/wfu/mycode/sdk/plugin-go) for native SDUI views, slots, KV storage, and lazy activation.",
							)).Style(s.FontSize(12), s.LineHeight(1.5), s.TextColor(pal.TextSecondary))
							a.renderDevGuideCodeBlock(pal, "dg-tpl-sidecar-manifest", "manifest.json (sidecar)", devGuideSidecarManifestSnippet)
							a.renderDevGuideCodeBlock(pal, "dg-tpl-sidecar-go", "main.go (Go SDK)", devGuideSidecarGoSnippet)
						})
					}
				})
			},
		)
	})
}

// --- Tab 1: Runtimes & Protocol ---

func (a *App) renderDevGuideRuntimesTab(pal components.Palette, tp pluginTilePalette) {
	ui.Column().Key("dev-guide-tab-runtimes").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		type rtCard struct {
			key      string
			icon     *ui.SVG
			bg, fg   s.Color
			title    string
			tier     string
			bestFor  string
			details  string
			overhead string
		}
		cards := []rtCard{
			{
				key:      "sidecar",
				icon:     icons.server,
				bg:       tp.blueBg,
				fg:       tp.blueFg,
				title:    "sidecar",
				tier:     "L2 · Out-of-Process",
				bestFor:  a.devGuideText("适用：功能面板、定时任务、外部 API / 设备 / SSH 桥接、IM 通道", "Best for: full pages, cron jobs, external APIs, device/SSH bridges, IM bots"),
				details:  a.devGuideText("宿主拉起独立子进程，通过 stdin/stdout 换行分隔 JSON-RPC 2.0 通信（stderr 自动归档到插件日志）。配置 lazy_activation: true 可按需冷启、闲置自动休眠，不占常驻内存。", "Host spawns a supervised binary speaking newline-delimited JSON-RPC 2.0 over stdio (stderr captured to logs). Set lazy_activation: true for zero idle memory."),
				overhead: a.devGuideText("任意语言（Go / Rust / Node / Python）", "Any language (Go / Rust / Node / Python)"),
			},
			{
				key:      "wasm",
				icon:     icons.shield,
				bg:       tp.emeraldBg,
				fg:       tp.emeraldFg,
				title:    "wasm",
				tier:     "L1 · wazero Sandbox",
				bestFor:  a.devGuideText("适用：命令安全守卫（pre_tool_use / pre_prompt）、纯计算钩子", "Best for: security guards (pre_tool_use / pre_prompt), pure-logic hooks"),
				details:  a.devGuideText("运行于纯 Go wazero 沙箱（CGO_ENABLED=0），32 MiB 线性内存上限、单次调用 2 秒超时、零本地文件系统与环境变量挂载，所有宿主能力必须经由 mycode ABI 显式授权。", "Pure-Go wazero sandbox (32 MiB cap, 2s deadline, zero filesystem/env mounts). Host capabilities are strictly gated through the \"mycode\" Wasm import module."),
				overhead: a.devGuideText("跨平台单一 .wasm 产物", "Cross-platform single .wasm"),
			},
			{
				key:      "acp_spec",
				icon:     icons.terminal,
				bg:       tp.indigoBg,
				fg:       tp.indigoFg,
				title:    "acp_spec",
				tier:     a.devGuideText("声明式 · 零二进制", "Declarative · Zero Binary"),
				bestFor:  a.devGuideText("适用：接入第三方 ACP CLI 编程助手（如 Grok / Cursor / Qwen / Kiro）", "Best for: integrating ACP-compatible CLI coding agents"),
				details:  a.devGuideText("无需编写任何可执行代码，仅通过 manifest.json 的 agent 字段描述二进制探测、ACP 启动参数、权限模式、默认模型、认证探测与安装脚本。", "No binary required: declare CLI detection, ACP stdio args, permission modes, default models, auth probes, and install commands in manifest.json."),
				overhead: a.devGuideText("零进程开销 · 秒级加载", "Zero process overhead"),
			},
			{
				key:      "ui_patch",
				icon:     icons.paintbrush,
				bg:       tp.amberBg,
				fg:       tp.amberFg,
				title:    "ui_patch",
				tier:     a.devGuideText("声明式 · 零二进制", "Declarative · Zero Binary"),
				bestFor:  a.devGuideText("适用：主题强调色皮肤、工作区品牌定制、导航项重命名或显隐", "Best for: accent themes, workspace branding, sidebar item rename/hide"),
				details:  a.devGuideText("纯 JSON 清单驱动界面主题与 UI Patch 规则，由宿主直接应用；不会覆盖受保护的安全确认弹窗，且可在安全模式下立即失效恢复默认界面。", "Manifest-only theme & UIPatch declarations applied directly by the host. Never overrides protected security modals and cleanly bypassed in Safe Mode."),
				overhead: a.devGuideText("零进程开销 · 热生效", "Zero process · hot-apply"),
			},
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Wrap(true)).Children(func() {
			for _, c := range cards {
				item := c
				components.Card(pal).Key("dg-rt-"+item.key).Style(
					components.SettingsGroupSurface(pal),
					s.Grow(1),
					s.MinWidth(420),
					s.Radius(13),
					s.Padding(15, 16),
					s.Gap(8),
				).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8)).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(10)).Children(func() {
							components.AppIconTile(item.icon, item.bg, item.fg, 32)
							ui.Column().Style(s.Gap(1)).Children(func() {
								ui.Text(item.title).Style(s.Font(pal.EffectiveMonoFont()), s.FontSize(13.5), s.FontWeight(components.WeightSemibold), s.TextColor(pal.Text))
								ui.Text(item.tier).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
							})
						})
						components.Badge(pal.SurfaceHover, pal.TextSecondary, item.overhead)
					})
					ui.Text(item.bestFor).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
					ui.Text(item.details).Style(s.FontSize(11.5), s.LineHeight(1.55), s.TextColor(pal.TextSecondary))
				})
			}
		})

		// JSON-RPC 2.0 Lifecycle & Reverse Host Callbacks
		a.renderDevGuideSectionCard(pal, "dg-rpc-proto",
			a.devGuideText("Sidecar JSON-RPC 2.0 通信协议与宿主回调", "Sidecar JSON-RPC 2.0 Lifecycle & Host Callbacks"),
			a.devGuideText("使用任意语言（Node.js / Python / Rust / Go）只需从 stdin 按行读取 JSON 请求并向 stdout 输出 JSON 响应即可运行。", "Any language can run as an L2 sidecar by reading newline-delimited JSON-RPC 2.0 requests from stdin and writing responses to stdout."),
			func() {
				a.renderDevGuideKVTable(pal, []devGuideKV{
					{
						key:  "Host → Plugin",
						val:  a.devGuideText("plugin.init · plugin.health（必需）· plugin.config_updated · ui.render_view · ui.handle_event · hook.evaluate · mention.search / resolve · cron.run · plugin.shutdown", "plugin.init · plugin.health (required) · plugin.config_updated · ui.render_view · ui.handle_event · hook.evaluate · mention.search / resolve · cron.run · plugin.shutdown"),
						mono: true,
					},
					{
						key:  "Plugin → Host",
						val:  a.devGuideText("host.log · host.config.get · host.kv.get/put/delete（kv.storage）· host.notify（notify.send）· host.workspace.info/read_file/list_dir（workspace.read）· host.session.info/list（session.read）", "host.log · host.config.get · host.kv.get/put/delete (kv.storage) · host.notify (notify.send) · host.workspace.* (workspace.read) · host.session.* (session.read)"),
						mono: true,
					},
					{
						key:  a.devGuideText("Go SDK 模块", "Go SDK Module"),
						val:  "github.com/wfu/mycode/sdk/plugin-go  (sidecar / sdui / agentkit / task / plugintest)",
						mono: true,
					},
				})
				a.renderDevGuideCodeBlock(pal, "dg-code-rpc", "stdio JSON-RPC 2.0 Wire Example", `// Host -> Plugin (stdin line)
{"jsonrpc":"2.0","id":1,"method":"ui.render_view","params":{"kind":"page","view_id":"page:hello","locale":"zh-Hans"}}

// Plugin -> Host (stdout line)
{"jsonrpc":"2.0","id":1,"result":{"root":{"id":"root","kind":"column","children":[{"id":"t","kind":"text","props":{"text":"Hello from Sidecar!"}}]}}}`)
			},
		)
	})
}

// --- Tab 2: Native UI & Slots (SDUI) ---

func (a *App) renderDevGuideSDUITab(pal components.Palette, tp pluginTilePalette) {
	ui.Column().Key("dev-guide-tab-sdui").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		// 4 View Surfaces
		a.renderDevGuideSectionCard(pal, "dg-sdui-surfaces",
			a.devGuideText("四大原生界面挂载形态（零 WebView）", "Four Native UI Extension Surfaces (Zero WebView)"),
			a.devGuideText("插件仅返回声明式 SDUI JSON 树（单树上限 2000 节点、最大嵌套深度 24），宿主直接以原生 GPU 控件渲染，并自动支持浅/深色主题与手机 App 远程面板。", "Plugins return declarative SDUI JSON trees (max 2000 nodes, depth 24). The host renders them natively with automatic light/dark theming and mobile companion support."),
			func() {
				a.renderDevGuideKVTable(pal, []devGuideKV{
					{
						key: "pages",
						val: a.devGuideText("完整工作区页面，作为一级标签页打开；设置 \"sidebar_nav\": true 可直接挂载到左侧主菜单「新对话」下方。", "Full-pane workspace page mounted as a first-class tab. Set \"sidebar_nav\": true to place a primary shortcut under New Chat."),
					},
					{
						key: "inspector_panels",
						val: a.devGuideText("右侧可折叠检查器面板标签（如文件树、上下文检查器），随当前会话上下文自动刷新。", "Collapsible right-hand Inspector tab (e.g. File Explorer) that updates with the active thread context."),
					},
					{
						key: "settings_tabs",
						val: a.devGuideText("自动注入到「设置 → 插件设置」侧边菜单，适合插件参数配置、密钥保存与开关控制。", "Automatically mounted under Settings -> Plugin Settings for configuration, secrets, and toggles."),
					},
					{
						key: "slots / popover",
						val: a.devGuideText("在顶栏、侧边栏、对话工具栏等具名插槽渲染轻量胶囊或按钮，点击可弹出悬浮 Popover 或打开完整标签页。", "Lightweight capsules/buttons inside named slots that can open a floating Popover or jump to a plugin page."),
					},
				})
			},
		)

		// 13 Named Slots
		a.renderDevGuideSectionCard(pal, "dg-sdui-slots",
			a.devGuideText("13 个具名工作区插槽（SlotID）", "13 Named Workspace Slots (SlotID)"),
			a.devGuideText("在 manifest.json 的 slots 数组中声明目标 slot_id 与 priority（数字越小越靠前）。所有安全审批与删除确认弹窗属于受保护界面，禁止被插件覆盖。", "Declare target slot_id and priority in manifest.json. Security approval and destructive confirmation modals are protected surfaces and cannot be overridden."),
			func() {
				a.renderDevGuideKVTable(pal, []devGuideKV{
					{
						key:  a.devGuideText("顶部状态栏", "Top Bar"),
						val:  "topbar.right.actions",
						mono: true,
					},
					{
						key:  a.devGuideText("左侧边栏", "Sidebar"),
						val:  "sidebar.top_widget · sidebar.sections · sidebar.repo.badges · sidebar.worktree.badges · sidebar.session.badges · sidebar.footer.widgets",
						mono: true,
					},
					{
						key:  a.devGuideText("对话工作区", "Chat Area"),
						val:  "chat.subheader.actions · chat.banner · chat.message.footer · chat.composer.toolbar · chat.composer.chips",
						mono: true,
					},
					{
						key:  a.devGuideText("代码变更 Diff", "Diff View"),
						val:  "diff.file.actions",
						mono: true,
					},
				})
			},
		)

		// 32 Native Primitives grouped cleanly
		a.renderDevGuideSectionCard(pal, "dg-sdui-primitives",
			a.devGuideText("32 种原生 Arc SDUI 组件速查", "32 Native Arc SDUI Primitives"),
			a.devGuideText("通过 UIResponse 可同时返回刷新后的 Root 视图树，以及 Toast 提示、CopyText 复制、InsertPrompt 插入输入框、OpenPluginTab / OpenPopover 跳转等宿主动作。", "UIResponse returns an updated Root tree alongside host actions such as Toast, CopyText, InsertPrompt, OpenPluginTab, and OpenPopover."),
			func() {
				groups := []struct {
					title string
					bg    s.Color
					fg    s.Color
					items []string
				}{
					{
						title: a.devGuideText("布局容器（9）", "Layout (9)"),
						bg:    tp.blueBg, fg: tp.blueFg,
						items: []string{"column", "row", "grid", "split_pane", "scroll", "card", "inset", "divider", "spacer"},
					},
					{
						title: a.devGuideText("数据与图表（13）", "Data & Charts (13)"),
						bg:    tp.emeraldBg, fg: tp.emeraldFg,
						items: []string{"text", "kpi_metric", "status_pill", "badge", "key_value_row", "list_item", "data_table", "progress", "stacked_bar", "bar_chart", "markdown", "empty_state", "image"},
					},
					{
						title: a.devGuideText("开发者专属（4）", "Developer (4)"),
						bg:    tp.violetBg, fg: tp.violetFg,
						items: []string{"code_block", "diff_viewer", "file_chip", "collapsible"},
					},
					{
						title: a.devGuideText("交互与表单（6）", "Interactive & Forms (6)"),
						bg:    tp.amberBg, fg: tp.amberFg,
						items: []string{"button", "segmented", "switch", "input", "secret_input", "select"},
					},
				}

				ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
					for _, g := range groups {
						grp := g
						ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
							ui.Text(grp.title).Style(s.FontSize(12), s.FontWeight(components.WeightMedium), s.TextColor(pal.Text))
							ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Wrap(true)).Children(func() {
								for _, name := range grp.items {
									ui.Box().Style(
										s.Padding(2.5, 8),
										s.Radius(6),
										s.Background(grp.bg),
									).Children(func() {
										ui.Text(name).Style(
											s.Font(pal.EffectiveMonoFont()),
											s.FontSize(11),
											s.FontWeight(components.WeightMedium),
											s.TextColor(grp.fg),
											s.SingleLine(true),
										)
									})
								}
							})
						})
					}
				})
			},
		)
	})
}

// --- Tab 3: Permissions & Security ---

func (a *App) renderDevGuidePermissionsTab(pal components.Palette, tp pluginTilePalette) {
	ui.Column().Key("dev-guide-tab-perms").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		type permDoc struct {
			id   plugin.Permission
			desc string
		}
		allPerms := []permDoc{
			{plugin.PermUISlot, a.devGuideText("向工作区插槽、独立页面、检查器面板和设置页渲染原生 SDUI 视图。", "Render native SDUI views in workspace slots, pages, inspector panels, and settings tabs.")},
			{plugin.PermUIPatch, a.devGuideText("声明式重命名、隐藏或微调非安全受保护的原生界面元素。", "Declaratively rename, hide, or customize non-protected native UI elements.")},
			{plugin.PermUITheme, a.devGuideText("自定义强调色、品牌名称与侧边栏页脚文案（安全模式下自动失效）。", "Customize accent palette, brand title, and sidebar footer copy (bypassed in Safe Mode).")},
			{plugin.PermKVStorage, a.devGuideText("访问隔离的插件专属 KV 持久化存储（支持乐观并发版本号与 TTL）。", "Read/write plugin-isolated KV storage with optimistic concurrency versions and TTL.")},
			{plugin.PermCommandPalette, a.devGuideText("向全局命令面板（⌘K）注册快捷命令动作。", "Register custom commands in the global Command Palette (⌘K).")},
			{plugin.PermComposerExt, a.devGuideText("扩展对话输入框的 @提及数据源（mention_providers）与斜杠指令（composer_commands）。", "Extend the chat composer with custom @mention providers and slash commands.")},
			{plugin.PermWorkspaceRead, a.devGuideText("只读查询当前工作区路径、列出目录并读取工作区文件。", "Read-only access to workspace metadata, directory listings, and files.")},
			{plugin.PermSessionRead, a.devGuideText("读取当前或全部会话摘要、运行状态与上下文指标。", "Read active and recent session snapshots, run status, and telemetry.")},
			{plugin.PermCronTask, a.devGuideText("按固定周期或 Cron 表达式调度后台任务与自动派发会话。", "Schedule recurring background jobs and automated task dispatches.")},
			{plugin.PermNotifySend, a.devGuideText("发送系统桌面通知或工作区 Toast 提醒。", "Send OS notifications or workspace toast messages.")},
			{plugin.PermAgentProvider, a.devGuideText("注册新的编程 Agent 引擎（ACP 声明或自定义 Sidecar 驱动）。", "Register a new coding agent provider (ACP spec or custom sidecar driver).")},
			{plugin.PermWorkspaceHook, a.devGuideText("订阅 pre_prompt / pre_tool_use 等工作区生命周期钩子，可拦截或改写请求。", "Evaluate workspace lifecycle hooks such as pre_prompt and pre_tool_use.")},
			{plugin.PermWorkspaceWrite, a.devGuideText("向工作区写入或修改本地文件。", "Write or modify files inside the active workspace.")},
			{plugin.PermHTTPOutbound, a.devGuideText("发起外部 HTTP 请求；必须在 manifest.allowed_hosts 显式声明白名单域名（内置 SSRF 防护）。", "Make outbound HTTP requests restricted to manifest.allowed_hosts with SSRF protection.")},
			{plugin.PermDeviceBridge, a.devGuideText("桥接本地外部设备（如 ADB / Android 手机屏幕镜像与操控）。", "Bridge connected local devices such as ADB / phone screen mirroring.")},
			{plugin.PermRemoteBridge, a.devGuideText("获取本机回环远程桥接端点，用于跨设备同步与中继隧道。", "Access the private loopback remote bridge endpoint for companion sync and relay.")},
			{plugin.PermSSHRemote, a.devGuideText("管理并连接远程 SSH 主机执行远程开发会话。", "Manage SSH hosts and remote development sessions.")},
		}

		a.renderDevGuideSectionCard(pal, "dg-perms-matrix",
			a.devGuideText("宿主权限清单（安装前由用户显式审核授权）", "Host Permission Reference (Reviewed Before Installation)"),
			a.devGuideText("遵循最小权限原则：仅在 manifest.json 的 permissions 数组中声明插件真正需要的权限。标记为「高危权限」的能力在安装审核弹窗中会重点提示用户。", "Follow least privilege: declare only permissions your plugin actually uses. High-risk permissions are highlighted during installation review."),
			func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(0)).Children(func() {
					for i, item := range allPerms {
						pItem := item
						if i > 0 {
							ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
						}
						isHigh := plugin.IsHighRiskPermission(pItem.id)
						ui.Row().Style(s.Width(s.Fill), s.Padding(8, 2), s.Align(s.Center), s.Gap(12)).Children(func() {
							ui.Box().Style(s.Width(164), s.NoShrink(true)).Children(func() {
								ui.Text(string(pItem.id)).Selectable().Style(
									s.Font(pal.EffectiveMonoFont()),
									s.FontSize(11.5),
									s.FontWeight(components.WeightMedium),
									s.TextColor(pal.Text),
									s.SingleLine(true),
								)
							})
							if isHigh {
								components.Badge(pal.WarningBg, pal.Warning, a.t("plugins.devGuideHighRisk"))
							} else {
								components.Badge(pal.SurfaceHover, pal.TextMuted, a.t("plugins.devGuideStandardPerm"))
							}
							ui.Text(pItem.desc).Style(
								s.Grow(1),
								s.MinWidth(0),
								s.FontSize(11.5),
								s.LineHeight(1.45),
								s.TextColor(pal.TextSecondary),
							)
						})
					}
				})
			},
		)

		// Security Baseline Card
		a.renderDevGuideSectionCard(pal, "dg-sec-baseline",
			a.devGuideText("签名验证、密钥加密与安全基线", "Signing, Secret Encryption & Security Invariants"),
			a.devGuideText("MyCode 插件系统内置完整供应链与运行时安全护栏。", "MyCode enforces end-to-end supply-chain and runtime security guardrails."),
			func() {
				a.renderDevGuideKVTable(pal, []devGuideKV{
					{
						key: a.devGuideText("归档完整性", "Archive Integrity"),
						val: a.devGuideText(".mcpkg 为确定性 tar.gz（上限 64 MiB / 2048 文件），拒绝软链、绝对路径与路径穿越；每个负载文件均校验 files_sha256 并使用 Ed25519 对规范化 JSON 验签。", "Deterministic tar.gz (.mcpkg, max 64 MiB / 2048 entries); rejects symlinks & path traversal; verifies per-file SHA-256 and Ed25519 signature over canonical manifest JSON."),
					},
					{
						key: a.devGuideText("敏感凭证加密", "Secret Storage"),
						val: a.devGuideText("在 config_schema 中将字段标记为 \"secret\": true，宿主自动采用 enc:v2:（HKDF-SHA256 按插件派生子密钥 + AES-256-GCM + AAD）落盘加密，前端回显掩码。", "Mark config_schema fields with \"secret\": true; the host encrypts values at rest using enc:v2: (per-plugin HKDF-SHA256 + AES-256-GCM + AAD) and masks them in UI."),
					},
					{
						key: a.devGuideText("出站 SSRF 防护", "Outbound SSRF Guard"),
						val: a.devGuideText("所有出站 HTTP 请求严格校验 allowed_hosts 白名单并拦截云元数据地址（169.254.169.254 等）与私网 IP 跳转。", "Outbound HTTP enforces allowed_hosts exact/subdomain matching and blocks cloud metadata endpoints and private IP redirects."),
					},
					{
						key: a.devGuideText("本地开发者信任", "Local Dev Trust Key"),
						val: a.devGuideText("开发自签插件时，启动 MyCode 前设置环境变量 MYCODE_PLUGIN_TRUSTED_PUBKEYS=<公钥hex> 即可让客户端将该公钥识别为受信任签名。", "During local development, set MYCODE_PLUGIN_TRUSTED_PUBKEYS=<pubkey_hex> so MyCode trusts your local Ed25519 signing key."),
					},
				})
			},
		)
	})
}

// --- Tab 4: Pack, Sign & CLI ---

func (a *App) renderDevGuidePackagingTab(pal components.Palette, tp pluginTilePalette) {
	ui.Column().Key("dev-guide-tab-pack").Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
		a.renderDevGuideSectionCard(pal, "dg-pack-steps",
			a.devGuideText("打包、签名与本地安装全流程", "Packaging, Signing & Local Installation Workflow"),
			a.devGuideText("使用内置打包工具 tools/pluginpack 即可自动编译 Go Sidecar / Wasm 产物、写入 files_sha256、完成 Ed25519 签名并输出 .mcpkg。", "Use tools/pluginpack to build Go Sidecar/Wasm artifacts, populate files_sha256, sign with Ed25519, and emit .mcpkg archives."),
			func() {
				a.renderDevGuideCodeBlock(pal, "dg-cmd-keygen",
					a.devGuideText("1. 生成本地 Ed25519 签名密钥对（仅需一次）", "1. Generate a local Ed25519 signing keypair (once)"),
					a.devGuideText(
						`go run ./tools/pluginpack -keygen ./dev-plugin.key
# 终端会打印对应的 64 位十六进制公钥（public_key_hex），私钥以 0600 权限保存在 ./dev-plugin.key`,
						`go run ./tools/pluginpack -keygen ./dev-plugin.key
# Prints the 64-hex public_key_hex and writes the 0600 private key to ./dev-plugin.key`,
					))

				a.renderDevGuideCodeBlock(pal, "dg-cmd-pack",
					a.devGuideText("2. 打包并验签 .mcpkg（支持单插件增量打包）", "2. Build, sign, and verify your .mcpkg archive"),
					a.devGuideText(
						`# 使用自建私钥打包单个插件（自动按当前平台编译 sidecar 或 wasm）
go run ./tools/pluginpack \
  -plugins-dir ./plugins \
  -only my-hello-plugin \
  -out ./dist/plugins \
  -sign-key-file ./dev-plugin.key

# 或者使用临时密钥快速本地验证格式与结构：
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -out ./dist/plugins -ephemeral-key`,
						`# Build & sign a single plugin for your current platform (sidecar or wasm)
go run ./tools/pluginpack \
  -plugins-dir ./plugins \
  -only my-hello-plugin \
  -out ./dist/plugins \
  -sign-key-file ./dev-plugin.key

# Or quickly validate archive structure locally with an ephemeral key:
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -out ./dist/plugins -ephemeral-key`,
					))

				a.renderDevGuideCodeBlock(pal, "dg-cmd-cli",
					a.devGuideText("3. 通过 CLI 或图形界面安装（支持本地 .mcpkg 与 GitHub 在线安装）", "3. Install via UI or CLI (local .mcpkg, HTTPS URL, or GitHub)"),
					a.devGuideText(
						`# 方式 A：点击右上角「安装插件」，可选择本地 .mcpkg 或直接粘贴 GitHub 仓库地址在线安装

# 方式 B：命令行安装（支持本地包、HTTPS 直链或 owner/repo[@tag]）
mycode plugin install --yes-grant ./dist/plugins/my-hello-plugin-1.0.0-darwin-arm64.mcpkg
mycode plugin install --yes-grant https://github.com/your-org/my-hello-plugin
mycode plugin install --yes-grant your-org/my-hello-plugin@v1.0.0
mycode plugin list
mycode plugin disable my-hello-plugin
mycode plugin enable my-hello-plugin
mycode plugin rollback my-hello-plugin
mycode plugin uninstall my-hello-plugin`,
						`# Option A: Click "Install Plugin" above to pick a local .mcpkg or paste a GitHub repo / URL

# Option B: Install from the CLI (local archive, HTTPS URL, or owner/repo[@tag])
mycode plugin install --yes-grant ./dist/plugins/my-hello-plugin-1.0.0-darwin-arm64.mcpkg
mycode plugin install --yes-grant https://github.com/your-org/my-hello-plugin
mycode plugin install --yes-grant your-org/my-hello-plugin@v1.0.0
mycode plugin list
mycode plugin disable my-hello-plugin
mycode plugin enable my-hello-plugin
mycode plugin rollback my-hello-plugin
mycode plugin uninstall my-hello-plugin`,
					))

				a.renderDevGuideCodeBlock(pal, "dg-cmd-github-release",
					a.devGuideText("4. 发布到 GitHub Releases（让其他人直接粘贴仓库地址一键安装）", "4. Publish to GitHub Releases for one-click online installation"),
					a.devGuideText(
						`# 为多个平台交叉编译并合并 catalog.json 与 SHA256SUMS.txt：
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos darwin  -goarch arm64 -out ./dist/release -sign-key-file ./dev-plugin.key
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos darwin  -goarch amd64 -out ./dist/release -sign-key-file ./dev-plugin.key -merge-catalog
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos linux   -goarch amd64 -out ./dist/release -sign-key-file ./dev-plugin.key -merge-catalog
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos windows -goarch amd64 -out ./dist/release -sign-key-file ./dev-plugin.key -merge-catalog

# 将 ./dist/release 下的所有 *.mcpkg、catalog.json 与 SHA256SUMS.txt 上传至 GitHub Release：
gh release create v1.0.0 ./dist/release/* --title "v1.0.0"
# 之后用户只需在「安装插件」粘贴 https://github.com/<owner>/<repo> 即可自动匹配系统架构并校验 SHA-256`,
						`# Cross-build & merge catalog.json + SHA256SUMS.txt for multiple platforms:
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos darwin  -goarch arm64 -out ./dist/release -sign-key-file ./dev-plugin.key
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos darwin  -goarch amd64 -out ./dist/release -sign-key-file ./dev-plugin.key -merge-catalog
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos linux   -goarch amd64 -out ./dist/release -sign-key-file ./dev-plugin.key -merge-catalog
go run ./tools/pluginpack -plugins-dir ./plugins -only my-hello-plugin -goos windows -goarch amd64 -out ./dist/release -sign-key-file ./dev-plugin.key -merge-catalog

# Upload *.mcpkg, catalog.json, and SHA256SUMS.txt to a GitHub Release:
gh release create v1.0.0 ./dist/release/* --title "v1.0.0"
# Users can then paste https://github.com/<owner>/<repo> in "Install Plugin" for auto OS/arch matching & SHA-256 verification`,
					))

				a.renderDevGuideCodeBlock(pal, "dg-cmd-test",
					a.devGuideText("5. 使用 Go SDK 合规测试套件自动化验证", "5. Automated compliance testing with Go SDK"),
					a.devGuideText(
						`# 在插件目录或 sdk/plugin-go 中运行单元测试（纯标准库，CGO_ENABLED=0）
CGO_ENABLED=0 go test -v ./...
CGO_ENABLED=0 go vet ./...`,
						`# Run unit & plugintest compliance tests (stdlib-only, CGO_ENABLED=0)
CGO_ENABLED=0 go test -v ./...
CGO_ENABLED=0 go vet ./...`,
					))
			},
		)

		// Ready-to-test Call-to-Action Card
		components.Card(pal).Key("dg-pack-cta").Style(
			components.SettingsGroupSurface(pal),
			s.Radius(14),
			s.Padding(16, 18),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(12), s.Wrap(true)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(12), s.Grow(1), s.MinWidth(220)).Children(func() {
					components.AppIconTile(icons.sparkles, tp.emeraldBg, tp.emeraldFg, 36)
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text(a.devGuideText("已经打好 .mcpkg 或发布到 GitHub Releases？", "Packaged a .mcpkg or published to GitHub Releases?")).Style(
							s.FontSize(13.5),
							s.FontWeight(components.WeightSemibold),
							s.TextColor(pal.Text),
						)
						ui.Text(a.devGuideText("支持直接粘贴 GitHub 仓库/链接在线安装，或选择本地 .mcpkg 文件，在权限审核确认后即可热加载运行。", "Paste a GitHub repo/URL to install online or pick a local .mcpkg file to review permissions and hot-install immediately.")).Style(
							s.FontSize(12),
							s.TextColor(pal.TextSecondary),
						)
					})
				})
				if a.Plugins != nil {
					components.PrimaryButton(pal, a.t("plugins.devGuideTestInstall"), icons.plus).
						Key("dev-guide-bottom-install").
						OnClick(func() { a.openPluginInstallModal(0) })
				}
			})
		})
	})
}

// --- Shared Dev Guide Building Blocks ---

type devGuideKV struct {
	key  string
	val  string
	mono bool
}

func (a *App) renderDevGuideSectionCard(pal components.Palette, key, title, subtitle string, body func()) {
	components.Card(pal).Key(key).Style(
		components.SettingsGroupSurface(pal),
		s.Radius(14),
		s.Padding(16, 18),
		s.Gap(12),
	).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
			ui.Text(title).Style(
				s.FontSize(14),
				s.FontWeight(components.WeightSemibold),
				s.TextColor(pal.Text),
			)
			if subtitle != "" {
				ui.Text(subtitle).Style(
					s.FontSize(12),
					s.LineHeight(1.45),
					s.TextColor(pal.TextMuted),
				)
			}
		})
		if body != nil {
			body()
		}
	})
}

func (a *App) renderDevGuideKVTable(pal components.Palette, rows []devGuideKV) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Radius(10),
		s.Background(pal.SurfaceMuted),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
		s.Padding(4, 12),
	).Children(func() {
		for i, row := range rows {
			r := row
			if i > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle))
			}
			ui.Row().Style(s.Width(s.Fill), s.Padding(8, 0), s.Align(s.Start), s.Gap(12)).Children(func() {
				ui.Box().Style(s.Width(136), s.NoShrink(true)).Children(func() {
					ui.Text(r.key).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11.5),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
					)
				})
				valAttrs := []s.Attr{
					s.Grow(1),
					s.MinWidth(0),
					s.FontSize(11.5),
					s.LineHeight(1.5),
					s.TextColor(pal.TextSecondary),
				}
				if r.mono {
					valAttrs = append(valAttrs, s.Font(pal.EffectiveMonoFont()))
				}
				ui.Text(r.val).Selectable().Style(valAttrs...)
			})
		}
	})
}

func (a *App) renderDevGuideCodeBlock(pal components.Palette, key, header, code string) {
	codeBg := s.LightDark(s.Hex("#F6F7FA"), s.RGBA(255, 255, 255, 0.04))
	headBg := s.LightDark(s.Hex("#ECEEF4"), s.RGBA(255, 255, 255, 0.06))
	snippet := strings.TrimSpace(code)
	copyLbl := a.t("plugins.devGuideCopy")

	ui.Column().Key(key).Style(
		s.Width(s.Fill),
		s.Radius(10),
		s.Background(codeBg),
		s.BorderWidth(0.5),
		s.BorderColor(pal.BorderSubtle),
		s.Overflow(s.Clip),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(6, 12),
			s.Background(headBg),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(8),
			s.BorderWidth(0, 0, 0.5, 0),
			s.BorderColor(pal.BorderSubtle),
		).Children(func() {
			ui.Text(header).Style(
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(11),
				s.FontWeight(components.WeightMedium),
				s.TextColor(pal.TextSecondary),
				s.SingleLine(true),
			)
			copyBtn := ui.ButtonBase().Group().Key(key+"-copy").Label(fmt.Sprintf("%s %s", copyLbl, header)).Style(
				s.Padding(3, 8),
				s.Radius(6),
				s.Gap(4),
				s.Align(s.Center),
				s.Cursor(s.CursorPointer),
				s.NoShrink(true),
				s.TextColor(pal.TextSecondary),
				s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text)),
				components.PressScale(0.95),
				components.HoverTransition,
			).OnClick(func() {
				a.writeClipboardText(snippet)
				a.toast(a.t("plugins.devGuideCopied"))
			})
			copyBtn.Children(func() {
				ui.Icon(icons.copyIcon).Style(s.FontSize(11.5), components.IconHoverAttr(icons.copyIcon))
				ui.Text(copyLbl).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.SingleLine(true))
			})
		})

		ui.Box().Style(s.Width(s.Fill), s.Padding(11, 13)).Children(func() {
			ui.Text(snippet).Selectable().Style(
				s.Width(s.Fill),
				s.Font(pal.EffectiveMonoFont()),
				s.FontSize(11.5),
				s.LineHeight(1.55),
				s.TextColor(pal.Text),
			)
		})
	})
}

const devGuideSidecarManifestSnippet = `{
  "id": "my-hello-plugin",
  "name": { "zh-Hans": "我的示例插件", "en": "My Hello Plugin" },
  "version": "1.0.0",
  "description": {
    "zh-Hans": "展示原生 SDUI 页面、顶栏插槽与 KV 计数器的最小 Sidecar 插件。",
    "en": "Minimal sidecar plugin with a native SDUI page, top-bar slot, and KV counter."
  },
  "author": "Your Name",
  "runtime": "sidecar",
  "entrypoint": "my-hello-plugin",
  "lazy_activation": true,
  "permissions": ["ui.slot", "kv.storage"],
  "pages": [
    {
      "id": "hello",
      "route": "hello",
      "title": { "zh-Hans": "示例插件", "en": "Hello" },
      "sidebar_nav": true,
      "priority": 40
    }
  ]
}`

const devGuideSidecarGoSnippet = `package main

import (
	"context"
	"fmt"
	"os"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func main() {
	srv := sidecar.NewServer(os.Stdin, os.Stdout)
	clicks := 0

	render := func() sdui.UINode {
		return sdui.Column("root", 14,
			sdui.Card("hero",
				sdui.Text("title", "Hello MyCode Plugin", "title"),
				sdui.Text("count", fmt.Sprintf("Clicked: %d", clicks), "muted"),
				sdui.Button("inc", "Click +1", "primary", "increment"),
			),
		)
	}

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			root := render()
			return &sdui.UIResponse{Root: &root}, nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "increment" {
				clicks++
			}
			root := render()
			return &sdui.UIResponse{
				Root:  &root,
				Toast: sdui.ToastBi("已更新计数", "Counter updated", sdui.ToneSuccess),
			}, nil
		},
	)
	_ = srv.Serve(context.Background())
}`

const devGuideACPManifestSnippet = `{
  "id": "my-acp-agent",
  "name": { "zh-Hans": "自定义 ACP Agent", "en": "My ACP Agent" },
  "version": "1.0.0",
  "description": {
    "zh-Hans": "将支持 ACP 协议的自定义 CLI Agent 接入 MyCode。",
    "en": "Connect any ACP-compatible CLI coding agent to MyCode."
  },
  "author": "Your Name",
  "runtime": "acp_spec",
  "permissions": ["agent.provider"],
  "agent": {
    "provider_id": "my-agent",
    "display_name": "My Agent",
    "label": "My Agent CLI",
    "binary": "my-agent",
    "brand_svg_file": "brand.svg",
    "capabilities": {
      "supports_resume": true,
      "supports_interactive": true
    },
    "acp": {
      "args": ["agent", "stdio"],
      "label": "my-agent agent stdio",
      "auth_method": "auto"
    }
  }
}`

const devGuideUIPatchManifestSnippet = `{
  "id": "my-team-theme",
  "name": { "zh-Hans": "团队主题定制", "en": "Team Theme Patch" },
  "version": "1.0.0",
  "description": {
    "zh-Hans": "零二进制声明式品牌主题与界面定制示例。",
    "en": "Zero-binary declarative workspace theme and UI patch example."
  },
  "author": "Your Team",
  "runtime": "ui_patch",
  "permissions": ["ui.theme", "ui.patch"],
  "theme_override": {
    "accent_light": "#2563EB",
    "accent_dark": "#60A5FA",
    "app_name": "TeamCode",
    "footer_text": "团队研发环境"
  }
}`
