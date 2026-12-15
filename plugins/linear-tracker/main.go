package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type trackerPlugin struct {
	mu            sync.RWMutex
	kv            kvBackend
	client        *http.Client
	endpoints     apiEndpoints
	sources       map[sourceKind]sourceConfig
	remoteRecords map[sourceKind][]trackerRecord
	localRecords  []trackerRecord
	localSeq      int
	hideDemos     bool
	features      featureConfig
	ui            uiState
}

func newTrackerPlugin() *trackerPlugin {
	return &trackerPlugin{
		client:        &http.Client{Timeout: 10 * time.Second},
		endpoints:     defaultAPIEndpoints(),
		sources:       map[sourceKind]sourceConfig{sourceLocal: {Enabled: true, Target: "LOCAL"}},
		remoteRecords: map[sourceKind][]trackerRecord{},
		features:      defaultFeatureConfig(),
		ui: uiState{
			SelectedSource:  sourceGitHub,
			ListFilter:      "all",
			InspectorFilter: "all",
			CreatePrioIdx:   1, // Medium
		},
	}
}

func (tp *trackerPlugin) recordToMention(rec trackerRecord) sidecar.MentionItem {
	tok := rec.Kind + ":" + rec.ID
	var md strings.Builder
	fmt.Fprintf(&md, "### [%s] %s\n- Source: %s | Status: %s | Priority: %s",
		rec.ID, rec.Title, sourceLabelZH(rec.Source, rec.IsDemo), rec.Status, rec.Priority)
	if strings.TrimSpace(rec.Assignee) != "" {
		fmt.Fprintf(&md, " | Assignee: %s", rec.Assignee)
	}
	if strings.TrimSpace(rec.URL) != "" {
		fmt.Fprintf(&md, "\n- URL: %s", rec.URL)
	}
	if strings.TrimSpace(rec.Description) != "" {
		fmt.Fprintf(&md, "\n\n%s", rec.Description)
	}
	sub := rec.Priority
	if strings.TrimSpace(rec.Assignee) != "" {
		sub = fmt.Sprintf("%s · %s", rec.Priority, rec.Assignee)
	}
	return sidecar.MentionItem{
		ID:              rec.ID,
		Prefix:          rec.Kind,
		Token:           tok,
		Label:           rec.Title,
		Subtitle:        sub,
		Badge:           rec.Status,
		ContextMarkdown: md.String(),
	}
}

func (tp *trackerPlugin) formatInsertPrompt(rec trackerRecord, style string) string {
	ref := fmt.Sprintf("@%s:%s", rec.Kind, rec.ID)
	switch style {
	case "concise":
		return fmt.Sprintf("请处理 %s（%s）", ref, rec.Title)
	case "checklist":
		desc := strings.TrimSpace(rec.Description)
		if desc != "" {
			return fmt.Sprintf("Work on %s (%s): %s\n\n请先定位相关代码并列出修改方案与验证测试清单。", ref, rec.Title, desc)
		}
		return fmt.Sprintf("Work on %s (%s)\n\n请先定位相关代码并列出修改方案与验证测试清单。", ref, rec.Title)
	default:
		if strings.TrimSpace(rec.Description) != "" {
			return fmt.Sprintf("Work on %s (%s): %s", ref, rec.Title, rec.Description)
		}
		return fmt.Sprintf("Work on %s (%s)", ref, rec.Title)
	}
}

func (tp *trackerPlugin) searchMentions(_ context.Context, req sidecar.MentionSearchRequest) ([]sidecar.MentionItem, error) {
	tp.mu.RLock()
	recs := tp.allRecordsLocked()
	feat := tp.features
	tp.mu.RUnlock()

	pref := strings.ToLower(strings.TrimSpace(req.Prefix))
	if pref == "issue" && !feat.EnableIssueMention {
		return nil, nil
	}
	if pref == "pr" && !feat.EnablePRMention {
		return nil, nil
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	limit := req.Limit
	if limit <= 0 {
		limit = 8
	}

	var out []sidecar.MentionItem
	for _, rec := range recs {
		if rec.Kind == "issue" && !feat.EnableIssueMention {
			continue
		}
		if rec.Kind == "pr" && !feat.EnablePRMention {
			continue
		}
		if pref != "" && rec.Kind != pref {
			continue
		}
		if q != "" {
			hay := strings.ToLower(rec.ID + " " + rec.Title + " " + rec.Description + " " + rec.Status + " " + rec.Assignee)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, tp.recordToMention(rec))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (tp *trackerPlugin) resolveMention(_ context.Context, req sidecar.MentionResolveRequest) (*sidecar.MentionResolveResponse, error) {
	tp.mu.RLock()
	recs := tp.allRecordsLocked()
	tp.mu.RUnlock()

	for _, rec := range recs {
		if strings.EqualFold(rec.ID, req.ID) || strings.EqualFold(rec.Kind+":"+rec.ID, req.Token) {
			it := tp.recordToMention(rec)
			return &sidecar.MentionResolveResponse{
				Item:            it,
				ContextMarkdown: it.ContextMarkdown,
			}, nil
		}
	}
	return &sidecar.MentionResolveResponse{}, nil
}

func (tp *trackerPlugin) handleUIEvent(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	action := strings.TrimSpace(ev.ActionID)
	isInspector := strings.HasPrefix(ev.ViewID, "inspector:")
	reRender := func(toast *sdui.ToastMessage) *sdui.UIResponse {
		req := sdui.ViewRequest{ViewID: ev.ViewID, Kind: "settings"}
		if isInspector {
			req.Kind = "inspector"
		}
		resp := tp.renderView(req)
		resp.Toast = toast
		return resp
	}

	switch {
	case strings.HasPrefix(action, "insert_issue:"):
		id := strings.TrimPrefix(action, "insert_issue:")
		tp.mu.RLock()
		recs := tp.allRecordsLocked()
		style := tp.features.PromptStyle
		tp.mu.RUnlock()
		for _, rec := range recs {
			if rec.ID == id {
				return &sdui.UIResponse{
					InsertPrompt: tp.formatInsertPrompt(rec, style),
					Toast:        sdui.ToastBi(fmt.Sprintf("已将 %s 插入输入框", rec.ID), fmt.Sprintf("Inserted %s into composer", rec.ID), sdui.ToneSuccess),
				}, nil
			}
		}
		return &sdui.UIResponse{}, nil

	case action == "switch_tab":
		tab := formInt(ev.FormValues, "tr_active_tab", 0)
		if tab < 0 || tab > 3 {
			tab = 0
		}
		tp.mu.Lock()
		tp.ui.ActiveTab = tab
		tp.mu.Unlock()
		return reRender(nil), nil

	case action == "dismiss_notice":
		tp.mu.Lock()
		tp.ui.LastNotice = ""
		tp.mu.Unlock()
		return reRender(nil), nil

	case strings.HasPrefix(action, "select_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "select_source:"))
		if isValidSource(kind) {
			tp.mu.Lock()
			tp.ui.SelectedSource = kind
			tp.ui.EditingSource = ""
			tp.mu.Unlock()
		}
		return reRender(nil), nil

	case strings.HasPrefix(action, "edit_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "edit_source:"))
		if isValidSource(kind) {
			tp.mu.Lock()
			tp.ui.SelectedSource = kind
			tp.ui.EditingSource = kind
			tp.mu.Unlock()
		}
		return reRender(nil), nil

	case action == "cancel_edit":
		tp.mu.Lock()
		tp.ui.EditingSource = ""
		tp.mu.Unlock()
		return reRender(nil), nil

	case strings.HasPrefix(action, "toggle_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "toggle_source:"))
		if isValidSource(kind) && kind != sourceLocal {
			tp.mu.Lock()
			cfg := tp.sources[kind]
			cfg.Enabled = !cfg.Enabled
			tp.sources[kind] = cfg
			enabled := cfg.Enabled
			tp.mu.Unlock()
			tp.savePersisted(ctx)
			msgZH := "已暂停该数据源"
			if enabled {
				msgZH = "已启用该数据源"
			}
			return reRender(sdui.ToastBi(msgZH, "Source status updated", sdui.ToneSuccess)), nil
		}
		return reRender(nil), nil

	case strings.HasPrefix(action, "remove_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "remove_source:"))
		if isValidSource(kind) && kind != sourceLocal {
			tp.mu.Lock()
			delete(tp.sources, kind)
			delete(tp.remoteRecords, kind)
			tp.ui.EditingSource = kind
			tp.ui.LastNotice = fmt.Sprintf("已移除 %s 配置与缓存条目", sourceMetaByID(kind).NameZH)
			tp.ui.LastNoticeTone = sdui.ToneNeutral
			tp.mu.Unlock()
			tp.savePersisted(ctx)
			return reRender(sdui.ToastBi("已移除数据源配置", "Source removed", sdui.ToneNeutral)), nil
		}
		return reRender(nil), nil

	case strings.HasPrefix(action, "save_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "save_source:"))
		if kind == sourceLocal {
			prefix := strings.ToUpper(strings.TrimSpace(formStr(ev.FormValues, "tr_target_local")))
			if prefix == "" {
				prefix = "LOCAL"
			}
			tp.mu.Lock()
			cfg := tp.sources[sourceLocal]
			cfg.Enabled = true
			cfg.Target = prefix
			tp.sources[sourceLocal] = cfg
			tp.mu.Unlock()
			tp.savePersisted(ctx)
			return reRender(sdui.ToastBi("已保存本地工单前缀："+prefix, "Saved local prefix: "+prefix, sdui.ToneSuccess)), nil
		}
		return reRender(nil), nil

	case strings.HasPrefix(action, "test_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "test_source:"))
		if !isValidSource(kind) {
			return reRender(nil), nil
		}
		cfg := tp.mergeSourceForm(kind, ev.FormValues)
		info, err := tp.testConnection(ctx, kind, cfg)
		tp.mu.Lock()
		if err != nil {
			tp.ui.LastNotice = fmt.Sprintf("%s 连接测试失败：%s", sourceMetaByID(kind).NameZH, err.Error())
			tp.ui.LastNoticeTone = sdui.ToneDanger
			tp.mu.Unlock()
			return reRender(sdui.ToastBi("连接测试失败", "Connection test failed", sdui.ToneDanger)), nil
		}
		if cur, ok := tp.sources[kind]; ok && cur.isConfigured(kind) {
			cur.AccountInfo = info
			tp.sources[kind] = cur
		}
		tp.ui.LastNotice = fmt.Sprintf("%s 连接正常：%s", sourceMetaByID(kind).NameZH, info)
		tp.ui.LastNoticeTone = sdui.ToneSuccess
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		return reRender(sdui.ToastBi("连接测试成功："+info, "Connected: "+info, sdui.ToneSuccess)), nil

	case strings.HasPrefix(action, "save_and_sync:"):
		kind := sourceKind(strings.TrimPrefix(action, "save_and_sync:"))
		if !isValidSource(kind) || kind == sourceLocal {
			return reRender(nil), nil
		}
		cfg := tp.mergeSourceForm(kind, ev.FormValues)
		if !cfg.isConfigured(kind) {
			errMsg := "请先填写必填配置项"
			if kind == sourceLinear {
				errMsg = "请先填写 Linear API Key"
			} else {
				errMsg = "请先填写仓库 / 项目路径"
			}
			tp.mu.Lock()
			tp.ui.LastNotice = errMsg
			tp.ui.LastNoticeTone = sdui.ToneWarning
			tp.mu.Unlock()
			return reRender(sdui.ToastBi(errMsg, "Missing required fields", sdui.ToneWarning)), nil
		}
		recs, summary, err := tp.syncSource(ctx, kind, cfg)
		cfg.LastSyncAt = time.Now().UTC()
		if err != nil {
			cfg.LastStatus = "error"
			cfg.LastError = err.Error()
			tp.mu.Lock()
			tp.sources[kind] = cfg
			tp.ui.LastNotice = fmt.Sprintf("%s 同步失败：%s", sourceMetaByID(kind).NameZH, err.Error())
			tp.ui.LastNoticeTone = sdui.ToneDanger
			tp.mu.Unlock()
			tp.savePersisted(ctx)
			return reRender(sdui.ToastBi("配置已保存，但同步失败", "Saved, sync failed", sdui.ToneDanger)), nil
		}
		cfg.LastStatus = "ok"
		cfg.LastError = ""
		cfg.LastCount = len(recs)
		tp.mu.Lock()
		tp.sources[kind] = cfg
		tp.remoteRecords[kind] = recs
		tp.ui.EditingSource = ""
		tp.ui.LastNotice = summary
		tp.ui.LastNoticeTone = sdui.ToneSuccess
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		return reRender(sdui.ToastBi(summary, summary, sdui.ToneSuccess)), nil

	case strings.HasPrefix(action, "sync_source:"):
		kind := sourceKind(strings.TrimPrefix(action, "sync_source:"))
		if !isValidSource(kind) || kind == sourceLocal {
			return reRender(nil), nil
		}
		tp.mu.RLock()
		cfg := tp.sources[kind]
		tp.mu.RUnlock()
		recs, summary, err := tp.syncSource(ctx, kind, cfg)
		cfg.LastSyncAt = time.Now().UTC()
		if err != nil {
			cfg.LastStatus = "error"
			cfg.LastError = err.Error()
			tp.mu.Lock()
			tp.sources[kind] = cfg
			tp.ui.LastNotice = fmt.Sprintf("%s 同步失败：%s", sourceMetaByID(kind).NameZH, err.Error())
			tp.ui.LastNoticeTone = sdui.ToneDanger
			tp.mu.Unlock()
			tp.savePersisted(ctx)
			return reRender(sdui.ToastBi("同步失败："+err.Error(), "Sync failed", sdui.ToneDanger)), nil
		}
		cfg.LastStatus = "ok"
		cfg.LastError = ""
		cfg.LastCount = len(recs)
		tp.mu.Lock()
		tp.sources[kind] = cfg
		tp.remoteRecords[kind] = recs
		tp.ui.LastNotice = summary
		tp.ui.LastNoticeTone = sdui.ToneSuccess
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		return reRender(sdui.ToastBi(summary, summary, sdui.ToneSuccess)), nil

	case action == "sync_all":
		summary, err := tp.syncAllEnabled(ctx)
		if err != nil {
			return reRender(sdui.ToastBi(err.Error(), err.Error(), sdui.ToneWarning)), nil
		}
		return reRender(sdui.ToastBi(summary, summary, sdui.ToneSuccess)), nil

	case action == "open_create_local":
		tp.mu.Lock()
		tp.ui.ActiveTab = 1
		tp.ui.ShowCreateForm = true
		tp.mu.Unlock()
		return reRender(nil), nil

	case action == "toggle_create_form":
		tp.mu.Lock()
		tp.ui.ShowCreateForm = !tp.ui.ShowCreateForm
		tp.mu.Unlock()
		return reRender(nil), nil

	case action == "set_create_kind":
		idx := formInt(ev.FormValues, "tr_new_kind", 0)
		tp.mu.Lock()
		tp.ui.CreateKindIdx = idx
		tp.mu.Unlock()
		return reRender(nil), nil

	case action == "set_create_prio":
		idx := formInt(ev.FormValues, "tr_new_prio", 1)
		tp.mu.Lock()
		tp.ui.CreatePrioIdx = idx
		tp.mu.Unlock()
		return reRender(nil), nil

	case action == "create_local_ticket":
		title := strings.TrimSpace(formStr(ev.FormValues, "tr_new_title"))
		if title == "" {
			return reRender(sdui.ToastBi("请填写工单标题", "Title is required", sdui.ToneWarning)), nil
		}
		customID := strings.TrimSpace(formStr(ev.FormValues, "tr_new_id"))
		desc := strings.TrimSpace(formStr(ev.FormValues, "tr_new_desc"))
		tp.mu.RLock()
		kindIdx := tp.ui.CreateKindIdx
		prioIdx := tp.ui.CreatePrioIdx
		tp.mu.RUnlock()
		if _, ok := ev.FormValues["tr_new_kind"]; ok {
			kindIdx = formInt(ev.FormValues, "tr_new_kind", kindIdx)
		}
		if _, ok := ev.FormValues["tr_new_prio"]; ok {
			prioIdx = formInt(ev.FormValues, "tr_new_prio", prioIdx)
		}
		kind := "issue"
		if kindIdx == 1 {
			kind = "pr"
		}
		prios := []string{"High", "Medium", "Low"}
		prio := "Medium"
		if prioIdx >= 0 && prioIdx < len(prios) {
			prio = prios[prioIdx]
		}
		rec := tp.addLocalRecord(kind, customID, title, prio, desc)
		tp.mu.Lock()
		tp.ui.ShowCreateForm = false
		tp.ui.LastNotice = fmt.Sprintf("已创建本地条目 %s，现在可在对话中输入 @%s:%s 引用", rec.ID, rec.Kind, rec.ID)
		tp.ui.LastNoticeTone = sdui.ToneSuccess
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		return reRender(sdui.ToastBi("已创建 "+rec.ID, "Created "+rec.ID, sdui.ToneSuccess)), nil

	case strings.HasPrefix(action, "list_filter:"):
		f := strings.TrimPrefix(action, "list_filter:")
		tp.mu.Lock()
		tp.ui.ListFilter = f
		tp.mu.Unlock()
		return reRender(nil), nil

	case strings.HasPrefix(action, "insp_filter:"):
		f := strings.TrimPrefix(action, "insp_filter:")
		tp.mu.Lock()
		tp.ui.InspectorFilter = f
		tp.mu.Unlock()
		return reRender(nil), nil

	case action == "apply_search":
		q := strings.TrimSpace(formStr(ev.FormValues, "tr_search_query"))
		tp.mu.Lock()
		tp.ui.SearchQuery = q
		tp.mu.Unlock()
		return reRender(nil), nil

	case strings.HasPrefix(action, "copy_mention:"):
		tok := "@" + strings.TrimPrefix(action, "copy_mention:")
		return &sdui.UIResponse{
			CopyText: tok,
			Toast:    sdui.ToastBi("已复制引用标签 "+tok, "Copied "+tok, sdui.ToneSuccess),
		}, nil

	case strings.HasPrefix(action, "cycle_status:"):
		id := strings.TrimPrefix(action, "cycle_status:")
		if rec, ok := tp.cycleRecordStatus(id); ok {
			tp.savePersisted(ctx)
			return reRender(sdui.ToastBi(fmt.Sprintf("%s 状态已更新为 %s", rec.ID, rec.Status), fmt.Sprintf("%s → %s", rec.ID, rec.Status), sdui.ToneSuccess)), nil
		}
		return reRender(nil), nil

	case strings.HasPrefix(action, "delete_local:"):
		id := strings.TrimPrefix(action, "delete_local:")
		if tp.deleteLocalRecord(id) {
			tp.savePersisted(ctx)
			return reRender(sdui.ToastBi("已删除本地工单 "+id, "Deleted "+id, sdui.ToneNeutral)), nil
		}
		return reRender(nil), nil

	case action == "toggle_demos":
		tp.mu.Lock()
		tp.hideDemos = !tp.hideDemos
		hidden := tp.hideDemos
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		if hidden {
			return reRender(sdui.ToastBi("已隐藏内置示例工单", "Sample tickets hidden", sdui.ToneNeutral)), nil
		}
		return reRender(sdui.ToastBi("已恢复内置示例工单", "Sample tickets restored", sdui.ToneSuccess)), nil

	case action == "save_features":
		styles := []string{"detailed", "concise", "checklist"}
		styleIdx := formInt(ev.FormValues, "tr_prompt_style", 0)
		style := "detailed"
		if styleIdx >= 0 && styleIdx < len(styles) {
			style = styles[styleIdx]
		}
		tp.mu.Lock()
		tp.features = featureConfig{
			EnableIssueMention: formBool(ev.FormValues, "tr_feat_issue", tp.features.EnableIssueMention),
			EnablePRMention:    formBool(ev.FormValues, "tr_feat_pr", tp.features.EnablePRMention),
			PromptStyle:        style,
			RenderTestReports:  formBool(ev.FormValues, "tr_feat_tests", tp.features.RenderTestReports),
			RenderSQLTables:    formBool(ev.FormValues, "tr_feat_sql", tp.features.RenderSQLTables),
			RenderJSONTables:   formBool(ev.FormValues, "tr_feat_json", tp.features.RenderJSONTables),
		}
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		return reRender(sdui.ToastBi("已保存增强能力设置", "Feature settings saved", sdui.ToneSuccess)), nil

	case action == "reset_features":
		tp.mu.Lock()
		tp.features = defaultFeatureConfig()
		tp.mu.Unlock()
		tp.savePersisted(ctx)
		return reRender(sdui.ToastBi("已恢复默认增强能力配置", "Reset feature defaults", sdui.ToneNeutral)), nil
	}

	return &sdui.UIResponse{}, nil
}

func (tp *trackerPlugin) mergeSourceForm(kind sourceKind, vals map[string]any) sourceConfig {
	tp.mu.RLock()
	cfg := tp.sources[kind]
	tp.mu.RUnlock()

	suf := string(kind)
	if _, ok := vals["tr_target_"+suf]; ok {
		cfg.Target = strings.TrimSpace(formStr(vals, "tr_target_"+suf))
	}
	if tok := strings.TrimSpace(formStr(vals, "tr_token_"+suf)); tok != "" {
		cfg.APIToken = tok
	}
	if rawLim := strings.TrimSpace(formStr(vals, "tr_limit_"+suf)); rawLim != "" {
		if n, err := strconv.Atoi(rawLim); err == nil && n > 0 {
			cfg.Limit = n
		}
	}
	if _, ok := vals["tr_closed_"+suf]; ok {
		cfg.IncludeClosed = formBool(vals, "tr_closed_"+suf, cfg.IncludeClosed)
	}
	if _, ok := vals["tr_en_"+suf]; ok {
		cfg.Enabled = formBool(vals, "tr_en_"+suf, true)
	} else if !cfg.isConfigured(kind) {
		cfg.Enabled = true
	}
	return cfg
}

func (tp *trackerPlugin) syncAllEnabled(ctx context.Context) (string, error) {
	tp.mu.RLock()
	var targets []sourceKind
	cfgs := map[sourceKind]sourceConfig{}
	for _, k := range []sourceKind{sourceLinear, sourceGitHub, sourceGitLab} {
		if c := tp.sources[k]; c.Enabled && c.isConfigured(k) {
			targets = append(targets, k)
			cfgs[k] = c
		}
	}
	tp.mu.RUnlock()

	if len(targets) == 0 {
		return "", fmt.Errorf("暂无已启用的远端数据源，请先配置 Linear / GitHub / GitLab")
	}
	total := 0
	var errs []string
	for _, k := range targets {
		cfg := cfgs[k]
		recs, _, err := tp.syncSource(ctx, k, cfg)
		cfg.LastSyncAt = time.Now().UTC()
		if err != nil {
			cfg.LastStatus = "error"
			cfg.LastError = err.Error()
			errs = append(errs, sourceMetaByID(k).NameZH+": "+err.Error())
		} else {
			cfg.LastStatus = "ok"
			cfg.LastError = ""
			cfg.LastCount = len(recs)
			total += len(recs)
			tp.mu.Lock()
			tp.remoteRecords[k] = recs
			tp.mu.Unlock()
		}
		tp.mu.Lock()
		tp.sources[k] = cfg
		tp.mu.Unlock()
	}
	tp.savePersisted(ctx)
	if len(errs) > 0 {
		msg := fmt.Sprintf("同步完成 %d 条，部分失败：%s", total, strings.Join(errs, "；"))
		tp.mu.Lock()
		tp.ui.LastNotice = msg
		tp.ui.LastNoticeTone = sdui.ToneWarning
		tp.mu.Unlock()
		return "", fmt.Errorf("%s", msg)
	}
	summary := fmt.Sprintf("已从 %d 个平台同步 %d 条工单与 PR", len(targets), total)
	tp.mu.Lock()
	tp.ui.LastNotice = summary
	tp.ui.LastNoticeTone = sdui.ToneSuccess
	tp.mu.Unlock()
	return summary, nil
}

func formStr(vals map[string]any, key string) string {
	if vals == nil {
		return ""
	}
	v, ok := vals[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func formInt(vals map[string]any, key string, def int) int {
	if vals == nil {
		return def
	}
	v, ok := vals[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return parsed
		}
	}
	return def
}

func formBool(vals map[string]any, key string, def bool) bool {
	if vals == nil {
		return def
	}
	v, ok := vals[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func buildServer(in io.Reader, out io.Writer, tp *trackerPlugin) *sidecar.Server {
	if tp == nil {
		tp = newTrackerPlugin()
	}
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		if tp.kv == nil {
			tp.kv = srv.Host()
		}
		tp.loadPersisted(ctx)
		if tp.applyLegacyConfig(init.Config) {
			tp.savePersisted(ctx)
		}
		return nil
	})
	srv.Handle("tracker.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		tp.mu.RLock()
		defer tp.mu.RUnlock()
		return map[string]any{"records": tp.allRecordsLocked()}, nil
	})
	srv.Handle("tracker.sync", func(ctx context.Context, _ json.RawMessage) (any, error) {
		summary, err := tp.syncAllEnabled(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"summary": summary}, nil
	})
	srv.HandleMentions(tp.searchMentions, tp.resolveMention)
	srv.HandleToolOutputRenderer(tp.renderToolOutput)
	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return tp.renderView(req), nil
		},
		tp.handleUIEvent,
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newTrackerPlugin())
	_ = srv.Serve(context.Background())
}
