package mycodeui

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
	"mycode/internal/pluginhost/signing"
)

func TestQuotaMonitorPluginPageLiveRenderAndSnapshots(t *testing.T) {
	ctx := context.Background()

	// Seed a rich 7-day multi-agent fixture inside an isolated HOME directory.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test-fixture")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")

	// Fake credentials for Claude + Antigravity (Codex intentionally unconfigured to show warning guidance).
	_ = os.MkdirAll(filepath.Join(fakeHome, ".gemini"), 0o755)
	_ = os.WriteFile(filepath.Join(fakeHome, ".gemini", "oauth_creds.json"), []byte(`{"access_token":"ok"}`), 0o600)

	now := time.Now().UTC()
	ts := func(daysAgo, hour int) string {
		d := now.AddDate(0, 0, -daysAgo)
		return time.Date(d.Year(), d.Month(), d.Day(), hour, 15, 0, 0, time.UTC).Format(time.RFC3339)
	}

	// Claude JSONL spanning 6 active days with realistic cache hit rates.
	claudeFile := filepath.Join(fakeHome, ".claude", "projects", "mycode-demo", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(claudeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeRecords := []struct {
		id         string
		daysAgo    int
		model      string
		in, out    int64
		cread, cwr int64
	}{
		{"c1", 6, "claude-sonnet-4-5", 22000, 5200, 180000, 12000},
		{"c2", 5, "claude-opus-4-6", 18000, 6100, 210000, 15000},
		{"c3", 4, "claude-sonnet-4-5", 34000, 8400, 320000, 18000},
		{"c4", 3, "claude-opus-4-6", 26000, 9200, 410000, 22000},
		{"c5", 2, "claude-sonnet-4-5", 45000, 11200, 520000, 24000},
		{"c6", 1, "claude-opus-4-6", 52000, 14800, 680000, 28000},
		{"c7", 0, "claude-sonnet-4-5", 38000, 9500, 490000, 19000},
		{"c8", 0, "claude-haiku-4-5", 16000, 3400, 95000, 4000},
	}
	var claudeBody string
	for _, r := range claudeRecords {
		claudeBody += fmt.Sprintf(
			`{"timestamp":"%s","message":{"id":"%s","model":"%s","usage":{"input_tokens":%d,"output_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d}}}`+"\n",
			ts(r.daysAgo, 10), r.id, r.model, r.in, r.out, r.cread, r.cwr,
		)
	}
	if err := os.WriteFile(claudeFile, []byte(claudeBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Codex JSONL spanning 4 active days.
	codexFile := filepath.Join(fakeHome, ".codex", "sessions", "2026", "12", "run.jsonl")
	if err := os.MkdirAll(filepath.Dir(codexFile), 0o755); err != nil {
		t.Fatal(err)
	}
	codexBody := fmt.Sprintf(`{"timestamp":"%s","type":"turn_context","payload":{"model":"gpt-5.3-codex"}}`+"\n", ts(4, 14)) +
		fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":95000,"cached_input_tokens":62000,"output_tokens":6400,"reasoning_output_tokens":2200}}}}`+"\n", ts(4, 14)) +
		fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":142000,"cached_input_tokens":98000,"output_tokens":8800,"reasoning_output_tokens":3400}}}}`+"\n", ts(2, 16)) +
		fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":185000,"cached_input_tokens":134000,"output_tokens":11200,"reasoning_output_tokens":4100}}}}`+"\n", ts(1, 11)) +
		fmt.Sprintf(`{"timestamp":"%s","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":76000,"cached_input_tokens":51000,"output_tokens":5200,"reasoning_output_tokens":1800}}}}`+"\n", ts(0, 9))
	if err := os.WriteFile(codexFile, []byte(codexBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Gemini JSONL spanning 3 active days.
	geminiFile := filepath.Join(fakeHome, ".gemini", "tmp", "mycode", "chats", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(geminiFile), 0o755); err != nil {
		t.Fatal(err)
	}
	geminiBody := fmt.Sprintf(`{"id":"g1","model":"gemini-4-neon","timestamp":"%s","tokens":{"input":48000,"output":9200,"cached":140000}}`+"\n", ts(3, 9)) +
		fmt.Sprintf(`{"id":"g2","model":"gemini-4-neon","timestamp":"%s","tokens":{"input":64000,"output":12400,"cached":215000}}`+"\n", ts(1, 15)) +
		fmt.Sprintf(`{"id":"g3","model":"gemini-3-flash","timestamp":"%s","tokens":{"input":32000,"output":6400,"cached":88000}}`+"\n", ts(0, 13))
	if err := os.WriteFile(geminiFile, []byte(geminiBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// Build the live mycode-quota-monitor sidecar binary.
	pluginDir := filepath.Join("..", "..", "plugins", "quota-monitor")
	binPath := filepath.Join(t.TempDir(), "mycode-quota-monitor")
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	buildCmd.Dir = pluginDir
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build quota-monitor plugin: %v\n%s", err, string(out))
	}
	binBytes, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	rawManifest, err := os.ReadFile(filepath.Join(pluginDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mf plugin.Manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := signing.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binBytes)
	mf.FilesSHA256 = map[string]string{mf.Entrypoint: hex.EncodeToString(sum[:])}
	if err := signing.SignManifest(&mf, priv); err != nil {
		t.Fatal(err)
	}
	archiveBytes, _, err := signing.BuildArchiveBytes(mf, []signing.PackageFile{
		{Name: mf.Entrypoint, Data: binBytes, Mode: 0o755},
	})
	if err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "mycode-quota-monitor.mcpkg")
	if err := os.WriteFile(archivePath, archiveBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := pluginhost.NewManager(ctx, pluginhost.ManagerConfig{
		DataDir:     t.TempDir(),
		Role:        plugin.RoleDesktop,
		TrustedKeys: []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close(ctx) }()
	if err := mgr.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := mgr.InstallFromFile(ctx, archivePath, pluginhost.InstallOptions{
		Source:             "official",
		GrantedPermissions: mf.Permissions,
		HasGrantedOverride: true,
		Enable:             true,
		RequireSignature:   true,
	}); err != nil {
		t.Fatalf("InstallFromFile: %v", err)
	}

	app, tester := newHeadlessApp(false, "zh-Hans")
	app.AttachPluginManager(mgr)
	tester.Frame()

	ptab := app.OpenPluginTab("mycode-quota-monitor", "quota")
	if ptab == nil {
		t.Fatalf("expected OpenPluginTab to open mycode-quota-monitor")
	}
	app.Sync()
	tester.Frame()

	if !tester.HasText("Agent 配额与成本中心") {
		t.Fatalf("expected localized Chinese title, got: %v", tester.Texts())
	}
	if !tester.HasText("每日消耗趋势") || !tester.HasText("各 Agent 费用占比") || !tester.HasText("预算护栏与 Token 结构") {
		t.Fatalf("expected Overview cards rendered, got: %v", tester.Texts())
	}

	snapDir := os.Getenv("MYCODE_SCREENSHOT_DIR")
	snapPair := func(prefix string) {
		if snapDir == "" {
			return
		}
		tester.Advance(300 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(snapDir, prefix+"-light.png"), tester.Image())
		app.ThemeMode = 2
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		tester.Frame()
		savePNG(t, filepath.Join(snapDir, prefix+"-dark.png"), tester.Image())
		app.ThemeMode = 1
		app.Sync()
		tester.Frame()
		tester.Advance(300 * time.Millisecond)
		tester.Frame()
	}

	snapPair("quota-overview")

	// Switch to Tab 1: 模型与台账
	if err := tester.Click("模型与台账"); err != nil {
		t.Fatalf("click 模型与台账: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Top 模型费用排行") || !tester.HasText("按模型用量与成本明细") || !tester.HasText("每日消耗台账") {
		t.Fatalf("expected Models & Ledger sections, got: %v", tester.Texts())
	}
	snapPair("quota-models")

	// Switch to Tab 2: 凭证与环境
	if err := tester.Click("凭证与环境"); err != nil {
		t.Fatalf("click 凭证与环境: %v", err)
	}
	tester.Frame()
	if !tester.HasText("Agent CLI 与凭证健康诊断") || !tester.HasText("离线凭证就绪覆盖率") {
		t.Fatalf("expected Credentials sections, got: %v", tester.Texts())
	}
	snapPair("quota-creds")
}
