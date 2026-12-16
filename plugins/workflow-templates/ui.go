package main

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func categoryVisual(cat string) (icon string, tone sdui.Tone) {
	switch strings.ToLower(strings.TrimSpace(cat)) {
	case "评审", "review":
		return "shield", sdui.ToneAccent
	case "安全", "security":
		return "shield", sdui.ToneDanger
	case "排障", "debug", "bug":
		return "search", sdui.ToneWarning
	case "架构", "architecture":
		return "folder_tree", sdui.ToneAccent
	case "开发", "feature":
		return "sparkles", sdui.ToneAccent
	case "发布", "release":
		return "check_circle", sdui.ToneSuccess
	case "测试", "testing", "test":
		return "check_circle", sdui.ToneSuccess
	case "重构", "refactor":
		return "settings", sdui.ToneAccent
	case "迁移", "migration":
		return "git_branch", sdui.ToneWarning
	case "性能", "performance", "perf":
		return "send", sdui.ToneWarning
	case "导读", "onboarding":
		return "eye", sdui.ToneAccent
	case "体验", "ux":
		return "grid", sdui.ToneAccent
	case "协作", "sync":
		return "users", sdui.ToneAccent
	case "文档", "docs", "doc":
		return "file_md", sdui.ToneSuccess
	default:
		return "workflow", sdui.ToneAccent
	}
}

func localizedTitle(tpl WorkflowTemplate) any {
	if tpl.TitleEN != "" && tpl.TitleEN != tpl.Title {
		return sdui.Bi(tpl.Title, tpl.TitleEN)
	}
	return tpl.Title
}

func localizedCategory(tpl WorkflowTemplate) any {
	if tpl.CategoryEN != "" && tpl.CategoryEN != tpl.Category {
		return sdui.Bi(tpl.Category, tpl.CategoryEN)
	}
	return tpl.Category
}

func localizedDesc(tpl WorkflowTemplate) any {
	if tpl.Description == "" && tpl.DescriptionEN == "" {
		return nil
	}
	if tpl.DescriptionEN != "" && tpl.DescriptionEN != tpl.Description {
		return sdui.Bi(tpl.Description, tpl.DescriptionEN)
	}
	return tpl.Description
}

func truncateText(text string, maxRunes int) string {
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

func iconBadge(id, iconName string, label any, tone sdui.Tone) sdui.UINode {
	props := map[string]any{"label": label}
	if iconName != "" {
		props["icon"] = iconName
	}
	return sdui.UINode{
		ID:    id,
		Kind:  sdui.NodeBadge,
		Tone:  tone,
		Props: props,
	}
}

func secondaryText(id string, text any, size float64, weight string) sdui.UINode {
	props := map[string]any{
		"text":      text,
		"secondary": true,
	}
	if size > 0 {
		props["size"] = size
	}
	if weight != "" {
		props["weight"] = weight
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeText, Props: props}
}

func iconText(id, iconName string, text any, size float64, weight string, muted bool, tone sdui.Tone, grow bool) sdui.UINode {
	props := map[string]any{
		"text": text,
		"icon": iconName,
	}
	if size > 0 {
		props["size"] = size
	}
	if weight != "" {
		props["weight"] = weight
	}
	if muted {
		props["muted"] = true
	}
	if grow {
		props["grow"] = true
	} else {
		props["no_shrink"] = true
	}
	return sdui.UINode{ID: id, Kind: sdui.NodeText, Tone: tone, Props: props}
}

func formatProviderDisplay(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "antigravity":
		return "Antigravity"
	case "gemini":
		return "Gemini"
	case "":
		return "Agent"
	default:
		p := strings.TrimSpace(provider)
		r, sz := utf8.DecodeRuneInString(p)
		if r == utf8.RuneError {
			return p
		}
		return strings.ToUpper(string(r)) + p[sz:]
	}
}

func distinctProviders(nodes []WorkflowNode) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range nodes {
		lbl := formatProviderDisplay(n.Provider)
		if seen[lbl] {
			continue
		}
		seen[lbl] = true
		out = append(out, lbl)
	}
	return out
}

func describeTopologyPattern(layers [][]WorkflowNode) (string, string) {
	if len(layers) == 0 {
		return "单阶段执行", "Single Stage"
	}
	widths := make([]string, len(layers))
	for i, st := range layers {
		widths[i] = fmt.Sprintf("%d", len(st))
	}
	shape := strings.Join(widths, " → ")
	if len(layers) == 3 && len(layers[0]) == 1 && len(layers[1]) > 1 && len(layers[2]) == 1 {
		return "菱形编排 · " + shape, "Diamond · " + shape
	}
	if len(layers) == 2 && len(layers[0]) > 1 && len(layers[1]) == 1 {
		return "并行汇聚 · " + shape, "Fan-out & Merge · " + shape
	}
	if len(layers) > 1 {
		return "分阶段编排 · " + shape, "Multi-stage · " + shape
	}
	if len(layers[0]) > 1 {
		return fmt.Sprintf("并行执行 · %d 路", len(layers[0])), fmt.Sprintf("Parallel · %dx", len(layers[0]))
	}
	return "单步执行", "Single Node"
}

func formatBudgetMetric(spec WorkflowSpec) (valZH, valEN, capZH, capEN string) {
	tokZH, tokEN := "", ""
	if spec.TokenBudget > 0 {
		if spec.TokenBudget >= 1000 && spec.TokenBudget%1000 == 0 {
			tokZH = fmt.Sprintf("%dk Token 上限", spec.TokenBudget/1000)
			tokEN = fmt.Sprintf("%dk Token cap", spec.TokenBudget/1000)
		} else {
			tokZH = fmt.Sprintf("%d Token 上限", spec.TokenBudget)
			tokEN = fmt.Sprintf("%d Token cap", spec.TokenBudget)
		}
	}
	if spec.CostBudgetUSD > 0 && spec.TokenBudget > 0 {
		usd := fmt.Sprintf("$%.2g", spec.CostBudgetUSD)
		return usd, usd, tokZH, tokEN
	}
	if spec.CostBudgetUSD > 0 {
		usd := fmt.Sprintf("$%.2g", spec.CostBudgetUSD)
		return usd, usd, "美元预算上限", "USD budget cap"
	}
	if spec.TokenBudget > 0 {
		val := fmt.Sprintf("%d", spec.TokenBudget)
		if spec.TokenBudget >= 1000 && spec.TokenBudget%1000 == 0 {
			val = fmt.Sprintf("%dk", spec.TokenBudget/1000)
		}
		return val, val, "Token 预算上限", "Token budget cap"
	}
	return "不限", "None", "载入后可按需设定", "Configurable in draft"
}

func formatBudgetSummary(spec WorkflowSpec) (string, string) {
	var partsZH, partsEN []string
	if spec.TokenBudget > 0 {
		if spec.TokenBudget >= 1000 && spec.TokenBudget%1000 == 0 {
			partsZH = append(partsZH, fmt.Sprintf("%dk Token", spec.TokenBudget/1000))
			partsEN = append(partsEN, fmt.Sprintf("%dk tok", spec.TokenBudget/1000))
		} else {
			partsZH = append(partsZH, fmt.Sprintf("%d Token", spec.TokenBudget))
			partsEN = append(partsEN, fmt.Sprintf("%d tok", spec.TokenBudget))
		}
	}
	if spec.CostBudgetUSD > 0 {
		s := fmt.Sprintf("$%.2g", spec.CostBudgetUSD)
		partsZH = append(partsZH, s)
		partsEN = append(partsEN, s)
	}
	if len(partsZH) == 0 {
		return "不限预算", "No budget cap"
	}
	return strings.Join(partsZH, " / "), strings.Join(partsEN, " / ")
}

func hasContextPassing(spec WorkflowSpec) bool {
	for _, n := range spec.Nodes {
		if n.IncludeContext && len(n.DependsOn) > 0 {
			return true
		}
	}
	return false
}

func matchesFilter(tpl WorkflowTemplate, scope, query string, favs map[string]bool) bool {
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
	var hayParts []string
	hayParts = append(hayParts, tpl.Title, tpl.TitleEN, tpl.Category, tpl.CategoryEN, tpl.Description, tpl.DescriptionEN, tpl.Spec.Title)
	for _, n := range tpl.Spec.Nodes {
		hayParts = append(hayParts, n.ID, n.Title, n.Provider, n.Prompt)
	}
	return strings.Contains(strings.ToLower(strings.Join(hayParts, " ")), q)
}

func renderVariableFillCard(tpl WorkflowTemplate, uiSnap libraryUIState) sdui.UINode {
	vars := extractTemplateVariables(tpl)
	var fields []sdui.UINode
	for _, v := range vars {
		lbl := any(v.Label)
		if v.LabelEN != "" && v.LabelEN != v.Label {
			lbl = sdui.Bi(v.Label, v.LabelEN)
		}
		ph := any(v.Placeholder)
		if v.Placeholder == "" {
			ph = sdui.Bi("输入变量值（留空则使用默认值）", "Enter value (defaults if empty)")
		}
		val := uiSnap.fillValues[v.Key]
		if val == "" {
			val = v.DefaultValue
		}
		fields = append(fields, sdui.UINode{
			ID:      "fill-var-" + v.Key,
			Kind:    sdui.NodeInput,
			BindKey: "var_" + v.Key,
			Props: map[string]any{
				"label":       lbl,
				"placeholder": ph,
				"value":       val,
				"value_rev":   uiSnap.fillRev,
			},
		})
	}

	previewStr := buildPipelinePreview(tpl.Spec.Nodes)
	previewBox := sdui.Inset("fill-topo-preview",
		sdui.TextL("fill-topo-lbl", sdui.Bi("步骤编排预览 · 载入后可在「任务编排」中自由调整项目、Agent 与预算，不会自动启动", "Pipeline preview · Loads into Task Orchestration draft without auto-running"), 11, "regular", true, ""),
		sdui.TextL("fill-topo-val", previewStr, 12, "medium", false, sdui.ToneAccent),
	)

	actions := sdui.Row("fill-actions", 8, "end", "center",
		sdui.ButtonL("btn-fill-cancel", sdui.Bi("取消", "Cancel"), "ghost", "cancel_fill"),
		sdui.ButtonL("btn-fill-skip", sdui.Bi("使用默认值直接载入", "Load with Defaults"), "secondary", "use_direct:"+tpl.ID),
		iconBtn("btn-fill-apply", sdui.Bi("填入并载入任务编排", "Load into Workflow Draft"), "primary", "workflow", "apply_fill", ""),
	)

	children := make([]sdui.UINode, 0, len(fields)+2)
	children = append(children, previewBox)
	children = append(children, fields...)
	children = append(children, actions)

	card := sdui.CardL(
		"wf-fill-card",
		sdui.Bi("填充工作流参数："+tpl.Title, "Configure Parameters: "+tpl.TitleEN),
		sdui.Bi("填写下方占位符变量，生成贴合当前任务的多节点工作流草稿", "Fill template variables to tailor all workflow node prompts"),
		sdui.Bi(fmt.Sprintf("%d 个变量", len(vars)), fmt.Sprintf("%d vars", len(vars))),
		sdui.ToneAccent,
		children...,
	)
	card.Props["gap"] = 12
	return card
}

func renderImportJSONCard(uiSnap libraryUIState) sdui.UINode {
	catInput := sdui.UINode{
		ID:      "import-cat-in",
		Kind:    sdui.NodeInput,
		BindKey: "import_category",
		Props: map[string]any{
			"label":       sdui.Bi("归属场景分类", "Category"),
			"placeholder": sdui.Bi("如：评审、排障、架构、发布…", "e.g. Review, Debug, Architecture..."),
			"value":       uiSnap.importCat,
			"value_rev":   uiSnap.importRev,
		},
	}
	jsonInput := sdui.UINode{
		ID:      "import-json-in",
		Kind:    sdui.NodeInput,
		BindKey: "import_json",
		Props: map[string]any{
			"label":       sdui.Bi("标准工作流 JSON（兼容任务编排导出与 parallel-review.json）", "Workflow JSON (compatible with Task Orchestration exports)"),
			"placeholder": `{"title":"示例编排","parallelism":2,"nodes":[{"id":"n1","title":"分析","provider":"claude","prompt":"..."}]}`,
			"value":       uiSnap.importJSON,
			"multiline":   true,
			"rows":        7,
			"value_rev":   uiSnap.importRev,
		},
	}
	actions := sdui.Row("import-actions", 8, "end", "center",
		sdui.ButtonL("btn-import-cancel", sdui.Bi("取消", "Cancel"), "ghost", "cancel_import"),
		iconBtn("btn-import-load", sdui.Bi("校验并直接载入草稿", "Validate & Load Draft"), "secondary", "workflow", "import_load", ""),
		iconBtn("btn-import-save", sdui.Bi("保存为自定义模板", "Save as Custom Template"), "primary", "check", "import_save", ""),
	)
	card := sdui.CardL(
		"wf-import-card",
		sdui.Bi("导入工作流 JSON", "Import Workflow JSON"),
		sdui.Bi("自动执行完整 DAG 依赖与无环校验；保存后持久化到本机插件存储", "Validates full DAG topology and limits before saving or loading"),
		sdui.Bi("JSON 导入", "JSON Import"),
		sdui.ToneAccent,
		catInput,
		jsonInput,
		actions,
	)
	card.Props["gap"] = 10
	return card
}

func renderEditorCard(uiSnap libraryUIState) sdui.UINode {
	isEdit := uiSnap.editingID != ""
	cardTitle := sdui.Bi("新建自定义工作流模板", "New Custom Workflow Template")
	cardSub := sdui.Bi("配置多节点分工、依赖关系与预算建议，支持在提示词中使用 {{变量名}} 占位符", "Define multi-node DAG stages, dependencies, budgets, and optional {{var}} placeholders")
	cardBadge := sdui.Bi("新建", "New")
	badgeTone := sdui.ToneAccent
	saveLabel := sdui.Bi("保存模板", "Save Template")
	if isEdit {
		cardTitle = sdui.Bi("编辑工作流模板："+uiSnap.draftTitle, "Edit Workflow Template: "+uiSnap.draftTitle)
		cardSub = sdui.Bi("保存后立即更新本机模板库", "Changes apply immediately after saving")
		cardBadge = sdui.Bi("编辑中", "Editing")
		badgeTone = sdui.ToneWarning
		saveLabel = sdui.Bi("保存修改", "Save Changes")
	}

	titleIn := sdui.UINode{
		ID:      "ed-title",
		Kind:    sdui.NodeInput,
		BindKey: "tpl_title",
		Props: map[string]any{
			"label":       sdui.Bi("模板名称", "Template Name"),
			"placeholder": sdui.Bi("例如：PR 安全与性能双轨审查", "e.g. Security & Perf PR Review"),
			"value":       uiSnap.draftTitle,
			"value_rev":   uiSnap.formRev,
		},
	}
	catIn := sdui.UINode{
		ID:      "ed-cat",
		Kind:    sdui.NodeInput,
		BindKey: "tpl_category",
		Props: map[string]any{
			"label":       sdui.Bi("场景分类", "Category"),
			"placeholder": sdui.Bi("评审 / 排障 / 架构 / 发布 / 重构 / 性能", "Review / Debug / Architecture / Release"),
			"value":       uiSnap.draftCat,
			"value_rev":   uiSnap.formRev,
		},
	}
	titleCol := sdui.Column("ed-title-col", 0, titleIn)
	titleCol.Props["grow"] = true
	catCol := sdui.Column("ed-cat-col", 0, catIn)
	catCol.Props["width"] = 180

	descIn := sdui.UINode{
		ID:      "ed-desc",
		Kind:    sdui.NodeInput,
		BindKey: "tpl_desc",
		Props: map[string]any{
			"label":       sdui.Bi("简介说明（可选）", "Description (optional)"),
			"placeholder": sdui.Bi("一句话说明适用场景与预期产出…", "Briefly describe when to use this workflow..."),
			"value":       uiSnap.draftDesc,
			"value_rev":   uiSnap.formRev,
		},
	}

	parIn := sdui.UINode{
		ID:      "ed-par",
		Kind:    sdui.NodeInput,
		BindKey: "tpl_parallel",
		Props: map[string]any{
			"label":       sdui.Bi("并行数 (1~8)", "Parallelism (1-8)"),
			"placeholder": "2",
			"value":       uiSnap.draftParallel,
			"value_rev":   uiSnap.formRev,
		},
	}
	tokIn := sdui.UINode{
		ID:      "ed-tok",
		Kind:    sdui.NodeInput,
		BindKey: "tpl_tokens",
		Props: map[string]any{
			"label":       sdui.Bi("Token 预算（留空不限）", "Token Budget (optional)"),
			"placeholder": "32000",
			"value":       uiSnap.draftTokenBudg,
			"value_rev":   uiSnap.formRev,
		},
	}
	costIn := sdui.UINode{
		ID:      "ed-cost",
		Kind:    sdui.NodeInput,
		BindKey: "tpl_cost",
		Props: map[string]any{
			"label":       sdui.Bi("美元预算（留空不限）", "Cost Budget USD (optional)"),
			"placeholder": "2.5",
			"value":       uiSnap.draftCostBudg,
			"value_rev":   uiSnap.formRev,
		},
	}

	limitsRow := sdui.Grid("ed-limits-grid", 3, 10, parIn, tokIn, costIn)

	nodeHeader := sdui.Row("ed-nodes-hdr", 8, "between", "center",
		sdui.TextL("ed-nodes-title", sdui.Bi(fmt.Sprintf("任务节点编排（共 %d 个）", len(uiSnap.draftNodes)), fmt.Sprintf("Workflow Nodes (%d)", len(uiSnap.draftNodes))), 12.5, "semibold", false, ""),
		iconBtn("btn-ed-add-node", sdui.Bi("添加节点", "Add Node"), "secondary", "plus", "editor_add_node", ""),
	)

	nodeCards := make([]sdui.UINode, 0, len(uiSnap.draftNodes))
	for i, n := range uiSnap.draftNodes {
		prefix := fmt.Sprintf("node_%d_", i)
		idIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-id", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "id",
			Props: map[string]any{
				"label":       sdui.Bi("节点 ID", "Node ID"),
				"placeholder": fmt.Sprintf("step%d", i+1),
				"value":       n.ID,
				"value_rev":   uiSnap.formRev,
			},
		}
		nameIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-title", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "title",
			Props: map[string]any{
				"label":       sdui.Bi("节点名称", "Node Title"),
				"placeholder": sdui.Bi("如：安全审计 / 汇总结论", "e.g. Security Audit / Summary"),
				"value":       n.Title,
				"value_rev":   uiSnap.formRev,
			},
		}
		provIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-prov", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "provider",
			Props: map[string]any{
				"label":       sdui.Bi("推荐 Agent", "Agent Provider"),
				"placeholder": "claude / codex / antigravity",
				"value":       n.Provider,
				"value_rev":   uiSnap.formRev,
			},
		}
		depsIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-deps", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "deps",
			Props: map[string]any{
				"label":       sdui.Bi("前置依赖节点 ID（逗号分隔，留空并行）", "Depends On IDs (comma-separated)"),
				"placeholder": "step1, step2",
				"value":       n.DependsOn,
				"value_rev":   uiSnap.formRev,
			},
		}
		timeoutIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-timeout", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "timeout",
			Props: map[string]any{
				"label":       sdui.Bi("超时秒数", "Timeout (s)"),
				"placeholder": "240",
				"value":       n.TimeoutSeconds,
				"value_rev":   uiSnap.formRev,
			},
		}
		retriesIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-retries", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "retries",
			Props: map[string]any{
				"label":       sdui.Bi("重试 (0~3)", "Retries (0-3)"),
				"placeholder": "0",
				"value":       n.Retries,
				"value_rev":   uiSnap.formRev,
			},
		}
		ctxSw := sdui.UINode{
			ID:       fmt.Sprintf("ed-n%d-ctx", i),
			Kind:     sdui.NodeSwitch,
			BindKey:  prefix + "ctx",
			ActionID: fmt.Sprintf("editor_toggle_ctx:%d", i),
			Props: map[string]any{
				"label":   sdui.Bi("接收上游最终回复作为上下文（有前置依赖时生效）", "Pass predecessor replies as context (when depends_on is set)"),
				"checked": n.IncludeContext,
			},
		}
		promptIn := sdui.UINode{
			ID:      fmt.Sprintf("ed-n%d-prompt", i),
			Kind:    sdui.NodeInput,
			BindKey: prefix + "prompt",
			Props: map[string]any{
				"label":       sdui.Bi("任务指令（支持 {{变量名}} 占位符）", "Node Prompt (supports {{var}} placeholders)"),
				"placeholder": sdui.Bi("写清该节点要完成的分析、修改或汇总目标…", "Describe what this node should inspect, build, or synthesize..."),
				"value":       n.Prompt,
				"multiline":   true,
				"rows":        3,
				"value_rev":   uiSnap.formRev,
			},
		}

		topRowChildren := []sdui.UINode{
			sdui.BadgeL(fmt.Sprintf("ed-n%d-idx", i), sdui.Bi(fmt.Sprintf("节点 #%d", i+1), fmt.Sprintf("Node #%d", i+1)), sdui.ToneAccent),
		}
		if len(uiSnap.draftNodes) > 1 {
			topRowChildren = append(topRowChildren, iconBtn(
				fmt.Sprintf("btn-ed-rm-%d", i),
				sdui.Bi("移除", "Remove"),
				"ghost",
				"trash",
				fmt.Sprintf("editor_remove_node:%d", i),
				sdui.ToneDanger,
			))
		}
		nodeBox := sdui.Inset(fmt.Sprintf("ed-node-box-%d", i),
			sdui.Row(fmt.Sprintf("ed-n%d-hdr", i), 8, "between", "center", topRowChildren...),
			sdui.Grid(fmt.Sprintf("ed-n%d-g1", i), 3, 8, idIn, nameIn, provIn),
			sdui.Grid(fmt.Sprintf("ed-n%d-g2", i), 3, 8, depsIn, timeoutIn, retriesIn),
			ctxSw,
			promptIn,
		)
		nodeBox.Props["gap"] = 8
		nodeBox.Props["padding"] = 12
		nodeCards = append(nodeCards, nodeBox)
	}

	actions := sdui.Row("ed-actions", 8, "end", "center",
		sdui.ButtonL("btn-ed-cancel", sdui.Bi("取消", "Cancel"), "ghost", "cancel_editor"),
		iconBtn("btn-ed-save", saveLabel, "primary", "check", "save_template", ""),
	)

	children := make([]sdui.UINode, 0, len(nodeCards)+6)
	children = append(children,
		sdui.Row("ed-meta-row", 10, "start", "start", titleCol, catCol),
		descIn,
		limitsRow,
		sdui.Divider("ed-div"),
		nodeHeader,
	)
	children = append(children, nodeCards...)
	children = append(children, actions)

	card := sdui.CardL("wf-editor-card", cardTitle, cardSub, cardBadge, badgeTone, children...)
	card.Props["gap"] = 10
	return card
}

func renderVariableFillPage(tpl WorkflowTemplate, uiSnap libraryUIState) sdui.UINode {
	catIcon, catTone := categoryVisual(tpl.Category)
	navLeft := sdui.Row("wf-fill-nav-l", 8, "start", "center",
		iconBtn("btn-fill-back", sdui.Bi("返回模板列表", "Back to Templates"), "ghost", "arrow_left", "cancel_fill", ""),
		sdui.TextL("wf-fill-nav-sep", "/", 12, "regular", true, ""),
		iconBadge("wf-fill-nav-cat", catIcon, localizedCategory(tpl), catTone),
		sdui.BadgeL("wf-fill-nav-tag", sdui.Bi("参数配置", "Parameters"), sdui.ToneAccent),
	)
	navLeft.Props["fit_content"] = true

	navRight := sdui.Row("wf-fill-nav-r", 6, "end", "center",
		iconBtn("btn-fill-inspect", sdui.Bi("查看完整详情", "Inspect Details"), "subtle", "eye", "preview:"+tpl.ID, ""),
	)
	navRight.Props["fit_content"] = true

	navRow := sdui.Row("wf-fill-nav-row", 10, "between", "center", navLeft, navRight)
	navRow.Props["wrap"] = true
	navWrap := sdui.Column("wf-fill-nav", 0, navRow)
	navWrap.Props["pad_bottom"] = 10
	navWrap.Props["bottom_divider"] = true

	return sdui.Column("wf-fill-root", 14, navWrap, renderVariableFillCard(tpl, uiSnap))
}

func renderEditorPage(uiSnap libraryUIState) sdui.UINode {
	badgeLbl := sdui.Bi("新建模板", "New Template")
	badgeTone := sdui.ToneAccent
	if uiSnap.editingID != "" {
		badgeLbl = sdui.Bi("编辑模板", "Edit Template")
		badgeTone = sdui.ToneWarning
	}
	navLeft := sdui.Row("wf-ed-nav-l", 8, "start", "center",
		iconBtn("btn-ed-back", sdui.Bi("返回模板列表", "Back to Templates"), "ghost", "arrow_left", "cancel_editor", ""),
		sdui.TextL("wf-ed-nav-sep", "/", 12, "regular", true, ""),
		sdui.BadgeL("wf-ed-nav-tag", badgeLbl, badgeTone),
	)
	navLeft.Props["fit_content"] = true

	navWrap := sdui.Column("wf-ed-nav", 0, sdui.Row("wf-ed-nav-row", 10, "between", "center", navLeft))
	navWrap.Props["pad_bottom"] = 10
	navWrap.Props["bottom_divider"] = true

	return sdui.Column("wf-editor-root", 14, navWrap, renderEditorCard(uiSnap))
}

func renderPreviewDetailPage(tpl WorkflowTemplate, isFav bool, useCount int, uiSnap libraryUIState, embedded bool) sdui.UINode {
	layers := computePipelineLayers(tpl.Spec.Nodes)
	vars := extractTemplateVariables(tpl)
	catIcon, catTone := categoryVisual(tpl.Category)
	providers := distinctProviders(tpl.Spec.Nodes)
	patZH, patEN := describeTopologyPattern(layers)
	budValZH, budValEN, budCapZH, budCapEN := formatBudgetMetric(tpl.Spec)

	// 1. Top Sub-page Navigation & Quick Actions Bar.
	originBadge := sdui.BadgeL("wf-det-orig", sdui.Bi("内置精选", "Built-in"), sdui.ToneNeutral)
	if !tpl.BuiltIn {
		originBadge = sdui.BadgeL("wf-det-orig", sdui.Bi("自定义模板", "Custom"), sdui.ToneAccent)
	}
	navLeftItems := []sdui.UINode{
		iconBtn("btn-prev-back", sdui.Bi("返回模板列表", "Back to Templates"), "ghost", "arrow_left", "close_preview", ""),
		sdui.TextL("wf-det-sep", "/", 12, "regular", true, ""),
		iconBadge("wf-det-cat", catIcon, localizedCategory(tpl), catTone),
		originBadge,
	}
	if useCount > 0 {
		navLeftItems = append(navLeftItems, sdui.BadgeL("wf-det-uses", sdui.Bi(fmt.Sprintf("已载入 %d 次", useCount), fmt.Sprintf("Used %dx", useCount)), sdui.ToneNeutral))
	}
	navLeft := sdui.Row("wf-det-nav-l", 7, "start", "center", navLeftItems...)
	navLeft.Props["fit_content"] = true
	navLeft.Props["wrap"] = true

	favIcon := "star"
	favTone := sdui.ToneNeutral
	favTip := sdui.Bi("收藏并置顶", "Pin to favorites")
	if isFav {
		favIcon = "star_filled"
		favTone = sdui.ToneWarning
		favTip = sdui.Bi("取消收藏", "Unpin favorite")
	}
	favBtn := sdui.UINode{
		ID:       "btn-prev-fav",
		Kind:     sdui.NodeButton,
		ActionID: "fav:" + tpl.ID,
		Tone:     favTone,
		Props: map[string]any{
			"variant": "subtle",
			"icon":    favIcon,
			"tooltip": favTip,
		},
	}
	navRightItems := []sdui.UINode{
		favBtn,
		iconBtn("btn-prev-copy", sdui.Bi("复制 JSON", "Copy JSON"), "subtle", "copy", "copy_json:"+tpl.ID, ""),
	}
	if !embedded {
		if tpl.BuiltIn {
			navRightItems = append(navRightItems, iconBtn("btn-prev-fork", sdui.Bi("派生编辑", "Fork & Edit"), "subtle", "edit", "fork:"+tpl.ID, ""))
		} else {
			navRightItems = append(navRightItems,
				iconBtn("btn-prev-edit", sdui.Bi("编辑", "Edit"), "subtle", "edit", "edit:"+tpl.ID, ""),
				iconOnlyBtn("btn-prev-del", "trash", "delete:"+tpl.ID, sdui.Bi("删除模板", "Delete template"), sdui.ToneDanger),
			)
		}
	}
	navRightItems = append(navRightItems, iconBtn("btn-prev-use", sdui.Bi("载入到任务编排", "Load into Workflow"), "primary", "workflow", "preview_load:"+tpl.ID, ""))
	navRight := sdui.Row("wf-det-nav-r", 6, "end", "center", navRightItems...)
	navRight.Props["fit_content"] = true
	navRight.Props["wrap"] = true

	navRow := sdui.Row("wf-det-nav-row", 10, "between", "center", navLeft, navRight)
	navRow.Props["wrap"] = true
	navBar := sdui.Column("wf-detail-nav", 0, navRow)
	navBar.Props["pad_bottom"] = 10
	navBar.Props["bottom_divider"] = true

	// 2. Hero Overview Card: Title + Topology Flow Chips + 4-Card Meso KPI Spec Strip.
	heroTitleItems := []sdui.UINode{
		sdui.TextL("wf-det-title", localizedTitle(tpl), 17.5, "semibold", false, ""),
	}
	if desc := localizedDesc(tpl); desc != nil {
		heroTitleItems = append(heroTitleItems, secondaryText("wf-det-desc", desc, 12.5, "regular"))
	}
	heroTitleCol := sdui.Column("wf-det-title-col", 5, heroTitleItems...)
	heroTitleCol.Props["grow"] = true

	heroTopRow := sdui.Row("wf-det-hero-top", 12, "between", "start",
		heroTitleCol,
		sdui.StatusPillL("wf-det-pattern", sdui.Bi(patZH, patEN), sdui.ToneAccent),
	)
	heroTopRow.Props["wrap"] = true

	// Visual Stage-by-Stage Flow Strip using crisp chips.
	flowHdrItems := []sdui.UINode{
		iconText("wf-det-flow-lbl", "layers", sdui.Bi("执行拓扑路径", "Execution Topology"), 11, "medium", true, "", false),
	}
	if hasContextPassing(tpl.Spec) {
		flowHdrItems = append(flowHdrItems, iconBadge("wf-det-flow-ctx", "check_circle", sdui.Bi("上游结论自动汇总传递", "Context passed downstream"), sdui.ToneSuccess))
	}
	flowHdr := sdui.Row("wf-det-flow-hdr", 8, "between", "center", flowHdrItems...)
	flowHdr.Props["wrap"] = true

	var flowChips []sdui.UINode
	for si, stage := range layers {
		if si > 0 {
			flowChips = append(flowChips, sdui.TextL(fmt.Sprintf("wf-det-fl-arr-%d", si), "→", 12, "semibold", true, ""))
		}
		stageTone := sdui.ToneAccent
		if si == len(layers)-1 && len(layers) > 1 {
			stageTone = sdui.ToneSuccess
		} else if si > 0 {
			stageTone = sdui.ToneWarning
		}
		for ni, n := range stage {
			if ni > 0 {
				flowChips = append(flowChips, sdui.TextL(fmt.Sprintf("wf-det-fl-par-%d-%d", si, ni), "+", 11.5, "medium", true, ""))
			}
			lbl := n.Title
			if lbl == "" {
				lbl = n.ID
			}
			flowChips = append(flowChips, sdui.BadgeL(fmt.Sprintf("wf-det-fl-n-%d-%d", si, ni), lbl, stageTone))
		}
	}
	flowChipRow := sdui.Row("wf-det-flow-chips", 5, "start", "center", flowChips...)
	flowChipRow.Props["wrap"] = true

	flowBox := sdui.Inset("wf-det-flow-box", flowHdr, flowChipRow)
	flowBox.Props["padding"] = 12
	flowBox.Props["gap"] = 8

	provCaption := strings.Join(providers, " · ")
	if provCaption == "" {
		provCaption = "Agent"
	}
	varTone := sdui.ToneNeutral
	varCap := sdui.Bi("开箱即用 · 无需填参", "Ready to load directly")
	if len(vars) > 0 {
		varTone = sdui.ToneWarning
		varCap = sdui.Bi("下方可直接填写参数", "Editable below")
	}
	budgetKpi := sdui.KpiL(
		"wf-det-kpi-budget",
		sdui.Bi("建议预算", "Budget"),
		sdui.Bi(budValZH, budValEN),
		sdui.Bi(budCapZH, budCapEN),
		sdui.ToneNeutral,
	)
	budgetKpi.Props["show_dot"] = true

	varKpi := sdui.KpiL(
		"wf-det-kpi-vars",
		sdui.Bi("可配变量", "Variables"),
		sdui.Bi(fmt.Sprintf("%d 项", len(vars)), fmt.Sprintf("%d", len(vars))),
		varCap,
		varTone,
	)
	varKpi.Props["show_dot"] = true

	kpiGrid := sdui.Grid("wf-det-kpis", 4, 10,
		sdui.KpiL(
			"wf-det-kpi-nodes",
			sdui.Bi("任务节点", "Nodes"),
			sdui.Bi(fmt.Sprintf("%d 个", len(tpl.Spec.Nodes)), fmt.Sprintf("%d", len(tpl.Spec.Nodes))),
			provCaption,
			sdui.ToneAccent,
		),
		sdui.KpiL(
			"wf-det-kpi-stages",
			sdui.Bi("执行阶段", "Stages"),
			sdui.Bi(fmt.Sprintf("%d 阶段", len(layers)), fmt.Sprintf("%d", len(layers))),
			sdui.Bi(fmt.Sprintf("并行上限 %d", max(1, tpl.Spec.Parallelism)), fmt.Sprintf("Max parallel %d", max(1, tpl.Spec.Parallelism))),
			sdui.ToneSuccess,
		),
		budgetKpi,
		varKpi,
	)

	heroCard := sdui.CardL("wf-preview-card", nil, nil, nil, "", heroTopRow, flowBox, kpiGrid)
	heroCard.Props["padding"] = 18
	heroCard.Props["gap"] = 14

	pageItems := []sdui.UINode{navBar, heroCard}

	// 3. Inline Parameter Quick-Fill Card (only when template defines placeholders).
	if len(vars) > 0 {
		var varFields []sdui.UINode
		for _, v := range vars {
			lblZH := fmt.Sprintf("%s  ·  {{%s}}", v.Label, v.Key)
			lblEN := fmt.Sprintf("%s  ·  {{%s}}", v.LabelEN, v.Key)
			if v.LabelEN == "" {
				lblEN = lblZH
			}
			ph := any(v.Placeholder)
			if v.Placeholder == "" {
				ph = sdui.Bi("输入变量值（留空则使用默认值）", "Enter value (defaults if empty)")
			}
			val := uiSnap.previewVarValues[v.Key]
			if val == "" {
				val = v.DefaultValue
			}
			varFields = append(varFields, sdui.UINode{
				ID:      "prev-var-" + v.Key,
				Kind:    sdui.NodeInput,
				BindKey: "preview_var_" + v.Key,
				Props: map[string]any{
					"label":       sdui.Bi(lblZH, lblEN),
					"placeholder": ph,
					"value":       val,
					"value_rev":   uiSnap.previewVarRev,
				},
			})
		}
		var bodyNode sdui.UINode
		if len(varFields) >= 2 {
			bodyNode = sdui.Grid("wf-det-vars-grid", 2, 10, varFields...)
		} else {
			bodyNode = varFields[0]
		}
		varsCard := sdui.CardL(
			"wf-detail-vars",
			sdui.Bi("运行前参数配置", "Configure Parameters Before Loading"),
			sdui.Bi("填写下方占位符变量后，点击「载入到任务编排」自动注入所有节点指令（仅生成草稿，不会自动执行）", "Customize placeholders below, then click Load into Workflow to inject them into every node prompt"),
			sdui.Bi(fmt.Sprintf("%d 项参数", len(vars)), fmt.Sprintf("%d vars", len(vars))),
			sdui.ToneAccent,
			bodyNode,
		)
		varsCard.Props["padding"] = 16
		varsCard.Props["gap"] = 10
		pageItems = append(pageItems, varsCard)
	}

	// 4. Layered Stage-by-Stage DAG Pipeline Section.
	pipeHdrLeft := sdui.Column("wf-det-pipe-hl", 2,
		sdui.TextL("wf-det-pipe-title", sdui.Bi("执行流水线与节点详情", "Pipeline Stages & Node Instructions"), 14.5, "semibold", false, ""),
		sdui.TextL("wf-det-pipe-sub", sdui.Bi("按 DAG 拓扑依赖自动分层；同一阶段内节点并行执行，全部完成后再进入下一阶段", "Grouped by topological dependency; nodes within a stage run in parallel before downstream stages start"), 11.5, "regular", true, ""),
	)
	pipeHdrLeft.Props["grow"] = true
	pipeHdr := sdui.Row("wf-det-pipe-hdr", 10, "between", "end",
		pipeHdrLeft,
		sdui.BadgeL("wf-det-pipe-cnt", sdui.Bi(fmt.Sprintf("共 %d 阶段 · %d 节点", len(layers), len(tpl.Spec.Nodes)), fmt.Sprintf("%d stages · %d nodes", len(layers), len(tpl.Spec.Nodes))), sdui.ToneNeutral),
	)
	pipeHdr.Props["pad_x"] = 2
	pipeHdr.Props["wrap"] = true
	pageItems = append(pageItems, pipeHdr)

	titleByID := make(map[string]string, len(tpl.Spec.Nodes))
	for _, n := range tpl.Spec.Nodes {
		if strings.TrimSpace(n.Title) != "" {
			titleByID[n.ID] = strings.TrimSpace(n.Title)
		} else {
			titleByID[n.ID] = n.ID
		}
	}

	stepNum := 0
	for si, stage := range layers {
		if si > 0 {
			stagePassesCtx := false
			for _, n := range stage {
				if n.IncludeContext && len(n.DependsOn) > 0 {
					stagePassesCtx = true
					break
				}
			}
			connTone := sdui.ToneNeutral
			connLbl := sdui.Bi(fmt.Sprintf("等待阶段 %d 全部完成后 → 进入阶段 %d", si, si+1), fmt.Sprintf("After Stage %d completes → Stage %d", si, si+1))
			if stagePassesCtx {
				connTone = sdui.ToneSuccess
				connLbl = sdui.Bi(fmt.Sprintf("汇总阶段 %d 最终回复注入上下文 → 进入阶段 %d", si, si+1), fmt.Sprintf("Pass Stage %d replies as context → Stage %d", si, si+1))
			}
			stemTop := sdui.UINode{
				ID:    fmt.Sprintf("wf-det-conn-t-%d", si),
				Kind:  sdui.NodeDivider,
				Props: map[string]any{"vertical": true, "height": 8},
			}
			stemBot := sdui.UINode{
				ID:    fmt.Sprintf("wf-det-conn-b2-%d", si),
				Kind:  sdui.NodeDivider,
				Props: map[string]any{"vertical": true, "height": 8},
			}
			connCol := sdui.Column(fmt.Sprintf("wf-det-conn-%d", si), 0,
				stemTop,
				iconBadge(fmt.Sprintf("wf-det-conn-b-%d", si), "arrow_down", connLbl, connTone),
				stemBot,
			)
			connCol.Props["align"] = "center"
			pageItems = append(pageItems, connCol)
		}

		stageTone := sdui.ToneAccent
		stageTitle := sdui.Bi("起始入口阶段", "Entry Stage")
		modeLbl := sdui.Bi("单步执行", "Sequential")
		modeTone := sdui.ToneNeutral

		if si == 0 && len(stage) > 1 {
			stageTitle = sdui.Bi(fmt.Sprintf("并行探索与分析（%d 路并发）", len(stage)), fmt.Sprintf("Parallel Analysis (%d nodes)", len(stage)))
			modeLbl = sdui.Bi(fmt.Sprintf("%d 路并行", len(stage)), fmt.Sprintf("%dx Parallel", len(stage)))
			modeTone = sdui.ToneAccent
		} else if si == 0 {
			stageTitle = sdui.Bi("起始拆解与契约定义", "Initial Decomposition")
			modeLbl = sdui.Bi("起始入口", "Entry")
			modeTone = sdui.ToneAccent
		} else if si == len(layers)-1 && len(stage) == 1 {
			stageTone = sdui.ToneSuccess
			stageTitle = sdui.Bi("最终汇聚与结论产出", "Final Synthesis & Deliverable")
			modeLbl = sdui.Bi("汇聚产出", "Synthesis")
			modeTone = sdui.ToneSuccess
		} else if len(stage) > 1 {
			stageTone = sdui.ToneWarning
			stageTitle = sdui.Bi(fmt.Sprintf("并行分治实现（%d 路并发）", len(stage)), fmt.Sprintf("Parallel Execution (%d nodes)", len(stage)))
			modeLbl = sdui.Bi(fmt.Sprintf("%d 路并行", len(stage)), fmt.Sprintf("%dx Parallel", len(stage)))
			modeTone = sdui.ToneWarning
		} else {
			stageTone = sdui.ToneWarning
			stageTitle = sdui.Bi("下游依赖推进", "Downstream Stage")
			modeLbl = sdui.Bi("依赖推进", "Downstream")
			modeTone = sdui.ToneNeutral
		}

		stageHdrLeft := sdui.Row(fmt.Sprintf("wf-det-st-%d-hl", si), 8, "start", "center",
			sdui.BadgeL(fmt.Sprintf("wf-det-st-%d-tag", si), sdui.Bi(fmt.Sprintf("阶段 %d", si+1), fmt.Sprintf("STAGE %02d", si+1)), stageTone),
			sdui.TextL(fmt.Sprintf("wf-det-st-%d-title", si), stageTitle, 13, "semibold", false, ""),
		)
		stageHdrLeft.Props["fit_content"] = true
		stageHdr := sdui.Row(fmt.Sprintf("wf-det-st-%d-hdr", si), 8, "between", "center",
			stageHdrLeft,
			sdui.StatusPillL(fmt.Sprintf("wf-det-st-%d-mode", si), modeLbl, modeTone),
		)
		stageHdr.Props["wrap"] = true

		nodeCards := make([]sdui.UINode, 0, len(stage))
		for _, n := range stage {
			stepNum++
			nodeTitle := strings.TrimSpace(n.Title)
			if nodeTitle == "" {
				nodeTitle = n.ID
			}

			nodeTitleCol := sdui.Column("wf-det-ntc-"+n.ID, 1,
				sdui.TextL("wf-det-nt-"+n.ID, nodeTitle, 13.5, "semibold", false, ""),
				sdui.UINode{
					ID:   "wf-det-nid-" + n.ID,
					Kind: sdui.NodeText,
					Props: map[string]any{
						"text":  n.ID,
						"size":  10.5,
						"mono":  true,
						"muted": true,
					},
				},
			)
			nodeTitleCol.Props["grow"] = true

			nodeLeft := sdui.Row("wf-det-nl-"+n.ID, 8, "start", "center",
				sdui.BadgeL("wf-det-nseq-"+n.ID, fmt.Sprintf("%02d", stepNum), sdui.ToneNeutral),
				nodeTitleCol,
			)
			nodeLeft.Props["grow"] = true

			nodeHdr := sdui.Row("wf-det-nhdr-"+n.ID, 8, "between", "start",
				nodeLeft,
				iconBadge("wf-det-nprov-"+n.ID, "bot", formatProviderDisplay(n.Provider), sdui.ToneAccent),
			)

			var metaChips []sdui.UINode
			for di, depID := range n.DependsOn {
				depName := titleByID[depID]
				if depName == "" {
					depName = depID
				}
				metaChips = append(metaChips, iconBadge(
					fmt.Sprintf("wf-det-ndep-%s-%d", n.ID, di),
					"git_branch",
					sdui.Bi("前置 "+depName, "After "+depName),
					sdui.ToneNeutral,
				))
			}
			if n.IncludeContext && len(n.DependsOn) > 0 {
				metaChips = append(metaChips, iconBadge("wf-det-nctx-"+n.ID, "layers", sdui.Bi("继承上游回复", "Context Pass"), sdui.ToneSuccess))
			}
			if n.TimeoutSeconds > 0 {
				metaChips = append(metaChips, iconBadge("wf-det-nto-"+n.ID, "clock", fmt.Sprintf("%ds", n.TimeoutSeconds), sdui.ToneNeutral))
			}
			if n.Retries > 0 {
				metaChips = append(metaChips, iconBadge("wf-det-nret-"+n.ID, "refresh", sdui.Bi(fmt.Sprintf("重试 %d 次", n.Retries), fmt.Sprintf("Retry %dx", n.Retries)), sdui.ToneNeutral))
			}

			promptHdrItems := []sdui.UINode{
				sdui.TextL("wf-det-plbl-"+n.ID, sdui.Bi("任务指令", "Task Prompt"), 10.5, "medium", true, ""),
			}
			if strings.Contains(n.Prompt, "{{") {
				promptHdrItems = append(promptHdrItems, sdui.BadgeL("wf-det-pvar-"+n.ID, sdui.Bi("含动态变量", "Parameterized"), sdui.ToneWarning))
			}
			promptBox := sdui.Inset("wf-det-pbox-"+n.ID,
				sdui.Row("wf-det-phdr-"+n.ID, 6, "between", "center", promptHdrItems...),
				secondaryText("wf-det-ptxt-"+n.ID, n.Prompt, 12, "regular"),
			)
			promptBox.Props["variant"] = "quiet"
			promptBox.Props["padding"] = 10
			promptBox.Props["gap"] = 5
			promptBox.Props["grow"] = true

			nCardChildren := []sdui.UINode{nodeHdr}
			if len(metaChips) > 0 {
				mRow := sdui.Row("wf-det-nmeta-"+n.ID, 5, "start", "center", metaChips...)
				mRow.Props["wrap"] = true
				nCardChildren = append(nCardChildren, mRow)
			}
			nCardChildren = append(nCardChildren, promptBox)

			nCard := sdui.CardL("wf-det-node-"+n.ID, nil, nil, nil, "", nCardChildren...)
			nCard.Props["padding"] = 14
			nCard.Props["gap"] = 9
			nCard.Props["fill_height"] = true
			nodeCards = append(nodeCards, nCard)
		}

		var stageBody sdui.UINode
		if len(nodeCards) == 1 {
			stageBody = nodeCards[0]
		} else {
			cols := 2
			if embedded && len(nodeCards) >= 3 {
				cols = 3
			}
			stageBody = sdui.Grid(fmt.Sprintf("wf-det-st-%d-grid", si), cols, 10, nodeCards...)
		}

		stageCard := sdui.CardL(fmt.Sprintf("wf-det-stage-%d", si), nil, nil, nil, "", stageHdr, stageBody)
		stageCard.Props["variant"] = "tonal"
		stageCard.Props["padding"] = 14
		stageCard.Props["gap"] = 10
		pageItems = append(pageItems, stageCard)
	}

	// 5. Collapsible Standard JSON Spec & Bottom Safety Action Bar.
	if rawJSON, err := marshalSpecJSON(tpl.Spec); err == nil {
		jsonCode := sdui.UINode{
			ID:   "wf-det-json-code",
			Kind: sdui.NodeCodeBlock,
			Props: map[string]any{
				"language": "json",
				"code":     rawJSON,
				"copyable": true,
			},
		}
		jsonCol := sdui.Collapsible(
			"wf-det-json-col",
			sdui.Bi("查看标准工作流 JSON 契约（DAG v1 · 兼容任务编排与 CLI）", "Inspect Standard Workflow JSON Spec (DAG v1)"),
			false,
			jsonCode,
		)
		jsonCol.Props["icon"] = "code"
		jsonCard := sdui.CardL("wf-det-json-card", nil, nil, nil, "", jsonCol)
		jsonCard.Props["padding"] = 12
		jsonCard.Props["gap"] = 4
		pageItems = append(pageItems, jsonCard)
	}

	footActions := sdui.Row("wf-det-foot-r", 8, "end", "center",
		iconBtn("btn-prev-close", sdui.Bi("返回模板列表", "Back to Templates"), "ghost", "arrow_left", "close_preview", ""),
		iconBtn("btn-prev-foot-copy", sdui.Bi("复制 JSON", "Copy JSON"), "secondary", "copy", "copy_json:"+tpl.ID, ""),
		iconBtn("btn-prev-foot-use", sdui.Bi("载入到任务编排", "Load into Workflow"), "primary", "workflow", "preview_load:"+tpl.ID, ""),
	)
	footActions.Props["fit_content"] = true
	footActions.Props["wrap"] = true

	footRow := sdui.Row("wf-det-foot-row", 12, "between", "center",
		iconText("wf-det-foot-hint", "shield", sdui.Bi("载入仅写入任务编排草稿，不自动执行；可在画布中自由修改节点、Agent 与预算", "Loads into Task Orchestration draft without auto-running; freely adjust nodes, agents, and budgets"), 11.5, "regular", true, "", true),
		footActions,
	)
	footRow.Props["wrap"] = true
	footCard := sdui.CardL("wf-detail-footer", nil, nil, nil, "", footRow)
	footCard.Props["variant"] = "tonal"
	footCard.Props["padding"] = 12
	footCard.Props["gap"] = 0
	pageItems = append(pageItems, footCard)

	return sdui.Column("wf-detail-root", 14, pageItems...)
}

func renderTemplateCard(tpl WorkflowTemplate, isFav bool, useCount int, embedded bool) sdui.UINode {
	catIcon, catTone := categoryVisual(tpl.Category)
	favIcon := "star"
	favTone := sdui.ToneNeutral
	favTip := sdui.Bi("收藏并置顶", "Pin to favorites")
	if isFav {
		favIcon = "star_filled"
		favTone = sdui.ToneWarning
		favTip = sdui.Bi("取消收藏", "Unpin favorite")
	}

	originBadge := sdui.BadgeL("orig-"+tpl.ID, sdui.Bi("内置", "Built-in"), sdui.ToneNeutral)
	if !tpl.BuiltIn {
		originBadge = sdui.BadgeL("orig-"+tpl.ID, sdui.Bi("自定义", "Custom"), sdui.ToneAccent)
	}
	metaBadges := []sdui.UINode{
		sdui.BadgeL("cat-"+tpl.ID, localizedCategory(tpl), catTone),
		originBadge,
		sdui.BadgeL("ncnt-"+tpl.ID, sdui.Bi(fmt.Sprintf("%d 节点 · 并行 %d", len(tpl.Spec.Nodes), max(1, tpl.Spec.Parallelism)), fmt.Sprintf("%d nodes · x%d", len(tpl.Spec.Nodes), max(1, tpl.Spec.Parallelism))), sdui.ToneNeutral),
	}
	if hasContextPassing(tpl.Spec) {
		metaBadges = append(metaBadges, sdui.BadgeL("ctx-"+tpl.ID, sdui.Bi("上下文汇总", "Context"), sdui.ToneSuccess))
	}
	if useCount > 0 {
		metaBadges = append(metaBadges, sdui.BadgeL("use-"+tpl.ID, sdui.Bi(fmt.Sprintf("载入 %d 次", useCount), fmt.Sprintf("Used %dx", useCount)), sdui.ToneNeutral))
	}
	metaRow := sdui.Row("c-meta-"+tpl.ID, 5, "start", "center", metaBadges...)
	metaRow.Props["wrap"] = true

	titleBlock := sdui.Column("c-tcol-"+tpl.ID, 4,
		sdui.TextL("c-title-"+tpl.ID, localizedTitle(tpl), 13.5, "semibold", false, ""),
		metaRow,
	)
	titleBlock.Props["grow"] = true

	headerLeft := sdui.Row("c-hl-"+tpl.ID, 9, "start", "start",
		sdui.UINode{
			ID:    "c-ic-" + tpl.ID,
			Kind:  sdui.NodeBadge,
			Tone:  catTone,
			Props: map[string]any{"icon": catIcon, "label": ""},
		},
		titleBlock,
	)
	headerLeft.Props["grow"] = true

	header := sdui.Row("c-hdr-"+tpl.ID, 8, "between", "start",
		headerLeft,
		iconOnlyBtn("c-fav-"+tpl.ID, favIcon, "fav:"+tpl.ID, favTip, favTone),
	)

	topoPreview := truncateText(buildPipelinePreview(tpl.Spec.Nodes), 56)
	budZH, budEN := formatBudgetSummary(tpl.Spec)
	topoBox := sdui.Inset("c-topo-"+tpl.ID,
		sdui.TextL("c-topo-flow-"+tpl.ID, topoPreview, 11.5, "medium", false, sdui.ToneAccent),
		sdui.TextL("c-topo-bud-"+tpl.ID, sdui.Bi("建议预算："+budZH, "Budget: "+budEN), 10.5, "regular", true, ""),
	)
	topoBox.Props["padding"] = 9
	topoBox.Props["gap"] = 3

	rightActs := []sdui.UINode{
		iconOnlyBtn("c-copy-"+tpl.ID, "copy", "copy_json:"+tpl.ID, sdui.Bi("复制标准工作流 JSON", "Copy workflow JSON"), ""),
	}
	if !embedded {
		if tpl.BuiltIn {
			rightActs = append(rightActs, iconOnlyBtn("c-fork-"+tpl.ID, "edit", "fork:"+tpl.ID, sdui.Bi("派生为自定义模板编辑", "Fork as custom template"), ""))
		} else {
			rightActs = append(rightActs,
				iconOnlyBtn("c-edit-"+tpl.ID, "edit", "edit:"+tpl.ID, sdui.Bi("编辑模板", "Edit template"), ""),
				iconOnlyBtn("c-del-"+tpl.ID, "trash", "delete:"+tpl.ID, sdui.Bi("删除模板", "Delete template"), sdui.ToneDanger),
			)
		}
	}
	rightActRow := sdui.Row("c-racts-"+tpl.ID, 2, "end", "center", rightActs...)
	rightActRow.Props["fit_content"] = true

	leftActs := sdui.Row("c-lacts-"+tpl.ID, 6, "start", "center",
		iconBtn("c-use-"+tpl.ID, sdui.Bi("载入到任务编排", "Load Draft"), "primary", "workflow", "use:"+tpl.ID, ""),
		iconBtn("c-prev-"+tpl.ID, sdui.Bi("预览", "Preview"), "secondary", "eye", "preview:"+tpl.ID, ""),
	)
	leftActs.Props["fit_content"] = true

	footer := sdui.Row("c-foot-"+tpl.ID, 6, "between", "center", leftActs, rightActRow)

	children := []sdui.UINode{header}
	if desc := localizedDesc(tpl); desc != nil {
		children = append(children, sdui.TextL("c-desc-"+tpl.ID, desc, 11.5, "regular", true, ""))
	}
	children = append(children, topoBox, footer)

	card := sdui.CardL("wf-card-"+tpl.ID, nil, nil, nil, "", children...)
	card.Props["padding"] = 14
	card.Props["gap"] = 9
	return card
}

func renderTemplateListRow(tpl WorkflowTemplate, isFav bool, useCount int, embedded bool) sdui.UINode {
	catIcon, catTone := categoryVisual(tpl.Category)
	favIcon := "star"
	favTone := sdui.ToneNeutral
	favTip := sdui.Bi("收藏并置顶", "Pin to favorites")
	if isFav {
		favIcon = "star_filled"
		favTone = sdui.ToneWarning
		favTip = sdui.Bi("取消收藏", "Unpin favorite")
	}

	titleBadges := []sdui.UINode{
		sdui.TextL("l-title-"+tpl.ID, localizedTitle(tpl), 13, "semibold", false, ""),
		sdui.BadgeL("l-cat-"+tpl.ID, localizedCategory(tpl), catTone),
		sdui.BadgeL("l-ncnt-"+tpl.ID, sdui.Bi(fmt.Sprintf("%d 节点 · 并行 %d", len(tpl.Spec.Nodes), max(1, tpl.Spec.Parallelism)), fmt.Sprintf("%d nodes · x%d", len(tpl.Spec.Nodes), max(1, tpl.Spec.Parallelism))), sdui.ToneNeutral),
	}
	if !tpl.BuiltIn {
		titleBadges = append(titleBadges, sdui.BadgeL("l-cust-"+tpl.ID, sdui.Bi("自定义", "Custom"), sdui.ToneAccent))
	}
	if useCount > 0 {
		titleBadges = append(titleBadges, sdui.BadgeL("l-use-"+tpl.ID, sdui.Bi(fmt.Sprintf("载入 %d 次", useCount), fmt.Sprintf("Used %dx", useCount)), sdui.ToneNeutral))
	}
	topLine := sdui.Row("l-top-"+tpl.ID, 6, "start", "center", titleBadges...)
	topLine.Props["wrap"] = true

	topoLine := truncateText(buildPipelinePreview(tpl.Spec.Nodes), 74)
	infoCol := sdui.Column("l-info-"+tpl.ID, 3,
		topLine,
		sdui.TextL("l-topo-"+tpl.ID, topoLine, 11.5, "regular", true, ""),
	)
	infoCol.Props["grow"] = true

	leftGroup := sdui.Row("l-left-"+tpl.ID, 9, "start", "center",
		sdui.UINode{
			ID:    "l-ic-" + tpl.ID,
			Kind:  sdui.NodeBadge,
			Tone:  catTone,
			Props: map[string]any{"icon": catIcon, "label": ""},
		},
		infoCol,
	)
	leftGroup.Props["grow"] = true

	acts := []sdui.UINode{
		iconOnlyBtn("l-fav-"+tpl.ID, favIcon, "fav:"+tpl.ID, favTip, favTone),
		iconOnlyBtn("l-prev-"+tpl.ID, "eye", "preview:"+tpl.ID, sdui.Bi("查看流水线与节点详情", "Inspect pipeline details"), ""),
		iconOnlyBtn("l-copy-"+tpl.ID, "copy", "copy_json:"+tpl.ID, sdui.Bi("复制 JSON", "Copy JSON"), ""),
	}
	if !embedded {
		if tpl.BuiltIn {
			acts = append(acts, iconOnlyBtn("l-fork-"+tpl.ID, "edit", "fork:"+tpl.ID, sdui.Bi("派生编辑", "Fork & edit"), ""))
		} else {
			acts = append(acts,
				iconOnlyBtn("l-edit-"+tpl.ID, "edit", "edit:"+tpl.ID, sdui.Bi("编辑", "Edit"), ""),
				iconOnlyBtn("l-del-"+tpl.ID, "trash", "delete:"+tpl.ID, sdui.Bi("删除", "Delete"), sdui.ToneDanger),
			)
		}
	}
	acts = append(acts, iconBtn("l-use-"+tpl.ID, sdui.Bi("载入", "Load"), "primary", "workflow", "use:"+tpl.ID, ""))

	actRow := sdui.Row("l-acts-"+tpl.ID, 4, "end", "center", acts...)
	actRow.Props["fit_content"] = true

	return sdui.Row("l-row-"+tpl.ID, 10, "between", "center", leftGroup, actRow)
}

func renderLibraryPage(templates []WorkflowTemplate, prefs libraryPrefs, uiSnap libraryUIState, embedded bool) sdui.UINode {
	// Sort favorites first, then custom, then built-in.
	ordered := slices.Clone(templates)
	slices.SortStableFunc(ordered, func(a, b WorkflowTemplate) int {
		fa, fb := prefs.Favorites[a.ID], prefs.Favorites[b.ID]
		if fa != fb {
			if fa {
				return -1
			}
			return 1
		}
		if a.BuiltIn != b.BuiltIn {
			if !a.BuiltIn {
				return -1
			}
			return 1
		}
		return 0
	})

	// Dedicated full-page sub-views: Preview Detail | Parameter Fill | Custom Multi-Node Editor.
	if uiSnap.previewID != "" {
		for _, tpl := range ordered {
			if tpl.ID == uiSnap.previewID {
				return renderPreviewDetailPage(tpl, prefs.Favorites[tpl.ID], prefs.UseCount[tpl.ID], uiSnap, embedded)
			}
		}
	}
	if uiSnap.fillTemplateID != "" {
		for _, tpl := range ordered {
			if tpl.ID == uiSnap.fillTemplateID {
				return renderVariableFillPage(tpl, uiSnap)
			}
		}
	}
	if !embedded && uiSnap.editorOpen {
		return renderEditorPage(uiSnap)
	}

	type catEntry struct {
		zh, en string
		count  int
	}
	catIndex := map[string]int{}
	var categories []catEntry
	favCount, customCount, totalUses := 0, 0, 0
	for _, tpl := range ordered {
		if prefs.Favorites[tpl.ID] {
			favCount++
		}
		if !tpl.BuiltIn {
			customCount++
		}
		totalUses += prefs.UseCount[tpl.ID]
		ck := strings.ToLower(strings.TrimSpace(tpl.Category))
		if ck == "" {
			continue
		}
		if idx, ok := catIndex[ck]; ok {
			categories[idx].count++
		} else {
			en := tpl.CategoryEN
			if en == "" {
				en = tpl.Category
			}
			catIndex[ck] = len(categories)
			categories = append(categories, catEntry{zh: tpl.Category, en: en, count: 1})
		}
	}

	var filtered []WorkflowTemplate
	for _, tpl := range ordered {
		if matchesFilter(tpl, uiSnap.scope, uiSnap.searchQuery, prefs.Favorites) {
			filtered = append(filtered, tpl)
		}
	}

	var children []sdui.UINode

	// 1. Compact 3-Card Meso KPI Strip (Settings view only; omitted when embedded inside Workflow Panel).
	if !embedded {
		kpiStrip := sdui.Grid("wf-kpi-strip", 3, 10,
			sdui.KpiL(
				"wf-kpi-total",
				sdui.Bi("可用工作流模板", "Available Templates"),
				fmt.Sprintf("%d", len(ordered)),
				sdui.Bi(fmt.Sprintf("%d 内置精选 · %d 自定义", len(ordered)-customCount, customCount), fmt.Sprintf("%d built-in · %d custom", len(ordered)-customCount, customCount)),
				sdui.ToneAccent,
			),
			sdui.KpiL(
				"wf-kpi-fav",
				sdui.Bi("常用收藏 / 载入", "Favorites / Loads"),
				fmt.Sprintf("%d / %d", favCount, totalUses),
				sdui.Bi("一键载入任务编排草稿，不静默运行", "Loads into Workflow draft safely"),
				sdui.ToneSuccess,
			),
			sdui.KpiL(
				"wf-kpi-compat",
				sdui.Bi("契约兼容性", "Spec Compatibility"),
				"DAG v1",
				sdui.Bi("100% 兼容任务编排与 CLI JSON", "Compatible with Desktop & CLI JSON"),
				sdui.ToneNeutral,
			),
		)
		children = append(children, kpiStrip)
	}

	// 2. Unified Toolbar: Search + Card/List Segmented + Import JSON + New Template.
	searchNode := sdui.UINode{
		ID:       "wf-search",
		Kind:     sdui.NodeInput,
		BindKey:  "search_query",
		ActionID: "search",
		Props: map[string]any{
			"variant":         "search",
			"placeholder":     sdui.Bi("搜索模板名称、场景分类、节点名或指令内容…", "Search workflow templates, categories, or node prompts..."),
			"value":           uiSnap.searchQuery,
			"value_rev":       uiSnap.searchRev,
			"clear_action_id": "clear_search",
		},
	}
	searchWrap := sdui.Column("wf-search-wrap", 0, searchNode)
	searchWrap.Props["grow"] = true

	viewSeg := sdui.UINode{
		ID:       "wf-view-seg",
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

	toolbarRightChildren := []sdui.UINode{viewSeg}
	if !embedded {
		importLbl := sdui.Bi("导入 JSON", "Import JSON")
		importVar := "secondary"
		if uiSnap.importOpen {
			importLbl = sdui.Bi("收起导入", "Close Import")
		}
		newLbl := sdui.Bi("新建模板", "New Template")
		newVar := "primary"
		newIcon := "plus"
		if uiSnap.editorOpen && uiSnap.editingID == "" {
			newLbl = sdui.Bi("收起编辑", "Close Editor")
			newVar = "secondary"
			newIcon = "x"
		}
		toolbarRightChildren = append(toolbarRightChildren,
			iconBtn("btn-toolbar-import", importLbl, importVar, "arrow_up", "toggle_import", ""),
			iconBtn("btn-toolbar-new", newLbl, newVar, newIcon, "toggle_editor", ""),
		)
	}
	toolbarRight := sdui.Row("wf-toolbar-r", 8, "end", "center", toolbarRightChildren...)
	toolbarRight.Props["fit_content"] = true
	children = append(children, sdui.Row("wf-toolbar", 10, "between", "center", searchWrap, toolbarRight))

	// 3. Scope & Category Filter Pills.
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
	pills := []sdui.UINode{
		makeScopePill("scope-all", sdui.Bi(fmt.Sprintf("全部 (%d)", len(ordered)), fmt.Sprintf("All (%d)", len(ordered))), "all"),
		makeScopePill("scope-fav", sdui.Bi(fmt.Sprintf("常用收藏 (%d)", favCount), fmt.Sprintf("Favorites (%d)", favCount)), "favorites"),
	}
	if !embedded || customCount > 0 {
		pills = append(pills, makeScopePill("scope-custom", sdui.Bi(fmt.Sprintf("自定义 (%d)", customCount), fmt.Sprintf("Custom (%d)", customCount)), "custom"))
	}
	for _, c := range categories {
		pills = append(pills, makeScopePill(
			"scope-cat-"+c.en,
			sdui.Bi(fmt.Sprintf("%s (%d)", c.zh, c.count), fmt.Sprintf("%s (%d)", c.en, c.count)),
			"cat:"+c.zh,
		))
	}
	filterRow := sdui.Row("wf-filter-pills", 6, "start", "center", pills...)
	filterRow.Props["wrap"] = true
	children = append(children, filterRow)

	// 4. Contextual JSON Import Drawer (only triggered from top toolbar in Settings).
	if !embedded && uiSnap.importOpen {
		children = append(children, renderImportJSONCard(uiSnap))
	}

	// 5. Template Gallery: Empty State | 2-Column Card Grid | Compact List View.
	if len(filtered) == 0 {
		emptyActs := []sdui.UINode{
			sdui.ButtonL("btn-empty-reset", sdui.Bi("重置筛选", "Reset Filters"), "secondary", "reset_filters"),
		}
		if !embedded {
			emptyActs = append(emptyActs, iconBtn("btn-empty-new", sdui.Bi("新建模板", "New Template"), "primary", "plus", "toggle_editor", ""))
		}
		children = append(children, sdui.EmptyState(
			"wf-empty",
			sdui.Bi("没有匹配的工作流模板", "No Matching Workflow Templates"),
			sdui.Bi("尝试清空搜索关键词或切换分类", "Try clearing search filters or switching category"),
			sdui.Row("wf-empty-acts", 8, "center", "center", emptyActs...),
		))
	} else if uiSnap.viewMode == viewModeList {
		rows := make([]sdui.UINode, 0, len(filtered)*2)
		for i, tpl := range filtered {
			if i > 0 {
				rows = append(rows, sdui.Divider("list-div-"+tpl.ID))
			}
			rows = append(rows, renderTemplateListRow(tpl, prefs.Favorites[tpl.ID], prefs.UseCount[tpl.ID], embedded))
		}
		listCard := sdui.CardL("wf-list-card", nil, nil, nil, "", rows...)
		listCard.Props["padding"] = 14
		listCard.Props["gap"] = 10
		children = append(children, listCard)
	} else {
		cards := make([]sdui.UINode, 0, len(filtered))
		for _, tpl := range filtered {
			cards = append(cards, renderTemplateCard(tpl, prefs.Favorites[tpl.ID], prefs.UseCount[tpl.ID], embedded))
		}
		children = append(children, sdui.Grid("wf-card-grid", 2, 12, cards...))
	}

	return sdui.Column("wf-page-root", 12, children...)
}
