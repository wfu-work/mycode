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

func buildServer(in io.Reader, out io.Writer, ctrl *computerController) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		ctrl.applyConfig(init.Config)
		return nil
	})

	for _, action := range []string{"apps", "state", "open", "click", "type", "key", "scroll", "drag", "steps"} {
		act := action
		srv.Handle("computer."+act, func(ctx context.Context, params json.RawMessage) (any, error) {
			var p map[string]any
			if len(params) > 0 {
				_ = json.Unmarshal(params, &p)
			}
			return ctrl.Execute(ctx, act, p)
		})
	}

	srv.Handle("computer.policy.set", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			App    string    `json:"app"`
			Policy appPolicy `json:"policy"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		key, err := ctrl.SetAppPolicy(p.App, p.Policy)
		if err != nil {
			return nil, err
		}
		return map[string]any{"app": key, "policy": p.Policy}, nil
	})

	srv.Handle("computer.policy.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"policies": ctrl.ListPolicies()}, nil
	})

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "desktop" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-computer-use-macos", Route: "computer-use"},
			Toast:         &sdui.ToastMessage{Text: "Opened macOS Computer Use control panel", Tone: sdui.ToneAccent},
		}, nil
	})

	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderComputerView(ctrl), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			switch ev.ActionID {
			case "toggle_kill_switch":
				ctrl.mu.RLock()
				cur := ctrl.enabled
				ctrl.mu.RUnlock()
				ctrl.SetEnabled(!cur)
				resp := renderComputerView(ctrl)
				msg := "Desktop control enabled"
				tone := sdui.ToneSuccess
				if cur {
					msg = "Kill switch engaged — desktop actions paused"
					tone = sdui.ToneWarning
				}
				resp.Toast = &sdui.ToastMessage{Text: msg, Tone: tone}
				return resp, nil

			case "allow_app":
				appName, _ := ev.FormValues["app"].(string)
				key, err := ctrl.SetAppPolicy(appName, appPolicyAllow)
				resp := renderComputerView(ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = &sdui.ToastMessage{Text: "Authorized app: " + key, Tone: sdui.ToneSuccess}
				}
				return resp, nil

			case "deny_app":
				appName, _ := ev.FormValues["app"].(string)
				key, err := ctrl.SetAppPolicy(appName, appPolicyDeny)
				resp := renderComputerView(ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = &sdui.ToastMessage{Text: "Denied app: " + key, Tone: sdui.ToneWarning}
				}
				return resp, nil
			}
			return renderComputerView(ctrl), nil
		},
	)
	return srv
}

func renderComputerView(ctrl *computerController) *sdui.UIResponse {
	ctrl.mu.RLock()
	enabled := ctrl.enabled
	platform := ctrl.platform
	ctrl.mu.RUnlock()

	policies := ctrl.ListPolicies()
	audit := ctrl.recentAudit(15)

	polRows := make([][]string, 0, len(policies))
	for _, k := range sortedAppKeys(policies) {
		polRows = append(polRows, []string{k, strings.ToUpper(string(policies[k]))})
	}
	if len(polRows) == 0 {
		polRows = append(polRows, []string{"(fail-closed default)", "ASK / DENY"})
	}

	auditRows := make([][]string, 0, len(audit))
	for _, a := range audit {
		auditRows = append(auditRows, []string{a.Timestamp.Format("15:04:05"), a.Action, a.App, a.Status, a.Detail})
	}
	if len(auditRows) == 0 {
		auditRows = append(auditRows, []string{"-", "ready", "-", "idle", "Awaiting authorized action"})
	}

	statusLabel := "ACTIVE"
	statusTone := sdui.ToneSuccess
	killBtnLabel := "Pause (Kill Switch)"
	if !enabled {
		statusLabel = "PAUSED"
		statusTone = sdui.ToneWarning
		killBtnLabel = "Resume Control"
	}

	root := sdui.Column("cu-root", 14,
		sdui.Row("cu-hdr", 8, "between", "center",
			sdui.Text("cu-title", "macOS Computer Use (Zero-CGO Sidecar)", 15, false),
			sdui.Button("cu-kill-btn", killBtnLabel, "secondary", "toggle_kill_switch"),
		),
		sdui.Grid("cu-kpis", 3, 10,
			sdui.KpiMetric("cu-kpi-state", "Control State", statusLabel, "Platform: "+platform, statusTone),
			sdui.KpiMetric("cu-kpi-apps", "Per-App Rules", fmt.Sprintf("%d", len(policies)), "Sensitive apps hard-guarded", sdui.ToneAccent),
			sdui.KpiMetric("cu-kpi-cache", "App Cache TTL", "15s", "Fail-closed Accessibility gate", sdui.ToneNeutral),
		),
		sdui.Card("cu-policy-card", "Per-App Authorization Matrix", "Grant or revoke control per macOS app name or Bundle ID",
			sdui.Input("cu-in-app", "app", "App Name or Bundle ID", "Safari or com.apple.Safari", ""),
			sdui.Row("cu-pol-btns", 8, "start", "center",
				sdui.Button("cu-btn-allow", "Authorize App", "primary", "allow_app"),
				sdui.Button("cu-btn-deny", "Deny App", "secondary", "deny_app"),
			),
			sdui.DataTable("cu-pol-table", []string{"Application", "Policy"}, polRows),
		),
		sdui.Card("cu-audit-card", "Action Audit Trail", "apps · state · open · click · type · key · scroll · drag · steps",
			sdui.DataTable("cu-audit-table", []string{"Time", "Action", "App", "Status", "Detail"}, auditRows),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newComputerController())
	_ = srv.Serve(context.Background())
}
