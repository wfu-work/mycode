package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

const pageSize = 24

var (
	vendorFilterKeys = []string{"all", "anthropic", "openai", "google", "deepseek", "cn", "other"}
	sortModeKeys     = []string{"default", "context_desc", "input_asc", "output_asc"}
	sourceModeKeys   = []string{"both", "models_dev", "litellm", "custom"}
	intervalHoursOpt = []int{6, 12, 24, 72, 168, 0}
)

func indexOfString(list []string, target string) int {
	for i, v := range list {
		if v == target {
			return i
		}
	}
	return 0
}

func indexOfInt(list []int, target int) int {
	for i, v := range list {
		if v == target {
			return i
		}
	}
	return 2 // 24h default
}

func (s *catalogService) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	s.mu.RLock()
	uiSt := s.ui
	cfg := s.cfg
	srcLbl := s.sourceLabel
	lastAt := s.lastSyncAt
	lastErr := s.lastSyncErr
	warnings := append([]string(nil), s.lastWarnings...)
	mdCnt := s.modelsDevCnt
	llCnt := s.liteLLMCnt
	syncing := s.syncing
	ovrCount := len(s.overrides)
	ovrs := append([]pricing.CatalogModel(nil), s.overrides...)
	s.mu.RUnlock()

	allModels := s.effectiveModels()

	var children []sdui.UINode
	if req.Kind != "settings" {
		children = append(children, sdui.PageHeader(
			"mc-hdr",
			sdui.Bi("模型预览", "Model Preview"),
			sdui.Bi("统一同步 models.dev 与 LiteLLM 模型价格与上下文容量并缓存到本地，供桌面端与各插件实时共享", "Unified model pricing & context window catalog synced from models.dev & LiteLLM into a shared local cache"),
		))
	}

	// Top status pill + 3 segmented tabs: [模型预览] [自定义覆写] [定时同步]
	syncPillText := sdui.Bi("内置兜底", "Built-in")
	syncPillTone := sdui.ToneNeutral
	if syncing {
		syncPillText = sdui.Bi("同步中…", "Syncing…")
		syncPillTone = sdui.ToneAccent
	} else if lastErr != "" {
		syncPillText = sdui.Bi("同步异常", "Sync Error")
		syncPillTone = sdui.ToneWarning
	} else if !lastAt.IsZero() {
		syncPillText = sdui.Bi("已同步 "+lastAt.Local().Format("01-02 15:04"), "Synced "+lastAt.Local().Format("01-02 15:04"))
		syncPillTone = sdui.ToneSuccess
	}

	children = append(children, sdui.Row(
		"mc-top-nav", 10, "space-between", "center",
		fitRow(
			"mc-top-left", 0, "start", "center",
			sdui.Segmented(
				"mc-tab-seg",
				"mc_active_tab",
				[]any{
					sdui.Bi(fmt.Sprintf("模型预览 (%d)", len(allModels)), fmt.Sprintf("Models (%d)", len(allModels))),
					sdui.Bi(fmt.Sprintf("自定义覆写 (%d)", ovrCount), fmt.Sprintf("Overrides (%d)", ovrCount)),
					sdui.Bi("定时同步", "Sync Settings"),
				},
				uiSt.ActiveTab,
				"switch_tab",
			),
		),
		fitRow(
			"mc-top-right", 8, "end", "center",
			sdui.StatusPillL("mc-sync-pill", syncPillText, syncPillTone),
			sdui.UINode{
				ID:       "mc-btn-sync-now",
				Kind:     sdui.NodeButton,
				ActionID: "sync_now",
				Props: map[string]any{
					"label":    sdui.Bi("立即同步", "Sync Now"),
					"variant":  "secondary",
					"icon":     "refresh",
					"disabled": syncing,
				},
			},
		),
	))

	switch uiSt.ActiveTab {
	case 1:
		children = append(children, s.renderOverridesTab(ovrs))
	case 2:
		children = append(children, s.renderSyncSettingsTab(cfg, srcLbl, lastAt, lastErr, warnings, mdCnt, llCnt, len(allModels), syncing))
	default:
		children = append(children, s.renderPreviewTab(allModels, uiSt, cfg, srcLbl, lastAt, lastErr, mdCnt, llCnt, ovrCount, syncing))
	}

	root := sdui.Column("mc-root", 14, children...)
	return &sdui.UIResponse{Root: &root}
}

func (s *catalogService) renderPreviewTab(allModels []pricing.CatalogModel, uiSt uiState, cfg SyncConfig, srcLbl string, lastAt time.Time, lastErr string, mdCnt, llCnt, ovrCount int, syncing bool) sdui.UINode {
	// Filter & sort models.
	q := strings.ToLower(strings.TrimSpace(uiSt.SearchQuery))
	filtered := make([]pricing.CatalogModel, 0, len(allModels))
	for _, m := range allModels {
		if !matchesVendorFilter(m, uiSt.VendorFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(m.ID + " " + m.Name + " " + m.Provider + " " + m.ProviderName + " " + m.Family)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		filtered = append(filtered, m)
	}
	sortCatalogModels(filtered, uiSt.SortBy)

	// KPI 1: catalog size + source split
	var k1Delta any
	if len(filtered) != len(allModels) {
		k1Delta = sdui.Bi(fmt.Sprintf("匹配 %d", len(filtered)), fmt.Sprintf("%d shown", len(filtered)))
	}
	var k1Caption any
	switch {
	case mdCnt > 0 && llCnt > 0:
		k1Caption = fmt.Sprintf("models.dev %d · LiteLLM %d", mdCnt, llCnt)
	case mdCnt > 0:
		k1Caption = sdui.Bi(fmt.Sprintf("models.dev %d · 含内置兜底", mdCnt), fmt.Sprintf("models.dev %d + built-in", mdCnt))
	case llCnt > 0:
		k1Caption = sdui.Bi(fmt.Sprintf("LiteLLM %d · 含内置兜底", llCnt), fmt.Sprintf("LiteLLM %d + built-in", llCnt))
	default:
		k1Caption = sdui.Bi(fmt.Sprintf("当前显示 %d 个内置基线模型", len(filtered)), fmt.Sprintf("%d built-in baseline models", len(filtered)))
	}

	// KPI 2: concise source headline (never truncates) + status delta + source caption
	if srcLbl == "" {
		srcLbl = "builtin"
	}
	srcHeadline := formatShortSourceName(srcLbl)
	var k2Delta any = sdui.Bi("离线", "Offline")
	var k2Caption any = sdui.Bi("点击右上角立即同步", "Click Sync Now to update")
	syncTone := sdui.ToneNeutral
	if syncing {
		k2Delta = sdui.Bi("同步中", "Syncing")
		k2Caption = sdui.Bi("正在从远程拉取目录…", "Fetching remote catalog…")
		syncTone = sdui.ToneAccent
	} else if lastErr != "" {
		k2Delta = sdui.Bi("异常", "Error")
		k2Caption = sdui.Bi("失败："+pricing.TruncateRunes(lastErr, 22), "Error: "+pricing.TruncateRunes(lastErr, 22))
		syncTone = sdui.ToneWarning
	} else if !lastAt.IsZero() {
		k2Delta = sdui.Bi("在线", "Live")
		syncTone = sdui.ToneSuccess
		if srcLbl == "models.dev + LiteLLM" {
			k2Caption = "models.dev + LiteLLM"
		} else {
			k2Caption = sdui.Bi("上次同步 "+lastAt.Local().Format("01-02 15:04"), "Updated "+lastAt.Local().Format("01-02 15:04"))
		}
	}

	// KPI 3: concise sync schedule + custom override count
	schedHeadline := formatShortSchedule(cfg)
	var k3Delta any
	k3Tone := sdui.ToneNeutral
	if ovrCount > 0 {
		k3Delta = sdui.Bi(fmt.Sprintf("%d 项覆写", ovrCount), fmt.Sprintf("%d overrides", ovrCount))
		k3Tone = sdui.ToneAccent
	} else if cfg.AutoSync && cfg.SyncIntervalHours > 0 {
		k3Delta = sdui.Bi("已启用", "Active")
	}
	k3Caption := sdui.Bi("自定义覆写 0 项 · 本地热共享", "0 overrides · local hot-cache")
	if ovrCount > 0 {
		k3Caption = sdui.Bi(fmt.Sprintf("已生效 %d 项覆写 · 优先级最高", ovrCount), fmt.Sprintf("%d custom overrides active", ovrCount))
	}

	kpis := sdui.Grid(
		"mc-kpis", 3, 10,
		kpiCard("mc-k1", sdui.Bi("已收录模型", "Catalog Models"), fmt.Sprintf("%d", len(allModels)), k1Delta, k1Caption, sdui.ToneAccent),
		kpiCard("mc-k2", sdui.Bi("同步数据源", "Data Source"), srcHeadline, k2Delta, k2Caption, syncTone),
		kpiCard("mc-k3", sdui.Bi("自动同步", "Auto Sync"), schedHeadline, k3Delta, k3Caption, k3Tone),
	)

	// Clean 2-row table toolbar (zero overlap: search grows cleanly beside compact sort segmented; vendor filter owns its own row)
	hasActiveFilter := (uiSt.VendorFilter != "" && uiSt.VendorFilter != "all") ||
		strings.TrimSpace(uiSt.SearchQuery) != "" ||
		(uiSt.SortBy != "" && uiSt.SortBy != "default")

	var vendorRight sdui.UINode
	if hasActiveFilter {
		vendorRight = fitRow(
			"mc-filter-meta", 6, "end", "center",
			sdui.UINode{
				ID:       "mc-reset-filters",
				Kind:     sdui.NodeButton,
				ActionID: "reset_filters",
				Props: map[string]any{
					"label":   sdui.Bi("重置筛选", "Reset"),
					"variant": "ghost",
				},
			},
		)
	} else {
		vendorRight = fitRow(
			"mc-filter-meta", 0, "end", "center",
			sdui.TextL("mc-hover-hint", sdui.Bi("悬停名称查看完整 ID", "Hover name for full ID"), 11, "regular", true, ""),
		)
	}

	toolbar := sdui.Column(
		"mc-toolbar", 8,
		sdui.Row(
			"mc-search-sort-row", 10, "space-between", "center",
			growCol(
				"mc-search-wrap", 0,
				sdui.UINode{
					ID:       "mc-search-in",
					Kind:     sdui.NodeInput,
					BindKey:  "mc_search",
					ActionID: "apply_search",
					Props: map[string]any{
						"variant":         "search",
						"placeholder":     sdui.Bi("搜索模型名称、ID 或厂商…", "Search model name, ID, or provider…"),
						"value":           uiSt.SearchQuery,
						"clear_action_id": "clear_search",
					},
				},
			),
			fitRow(
				"mc-sort-wrap", 6, "end", "center",
				sdui.TextL("mc-sort-lbl", sdui.Bi("排序", "Sort"), 11.5, "medium", true, ""),
				sdui.Segmented(
					"mc-sort-seg",
					"mc_sort",
					[]any{
						sdui.Bi("推荐", "Default"),
						sdui.Bi("上下文 ↓", "Context ↓"),
						sdui.Bi("输入价 ↑", "Input ↑"),
						sdui.Bi("输出价 ↑", "Output ↑"),
					},
					indexOfString(sortModeKeys, uiSt.SortBy),
					"change_sort",
				),
			),
		),
		sdui.UINode{
			ID:   "mc-vendor-row",
			Kind: sdui.NodeRow,
			Props: map[string]any{
				"gap":     8.0,
				"justify": "space-between",
				"align":   "center",
				"wrap":    true,
			},
			Children: []sdui.UINode{
				fitRow(
					"mc-vendor-wrap", 0, "start", "center",
					sdui.Segmented(
						"mc-vendor-seg",
						"mc_vendor",
						[]any{
							sdui.Bi("全部", "All"),
							"Anthropic",
							"OpenAI",
							"Google",
							"DeepSeek",
							sdui.Bi("国产", "CN"),
							sdui.Bi("其他", "Other"),
						},
						indexOfString(vendorFilterKeys, uiSt.VendorFilter),
						"filter_vendor",
					),
				),
				vendorRight,
			},
		},
	)

	// Pagination
	totalPages := int(math.Ceil(float64(len(filtered)) / float64(pageSize)))
	if totalPages < 1 {
		totalPages = 1
	}
	page := uiSt.Page
	if page < 0 {
		page = 0
	}
	if page >= totalPages {
		page = totalPages - 1
	}
	start := page * pageSize
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	pageSlice := filtered[start:end]

	rows := make([][]any, 0, len(pageSlice))
	for _, m := range pageSlice {
		ctxStr := formatWindowPair(m.ContextWindow, m.MaxOutput)
		priceStr := formatIOPair(m.InputPer1M, m.OutputPer1M)
		cacheStr := formatSinglePrice(m.CacheReadPer1M)
		caps := formatCapabilities(m)
		tip := fmt.Sprintf("%s (%s) · %s", m.Name, m.ID, m.Source)
		if m.ReleaseDate != "" {
			tip += " · " + m.ReleaseDate
		}
		if m.CacheWritePer1M > 0 {
			tip += fmt.Sprintf(" · 缓存写 %s/1M", formatSinglePrice(m.CacheWritePer1M))
		}
		nameDisp := m.Name
		if m.Source == "override" {
			nameDisp = "★ " + nameDisp
		}
		rows = append(rows, []any{
			map[string]any{"text": nameDisp, "weight": "medium", "tooltip": tip},
			map[string]any{"text": m.ProviderName, "badge": true, "tone": string(vendorBadgeTone(m.Provider))},
			map[string]any{"text": ctxStr, "mono": true, "tooltip": fmt.Sprintf("上下文 %d tokens / 最大输出 %d tokens", m.ContextWindow, m.MaxOutput)},
			map[string]any{"text": priceStr, "mono": true},
			map[string]any{"text": cacheStr, "mono": true, "muted": m.CacheReadPer1M <= 0},
			map[string]any{"text": caps, "muted": caps == "—"},
		})
	}

	tableCard := sdui.CardL(
		"mc-table-card",
		sdui.Bi("模型价格与上下文容量清单", "Model Pricing & Context Window Directory"),
		sdui.Bi("单位：美元 / 百万 Token（$/1M）。桌面端用量统计与配额/上下文插件会自动热读取本缓存（优先级：自定义覆写 > 远程缓存 > 内置兜底）。", "Unit: USD per 1M tokens. Desktop Usage, Quota Monitor, and Context Window plugins hot-reload this shared cache automatically."),
		fmt.Sprintf("%d / %d", len(filtered), len(allModels)),
		sdui.ToneNeutral,
		toolbar,
		sdui.DataTableL(
			"mc-models-table",
			[]any{
				sdui.Bi("模型", "Model"),
				sdui.Bi("厂商", "Provider"),
				sdui.Bi("上下文 / 输出", "Context / Out"),
				sdui.Bi("输入 / 输出 ($/1M)", "In / Out ($/1M)"),
				sdui.Bi("缓存读", "Cache Read"),
				sdui.Bi("能力", "Capabilities"),
			},
			rows,
			map[string]any{
				"column_weights": []any{1.85, 1.05, 1.05, 1.2, 0.72, 0.95},
				"compact":        true,
				"empty_title":    sdui.Bi("没有匹配的模型", "No matching models"),
				"empty_subtitle": sdui.Bi("尝试清空筛选条件或点击右上角「立即同步」拉取最新目录。", "Clear filters or click Sync Now to fetch the latest catalog."),
			},
		),
		sdui.Row(
			"mc-pager", 8, "space-between", "center",
			sdui.TextL("mc-pager-info", sdui.Bi(fmt.Sprintf("第 %d / %d 页 · 显示 %d-%d / 共 %d 条", page+1, totalPages, start+minInt(1, len(pageSlice)), end, len(filtered)), fmt.Sprintf("Page %d / %d · %d-%d of %d", page+1, totalPages, start+minInt(1, len(pageSlice)), end, len(filtered))), 11.5, "regular", true, ""),
			fitRow(
				"mc-pager-btns", 6, "end", "center",
				sdui.UINode{
					ID:       "mc-page-prev",
					Kind:     sdui.NodeButton,
					ActionID: "page_prev",
					Props:    map[string]any{"label": sdui.Bi("上一页", "Prev"), "variant": "secondary", "disabled": page <= 0},
				},
				sdui.UINode{
					ID:       "mc-page-next",
					Kind:     sdui.NodeButton,
					ActionID: "page_next",
					Props:    map[string]any{"label": sdui.Bi("下一页", "Next"), "variant": "secondary", "disabled": page >= totalPages-1},
				},
			),
		),
	)

	return sdui.Column("mc-preview-tab", 12, kpis, tableCard)
}

func (s *catalogService) renderOverridesTab(ovrs []pricing.CatalogModel) sdui.UINode {
	formCard := sdui.UINode{
		ID:   "mc-ovr-form-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("新增或更新自定义模型覆写", "Add or Update Custom Model Override"),
			"subtitle": sdui.Bi("用于为企业私有模型或远程尚未收录的内测模型（如 gemini-4-neon）设定精确价格与上下文容量，优先级最高。", "Set custom USD/1M pricing and context window for private or preview models. Overrides always take top priority."),
		},
		Children: []sdui.UINode{
			sdui.Grid(
				"mc-ovr-row1", 2, 10,
				sdui.UINode{
					ID: "mc-ovr-id", Kind: sdui.NodeInput, BindKey: "ovr_id",
					Props: map[string]any{"label": sdui.Bi("模型 ID / 匹配前缀（必填）", "Model ID (Required)"), "placeholder": "例如：gemini-4-neon 或 custom-model"},
				},
				sdui.UINode{
					ID: "mc-ovr-name", Kind: sdui.NodeInput, BindKey: "ovr_name",
					Props: map[string]any{"label": sdui.Bi("显示名称（可选）", "Display Name (Optional)"), "placeholder": "例如：Gemini 4 Neon"},
				},
			),
			sdui.Grid(
				"mc-ovr-row2", 2, 10,
				sdui.UINode{
					ID: "mc-ovr-ctx", Kind: sdui.NodeInput, BindKey: "ovr_ctx",
					Props: map[string]any{"label": sdui.Bi("上下文窗口（Tokens）", "Context Window (Tokens)"), "placeholder": "例如：1000000（即 1M）"},
				},
				sdui.UINode{
					ID: "mc-ovr-outtok", Kind: sdui.NodeInput, BindKey: "ovr_max_out",
					Props: map[string]any{"label": sdui.Bi("最大输出（Tokens，可选）", "Max Output Tokens (Optional)"), "placeholder": "例如：65536"},
				},
			),
			sdui.Grid(
				"mc-ovr-row3", 4, 10,
				sdui.UINode{
					ID: "mc-ovr-in", Kind: sdui.NodeInput, BindKey: "ovr_in",
					Props: map[string]any{"label": sdui.Bi("输入 ($/1M)", "Input ($/1M)"), "placeholder": "2.50"},
				},
				sdui.UINode{
					ID: "mc-ovr-out", Kind: sdui.NodeInput, BindKey: "ovr_out",
					Props: map[string]any{"label": sdui.Bi("输出 ($/1M)", "Output ($/1M)"), "placeholder": "12.00"},
				},
				sdui.UINode{
					ID: "mc-ovr-cr", Kind: sdui.NodeInput, BindKey: "ovr_cr",
					Props: map[string]any{"label": sdui.Bi("缓存读 ($/1M)", "Cache Read"), "placeholder": "0.25"},
				},
				sdui.UINode{
					ID: "mc-ovr-cw", Kind: sdui.NodeInput, BindKey: "ovr_cw",
					Props: map[string]any{"label": sdui.Bi("缓存写 ($/1M)", "Cache Write"), "placeholder": "2.50"},
				},
			),
			sdui.Row(
				"mc-ovr-submit-row", 8, "end", "center",
				sdui.UINode{
					ID:       "mc-ovr-save",
					Kind:     sdui.NodeButton,
					ActionID: "save_override",
					Props:    map[string]any{"label": sdui.Bi("保存覆写并立即生效", "Save Override"), "variant": "accent", "icon": "check_circle"},
				},
			),
		},
	}

	rows := make([][]any, 0, len(ovrs))
	var delBtns []sdui.UINode
	for _, o := range ovrs {
		rows = append(rows, []any{
			map[string]any{"text": o.ID, "mono": true, "weight": "medium"},
			map[string]any{"text": o.Name},
			map[string]any{"text": formatWindowPair(o.ContextWindow, o.MaxOutput), "mono": true},
			map[string]any{"text": formatIOPair(o.InputPer1M, o.OutputPer1M), "mono": true},
			map[string]any{"text": formatSinglePrice(o.CacheReadPer1M), "mono": true},
		})
		if len(delBtns) < 8 {
			delBtns = append(delBtns, sdui.UINode{
				ID:       "mc-ovr-del-" + o.ID,
				Kind:     sdui.NodeButton,
				ActionID: "del_override:" + o.ID,
				Props:    map[string]any{"label": sdui.Bi("删除 "+o.ID, "Delete "+o.ID), "variant": "danger_outline"},
			})
		}
	}

	listChildren := []sdui.UINode{
		sdui.DataTableL(
			"mc-ovr-table",
			[]any{sdui.Bi("模型 ID", "Model ID"), sdui.Bi("名称", "Name"), sdui.Bi("上下文 / 输出", "Context / Out"), sdui.Bi("输入 / 输出 ($/1M)", "In / Out ($/1M)"), sdui.Bi("缓存读", "Cache Read")},
			rows,
			map[string]any{
				"column_weights": []any{1.4, 1.2, 1.0, 1.2, 0.8},
				"compact":        true,
				"empty_title":    sdui.Bi("暂无自定义模型覆写", "No custom overrides yet"),
				"empty_subtitle": sdui.Bi("在上方填写模型参数并保存后，将立即覆盖远程与内置价格/上下文容量。", "Add an override above to supersede remote and built-in pricing immediately."),
			},
		),
	}
	if len(delBtns) > 0 {
		listChildren = append(listChildren, sdui.UINode{
			ID:       "mc-ovr-del-row",
			Kind:     sdui.NodeRow,
			Props:    map[string]any{"gap": 6.0, "justify": "start", "align": "center", "wrap": true},
			Children: delBtns,
		})
	}

	listCard := sdui.CardL(
		"mc-ovr-list-card",
		sdui.Bi("当前已生效的自定义覆写", "Active Custom Overrides"),
		sdui.Bi("以下规则已写入本地共享缓存，优先于远程同步结果生效。", "Persisted to shared local cache with highest lookup priority."),
		fmt.Sprintf("%d", len(ovrs)),
		sdui.ToneAccent,
		listChildren...,
	)

	return sdui.Column("mc-overrides-tab", 12, formCard, listCard)
}

func (s *catalogService) renderSyncSettingsTab(cfg SyncConfig, srcLbl string, lastAt time.Time, lastErr string, warnings []string, mdCnt, llCnt, totalCnt int, syncing bool) sdui.UINode {
	cachePath, cacheBytes := s.cacheFileInfo()
	lastAtStr := "尚未同步（当前使用内置兜底表）"
	if !lastAt.IsZero() {
		lastAtStr = lastAt.Local().Format("2006-01-02 15:04:05")
	}
	sizeStr := "未落盘"
	if cacheBytes > 0 {
		sizeStr = fmt.Sprintf("%.1f KB", float64(cacheBytes)/1024.0)
	}

	settingsCard := sdui.UINode{
		ID:   "mc-sync-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("远程数据源与定时同步", "Remote Sources & Scheduled Sync"),
			"subtitle": sdui.Bi("支持同时融合 models.dev 与 LiteLLM 官方定价表（自动兼容代理与 jsDelivr 镜像兜底），同步结果原子写入本地缓存。", "Fetches and merges models.dev & LiteLLM pricing/context catalogs (with jsDelivr mirror fallback and proxy inheritance) into a shared local cache."),
		},
		Children: []sdui.UINode{
			sdui.Select(
				"mc-cfg-source",
				"cfg_source",
				sdui.Bi("远程数据源", "Remote Data Source"),
				[]any{
					sdui.Bi("双源融合（推荐）", "Dual Source (Recommended)"),
					sdui.Bi("仅 models.dev", "models.dev Only"),
					sdui.Bi("仅 LiteLLM", "LiteLLM Only"),
					sdui.Bi("自定义 URL", "Custom URL"),
				},
				indexOfString(sourceModeKeys, cfg.SourceMode),
				"",
			),
			sdui.Switch(
				"mc-cfg-autosync",
				"cfg_autosync",
				"开启后台定时自动同步（到期后静默拉取并热更新缓存）",
				cfg.AutoSync,
				"",
			),
			sdui.Select(
				"mc-cfg-interval",
				"cfg_interval",
				sdui.Bi("定时同步周期", "Sync Interval"),
				[]any{
					sdui.Bi("每 6 小时", "Every 6h"),
					sdui.Bi("每 12 小时", "Every 12h"),
					sdui.Bi("每天（推荐）", "Daily (Recommended)"),
					sdui.Bi("每 3 天", "Every 3d"),
					sdui.Bi("每周", "Weekly"),
					sdui.Bi("仅手动", "Manual"),
				},
				indexOfInt(intervalHoursOpt, cfg.SyncIntervalHours),
				"",
			),
			{
				ID:      "mc-cfg-custom-url",
				Kind:    sdui.NodeInput,
				BindKey: "cfg_custom_url",
				Props: map[string]any{
					"label":       sdui.Bi("自定义数据源 URL（选择「自定义 URL」时生效）", "Custom JSON URL (Used in Custom mode)"),
					"placeholder": "https://example.com/model-catalog.json",
					"value":       cfg.CustomURL,
				},
			},
			sdui.Row(
				"mc-cfg-actions", 8, "space-between", "center",
				sdui.UINode{
					ID:       "mc-cfg-reset",
					Kind:     sdui.NodeButton,
					ActionID: "reset_cache",
					Props:    map[string]any{"label": sdui.Bi("清空远程缓存", "Reset Cache"), "variant": "danger_outline"},
				},
				fitRow(
					"mc-cfg-right-btns", 8, "end", "center",
					sdui.UINode{
						ID:       "mc-cfg-sync-btn",
						Kind:     sdui.NodeButton,
						ActionID: "sync_now",
						Props:    map[string]any{"label": sdui.Bi("立即同步", "Sync Now"), "variant": "secondary", "icon": "refresh", "disabled": syncing},
					},
					sdui.UINode{
						ID:       "mc-cfg-save",
						Kind:     sdui.NodeButton,
						ActionID: "save_sync_cfg",
						Props:    map[string]any{"label": sdui.Bi("保存同步配置", "Save Settings"), "variant": "accent"},
					},
				),
			),
		},
	}

	diagLines := []sdui.UINode{
		sdui.TextL("mc-d-path", sdui.Bi("共享缓存路径："+cachePath, "Shared cache path: "+cachePath), 11.5, "regular", true, ""),
		sdui.TextL("mc-d-stat", sdui.Bi(fmt.Sprintf("当前状态：%s · 共 %d 个模型（models.dev %d / LiteLLM %d）· 缓存体积 %s", firstStr(srcLbl, "builtin"), totalCnt, mdCnt, llCnt, sizeStr), fmt.Sprintf("Status: %s · %d models (models.dev %d / LiteLLM %d) · %s", firstStr(srcLbl, "builtin"), totalCnt, mdCnt, llCnt, sizeStr)), 12, "medium", false, ""),
		sdui.TextL("mc-d-time", sdui.Bi("最近同步时间："+lastAtStr, "Last synced: "+lastAtStr), 11.5, "regular", true, ""),
	}
	if lastErr != "" {
		diagLines = append(diagLines, sdui.TextL("mc-d-err", sdui.Bi("最近错误："+lastErr, "Last error: "+lastErr), 11.5, "regular", false, sdui.ToneDanger))
	}
	if len(warnings) > 0 {
		diagLines = append(diagLines, sdui.TextL("mc-d-warn", sdui.Bi("降级提示："+strings.Join(warnings, " | "), "Warnings: "+strings.Join(warnings, " | ")), 11.5, "regular", false, sdui.ToneWarning))
	}

	diagCard := sdui.UINode{
		ID:   "mc-diag-card",
		Kind: sdui.NodeCard,
		Props: map[string]any{
			"variant":  "tonal",
			"title":    sdui.Bi("本地共享缓存与消费方状态", "Local Shared Cache Status"),
			"subtitle": sdui.Bi("桌面端「额度与用量」弹窗、「配额与成本」「上下文窗口」「单步调用明细」插件均会自动热读取此缓存文件。", "Desktop Usage modal, Quota Monitor, Context Window, and Step Usage plugins automatically hot-read this cache."),
		},
		Children: []sdui.UINode{
			sdui.Inset("mc-diag-inset", diagLines...),
		},
	}

	return sdui.Column("mc-sync-tab", 12, settingsCard, diagCard)
}

func (s *catalogService) handleUIEvent(ctx context.Context, ev sdui.UIEvent) *sdui.UIResponse {
	viewReq := sdui.ViewRequest{Kind: "settings", Route: "models"}
	var toast *sdui.ToastMessage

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
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return n
			}
		}
		return fallback
	}
	floatVal := func(k string) float64 {
		if ev.FormValues == nil {
			return 0
		}
		switch v := ev.FormValues[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		case string:
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f >= 0 {
				return f
			}
		}
		return 0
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
		idx := intVal("mc_active_tab", 0)
		if idx >= 0 && idx <= 2 {
			s.mu.Lock()
			s.ui.ActiveTab = idx
			s.mu.Unlock()
		}

	case ev.ActionID == "filter_vendor":
		idx := intVal("mc_vendor", 0)
		if idx >= 0 && idx < len(vendorFilterKeys) {
			s.mu.Lock()
			s.ui.VendorFilter = vendorFilterKeys[idx]
			s.ui.Page = 0
			s.mu.Unlock()
		}

	case ev.ActionID == "apply_search":
		q := strVal("mc_search")
		s.mu.Lock()
		s.ui.SearchQuery = q
		s.ui.Page = 0
		s.mu.Unlock()

	case ev.ActionID == "clear_search":
		s.mu.Lock()
		s.ui.SearchQuery = ""
		s.ui.Page = 0
		s.mu.Unlock()

	case ev.ActionID == "change_sort":
		idx := intVal("mc_sort", 0)
		if idx >= 0 && idx < len(sortModeKeys) {
			s.mu.Lock()
			s.ui.SortBy = sortModeKeys[idx]
			s.ui.Page = 0
			s.mu.Unlock()
		}

	case ev.ActionID == "reset_filters":
		s.mu.Lock()
		s.ui.VendorFilter = "all"
		s.ui.SearchQuery = ""
		s.ui.SortBy = "default"
		s.ui.Page = 0
		s.mu.Unlock()

	case ev.ActionID == "page_prev":
		s.mu.Lock()
		if s.ui.Page > 0 {
			s.ui.Page--
		}
		s.mu.Unlock()

	case ev.ActionID == "page_next":
		s.mu.Lock()
		s.ui.Page++
		s.mu.Unlock()

	case ev.ActionID == "sync_now":
		s.mu.RLock()
		already := s.syncing
		s.mu.RUnlock()
		if already {
			toast = sdui.ToastBi("正在后台同步中，请稍候…", "Sync already in progress…", sdui.ToneAccent)
		} else {
			go func() {
				sctx, scancel := context.WithTimeout(context.Background(), 75*time.Second)
				defer scancel()
				_, _ = s.syncNow(sctx, true)
			}()
			toast = sdui.ToastBi("已启动后台同步，拉取完成后将自动刷新列表…", "Background sync started; view will refresh automatically…", sdui.ToneAccent)
		}

	case ev.ActionID == "save_sync_cfg":
		s.mu.RLock()
		cfg := s.cfg
		s.mu.RUnlock()
		if idx := intVal("cfg_source", -1); idx >= 0 && idx < len(sourceModeKeys) {
			cfg.SourceMode = sourceModeKeys[idx]
		}
		cfg.AutoSync = boolVal("cfg_autosync", cfg.AutoSync)
		if idx := intVal("cfg_interval", -1); idx >= 0 && idx < len(intervalHoursOpt) {
			cfg.SyncIntervalHours = intervalHoursOpt[idx]
		}
		cfg.CustomURL = strVal("cfg_custom_url")
		s.saveConfig(ctx, cfg)
		toast = sdui.ToastBi("已保存定时同步配置", "Sync settings saved", sdui.ToneSuccess)

	case ev.ActionID == "reset_cache":
		if err := s.resetRemoteCache(); err != nil {
			toast = sdui.ToastBi("重置失败："+err.Error(), "Reset failed: "+err.Error(), sdui.ToneDanger)
		} else {
			toast = sdui.ToastBi("已清空远程缓存并恢复内置基线表", "Remote cache cleared; restored built-in defaults", sdui.ToneNeutral)
		}

	case ev.ActionID == "save_override":
		ovr := pricing.CatalogModel{
			ID:              strVal("ovr_id"),
			Name:            strVal("ovr_name"),
			ContextWindow:   intVal("ovr_ctx", 0),
			MaxOutput:       intVal("ovr_max_out", 0),
			InputPer1M:      roundPrice(floatVal("ovr_in")),
			OutputPer1M:     roundPrice(floatVal("ovr_out")),
			CacheReadPer1M:  roundPrice(floatVal("ovr_cr")),
			CacheWritePer1M: roundPrice(floatVal("ovr_cw")),
		}
		if err := s.upsertOverride(ctx, ovr); err != nil {
			toast = sdui.ToastBi(err.Error(), err.Error(), sdui.ToneWarning)
		} else {
			toast = sdui.ToastBi("已保存自定义覆写并刷新本地缓存："+ovr.ID, "Saved override: "+ovr.ID, sdui.ToneSuccess)
		}

	case strings.HasPrefix(ev.ActionID, "del_override:"):
		id := strings.TrimPrefix(ev.ActionID, "del_override:")
		if s.deleteOverride(ctx, id) {
			toast = sdui.ToastBi("已删除覆写："+id, "Deleted override: "+id, sdui.ToneNeutral)
		}
	}

	resp := s.renderView(viewReq)
	resp.Toast = toast
	return resp
}

func matchesVendorFilter(m pricing.CatalogModel, filter string) bool {
	p := strings.ToLower(m.Provider)
	switch filter {
	case "", "all":
		return true
	case "anthropic", "openai", "google", "deepseek":
		return p == filter
	case "cn":
		return isDomesticProvider(p)
	case "other":
		return p != "anthropic" && p != "openai" && p != "google" && !isDomesticProvider(p)
	default:
		return true
	}
}

func vendorBadgeTone(p string) sdui.Tone {
	switch strings.ToLower(p) {
	case "anthropic":
		return sdui.ToneWarning
	case "openai":
		return sdui.ToneSuccess
	case "google":
		return sdui.ToneAccent
	case "deepseek", "moonshot", "zhipu", "qwen":
		return sdui.ToneAccent
	default:
		return sdui.ToneNeutral
	}
}

func formatWindowPair(ctxWin, maxOut int) string {
	c := "—"
	if ctxWin > 0 {
		c = formatCompactWin(ctxWin)
	}
	if maxOut > 0 {
		return c + " / " + formatCompactWin(maxOut)
	}
	return c
}

func formatCompactWin(n int) string {
	switch {
	case n >= 1_000_000:
		v := float64(n) / 1_000_000.0
		if math.Abs(v-math.Round(v)) < 0.06 {
			return fmt.Sprintf("%.0fM", math.Round(v))
		}
		return fmt.Sprintf("%.1fM", v)
	case n >= 1000:
		return fmt.Sprintf("%dK", int(math.Round(float64(n)/1000.0)))
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatIOPair(in1M, out1M float64) string {
	if in1M <= 0 && out1M <= 0 {
		return "—"
	}
	return formatSinglePrice(in1M) + " / " + formatSinglePrice(out1M)
}

func formatSinglePrice(v float64) string {
	if v <= 0 {
		return "—"
	}
	if v < 0.1 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func formatCapabilities(m pricing.CatalogModel) string {
	var parts []string
	if m.Reasoning {
		parts = append(parts, "思考")
	}
	if m.Vision {
		parts = append(parts, "视觉")
	}
	if m.ToolCall {
		parts = append(parts, "工具")
	}
	if len(parts) == 0 {
		return "—"
	}
	return strings.Join(parts, "·")
}

func firstStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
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

func growCol(id string, gap float64, children ...sdui.UINode) sdui.UINode {
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeColumn,
		Props:    map[string]any{"gap": gap, "grow": true},
		Children: children,
	}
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

func formatShortSourceName(srcLbl string) any {
	switch strings.TrimSpace(srcLbl) {
	case "models.dev + LiteLLM":
		return sdui.Bi("双源融合", "Dual Source")
	case "models.dev":
		return "models.dev"
	case "LiteLLM":
		return "LiteLLM"
	case "custom":
		return sdui.Bi("自定义源", "Custom URL")
	default:
		return sdui.Bi("内置兜底", "Built-in")
	}
}

func formatShortSchedule(cfg SyncConfig) any {
	if !cfg.AutoSync || cfg.SyncIntervalHours <= 0 {
		return sdui.Bi("仅手动", "Manual")
	}
	switch cfg.SyncIntervalHours {
	case 6:
		return sdui.Bi("每 6 小时", "Every 6h")
	case 12:
		return sdui.Bi("每 12 小时", "Every 12h")
	case 24:
		return sdui.Bi("每 24 小时", "Daily")
	case 72:
		return sdui.Bi("每 3 天", "Every 3d")
	case 168:
		return sdui.Bi("每 7 天", "Weekly")
	default:
		return sdui.Bi(fmt.Sprintf("每 %d 小时", cfg.SyncIntervalHours), fmt.Sprintf("Every %dh", cfg.SyncIntervalHours))
	}
}
