package mycodeui

import (
	"fmt"
	"runtime/debug"
	"strings"
	"sync"

	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type ossComponent struct {
	ID           string
	Name         string
	Module       string
	Version      string
	SPDX         string // "MIT" | "BSD-3-Clause" | "Apache-2.0" | "MPL-2.0" | "OFL-1.1"
	LicenseGroup string // "MIT" | "BSD" | "Apache-2.0" | "Other"
	Category     string // "ui" | "sandbox" | "storage" | "network" | "security" | "runtime" | "assets"
	Section      string // "direct" | "foundational" | "assets"
	Copyright    string
	Homepage     string
	RoleZh       string
	RoleEn       string
}

var (
	buildDepVersionsOnce sync.Once
	buildDepVersions     map[string]string
)

func compiledModuleVersion(modPath, fallback string) string {
	buildDepVersionsOnce.Do(func() {
		buildDepVersions = make(map[string]string)
		if info, ok := debug.ReadBuildInfo(); ok && info != nil {
			for _, dep := range info.Deps {
				if dep == nil {
					continue
				}
				ver := dep.Version
				if dep.Replace != nil && dep.Replace.Version != "" {
					ver = dep.Replace.Version
				}
				if ver != "" {
					buildDepVersions[dep.Path] = ver
				}
			}
		}
	})
	if v, ok := buildDepVersions[modPath]; ok && v != "" && v != "(devel)" {
		return v
	}
	return fallback
}

func mycodeOSSCatalog() []ossComponent {
	raw := []ossComponent{
		// Direct Go module dependencies (from go.mod)
		{
			ID: "mygo", Name: "MyGo", Module: "github.com/egoist/mygo", Version: "v1.0.0-beta.12",
			SPDX: "MIT", LicenseGroup: "MIT", Category: "ui", Section: "direct",
			Copyright: "MyGo Contributors", Homepage: "https://github.com/egoist/mygo",
			RoleZh: "跨平台零 CGO 原生 GPU UI 框架，驱动 MyCode 桌面端界面布局、信号响应与平滑动效。",
			RoleEn: "Cross-platform Zero-CGO native GPU UI framework powering MyCode's desktop layout, signals, and motion.",
		},
		{
			ID: "wazero", Name: "wazero", Module: "github.com/tetratelabs/wazero", Version: "v1.12.0",
			SPDX: "Apache-2.0", LicenseGroup: "Apache-2.0", Category: "sandbox", Section: "direct",
			Copyright: "Tetrate Labs, Inc.", Homepage: "https://wazero.io",
			RoleZh: "零依赖纯 Go WebAssembly 运行时，为 L1 进程内插件提供内存隔离与低延迟沙箱执行。",
			RoleEn: "Zero-dependency pure-Go WebAssembly runtime executing isolated L1 in-process plugins.",
		},
		{
			ID: "go-sqlite3", Name: "ncruces/go-sqlite3", Module: "github.com/ncruces/go-sqlite3", Version: "v0.39.0",
			SPDX: "MIT", LicenseGroup: "MIT", Category: "storage", Section: "direct",
			Copyright: "Nuno Cruces", Homepage: "https://github.com/ncruces/go-sqlite3",
			RoleZh: "零 CGO SQLite 数据库驱动（基于 wazero 编译），持久化存储插件清单、版本快照与本地 KV 状态。",
			RoleEn: "Zero-CGO SQLite driver powered by wazero, persisting plugin records, version snapshots, and KV state.",
		},
		{
			ID: "yamux", Name: "HashiCorp yamux", Module: "github.com/hashicorp/yamux", Version: "v0.1.2",
			SPDX: "MPL-2.0", LicenseGroup: "Other", Category: "network", Section: "direct",
			Copyright: "HashiCorp, Inc.", Homepage: "https://github.com/hashicorp/yamux",
			RoleZh: "多路复用会话传输库，用于在单条安全隧道上并发承载远程会话流、终端与文件同步。",
			RoleEn: "Connection multiplexing library carrying concurrent remote chat streams, terminals, and sync over one tunnel.",
		},
		{
			ID: "x-crypto", Name: "golang.org/x/crypto", Module: "golang.org/x/crypto", Version: "v0.61.0",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "security", Section: "direct",
			Copyright: "The Go Authors", Homepage: "https://pkg.go.dev/golang.org/x/crypto",
			RoleZh: "Go 官方密码学扩展库，支撑 SSH 远程隧道认证、插件敏感配置加密与现代加密原语。",
			RoleEn: "Go supplementary cryptography library powering SSH tunnels, encrypted plugin secrets, and key derivation.",
		},
		{
			ID: "x-net", Name: "golang.org/x/net", Module: "golang.org/x/net", Version: "v0.65.0",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "network", Section: "direct",
			Copyright: "The Go Authors", Homepage: "https://pkg.go.dev/golang.org/x/net",
			RoleZh: "Go 官方网络扩展库，提供 HTTP/2、WebSocket 与网络协议控制能力。",
			RoleEn: "Go supplementary networking packages providing HTTP/2, WebSocket, and transport control.",
		},
		{
			ID: "x-image", Name: "golang.org/x/image", Module: "golang.org/x/image", Version: "v0.49.0",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "ui", Section: "direct",
			Copyright: "The Go Authors", Homepage: "https://pkg.go.dev/golang.org/x/image",
			RoleZh: "Go 官方图像编解码与缩放扩展库，用于聊天图片附件、头像与手机镜像帧处理。",
			RoleEn: "Go supplementary image codecs and scalers for chat attachments, avatars, and device mirror frames.",
		},
		{
			ID: "x-sys", Name: "golang.org/x/sys", Module: "golang.org/x/sys", Version: "v0.51.0",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "runtime", Section: "direct",
			Copyright: "The Go Authors", Homepage: "https://pkg.go.dev/golang.org/x/sys",
			RoleZh: "Go 官方跨平台系统调用封装，支撑进程信号、文件权限控制与终端环境探测。",
			RoleEn: "Low-level OS syscall wrappers for process signals, file permissions, and terminal probing.",
		},
		{
			ID: "x-text", Name: "golang.org/x/text", Module: "golang.org/x/text", Version: "v0.45.0",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "ui", Section: "direct",
			Copyright: "The Go Authors", Homepage: "https://pkg.go.dev/golang.org/x/text",
			RoleZh: "Go 官方文本国际化与编码处理库，支持多语言本地化与 Unicode 规范化。",
			RoleEn: "Go supplementary internationalization and Unicode text normalization library.",
		},

		// Foundational runtime dependencies
		{
			ID: "purego", Name: "ebitengine/purego", Module: "github.com/ebitengine/purego", Version: "v0.11.3",
			SPDX: "Apache-2.0", LicenseGroup: "Apache-2.0", Category: "runtime", Section: "foundational",
			Copyright: "The Ebitengine Authors", Homepage: "https://github.com/ebitengine/purego",
			RoleZh: "零 CGO 动态系统库绑定层，让纯 Go 二进制直接调用 macOS 原生图形框架与系统能力。",
			RoleEn: "Zero-CGO dynamic library loader allowing pure-Go binaries to invoke native OS frameworks.",
		},
		{
			ID: "typesetting", Name: "go-text/typesetting", Module: "github.com/go-text/typesetting", Version: "v0.3.5",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "ui", Section: "foundational",
			Copyright: "The go-text Authors", Homepage: "https://github.com/go-text/typesetting",
			RoleZh: "纯 Go 字体排版与 HarfBuzz 级文本整形引擎，保障中日韩多语言字形与等宽数字精准对齐。",
			RoleEn: "Pure-Go text shaping and font layout engine ensuring crisp CJK glyph rendering and tabular numerals.",
		},
		{
			ID: "circl", Name: "Cloudflare CIRCL", Module: "github.com/cloudflare/circl", Version: "v1.6.5",
			SPDX: "BSD-3-Clause", LicenseGroup: "BSD", Category: "security", Section: "foundational",
			Copyright: "Cloudflare, Inc.", Homepage: "https://github.com/cloudflare/circl",
			RoleZh: "Cloudflare 现代密码学库，为安全连接与密钥交换提供高强度密码算法支持。",
			RoleEn: "Cloudflare Interoperable Reusable Cryptographic Library supporting modern security primitives.",
		},
		{
			ID: "sqlite3-wasm", Name: "go-sqlite3-wasm", Module: "github.com/ncruces/go-sqlite3-wasm/v6", Version: "v6.8.35500",
			SPDX: "MIT", LicenseGroup: "MIT", Category: "storage", Section: "foundational",
			Copyright: "Nuno Cruces & SQLite Authors", Homepage: "https://github.com/ncruces/go-sqlite3",
			RoleZh: "内嵌 SQLite WebAssembly 引擎二进制模块，实现全平台一致的免 CGO 数据库执行。",
			RoleEn: "Embedded SQLite WebAssembly engine providing portable CGO-free database execution.",
		},
		{
			ID: "julianday", Name: "ncruces/julianday", Module: "github.com/ncruces/julianday", Version: "v1.0.0",
			SPDX: "MIT", LicenseGroup: "MIT", Category: "runtime", Section: "foundational",
			Copyright: "Nuno Cruces", Homepage: "https://github.com/ncruces/julianday",
			RoleZh: "轻量儒略日时间转换库，用于 SQLite 高精度时间戳与日期索引计算。",
			RoleEn: "Lightweight Julian day calendar conversion library supporting SQLite timestamp indexing.",
		},

		// Embedded engines, fonts & visual assets
		{
			ID: "ghostty", Name: "libghostty-vt (Ghostty)", Module: "github.com/ghostty-org/ghostty", Version: "Embedded",
			SPDX: "MIT", LicenseGroup: "MIT", Category: "assets", Section: "assets",
			Copyright: "Copyright (c) 2024 Mitchell Hashimoto, Ghostty contributors", Homepage: "https://ghostty.org",
			RoleZh: "高性能原生终端仿真内核，支撑 MyCode 内置交互式终端与 Agent TUI 实时渲染。",
			RoleEn: "High-performance native terminal emulation library powering MyCode's embedded terminal and Agent TUI.",
		},
		{
			ID: "inter", Name: "Inter Font Family", Module: "rsms.me/inter", Version: "v4.x",
			SPDX: "OFL-1.1", LicenseGroup: "Other", Category: "assets", Section: "assets",
			Copyright: "The Inter Project Authors (Rasmus Andersson)", Homepage: "https://rsms.me/inter/",
			RoleZh: "专为高分辨率屏幕设计的开源无衬线字体，提供 Regular / Medium / SemiBold 光学字重与等宽数字。",
			RoleEn: "Screen-optimized open source typeface providing optical weights and crisp tabular numerals.",
		},
		{
			ID: "lobe-icons", Name: "LobeHub Icons & Agent Marks", Module: "github.com/lobehub/lobe-icons", Version: "1.107.0",
			SPDX: "MIT", LicenseGroup: "MIT", Category: "assets", Section: "assets",
			Copyright: "Copyright (c) 2023 LobeHub & Agent Project Contributors", Homepage: "https://github.com/lobehub/lobe-icons",
			RoleZh: "开源 AI 品牌矢量图标集（含 Claude、Gemini、Codex、DeepSeek、Oh My Pi 等 Agent 标识资源）。",
			RoleEn: "Open source AI brand SVG marks (including Claude, Gemini, Codex, DeepSeek, and Oh My Pi emblems).",
		},
	}

	out := make([]ossComponent, len(raw))
	for i, it := range raw {
		if it.Section == "direct" || it.Section == "foundational" {
			it.Version = compiledModuleVersion(it.Module, it.Version)
		}
		out[i] = it
	}
	return out
}

type spdxClauseSummary struct {
	url         string
	permissions string
	conditions  string
	limitations string
	summary     string
}

func (a *App) spdxClauseInfo(spdx string) spdxClauseSummary {
	switch spdx {
	case "MIT":
		return spdxClauseSummary{
			url:         "https://spdx.org/licenses/MIT.html",
			permissions: a.settingsBi("商业使用 · 修改 · 分发 · 私有使用", "Commercial use · Modification · Distribution · Private use"),
			conditions:  a.settingsBi("在副本与主要部分中保留原始版权与许可声明", "Include original copyright and license notice"),
			limitations: a.settingsBi("按原样提供，不附带明示或默示担保", "Provided as-is without warranty or liability"),
			summary:     a.settingsBi("简洁宽松的 MIT 开源协议：允许在商业和开源项目中自由集成、修改与再分发，只需保留原始版权及许可声明。", "Concise permissive license permitting commercial integration, modification, and redistribution with attribution."),
		}
	case "Apache-2.0":
		return spdxClauseSummary{
			url:         "https://spdx.org/licenses/Apache-2.0.html",
			permissions: a.settingsBi("商业使用 · 修改 · 分发 · 专利授权 · 私有使用", "Commercial use · Modification · Distribution · Patent grant"),
			conditions:  a.settingsBi("保留版权、许可与 NOTICE 声明，修改文件需标注变更", "Preserve copyright/NOTICE and document file changes"),
			limitations: a.settingsBi("不授予商标使用权，按原样提供无担保", "No trademark grant; provided without warranty or liability"),
			summary:     a.settingsBi("企业级宽松协议：除允许自由商用与修改外，还提供明确的贡献者专利授权保护，适合核心运行时与沙箱组件。", "Enterprise-friendly permissive license featuring an explicit contributor patent grant alongside attribution rules."),
		}
	case "MPL-2.0":
		return spdxClauseSummary{
			url:         "https://spdx.org/licenses/MPL-2.0.html",
			permissions: a.settingsBi("商业使用 · 修改 · 分发 · 专利授权 · 私有使用", "Commercial use · Modification · Distribution · Patent grant"),
			conditions:  a.settingsBi("对 MPL 源文件本身的修改需公开同文件源码；未修改调用无需开源宿主项目", "Disclose modifications to MPL files; unmodified linking keeps host license independent"),
			limitations: a.settingsBi("不授予商标使用权，按原样提供无担保", "No trademark grant; provided without warranty or liability"),
			summary:     a.settingsBi("文件级弱 Copyleft 协议：允许在商业软件中自由链接与分发未修改的依赖模块，同时兼顾开源贡献回馈。", "File-level weak copyleft license allowing unmodified library linking in commercial apps while keeping file edits open."),
		}
	case "OFL-1.1":
		return spdxClauseSummary{
			url:         "https://spdx.org/licenses/OFL-1.1.html",
			permissions: a.settingsBi("商业嵌入 · 分发 · 自由排版 · 衍生字体创作", "Commercial embedding · Distribution · Derivative fonts"),
			conditions:  a.settingsBi("随应用嵌入分发需保留字体版权与 OFL 声明，不得单独转售字体文件", "Retain font copyright/OFL notice; do not sell font files standalone"),
			limitations: a.settingsBi("保留字体名称约束，按原样提供无担保", "Reserved font name rules apply; provided without warranty"),
			summary:     a.settingsBi("SIL 开源字体协议（OFL 1.1）：允许自由嵌入桌面应用与商业软件中分发，只需保留版权说明且不单独售卖字体本体。", "SIL Open Font License allowing free embedding in desktop and commercial apps with notice retention."),
		}
	default: // BSD-3-Clause
		return spdxClauseSummary{
			url:         "https://spdx.org/licenses/BSD-3-Clause.html",
			permissions: a.settingsBi("商业使用 · 修改 · 分发 · 私有使用", "Commercial use · Modification · Distribution · Private use"),
			conditions:  a.settingsBi("保留版权与免责声明；未经书面许可不得以作者名义背书", "Retain notices; do not use author names for endorsement"),
			limitations: a.settingsBi("按原样提供，不附带担保或责任承担", "Provided as-is without warranty or liability"),
			summary:     a.settingsBi("三条款 BSD 许可：允许商业集成与修改，但要求在源码与二进制分发中保留版权声明，且不得未经授权以原作者名义背书。", "Three-clause BSD license allowing commercial use and modification while barring unauthorized author endorsement."),
		}
	}
}

func (a *App) buildMyCodeThirdPartyNotices(items []ossComponent) string {
	var b strings.Builder
	ver := "v" + strings.TrimPrefix(a.currentAppVersion(), "v")
	fmt.Fprintf(&b, "MyCode %s — Third-Party Open Source Notices\n", ver)
	b.WriteString(strings.Repeat("=", 56) + "\n\n")
	b.WriteString("MyCode & Plugin Go SDK (sdk/plugin-go)\n")
	b.WriteString("License: MIT License (https://spdx.org/licenses/MIT.html)\n")
	b.WriteString("Copyright (c) 2026 MuRong\n\n")
	fmt.Fprintf(&b, "Tracked Third-Party Components: %d\n", len(items))
	b.WriteString(strings.Repeat("-", 56) + "\n\n")
	for _, it := range items {
		fmt.Fprintf(&b, "- %s (%s @ %s)\n", it.Name, it.Module, it.Version)
		fmt.Fprintf(&b, "  License: %s (https://spdx.org/licenses/%s.html)\n", it.SPDX, it.SPDX)
		fmt.Fprintf(&b, "  Copyright: %s\n", it.Copyright)
		fmt.Fprintf(&b, "  Homepage: %s\n\n", it.Homepage)
	}
	return b.String()
}

func (a *App) ensureLicenseSignals() {
	if a.licFilterSig == nil {
		a.licFilterSig = ui.NewSignal(0)
	}
	if a.licSearchSig == nil {
		a.licSearchSig = ui.NewSignal("")
	}
	if a.licExpandedSig == nil {
		a.licExpandedSig = ui.NewSignal("")
	}
}

func licenseCategoryVisual(at mesoAboutTokens, pal components.Palette, cat string) (*ui.SVG, s.Color, s.Color) {
	switch cat {
	case "ui":
		return icons.paletteIcon, at.accentBg, at.accentFg
	case "sandbox":
		return icons.shield, at.amberBg, at.amberFg
	case "storage":
		return icons.fileCode, at.indigoBg, at.indigoFg
	case "network":
		return icons.globe, at.emeraldBg, at.emeraldFg
	case "security":
		return icons.shield, at.amberBg, at.amberFg
	case "assets":
		return icons.sparkles, at.indigoBg, at.indigoFg
	default:
		return icons.terminal, pal.SurfaceActive, pal.TextSecondary
	}
}

func licenseSPDXBadgeColors(at mesoAboutTokens, pal components.Palette, spdx string) (s.Color, s.Color) {
	switch spdx {
	case "MIT":
		return at.accentBg, at.accentFg
	case "BSD-3-Clause", "BSD-2-Clause":
		return at.emeraldBg, at.emeraldFg
	case "Apache-2.0":
		return at.amberBg, at.amberFg
	case "MPL-2.0", "OFL-1.1":
		return at.indigoBg, at.indigoFg
	default:
		return pal.SurfaceActive, pal.TextSecondary
	}
}

// renderSettingsLicenses renders the Meso-styled Third-Party Licenses & Open
// Source Compliance page with live compiled module versions, SPDX filters,
// real-time keyword search, expandable clause breakdowns, and one-click export.
func (a *App) renderSettingsLicenses(pal components.Palette, globalQuery string) bool {
	a.ensureLicenseSignals()
	catalog := mycodeOSSCatalog()

	if globalQuery != "" {
		matchedPage := matchesQuery(globalQuery, a.t("settings.nav.licenses"), a.t("settings.group.about"), a.t("settings.licenses.subtitle"),
			"license", "spdx", "mit", "bsd", "apache", "mpl", "ofl", "third-party", "open source", "许可", "开源", "三方", "协议")
		if !matchedPage {
			anyComp := false
			for _, it := range catalog {
				if matchesQuery(globalQuery, it.Name, it.Module, it.SPDX, it.Copyright, it.RoleZh, it.RoleEn) {
					anyComp = true
					break
				}
			}
			if !anyComp {
				return false
			}
		}
	}

	at := mesoAboutPalette()
	tok := components.MesoSettingsTokens()

	directCount, foundCount, assetCount := 0, 0, 0
	byGroup := map[string]int{"MIT": 0, "BSD": 0, "Apache-2.0": 0, "Other": 0}
	for _, it := range catalog {
		byGroup[it.LicenseGroup]++
		switch it.Section {
		case "direct":
			directCount++
		case "foundational":
			foundCount++
		default:
			assetCount++
		}
	}

	ui.Column().Key("sec-licenses").Style(s.Width(s.Fill), s.Gap(14)).Children(func() {
		if globalQuery != "" {
			renderSettingsSectionHeader(pal, a.t("settings.nav.licenses"), a.t("settings.licenses.subtitle"))
		}

		// 1. Optical Open Source Acknowledgments Hero Card
		if globalQuery == "" {
			a.renderLicensesHeroCard(pal, at, catalog)
			a.renderLicensesKPIStrip(pal, at, len(catalog), directCount, foundCount, assetCount, byGroup)
		}

		// 2. Interactive SPDX Filter + Immersive Search Toolbar (kept outside inner Dynamic for focus/IME stability)
		if globalQuery == "" {
			ui.Row().Key("lic-toolbar").Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(10), s.Wrap(true)).Children(func() {
				components.Segmented(pal, a.licFilterSig, false,
					a.settingsBi(fmt.Sprintf("全部 (%d)", len(catalog)), fmt.Sprintf("All (%d)", len(catalog))),
					fmt.Sprintf("MIT (%d)", byGroup["MIT"]),
					fmt.Sprintf("BSD (%d)", byGroup["BSD"]),
					fmt.Sprintf("Apache (%d)", byGroup["Apache-2.0"]),
					a.settingsBi(fmt.Sprintf("其他 (%d)", byGroup["Other"]), fmt.Sprintf("Other (%d)", byGroup["Other"])),
				)

				ui.Row().Key("lic-search-box").Group().Style(
					s.Width(226),
					s.Height(30),
					s.Padding(0, 9),
					s.Gap(6),
					s.Radius(8),
					components.SearchFieldSurface(pal),
					s.Align(s.Center),
				).Children(func() {
					ui.Icon(icons.search).Style(s.FontSize(12.5), s.TextColor(pal.IconMuted), s.NoShrink(true))
					ui.TextInputBase(a.licSearchSig).
						Placeholder(a.settingsBi("搜索组件、模块或协议...", "Filter modules or SPDX...")).
						Key("lic-search-input").
						Style(s.PlaceholderColor(pal.TextMuted), s.FontSize(12), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
					ui.Show(func() bool { return strings.TrimSpace(a.licSearchSig.Get()) != "" }, func() {
						clr := ui.ButtonBase().Key("lic-search-clear").Label("Clear license search").Style(
							s.Width(16),
							s.Height(16),
							s.Radius(components.RadiusPill),
							s.Align(s.Center),
							s.Justify(s.Center),
							s.Background(pal.SurfaceActive),
							s.Cursor(s.CursorPointer),
							s.NoShrink(true),
						).OnClick(func() {
							a.licSearchSig.Set("")
						})
						clr.Children(func() {
							ui.Text("×").Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextMuted), s.SingleLine(true))
						})
					})
				})
			})
		}

		// 3. Reactive Filtered Component Groups (isolated inside inner Dynamic)
		ui.Dynamic(func() {
			filterIdx := 0
			localQ := ""
			if globalQuery == "" {
				filterIdx = a.licFilterSig.Get()
				localQ = strings.ToLower(strings.TrimSpace(a.licSearchSig.Get()))
			} else {
				localQ = globalQuery
			}
			expandedID := a.licExpandedSig.Get()

			filterGroup := ""
			switch filterIdx {
			case 1:
				filterGroup = "MIT"
			case 2:
				filterGroup = "BSD"
			case 3:
				filterGroup = "Apache-2.0"
			case 4:
				filterGroup = "Other"
			}

			var directItems, foundItems, assetItems []ossComponent
			for _, it := range catalog {
				if filterGroup != "" && it.LicenseGroup != filterGroup {
					continue
				}
				if localQ != "" {
					hay := strings.ToLower(strings.Join([]string{
						it.Name, it.Module, it.Version, it.SPDX, it.Copyright, it.RoleZh, it.RoleEn,
					}, " "))
					if !strings.Contains(hay, localQ) {
						continue
					}
				}
				switch it.Section {
				case "direct":
					directItems = append(directItems, it)
				case "foundational":
					foundItems = append(foundItems, it)
				default:
					assetItems = append(assetItems, it)
				}
			}

			ui.Column().Key("lic-groups-wrap").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				if len(directItems) == 0 && len(foundItems) == 0 && len(assetItems) == 0 {
					ui.Column().Key("lic-empty-state").Style(
						s.Width(s.Fill),
						s.Padding(28, 16),
						s.Radius(13),
						components.SettingsGroupSurface(pal),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Gap(4),
					).Children(func() {
						ui.Text(a.settingsBi("未找到匹配的开源组件", "No matching open source components")).Style(
							s.FontSize(13),
							s.FontWeight(components.WeightMedium),
							s.TextColor(pal.Text),
						)
						ui.Text(a.settingsBi("可清空搜索关键词或切回「全部」协议筛选。", "Clear the search filter or switch back to All.")).Style(
							s.FontSize(11.5),
							s.TextColor(pal.TextMuted),
						)
					})
					return
				}

				if len(directItems) > 0 {
					components.GroupedSection(pal, "lic-grp-direct",
						a.settingsBi(fmt.Sprintf("直接核心依赖 (%d)", len(directItems)), fmt.Sprintf("Direct Core Dependencies (%d)", len(directItems))),
						"",
						func() {
							for i, it := range directItems {
								a.renderLicenseComponentRow(pal, at, tok, it, expandedID == it.ID, i > 0)
							}
						},
					)
				}

				if len(foundItems) > 0 {
					components.GroupedSection(pal, "lic-grp-foundational",
						a.settingsBi(fmt.Sprintf("底层运行时依赖 (%d)", len(foundItems)), fmt.Sprintf("Foundational Runtime Modules (%d)", len(foundItems))),
						"",
						func() {
							for i, it := range foundItems {
								a.renderLicenseComponentRow(pal, at, tok, it, expandedID == it.ID, i > 0)
							}
						},
					)
				}

				if len(assetItems) > 0 {
					components.GroupedSection(pal, "lic-grp-assets",
						a.settingsBi(fmt.Sprintf("内嵌引擎、字体与图标资源 (%d)", len(assetItems)), fmt.Sprintf("Embedded Engines, Fonts & Icons (%d)", len(assetItems))),
						"",
						func() {
							for i, it := range assetItems {
								a.renderLicenseComponentRow(pal, at, tok, it, expandedID == it.ID, i > 0)
							}
						},
					)
				}
			})
		})

		// 4. First-Party MyCode & Plugin SDK License Card
		if globalQuery == "" {
			components.GroupedSection(pal, "lic-grp-first-party",
				a.settingsBi("MyCode 本体与插件 SDK 许可", "MyCode & Plugin Go SDK License"),
				"",
				func() {
					components.InsetSettingRow(pal, false,
						"MyCode & Plugin Go SDK (sdk/plugin-go)",
						a.settingsBi(
							"MyCode 桌面端核心与面向社区/企业插件开发者的 Go SDK 均遵循宽松 MIT 开源协议（Copyright © 2026 MuRong）。",
							"Both MyCode Desktop and the official Go Plugin SDK are released under the permissive MIT License (Copyright © 2026 MuRong).",
						),
						func() {
							ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
								components.Badge(at.accentBg, at.accentFg, "MIT")
								components.SecondaryButton(pal, a.settingsBi("复制声明", "Copy"), icons.copyIcon).
									Key("lic-copy-sdk").
									OnClick(func() {
										a.writeClipboardText("MyCode & Plugin Go SDK (sdk/plugin-go)\nLicense: MIT (https://spdx.org/licenses/MIT.html)\nCopyright (c) 2026 MuRong")
										a.toast(a.settingsBi("已复制 MyCode 与 SDK 许可声明", "Copied MyCode & SDK license notice"))
									})
							})
						},
					)
				},
			)
		}
	})
	return true
}

func (a *App) renderLicensesHeroCard(pal components.Palette, at mesoAboutTokens, catalog []ossComponent) {
	hero := ui.Column().Key("lic-hero-card").Style(
		s.Width(s.Fill),
		s.Padding(18, 20),
		s.Radius(16),
		s.Background(at.licHeroBg),
		s.BorderWidth(1),
		s.BorderColor(at.licHeroRim),
		s.Gap(12),
		s.Overflow(s.Clip),
	)
	hero.Draw(func(p *ui.Painter, r ui.Rect) {
		if r.W > 360 && r.H > 56 {
			dotStart := r.X + r.W*0.64
			dotEnd := r.X + r.W - 18
			for x := dotStart; x <= dotEnd; x += 14 {
				for y := r.Y + 14; y <= r.Y+r.H-14; y += 14 {
					p.Fill(ui.Rect{X: x - 1, Y: y - 1, W: 2, H: 2}, at.licHeroDot, 1)
				}
			}
		}
	})
	hero.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(16), s.Wrap(true)).Children(func() {
			ui.Box().Key("lic-icon-pedestal").Style(
				s.Width(60),
				s.Height(60),
				s.Radius(15),
				s.Background(at.indigoPedBg),
				s.BorderWidth(1),
				s.BorderColor(at.indigoPedRim),
				s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: at.pedestalShad}),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).Children(func() {
				ui.Icon(icons.scale).Style(s.FontSize(28), s.TextColor(at.indigoFg))
			})

			ui.Column().Style(s.Grow(1), s.MinWidth(230), s.Gap(5)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(at.indigoFg), s.NoShrink(true))
					ui.Text(a.settingsBi("开源合规与致谢", "Open Source Compliance & Notices")).Style(
						s.FontSize(11.5),
						s.FontWeight(components.WeightMedium),
						s.TextColor(at.indigoFg),
						s.SingleLine(true),
					)
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Wrap(true)).Children(func() {
					ui.Text(a.settingsBi("第三方开源许可声明", "Third-Party Open Source Licenses")).Style(
						s.FontSize(19),
						s.FontWeight(components.WeightSemibold),
						s.LetterSpacing(components.TrackingHeading),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					components.Badge(at.emeraldBg, at.emeraldFg, a.settingsBi("无 GPL 传染", "Zero GPL"))
					components.Badge(pal.SurfaceActive, pal.TextSecondary, a.settingsBi(fmt.Sprintf("%d 个组件", len(catalog)), fmt.Sprintf("%d Items", len(catalog))))
				})
				ui.Text(a.settingsBi(
					"致谢以下纯 Go 零 CGO 开源模块、嵌入式终端内核、字体与图标生态，共同构筑 MyCode 的原生工作台。",
					"Grateful to these pure-Go Zero-CGO modules, terminal engine, typography, and icon libraries powering MyCode.",
				)).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextMuted),
				)
			})

			components.SecondaryButton(pal, a.settingsBi("复制完整声明", "Copy All Notices"), icons.copyIcon).
				Key("lic-copy-all").
				Style(s.NoShrink(true)).
				OnClick(func() {
					a.writeClipboardText(a.buildMyCodeThirdPartyNotices(catalog))
					a.toast(a.settingsBi("已复制完整第三方开源许可声明", "Copied full third-party notices"))
				})
		})
	})
}

func (a *App) renderLicensesKPIStrip(pal components.Palette, at mesoAboutTokens, total, direct, found, assets int, byGroup map[string]int) {
	type licKPI struct {
		key   string
		icon  *ui.SVG
		bg    s.Color
		fg    s.Color
		label string
		value string
		sub   string
	}
	items := []licKPI{
		{
			key:   "lic-kpi-total",
			icon:  icons.fileCode,
			bg:    at.accentBg,
			fg:    at.accentFg,
			label: a.settingsBi("收录组件", "Tracked Items"),
			value: a.settingsBi(fmt.Sprintf("%d 个组件", total), fmt.Sprintf("%d Items", total)),
			sub:   a.settingsBi(fmt.Sprintf("%d 直接 · %d 底层 · %d 资源", direct, found, assets), fmt.Sprintf("%d direct · %d core · %d assets", direct, found, assets)),
		},
		{
			key:   "lic-kpi-compliance",
			icon:  icons.shield,
			bg:    at.emeraldBg,
			fg:    at.emeraldFg,
			label: a.settingsBi("合规状态", "Compliance"),
			value: a.settingsBi("商用友好", "Commercial Safe"),
			sub:   a.settingsBi("无 GPL / AGPL 传染条款", "Zero GPL / AGPL copyleft"),
		},
		{
			key:   "lic-kpi-spdx",
			icon:  icons.scale,
			bg:    at.indigoBg,
			fg:    at.indigoFg,
			label: a.settingsBi("SPDX 分布", "SPDX Mix"),
			value: a.settingsBi("5 类主流协议", "5 SPDX Types"),
			sub:   fmt.Sprintf("MIT %d · BSD %d · Apache %d", byGroup["MIT"], byGroup["BSD"], byGroup["Apache-2.0"]),
		},
		{
			key:   "lic-kpi-sdk",
			icon:  icons.plugin,
			bg:    at.amberBg,
			fg:    at.amberFg,
			label: a.settingsBi("本体与 SDK", "App & SDK"),
			value: "MIT License",
			sub:   "MyCode · sdk/plugin-go",
		},
	}

	ui.Row().Key("lic-kpi-strip").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Stretch)).Children(func() {
		for _, it := range items {
			card := it
			ui.Column().Key(card.key).Style(
				s.Grow(1),
				s.MinWidth(0),
				s.Padding(11, 13),
				s.Radius(13),
				components.SettingsGroupSurface(pal),
				s.Gap(5),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(7)).Children(func() {
					components.AppIconTile(card.icon, card.bg, card.fg, 24)
					ui.Text(card.label).Style(
						s.FontSize(11),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
						s.MinWidth(0),
					)
				})
				ui.Text(card.value).Style(
					s.FontSize(14.5),
					s.FontWeight(components.WeightSemibold),
					s.FontFeatures(components.TabularNums),
					s.TextColor(pal.Text),
					s.SingleLine(true),
				)
				ui.Text(card.sub).Style(
					s.FontSize(10.5),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
			})
		}
	})
}

func (a *App) renderLicenseComponentRow(pal components.Palette, at mesoAboutTokens, tok components.SettingsTokens, it ossComponent, expanded, dividerAbove bool) {
	if dividerAbove {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(pal.BorderSubtle), s.NoShrink(true))
	}

	icon, tileBg, tileFg := licenseCategoryVisual(at, pal, it.Category)
	spdxBg, spdxFg := licenseSPDXBadgeColors(at, pal, it.SPDX)

	ui.Column().Key("lic-item-"+it.ID).Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(12)).Children(func() {
			components.AppIconTile(icon, tileBg, tileFg, 32)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
					ui.Text(it.Name).Style(
						s.FontSize(13),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)
					components.Badge(pal.SurfaceActive, pal.TextSecondary, it.Version)
					components.Badge(spdxBg, spdxFg, it.SPDX)
				})
				ui.Text(it.Module).Style(
					s.Font(pal.EffectiveMonoFont()),
					s.FontSize(11),
					s.TextColor(pal.TextMuted),
					s.SingleLine(true),
				)
				ui.Text(a.settingsBi(it.RoleZh, it.RoleEn)).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextSecondary),
				)
			})

			ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
				components.GhostButton(pal, a.settingsBi("复制", "Copy"), nil, pal.TextSecondary, false).
					Key("lic-copy-" + it.ID).
					OnClick(func() {
						a.writeClipboardText(fmt.Sprintf("%s@%s (%s) — %s", it.Module, it.Version, it.SPDX, it.Homepage))
						a.toast(a.settingsBi("已复制 ", "Copied ") + it.Name)
					})

				toggleLbl := a.settingsBi("协议详情", "Details")
				if expanded {
					toggleLbl = a.settingsBi("收起", "Hide")
				}
				components.SecondaryButton(pal, toggleLbl, nil).
					Key("lic-toggle-" + it.ID).
					OnClick(func() {
						if expanded {
							a.licExpandedSig.Set("")
						} else {
							a.licExpandedSig.Set(it.ID)
						}
					})
			})
		})

		if expanded {
			brief := a.spdxClauseInfo(it.SPDX)
			ui.Column().Key("lic-detail-"+it.ID).Style(
				s.Width(s.Fill),
				s.Padding(12, 14),
				s.Radius(11),
				s.Background(tok.NestedCardBg),
				s.BorderWidth(1),
				s.BorderColor(pal.BorderSubtle),
				s.Gap(9),
			).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(8), s.Wrap(true)).Children(func() {
					ui.Text(fmt.Sprintf("%s · %s", it.SPDX, it.Copyright)).Style(
						s.FontSize(12),
						s.FontWeight(components.WeightSemibold),
						s.TextColor(pal.Text),
						s.Grow(1),
						s.MinWidth(180),
					)
					ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
						if it.Homepage != "" {
							components.GhostButton(pal, a.settingsBi("项目主页", "Homepage"), icons.external, pal.Link, false).
								Key("lic-home-" + it.ID).
								OnClick(func() {
									a.openExternalURL(it.Homepage)
								})
						}
						components.SecondaryButton(pal, a.settingsBi("复制条款摘要", "Copy Notice"), icons.copyIcon).
							Key("lic-copy-notice-" + it.ID).
							OnClick(func() {
								notice := fmt.Sprintf("%s (%s @ %s)\nLicense: %s (%s)\nCopyright: %s\nHomepage: %s",
									it.Name, it.Module, it.Version, it.SPDX, brief.url, it.Copyright, it.Homepage)
								a.writeClipboardText(notice)
								a.toast(a.settingsBi("已复制许可摘要：", "Copied notice: ") + it.Name)
							})
					})
				})

				ui.Text(brief.summary).Style(
					s.FontSize(11.5),
					s.TextColor(pal.TextSecondary),
				)

				// 3-Column SPDX Clause Matrix
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Stretch)).Children(func() {
					renderLicenseClauseBox(pal, tok, "lic-perm-"+it.ID, a.settingsBi("允许权限", "Permissions"), brief.permissions, at.emeraldFg)
					renderLicenseClauseBox(pal, tok, "lic-cond-"+it.ID, a.settingsBi("合规条件", "Conditions"), brief.conditions, at.accentFg)
					renderLicenseClauseBox(pal, tok, "lic-lim-"+it.ID, a.settingsBi("责任限制", "Limitations"), brief.limitations, pal.TextMuted)
				})

				ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Wrap(true)).Children(func() {
					ui.Text("SPDX: "+brief.url).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(10.5),
						s.TextColor(pal.TextMuted),
					)
				})
			})
		}
	})
}

func renderLicenseClauseBox(pal components.Palette, tok components.SettingsTokens, key, heading, body string, dotCol s.Color) {
	ui.Column().Key(key).Style(
		s.Grow(1),
		s.MinWidth(0),
		s.Padding(8, 10),
		s.Radius(8),
		s.Background(tok.ControlBg),
		s.Gap(4),
	).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(5)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(dotCol), s.NoShrink(true))
			ui.Text(heading).Style(
				s.FontSize(11),
				s.FontWeight(components.WeightSemibold),
				s.TextColor(pal.Text),
				s.SingleLine(true),
			)
		})
		ui.Text(body).Style(
			s.FontSize(11),
			s.TextColor(pal.TextSecondary),
		)
	})
}
