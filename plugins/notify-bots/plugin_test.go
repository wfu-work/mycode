package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/plugintest"
	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestNotifyBotsAll4PlatformsAndUICompliance(t *testing.T) {
	plugintest.ValidateManifestFile(t, "manifest.json")

	var (
		mu       sync.Mutex
		received = map[string]map[string]any{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		received[r.URL.Path] = body
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	impl := newNotifyPlugin()
	impl.client = srv.Client()
	impl.allowCustomHosts = true
	impl.applyConfig(map[string]any{
		"feishu_webhook":           srv.URL + "/feishu",
		"dingtalk_webhook":         srv.URL + "/dingtalk",
		"slack_webhook":            srv.URL + "/slack",
		"discord_webhook":          srv.URL + "/discord",
		"notify_on_turn_completed": true,
		"notify_on_pr":             true,
	})

	h := plugintest.StartPipeHarness(t, "mycode-notify-bots", func(in io.Reader, out io.Writer) *sidecar.Server {
		s := buildServer(in, out, impl)
		// Preserve our preconfigured test webhooks when plugin.init sends empty config.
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
	if received["/dingtalk"]["msgtype"] != "markdown" {
		t.Fatalf("expected DingTalk markdown payload, got %+v", received["/dingtalk"])
	}
	if _, ok := received["/slack"]["blocks"]; !ok {
		t.Fatalf("expected Slack Block Kit payload, got %+v", received["/slack"])
	}
	if _, ok := received["/discord"]["embeds"]; !ok {
		t.Fatalf("expected Discord embed payload, got %+v", received["/discord"])
	}
	mu.Unlock()

	plugintest.RunUICompliance(t, h, sdui.ViewRequest{ViewID: "settings:channels", Kind: "settings", Route: "channels"})
}
