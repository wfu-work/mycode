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

func buildServer(in io.Reader, out io.Writer, eng *browserEngine) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	srv.OnInit(func(_ context.Context, init sidecar.InitParams) error {
		eng.applyConfig(init.Config)
		return nil
	})

	for _, action := range []string{"tabs", "open", "navigate", "snapshot", "click", "type", "key", "scroll", "select", "read", "eval", "screenshot"} {
		act := action
		srv.Handle("browser."+act, func(ctx context.Context, params json.RawMessage) (any, error) {
			var p map[string]any
			if len(params) > 0 {
				_ = json.Unmarshal(params, &p)
			}
			return eng.Execute(ctx, act, p)
		})
	}

	srv.Handle("browser.policy.set", func(_ context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Origin string       `json:"origin"`
			Policy originPolicy `json:"policy"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		norm, err := eng.SetOriginPolicy(p.Origin, p.Policy)
		if err != nil {
			return nil, err
		}
		return map[string]any{"origin": norm, "policy": p.Policy}, nil
	})

	srv.Handle("browser.policy.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"policies": eng.ListOriginPolicies()}, nil
	})

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "browser-use" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: "mycode-browser-use", Route: "browser"},
			Toast:         &sdui.ToastMessage{Text: "Opened Browser Use Automation panel", Tone: sdui.ToneAccent},
		}, nil
	})

	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderBrowserView(req, eng), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			switch ev.ActionID {
			case "allow_origin":
				origin, _ := ev.FormValues["origin"].(string)
				norm, err := eng.SetOriginPolicy(origin, policyAllow)
				resp := renderBrowserView(sdui.ViewRequest{Kind: "page", Route: "browser"}, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = &sdui.ToastMessage{Text: "Allowed origin " + norm, Tone: sdui.ToneSuccess}
				}
				return resp, nil
			case "deny_origin":
				origin, _ := ev.FormValues["origin"].(string)
				norm, err := eng.SetOriginPolicy(origin, policyDeny)
				resp := renderBrowserView(sdui.ViewRequest{Kind: "page", Route: "browser"}, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = &sdui.ToastMessage{Text: "Blocked origin " + norm, Tone: sdui.ToneWarning}
				}
				return resp, nil
			}
			return renderBrowserView(sdui.ViewRequest{Kind: "page", Route: "browser"}, eng), nil
		},
	)
	return srv
}

func renderBrowserView(req sdui.ViewRequest, eng *browserEngine) *sdui.UIResponse {
	eng.mu.RLock()
	mode := eng.cfg.Mode
	defPol := eng.cfg.DefaultPolicy
	cdpEP := eng.cfg.CDPEndpoint
	extEP := eng.cfg.ExtensionURL
	eng.mu.RUnlock()

	policies := eng.ListOriginPolicies()
	audit := eng.recentAudit(15)

	polRows := make([][]string, 0, len(policies))
	for _, origin := range sortedOrigins(policies) {
		polRows = append(polRows, []string{origin, strings.ToUpper(string(policies[origin]))})
	}
	if len(polRows) == 0 {
		polRows = append(polRows, []string{"(none)", string(defPol)})
	}

	if req.Kind == "inspector" {
		root := sdui.Column("browser-insp-root", 10,
			sdui.KpiMetric("b-insp-mode", "Backend Mode", strings.ToUpper(string(mode)), "Extension -> CDP fallback", sdui.ToneAccent),
			sdui.Card("b-insp-pol", "Origin Policies", fmt.Sprintf("Default: %s", defPol),
				sdui.DataTable("b-insp-table", []string{"Origin", "Policy"}, polRows),
			),
		)
		return &sdui.UIResponse{Root: &root}
	}

	auditRows := make([][]string, 0, len(audit))
	for _, a := range audit {
		auditRows = append(auditRows, []string{a.Timestamp.Format("15:04:05"), a.Mode, a.Action, a.Origin, a.Status})
	}
	if len(auditRows) == 0 {
		auditRows = append(auditRows, []string{"-", string(mode), "ready", "-", "idle"})
	}

	root := sdui.Column("browser-page-root", 14,
		sdui.Text("browser-title", "Browser Use Automation Engine", 15, false),
		sdui.Grid("browser-kpis", 3, 10,
			sdui.KpiMetric("b-kpi-mode", "Execution Mode", strings.ToUpper(string(mode)), "auto · user · headless", sdui.ToneAccent),
			sdui.KpiMetric("b-kpi-origins", "Origin Rules", fmt.Sprintf("%d", len(policies)), "Default: "+string(defPol), sdui.ToneSuccess),
			sdui.KpiMetric("b-kpi-audit", "Audited Actions", fmt.Sprintf("%d", len(audit)), "tabs · snapshot · click · type", sdui.ToneNeutral),
		),
		sdui.Card("browser-endpoints", "Connected Backends", "Auto mode prefers live browser extension and falls back to headless CDP",
			sdui.KeyValueRow("b-kv-ext", "Extension Bridge", extEP, true, sdui.ToneNeutral),
			sdui.KeyValueRow("b-kv-cdp", "Headless CDP", cdpEP, true, sdui.ToneNeutral),
		),
		sdui.Card("browser-policy-card", "Per-Origin Approval Policy", "Unsafe schemes (file://, chrome://) are always blocked",
			sdui.Input("b-in-origin", "origin", "Origin URL", "https://staging.example.com", ""),
			sdui.Row("b-pol-btns", 8, "start", "center",
				sdui.Button("b-btn-allow", "Allow Origin", "primary", "allow_origin"),
				sdui.Button("b-btn-deny", "Deny Origin", "secondary", "deny_origin"),
			),
			sdui.DataTable("b-pol-table", []string{"Origin", "Decision"}, polRows),
		),
		sdui.Card("browser-audit-card", "Recent Browser Actions", "Full security & automation audit trail",
			sdui.DataTable("b-audit-table", []string{"Time", "Mode", "Action", "Origin", "Status"}, auditRows),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newBrowserEngine())
	_ = srv.Serve(context.Background())
}
