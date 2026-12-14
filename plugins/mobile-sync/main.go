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
					toast = &sdui.ToastMessage{Text: "Mobile LAN sync stopped", Tone: sdui.ToneNeutral}
				} else {
					if err := gw.Start(ctx); err != nil {
						toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					} else {
						toast = &sdui.ToastMessage{Text: "Mobile LAN sync started", Tone: sdui.ToneSuccess}
					}
				}

			case ev.ActionID == "toggle_qr":
				gw.ToggleQR()

			case ev.ActionID == "copy_url":
				st := gw.Status()
				if st.PairingURL != "" {
					copyText = st.PairingURL
					toast = &sdui.ToastMessage{Text: "Copied " + st.PairingURL, Tone: sdui.ToneSuccess}
				}

			case ev.ActionID == "refresh_code":
				code := gw.RefreshPairingCode()
				toast = &sdui.ToastMessage{Text: "New pairing code: " + code, Tone: sdui.ToneAccent}

			case ev.ActionID == "detect_tailscale":
				ts := gw.DetectTailscale(ctx)
				if ts != "" {
					toast = &sdui.ToastMessage{Text: "Tailscale detected: " + ts, Tone: sdui.ToneSuccess}
				} else {
					toast = &sdui.ToastMessage{Text: "Tailscale not detected on this host", Tone: sdui.ToneNeutral}
				}

			case ev.ActionID == "apply_custom_url":
				raw, _ := ev.FormValues["custom_sync_url"].(string)
				if err := gw.SetCustomURL(raw); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					toast = &sdui.ToastMessage{Text: "Updated custom sync address", Tone: sdui.ToneSuccess}
				}

			case ev.ActionID == "clear_custom_url":
				_ = gw.SetCustomURL("")
				toast = &sdui.ToastMessage{Text: "Cleared custom sync address", Tone: sdui.ToneNeutral}

			case ev.ActionID == "apply_relay":
				rawURL, _ := ev.FormValues["relay_url"].(string)
				secret, _ := ev.FormValues["relay_secret"].(string)
				hostID, _ := ev.FormValues["relay_host_id"].(string)
				enabled := strings.TrimSpace(rawURL) != ""
				if err := gw.SetRelay(enabled, rawURL, secret, hostID); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					toast = &sdui.ToastMessage{Text: "Updated self-hosted Relay configuration", Tone: sdui.ToneSuccess}
				}

			case strings.HasPrefix(ev.ActionID, "route:"):
				gw.SetPreferredNetwork(strings.TrimPrefix(ev.ActionID, "route:"))

			case strings.HasPrefix(ev.ActionID, "revoke:"):
				id := strings.TrimPrefix(ev.ActionID, "revoke:")
				if ok, err := gw.RevokeDevice(id); err != nil {
					toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if ok {
					toast = &sdui.ToastMessage{Text: "Revoked device " + id, Tone: sdui.ToneWarning}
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
			pill := sdui.StatusPill("ms-footer-pill", "Mobile Off", sdui.ToneNeutral)
			return &sdui.UIResponse{Root: &pill}
		}
		pill := sdui.StatusPill("ms-footer-pill", fmt.Sprintf("Mobile · %d dev", len(st.Devices)), sdui.ToneSuccess)
		return &sdui.UIResponse{Root: &pill}
	}

	statusText := "Offline"
	statusTone := sdui.ToneNeutral
	toggleLabel := "Start Mobile Sync"
	if st.Running {
		statusText = "Listening"
		statusTone = sdui.ToneSuccess
		toggleLabel = "Stop Mobile Sync"
	} else if st.LastError != "" {
		statusText = "Error"
		statusTone = sdui.ToneDanger
	}

	lanCardChildren := []sdui.UINode{
		sdui.Row("ms-lan-hdr", 8, "between", "center",
			sdui.StatusPill("ms-status-pill", statusText, statusTone),
			sdui.Row("ms-lan-actions", 6, "end", "center",
				sdui.Button("ms-btn-toggle", toggleLabel, "primary", "toggle_sync"),
				sdui.Button("ms-btn-qr", qrToggleLabel(st.ShowQR), "secondary", "toggle_qr"),
				sdui.Button("ms-btn-copy", "Copy URL", "secondary", "copy_url"),
				sdui.Button("ms-btn-refresh", "Refresh Code", "secondary", "refresh_code"),
			),
		),
		sdui.KeyValueRow("ms-kv-url", "Active Pairing URL", nonEmptyOr(st.PairingURL, "Not listening"), true, sdui.ToneAccent),
		sdui.KeyValueRow("ms-kv-code", "One-Time Pairing Code", nonEmptyOr(st.PairingCode, "-"), true, sdui.ToneSuccess),
	}
	if st.LastError != "" {
		lanCardChildren = append(lanCardChildren, sdui.Text("ms-err-text", st.LastError, 11.5, false))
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

	tsValue := "Not detected"
	tsTone := sdui.ToneNeutral
	if st.TailscaleURL != "" {
		tsValue = st.TailscaleURL
		tsTone = sdui.ToneSuccess
	}

	devRows := make([][]string, 0, len(st.Devices))
	for _, d := range st.Devices {
		push := "None"
		if d.HasAPNS || d.HasLiveToken {
			push = "APNs Ready"
		}
		devRows = append(devRows, []string{d.ID, d.Name, push, d.LastSeenAt.Format("01-02 15:04")})
	}
	if len(devRows) == 0 {
		devRows = append(devRows, []string{"-", "No paired mobile devices yet", "-", "-"})
	}

	root := sdui.Column("ms-root", 14,
		sdui.Text("ms-title", "Mobile Sync & Remote Gateway", 15, false),
		sdui.Grid("ms-kpis", 3, 10,
			sdui.KpiMetric("ms-kpi-state", "Gateway State", statusText, nonEmptyOr(st.ListenAddr, "Zero external ports open"), statusTone),
			sdui.KpiMetric("ms-kpi-route", "Active Route", strings.ToUpper(nonEmptyOr(st.PreferredNetwork, "auto")), nonEmptyOr(st.PairingURL, "-"), sdui.ToneAccent),
			sdui.KpiMetric("ms-kpi-devs", "Paired Devices", fmt.Sprintf("%d", len(st.Devices)), "SHA-256 hashed bearer tokens", sdui.ToneSuccess),
		),
		sdui.Card("ms-lan-card", "LAN Real-Time Sync & QR Pairing", "Isolated L2 Sidecar reverse-proxying private loopback WorkspaceBackend", lanCardChildren...),
		sdui.Card("ms-wan-card", "Tailscale, Custom Forwarding & Relay", "Auto-selects Relay -> Custom -> Tailscale -> LAN",
			sdui.Row("ms-ts-row", 8, "between", "center",
				sdui.KeyValueRow("ms-kv-ts", "Tailscale", tsValue, true, tsTone),
				sdui.Button("ms-btn-ts", "Re-detect", "secondary", "detect_tailscale"),
			),
			sdui.Input("ms-in-custom", "custom_sync_url", "Custom Address / Port Forwarding", "https://home.example.com or 1.2.3.4:18420", st.CustomURL),
			sdui.Row("ms-custom-btns", 6, "start", "center",
				sdui.Button("ms-btn-custom-apply", "Apply Address", "secondary", "apply_custom_url"),
				sdui.Button("ms-btn-custom-clear", "Clear", "secondary", "clear_custom_url"),
			),
			sdui.Input("ms-in-relay-url", "relay_url", "Self-Hosted Relay URL", "https://relay.example.com", st.RelayURL),
			sdui.Button("ms-btn-relay-apply", "Save Relay", "secondary", "apply_relay"),
		),
		sdui.Card("ms-devices-card", "Paired Mobile Devices", "Stored in remote-devices.json with 0600 permissions",
			sdui.DataTable("ms-devices-table", []string{"ID", "Device", "Push", "Last Seen"}, devRows),
		),
	)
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
