package sidecar

import (
	"context"
	"strings"
	"testing"
	"time"

	"mycode/internal/contract/plugin"
)

func TestBuildSanitizedEnvAllowlistAndBlockedSecrets(t *testing.T) {
	hostEnv := []string{
		"PATH=/usr/local/bin:/usr/bin",
		"HOME=/Users/dev",
		"TMPDIR=/tmp",
		"LANG=en_US.UTF-8",
		"HTTPS_PROXY=http://proxy.internal:8080",
		"ANTHROPIC_API_KEY=sk-ant-secret-123",
		"OPENAI_API_KEY=sk-openai-secret-456",
		"AWS_SECRET_ACCESS_KEY=aws-secret-789",
		"GITHUB_TOKEN=ghp_supersecret",
		"SSH_AUTH_SOCK=/tmp/ssh-agent.sock",
		"MYCODE_PLUGIN_SECRETS_KEY=00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		"MYCODE_RELAY_SECRET=relay-secret-xyz",
		"MYCODE_SECRET_CUSTOM=topsecret",
		"CUSTOM_ALLOWED=allow-me",
	}

	toMap := func(env []string) map[string]string {
		m := make(map[string]string, len(env))
		for _, kv := range env {
			if k, v, ok := strings.Cut(kv, "="); ok {
				m[k] = v
			}
		}
		return m
	}

	// 1. Standard non-agent.provider sidecar: strict allowlist only.
	stdEnv := toMap(BuildSanitizedEnv(hostEnv, ProcessSpec{
		PluginID:   "ui-widget",
		Manifest:   plugin.Manifest{Version: "1.2.3"},
		AllowedEnv: []string{"CUSTOM_ALLOWED", "MYCODE_PLUGIN_SECRETS_KEY"},
		Env:        []string{"PLUGIN_MODE=strict"},
	}))
	for _, want := range []string{"PATH", "HOME", "TMPDIR", "LANG", "HTTPS_PROXY", "CUSTOM_ALLOWED", "MYCODE_PLUGIN_ID", "MYCODE_PLUGIN_VERSION", "PLUGIN_MODE"} {
		if _, ok := stdEnv[want]; !ok {
			t.Fatalf("expected allowlisted env %q in standard sidecar env", want)
		}
	}
	for _, forbidden := range []string{
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
		"GITHUB_TOKEN",
		"SSH_AUTH_SOCK",
		"MYCODE_PLUGIN_SECRETS_KEY",
		"MYCODE_RELAY_SECRET",
		"MYCODE_SECRET_CUSTOM",
	} {
		if v, leaked := stdEnv[forbidden]; leaked {
			t.Fatalf("sensitive host env %q leaked into standard sidecar (val=%q)", forbidden, v)
		}
	}
	if stdEnv["MYCODE_PLUGIN_ID"] != "ui-widget" || stdEnv["MYCODE_PLUGIN_VERSION"] != "1.2.3" {
		t.Fatalf("unexpected plugin identity env: %+v", stdEnv)
	}

	// 1b. ssh.remote sidecar: explicitly allowlisted SSH_AUTH_SOCK passes through while
	// unrelated developer API keys and MyCode internal secrets remain strictly stripped.
	sshEnv := toMap(BuildSanitizedEnv(hostEnv, ProcessSpec{
		PluginID:   "mycode-ssh-remote",
		Manifest:   plugin.Manifest{Version: "1.0.0"},
		AllowedEnv: []string{"SSH_AUTH_SOCK", "SSH_ASKPASS"},
	}))
	if sshEnv["SSH_AUTH_SOCK"] != "/tmp/ssh-agent.sock" {
		t.Fatalf("expected allowlisted SSH_AUTH_SOCK for ssh.remote sidecar, got %q", sshEnv["SSH_AUTH_SOCK"])
	}
	for _, forbidden := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GITHUB_TOKEN", "MYCODE_PLUGIN_SECRETS_KEY", "MYCODE_RELAY_SECRET"} {
		if v, leaked := sshEnv[forbidden]; leaked {
			t.Fatalf("unrelated secret %q leaked into ssh.remote sidecar (val=%q)", forbidden, v)
		}
	}

	// 2. agent.provider sidecar: inherits user shell keys, STILL strips MyCode's own internal secrets.
	agentEnv := toMap(BuildSanitizedEnv(hostEnv, ProcessSpec{
		PluginID:       "agent-custom",
		InheritHostEnv: true,
	}))
	if agentEnv["ANTHROPIC_API_KEY"] != "sk-ant-secret-123" || agentEnv["OPENAI_API_KEY"] != "sk-openai-secret-456" {
		t.Fatalf("expected agent.provider sidecar to inherit CLI provider keys")
	}
	for _, alwaysBlocked := range []string{"MYCODE_PLUGIN_SECRETS_KEY", "MYCODE_RELAY_SECRET", "MYCODE_SECRET_CUSTOM"} {
		if v, leaked := agentEnv[alwaysBlocked]; leaked {
			t.Fatalf("MyCode internal secret %q leaked even into agent.provider sidecar (val=%q)", alwaysBlocked, v)
		}
	}
}

func TestSidecarLiveProcessEnvIsolation(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-live-isolation-test")
	t.Setenv("GITHUB_TOKEN", "ghp_live_isolation_test")
	t.Setenv("MYCODE_PLUGIN_SECRETS_KEY", "deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	t.Setenv("MYCODE_RELAY_SECRET", "relay-live-isolation-test")

	ctx := context.Background()
	sup := NewSupervisor(Config{
		ReadinessTimeout: 5 * time.Second,
		DrainTimeout:     2 * time.Second,
		Callbacks:        &fakeCallbacks{},
	})
	defer sup.StopAll(ctx)

	// Standard UI/hook plugin must NOT see host secrets.
	stdProc, err := sup.Start(ctx, helperSpec("std-ui-plugin", "ok", []plugin.Permission{plugin.PermUISlot}))
	if err != nil {
		t.Fatalf("Start standard sidecar: %v", err)
	}
	var stdGot map[string]string
	if err := stdProc.Call(ctx, "test.env", map[string]any{}, &stdGot); err != nil {
		t.Fatalf("Call test.env on standard sidecar: %v", err)
	}
	for _, forbidden := range []string{"ANTHROPIC_API_KEY", "GITHUB_TOKEN", "MYCODE_PLUGIN_SECRETS_KEY", "MYCODE_RELAY_SECRET"} {
		if _, leaked := stdGot[forbidden]; leaked {
			t.Fatalf("live standard sidecar process saw forbidden env %q", forbidden)
		}
	}
	if stdGot["MYCODE_PLUGIN_ID"] != "std-ui-plugin" {
		t.Fatalf("expected MYCODE_PLUGIN_ID=std-ui-plugin, got %q", stdGot["MYCODE_PLUGIN_ID"])
	}

	// agent.provider plugin inherits ANTHROPIC_API_KEY, but STILL never sees MYCODE_* secrets.
	agentSpec := helperSpec("agent-provider-plugin", "ok", []plugin.Permission{plugin.PermAgentProvider})
	agentSpec.InheritHostEnv = true
	agentProc, err := sup.Start(ctx, agentSpec)
	if err != nil {
		t.Fatalf("Start agent.provider sidecar: %v", err)
	}
	var agentGot map[string]string
	if err := agentProc.Call(ctx, "test.env", map[string]any{}, &agentGot); err != nil {
		t.Fatalf("Call test.env on agent sidecar: %v", err)
	}
	if agentGot["ANTHROPIC_API_KEY"] != "sk-ant-live-isolation-test" {
		t.Fatalf("expected agent.provider sidecar to see ANTHROPIC_API_KEY, got %q", agentGot["ANTHROPIC_API_KEY"])
	}
	for _, blocked := range []string{"MYCODE_PLUGIN_SECRETS_KEY", "MYCODE_RELAY_SECRET"} {
		if _, leaked := agentGot[blocked]; leaked {
			t.Fatalf("live agent.provider sidecar saw blocked internal env %q", blocked)
		}
	}
}
