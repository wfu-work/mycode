package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type stubReader struct {
	snap  *sidecar.WorkspaceSnapshot
	files map[string][]byte
}

func (s *stubReader) WorkspaceInfo(_ context.Context) (*sidecar.WorkspaceSnapshot, error) {
	return s.snap, nil
}

func (s *stubReader) ReadWorkspaceFile(_ context.Context, root, relPath string, _ int64) ([]byte, error) {
	if data, ok := s.files[root+"/"+relPath]; ok {
		return data, nil
	}
	return nil, os.ErrNotExist
}

type stubKV struct {
	data map[string][]byte
}

func (s *stubKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	v, ok := s.data[col+":"+key]
	return v, 1, ok, nil
}

func (s *stubKV) KVPut(_ context.Context, col, key string, value []byte, _ *int64, _ int64) (int64, error) {
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[col+":"+key] = append([]byte(nil), value...)
	return 2, nil
}

type stubGit struct {
	outputs   map[string]string
	fetched   []string
	fetchArgs [][]string
}

func (s *stubGit) RunGit(_ context.Context, dir string, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "fetch" {
		s.fetched = append(s.fetched, dir)
		s.fetchArgs = append(s.fetchArgs, append([]string(nil), args...))
		return "", nil
	}
	key := dir + "|" + strings.Join(args, " ")
	if out, ok := s.outputs[key]; ok {
		return out, nil
	}
	return "", nil
}

type stubCache struct {
	items   map[string][]cacheDirItem
	removed []string
}

func (s *stubCache) ScanCaches(_ context.Context, repoPath string, _ insightsConfig) []cacheDirItem {
	return append([]cacheDirItem(nil), s.items[repoPath]...)
}

func (s *stubCache) RemoveCacheDir(absPath string) error {
	s.removed = append(s.removed, absPath)
	for repo, list := range s.items {
		var kept []cacheDirItem
		for _, it := range list {
			if it.AbsPath != absPath {
				kept = append(kept, it)
			}
		}
		s.items[repo] = kept
	}
	return nil
}

func TestParseGitStatusPorcelainV2AndRemoteURL(t *testing.T) {
	raw := strings.Join([]string{
		"# branch.oid abc123",
		"# branch.head feat/v2",
		"# branch.upstream origin/feat/v2",
		"# branch.ab +2 -1",
		"1 M. N... 100644 100644 100644 h1 h2 main.go",
		"1 .M N... 100644 100644 100644 h1 h2 ui.go",
		"1 MM N... 100644 100644 100644 h1 h2 scanner.go",
		"u UU N... 100644 100644 100644 100644 h1 h2 h3 conflict.go",
		"? scratch/new.txt",
	}, "\n")

	st := parseGitStatusPorcelainV2(raw)
	if st.Branch != "feat/v2" || st.Upstream != "origin/feat/v2" {
		t.Fatalf("unexpected branch/upstream: %+v", st)
	}
	if st.Ahead != 2 || st.Behind != 1 {
		t.Fatalf("expected +2/-1, got +%d/-%d", st.Ahead, st.Behind)
	}
	if st.StagedCount != 2 || st.ModifiedCount != 2 || st.ConflictCount != 1 || st.UntrackedCount != 1 {
		t.Fatalf("unexpected dirty counts: %+v", st)
	}
	if len(st.DirtyFiles) != 5 {
		t.Fatalf("expected 5 dirty file samples, got %v", st.DirtyFiles)
	}

	if got := normalizeGitRemoteWebURL("git@github.com:myorg/mycode.git"); got != "https://github.com/myorg/mycode" {
		t.Fatalf("ssh remote normalization failed: %q", got)
	}
	if got := normalizeGitRemoteWebURL("https://gitlab.com/team/app.git"); got != "https://gitlab.com/team/app" {
		t.Fatalf("https remote normalization failed: %q", got)
	}
}

func TestVerifySafeCacheTargetRejectsUnsafePaths(t *testing.T) {
	root := t.TempDir()
	repos := []repoInsight{
		{
			Name: "mycode",
			Path: root,
			Caches: []cacheDirItem{
				{RepoName: "mycode", RepoPath: root, RelPath: "node_modules", AbsPath: filepath.Join(root, "node_modules"), SizeBytes: 1024 * 1024},
			},
		},
	}

	cfg := defaultInsightsConfig()
	if _, err := verifySafeCacheTarget(repos, filepath.Join(root, "node_modules"), cfg); err != nil {
		t.Fatalf("expected whitelisted node_modules to pass: %v", err)
	}
	for _, unsafe := range []string{
		root,
		filepath.Join(root, ".git"),
		filepath.Join(root, "src"),
		filepath.Join(root, "..", "outside"),
		"/etc/hosts",
	} {
		if _, err := verifySafeCacheTarget(repos, unsafe, cfg); err == nil {
			t.Fatalf("expected unsafe path %q to be rejected", unsafe)
		}
	}

	// Protected node_modules must be rejected even though it is in the whitelist.
	protCfg := defaultInsightsConfig()
	protCfg.ProtectNodeModules = true
	if _, err := verifySafeCacheTarget(repos, filepath.Join(root, "node_modules"), protCfg); err == nil {
		t.Fatal("expected protected node_modules to be rejected")
	}

	// Custom safe cache dir passes; unsafe custom entries are sanitized away.
	customCfg := defaultInsightsConfig()
	customCfg.ExtraCacheDirs = sanitizeExtraCacheDirs([]string{".dart_tool", "../outside", ".git", "src", "coverage"})
	if len(customCfg.ExtraCacheDirs) != 2 || customCfg.ExtraCacheDirs[0] != ".dart_tool" || customCfg.ExtraCacheDirs[1] != "coverage" {
		t.Fatalf("unexpected sanitized extra cache dirs: %v", customCfg.ExtraCacheDirs)
	}
	if _, err := verifySafeCacheTarget(repos, filepath.Join(root, ".dart_tool"), customCfg); err != nil {
		t.Fatalf("expected sanitized custom cache dir .dart_tool to pass: %v", err)
	}
}

func TestWorkspaceInsightsManifestComplianceAndActions(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	repo1 := t.TempDir()
	repo2 := t.TempDir()
	cacheDir := filepath.Join(repo1, "node_modules")

	rd := &stubReader{
		snap: &sidecar.WorkspaceSnapshot{
			ActiveThreadID:     "th-42",
			ActiveWorktreePath: repo1,
			Repos: []sidecar.RepoSummary{
				{ID: "r1", Name: "mycode", Path: repo1, BaseBranch: "main"},
				{ID: "r2", Name: "notes", Path: repo2, NonGit: true},
			},
		},
		files: map[string][]byte{
			repo1 + "/go.mod":                 []byte("module mycode\n\ngo 1.24\n"),
			repo1 + "/package.json":           []byte(`{"dependencies":{"react":"19.0.0"},"scripts":{"build":"vite"}}`),
			repo1 + "/pnpm-lock.yaml":         []byte("lockfileVersion: 9"),
			repo1 + "/README.md":              []byte("# MyCode"),
			repo1 + "/AGENTS.md":              []byte("# Rules"),
			repo1 + "/.github/workflows/ci.yml": []byte("name: CI"),
		},
	}
	gr := &stubGit{
		outputs: map[string]string{
			repo1 + "|status --porcelain=v2 --branch": "# branch.head main\n# branch.upstream origin/main\n# branch.ab +1 -0\n1 .M N... 100644 100644 100644 a b main.go\n",
			repo1 + "|log -1 --format=%h\x1f%s\x1f%ct\x1f%an": "a1b2c3d\x1fRefactor plugin center\x1f1797550000\x1fwfu",
			repo1 + "|stash list": "stash@{0}: WIP on main\n",
			repo1 + "|worktree list --porcelain": "worktree " + repo1 + "\n\nworktree " + repo1 + "-wt1\n",
			repo1 + "|remote get-url origin": "git@github.com:example/mycode.git\n",
		},
	}
	ci := &stubCache{
		items: map[string][]cacheDirItem{
			repo1: {
				{RepoName: "mycode", RepoPath: repo1, RelPath: "node_modules", AbsPath: cacheDir, Category: "Node 依赖", SizeBytes: 620 * 1024 * 1024},
			},
		},
	}
	kv := &stubKV{}

	h := plugintest.StartPipeHarness(t, "mycode-workspace-insights", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServerWithDeps(in, out, rd, kv, gr, ci)
	})

	// Validate SDUI compliance across all 4 UI surfaces
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "slot:sidebar.footer.widgets", Kind: "slot", SlotID: sdui.SlotSidebarFooterWidgets})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "inspector:insights_panel", Kind: "inspector", PanelID: "insights_panel"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "page:insights", Kind: "page", Route: "insights"})
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:insights", Kind: "settings"})

	// 1. Clicking footer capsule opens the full Insights tab
	var openResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "slot:sidebar.footer.widgets",
		ActionID: "open_insights_page",
	}, &openResp); err != nil {
		t.Fatalf("open_insights_page: %v", err)
	}
	if openResp.OpenPluginTab == nil || openResp.OpenPluginTab.Route != "insights" {
		t.Fatalf("expected OpenPluginTab insights, got %+v", openResp.OpenPluginTab)
	}

	// 2. Refresh action returns full refreshed tree + informative toast
	var refResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "refresh_insights",
	}, &refResp); err != nil {
		t.Fatalf("refresh_insights: %v", err)
	}
	if refResp.Root == nil || refResp.Toast == nil || !strings.Contains(refResp.Toast.Text, "2 projects") {
		t.Fatalf("unexpected refresh response: %+v", refResp)
	}

	// 3. Switch to Cache Audit tab & exercise two-step safe cache cleanup
	var tabResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-workspace-insights",
		ViewID:     "page:insights",
		ActionID:   "switch_tab",
		FormValues: map[string]any{"insights_tab": 1},
	}, &tabResp); err != nil {
		t.Fatalf("switch_tab cache: %v", err)
	}
	if err := sdui.ValidateTree(tabResp.Root); err != nil {
		t.Fatalf("invalid cache tab tree: %v", err)
	}

	var askResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "ask_cleanup:0",
	}, &askResp); err != nil {
		t.Fatalf("ask_cleanup: %v", err)
	}
	if len(ci.removed) != 0 {
		t.Fatalf("ask_cleanup must NOT delete yet")
	}

	var confirmResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "confirm_cleanup:0",
	}, &confirmResp); err != nil {
		t.Fatalf("confirm_cleanup: %v", err)
	}
	if len(ci.removed) != 1 || ci.removed[0] != cacheDir {
		t.Fatalf("expected cache dir %q removed, got %v", cacheDir, ci.removed)
	}

	// 4. Switch to Stacks & Hygiene tab
	var stackResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID:   "mycode-workspace-insights",
		ViewID:     "page:insights",
		ActionID:   "switch_tab",
		FormValues: map[string]any{"insights_tab": 2},
	}, &stackResp); err != nil {
		t.Fatalf("switch_tab stacks: %v", err)
	}
	if err := sdui.ValidateTree(stackResp.Root); err != nil {
		t.Fatalf("invalid stack tab tree: %v", err)
	}

	// 5. AI review prompt & remote URL actions
	var revResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "review_repo:0",
	}, &revResp); err != nil {
		t.Fatalf("review_repo: %v", err)
	}
	if !strings.Contains(revResp.InsertPrompt, "mycode") || !strings.Contains(revResp.InsertPrompt, "main.go") {
		t.Fatalf("unexpected review prompt: %q", revResp.InsertPrompt)
	}

	var remResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "open_remote:0",
	}, &remResp); err != nil {
		t.Fatalf("open_remote: %v", err)
	}
	if remResp.OpenExternalURL != "https://github.com/example/mycode" {
		t.Fatalf("unexpected remote url: %q", remResp.OpenExternalURL)
	}

	// 6. Save settings persists to KV
	var setResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "settings:insights",
		ActionID: "save_settings",
		FormValues: map[string]any{
			"ins_cache_warn_idx": 2,
			"ins_stale_days_idx": 2,
			"ins_scan_caches":    false,
		},
	}, &setResp); err != nil {
		t.Fatalf("save_settings: %v", err)
	}
	if _, ok := kv.data["settings:insights_cfg"]; !ok {
		t.Fatalf("expected settings persisted to KV")
	}

	// 7. Slash command /insights and /insights review
	var cmdOpen sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{
		Name: "insights",
	}, &cmdOpen); err != nil {
		t.Fatalf("/insights: %v", err)
	}
	if !cmdOpen.Handled || cmdOpen.OpenPluginTab == nil || cmdOpen.OpenPluginTab.Route != "insights" {
		t.Fatalf("unexpected /insights resp: %+v", cmdOpen)
	}

	var cmdReview sidecar.ComposerCommandInvokeResponse
	if err := h.Call("composer.invoke_command", sidecar.ComposerCommandInvokeRequest{
		Name: "insights",
		Args: "review",
	}, &cmdReview); err != nil {
		t.Fatalf("/insights review: %v", err)
	}
	if !cmdReview.Handled || !strings.Contains(cmdReview.Prompt, "mycode") {
		t.Fatalf("unexpected /insights review resp: %+v", cmdReview)
	}
}

func TestSettingsFourTabsAndRuntimePolicies(t *testing.T) {
	repo1 := t.TempDir()
	repo2 := t.TempDir()
	cacheDir := filepath.Join(repo1, "node_modules")

	rd := &stubReader{
		snap: &sidecar.WorkspaceSnapshot{
			ActiveWorktreePath: repo1,
			Repos: []sidecar.RepoSummary{
				{ID: "r1", Name: "mycode", Path: repo1, BaseBranch: "main"},
				{ID: "r2", Name: "notes", Path: repo2, NonGit: true},
			},
		},
		files: map[string][]byte{
			repo1 + "/go.mod":                 []byte("module mycode\n\ngo 1.24\n"),
			repo1 + "/README.md":              []byte("# MyCode"),
			repo1 + "/.github/workflows/ci.yml": []byte("name: CI"),
		},
	}
	gr := &stubGit{
		outputs: map[string]string{
			repo1 + "|status --porcelain=v2 --branch": "# branch.head main\n# branch.upstream origin/main\n# branch.ab +0 -6\n1 .M N... 100644 100644 100644 a b main.go\n",
		},
	}
	ci := &stubCache{
		items: map[string][]cacheDirItem{
			repo1: {
				{RepoName: "mycode", RepoPath: repo1, RelPath: "node_modules", AbsPath: cacheDir, Category: "Node 依赖", SizeBytes: 120 * 1024 * 1024},
			},
		},
	}
	kv := &stubKV{}

	h := plugintest.StartPipeHarness(t, "mycode-workspace-insights", func(in io.Reader, out io.Writer) *sidecar.Server {
		return buildServerWithDeps(in, out, rd, kv, gr, ci)
	})

	// 1. Validate SDUI trees across all 4 settings tabs.
	for tabIdx := 0; tabIdx <= 3; tabIdx++ {
		var resp sdui.UIResponse
		if err := h.Call("ui.handle_event", sdui.UIEvent{
			PluginID:   "mycode-workspace-insights",
			ViewID:     "settings:insights",
			ActionID:   "settings_switch_tab",
			FormValues: map[string]any{"ins_settings_tab": tabIdx},
		}, &resp); err != nil {
			t.Fatalf("switch settings tab %d: %v", tabIdx, err)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("settings tab %d invalid SDUI tree: %v", tabIdx, err)
		}
	}

	// 2. Tab 1: Quick-toggle ignore repo + save diagnostics policy.
	var ignResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "settings:insights",
		ActionID: "settings_toggle_ignore:notes",
	}, &ignResp); err != nil {
		t.Fatalf("settings_toggle_ignore: %v", err)
	}
	if ignResp.Toast == nil || !strings.Contains(ignResp.Toast.Text, "notes") {
		t.Fatalf("expected ignore toast mentioning notes, got %+v", ignResp.Toast)
	}

	// 3. Tab 2: Protect node_modules & sanitize extra cache dirs, then ensure cleanup is blocked.
	var cacheCfgResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "settings:insights",
		ActionID: "save_settings_cache",
		FormValues: map[string]any{
			"ins_scan_caches":        true,
			"ins_cache_eco_fe":       true,
			"ins_cache_eco_mob":      true,
			"ins_cache_eco_sys":      true,
			"ins_protect_nm":         true,
			"ins_protect_venv":       true,
			"ins_min_cache_item_idx": 1,
			"ins_extra_cache_dirs":   ".dart_tool, ../evil, .git, coverage",
		},
	}, &cacheCfgResp); err != nil {
		t.Fatalf("save_settings_cache: %v", err)
	}
	if cacheCfgResp.Toast == nil || cacheCfgResp.Toast.Tone != sdui.ToneWarning {
		t.Fatalf("expected warning toast noting filtered unsafe paths, got %+v", cacheCfgResp.Toast)
	}

	var blockResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "confirm_cleanup:0",
	}, &blockResp); err != nil {
		t.Fatalf("confirm_cleanup on protected dir: %v", err)
	}
	if len(ci.removed) != 0 {
		t.Fatalf("protected node_modules must NOT be removed, removed=%v", ci.removed)
	}
	if blockResp.Toast == nil || blockResp.Toast.Tone != sdui.ToneDanger {
		t.Fatalf("expected danger blocked toast, got %+v", blockResp.Toast)
	}

	// 4. Tab 3: Save hygiene, AI review focus/extra prompt, and fetch without --prune.
	var hygResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "settings:insights",
		ActionID: "save_settings_hygiene",
		FormValues: map[string]any{
			"ins_chk_readme":          true,
			"ins_chk_ci":              false,
			"ins_chk_ai":              true,
			"ins_chk_build":           true,
			"ins_review_focus_idx":    1, // pre_commit
			"ins_fetch_timeout_idx":   2, // 30s
			"ins_fetch_prune":         false,
			"ins_review_extra_prompt": "请按 Conventional Commits 输出",
		},
	}, &hygResp); err != nil {
		t.Fatalf("save_settings_hygiene: %v", err)
	}

	var revResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "review_repo:0",
	}, &revResp); err != nil {
		t.Fatalf("review_repo with custom focus: %v", err)
	}
	if !strings.Contains(revResp.InsertPrompt, "提交前 Diff 审查") || !strings.Contains(revResp.InsertPrompt, "Conventional Commits") {
		t.Fatalf("expected pre_commit focus and custom prompt, got: %q", revResp.InsertPrompt)
	}

	var fetchResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "page:insights",
		ActionID: "fetch_repo:0",
	}, &fetchResp); err != nil {
		t.Fatalf("fetch_repo without prune: %v", err)
	}
	if len(gr.fetchArgs) != 1 || strings.Contains(strings.Join(gr.fetchArgs[0], " "), "--prune") {
		t.Fatalf("expected fetch args without --prune, got %v", gr.fetchArgs)
	}

	// 5. Tab 4: Footer slot hidden mode & Reset to defaults.
	var dispResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "settings:insights",
		ActionID: "save_settings_display",
		FormValues: map[string]any{
			"ins_footer_mode_idx":  3, // hidden
			"ins_default_tab_idx":  1,
			"ins_default_sort_idx": 1,
		},
	}, &dispResp); err != nil {
		t.Fatalf("save_settings_display: %v", err)
	}

	var slotResp sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{
		ViewID: "slot:sidebar.footer.widgets",
		Kind:   "slot",
		SlotID: sdui.SlotSidebarFooterWidgets,
	}, &slotResp); err != nil {
		t.Fatalf("get hidden footer slot: %v", err)
	}
	if slotResp.Root == nil || slotResp.Root.ID != "insights-footer-hidden" {
		t.Fatalf("expected hidden footer root, got %+v", slotResp.Root)
	}

	var resetResp sdui.UIResponse
	if err := h.Call("ui.handle_event", sdui.UIEvent{
		PluginID: "mycode-workspace-insights",
		ViewID:   "settings:insights",
		ActionID: "reset_settings",
	}, &resetResp); err != nil {
		t.Fatalf("reset_settings: %v", err)
	}
	var slotAfter sdui.UIResponse
	if err := h.Call("ui.render_view", sdui.ViewRequest{
		ViewID: "slot:sidebar.footer.widgets",
		Kind:   "slot",
		SlotID: sdui.SlotSidebarFooterWidgets,
	}, &slotAfter); err != nil {
		t.Fatalf("get footer slot after reset: %v", err)
	}
	if slotAfter.Root == nil || slotAfter.Root.ID != "insights-footer-btn" {
		t.Fatalf("expected footer capsule restored after reset, got %+v", slotAfter.Root)
	}
}
