package mycodeui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
	"mycode/internal/pluginhost"
)

func TestComposerContextMenuActiveChatAndActions(t *testing.T) {
	app, tester := newHeadlessApp(false, "zh-Hans")
	tab := app.activeTab()
	if tab == nil {
		t.Fatal("expected active tab")
	}

	// Verify standalone @git-diff button was moved out of the bottom toolbar into the "+" menu.
	if tester.HasText("@git-diff") {
		t.Fatalf("expected standalone @git-diff toolbar button removed")
	}

	// Open the "+" Add Context menu.
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("click + Add context trigger: %v", err)
	}
	for _, want := range []string{"添加上下文", "文件", "文件夹", "Git 变更", "提及", "操作", "浏览器", "扩展与上下文", "插件中心"} {
		if !tester.HasText(want) {
			t.Fatalf("expected context menu item %q visible", want)
		}
	}

	// Optional visual QA screenshots in both Light & Dark modes.
	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "composer-context-menu-active-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "composer-context-menu-active-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	// 1. Folders picker attaches a folder chip (IsDir == true).
	folderPath := t.TempDir()
	app.pickFolderAttachmentsFunc = func() ([]string, error) {
		return []string{folderPath}, nil
	}
	if err := tester.Click("文件夹"); err != nil {
		t.Fatalf("click 文件夹: %v", err)
	}
	if len(tab.Attachments) != 1 || !tab.Attachments[0].IsDir || tab.Attachments[0].Path != folderPath {
		t.Fatalf("expected folder attachment %q, got %+v", folderPath, tab.Attachments)
	}
	if app.SimplePicker.Open {
		t.Fatalf("expected context menu closed after picking folder")
	}

	// 2. Git diff attaches @git-diff quote ref.
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for Git diff: %v", err)
	}
	if err := tester.Click("Git 变更"); err != nil {
		t.Fatalf("click Git 变更: %v", err)
	}
	if len(tab.QuotedRefs) != 1 || tab.QuotedRefs[0] != "git-diff" {
		t.Fatalf("expected git-diff quoted ref, got %v", tab.QuotedRefs)
	}

	// 3. Mention inserts "@" and immediately displays the @ mention popup (built-in @git-diff / files).
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for Mention: %v", err)
	}
	if err := tester.Click("提及"); err != nil {
		t.Fatalf("click 提及: %v", err)
	}
	if !strings.HasSuffix(tab.ComposerInput, "@") {
		t.Fatalf("expected @ appended to composer input, got %q", tab.ComposerInput)
	}
	if !tester.HasText(app.t("chat.mentionsTitle")) {
		t.Fatalf("expected @ mention menu visible after clicking 提及")
	}

	// 4. Actions on empty composer inserts "/" and opens slash commands menu.
	tab.ComposerInput = ""
	tab.ensureComposerSig().Set("")
	app.markChat()
	tester.Frame()
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for Actions: %v", err)
	}
	if err := tester.Click("操作"); err != nil {
		t.Fatalf("click 操作: %v", err)
	}
	if tab.ComposerInput != "/" {
		t.Fatalf("expected composer input '/', got %q", tab.ComposerInput)
	}
	if !tester.HasText(app.t("chat.slashCommands")) || !tester.HasText("/review") {
		t.Fatalf("expected slash commands menu with /review visible")
	}

	// 4b. Actions on non-empty draft keeps draft intact and prepends selected slash command.
	tab.ComposerInput = "check auth timeout"
	tab.ensureComposerSig().Set(tab.ComposerInput)
	app.markChat()
	tester.Frame()
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for Actions with existing draft: %v", err)
	}
	if err := tester.Click("操作"); err != nil {
		t.Fatalf("click 操作 with existing draft: %v", err)
	}
	if !tester.HasText("/review") {
		t.Fatalf("expected slash commands menu visible for non-empty draft")
	}
	if err := tester.Click("/review"); err != nil {
		t.Fatalf("click /review option: %v", err)
	}
	if tab.ComposerInput != "/review check auth timeout" {
		t.Fatalf("expected '/review check auth timeout', got %q", tab.ComposerInput)
	}

	// 5. Browser opens the right-panel Browser tab.
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for Browser: %v", err)
	}
	if err := tester.Click("浏览器"); err != nil {
		t.Fatalf("click 浏览器: %v", err)
	}
	if !app.isRightPanelVisible() || !app.hasRightPanelKind(RightPanelBrowser) {
		t.Fatalf("expected right panel browser open, visible=%v hasBrowser=%v", app.isRightPanelVisible(), app.hasRightPanelKind(RightPanelBrowser))
	}

	// 6. Fallback plugin row opens Plugin Center when no MCP/Prompt plugin is installed.
	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for Plugin Center: %v", err)
	}
	if err := tester.Click("插件中心"); err != nil {
		t.Fatalf("click 插件中心: %v", err)
	}
	if !app.ShowPluginCenter {
		t.Fatalf("expected Plugin Center open")
	}
}

func TestComposerContextMenuBlankCanvasAndMCPPluginTargets(t *testing.T) {
	ctx := context.Background()
	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir: t.TempDir(),
		Role:    plugin.RoleDesktop,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close(ctx) })
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	mcpManifest := plugin.Manifest{
		ID:      mcpHubPluginID,
		Name:    sdui.LocalizedText{"en": "MCP Hub", "zh-Hans": "MCP 中心"},
		Version: "1.0.1",
		Runtime: plugin.RuntimeInProcess,
		Pages: []sdui.PageDeclaration{{
			ID:       "hub",
			Route:    "hub",
			Title:    sdui.LocalizedText{"en": "MCP Hub", "zh-Hans": "MCP 中心"},
			Priority: 25,
		}},
		Permissions: []plugin.Permission{plugin.PermUISlot},
	}
	if err := mgr.RegisterInProcessPlugin(ctx, plugin.InstalledPlugin{
		ID:                 mcpManifest.ID,
		Enabled:            true,
		Verified:           true,
		Source:             "official",
		Manifest:           mcpManifest,
		GrantedPermissions: mcpManifest.Permissions,
	}, &pluginhost.InProcessHandler{
		RenderView: func(_ context.Context, _ pluginhost.ViewRequest) (*sdui.UIResponse, error) {
			return &sdui.UIResponse{
				Root: &sdui.UINode{ID: "mcp-root", Kind: sdui.NodeText, Props: map[string]any{"text": "MCP Hub Ready"}},
			}, nil
		},
	}); err != nil {
		t.Fatalf("RegisterInProcessPlugin: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	app.openBlankTab(app.focusedPane())
	app.Sync()
	tester.Frame()

	blankTab := app.activeTab()
	if blankTab == nil || blankTab.ThreadID != "" {
		t.Fatalf("expected blank canvas tab, got %+v", blankTab)
	}

	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("click + Add context on blank canvas: %v", err)
	}
	for _, want := range []string{"添加上下文", "文件", "文件夹", "Git 变更", "提及", "操作", "浏览器", "MCP 与工具", "设置"} {
		if !tester.HasText(want) {
			t.Fatalf("expected blank canvas context menu item %q visible", want)
		}
	}

	if dir := os.Getenv("MYCODE_SCREENSHOT_DIR"); dir != "" {
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "composer-context-menu-blank-light-zh.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
		savePNG(t, filepath.Join(dir, "composer-context-menu-blank-dark-zh.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(240 * time.Millisecond)
	}

	// Clicking "MCP 与工具" opens the native MCP Hub plugin tab.
	if err := tester.Click("MCP 与工具"); err != nil {
		t.Fatalf("click MCP 与工具: %v", err)
	}
	active := app.activeTab()
	if active == nil || active.PluginID != mcpHubPluginID || active.PluginRoute != "hub" {
		t.Fatalf("expected MCP Hub plugin tab active, got %+v", active)
	}

	// Switch back to blank tab and verify "设置" opens MCP Hub detail in Plugin Center.
	pane := app.focusedPane()
	for i, tb := range pane.Tabs {
		if tb.ID == blankTab.ID {
			pane.ActiveTab = i
			break
		}
	}
	app.Sync()
	tester.Frame()

	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu on blank canvas: %v", err)
	}
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("click 设置 on MCP 与工具 row: %v", err)
	}
	if !app.ShowPluginCenter || app.ensurePluginCenterState().detailModeSig.Peek() != "installed:"+mcpHubPluginID {
		t.Fatalf("expected Plugin Center detail for %s, ShowPluginCenter=%v mode=%q", mcpHubPluginID, app.ShowPluginCenter, app.ensurePluginCenterState().detailModeSig.Peek())
	}

	// Close Plugin Center, attach @git-diff on blank canvas, and start session -> user message includes @git-diff.
	app.ClosePluginCenter()
	app.Sync()
	tester.Frame()

	if err := tester.Click("添加上下文"); err != nil {
		t.Fatalf("reopen context menu for blank Git diff: %v", err)
	}
	if err := tester.Click("Git 变更"); err != nil {
		t.Fatalf("click Git 变更 on blank canvas: %v", err)
	}
	if len(blankTab.QuotedRefs) != 1 || blankTab.QuotedRefs[0] != "git-diff" {
		t.Fatalf("expected blank tab quoted ref git-diff, got %v", blankTab.QuotedRefs)
	}
	blankTab.NewPrompt = "帮我审查改动"
	blankTab.ensureNewPromptSig().Set(blankTab.NewPrompt)
	app.createThreadInTab(app.focusedPane(), blankTab)
	app.Sync()
	th := app.activeThread()
	if th == nil || len(th.Messages) == 0 || !strings.Contains(th.Messages[0].Text, "@git-diff") {
		t.Fatalf("expected first thread message to preserve @git-diff quote, got %+v", th)
	}
}
