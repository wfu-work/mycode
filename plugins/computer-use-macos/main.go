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
	if ctrl.kv == nil {
		ctrl.AttachKV(srv.Host())
	}

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		ctrl.applyConfig(init.Config)
		ctrl.LoadPersisted(ctx)
		ctrl.CheckPermissions(false)
		return nil
	})

	for _, action := range []string{"permissions", "apps", "state", "screenshot", "wait", "open", "click", "type", "key", "scroll", "drag", "steps"} {
		act := action
		srv.Handle("computer."+act, func(ctx context.Context, params json.RawMessage) (any, error) {
			var p map[string]any
			if len(params) > 0 {
				_ = json.Unmarshal(params, &p)
			}
			return ctrl.Execute(ctx, act, p)
		})
	}

	srv.Handle("computer.policy.set", func(ctx context.Context, params json.RawMessage) (any, error) {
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
		_ = ctrl.savePersisted(ctx)
		return map[string]any{"app": key, "policy": p.Policy}, nil
	})

	srv.Handle("computer.policy.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"policies": ctrl.ListPolicies()}, nil
	})

	srv.Handle("computer.settings.set", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Enabled            *bool  `json:"enabled,omitempty"`
			AutoAllowApps      *bool  `json:"auto_allow_apps,omitempty"`
			AllowSensitiveApps *bool  `json:"allow_sensitive_apps,omitempty"`
			RevokeApp          string `json:"revoke_app,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if p.Enabled != nil {
			ctrl.SetEnabled(*p.Enabled)
		}
		if p.AutoAllowApps != nil {
			ctrl.SetAutoAllowApps(*p.AutoAllowApps)
		}
		if p.AllowSensitiveApps != nil {
			ctrl.SetAllowSensitiveApps(*p.AllowSensitiveApps)
		}
		if strings.TrimSpace(p.RevokeApp) != "" {
			_, _ = ctrl.SetAppPolicy(p.RevokeApp, appPolicyAsk)
		}
		_ = ctrl.savePersisted(ctx)
		return ctrl.Execute(ctx, "permissions", nil)
	})

	srv.Handle("computer.open_system_settings", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			Pane string `json:"pane"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &p)
		}
		if err := ctrl.OpenSystemSettings(ctx, p.Pane); err != nil {
			return nil, err
		}
		return map[string]any{"opened": p.Pane}, nil
	})

	srv.Handle("computer.self_test", func(ctx context.Context, _ json.RawMessage) (any, error) {
		ok, summary := ctrl.RunSelfTest(ctx)
		return map[string]any{"ok": ok, "summary": summary}, nil
	})

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "computer" && req.Name != "desktop" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "computer-use"},
			Toast:         sdui.ToastBi("已打开 macOS 电脑控制工作台", "Opened macOS Computer Use workbench", sdui.ToneAccent),
		}, nil
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			ctrl.LoadPersisted(ctx)
			ctrl.CheckPermissions(false)
			return renderComputerView(req, ctrl), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			ctrl.LoadPersisted(ctx)
			viewReq := sdui.ViewRequest{ViewID: ev.ViewID}
			if strings.HasPrefix(ev.ViewID, "settings:") {
				viewReq.Kind = "settings"
			} else {
				viewReq.Kind = "page"
				viewReq.Route = "computer-use"
			}

			switch {
			case ev.ActionID == "toggle_enabled" || ev.ActionID == "toggle_kill_switch":
				ctrl.mu.RLock()
				cur := ctrl.enabled
				ctrl.mu.RUnlock()
				next := !cur
				if v, ok := ev.FormValues["enabled"].(bool); ok && ev.ActionID == "toggle_enabled" {
					next = v
				}
				ctrl.SetEnabled(next)
				_ = ctrl.savePersisted(ctx)
				resp := renderComputerView(viewReq, ctrl)
				if !next {
					resp.Toast = sdui.ToastBi("已暂停电脑控制（全局急停已生效）", "Computer Use paused (kill switch active)", sdui.ToneWarning)
				} else {
					perms := ctrl.CurrentPermissions()
					if perms.Supported && !perms.Ready() {
						resp.Toast = sdui.ToastBi("已启用电脑控制，请确保下方 macOS 系统权限已开启", "Computer Use enabled — please grant macOS permissions below", sdui.ToneWarning)
					} else {
						resp.Toast = sdui.ToastBi("已启用 macOS 电脑控制", "macOS Computer Use enabled", sdui.ToneSuccess)
					}
				}
				return resp, nil

			case ev.ActionID == "toggle_auto_allow":
				ctrl.mu.RLock()
				cur := ctrl.autoAllowApps
				ctrl.mu.RUnlock()
				next := !cur
				if v, ok := ev.FormValues["auto_allow_apps"].(bool); ok {
					next = v
				}
				ctrl.SetAutoAllowApps(next)
				_ = ctrl.savePersisted(ctx)
				resp := renderComputerView(viewReq, ctrl)
				if next {
					resp.Toast = sdui.ToastBi("已开启自动允许常规桌面应用（敏感应用仍受硬拦截保护）", "Auto-allow enabled for non-sensitive apps (sensitive apps stay guarded)", sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("已切回逐应用白名单授权模式", "Switched back to explicit per-app approval", sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "toggle_allow_sensitive":
				ctrl.mu.RLock()
				cur := ctrl.allowSensitiveApps
				ctrl.mu.RUnlock()
				next := !cur
				if v, ok := ev.FormValues["allow_sensitive_apps"].(bool); ok {
					next = v
				}
				ctrl.SetAllowSensitiveApps(next)
				_ = ctrl.savePersisted(ctx)
				resp := renderComputerView(viewReq, ctrl)
				if next {
					resp.Toast = sdui.ToastBi("已允许手动授权敏感应用（仍需显式加入白名单）", "Manual authorization of sensitive apps unlocked", sdui.ToneWarning)
				} else {
					resp.Toast = sdui.ToastBi("已恢复敏感系统/密码应用强制硬拦截", "Sensitive-app hard guardrail re-enabled", sdui.ToneSuccess)
				}
				return resp, nil

			case ev.ActionID == "check_permissions":
				perms := ctrl.CheckPermissions(false)
				resp := renderComputerView(viewReq, ctrl)
				switch {
				case !perms.Supported:
					resp.Toast = sdui.ToastBi("当前非 macOS 系统，电脑控制不可用", "Computer Use requires macOS", sdui.ToneWarning)
				case perms.Ready():
					resp.Toast = sdui.ToastBi("辅助功能与录屏权限均已就绪", "Accessibility & Screen Recording permissions are ready", sdui.ToneSuccess)
				case !perms.Accessibility && !perms.ScreenRecording:
					resp.Toast = sdui.ToastBi("尚未开启辅助功能与录屏权限，请点击「前往开启」", "Accessibility & Screen Recording not yet granted", sdui.ToneWarning)
				case !perms.Accessibility:
					resp.Toast = sdui.ToastBi("缺少「辅助功能」权限，请前往系统设置开启", "Missing Accessibility permission", sdui.ToneWarning)
				default:
					resp.Toast = sdui.ToastBi("缺少「录屏与系统录音」权限，请前往系统设置开启", "Missing Screen Recording permission", sdui.ToneWarning)
				}
				return resp, nil

			case ev.ActionID == "open_perm_accessibility":
				err := ctrl.OpenSystemSettings(ctx, "accessibility")
				resp := renderComputerView(viewReq, ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已打开「系统设置 › 辅助功能」，开启后点击「检测权限」刷新", "Opened System Settings › Accessibility — click Check Permissions once enabled", sdui.ToneAccent)
				}
				return resp, nil

			case ev.ActionID == "open_perm_screen":
				err := ctrl.OpenSystemSettings(ctx, "screen_recording")
				resp := renderComputerView(viewReq, ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已打开「系统设置 › 录屏与系统录音」，开启后点击「检测权限」刷新", "Opened System Settings › Screen Recording — click Check Permissions once enabled", sdui.ToneAccent)
				}
				return resp, nil

			case ev.ActionID == "scan_running_apps":
				apps, _, err := ctrl.ListApps(ctx, true)
				resp := renderComputerView(viewReq, ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi(fmt.Sprintf("已扫描到 %d 个运行中的桌面应用", len(apps)), fmt.Sprintf("Discovered %d running desktop apps", len(apps)), sdui.ToneSuccess)
				}
				return resp, nil

			case ev.ActionID == "allow_app" || strings.HasPrefix(ev.ActionID, "allow_app:"):
				appName := strings.TrimPrefix(ev.ActionID, "allow_app:")
				if ev.ActionID == "allow_app" {
					appName, _ = ev.FormValues["app"].(string)
				}
				key, err := ctrl.SetAppPolicy(appName, appPolicyAllow)
				if err == nil {
					_ = ctrl.savePersisted(ctx)
				}
				resp := renderComputerView(viewReq, ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已允许控制应用："+key, "Authorized app: "+key, sdui.ToneSuccess)
				}
				return resp, nil

			case ev.ActionID == "deny_app" || strings.HasPrefix(ev.ActionID, "deny_app:"):
				appName := strings.TrimPrefix(ev.ActionID, "deny_app:")
				if ev.ActionID == "deny_app" {
					appName, _ = ev.FormValues["app"].(string)
				}
				key, err := ctrl.SetAppPolicy(appName, appPolicyDeny)
				if err == nil {
					_ = ctrl.savePersisted(ctx)
				}
				resp := renderComputerView(viewReq, ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已禁止控制应用："+key, "Denied app: "+key, sdui.ToneWarning)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "revoke_app:"):
				appName := strings.TrimPrefix(ev.ActionID, "revoke_app:")
				key, err := ctrl.SetAppPolicy(appName, appPolicyAsk)
				if err == nil {
					_ = ctrl.savePersisted(ctx)
				}
				resp := renderComputerView(viewReq, ctrl)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已撤销应用规则："+key, "Revoked rule for "+key, sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "run_self_test":
				ok, summary := ctrl.RunSelfTest(ctx)
				resp := renderComputerView(viewReq, ctrl)
				if ok {
					resp.Toast = sdui.ToastBi("自检通过："+summary, "Self-test passed: "+summary, sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("自检发现待处理项："+summary, "Self-test warning: "+summary, sdui.ToneWarning)
				}
				return resp, nil

			case ev.ActionID == "clear_audit":
				ctrl.ClearAudit()
				resp := renderComputerView(viewReq, ctrl)
				resp.Toast = sdui.ToastBi("已清空桌面操作审计记录", "Cleared audit trail", sdui.ToneNeutral)
				return resp, nil

			case ev.ActionID == "open_workbench":
				resp := renderComputerView(viewReq, ctrl)
				resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: pluginID, Route: "computer-use"}
				return resp, nil
			}
			return renderComputerView(viewReq, ctrl), nil
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newComputerController())
	_ = srv.Serve(context.Background())
}
