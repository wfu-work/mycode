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

	rows := make([][]string, 0, len(servers))
	for _, srv := range servers {
		rows = append(rows, []string{srv.Name, srv.Transport, srv.Source, srv.Target})
	}

	if req.Kind == "inspector" {
		var kv []sdui.UINode
		for _, srv := range servers {
			kv = append(kv, sdui.KeyValueRow("mcp-kv-"+srv.Name, srv.Name, srv.Transport+" · "+srv.Source, true, sdui.ToneAccent))
		}
		if len(kv) == 0 {
			kv = append(kv, sdui.Text("mcp-insp-empty", "No local MCP servers discovered in ~/.claude.json or ~/.cursor/mcp.json.", 12, true))
		}
		root := sdui.Column("mcp-inspector-root", 10,
			sdui.KpiMetric("mcp-insp-kpi", "MCP Servers", fmt.Sprintf("%d", len(servers)), "Auto-discovered locally", sdui.ToneAccent),
			sdui.Card("mcp-insp-card", "Configured Servers", "Read-only local discovery", kv...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	var bodyNode sdui.UINode
	if len(rows) == 0 {
		bodyNode = sdui.UINode{
			ID:   "mcp-empty",
			Kind: sdui.NodeEmptyState,
			Props: map[string]any{
				"title":    "No local MCP servers configured",
				"subtitle": "Add mcpServers entries in ~/.config/mycode/mcp.json, ~/.claude.json, or ~/.cursor/mcp.json.",
			},
		}
	} else {
		bodyNode = sdui.DataTable("mcp-table", []string{"Server", "Transport", "Source", "Command / Endpoint"}, rows)
	}

	root := sdui.Column("mcp-hub-root", 14,
		sdui.Row("mcp-hub-hdr", 8, "between", "center",
			sdui.Text("mcp-hub-title", "MCP Server Hub", 15, false),
			sdui.Button("mcp-hub-refresh", "Rescan Configs", "secondary", "rescan_mcp"),
		),
		sdui.Grid("mcp-hub-kpis", 3, 10,
			sdui.KpiMetric("mcp-kpi-total", "Discovered Servers", fmt.Sprintf("%d", len(servers)), "stdio + HTTP/SSE", sdui.ToneAccent),
			sdui.KpiMetric("mcp-kpi-sources", "Config Sources", "3", "MyCode · Claude · Cursor", sdui.ToneNeutral),
			sdui.KpiMetric("mcp-kpi-docs", "Composer Tag", "@doc:", "Attach MCP capability docs", sdui.ToneSuccess),
		),
		sdui.Card("mcp-hub-card", "Local MCP Registry", "Use /mcp in chat or @doc:<server> to reference server capabilities.", bodyNode),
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
		Toast: &sdui.ToastMessage{
			Text: fmt.Sprintf("MCP Hub opened (%d server(s) discovered)", len(servers)),
			Tone: sdui.ToneAccent,
		},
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
				resp.Toast = &sdui.ToastMessage{Text: "MCP configurations rescanned.", Tone: sdui.ToneSuccess}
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
