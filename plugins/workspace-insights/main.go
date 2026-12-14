package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type workspaceReader interface {
	WorkspaceInfo(ctx context.Context) (*sidecar.WorkspaceSnapshot, error)
	ReadWorkspaceFile(ctx context.Context, root, relPath string, maxBytes int64) ([]byte, error)
}

type repoInsight struct {
	Name       string
	Path       string
	BaseBranch string
	NonGit     bool
	Stacks     []string
}

var stackMarkers = []struct {
	file  string
	label string
}{
	{"go.mod", "Go"},
	{"package.json", "Node/TS"},
	{"Cargo.toml", "Rust"},
	{"pyproject.toml", "Python"},
	{"Package.swift", "Swift"},
	{"build.gradle.kts", "Android/Kotlin"},
	{"Makefile", "Make"},
}

func collectInsights(ctx context.Context, rd workspaceReader) ([]repoInsight, string) {
	if rd == nil {
		return nil, ""
	}
	snap, err := rd.WorkspaceInfo(ctx)
	if err != nil || snap == nil {
		return nil, ""
	}
	out := make([]repoInsight, 0, len(snap.Repos))
	for _, r := range snap.Repos {
		ins := repoInsight{
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
			NonGit:     r.NonGit,
		}
		if ins.BaseBranch == "" {
			if r.NonGit {
				ins.BaseBranch = "—"
			} else {
				ins.BaseBranch = "main"
			}
		}
		for _, m := range stackMarkers {
			if data, err := rd.ReadWorkspaceFile(ctx, r.Path, m.file, 256); err == nil && len(data) > 0 {
				ins.Stacks = append(ins.Stacks, m.label)
			}
		}
		if len(ins.Stacks) == 0 {
			ins.Stacks = []string{"General"}
		}
		out = append(out, ins)
	}
	return out, snap.ActiveThreadID
}

func buildRepoTable(items []repoInsight) sdui.UINode {
	rows := make([][]any, 0, len(items))
	for _, it := range items {
		kindCell := map[string]any{"text": sdui.Bi("Git 仓库", "Git"), "badge": true, "tone": string(sdui.ToneSuccess)}
		if it.NonGit {
			kindCell = map[string]any{"text": sdui.Bi("普通目录", "Folder"), "badge": true, "tone": string(sdui.ToneNeutral)}
		}
		branch := strings.TrimSpace(it.BaseBranch)
		if branch == "" {
			branch = "—"
		}
		stacks := strings.Join(it.Stacks, " · ")
		if stacks == "" {
			stacks = "—"
		}
		rows = append(rows, []any{
			map[string]any{"text": it.Name, "weight": "medium"},
			kindCell,
			map[string]any{"text": branch, "mono": true, "muted": true},
			map[string]any{"text": stacks, "muted": true},
		})
	}
	return sdui.DataTableL(
		"insights-repo-table",
		[]any{
			sdui.Bi("项目名称", "Project"),
			sdui.Bi("类型", "Type"),
			sdui.Bi("主分支", "Base Branch"),
			sdui.Bi("检测到的技术栈", "Detected Stack"),
		},
		rows,
		map[string]any{
			"column_weights": []float64{1.4, 0.8, 0.9, 1.8},
			"column_aligns":  []string{"left", "center", "left", "left"},
			"empty_title":    sdui.Bi("暂未添加任何项目目录", "No projects registered yet"),
			"empty_subtitle": sdui.Bi("在 MyCode 左侧栏打开任意文件夹或 Git 仓库后，这里将自动汇总其分支与技术栈信息", "Open a folder or Git repository in MyCode to inspect project metadata here."),
		},
	)
}

func renderInsightsView(req sdui.ViewRequest, items []repoInsight, activeThread string) *sdui.UIResponse {
	gitCount, folderCount := 0, 0
	for _, it := range items {
		if it.NonGit {
			folderCount++
		} else {
			gitCount++
		}
	}

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		if len(items) > 0 {
			tone = sdui.ToneAccent
		}
		root := sdui.StatusPillL("insights-footer-pill", sdui.Bi(fmt.Sprintf("%d 个项目", len(items)), fmt.Sprintf("%d Repos", len(items))), tone)
		return &sdui.UIResponse{Root: &root}
	}

	if req.Kind == "inspector" {
		kvs := make([]sdui.UINode, 0, len(items)+1)
		if activeThread != "" {
			kvs = append(kvs, sdui.KeyValueL("ins-active-thread", sdui.Bi("当前会话", "Active Thread"), activeThread, true, sdui.ToneAccent, len(items) > 0))
		}
		for i, it := range items {
			kvs = append(kvs, sdui.KeyValueL(fmt.Sprintf("ins-r-%d", i), it.Name, strings.Join(it.Stacks, " · "), false, sdui.ToneNeutral, i < len(items)-1))
		}
		if len(kvs) == 0 {
			kvs = append(kvs, sdui.EmptyState("ins-empty", sdui.Bi("暂无已注册仓库", "No repositories registered yet"), nil))
		}
		root := sdui.Column("insights-inspector-root", 12,
			sdui.KpiL("ins-kpi-total", sdui.Bi("已注册项目", "Registered Projects"), fmt.Sprintf("%d", len(items)), sdui.Bi(fmt.Sprintf("%d Git · %d 目录", gitCount, folderCount), fmt.Sprintf("%d Git · %d Folder", gitCount, folderCount)), sdui.ToneAccent),
			sdui.CardL("ins-insp-card", sdui.Bi("工作区清点", "Workspace Inventory"), sdui.Bi("自动检测到的项目技术栈", "Detected tech stacks"), fmt.Sprintf("%d", len(items)), sdui.ToneNeutral, kvs...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	root := sdui.Column("insights-page-root", 16,
		sdui.PageHeader(
			"insights-hdr",
			sdui.Bi("工作区洞察", "Workspace Insights"),
			sdui.Bi("只读扫描当前工作区已添加的项目目录，自动识别 Git 分支与语言/框架技术栈", "Read-only overview of all registered workspaces, Git branches, and detected tech stacks"),
			sdui.ButtonL("insights-refresh-btn", sdui.Bi("刷新清点", "Refresh"), "secondary", "refresh_insights"),
		),
		sdui.Grid("insights-kpis", 3, 12,
			sdui.KpiL("ins-kpi-repos", sdui.Bi("项目总数", "Total Projects"), fmt.Sprintf("%d", len(items)), sdui.Bi("已在 MyCode 中注册", "Registered in MyCode"), sdui.ToneAccent),
			sdui.KpiL("ins-kpi-git", sdui.Bi("Git 仓库", "Git Repositories"), fmt.Sprintf("%d", gitCount), sdui.Bi("直连项目分支与 Diff", "Direct branch & diff"), sdui.ToneSuccess),
			sdui.KpiL("ins-kpi-folders", sdui.Bi("普通文件夹", "Plain Folders"), fmt.Sprintf("%d", folderCount), sdui.Bi("非 Git 目录工作区", "Non-Git workspaces"), sdui.ToneNeutral),
		),
		sdui.CardL("insights-table-card", sdui.Bi("项目清单与技术栈识别", "Project Inventory & Stack Detection"), sdui.Bi("只读扫描本地目录特征文件，不会修改任何代码", "Read-only host workspace scan"), fmt.Sprintf("%d", len(items)), sdui.ToneAccent, buildRepoTable(items)),
	)
	return &sdui.UIResponse{Root: &root}
}

func buildServer(in io.Reader, out io.Writer, readerOverride workspaceReader) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	var rd workspaceReader = srv.Host()
	if readerOverride != nil {
		rd = readerOverride
	}

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			items, activeThread := collectInsights(ctx, rd)
			return renderInsightsView(req, items, activeThread), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "refresh_insights" {
				items, _ := collectInsights(ctx, rd)
				table := buildRepoTable(items)
				return &sdui.UIResponse{
					Deltas: []sdui.NodeDelta{
						{TargetNodeID: "insights-repo-table", Op: "replace", Node: &table},
					},
					Toast: sdui.ToastBi(
						fmt.Sprintf("已刷新工作区清点（共 %d 个项目，%s）", len(items), time.Now().Format("15:04:05")),
						fmt.Sprintf("Workspace inventory refreshed (%d projects, %s)", len(items), time.Now().Format("15:04:05")),
						sdui.ToneSuccess,
					),
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	_ = srv.Serve(context.Background())
}
