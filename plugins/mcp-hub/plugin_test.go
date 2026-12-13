package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestMCPHubDiscoveryMentionsCommandAndUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	home := t.TempDir()
	_ = os.MkdirAll(filepath.Join(home, ".config", "mycode"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".config", "mycode", "mcp.json"), []byte(`{
		"mcpServers": {
			"context7": { "command": "npx", "args": ["-y", "@upstash/context7-mcp"] },
			"linear-remote": { "url": "https://mcp.linear.app/sse" }
		}
	}`), 0o600)

	impl := &mcpHubPlugin{homeDir: home}
	h := plugintest.StartPipeHarness(t, "mycode-mcp-hub", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServer(in, out, impl)
	})

	// 1. UI compliance for PluginTab, Inspector, and Composer Toolbar Slot.
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:hub", Kind: "page", Route: "hub"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:mcp_servers", Kind: "inspector", PanelID: "mcp_servers"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:chat.composer.toolbar", Kind: "slot", SlotID: sdui.SlotChatComposerToolbar})

	// 2. @doc mention search finds discovered MCP server.
	var searchResp sidecar.MentionSearchResponse
	if err := h.Call("composer.mention_search", sidecar.MentionSearchRequest{Prefix: "doc", Query: "context7"}, &searchResp); err != nil {
		t.Fatalf("composer.mention_search: %v", err)
	}
	if len(searchResp.Items) != 1 || searchResp.Items[0].Token != "doc:context7" || !strings.Contains(searchResp.Items[0].ContextMarkdown, "@upstash/context7-mcp") {
		t.Fatalf("unexpected doc mention results: %+v", searchResp.Items)
	}

	// 3. /mcp composer command returns OpenPluginTab action.
	var cmdResp sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{Name: "mcp"}, &cmdResp); err != nil {
		t.Fatalf("composer.invoke_command: %v", err)
	}
	if !cmdResp.Handled || cmdResp.OpenPluginTab == nil || cmdResp.OpenPluginTab.Route != "hub" {
		t.Fatalf("unexpected /mcp command response: %+v", cmdResp)
	}
}
