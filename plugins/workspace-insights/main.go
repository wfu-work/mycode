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
	rows := make([][]string, 0, len(items))
	for _, it := range items {
		kind := "Git"
		if it.NonGit {
			kind = "Folder"
		}
		rows = append(rows, []string{
			it.Name,
			kind,
			it.BaseBranch,
			strings.Join(it.Stacks, ", "),
		})
	}
	return sdui.DataTable("insights-repo-table", []string{"Project", "Type", "Base Branch", "Detected Stack"}, rows)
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
		root := sdui.StatusPill("insights-footer-pill", fmt.Sprintf("%d Repos", len(items)), tone)
		return &sdui.UIResponse{Root: &root}
	}

	if req.Kind == "inspector" {
		kvs := make([]sdui.UINode, 0, len(items)+1)
		if activeThread != "" {
			kvs = append(kvs, sdui.KeyValueRow("ins-active-thread", "Active Thread", activeThread, true, sdui.ToneAccent))
		}
		for i, it := range items {
			kvs = append(kvs, sdui.KeyValueRow(fmt.Sprintf("ins-r-%d", i), it.Name, strings.Join(it.Stacks, " · "), false, sdui.ToneNeutral))
		}
		if len(kvs) == 0 {
			kvs = append(kvs, sdui.Text("ins-empty", "No repositories registered yet.", 12, true))
		}
		root := sdui.Column("insights-inspector-root", 10,
			sdui.KpiMetric("ins-kpi-total", "Registered Projects", fmt.Sprintf("%d", len(items)), fmt.Sprintf("%d Git · %d Folder", gitCount, folderCount), sdui.ToneAccent),
			sdui.Card("ins-insp-card", "Workspace Inventory", "Detected tech stacks", kvs...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	bodyNode := buildRepoTable(items)
	if len(items) == 0 {
		bodyNode = sdui.Text("insights-empty-text", "Open a folder or Git repository in MyCode to inspect project metadata here.", 12, true)
	}
	root := sdui.Column("insights-page-root", 14,
		sdui.Row("insights-hdr", 8, "between", "center",
			sdui.Text("insights-title", "Workspace Insights", 15, false),
			sdui.Button("insights-refresh-btn", "Refresh", "secondary", "refresh_insights"),
		),
		sdui.Grid("insights-kpis", 3, 10,
			sdui.KpiMetric("ins-kpi-repos", "Total Projects", fmt.Sprintf("%d", len(items)), "Registered in MyCode", sdui.ToneAccent),
			sdui.KpiMetric("ins-kpi-git", "Git Repositories", fmt.Sprintf("%d", gitCount), "Worktree isolated", sdui.ToneSuccess),
			sdui.KpiMetric("ins-kpi-folders", "Plain Folders", fmt.Sprintf("%d", folderCount), "Non-Git workspaces", sdui.ToneNeutral),
		),
		sdui.Card("insights-table-card", "Project Inventory & Stack Detection", "Read-only host workspace scan", bodyNode),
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
					Toast: &sdui.ToastMessage{
						Text: fmt.Sprintf("Workspace inventory refreshed (%d projects, %s)", len(items), time.Now().Format("15:04:05")),
						Tone: sdui.ToneSuccess,
					},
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
