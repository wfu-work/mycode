package main

import (
	"bytes"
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
	pluginID        = "mycode-workflow-templates"
	kvCollection    = "workflow_templates"
	kvCustomListKey = "custom_v1"
	kvPrefsKey      = "prefs_v1"

	viewModeCard = 0
	viewModeList = 1
)

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type workflowLibrary struct {
	mu     sync.Mutex
	kv     kvBackend
	custom []WorkflowTemplate
	prefs  libraryPrefs
	ui     libraryUIState
	loaded bool
}

func (wl *workflowLibrary) loadLocked(ctx context.Context) {
	if wl.loaded {
		return
	}
	wl.loaded = true
	wl.ui.scope = "all"
	wl.ui.draftParallel = "2"
	wl.ui.draftCat = "评审"
	wl.ui.importCat = "评审"
	wl.prefs = libraryPrefs{
		ViewMode:  "card",
		Favorites: map[string]bool{},
		UseCount:  map[string]int{},
	}
	if wl.kv == nil {
		return
	}
	if raw, _, found, err := wl.kv.KVGet(ctx, kvCollection, kvCustomListKey); err == nil && found && len(raw) > 0 {
		var list []WorkflowTemplate
		if json.Unmarshal(raw, &list) == nil {
			wl.custom = list
		}
	}
	if raw, _, found, err := wl.kv.KVGet(ctx, kvCollection, kvPrefsKey); err == nil && found && len(raw) > 0 {
		var p libraryPrefs
		if json.Unmarshal(raw, &p) == nil {
			if p.Favorites == nil {
				p.Favorites = map[string]bool{}
			}
			if p.UseCount == nil {
				p.UseCount = map[string]int{}
			}
			wl.prefs = p
			if p.ViewMode == "list" {
				wl.ui.viewMode = viewModeList
			} else {
				wl.ui.viewMode = viewModeCard
			}
		}
	}
}

func (wl *workflowLibrary) saveCustomLocked(ctx context.Context) error {
	if wl.kv == nil {
		return nil
	}
	raw, err := json.Marshal(wl.custom)
	if err != nil {
		return err
	}
	_, err = wl.kv.KVPut(ctx, kvCollection, kvCustomListKey, raw, nil, 0)
	return err
}

func (wl *workflowLibrary) savePrefsLocked(ctx context.Context) {
	if wl.kv == nil {
		return
	}
	if wl.ui.viewMode == viewModeList {
		wl.prefs.ViewMode = "list"
	} else {
		wl.prefs.ViewMode = "card"
	}
	raw, err := json.Marshal(wl.prefs)
	if err != nil {
		return
	}
	_, _ = wl.kv.KVPut(ctx, kvCollection, kvPrefsKey, raw, nil, 0)
}

func (wl *workflowLibrary) snapshot(ctx context.Context) ([]WorkflowTemplate, libraryPrefs, libraryUIState) {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	wl.loadLocked(ctx)

	all := make([]WorkflowTemplate, 0, len(wl.custom)+len(builtinTemplates))
	all = append(all, wl.custom...)
	all = append(all, builtinTemplates...)

	favCopy := make(map[string]bool, len(wl.prefs.Favorites))
	for k, v := range wl.prefs.Favorites {
		if v {
			favCopy[k] = true
		}
	}
	useCopy := make(map[string]int, len(wl.prefs.UseCount))
	for k, v := range wl.prefs.UseCount {
		if v > 0 {
			useCopy[k] = v
		}
	}
	prefs := libraryPrefs{
		ViewMode:  wl.prefs.ViewMode,
		Favorites: favCopy,
		UseCount:  useCopy,
	}

	uiCopy := wl.ui
	if len(wl.ui.draftNodes) > 0 {
		uiCopy.draftNodes = slices.Clone(wl.ui.draftNodes)
	}
	if len(wl.ui.fillValues) > 0 {
		uiCopy.fillValues = make(map[string]string, len(wl.ui.fillValues))
		for k, v := range wl.ui.fillValues {
			uiCopy.fillValues[k] = v
		}
	}
	if len(wl.ui.previewVarValues) > 0 {
		uiCopy.previewVarValues = make(map[string]string, len(wl.ui.previewVarValues))
		for k, v := range wl.ui.previewVarValues {
			uiCopy.previewVarValues[k] = v
		}
	}
	return all, prefs, uiCopy
}

func (wl *workflowLibrary) findByID(ctx context.Context, id string) (WorkflowTemplate, bool) {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	wl.loadLocked(ctx)
	for _, t := range wl.custom {
		if t.ID == id {
			return t, true
		}
	}
	for _, t := range builtinTemplates {
		if t.ID == id {
			return t, true
		}
	}
	return WorkflowTemplate{}, false
}

func (wl *workflowLibrary) toggleFavorite(ctx context.Context, id string) bool {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	wl.loadLocked(ctx)
	if wl.prefs.Favorites == nil {
		wl.prefs.Favorites = map[string]bool{}
	}
	next := !wl.prefs.Favorites[id]
	if next {
		wl.prefs.Favorites[id] = true
	} else {
		delete(wl.prefs.Favorites, id)
	}
	wl.savePrefsLocked(ctx)
	return next
}

func (wl *workflowLibrary) recordUse(ctx context.Context, id string) {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	wl.loadLocked(ctx)
	if wl.prefs.UseCount == nil {
		wl.prefs.UseCount = map[string]int{}
	}
	wl.prefs.UseCount[id]++
	wl.savePrefsLocked(ctx)
}

func (wl *workflowLibrary) saveCustom(ctx context.Context, editingID string, tpl WorkflowTemplate) (WorkflowTemplate, bool, error) {
	tpl.Title = strings.TrimSpace(tpl.Title)
	tpl.Category = strings.TrimSpace(tpl.Category)
	tpl.Description = strings.TrimSpace(tpl.Description)
	if tpl.Title == "" {
		return WorkflowTemplate{}, false, fmt.Errorf("模板名称不能为空")
	}
	if tpl.Category == "" {
		tpl.Category = "自定义"
	}
	if strings.TrimSpace(tpl.Spec.Title) == "" {
		tpl.Spec.Title = tpl.Title
	}
	if tpl.Spec.Parallelism <= 0 {
		tpl.Spec.Parallelism = 2
	}
	if err := validateWorkflowSpec(tpl.Spec); err != nil {
		return WorkflowTemplate{}, false, err
	}
	catEN := tpl.CategoryEN
	if catEN == "" {
		for _, p := range categoryPresets {
			if strings.EqualFold(p.zh, tpl.Category) || strings.EqualFold(p.en, tpl.Category) {
				catEN = p.en
				break
			}
		}
	}
	tpl.CategoryEN = catEN
	tpl.BuiltIn = false
	tpl.UpdatedAt = time.Now().Unix()

	wl.mu.Lock()
	defer wl.mu.Unlock()
	wl.loadLocked(ctx)

	if editingID != "" {
		for i := range wl.custom {
			if wl.custom[i].ID == editingID {
				tpl.ID = editingID
				wl.custom[i] = tpl
				if err := wl.saveCustomLocked(ctx); err != nil {
					return WorkflowTemplate{}, false, err
				}
				return tpl, true, nil
			}
		}
	}

	if len(wl.custom) >= maxCustomTemplates {
		return WorkflowTemplate{}, false, fmt.Errorf("自定义工作流模板最多保存 %d 个", maxCustomTemplates)
	}
	tpl.ID = fmt.Sprintf("custom-%d", time.Now().UnixNano())
	wl.custom = append([]WorkflowTemplate{tpl}, wl.custom...)
	if err := wl.saveCustomLocked(ctx); err != nil {
		return WorkflowTemplate{}, false, err
	}
	return tpl, false, nil
}

func (wl *workflowLibrary) deleteCustom(ctx context.Context, id string) bool {
	wl.mu.Lock()
	defer wl.mu.Unlock()
	wl.loadLocked(ctx)
	idx := -1
	for i := range wl.custom {
		if wl.custom[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	wl.custom = append(wl.custom[:idx], wl.custom[idx+1:]...)
	delete(wl.prefs.Favorites, id)
	delete(wl.prefs.UseCount, id)
	if wl.ui.editingID == id {
		wl.ui.editingID = ""
		wl.ui.editorOpen = false
	}
	if wl.ui.previewID == id {
		wl.ui.previewID = ""
		wl.ui.previewVarValues = nil
	}
	if wl.ui.fillTemplateID == id {
		wl.ui.fillTemplateID = ""
	}
	_ = wl.saveCustomLocked(ctx)
	wl.savePrefsLocked(ctx)
	return true
}

func formString(vals map[string]any, key string) string {
	if vals == nil {
		return ""
	}
	v, ok := vals[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(x)
	}
}

func formBool(vals map[string]any, key string, fallback bool) bool {
	if vals == nil {
		return fallback
	}
	v, ok := vals[key]
	if !ok || v == nil {
		return fallback
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		if err == nil {
			return b
		}
	}
	return fallback
}

func formInt(vals map[string]any, key string, fallback int) int {
	if vals == nil {
		return fallback
	}
	v, ok := vals[key]
	if !ok || v == nil {
		return fallback
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
			return n
		}
	}
	return fallback
}

func parseDependsOn(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\t'
	})
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		id := strings.TrimSpace(p)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func syncEditorDraftFromForm(uiState *libraryUIState, vals map[string]any) {
	if vals == nil {
		return
	}
	if _, ok := vals["tpl_title"]; ok {
		uiState.draftTitle = formString(vals, "tpl_title")
	}
	if _, ok := vals["tpl_category"]; ok {
		uiState.draftCat = formString(vals, "tpl_category")
	}
	if _, ok := vals["tpl_desc"]; ok {
		uiState.draftDesc = formString(vals, "tpl_desc")
	}
	if _, ok := vals["tpl_parallel"]; ok {
		uiState.draftParallel = formString(vals, "tpl_parallel")
	}
	if _, ok := vals["tpl_tokens"]; ok {
		uiState.draftTokenBudg = formString(vals, "tpl_tokens")
	}
	if _, ok := vals["tpl_cost"]; ok {
		uiState.draftCostBudg = formString(vals, "tpl_cost")
	}
	for i := range uiState.draftNodes {
		prefix := fmt.Sprintf("node_%d_", i)
		if _, ok := vals[prefix+"id"]; ok {
			uiState.draftNodes[i].ID = formString(vals, prefix+"id")
		}
		if _, ok := vals[prefix+"title"]; ok {
			uiState.draftNodes[i].Title = formString(vals, prefix+"title")
		}
		if _, ok := vals[prefix+"provider"]; ok {
			uiState.draftNodes[i].Provider = formString(vals, prefix+"provider")
		}
		if _, ok := vals[prefix+"deps"]; ok {
			uiState.draftNodes[i].DependsOn = formString(vals, prefix+"deps")
		}
		if _, ok := vals[prefix+"ctx"]; ok {
			uiState.draftNodes[i].IncludeContext = formBool(vals, prefix+"ctx", uiState.draftNodes[i].IncludeContext)
		}
		if _, ok := vals[prefix+"retries"]; ok {
			uiState.draftNodes[i].Retries = formString(vals, prefix+"retries")
		}
		if _, ok := vals[prefix+"timeout"]; ok {
			uiState.draftNodes[i].TimeoutSeconds = formString(vals, prefix+"timeout")
		}
		if _, ok := vals[prefix+"prompt"]; ok {
			uiState.draftNodes[i].Prompt = formString(vals, prefix+"prompt")
		}
	}
}

func buildTemplateFromEditor(uiState libraryUIState) (WorkflowTemplate, error) {
	title := strings.TrimSpace(uiState.draftTitle)
	if title == "" {
		return WorkflowTemplate{}, fmt.Errorf("模板名称不能为空")
	}
	cat := strings.TrimSpace(uiState.draftCat)
	if cat == "" {
		cat = "自定义"
	}
	parallel := 2
	if p := strings.TrimSpace(uiState.draftParallel); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > maxParallelism {
			return WorkflowTemplate{}, fmt.Errorf("并行度必须为 1~%d 的整数", maxParallelism)
		}
		parallel = n
	}
	tokenBudget := 0
	if tb := strings.TrimSpace(uiState.draftTokenBudg); tb != "" {
		n, err := strconv.Atoi(tb)
		if err != nil || n < 0 {
			return WorkflowTemplate{}, fmt.Errorf("Token 预算必须为非负整数")
		}
		tokenBudget = n
	}
	costBudget := 0.0
	if cb := strings.TrimSpace(uiState.draftCostBudg); cb != "" {
		f, err := strconv.ParseFloat(strings.ReplaceAll(cb, ",", "."), 64)
		if err != nil || f < 0 {
			return WorkflowTemplate{}, fmt.Errorf("美元预算必须为非负数值")
		}
		costBudget = f
	}
	if len(uiState.draftNodes) == 0 {
		return WorkflowTemplate{}, fmt.Errorf("至少需要 1 个工作流节点")
	}
	nodes := make([]WorkflowNode, 0, len(uiState.draftNodes))
	for i, dn := range uiState.draftNodes {
		id := strings.TrimSpace(dn.ID)
		if id == "" {
			id = fmt.Sprintf("n%d", i+1)
		}
		prov := strings.TrimSpace(dn.Provider)
		if prov == "" {
			prov = "claude"
		}
		retries := 0
		if r := strings.TrimSpace(dn.Retries); r != "" {
			n, err := strconv.Atoi(r)
			if err != nil || n < 0 || n > maxRetries {
				return WorkflowTemplate{}, fmt.Errorf("节点 %q 重试次数必须在 0~%d 之间", id, maxRetries)
			}
			retries = n
		}
		timeout := 0
		if t := strings.TrimSpace(dn.TimeoutSeconds); t != "" {
			n, err := strconv.Atoi(t)
			if err != nil || n < 0 || n > maxTimeoutSeconds {
				return WorkflowTemplate{}, fmt.Errorf("节点 %q 超时秒数无效", id)
			}
			timeout = n
		}
		deps := parseDependsOn(dn.DependsOn)
		nodes = append(nodes, WorkflowNode{
			ID:             id,
			Title:          strings.TrimSpace(dn.Title),
			Provider:       prov,
			Prompt:         strings.TrimSpace(dn.Prompt),
			DependsOn:      deps,
			IncludeContext: len(deps) > 0 && dn.IncludeContext,
			Retries:        retries,
			TimeoutSeconds: timeout,
		})
	}
	spec := WorkflowSpec{
		Title:         title,
		Parallelism:   parallel,
		TokenBudget:   tokenBudget,
		CostBudgetUSD: costBudget,
		Nodes:         nodes,
	}
	if err := validateWorkflowSpec(spec); err != nil {
		return WorkflowTemplate{}, err
	}
	return WorkflowTemplate{
		Title:       title,
		Category:    cat,
		Description: strings.TrimSpace(uiState.draftDesc),
		Spec:        spec,
	}, nil
}

func parseImportedWorkflowJSON(raw string) (WorkflowSpec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return WorkflowSpec{}, fmt.Errorf("请先粘贴标准 workflow.Spec JSON 内容")
	}
	var spec WorkflowSpec
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return WorkflowSpec{}, fmt.Errorf("JSON 格式无效：%v", err)
	}
	if spec.Parallelism <= 0 {
		spec.Parallelism = 2
	}
	for i := range spec.Nodes {
		if strings.TrimSpace(spec.Nodes[i].Provider) == "" {
			spec.Nodes[i].Provider = "claude"
		}
	}
	if err := validateWorkflowSpec(spec); err != nil {
		return WorkflowSpec{}, err
	}
	return spec, nil
}

func editorNodesFromSpec(spec WorkflowSpec) []editorNodeDraft {
	out := make([]editorNodeDraft, 0, len(spec.Nodes))
	for _, n := range spec.Nodes {
		retries := "0"
		if n.Retries > 0 {
			retries = strconv.Itoa(n.Retries)
		}
		timeout := ""
		if n.TimeoutSeconds > 0 {
			timeout = strconv.Itoa(n.TimeoutSeconds)
		}
		out = append(out, editorNodeDraft{
			ID:             n.ID,
			Title:          n.Title,
			Provider:       n.Provider,
			DependsOn:      strings.Join(n.DependsOn, ", "),
			IncludeContext: n.IncludeContext,
			Retries:        retries,
			TimeoutSeconds: timeout,
			Prompt:         n.Prompt,
		})
	}
	return out
}

func isEmbeddedView(viewID string) bool {
	v := strings.ToLower(strings.TrimSpace(viewID))
	return strings.HasSuffix(v, ":embedded") || strings.Contains(v, "embedded")
}

func buildServer(in io.Reader, out io.Writer, kv kvBackend) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	if kv == nil {
		kv = srv.Host()
	}
	lib := &workflowLibrary{kv: kv}

	renderView := func(ctx context.Context, viewID string) sdui.UINode {
		templates, prefs, uiSnap := lib.snapshot(ctx)
		return renderLibraryPage(templates, prefs, uiSnap, isEmbeddedView(viewID))
	}

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			root := renderView(ctx, req.ViewID)
			return &sdui.UIResponse{Root: &root}, nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			action := strings.TrimSpace(ev.ActionID)
			renderCur := func(ctx context.Context) sdui.UINode {
				return renderView(ctx, ev.ViewID)
			}

			switch {
			case action == "search":
				q := formString(ev.FormValues, "search_query")
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.searchQuery = q
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "clear_search":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.searchQuery = ""
				lib.ui.searchRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "reset_filters":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.scope = "all"
				lib.ui.searchQuery = ""
				lib.ui.searchRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "set_view_mode":
				mode := formInt(ev.FormValues, "view_mode", viewModeCard)
				if mode != viewModeList {
					mode = viewModeCard
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.viewMode = mode
				lib.ui.viewRev++
				lib.savePrefsLocked(ctx)
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "scope:"):
				next := strings.TrimPrefix(action, "scope:")
				if next == "" {
					next = "all"
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.scope = next
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "fav:"):
				id := strings.TrimPrefix(action, "fav:")
				if _, ok := lib.findByID(ctx, id); !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				nowFav := lib.toggleFavorite(ctx, id)
				root := renderCur(ctx)
				toast := sdui.ToastBi("已取消收藏", "Removed from favorites", sdui.ToneNeutral)
				if nowFav {
					toast = sdui.ToastBi("已加入常用收藏并置顶", "Pinned to favorites", sdui.ToneSuccess)
				}
				return &sdui.UIResponse{Root: &root, Toast: toast}, nil

			case strings.HasPrefix(action, "preview:"):
				id := strings.TrimPrefix(action, "preview:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				vars := extractTemplateVariables(tpl)
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.previewID = tpl.ID
				lib.ui.editorOpen = false
				lib.ui.importOpen = false
				lib.ui.fillTemplateID = ""
				lib.ui.fillValues = nil
				if len(vars) > 0 {
					lib.ui.previewVarValues = make(map[string]string, len(vars))
					for _, v := range vars {
						lib.ui.previewVarValues[v.Key] = v.DefaultValue
					}
				} else {
					lib.ui.previewVarValues = nil
				}
				lib.ui.previewVarRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "close_preview":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.previewID = ""
				lib.ui.previewVarValues = nil
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "preview_load:"):
				id := strings.TrimPrefix(action, "preview_load:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				vars := extractTemplateVariables(tpl)
				var vals map[string]string
				if len(vars) > 0 {
					vals = make(map[string]string, len(vars))
					for _, v := range vars {
						if _, present := ev.FormValues["preview_var_"+v.Key]; present {
							vals[v.Key] = formString(ev.FormValues, "preview_var_"+v.Key)
						} else {
							vals[v.Key] = v.DefaultValue
						}
					}
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.previewID = ""
				lib.ui.previewVarValues = nil
				lib.ui.fillTemplateID = ""
				lib.ui.fillValues = nil
				lib.mu.Unlock()
				return loadTemplateResponse(ctx, lib, renderCur, tpl, vals)

			case strings.HasPrefix(action, "use:"):
				id := strings.TrimPrefix(action, "use:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				vars := extractTemplateVariables(tpl)
				if len(vars) > 0 {
					lib.mu.Lock()
					lib.loadLocked(ctx)
					lib.ui.previewID = ""
					lib.ui.previewVarValues = nil
					lib.ui.editorOpen = false
					lib.ui.importOpen = false
					lib.ui.fillTemplateID = tpl.ID
					lib.ui.fillValues = make(map[string]string, len(vars))
					for _, v := range vars {
						lib.ui.fillValues[v.Key] = v.DefaultValue
					}
					lib.ui.fillRev++
					lib.mu.Unlock()
					root := renderCur(ctx)
					return &sdui.UIResponse{Root: &root}, nil
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.previewID = ""
				lib.ui.previewVarValues = nil
				lib.mu.Unlock()
				return loadTemplateResponse(ctx, lib, renderCur, tpl, nil)

			case strings.HasPrefix(action, "use_direct:"):
				id := strings.TrimPrefix(action, "use_direct:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.previewID = ""
				lib.ui.previewVarValues = nil
				lib.ui.fillTemplateID = ""
				lib.ui.fillValues = nil
				lib.mu.Unlock()
				return loadTemplateResponse(ctx, lib, renderCur, tpl, nil)

			case action == "apply_fill":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				targetID := lib.ui.fillTemplateID
				lib.mu.Unlock()
				tpl, ok := lib.findByID(ctx, targetID)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到待填充的工作流模板", "Template not found", sdui.ToneWarning)}, nil
				}
				vars := extractTemplateVariables(tpl)
				vals := make(map[string]string, len(vars))
				for _, v := range vars {
					vals[v.Key] = formString(ev.FormValues, "var_"+v.Key)
				}
				lib.mu.Lock()
				lib.ui.previewID = ""
				lib.ui.previewVarValues = nil
				lib.ui.fillTemplateID = ""
				lib.ui.fillValues = nil
				lib.mu.Unlock()
				return loadTemplateResponse(ctx, lib, renderCur, tpl, vals)

			case action == "cancel_fill":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.fillTemplateID = ""
				lib.ui.fillValues = nil
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "copy_json:"):
				id := strings.TrimPrefix(action, "copy_json:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				rawJSON, err := marshalSpecJSON(tpl.Spec)
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				root := renderCur(ctx)
				titleEN := tpl.TitleEN
				if titleEN == "" {
					titleEN = tpl.Title
				}
				return &sdui.UIResponse{
					Root:     &root,
					CopyText: rawJSON,
					Toast:    sdui.ToastBi("已复制工作流 JSON："+tpl.Title, "Copied workflow JSON: "+titleEN, sdui.ToneSuccess),
				}, nil

			case action == "toggle_import":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.importOpen = !lib.ui.importOpen
				if lib.ui.importOpen {
					lib.ui.previewID = ""
					lib.ui.previewVarValues = nil
					lib.ui.editorOpen = false
					lib.ui.fillTemplateID = ""
					if lib.ui.importCat == "" {
						lib.ui.importCat = "评审"
					}
					lib.ui.importRev++
				}
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "cancel_import":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.importOpen = false
				lib.ui.importJSON = ""
				lib.ui.importRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "import_save" || action == "import_load":
				rawJSON := formString(ev.FormValues, "import_json")
				cat := strings.TrimSpace(formString(ev.FormValues, "import_category"))
				if cat == "" {
					cat = "自定义"
				}
				spec, err := parseImportedWorkflowJSON(rawJSON)
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				if action == "import_load" {
					outJSON, err := marshalSpecJSON(spec)
					if err != nil {
						return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
					}
					lib.mu.Lock()
					lib.loadLocked(ctx)
					lib.ui.importOpen = false
					lib.ui.importJSON = ""
					lib.ui.importRev++
					lib.mu.Unlock()
					root := renderCur(ctx)
					return &sdui.UIResponse{
						Root:                  &root,
						LoadWorkflowDraftJSON: outJSON,
						Toast:                 sdui.ToastBi("已校验并载入工作流草稿："+spec.Title, "Loaded workflow draft: "+spec.Title, sdui.ToneSuccess),
					}, nil
				}
				title := strings.TrimSpace(spec.Title)
				if title == "" {
					title = "导入的工作流模板"
					spec.Title = title
				}
				saved, _, err := lib.saveCustom(ctx, "", WorkflowTemplate{
					Title:       title,
					Category:    cat,
					Description: fmt.Sprintf("通过 JSON 导入的 %d 节点编排模板", len(spec.Nodes)),
					Spec:        spec,
				})
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.importOpen = false
				lib.ui.importJSON = ""
				lib.ui.importRev++
				lib.ui.previewID = saved.ID
				savedVars := extractTemplateVariables(saved)
				if len(savedVars) > 0 {
					lib.ui.previewVarValues = make(map[string]string, len(savedVars))
					for _, v := range savedVars {
						lib.ui.previewVarValues[v.Key] = v.DefaultValue
					}
				} else {
					lib.ui.previewVarValues = nil
				}
				lib.ui.previewVarRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{
					Root:  &root,
					Toast: sdui.ToastBi("已导入并保存工作流模板："+saved.Title, "Imported workflow template: "+saved.Title, sdui.ToneSuccess),
				}, nil

			case action == "toggle_editor":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				if lib.ui.editorOpen && lib.ui.editingID == "" {
					lib.ui.editorOpen = false
				} else {
					lib.ui.previewID = ""
					lib.ui.previewVarValues = nil
					lib.ui.editorOpen = true
					lib.ui.importOpen = false
					lib.ui.fillTemplateID = ""
					lib.ui.editingID = ""
					lib.ui.draftTitle = ""
					lib.ui.draftCat = "评审"
					lib.ui.draftDesc = ""
					lib.ui.draftParallel = "2"
					lib.ui.draftTokenBudg = "32000"
					lib.ui.draftCostBudg = "2.5"
					lib.ui.draftNodes = defaultEditorNodes()
					lib.ui.formRev++
				}
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "cancel_editor":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.editorOpen = false
				lib.ui.editingID = ""
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "edit:") || strings.HasPrefix(action, "fork:"):
				isFork := strings.HasPrefix(action, "fork:")
				id := strings.TrimPrefix(strings.TrimPrefix(action, "edit:"), "fork:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该工作流模板", "Workflow template not found", sdui.ToneWarning)}, nil
				}
				lib.mu.Lock()
				lib.loadLocked(ctx)
				lib.ui.editorOpen = true
				lib.ui.importOpen = false
				lib.ui.previewID = ""
				lib.ui.previewVarValues = nil
				lib.ui.fillTemplateID = ""
				if isFork || tpl.BuiltIn {
					lib.ui.editingID = ""
					lib.ui.draftTitle = tpl.Title + "（副本）"
				} else {
					lib.ui.editingID = tpl.ID
					lib.ui.draftTitle = tpl.Title
				}
				lib.ui.draftCat = tpl.Category
				lib.ui.draftDesc = tpl.Description
				p := tpl.Spec.Parallelism
				if p <= 0 {
					p = 2
				}
				lib.ui.draftParallel = strconv.Itoa(p)
				if tpl.Spec.TokenBudget > 0 {
					lib.ui.draftTokenBudg = strconv.Itoa(tpl.Spec.TokenBudget)
				} else {
					lib.ui.draftTokenBudg = ""
				}
				if tpl.Spec.CostBudgetUSD > 0 {
					lib.ui.draftCostBudg = strconv.FormatFloat(tpl.Spec.CostBudgetUSD, 'f', -1, 64)
				} else {
					lib.ui.draftCostBudg = ""
				}
				lib.ui.draftNodes = editorNodesFromSpec(tpl.Spec)
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "editor_add_node":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				syncEditorDraftFromForm(&lib.ui, ev.FormValues)
				if len(lib.ui.draftNodes) >= maxWorkflowNodes {
					lib.mu.Unlock()
					return &sdui.UIResponse{Toast: sdui.ToastBi("已达最大节点数量上限（32）", "Maximum 32 workflow nodes reached", sdui.ToneWarning)}, nil
				}
				nextIdx := len(lib.ui.draftNodes) + 1
				nextID := fmt.Sprintf("step%d", nextIdx)
				for slices.ContainsFunc(lib.ui.draftNodes, func(n editorNodeDraft) bool { return n.ID == nextID }) {
					nextIdx++
					nextID = fmt.Sprintf("step%d", nextIdx)
				}
				lib.ui.draftNodes = append(lib.ui.draftNodes, editorNodeDraft{
					ID:             nextID,
					Title:          fmt.Sprintf("步骤 %d", len(lib.ui.draftNodes)+1),
					Provider:       "claude",
					Retries:        "0",
					TimeoutSeconds: "240",
					Prompt:         "",
				})
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "editor_remove_node:"):
				idxStr := strings.TrimPrefix(action, "editor_remove_node:")
				idx, err := strconv.Atoi(idxStr)
				lib.mu.Lock()
				lib.loadLocked(ctx)
				syncEditorDraftFromForm(&lib.ui, ev.FormValues)
				if err != nil || idx < 0 || idx >= len(lib.ui.draftNodes) {
					lib.mu.Unlock()
					return &sdui.UIResponse{}, nil
				}
				if len(lib.ui.draftNodes) <= 1 {
					lib.mu.Unlock()
					return &sdui.UIResponse{Toast: sdui.ToastBi("至少保留 1 个任务节点", "At least one node is required", sdui.ToneWarning)}, nil
				}
				lib.ui.draftNodes = append(lib.ui.draftNodes[:idx], lib.ui.draftNodes[idx+1:]...)
				lib.ui.formRev++
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case strings.HasPrefix(action, "editor_toggle_ctx:"):
				idxStr := strings.TrimPrefix(action, "editor_toggle_ctx:")
				idx, err := strconv.Atoi(idxStr)
				lib.mu.Lock()
				lib.loadLocked(ctx)
				syncEditorDraftFromForm(&lib.ui, ev.FormValues)
				if err == nil && idx >= 0 && idx < len(lib.ui.draftNodes) {
					lib.ui.draftNodes[idx].IncludeContext = formBool(ev.FormValues, fmt.Sprintf("node_%d_ctx", idx), !lib.ui.draftNodes[idx].IncludeContext)
				}
				lib.mu.Unlock()
				root := renderCur(ctx)
				return &sdui.UIResponse{Root: &root}, nil

			case action == "save_template":
				lib.mu.Lock()
				lib.loadLocked(ctx)
				syncEditorDraftFromForm(&lib.ui, ev.FormValues)
				draftCopy := lib.ui
				draftCopy.draftNodes = slices.Clone(lib.ui.draftNodes)
				editingID := lib.ui.editingID
				lib.mu.Unlock()

				built, err := buildTemplateFromEditor(draftCopy)
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				saved, updated, err := lib.saveCustom(ctx, editingID, built)
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				lib.mu.Lock()
				lib.ui.editorOpen = false
				lib.ui.editingID = ""
				lib.ui.previewID = saved.ID
				savedVars := extractTemplateVariables(saved)
				if len(savedVars) > 0 {
					lib.ui.previewVarValues = make(map[string]string, len(savedVars))
					for _, v := range savedVars {
						lib.ui.previewVarValues[v.Key] = v.DefaultValue
					}
				} else {
					lib.ui.previewVarValues = nil
				}
				lib.ui.previewVarRev++
				lib.ui.formRev++
				lib.mu.Unlock()

				root := renderCur(ctx)
				toast := sdui.ToastBi("已保存自定义工作流模板："+saved.Title, "Saved workflow template: "+saved.Title, sdui.ToneSuccess)
				if updated {
					toast = sdui.ToastBi("已更新工作流模板："+saved.Title, "Updated workflow template: "+saved.Title, sdui.ToneSuccess)
				}
				return &sdui.UIResponse{Root: &root, Toast: toast}, nil

			case strings.HasPrefix(action, "delete:"):
				id := strings.TrimPrefix(action, "delete:")
				if !lib.deleteCustom(ctx, id) {
					return &sdui.UIResponse{Toast: sdui.ToastBi("未找到该自定义模板", "Custom template not found", sdui.ToneWarning)}, nil
				}
				root := renderCur(ctx)
				return &sdui.UIResponse{
					Root:  &root,
					Toast: sdui.ToastBi("已删除自定义工作流模板", "Deleted custom workflow template", sdui.ToneNeutral),
				}, nil

			default:
				return &sdui.UIResponse{}, nil
			}
		})

	return srv
}

func loadTemplateResponse(
	ctx context.Context,
	lib *workflowLibrary,
	renderView func(context.Context) sdui.UINode,
	tpl WorkflowTemplate,
	varValues map[string]string,
) (*sdui.UIResponse, error) {
	spec := renderSpecWithVariables(tpl, varValues, true)
	if err := validateWorkflowSpec(spec); err != nil {
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
	}
	rawJSON, err := marshalSpecJSON(spec)
	if err != nil {
		return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
	}
	lib.recordUse(ctx, tpl.ID)
	root := renderView(ctx)
	titleEN := tpl.TitleEN
	if titleEN == "" {
		titleEN = tpl.Title
	}
	return &sdui.UIResponse{
		Root:                  &root,
		LoadWorkflowDraftJSON: rawJSON,
		Toast:                 sdui.ToastBi("已载入「"+tpl.Title+"」到任务编排草稿", "Loaded "+titleEN+" into Workflow draft", sdui.ToneSuccess),
	}, nil
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	_ = srv.Serve(context.Background())
}
