package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type memKV struct {
	mu   sync.Mutex
	data map[string][]byte
}

func newMemKV() *memKV { return &memKV{data: map[string][]byte{}} }

func (m *memKV) KVGet(_ context.Context, col, key string) ([]byte, int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[col+"|"+key]
	return v, 1, ok, nil
}

func (m *memKV) KVPut(_ context.Context, col, key string, val []byte, _ *int64, _ int64) (int64, error) {
	m.mu.Lock()
	m.data[col+"|"+key] = append([]byte(nil), val...)
	m.mu.Unlock()
	return 1, nil
}

func TestNotifyBotsAll5PlatformsSigningFiltersAndUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	var (
		mu          sync.Mutex
		received    = map[string]map[string]any{}
		dingQueries = map[string]string{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		received[r.URL.Path] = body
		if r.URL.Path == "/dingtalk" {
			dingQueries["timestamp"] = r.URL.Query().Get("timestamp")
			dingQueries["sign"] = r.URL.Query().Get("sign")
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"errcode":0}`))
	}))
	defer srv.Close()

	impl := newNotifyPlugin()
	impl.kv = newMemKV()
	impl.client = srv.Client()
	impl.allowCustomHosts = true
	impl.applyConfig(map[string]any{
		"feishu_webhook":           srv.URL + "/feishu",
		"dingtalk_webhook":         srv.URL + "/dingtalk",
		"wecom_webhook":            srv.URL + "/wecom",
		"slack_webhook":            srv.URL + "/slack",
		"discord_webhook":          srv.URL + "/discord",
		"notify_on_turn_completed": true,
		"notify_on_pr":             true,
	})
	// Attach HMAC signing secrets to Feishu & DingTalk
	fs := impl.channels[channelFeishu]
	fs.Secret = "feishu-sec-123"
	impl.channels[channelFeishu] = fs
	dt := impl.channels[channelDingTalk]
	dt.Secret = "SEC-ding-456"
	impl.channels[channelDingTalk] = dt

	h := plugintest.StartPipeHarness(t, "mycode-notify-bots", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, impl)
		s.OnInit(nil)
		return s
	})

	var dec sidecar.HookDecision
	if err := h.Call("workspace.hook", sidecar.HookRequest{
		Stage:    "on_turn_completed",
		RepoName: "acme/api-server",
		Branch:   "feat/rate-limit",
		Provider: "claude",
		Outcome:  "completed",
	}, &dec); err != nil {
		t.Fatalf("workspace.hook on_turn_completed: %v", err)
	}
	if !dec.Allow {
		t.Fatal("expected Allow=true from notify-bots hook")
	}

	mu.Lock()
	if received["/feishu"]["msg_type"] != "interactive" {
		t.Fatalf("expected Feishu interactive card, got %+v", received["/feishu"])
	}
	if received["/feishu"]["sign"] == "" || received["/feishu"]["timestamp"] == "" {
		t.Fatalf("expected Feishu HMAC timestamp & sign, got %+v", received["/feishu"])
	}
	if received["/dingtalk"]["msgtype"] != "markdown" {
		t.Fatalf("expected DingTalk markdown payload, got %+v", received["/dingtalk"])
	}
	if dingQueries["timestamp"] == "" || dingQueries["sign"] == "" {
		t.Fatalf("expected DingTalk signed query params, got %+v", dingQueries)
	}
	if received["/wecom"]["msgtype"] != "markdown" {
		t.Fatalf("expected WeCom markdown payload, got %+v", received["/wecom"])
	}
	if _, ok := received["/slack"]["blocks"]; !ok {
		t.Fatalf("expected Slack Block Kit payload, got %+v", received["/slack"])
	}
	if _, ok := received["/discord"]["embeds"]; !ok {
		t.Fatalf("expected Discord embed payload, got %+v", received["/discord"])
	}
	mu.Unlock()

	// Verify URL masking hides secret tokens while retaining host
	if masked := maskWebhookURL("https://open.feishu.cn/open-apis/bot/v2/hook/abcdef123456"); !strings.Contains(masked, "open.feishu.cn") || strings.Contains(masked, "abcdef") || !strings.HasSuffix(masked, "3456") {
		t.Fatalf("unexpected masked URL: %q", masked)
	}

	// Verify compliance on initial render + full SDUI interactive lifecycle across all 3 tabs.
	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:channels", Kind: "settings", Route: "channels"})

	ctx := context.Background()
	events := []sdui.UIEvent{
		{ViewID: "settings:channels", ActionID: "select_channel:dingtalk"},
		{ViewID: "settings:channels", ActionID: "edit_channel:dingtalk"},
		{ViewID: "settings:channels", ActionID: "save_and_test:dingtalk", FormValues: map[string]any{"nb_url_dingtalk": srv.URL + "/dingtalk", "nb_sec_dingtalk": "SEC-updated", "nb_en_dingtalk": true}},
		{ViewID: "settings:channels", ActionID: "toggle_channel:dingtalk"},
		{ViewID: "settings:channels", ActionID: "toggle_channel:dingtalk"},
		{ViewID: "settings:channels", ActionID: "test_channel:wecom"},
		{ViewID: "settings:channels", ActionID: "select_channel:slack"},
		{ViewID: "settings:channels", ActionID: "remove_channel:slack"},
		{ViewID: "settings:channels", ActionID: "save_channel:slack", FormValues: map[string]any{"nb_url_slack": srv.URL + "/slack", "nb_en_slack": true}},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"nb_active_tab": 1.0}},
		{ViewID: "settings:channels", ActionID: "save_triggers", FormValues: map[string]any{"trig_on_turn": true, "trig_only_err": true, "trig_on_pr": true, "trig_prefix": "[Prod]", "trig_repos": "mycode"}},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"nb_active_tab": 2.0}},
		{ViewID: "settings:channels", ActionID: "clear_history"},
		{ViewID: "settings:channels", ActionID: "switch_tab", FormValues: map[string]any{"nb_active_tab": 0.0}},
	}
	for _, ev := range events {
		resp := impl.handleUIEvent(ctx, ev)
		if resp == nil || resp.Root == nil {
			t.Fatalf("nil SDUI response for %q", ev.ActionID)
		}
		if err := sdui.ValidateTree(resp.Root); err != nil {
			t.Fatalf("ValidateTree failed for %q: %v", ev.ActionID, err)
		}
	}

	// Verify KV persistence reloads cleanly in a brand-new plugin instance.
	reloaded := newNotifyPlugin()
	reloaded.kv = impl.kv
	reloaded.loadPersisted(ctx)
	if !reloaded.triggers.OnlyOnError || reloaded.triggers.TitlePrefix != "[Prod]" || reloaded.triggers.RepoFilter != "mycode" {
		t.Fatalf("expected persisted triggers reloaded cleanly, got %+v", reloaded.triggers)
	}
	if len(reloaded.channels) != 5 {
		t.Fatalf("expected 5 persisted channels, got %d", len(reloaded.channels))
	}
}
