package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func categoryVisual(cat string) (icon string, tone sdui.Tone) {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case "评审", "review", "安全", "security":
		return "shield", sdui.ToneAccent
	case "排障", "debug", "bug":
		return "search", sdui.ToneWarning
	case "重构", "refactor":
		return "settings", sdui.ToneAccent
	case "测试", "testing", "test":
		return "check_circle", sdui.ToneSuccess
	case "git", "ops", "发布":
		return "file_git", sdui.ToneNeutral
	case "架构", "architecture":
		return "folder_tree", sdui.ToneAccent
	case "性能", "performance", "perf":
		return "send", sdui.ToneWarning
	case "文档", "docs", "doc":
		return "file_md", sdui.ToneSuccess
	default:
		return "file_code", sdui.ToneAccent
	}
}

func localizedTitle(tpl PromptTemplate) any {
	if tpl.TitleEN != "" && tpl.TitleEN != tpl.Title {
		return sdui.Bi(tpl.Title, tpl.TitleEN)
	}
	return tpl.Title
}

func localizedCategory(tpl PromptTemplate) any {
	if tpl.CategoryEN != "" && tpl.CategoryEN != tpl.Category {
		return sdui.Bi(tpl.Category, tpl.CategoryEN)
	}
	return tpl.Category
}

func localizedDesc(tpl PromptTemplate) any {
	if tpl.Description == "" && tpl.DescriptionEN == "" {
		return nil
	}
	if tpl.DescriptionEN != "" && tpl.DescriptionEN != tpl.Description {
		return sdui.Bi(tpl.Description, tpl.DescriptionEN)
	}
	return tpl.Description
}

func localizedBody(tpl PromptTemplate) any {
	if tpl.BodyEN != "" && tpl.BodyEN != tpl.Body {
		return sdui.Bi(tpl.Body, tpl.BodyEN)
	}
	return tpl.Body
}

func truncateSnippet(text string, maxRunes int) string {
	clean := strings.Join(strings.Fields(strings.TrimSpace(text)), " ")
	if utf8.RuneCountInString(clean) <= maxRunes {
		return clean
	}
	var b strings.Builder
	n := 0
	for _, r := range clean {
		if n >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		n++
	}
	b.WriteRune('…')
	return b.String()
}

func localizedSnippet(tpl PromptTemplate, maxRunes int) any {
	zh := truncateSnippet(tpl.Body, maxRunes)
	if tpl.BodyEN != "" && tpl.BodyEN != tpl.Body {
		return sdui.Bi(zh, truncateSnippet(tpl.BodyEN, maxRunes+24))
	}
	return zh
}

func matchesFilter(tpl PromptTemplate, scope, query string, favs map[string]bool) bool {
	switch {
	case scope == "favorites":
		if !favs[tpl.ID] {
			return false
		}
	case scope == "custom":
		if tpl.BuiltIn {
			return false
		}
	case strings.HasPrefix(scope, "cat:"):
		want := strings.TrimPrefix(scope, "cat:")
		if !strings.EqualFold(tpl.Category, want) && !strings.EqualFold(tpl.CategoryEN, want) {
			return false
		}
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		tpl.Title, tpl.TitleEN,
		tpl.Category, tpl.CategoryEN,
		tpl.Description, tpl.DescriptionEN,
		tpl.Body, tpl.BodyEN,
	}, " "))
	return strings.Contains(hay, q)
}

func iconBtn(id string, label any, variant, iconName, actionID string, tone sdui.Tone) sdui.UINode {
	btn := sdui.ButtonL(id, label, variant, actionID)
	if iconName != "" {
		btn.Props["icon"] = iconName
	}
	if tone != "" {
		btn.Tone = tone
	}
	return btn
}

func iconOnlyBtn(id, iconName, actionID string, tooltip any, tone sdui.Tone) sdui.UINode {
	props := map[string]any{
		"variant": "icon",
		"icon":    iconName,
	}
	if tooltip != nil {
		props["tooltip"] = tooltip
	}
	return sdui.UINode{
		ID:       id,
		Kind:     sdui.NodeButton,
		ActionID: actionID,
		Tone:     tone,
		Props:    props,
	}
}

func renderEditorCard(uiSnap libraryUIState) sdui.UINode {
	isEdit := uiSnap.editingID != ""
	cardTitle := sdui.Bi("新建自定义模板", "New Custom Template")
	cardSub := sdui.Bi("支持多行指令与自定义分类，持久化保存于插件隔离存储中并跨项目复用", "Supports multiline prompts and custom categories, saved in isolated plugin storage")
	cardBadge := sdui.Bi("新建", "New")
	badgeTone := sdui.ToneAccent
	saveLabel := sdui.Bi("保存模板", "Save Template")
	if isEdit {
		cardTitle = sdui.Bi("编辑模板："+uiSnap.draftTitle, "Edit Template: "+uiSnap.draftTitle)
		cardSub = sdui.Bi("修改后立即生效并同步更新本地存储", "Changes take effect immediately after saving")
		cardBadge = sdui.Bi("编辑中", "Editing")
		badgeTone = sdui.ToneWarning
		saveLabel = sdui.Bi("保存修改", "Save Changes")
	}

	titleIn := sdui.InputL("in-title", "title", sdui.Bi("模板名称", "Template Name"), sdui.Bi("例如：安全漏洞深度审计", "e.g. Security Deep Audit"), uiSnap.draftTitle)
	titleIn.Props["value_rev"] = uiSnap.formRev

	catIn := sdui.InputL("in-cat", "category", sdui.Bi("分类标签", "Category"), sdui.Bi("例如：评审 / 排障 / 架构", "e.g. Review / Debug / Docs"), uiSnap.draftCat)
	catIn.Props["value_rev"] = uiSnap.formRev

	descIn := sdui.InputL("in-desc", "description", sdui.Bi("适用场景说明（可选）", "Short Description (Optional)"), sdui.Bi("一句话说明该提示词的使用场景，便于卡片与列表快速扫读", "One-line summary for quick scanning in card & list views"), uiSnap.draftDesc)
	descIn.Props["value_rev"] = uiSnap.formRev

	bodyIn := sdui.InputL("in-body", "body", sdui.Bi("提示词正文", "Prompt Body"), sdui.Bi("输入可复用的 Agent 指令内容，支持多行步骤与输出约束…", "Write reusable multi-line instructions for your coding agent..."), uiSnap.draftBody)
	bodyIn.Props["multiline"] = true
	bodyIn.Props["value_rev"] = uiSnap.formRev

	presetPills := make([]sdui.UINode, 0, len(categoryPresets))
	for _, cp := range categoryPresets {
		active := strings.EqualFold(strings.TrimSpace(uiSnap.draftCat), cp.zh) || strings.EqualFold(strings.TrimSpace(uiSnap.draftCat), cp.en)
		p := sdui.UINode{
			ID:       "preset-cat-" + cp.en,
			Kind:     sdui.NodeButton,
			ActionID: "pick_cat:" + cp.zh,
			Tone:     sdui.ToneAccent,
			Props: map[string]any{
				"label":   sdui.Bi(cp.zh, cp.en),
				"variant": "pill",
				"active":  active,
			},
		}
		presetPills = append(presetPills, p)
	}
	presetRow := sdui.Row("prompt-cat-presets", 6, "start", "center",
		append([]sdui.UINode{
			sdui.TextL("prompt-cat-preset-lbl", sdui.Bi("快捷分类：", "Quick tags:"), 11.5, "", true, ""),
		}, presetPills...)...,
	)
	presetRow.Props["wrap"] = true

	card := sdui.CardL(
		"prompt-create-card",
		cardTitle,
		cardSub,
		cardBadge,
		badgeTone,
		sdui.Grid("prompt-create-grid", 2, 12, titleIn, catIn),
		presetRow,
		descIn,
		bodyIn,
		sdui.Row("prompt-create-acts", 8, "end", "center",
			sdui.ButtonL("btn-cancel-edit", sdui.Bi("取消", "Cancel"), "ghost", "cancel_editor"),
			iconBtn("btn-create", saveLabel, "primary", "check_circle", "save_template", ""),
		),
	)
	card.Props["header_divider"] = true
	card.Props["gap"] = 10
	return card
}

func renderTemplateCard(tpl PromptTemplate, isFav bool, useCount int) sdui.UINode {
	iconName, catTone := categoryVisual(tpl.Category)
	if !tpl.BuiltIn && catTone == sdui.ToneNeutral {
		catTone = sdui.ToneAccent
	}

	favIcon := "star"
	favTip := sdui.Bi("加入常用收藏并置顶", "Pin to favorites")
	var favTone sdui.Tone
	if isFav {
		favIcon = "star_filled"
		favTip = sdui.Bi("取消收藏", "Remove from favorites")
		favTone = sdui.ToneWarning
	}

	leftActs := []sdui.UINode{
		iconOnlyBtn("btn-fav-"+tpl.ID, favIcon, "fav:"+tpl.ID, favTip, favTone),
	}
	if tpl.BuiltIn {
		leftActs = append(leftActs, iconOnlyBtn("btn-fork-"+tpl.ID, "edit", "fork:"+tpl.ID, sdui.Bi("派生为自定义模板", "Fork as custom template"), ""))
	} else {
		leftActs = append(leftActs,
			iconOnlyBtn("btn-edit-"+tpl.ID, "edit", "edit:"+tpl.ID, sdui.Bi("编辑模板", "Edit template"), ""),
			iconOnlyBtn("btn-del-"+tpl.ID, "trash", "delete:"+tpl.ID, sdui.Bi("删除模板", "Delete template"), sdui.ToneDanger),
		)
	}
	leftRow := sdui.Row("tpl-acts-l-"+tpl.ID, 4, "start", "center", leftActs...)
	leftRow.Props["fit_content"] = true

	rightRow := sdui.Row("tpl-acts-r-"+tpl.ID, 6, "end", "center",
		iconBtn("btn-copy-"+tpl.ID, sdui.Bi("复制", "Copy"), "secondary", "copy", "copy:"+tpl.ID, ""),
		iconBtn("btn-insert-"+tpl.ID, sdui.Bi("插入", "Insert"), "primary", "send", "insert:"+tpl.ID, ""),
	)
	rightRow.Props["fit_content"] = true

	// Body snippet inside a calm tonal inset box so cards maintain uniform visual rhythm.
	snippetBox := sdui.Inset("tpl-snippet-box-"+tpl.ID,
		sdui.TextL("tpl-body-"+tpl.ID, localizedSnippet(tpl, 118), 12, "", true, ""),
	)

	// Subtle single-line meta caption in header subtitle: Built-in / Custom + usage + char count.
	runeCount := utf8.RuneCountInString(strings.TrimSpace(tpl.Body))
	srcZH, srcEN := "内置模板", "Built-in"
	if !tpl.BuiltIn {
		srcZH, srcEN = "自定义", "Custom"
	}
	metaZH := fmt.Sprintf("%s · %d 字", srcZH, runeCount)
	metaEN := fmt.Sprintf("%s · %d chars", srcEN, runeCount)
	if useCount > 0 {
		metaZH = fmt.Sprintf("%s · 已用 %d 次 · %d 字", srcZH, useCount, runeCount)
		metaEN = fmt.Sprintf("%s · used %dx · %d chars", srcEN, useCount, runeCount)
	}

	var cardChildren []sdui.UINode
	if desc := localizedDesc(tpl); desc != nil {
		cardChildren = append(cardChildren, sdui.TextL("tpl-desc-"+tpl.ID, desc, 12, "", true, ""))
	}
	cardChildren = append(cardChildren,
		snippetBox,
		sdui.UINode{ID: "tpl-sp-" + tpl.ID, Kind: sdui.NodeSpacer, Props: map[string]any{"grow": true}},
		sdui.Row("tpl-acts-"+tpl.ID, 8, "between", "center", leftRow, rightRow),
	)

	card := sdui.CardL("tpl-card-"+tpl.ID, localizedTitle(tpl), sdui.Bi(metaZH, metaEN), localizedCategory(tpl), catTone, cardChildren...)
	card.Props["icon"] = iconName
	card.Props["icon_size"] = 18
	card.Props["fill_height"] = true
	card.Props["header_divider"] = true
	card.Props["padding"] = 14
	card.Props["gap"] = 8
	return card
}

func renderTemplateListRow(tpl PromptTemplate, isFav bool, useCount int) sdui.UINode {
	_, catTone := categoryVisual(tpl.Category)
	if !tpl.BuiltIn && catTone == sdui.ToneNeutral {
		catTone = sdui.ToneAccent
	}

	titleBadges := []sdui.UINode{
		sdui.TextL("list-title-"+tpl.ID, localizedTitle(tpl), 13.5, "semibold", false, ""),
		sdui.BadgeL("list-cat-"+tpl.ID, localizedCategory(tpl), catTone),
	}
	if !tpl.BuiltIn {
		titleBadges = append(titleBadges, sdui.BadgeL("list-custom-"+tpl.ID, sdui.Bi("自定义", "Custom"), sdui.ToneAccent))
	}
	if isFav {
		titleBadges = append(titleBadges, sdui.BadgeL("list-fav-badge-"+tpl.ID, sdui.Bi("常用", "Starred"), sdui.ToneWarning))
	}
	if useCount > 0 {
		titleBadges = append(titleBadges, sdui.TextL("list-use-"+tpl.ID, sdui.Bi(fmt.Sprintf("已用 %d 次", useCount), fmt.Sprintf("used %dx", useCount)), 11, "", true, ""))
	}
	topLine := sdui.Row("list-top-"+tpl.ID, 6, "start", "center", titleBadges...)
	topLine.Props["wrap"] = true

	previewNode := localizedDesc(tpl)
	if previewNode == nil {
		previewNode = localizedSnippet(tpl, 88)
	}

	leftCol := sdui.Column("list-info-"+tpl.ID, 3,
		topLine,
		sdui.TextL("list-preview-"+tpl.ID, previewNode, 12, "", true, ""),
	)
	leftCol.Props["grow"] = true

	favIcon := "star"
	favTip := sdui.Bi("加入常用收藏并置顶", "Pin to favorites")
	var favTone sdui.Tone
	if isFav {
		favIcon = "star_filled"
		favTip = sdui.Bi("取消收藏", "Remove from favorites")
		favTone = sdui.ToneWarning
	}
	actions := []sdui.UINode{
		iconOnlyBtn("btn-fav-"+tpl.ID, favIcon, "fav:"+tpl.ID, favTip, favTone),
	}
	if tpl.BuiltIn {
		actions = append(actions, iconOnlyBtn("btn-fork-"+tpl.ID, "edit", "fork:"+tpl.ID, sdui.Bi("派生为自定义模板", "Fork as custom template"), ""))
	} else {
		actions = append(actions,
			iconOnlyBtn("btn-edit-"+tpl.ID, "edit", "edit:"+tpl.ID, sdui.Bi("编辑模板", "Edit template"), ""),
			iconOnlyBtn("btn-del-"+tpl.ID, "trash", "delete:"+tpl.ID, sdui.Bi("删除模板", "Delete template"), sdui.ToneDanger),
		)
	}
	actions = append(actions,
		iconBtn("btn-copy-"+tpl.ID, sdui.Bi("复制", "Copy"), "secondary", "copy", "copy:"+tpl.ID, ""),
		iconBtn("btn-insert-"+tpl.ID, sdui.Bi("插入", "Insert"), "primary", "send", "insert:"+tpl.ID, ""),
	)
	actRow := sdui.Row("list-acts-"+tpl.ID, 5, "end", "center", actions...)
	actRow.Props["fit_content"] = true

	return sdui.Row("tpl-row-"+tpl.ID, 12, "between", "center", leftCol, actRow)
}

func renderLibraryPage(templates []PromptTemplate, prefs libraryPrefs, uiSnap libraryUIState, inSettings bool) sdui.UINode {
	ordered := orderedTemplates(templates, prefs.Favorites)

	customCount := 0
	favCount := 0
	seenCats := map[string]bool{}
	type catEntry struct {
		zh    string
		en    string
		count int
	}
	var categories []catEntry
	catIdx := map[string]int{}

	for _, tpl := range ordered {
		if !tpl.BuiltIn {
			customCount++
		}
		if prefs.Favorites[tpl.ID] {
			favCount++
		}
		cKey := strings.ToLower(strings.TrimSpace(tpl.Category))
		if cKey == "" {
			continue
		}
		if !seenCats[cKey] {
			seenCats[cKey] = true
			catIdx[cKey] = len(categories)
			en := tpl.CategoryEN
			if en == "" {
				en = tpl.Category
			}
			categories = append(categories, catEntry{zh: tpl.Category, en: en, count: 1})
		} else {
			categories[catIdx[cKey]].count++
		}
	}

	var filtered []PromptTemplate
	for _, tpl := range ordered {
		if matchesFilter(tpl, uiSnap.scope, uiSnap.searchQuery, prefs.Favorites) {
			filtered = append(filtered, tpl)
		}
	}

	var children []sdui.UINode

	// 1. Page Hero Header (standalone tab view only; Settings view renders its own plugin banner).
	newBtnLabel := sdui.Bi("新建模板", "New Template")
	newBtnVariant := "primary"
	newBtnIcon := "plus"
	if uiSnap.editorOpen && uiSnap.editingID == "" {
		newBtnLabel = sdui.Bi("收起表单", "Close Editor")
		newBtnVariant = "secondary"
		newBtnIcon = "x"
	}
	if !inSettings {
		children = append(children, sdui.PageHeader(
			"prompt-hdr",
			sdui.Bi("提示词模板库", "Prompt Template Library"),
			sdui.Bi("沉淀高频代码审查、排障与架构设计指令，支持卡片/列表双视图与一键插入输入框", "Organize reusable engineering prompts with Card/List views and one-click composer insert"),
			sdui.BadgeL(
				"prompt-count",
				sdui.Bi(
					fmt.Sprintf("共 %d 个 · %d 自定义", len(ordered), customCount),
					fmt.Sprintf("%d total · %d custom", len(ordered), customCount),
				),
				sdui.ToneAccent,
			),
			iconBtn("btn-hdr-new", newBtnLabel, newBtnVariant, newBtnIcon, "toggle_editor", ""),
		))
	}

	// 2. Unified Toolbar: Search + Card/List Segmented Switcher + New Template CTA (in Settings).
	searchNode := sdui.UINode{
		ID:       "prompt-search",
		Kind:     sdui.NodeInput,
		BindKey:  "search_query",
		ActionID: "search",
		Props: map[string]any{
			"variant":         "search",
			"placeholder":     sdui.Bi("搜索模板名称、分类或正文内容…", "Search templates by title, tag, or content..."),
			"value":           uiSnap.searchQuery,
			"value_rev":       uiSnap.searchRev,
			"clear_action_id": "clear_search",
		},
	}
	searchWrap := sdui.Column("prompt-search-wrap", 0, searchNode)
	searchWrap.Props["grow"] = true

	viewSeg := sdui.UINode{
		ID:       "prompt-view-seg",
		Kind:     sdui.NodeSegmented,
		BindKey:  "view_mode",
		ActionID: "set_view_mode",
		Props: map[string]any{
			"options": []any{
				sdui.Bi("卡片", "Cards"),
				sdui.Bi("列表", "List"),
			},
			"selected":  uiSnap.viewMode,
			"value_rev": uiSnap.viewRev,
		},
	}

	toolbarRight := []sdui.UINode{viewSeg}
	if inSettings {
		toolbarRight = append(toolbarRight, iconBtn("btn-toolbar-new", newBtnLabel, newBtnVariant, newBtnIcon, "toggle_editor", ""))
	}
	toolbarRightRow := sdui.Row("prompt-toolbar-r", 8, "end", "center", toolbarRight...)
	toolbarRightRow.Props["fit_content"] = true

	children = append(children, sdui.Row("prompt-toolbar", 10, "between", "center", searchWrap, toolbarRightRow))

	// 3. Scope & Category Filter Pills Strip.
	makeScopePill := func(id string, lbl any, scopeVal string) sdui.UINode {
		return sdui.UINode{
			ID:       id,
			Kind:     sdui.NodeButton,
			ActionID: "scope:" + scopeVal,
			Tone:     sdui.ToneAccent,
			Props: map[string]any{
				"label":   lbl,
				"variant": "pill",
				"active":  uiSnap.scope == scopeVal,
			},
		}
	}
	scopePills := []sdui.UINode{
		makeScopePill("scope-all", sdui.Bi(fmt.Sprintf("全部 (%d)", len(ordered)), fmt.Sprintf("All (%d)", len(ordered))), "all"),
		makeScopePill("scope-fav", sdui.Bi(fmt.Sprintf("常用收藏 (%d)", favCount), fmt.Sprintf("Favorites (%d)", favCount)), "favorites"),
		makeScopePill("scope-custom", sdui.Bi(fmt.Sprintf("自定义 (%d)", customCount), fmt.Sprintf("Custom (%d)", customCount)), "custom"),
	}
	for _, c := range categories {
		scopePills = append(scopePills, makeScopePill(
			"scope-cat-"+c.en,
			sdui.Bi(fmt.Sprintf("%s (%d)", c.zh, c.count), fmt.Sprintf("%s (%d)", c.en, c.count)),
			"cat:"+c.zh,
		))
	}
	filterRow := sdui.Row("prompt-filter-pills", 6, "start", "center", scopePills...)
	filterRow.Props["wrap"] = true
	children = append(children, filterRow)

	// 4. Collapsible Create / Edit Form Card.
	if uiSnap.editorOpen {
		children = append(children, renderEditorCard(uiSnap))
	}

	// 5. Template Content: Empty State | 2-Column Card Grid | Compact List Card.
	if len(filtered) == 0 {
		children = append(children, sdui.EmptyState(
			"prompt-empty",
			sdui.Bi("没有匹配的提示词模板", "No Matching Prompt Templates"),
			sdui.Bi("尝试清空搜索关键词或切换分类，也可以直接新建属于你的自定义模板", "Try clearing filters or create a new custom template for your workflow"),
			sdui.Row("prompt-empty-acts", 8, "center", "center",
				sdui.ButtonL("btn-empty-reset", sdui.Bi("重置筛选", "Reset Filters"), "secondary", "reset_filters"),
				iconBtn("btn-empty-new", sdui.Bi("新建模板", "New Template"), "primary", "plus", "toggle_editor", ""),
			),
		))
	} else if uiSnap.viewMode == viewModeList {
		rows := make([]sdui.UINode, 0, len(filtered)*2)
		for i, tpl := range filtered {
			if i > 0 {
				rows = append(rows, sdui.Divider("list-div-"+tpl.ID))
			}
			rows = append(rows, renderTemplateListRow(tpl, prefs.Favorites[tpl.ID], prefs.UseCount[tpl.ID]))
		}
		listCard := sdui.CardL("prompt-list-card", nil, nil, nil, "", rows...)
		listCard.Props["padding"] = 14
		listCard.Props["gap"] = 10
		children = append(children, listCard)
	} else {
		cards := make([]sdui.UINode, 0, len(filtered))
		for _, tpl := range filtered {
			cards = append(cards, renderTemplateCard(tpl, prefs.Favorites[tpl.ID], prefs.UseCount[tpl.ID]))
		}
		children = append(children, sdui.Grid("prompt-card-grid", 2, 12, cards...))
	}

	return sdui.Column("prompt-page-root", 12, children...)
}
