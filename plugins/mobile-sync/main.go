package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, gw *mobileGateway) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	gw.preview = func(ctx context.Context, req previewRequest) (previewResult, error) {
		var result previewResult
		err := srv.Host().Call(ctx, "host.remote.view", req, &result)
		return result, err
	}
	srv.Handle("preview.devices", func(_ context.Context, _ json.RawMessage) (any, error) {
		gw.mu.RLock()
		auth := gw.auth
		gw.mu.RUnlock()
		var devices []map[string]string
		if auth != nil {
			for _, d := range auth.ListDevices() {
				devices = append(devices, map[string]string{"id": d.ID, "name": d.Name})
			}
		}
		return devices, nil
	})
	if gw.fetchEndpoint == nil {
		gw.fetchEndpoint = srv.Host().RemoteBridgeEndpoint
	}

	var uiMu sync.Mutex
	activeTab := 0

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		if strings.TrimSpace(init.WorkDir) != "" {
			gw.setStateDir(init.WorkDir)
			gw.loadPersistedState()
		}
		if slices.Contains(init.Permissions, "net.http_outbound") {
			gw.mu.Lock()
			gw.readPushSettings = srv.Host().ConfigGet
			gw.mu.Unlock()
		}
		gw.applyConfig(init.Config)
		gw.mu.RLock()
		shouldStartLAN := gw.cfg.Enabled
		shouldStartRelay := gw.cfg.RelayEnabled && strings.TrimSpace(gw.cfg.RelayURL) != "" && gw.effectiveRelaySecretLocked() != ""
		gw.mu.RUnlock()
		if shouldStartLAN {
			// Start asynchronously so plugin.init returns promptly even while probing Tailscale.
			go func() {
				if err := gw.Start(context.Background()); err == nil {
					_ = gw.DetectTailscale(context.Background())
				}
			}()
		}
		if shouldStartRelay {
			go func() {
				_ = gw.StartRelay(context.Background())
			}()
		}
		return nil
	})
	srv.OnShutdown(func() {
		gw.Stop()
	})

	srv.Handle("mobile.status", func(_ context.Context, _ json.RawMessage) (any, error) {
		return gw.Status(), nil
	})

	srv.Handle("mobile.toggle", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if p.Enabled {
			if err := gw.Start(ctx); err != nil {
				return nil, err
			}
		} else {
			gw.StopLAN()
		}
		return gw.Status(), nil
	})

	srv.Handle("mobile.relay_pair", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			RelayURL string `json:"relay_url"`
			Code     string `json:"code"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if _, err := gw.PairWithCode(ctx, p.RelayURL, p.Code); err != nil {
			return nil, err
		}
		return gw.Status(), nil
	})

	srv.Handle("mobile.relay_oauth", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			RelayURL string `json:"relay_url"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		sess, err := gw.StartOAuthConnect(ctx, p.RelayURL)
		if err != nil {
			return nil, err
		}
		return map[string]any{"auth_url": sess.AuthURL, "status": gw.Status()}, nil
	})

	srv.Handle("mobile.relay_toggle", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if p.Enabled {
			if err := gw.StartRelay(ctx); err != nil {
				return nil, err
			}
		} else {
			gw.StopRelay()
		}
		return gw.Status(), nil
	})

	srv.Handle("mobile.refresh_code", func(_ context.Context, _ json.RawMessage) (any, error) {
		gw.RefreshPairingCode()
		return gw.Status(), nil
	})

	srv.Handle("mobile.detect_tailscale", func(ctx context.Context, _ json.RawMessage) (any, error) {
		gw.DetectTailscale(ctx)
		return gw.Status(), nil
	})

	srv.Handle("mobile.set_custom_url", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if err := gw.SetCustomURL(p.URL); err != nil {
			return nil, err
		}
		return gw.Status(), nil
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			uiMu.Lock()
			tab := activeTab
			uiMu.Unlock()
			if tab == 2 && req.Kind != "slot" {
				_, _ = gw.pushService(ctx)
			}
			return renderMobileSyncView(req, gw.Status(), tab), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			var toast *sdui.ToastMessage
			var copyText string

			switch {
			case ev.ActionID == "switch_tab":
				if idx, ok := parseEventInt(ev.FormValues["ms_tab"]); ok && idx >= 0 && idx <= 2 {
					uiMu.Lock()
					activeTab = idx
					uiMu.Unlock()
				}

			case strings.HasPrefix(ev.ActionID, "go_tab:"):
				switch strings.TrimPrefix(ev.ActionID, "go_tab:") {
				case "0":
					uiMu.Lock()
					activeTab = 0
					uiMu.Unlock()
				case "1":
					uiMu.Lock()
					activeTab = 1
					uiMu.Unlock()
				case "2":
					uiMu.Lock()
					activeTab = 2
					uiMu.Unlock()
				}

			case ev.ActionID == "toggle_sync":
				if gw.Status().Running {
					gw.StopLAN()
					gw.savePersistedState()
					toast = sdui.ToastBi("已停止手机局域网同步服务", "Mobile LAN sync stopped", sdui.ToneNeutral)
				} else {
					if err := gw.Start(ctx); err != nil {
						toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					} else {
						gw.savePersistedState()
						toast = sdui.ToastBi("手机局域网同步服务已启动", "Mobile LAN sync started", sdui.ToneSuccess)
					}
				}

			case ev.ActionID == "toggle_qr":
				gw.ToggleQR()

			case ev.ActionID == "copy_url":
				st := gw.Status()
				if st.PairingURL != "" {
					copyText = st.PairingURL
					toast = sdui.ToastBi("已复制连接地址："+st.PairingURL, "Copied "+st.PairingURL, sdui.ToneSuccess)
				} else {
					toast = sdui.ToastBi("暂无可用连接地址，请先启动局域网或连接中转", "No active connection URL yet", sdui.ToneWarning)
				}

			case ev.ActionID == "copy_code":
				st := gw.Status()
				if st.PairingCode != "" {
					copyText = st.PairingCode
					toast = sdui.ToastBi("已复制本机解锁码："+st.PairingCode, "Copied unlock code: "+st.PairingCode, sdui.ToneSuccess)
				} else {
					toast = sdui.ToastBi("请先启动局域网同步或连接中转以生成解锁码", "Start LAN sync or Relay first to generate an unlock code", sdui.ToneWarning)
				}

			case ev.ActionID == "copy_uri":
				st := gw.Status()
				if st.PairingURI != "" {
					copyText = st.PairingURI
					toast = sdui.ToastBi("已复制配对链接", "Copied pairing URI", sdui.ToneSuccess)
				}

			case ev.ActionID == "copy_relay_url":
				st := gw.Status()
				target := st.RelayURL
				if target == "" {
					target = st.RelayServerURL
				}
				if target != "" {
					copyText = target
					toast = sdui.ToastBi("已复制中转入口："+target, "Copied relay URL: "+target, sdui.ToneSuccess)
				}

			case ev.ActionID == "refresh_code":
				code := gw.RefreshPairingCode()
				if code != "" {
					toast = sdui.ToastBi("已生成新解锁码："+code, "New unlock code: "+code, sdui.ToneAccent)
				} else {
					toast = sdui.ToastBi("请先启动局域网同步或连接中转", "Start LAN sync or Relay first", sdui.ToneWarning)
				}

			case ev.ActionID == "detect_tailscale":
				ts := gw.DetectTailscale(ctx)
				if ts != "" {
					toast = sdui.ToastBi("已检测到 Tailscale："+ts, "Tailscale detected: "+ts, sdui.ToneSuccess)
				} else {
					toast = sdui.ToastBi("当前主机未检测到 Tailscale", "Tailscale not detected on this host", sdui.ToneNeutral)
				}

			case ev.ActionID == "apply_custom_url":
				raw, _ := ev.FormValues["custom_sync_url"].(string)
				if err := gw.SetCustomURL(raw); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					gw.savePersistedState()
					toast = sdui.ToastBi("已更新自定义外部地址", "Updated custom external address", sdui.ToneSuccess)
				}

			case ev.ActionID == "clear_custom_url":
				_ = gw.SetCustomURL("")
				gw.savePersistedState()
				toast = sdui.ToastBi("已清除自定义外部地址", "Cleared custom external address", sdui.ToneNeutral)

			case ev.ActionID == "apply_listen_addr":
				rawAddr, _ := ev.FormValues["listen_addr"].(string)
				if err := gw.SetListenAddr(ctx, rawAddr); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					toast = sdui.ToastBi("已更新局域网监听地址", "Updated LAN listen address", sdui.ToneSuccess)
				}

			case ev.ActionID == "apply_relay":
				rawURL, _ := ev.FormValues["relay_url"].(string)
				secret, _ := ev.FormValues["relay_secret"].(string)
				hostID, _ := ev.FormValues["relay_host_id"].(string)
				enabled := strings.TrimSpace(rawURL) != ""
				if err := gw.SetRelay(enabled, rawURL, secret, hostID); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					gw.savePersistedState()
					if enabled && gw.effectiveRelaySecret() != "" {
						if err := gw.StartRelay(ctx); err != nil {
							toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
						} else {
							toast = sdui.ToastBi("已保存并启动自建中转隧道", "Saved & started self-hosted Relay tunnel", sdui.ToneSuccess)
						}
					} else {
						if !enabled {
							gw.StopRelay()
						}
						toast = sdui.ToastBi("已更新自建中转服务器配置", "Updated self-hosted Relay configuration", sdui.ToneSuccess)
					}
				}

			case ev.ActionID == "pair_relay_code":
				rawURL, _ := ev.FormValues["relay_url"].(string)
				pairCode, _ := ev.FormValues["relay_pair_code"].(string)
				if res, err := gw.PairWithCode(ctx, rawURL, pairCode); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					toast = sdui.ToastBi("已绑定中转服务器并建立隧道："+res.RelayHostID, "Paired & connected to relay: "+res.RelayHostID, sdui.ToneSuccess)
				}

			case ev.ActionID == "oauth_relay":
				rawURL, _ := ev.FormValues["relay_url"].(string)
				if _, err := gw.StartOAuthConnect(ctx, rawURL); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					toast = sdui.ToastBi("已在浏览器打开授权页，请在浏览器中确认接入", "Opened browser authorization page — confirm in browser", sdui.ToneAccent)
				}

			case ev.ActionID == "toggle_relay":
				if gw.Status().RelayRunning || gw.Status().RelayState == "connecting" || gw.Status().RelayState == "reconnecting" {
					gw.StopRelay()
					gw.savePersistedState()
					toast = sdui.ToastBi("已断开自建中转隧道", "Disconnected self-hosted Relay tunnel", sdui.ToneNeutral)
				} else if err := gw.StartRelay(ctx); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					gw.savePersistedState()
					toast = sdui.ToastBi("正在连接自建中转服务器…", "Connecting to self-hosted Relay…", sdui.ToneSuccess)
				}

			case ev.ActionID == "toggle_telemetry":
				next := !gw.Status().TelemetryEnabled
				gw.SetTelemetryEnabled(next)
				gw.savePersistedState()
				if next {
					toast = sdui.ToastBi("已开启 Token 用量统计上报（仅上报纯数字聚合桶）", "Enabled Token usage rollup reporting (metadata-only)", sdui.ToneSuccess)
				} else {
					toast = sdui.ToastBi("已暂停向中转服务器上报 Token 统计", "Paused Token usage rollup reporting", sdui.ToneNeutral)
				}

			case ev.ActionID == "sync_telemetry_now":
				if err := gw.SyncTelemetryNow(ctx); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneWarning}
				} else {
					st := gw.Status()
					toast = sdui.ToastBi(
						fmt.Sprintf("已同步 %d 个 Token 统计桶至 MyCode Server", st.TelemetryBuckets),
						fmt.Sprintf("Synced %d token rollup buckets to MyCode Server", st.TelemetryBuckets),
						sdui.ToneSuccess,
					)
				}

			case ev.ActionID == "pick_route":
				routes := []string{"auto", "relay", "custom", "tailscale", "lan"}
				if idx, ok := parseEventInt(ev.FormValues["ms_route"]); ok && idx >= 0 && idx < len(routes) {
					gw.SetPreferredNetwork(routes[idx])
					gw.savePersistedState()
					toast = sdui.ToastBi("已切换首选连接链路", "Updated preferred connection route", sdui.ToneSuccess)
				}

			case strings.HasPrefix(ev.ActionID, "route:"):
				gw.SetPreferredNetwork(strings.TrimPrefix(ev.ActionID, "route:"))
				gw.savePersistedState()

			case strings.HasPrefix(ev.ActionID, "mypush_test:"):
				key, tone := "testQueued", sdui.ToneSuccess
				if err := gw.testPush(ctx, strings.TrimPrefix(ev.ActionID, "mypush_test:")); err != nil {
					key, tone = "testFailed", sdui.ToneWarning
				}
				text := pushLabels[key]
				toast = &sdui.ToastMessage{Text: text["en"], TextI18n: text, Tone: tone}
			case strings.HasPrefix(ev.ActionID, "revoke:"):
				id := strings.TrimPrefix(ev.ActionID, "revoke:")
				if ok, err := gw.RevokeDevice(id); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if ok {
					toast = sdui.ToastBi("已撤销设备授权："+id, "Revoked device "+id, sdui.ToneWarning)
				}
			}

			uiMu.Lock()
			tab := activeTab
			uiMu.Unlock()
			if tab == 2 {
				_, _ = gw.pushService(ctx)
			}
			resp := renderMobileSyncView(sdui.ViewRequest{Kind: "settings", Route: "mobile"}, gw.Status(), tab)
			resp.Toast = toast
			resp.CopyText = copyText
			return resp, nil
		},
	)
	return srv
}

func parseEventInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case float32:
		return int(n), true
	default:
		return 0, false
	}
}

func (g *mobileGateway) effectiveRelaySecret() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.effectiveRelaySecretLocked()
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newMobileGateway(nil))
	_ = srv.Serve(context.Background())
}
