package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	pluginID        = "mycode-prompt-library"
	kvCollection    = "templates"
	kvCustomListKey = "custom_v1"
	kvPrefsKey      = "prefs_v1"

	viewModeCard = 0
	viewModeList = 1
)

type PromptTemplate struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	TitleEN       string `json:"title_en,omitempty"`
	Category      string `json:"category"`
	CategoryEN    string `json:"category_en,omitempty"`
	Description   string `json:"description,omitempty"`
	DescriptionEN string `json:"description_en,omitempty"`
	Body          string `json:"body"`
	BodyEN        string `json:"body_en,omitempty"`
	BuiltIn       bool   `json:"built_in,omitempty"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
}

type libraryPrefs struct {
	ViewMode  string          `json:"view_mode,omitempty"` // "card" | "list"
	Favorites map[string]bool `json:"favorites,omitempty"`
	UseCount  map[string]int  `json:"use_count,omitempty"`
}

type libraryUIState struct {
	viewMode    int    // 0 = card, 1 = list
	scope       string // "all", "favorites", "custom", or "cat:<category>"
	searchQuery string
	editorOpen  bool
	editingID   string // non-empty when editing an existing custom template
	draftTitle  string
	draftCat    string
	draftDesc   string
	draftBody   string
	formRev     int
	searchRev   int
	viewRev     int
}

var builtinTemplates = []PromptTemplate{
	{
		ID:            "builtin-review",
		Title:         "PR 代码评审",
		TitleEN:       "PR Code Review",
		Category:      "评审",
		CategoryEN:    "Review",
		Description:   "全面审查当前 git diff 中的正确性、并发竞争、边界异常处理与安全隐患。",
		DescriptionEN: "Thorough diff audit for correctness, concurrency races, edge cases, and security.",
		Body:          "请全面审查当前 git diff 改动，重点排查：1）逻辑正确性与边界条件；2）并发竞争与资源泄漏；3）错误处理遗漏与安全风险。请按严重程度分级列出问题，附上精确文件路径、行号及最小修改建议。",
		BodyEN:        "Review the current git diff thoroughly. Focus on correctness bugs, race conditions, error handling edge cases, and security issues. List findings by severity with exact file paths and minimal fix suggestions.",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-rootcause",
		Title:         "根因排查与最小修复",
		TitleEN:       "Bug Root-Cause Investigation",
		Category:      "排障",
		CategoryEN:    "Debug",
		Description:   "先复现并定位确切根因，再给出影响面最小的修复方案与回归测试。",
		DescriptionEN: "Reproduce and trace exact failure conditions before proposing a minimal safe fix.",
		Body:          "在修改任何代码前，请先逐步复现并追踪该问题的根本原因：1）指出精确触发条件与调用链；2）解释问题产生的内在机理；3）给出影响面最小的安全修复方案，并补齐可稳定复现的回归单元测试。",
		BodyEN:        "Reproduce and trace the root cause of this issue step by step before editing any code. Cite the exact failing condition, explain why it occurs, and propose the smallest safe fix with regression tests.",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-refactor",
		Title:         "渐进式安全重构方案",
		TitleEN:       "Safe Incremental Refactor Plan",
		Category:      "重构",
		CategoryEN:    "Refactor",
		Description:   "拆解模块耦合与重复逻辑，输出可逐步验证、保持行为等价的重构计划。",
		DescriptionEN: "Break down coupling and duplication into ordered, behavior-preserving refactor steps.",
		Body:          "请分析当前模块的耦合关系、重复代码与模糊边界，制定一份分步、保持行为等价的渐进式重构计划：每一步保持 diff 精简可独立回滚，并明确每一步完成后的验证测试命令。",
		BodyEN:        "Analyze this module for coupling, duplication, and unclear boundaries. Propose a small, behavior-preserving refactoring plan in ordered steps, keeping diffs minimal and verifying tests after each step.",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-tests",
		Title:         "表驱动单元测试生成",
		TitleEN:       "Table-Driven Unit Tests",
		Category:      "测试",
		CategoryEN:    "Testing",
		Description:   "针对近期改动生成覆盖正常流、边界值与异常分支的确定性单元测试。",
		DescriptionEN: "Generate deterministic unit tests covering happy paths, boundaries, and errors.",
		Body:          "请为近期改动编写聚焦且确定性的表驱动单元测试，覆盖正常路径、边界输入与错误分支；避免使用脆弱的 sleep 或外部网络依赖，确保本地重复运行 100% 稳定通过。",
		BodyEN:        "Write focused, deterministic unit tests for the recent changes covering happy paths, boundary conditions, and error branches. Avoid flaky sleeps or external network dependencies.",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-commit",
		Title:         "规范化 Git 提交摘要",
		TitleEN:       "Conventional Commit Summary",
		Category:      "Git",
		CategoryEN:    "Git",
		Description:   "基于 git status 与 diff 生成符合 Conventional Commits 的精炼提交说明。",
		DescriptionEN: "Draft a concise Conventional Commits message from git status and diff.",
		Body:          "请检查当前 git status 与 git diff，起草一条符合 Conventional Commits 规范的提交信息：标题控制在 72 字符以内，正文用要点简述关键行为变化与影响范围。",
		BodyEN:        "Inspect git status and git diff, then draft a concise Conventional Commits message (subject <= 72 chars + bullet summary of key behavioral changes).",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-arch",
		Title:         "模块架构与依赖分析",
		TitleEN:       "Module Architecture Overview",
		Category:      "架构",
		CategoryEN:    "Architecture",
		Description:   "快速梳理目录结构、核心入口、数据流向与潜在技术债。",
		DescriptionEN: "Map directory boundaries, entry points, data flow, and architectural risks.",
		Body:          "请梳理当前仓库或指定模块的架构设计：1）核心目录职责与启动入口；2）关键数据流与状态管理链路；3）外部依赖与扩展点；4）值得优先治理的复杂度或技术债。",
		BodyEN:        "Map the architecture of this repository or target module: core entry points, package boundaries, state/data flow, external dependencies, and top technical debt priorities.",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-perf",
		Title:         "性能瓶颈定位与优化",
		TitleEN:       "Performance Bottleneck Audit",
		Category:      "性能",
		CategoryEN:    "Performance",
		Description:   "排查热路径分配、重复计算、锁竞争与 I/O 阻塞，提供可量化优化方案。",
		DescriptionEN: "Audit hot-path allocations, redundant work, lock contention, and blocking I/O.",
		Body:          "请针对当前关键路径进行性能审计：识别高频内存分配、重复计算、锁竞争或同步阻塞 I/O，按收益/风险排序给出具体优化建议，并附上基准测试或耗时验证方法。",
		BodyEN:        "Audit hot paths for excessive allocations, redundant computation, lock contention, and blocking I/O. Rank optimizations by impact vs risk and include benchmark verification steps.",
		BuiltIn:       true,
	},
	{
		ID:            "builtin-docs",
		Title:         "接口文档与变更说明",
		TitleEN:       "API & Release Notes",
		Category:      "文档",
		CategoryEN:    "Docs",
		Description:   "根据实现代码提炼清晰的使用说明、配置项表格与版本变更日志。",
		DescriptionEN: "Generate concise usage docs, option tables, and changelog highlights from code.",
		Body:          "请依据当前代码实现整理清晰的技术文档与变更说明：包含核心能力概述、关键参数/配置项说明、最小可运行示例及升级注意事项，保持结构简洁易读。",
		BodyEN:        "Generate concise developer documentation and release notes from the implementation: capabilities summary, key configuration options, minimal runnable examples, and upgrade notes.",
		BuiltIn:       true,
	},
}

var categoryPresets = []struct {
	zh string
	en string
}{
	{"评审", "Review"},
	{"排障", "Debug"},
	{"重构", "Refactor"},
	{"测试", "Testing"},
	{"架构", "Architecture"},
	{"性能", "Performance"},
	{"文档", "Docs"},
	{"Git", "Git"},
}

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type promptLibrary struct {
	mu     sync.Mutex
	kv     kvBackend
	custom []PromptTemplate
	prefs  libraryPrefs
	ui     libraryUIState
	loaded bool
}

func (pl *promptLibrary) loadLocked(ctx context.Context) {
	if pl.loaded {
		return
	}
	pl.loaded = true
	pl.ui.scope = "all"
	pl.prefs = libraryPrefs{
		ViewMode:  "card",
		Favorites: map[string]bool{},
		UseCount:  map[string]int{},
	}
	if pl.kv == nil {
		return
	}
	if raw, _, found, err := pl.kv.KVGet(ctx, kvCollection, kvCustomListKey); err == nil && found && len(raw) > 0 {
		var list []PromptTemplate
		if json.Unmarshal(raw, &list) == nil {
			pl.custom = list
		}
	}
	if raw, _, found, err := pl.kv.KVGet(ctx, kvCollection, kvPrefsKey); err == nil && found && len(raw) > 0 {
		var p libraryPrefs
		if json.Unmarshal(raw, &p) == nil {
			if p.Favorites == nil {
				p.Favorites = map[string]bool{}
			}
			if p.UseCount == nil {
				p.UseCount = map[string]int{}
			}
			pl.prefs = p
			if p.ViewMode == "list" {
				pl.ui.viewMode = viewModeList
			} else {
				pl.ui.viewMode = viewModeCard
			}
		}
	}
}

func (pl *promptLibrary) saveCustomLocked(ctx context.Context) error {
	if pl.kv == nil {
		return nil
	}
	raw, err := json.Marshal(pl.custom)
	if err != nil {
		return err
	}
	_, err = pl.kv.KVPut(ctx, kvCollection, kvCustomListKey, raw, nil, 0)
	return err
}

func (pl *promptLibrary) savePrefsLocked(ctx context.Context) {
	if pl.kv == nil {
		return
	}
	if pl.ui.viewMode == viewModeList {
		pl.prefs.ViewMode = "list"
	} else {
		pl.prefs.ViewMode = "card"
	}
	raw, err := json.Marshal(pl.prefs)
	if err != nil {
		return
	}
	_, _ = pl.kv.KVPut(ctx, kvCollection, kvPrefsKey, raw, nil, 0)
}

func (pl *promptLibrary) snapshot(ctx context.Context) (templates []PromptTemplate, prefs libraryPrefs, uiSnap libraryUIState) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	templates = make([]PromptTemplate, 0, len(builtinTemplates)+len(pl.custom))
	templates = append(templates, pl.custom...)
	templates = append(templates, builtinTemplates...)

	favCopy := make(map[string]bool, len(pl.prefs.Favorites))
	for k, v := range pl.prefs.Favorites {
		if v {
			favCopy[k] = true
		}
	}
	useCopy := make(map[string]int, len(pl.prefs.UseCount))
	for k, v := range pl.prefs.UseCount {
		if v > 0 {
			useCopy[k] = v
		}
	}
	prefs = libraryPrefs{
		ViewMode:  pl.prefs.ViewMode,
		Favorites: favCopy,
		UseCount:  useCopy,
	}
	uiSnap = pl.ui
	return templates, prefs, uiSnap
}

func (pl *promptLibrary) findByID(ctx context.Context, id string) (PromptTemplate, bool) {
	templates, _, _ := pl.snapshot(ctx)
	for _, tpl := range templates {
		if tpl.ID == id {
			return tpl, true
		}
	}
	return PromptTemplate{}, false
}

func (pl *promptLibrary) recordUse(ctx context.Context, id string) {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	if pl.prefs.UseCount == nil {
		pl.prefs.UseCount = map[string]int{}
	}
	pl.prefs.UseCount[id]++
	pl.savePrefsLocked(ctx)
}

func (pl *promptLibrary) toggleFavorite(ctx context.Context, id string) bool {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	if pl.prefs.Favorites == nil {
		pl.prefs.Favorites = map[string]bool{}
	}
	next := !pl.prefs.Favorites[id]
	if next {
		pl.prefs.Favorites[id] = true
	} else {
		delete(pl.prefs.Favorites, id)
	}
	pl.savePrefsLocked(ctx)
	return next
}

func (pl *promptLibrary) setViewMode(ctx context.Context, mode int) {
	if mode != viewModeList {
		mode = viewModeCard
	}
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	pl.ui.viewMode = mode
	pl.ui.viewRev++
	pl.savePrefsLocked(ctx)
}

func (pl *promptLibrary) saveCustom(ctx context.Context, editingID, title, category, desc, body string) (PromptTemplate, bool, error) {
	title = strings.TrimSpace(title)
	category = strings.TrimSpace(category)
	desc = strings.TrimSpace(desc)
	body = strings.TrimSpace(body)
	if title == "" || body == "" {
		return PromptTemplate{}, false, fmt.Errorf("请填写模板名称与提示词正文 / Title and prompt content are required")
	}
	if category == "" {
		category = "自定义"
	}
	now := time.Now().Unix()

	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)

	if editingID != "" {
		for i := range pl.custom {
			if pl.custom[i].ID == editingID {
				pl.custom[i].Title = title
				pl.custom[i].Category = category
				pl.custom[i].Description = desc
				pl.custom[i].Body = body
				pl.custom[i].UpdatedAt = now
				if err := pl.saveCustomLocked(ctx); err != nil {
					return PromptTemplate{}, true, err
				}
				return pl.custom[i], true, nil
			}
		}
	}

	tpl := PromptTemplate{
		ID:          fmt.Sprintf("custom-%d", time.Now().UnixNano()),
		Title:       title,
		Category:    category,
		Description: desc,
		Body:        body,
		UpdatedAt:   now,
	}
	pl.custom = append([]PromptTemplate{tpl}, pl.custom...)
	if err := pl.saveCustomLocked(ctx); err != nil {
		return PromptTemplate{}, false, err
	}
	return tpl, false, nil
}

func (pl *promptLibrary) deleteCustom(ctx context.Context, id string) bool {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	next := make([]PromptTemplate, 0, len(pl.custom))
	removed := false
	for _, tpl := range pl.custom {
		if tpl.ID == id {
			removed = true
			continue
		}
		next = append(next, tpl)
	}
	if !removed {
		return false
	}
	pl.custom = next
	delete(pl.prefs.Favorites, id)
	delete(pl.prefs.UseCount, id)
	if pl.ui.editingID == id {
		pl.ui.editorOpen = false
		pl.ui.editingID = ""
		pl.ui.draftTitle = ""
		pl.ui.draftCat = ""
		pl.ui.draftDesc = ""
		pl.ui.draftBody = ""
		pl.ui.formRev++
	}
	_ = pl.saveCustomLocked(ctx)
	pl.savePrefsLocked(ctx)
	return true
}

func parseFormInt(vals map[string]any, key string, fallback int) int {
	if vals == nil {
		return fallback
	}
	raw, ok := vals[key]
	if !ok || raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return fallback
}

func formString(vals map[string]any, key string) string {
	if vals == nil {
		return ""
	}
	s, _ := vals[key].(string)
	return s
}

func orderedTemplates(templates []PromptTemplate, favs map[string]bool) []PromptTemplate {
	out := slices.Clone(templates)
	slices.SortStableFunc(out, func(a, b PromptTemplate) int {
		fa, fb := favs[a.ID], favs[b.ID]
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
	return out
}

func buildServer(in io.Reader, out io.Writer, kvOverride kvBackend) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	var kv kvBackend = srv.Host()
	if kvOverride != nil {
		kv = kvOverride
	}
	lib := &promptLibrary{kv: kv}

	renderForEvent := func(ctx context.Context, viewID string) sdui.UINode {
		templates, prefs, uiSnap := lib.snapshot(ctx)
		return renderLibraryPage(templates, prefs, uiSnap, strings.HasPrefix(viewID, "settings:"))
	}

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "slot" || req.SlotID == sdui.SlotChatComposerToolbar {
				root := sdui.ButtonL("slot-open-prompts", sdui.Bi("提示词", "Prompts"), "ghost", "open_library")
				return &sdui.UIResponse{Root: &root}, nil
			}
			templates, prefs, uiSnap := lib.snapshot(ctx)
			root := renderLibraryPage(templates, prefs, uiSnap, req.Kind == "settings")
			return &sdui.UIResponse{Root: &root}, nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			action := strings.TrimSpace(ev.ActionID)
			switch {
			case action == "open_library":
				return &sdui.UIResponse{
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "prompts"},
				}, nil

			case action == "set_view_mode":
				mode := parseFormInt(ev.FormValues, "view_mode", viewModeCard)
				lib.setViewMode(ctx, mode)
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "view_card":
				lib.setViewMode(ctx, viewModeCard)
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "view_list":
				lib.setViewMode(ctx, viewModeList)
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "scope:"):
				nextScope := strings.TrimPrefix(action, "scope:")
				if nextScope == "" {
					nextScope = "all"
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.scope = nextScope
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "search":
				q := strings.TrimSpace(formString(ev.FormValues, "search_query"))
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.searchQuery = q
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "clear_search":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.searchQuery = ""
				lib.ui.searchRev++
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "reset_filters":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.scope = "all"
				lib.ui.searchQuery = ""
				lib.ui.searchRev++
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "toggle_editor":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				if lib.ui.editorOpen && lib.ui.editingID == "" {
					lib.ui.editorOpen = false
				} else {
					lib.ui.editorOpen = true
					lib.ui.editingID = ""
					lib.ui.draftTitle = ""
					lib.ui.draftCat = ""
					lib.ui.draftDesc = ""
					lib.ui.draftBody = ""
					lib.ui.formRev++
				}
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "cancel_editor":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.editorOpen = false
				lib.ui.editingID = ""
				lib.ui.draftTitle = ""
				lib.ui.draftCat = ""
				lib.ui.draftDesc = ""
				lib.ui.draftBody = ""
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "pick_cat:"):
				cat := strings.TrimSpace(strings.TrimPrefix(action, "pick_cat:"))
				lib.mu.Lock()
				lib.loadLocked(ctx)
				if v := formString(ev.FormValues, "title"); v != "" {
					lib.ui.draftTitle = v
				}
				if v := formString(ev.FormValues, "description"); v != "" {
					lib.ui.draftDesc = v
				}
				if v := formString(ev.FormValues, "body"); v != "" {
					lib.ui.draftBody = v
				}
				lib.ui.draftCat = cat
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "edit:"):
				id := strings.TrimPrefix(action, "edit:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok || tpl.BuiltIn {
					return &sdui.UIResponse{Toast: sdui.ToastBi("仅自定义模板可直接编辑，内置模板请点击「派生」", "Only custom templates can be edited directly; fork built-in templates instead", sdui.ToneWarning)}, nil
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.editorOpen = true
				lib.ui.editingID = tpl.ID
				lib.ui.draftTitle = tpl.Title
				lib.ui.draftCat = tpl.Category
				lib.ui.draftDesc = tpl.Description
				lib.ui.draftBody = tpl.Body
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "fork:"):
				id := strings.TrimPrefix(action, "fork:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该模板", "Template not found", sdui.ToneWarning)}, nil
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.editorOpen = true
				lib.ui.editingID = ""
				lib.ui.draftTitle = tpl.Title + "（自定义）"
				lib.ui.draftCat = tpl.Category
				lib.ui.draftDesc = tpl.Description
				lib.ui.draftBody = tpl.Body
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{
					Root:  &root,
					Toast: sdui.ToastBi("已载入模板副本，修改后保存即可创建自定义模板", "Template copied into editor — customize and save", sdui.ToneAccent),
				}, nil

			case strings.HasPrefix(action, "fav:"):
				id := strings.TrimPrefix(action, "fav:")
				if _, ok := lib.findByID(ctx, id); !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该模板", "Template not found", sdui.ToneWarning)}, nil
				}
				nowFav := lib.toggleFavorite(ctx, id)
				root := renderForEvent(ctx, ev.ViewID)
				toast := sdui.ToastBi("已取消收藏", "Removed from favorites", sdui.ToneNeutral)
				if nowFav {
					toast = sdui.ToastBi("已加入常用收藏并置顶", "Pinned to favorites", sdui.ToneSuccess)
				}
				return &sdui.UIResponse{Root: &root, Toast: toast}, nil

			case strings.HasPrefix(action, "insert:"):
				id := strings.TrimPrefix(action, "insert:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该模板", "Template not found", sdui.ToneWarning)}, nil
				}
				lib.recordUse(ctx, tpl.ID)
				root := renderForEvent(ctx, ev.ViewID)
				titleEN := tpl.TitleEN
				if titleEN == "" {
					titleEN = tpl.Title
				}
				return &sdui.UIResponse{
					Root:         &root,
					InsertPrompt: tpl.Body,
					Toast:        sdui.ToastBi("已插入提示词："+tpl.Title, "Inserted prompt: "+titleEN, sdui.ToneSuccess),
				}, nil

			case strings.HasPrefix(action, "copy:"):
				id := strings.TrimPrefix(action, "copy:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该模板", "Template not found", sdui.ToneWarning)}, nil
				}
				lib.recordUse(ctx, tpl.ID)
				root := renderForEvent(ctx, ev.ViewID)
				titleEN := tpl.TitleEN
				if titleEN == "" {
					titleEN = tpl.Title
				}
				return &sdui.UIResponse{
					Root:     &root,
					CopyText: tpl.Body,
					Toast:    sdui.ToastBi("已复制提示词："+tpl.Title, "Copied prompt: "+titleEN, sdui.ToneSuccess),
				}, nil

			case action == "create_template" || action == "save_template":
				title := formString(ev.FormValues, "title")
				cat := formString(ev.FormValues, "category")
				desc := formString(ev.FormValues, "description")
				body := formString(ev.FormValues, "body")

				lib.mu.Lock()
				lib.loadLocked(ctx)
				editingID := lib.ui.editingID
				if action == "create_template" {
					editingID = ""
				}
				lib.mu.Unlock()

				tpl, updated, err := lib.saveCustom(ctx, editingID, title, cat, desc, body)
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				lib.mu.Lock()
				lib.ui.editorOpen = false
				lib.ui.editingID = ""
				lib.ui.draftTitle = ""
				lib.ui.draftCat = ""
				lib.ui.draftDesc = ""
				lib.ui.draftBody = ""
				lib.ui.formRev++
				lib.mu.Unlock()

				root := renderForEvent(ctx, ev.ViewID)
				toast := sdui.ToastBi("已保存模板："+tpl.Title, "Saved template: "+tpl.Title, sdui.ToneSuccess)
				if updated {
					toast = sdui.ToastBi("已更新模板："+tpl.Title, "Updated template: "+tpl.Title, sdui.ToneSuccess)
				}
				return &sdui.UIResponse{
					Root:  &root,
					Toast: toast,
				}, nil

			case strings.HasPrefix(action, "delete:"):
				id := strings.TrimPrefix(action, "delete:")
				if !lib.deleteCustom(ctx, id) {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该模板", "Template not found", sdui.ToneWarning)}, nil
				}
				root := renderForEvent(ctx, ev.ViewID)
				return &sdui.UIResponse{
					Root:  &root,
					Toast: sdui.ToastBi("已删除自定义模板", "Deleted custom template", sdui.ToneNeutral),
				}, nil

			default:
				return &sdui.UIResponse{}, nil
			}
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	_ = srv.Serve(context.Background())
}
