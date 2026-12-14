package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, gw *mobileGateway) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	if gw.fetchEndpoint == nil {
		gw.fetchEndpoint = srv.Host().RemoteBridgeEndpoint
	}

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		gw.applyConfig(init.Config)
		gw.mu.RLock()
		shouldStart := gw.cfg.Enabled
		gw.mu.RUnlock()
		if shouldStart {
			// Start asynchronously so plugin.init returns promptly even while probing Tailscale.
			go func() {
				if err := gw.Start(context.Background()); err == nil {
					_ = gw.DetectTailscale(context.Background())
				}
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
			gw.Stop()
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
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderMobileSyncView(req, gw.Status()), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			var toast *sdui.ToastMessage
			var copyText string

			switch {
			case ev.ActionID == "toggle_sync":
				if gw.Status().Running {
					gw.Stop()
					toast = sdui.ToastBi("已停止手机局域网同步服务", "Mobile LAN sync stopped", sdui.ToneNeutral)
				} else {
					if err := gw.Start(ctx); err != nil {
						toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					} else {
						toast = sdui.ToastBi("手机局域网同步服务已启动", "Mobile LAN sync started", sdui.ToneSuccess)
					}
				}

			case ev.ActionID == "toggle_qr":
				gw.ToggleQR()

			case ev.ActionID == "copy_url":
				st := gw.Status()
				if st.PairingURL != "" {
					copyText = st.PairingURL
					toast = sdui.ToastBi("已复制配对地址："+st.PairingURL, "Copied "+st.PairingURL, sdui.ToneSuccess)
				}

			case ev.ActionID == "refresh_code":
				code := gw.RefreshPairingCode()
				toast = sdui.ToastBi("已生成新配对码："+code, "New pairing code: "+code, sdui.ToneAccent)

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
					toast = sdui.ToastBi("已更新自定义同步地址", "Updated custom sync address", sdui.ToneSuccess)
				}

			case ev.ActionID == "clear_custom_url":
				_ = gw.SetCustomURL("")
				toast = sdui.ToastBi("已清除自定义同步地址", "Cleared custom sync address", sdui.ToneNeutral)

			case ev.ActionID == "apply_relay":
				rawURL, _ := ev.FormValues["relay_url"].(string)
				secret, _ := ev.FormValues["relay_secret"].(string)
				hostID, _ := ev.FormValues["relay_host_id"].(string)
				enabled := strings.TrimSpace(rawURL) != ""
				if err := gw.SetRelay(enabled, rawURL, secret, hostID); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					toast = sdui.ToastBi("已更新自建中转服务器配置", "Updated self-hosted Relay configuration", sdui.ToneSuccess)
				}

			case strings.HasPrefix(ev.ActionID, "route:"):
				gw.SetPreferredNetwork(strings.TrimPrefix(ev.ActionID, "route:"))

			case strings.HasPrefix(ev.ActionID, "revoke:"):
				id := strings.TrimPrefix(ev.ActionID, "revoke:")
				if ok, err := gw.RevokeDevice(id); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if ok {
					toast = sdui.ToastBi("已撤销设备授权："+id, "Revoked device "+id, sdui.ToneWarning)
				}
			}

			resp := renderMobileSyncView(sdui.ViewRequest{Kind: "settings", Route: "mobile"}, gw.Status())
			resp.Toast = toast
			resp.CopyText = copyText
			return resp, nil
		},
	)
	return srv
}

func renderMobileSyncView(req sdui.ViewRequest, st gatewayStatus) *sdui.UIResponse {
	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		if !st.Running {
			pill := sdui.StatusPillL("ms-footer-pill", sdui.Bi("手机同步 · 未开启", "Mobile Off"), sdui.ToneNeutral)
			return &sdui.UIResponse{Root: &pill}
		}
		pill := sdui.StatusPillL(
			"ms-footer-pill",
			sdui.Bi(fmt.Sprintf("手机同步 · %d 台", len(st.Devices)), fmt.Sprintf("Mobile · %d dev", len(st.Devices))),
			sdui.ToneSuccess,
		)
		return &sdui.UIResponse{Root: &pill}
	}

	statusText := sdui.Bi("未启动", "Offline")
	statusTone := sdui.ToneNeutral
	toggleLabel := sdui.Bi("启动同步服务", "Start Mobile Sync")
	if st.Running {
		statusText = sdui.Bi("运行中", "Listening")
		statusTone = sdui.ToneSuccess
		toggleLabel = sdui.Bi("停止同步服务", "Stop Mobile Sync")
	} else if st.LastError != "" {
		statusText = sdui.Bi("异常", "Error")
		statusTone = sdui.ToneDanger
	}

	qrBtnLabel := sdui.Bi("显示二维码", "Show QR")
	if st.ShowQR {
		qrBtnLabel = sdui.Bi("隐藏二维码", "Hide QR")
	}

	var activeURL any = sdui.Bi("尚未监听", "Not listening")
	if strings.TrimSpace(st.PairingURL) != "" {
		activeURL = strings.TrimSpace(st.PairingURL)
	}

	var listenCaption any = sdui.Bi("零外部端口暴露，按需开启", "Zero external ports open")
	if strings.TrimSpace(st.ListenAddr) != "" {
		listenCaption = strings.TrimSpace(st.ListenAddr)
	}

	lanActions := sdui.Row("ms-lan-actions", 6, "end", "center",
		sdui.ButtonL("ms-btn-toggle", toggleLabel, "primary", "toggle_sync"),
		sdui.ButtonL("ms-btn-qr", qrBtnLabel, "secondary", "toggle_qr"),
		sdui.ButtonL("ms-btn-copy", sdui.Bi("复制地址", "Copy URL"), "secondary", "copy_url"),
		sdui.ButtonL("ms-btn-refresh", sdui.Bi("刷新配对码", "Refresh Code"), "secondary", "refresh_code"),
	)
	lanActions.Props["fit_content"] = true
	lanActions.Props["wrap"] = true

	lanHdr := sdui.Row("ms-lan-hdr", 8, "between", "center",
		sdui.StatusPillL("ms-status-pill", statusText, statusTone),
		lanActions,
	)
	lanHdr.Props["wrap"] = true

	lanCardChildren := []sdui.UINode{
		lanHdr,
		sdui.KeyValueL("ms-kv-url", sdui.Bi("当前配对地址", "Active Pairing URL"), activeURL, true, sdui.ToneAccent, true),
		sdui.KeyValueL("ms-kv-code", sdui.Bi("一次性配对码", "One-Time Pairing Code"), nonEmptyOr(st.PairingCode, "—"), true, sdui.ToneSuccess, false),
	}
	if st.LastError != "" {
		lanCardChildren = append(lanCardChildren, sdui.TextL("ms-err-text", st.LastError, 12, "medium", false, sdui.ToneDanger))
	}
	if st.ShowQR && st.QRDataURI != "" {
		lanCardChildren = append(lanCardChildren,
			sdui.Image("ms-qr-img", st.QRDataURI, map[string]any{
				"alt":    "MyCode Mobile Pairing QR",
				"width":  210,
				"height": 210,
				"fit":    "contain",
			}, ""),
		)
	}

	var tsValue any = sdui.Bi("未检测到", "Not detected")
	tsTone := sdui.ToneNeutral
	if st.TailscaleURL != "" {
		tsValue = st.TailscaleURL
		tsTone = sdui.ToneSuccess
	}

	devRows := make([][]any, 0, len(st.Devices))
	for _, d := range st.Devices {
		pushCell := map[string]any{"text": sdui.Bi("未注册", "None"), "badge": true, "tone": string(sdui.ToneNeutral)}
		if d.HasAPNS || d.HasLiveToken {
			pushCell = map[string]any{"text": sdui.Bi("APNs 已就绪", "APNs Ready"), "badge": true, "tone": string(sdui.ToneSuccess)}
		}
		devRows = append(devRows, []any{
			map[string]any{"text": d.ID, "mono": true, "muted": true},
			map[string]any{"text": d.Name, "weight": "medium"},
			pushCell,
			map[string]any{"text": d.LastSeenAt.Format("01-02 15:04"), "mono": true, "muted": true},
		})
	}

	routeLabel := map[string]sdui.LocalizedText{
		"auto":      sdui.Bi("自动优选", "AUTO"),
		"lan":       sdui.Bi("局域网", "LAN"),
		"tailscale": sdui.Bi("Tailscale", "TAILSCALE"),
		"custom":    sdui.Bi("自定义转发", "CUSTOM"),
		"relay":     sdui.Bi("自建中转", "RELAY"),
	}[strings.ToLower(nonEmptyOr(st.PreferredNetwork, "auto"))]
	if len(routeLabel) == 0 {
		routeLabel = sdui.Bi(strings.ToUpper(nonEmptyOr(st.PreferredNetwork, "auto")), strings.ToUpper(nonEmptyOr(st.PreferredNetwork, "auto")))
	}

	var rootChildren []sdui.UINode
	if req.Kind != "settings" {
		rootChildren = append(rootChildren, sdui.PageHeader(
			"ms-hdr",
			sdui.Bi("手机远程同步与网关", "Mobile Sync & Remote Gateway"),
			sdui.Bi("隔离运行的 L2 远程网关，支持局域网扫码配对、Tailscale 内网穿透与自建中转服务器", "Isolated L2 sidecar gateway supporting LAN QR pairing, Tailscale, custom forwarding, and self-hosted relay"),
		))
	}
	rootChildren = append(rootChildren,
		sdui.Grid("ms-kpis", 3, 12,
			sdui.KpiL("ms-kpi-state", sdui.Bi("网关状态", "Gateway State"), statusText, listenCaption, statusTone),
			sdui.KpiL("ms-kpi-route", sdui.Bi("首选链路", "Active Route"), routeLabel, activeURL, sdui.ToneAccent),
			sdui.KpiL("ms-kpi-devs", sdui.Bi("已配对设备", "Paired Devices"), fmt.Sprintf("%d", len(st.Devices)), sdui.Bi("SHA-256 哈希令牌鉴权", "SHA-256 hashed bearer tokens"), sdui.ToneSuccess),
		),
		sdui.CardL(
			"ms-lan-card",
			sdui.Bi("局域网实时同步与扫码配对", "LAN Real-Time Sync & QR Pairing"),
			sdui.Bi("独立 Sidecar 仅在启用时监听，通过私有回环桥接主工作区状态", "Isolated L2 Sidecar reverse-proxying private loopback WorkspaceBackend"),
			statusText,
			statusTone,
			lanCardChildren...,
		),
		sdui.CardL(
			"ms-wan-card",
			sdui.Bi("外网穿透：Tailscale、端口转发与中转", "Tailscale, Custom Forwarding & Relay"),
			sdui.Bi("自动按优先级选择可用链路：自建中转 › 自定义转发 › Tailscale › 局域网", "Auto-selects Relay › Custom › Tailscale › LAN"),
			nil,
			"",
			sdui.Row("ms-ts-row", 8, "between", "center",
				sdui.KeyValuePill("ms-kv-ts", sdui.Bi("Tailscale 状态", "Tailscale"), tsValue, tsTone, false),
				sdui.ButtonL("ms-btn-ts", sdui.Bi("重新检测", "Re-detect"), "secondary", "detect_tailscale"),
			),
			sdui.Divider("ms-wan-div-1"),
			sdui.InputL("ms-in-custom", "custom_sync_url", sdui.Bi("自定义外部地址 / 端口转发", "Custom Address / Port Forwarding"), sdui.Bi("例如 https://home.example.com 或 1.2.3.4:18420", "https://home.example.com or 1.2.3.4:18420"), st.CustomURL),
			sdui.Row("ms-custom-btns", 8, "start", "center",
				sdui.ButtonL("ms-btn-custom-apply", sdui.Bi("应用地址", "Apply Address"), "secondary", "apply_custom_url"),
				sdui.ButtonL("ms-btn-custom-clear", sdui.Bi("清空", "Clear"), "ghost", "clear_custom_url"),
			),
			sdui.Divider("ms-wan-div-2"),
			sdui.InputL("ms-in-relay-url", "relay_url", sdui.Bi("自建中转服务器地址", "Self-Hosted Relay URL"), sdui.Bi("例如 https://relay.example.com", "https://relay.example.com"), st.RelayURL),
			sdui.Row("ms-relay-btns", 8, "start", "center",
				sdui.ButtonL("ms-btn-relay-apply", sdui.Bi("保存中转配置", "Save Relay"), "secondary", "apply_relay"),
			),
		),
		sdui.CardL(
			"ms-devices-card",
			sdui.Bi("已配对移动设备", "Paired Mobile Devices"),
			sdui.Bi("设备凭证以 0600 权限保存于本地 remote-devices.json", "Stored locally in remote-devices.json with 0600 permissions"),
			fmt.Sprintf("%d", len(st.Devices)),
			sdui.ToneNeutral,
			sdui.DataTableL(
				"ms-devices-table",
				[]any{
					sdui.Bi("设备 ID", "ID"),
					sdui.Bi("设备名称", "Device"),
					sdui.Bi("推送通道", "Push"),
					sdui.Bi("最近活跃", "Last Seen"),
				},
				devRows,
				map[string]any{
					"column_weights": []float64{1.1, 1.4, 0.9, 1.0},
					"column_aligns":  []string{"left", "left", "center", "right"},
					"empty_title":    sdui.Bi("暂未配对任何移动设备", "No paired mobile devices yet"),
					"empty_subtitle": sdui.Bi("点击上方「启动同步服务」后，在手机端 MyCode 扫码或输入配对码即可连接", "Start Mobile Sync above, then scan the QR code or enter the pairing code on your phone"),
				},
			),
		),
	)
	root := sdui.Column("ms-root", 16, rootChildren...)
	return &sdui.UIResponse{Root: &root}
}

func qrToggleLabel(showing bool) string {
	if showing {
		return "Hide QR"
	}
	return "Show QR"
}

func nonEmptyOr(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newMobileGateway(nil))
	_ = srv.Serve(context.Background())
}
