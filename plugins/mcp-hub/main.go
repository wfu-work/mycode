package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type mcpServerEntry struct {
	Name      string
	Source    string
	Transport string
	Target    string
}

type mcpHubPlugin struct {
	homeDir string
}

func newMCPHubPlugin() *mcpHubPlugin {
	home, _ := os.UserHomeDir()
	return &mcpHubPlugin{homeDir: home}
}

func (m *mcpHubPlugin) discoverServers() []mcpServerEntry {
	candidates := []struct {
		source string
		rel    string
	}{
		{"mycode", filepath.Join(".config", "mycode", "mcp.json")},
		{"claude", ".claude.json"},
		{"cursor", filepath.Join(".cursor", "mcp.json")},
	}

	seen := map[string]bool{}
	var out []mcpServerEntry
	if m.homeDir != "" {
		for _, cand := range candidates {
			raw, err := os.ReadFile(filepath.Join(m.homeDir, cand.rel))
			if err != nil {
				continue
			}
			var doc struct {
				MCPServers map[string]struct {
					Command string   `json:"command"`
					Args    []string `json:"args"`
					URL     string   `json:"url"`
				} `json:"mcpServers"`
			}
			if json.Unmarshal(raw, &doc) != nil {
				continue
			}
			for name, cfg := range doc.MCPServers {
				key := strings.ToLower(strings.TrimSpace(name))
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				transport := "stdio"
				target := strings.TrimSpace(cfg.Command + " " + strings.Join(cfg.Args, " "))
				if cfg.URL != "" {
					transport = "http/sse"
					target = cfg.URL
				}
				out = append(out, mcpServerEntry{
					Name:      name,
					Source:    cand.source,
					Transport: transport,
					Target:    target,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *mcpHubPlugin) renderView(req sdui.ViewRequest) *sdui.UIResponse {
	servers := m.discoverServers()
	if req.Kind == "slot" || req.SlotID == sdui.SlotChatComposerToolbar {
		label := fmt.Sprintf("MCP: %d", len(servers))
		tone := sdui.ToneNeutral
		if len(servers) > 0 {
			tone = sdui.ToneAccent
		}
		root := sdui.Badge("mcp-toolbar-badge", label, tone)
		return &sdui.UIResponse{Root: &root}
	}

	rows := make([][]any, 0, len(servers))
	for _, srv := range servers {
		trTone := sdui.ToneAccent
		if strings.EqualFold(srv.Transport, "stdio") {
			trTone = sdui.ToneSuccess
		}
		rows = append(rows, []any{
			map[string]any{"text": srv.Name, "weight": "medium"},
			map[string]any{"text": strings.ToUpper(srv.Transport), "badge": true, "tone": string(trTone)},
			map[string]any{"text": srv.Source, "muted": true},
			map[string]any{"text": srv.Target, "mono": true, "muted": true},
		})
	}

	if req.Kind == "inspector" {
		var kv []sdui.UINode
		for i, srv := range servers {
			kv = append(kv, sdui.KeyValueL("mcp-kv-"+srv.Name, srv.Name, srv.Transport+" · "+srv.Source, true, sdui.ToneAccent, i < len(servers)-1))
		}
		if len(kv) == 0 {
			kv = append(kv, sdui.EmptyState(
				"mcp-insp-empty",
				sdui.Bi("暂未发现本地 MCP 服务", "No local MCP servers"),
				sdui.Bi("可在 ~/.config/mycode/mcp.json 或 ~/.claude.json 中添加", "Add entries in ~/.claude.json or ~/.cursor/mcp.json"),
			))
		}
		root := sdui.Column("mcp-inspector-root", 12,
			sdui.KpiL("mcp-insp-kpi", sdui.Bi("本地 MCP 服务", "MCP Servers"), fmt.Sprintf("%d", len(servers)), sdui.Bi("自动只读发现", "Auto-discovered locally"), sdui.ToneAccent),
			sdui.CardL("mcp-insp-card", sdui.Bi("已配置的服务列表", "Configured Servers"), sdui.Bi("支持 MyCode、Claude 与 Cursor 配置文件", "Read-only local discovery"), fmt.Sprintf("%d", len(servers)), sdui.ToneNeutral, kv...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	root := sdui.Column("mcp-hub-root", 16,
		sdui.PageHeader(
			"mcp-hub-hdr",
			sdui.Bi("MCP 服务中心", "MCP Server Hub"),
			sdui.Bi("自动扫描本机已配置的 MCP 工具服务，支持在对话中通过 /mcp 或 @doc:<服务名> 引用能力", "Auto-discovers local MCP servers across MyCode, Claude, and Cursor configs"),
			sdui.ButtonL("mcp-hub-refresh", sdui.Bi("重新扫描配置", "Rescan Configs"), "secondary", "rescan_mcp"),
		),
		sdui.Grid("mcp-hub-kpis", 3, 12,
			sdui.KpiL("mcp-kpi-total", sdui.Bi("已发现服务", "Discovered Servers"), fmt.Sprintf("%d", len(servers)), sdui.Bi("支持 stdio 与 HTTP / SSE", "stdio + HTTP/SSE"), sdui.ToneAccent),
			sdui.KpiL("mcp-kpi-sources", sdui.Bi("配置来源", "Config Sources"), "3", sdui.Bi("MyCode · Claude · Cursor", "MyCode · Claude · Cursor"), sdui.ToneNeutral),
			sdui.KpiL("mcp-kpi-docs", sdui.Bi("对话快捷引用", "Composer Tag"), "@doc:", sdui.Bi("附加 MCP 工具说明文档", "Attach MCP capability docs"), sdui.ToneSuccess),
		),
		sdui.CardL(
			"mcp-hub-card",
			sdui.Bi("本地 MCP 服务注册表", "Local MCP Registry"),
			sdui.Bi("在对话中输入 /mcp 查看服务，或通过 @doc:<服务名> 引用工具文档", "Use /mcp in chat or @doc:<server> to reference server capabilities."),
			fmt.Sprintf("%d", len(servers)),
			sdui.ToneAccent,
			sdui.DataTableL(
				"mcp-table",
				[]any{
					sdui.Bi("服务名称", "Server"),
					sdui.Bi("传输协议", "Transport"),
					sdui.Bi("配置来源", "Source"),
					sdui.Bi("启动命令 / 端点", "Command / Endpoint"),
				},
				rows,
				map[string]any{
					"column_weights": []float64{1.1, 0.8, 1.0, 2.0},
					"column_aligns":  []string{"left", "center", "left", "left"},
					"empty_title":    sdui.Bi("暂未配置本地 MCP 服务", "No local MCP servers configured"),
					"empty_subtitle": sdui.Bi("请在 ~/.config/mycode/mcp.json、~/.claude.json 或 ~/.cursor/mcp.json 中添加 mcpServers 配置", "Add mcpServers entries in ~/.config/mycode/mcp.json, ~/.claude.json, or ~/.cursor/mcp.json."),
				},
			),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func (m *mcpHubPlugin) searchMentions(_ context.Context, req sidecar.MentionSearchRequest) ([]sidecar.MentionItem, error) {
	if req.Prefix != "" && !strings.EqualFold(req.Prefix, "doc") {
		return nil, nil
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))
	servers := m.discoverServers()
	var out []sidecar.MentionItem
	for _, srv := range servers {
		if q != "" && !strings.Contains(strings.ToLower(srv.Name+" "+srv.Target+" "+srv.Source), q) {
			continue
		}
		md := fmt.Sprintf("### MCP Server `%s`\n- Source: `%s` | Transport: `%s`\n- Command/URL: `%s`",
			srv.Name, srv.Source, srv.Transport, srv.Target)
		out = append(out, sidecar.MentionItem{
			ID:              srv.Name,
			Prefix:          "doc",
			Token:           "doc:" + srv.Name,
			Label:           "MCP: " + srv.Name,
			Subtitle:        srv.Target,
			Badge:           srv.Transport,
			ContextMarkdown: md,
		})
	}
	if len(out) == 0 && (q == "" || strings.Contains("architecture mcp guide", q)) {
		out = append(out, sidecar.MentionItem{
			ID:              "mcp-guide",
			Prefix:          "doc",
			Token:           "doc:mcp-guide",
			Label:           "MyCode MCP Integration Guide",
			Subtitle:        "Local stdio & HTTP MCP configuration reference",
			Badge:           "Doc",
			ContextMarkdown: "### MyCode MCP Integration\nConfigure `mcpServers` in `~/.config/mycode/mcp.json` or `~/.claude.json`.",
		})
	}
	return out, nil
}

func (m *mcpHubPlugin) resolveMention(ctx context.Context, req sidecar.MentionResolveRequest) (*sidecar.MentionResolveResponse, error) {
	items, _ := m.searchMentions(ctx, sidecar.MentionSearchRequest{Prefix: "doc", Query: req.ID})
	for _, it := range items {
		if strings.EqualFold(it.ID, req.ID) || strings.EqualFold(it.Token, req.Token) {
			return &sidecar.MentionResolveResponse{Item: it, ContextMarkdown: it.ContextMarkdown}, nil
		}
	}
	return &sidecar.MentionResolveResponse{}, nil
}

func (m *mcpHubPlugin) invokeCommand(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
	if !strings.EqualFold(req.Name, "mcp") {
		return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
	}
	servers := m.discoverServers()
	return &sidecar.ComposerCommandInvokeResponse{
		Handled: true,
		OpenPluginTab: &sdui.PluginTabTarget{
			PluginID: "mycode-mcp-hub",
			Route:    "hub",
		},
		Toast: sdui.ToastBi(
			fmt.Sprintf("已打开 MCP 服务中心（发现 %d 个服务）", len(servers)),
			fmt.Sprintf("MCP Hub opened (%d server(s) discovered)", len(servers)),
			sdui.ToneAccent,
		),
	}, nil
}

func buildServer(in io.Reader, out io.Writer, impl *mcpHubPlugin) *sidecar.Server {
	if impl == nil {
		impl = newMCPHubPlugin()
	}
	srv := sidecar.NewServer(in, out)
	srv.HandleMentions(impl.searchMentions, impl.resolveMention)
	srv.HandleComposerCommand(impl.invokeCommand)
	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return impl.renderView(req), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "rescan_mcp" {
				resp := impl.renderView(sdui.ViewRequest{Kind: "page", Route: "hub"})
				resp.Toast = sdui.ToastBi("已重新扫描本地 MCP 配置", "MCP configurations rescanned.", sdui.ToneSuccess)
				return resp, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newMCPHubPlugin())
	_ = srv.Serve(context.Background())
}
