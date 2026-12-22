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
	if eng.kv == nil {
		eng.AttachKV(srv.Host())
	}

	srv.OnInit(func(ctx context.Context, init sidecar.InitParams) error {
		eng.applyConfig(init.Config)
		eng.LoadPersisted(ctx)
		eng.RefreshStatus(ctx)
		return nil
	})

	for _, action := range []string{"status", "tabs", "open", "navigate", "snapshot", "click", "type", "key", "scroll", "select", "read", "eval", "screenshot"} {
		act := action
		srv.Handle("browser."+act, func(ctx context.Context, params json.RawMessage) (any, error) {
			var p map[string]any
			if len(params) > 0 {
				_ = json.Unmarshal(params, &p)
			}
			return eng.Execute(ctx, act, p)
		})
	}

	srv.Handle("browser.activity", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p map[string]any
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return eng.activity(ctx, p)
	})

	srv.Handle("browser.policy.set", func(ctx context.Context, params json.RawMessage) (any, error) {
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
		_ = eng.savePersisted(ctx)
		return map[string]any{"origin": norm, "policy": p.Policy}, nil
	})

	srv.Handle("browser.policy.list", func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]any{"policies": eng.ListOriginPolicies()}, nil
	})

	srv.Handle("browser.settings.set", func(ctx context.Context, params json.RawMessage) (any, error) {
		var p struct {
			UserBrowserEnabled *bool  `json:"user_browser_enabled,omitempty"`
			HeadlessEnabled    *bool  `json:"headless_browser_enabled,omitempty"`
			AutoAllowSites     *bool  `json:"auto_allow_sites,omitempty"`
			RevokeSite         string `json:"revoke_site,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if p.UserBrowserEnabled != nil {
			eng.SetUserBrowserEnabled(*p.UserBrowserEnabled)
		}
		if p.HeadlessEnabled != nil {
			eng.SetHeadlessEnabled(*p.HeadlessEnabled)
		}
		if p.AutoAllowSites != nil {
			eng.SetAutoAllowSites(*p.AutoAllowSites)
		}
		if strings.TrimSpace(p.RevokeSite) != "" {
			_, _ = eng.SetOriginPolicy(p.RevokeSite, policyAsk)
		}
		_ = eng.savePersisted(ctx)
		return eng.RefreshStatus(ctx), nil
	})

	srv.Handle("browser.native_host.register", func(ctx context.Context, _ json.RawMessage) (any, error) {
		return eng.RegisterNativeHost(ctx)
	})

	srv.Handle("browser.extension.open_dir", func(ctx context.Context, _ json.RawMessage) (any, error) {
		dir, err := eng.OpenExtensionFolder(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"extension_dir": dir}, nil
	})

	srv.Handle("browser.self_test", func(ctx context.Context, _ json.RawMessage) (any, error) {
		ok, summary := eng.RunSelfTest(ctx)
		return map[string]any{"ok": ok, "summary": summary}, nil
	})

	srv.HandleComposerCommand(func(_ context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "browser" && req.Name != "browser-use" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "browser"},
			Toast:         sdui.ToastBi("已打开浏览器操作工作台", "Opened Browser Use workbench", sdui.ToneAccent),
		}, nil
	})

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			eng.LoadPersisted(ctx)
			eng.RefreshStatus(ctx)
			return renderBrowserView(ctx, req, eng), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			eng.LoadPersisted(ctx)
			viewReq := sdui.ViewRequest{ViewID: ev.ViewID}
			switch {
			case strings.HasPrefix(ev.ViewID, "settings:"):
				viewReq.Kind = "settings"
			case strings.HasPrefix(ev.ViewID, "inspector:"):
				viewReq.Kind = "inspector"
				viewReq.PanelID = "browser_panel"
			default:
				viewReq.Kind = "page"
				viewReq.Route = "browser"
			}

			switch {
			case ev.ActionID == "toggle_user_browser":
				eng.mu.RLock()
				cur := eng.cfg.UserBrowserEnabled
				eng.mu.RUnlock()
				next := !cur
				if v, ok := ev.FormValues["user_browser_enabled"].(bool); ok {
					next = v
				}
				eng.SetUserBrowserEnabled(next)
				_ = eng.savePersisted(ctx)
				st := eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if next && !st.ExtensionConnected {
					resp.Toast = sdui.ToastBi("已启用扩展通道，请确保已加载 MyCode Chrome 扩展并注册原生主机", "Chrome extension channel enabled — load extension & register Native Host below", sdui.ToneWarning)
				} else if next {
					resp.Toast = sdui.ToastBi("已启用「操作你的浏览器（Chrome 扩展）」", "Chrome extension control enabled", sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("已关闭 Chrome 扩展通道", "Chrome extension control disabled", sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "toggle_headless_browser":
				eng.mu.RLock()
				cur := eng.cfg.HeadlessEnabled
				eng.mu.RUnlock()
				next := !cur
				if v, ok := ev.FormValues["headless_browser_enabled"].(bool); ok {
					next = v
				}
				eng.SetHeadlessEnabled(next)
				_ = eng.savePersisted(ctx)
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if next {
					resp.Toast = sdui.ToastBi("已启用无头浏览器（Chromium）通道", "Headless Chromium enabled", sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("已关闭无头浏览器并回收托管实例", "Headless Chromium disabled", sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "toggle_auto_allow_sites":
				eng.mu.RLock()
				cur := eng.cfg.AutoAllowSites
				eng.mu.RUnlock()
				next := !cur
				if v, ok := ev.FormValues["auto_allow_sites"].(bool); ok {
					next = v
				}
				eng.SetAutoAllowSites(next)
				_ = eng.savePersisted(ctx)
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if next {
					resp.Toast = sdui.ToastBi("已开启自动允许常规网站访问（黑名单与高危协议仍拦截）", "Auto-allow enabled for standard http/https origins", sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("已切回站点白名单审批模式", "Switched back to per-origin approval", sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "refresh_status":
				st := eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				switch {
				case st.ExtensionConnected:
					resp.Toast = sdui.ToastBi("已刷新：Chrome 扩展在线连接中", "Refreshed: Chrome extension connected", sdui.ToneSuccess)
				case st.HeadlessReady:
					resp.Toast = sdui.ToastBi("已刷新：无头浏览器已就绪，扩展尚未连接", "Refreshed: Headless Chromium ready (extension not connected)", sdui.ToneAccent)
				default:
					resp.Toast = sdui.ToastBi("已刷新：请加载扩展并注册原生主机，或安装 Chrome/Chromium", "Refreshed: install extension or Chromium", sdui.ToneWarning)
				}
				return resp, nil

			case ev.ActionID == "open_extension_folder":
				dir, err := eng.OpenExtensionFolder(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已在访达中打开扩展目录："+dir, "Opened extension folder: "+dir, sdui.ToneAccent)
				}
				return resp, nil

			case ev.ActionID == "copy_extensions_url":
				resp := renderBrowserView(ctx, viewReq, eng)
				resp.CopyText = "chrome://extensions"
				resp.Toast = sdui.ToastBi("已复制 chrome://extensions — 请粘贴到 Chrome 地址栏并开启开发者模式加载", "Copied chrome://extensions — paste into Chrome and Load unpacked", sdui.ToneAccent)
				return resp, nil

			case ev.ActionID == "register_native_host":
				st, err := eng.RegisterNativeHost(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("已成功注册 %s 原生主机（%s）", nativeHostName, strings.Join(st.Browsers, " / ")),
						fmt.Sprintf("Registered %s Native Host for %s", nativeHostName, strings.Join(st.Browsers, ", ")),
						sdui.ToneSuccess,
					)
				}
				return resp, nil

			case ev.ActionID == "allow_origin":
				origin, _ := ev.FormValues["origin"].(string)
				norm, err := eng.SetOriginPolicy(origin, policyAllow)
				if err == nil {
					_ = eng.savePersisted(ctx)
				}
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已允许访问站点："+norm, "Allowed site "+norm, sdui.ToneSuccess)
				}
				return resp, nil

			case ev.ActionID == "deny_origin":
				origin, _ := ev.FormValues["origin"].(string)
				norm, err := eng.SetOriginPolicy(origin, policyDeny)
				if err == nil {
					_ = eng.savePersisted(ctx)
				}
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已禁止访问站点："+norm, "Blocked site "+norm, sdui.ToneWarning)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "revoke_origin:"):
				orig := strings.TrimPrefix(ev.ActionID, "revoke_origin:")
				norm, err := eng.SetOriginPolicy(orig, policyAsk)
				if err == nil {
					_ = eng.savePersisted(ctx)
				}
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已撤销站点规则："+norm, "Revoked site rule "+norm, sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "set_default_policy":
				idx := intParam(ev.FormValues, "default_policy_idx")
				switch idx {
				case 1:
					eng.SetDefaultPolicy(policyAllow)
				case 2:
					eng.SetDefaultPolicy(policyDeny)
				default:
					eng.SetDefaultPolicy(policyAsk)
				}
				_ = eng.savePersisted(ctx)
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已更新未知域名默认策略", "Updated default origin policy", sdui.ToneSuccess)
				return resp, nil

			case ev.ActionID == "save_advanced_config":
				extURL, _ := ev.FormValues["extension_bridge_url"].(string)
				cdpEP, _ := ev.FormValues["cdp_endpoint"].(string)
				extraIDs, _ := ev.FormValues["extra_extension_ids"].(string)
				eng.UpdateAdvancedConfig(extURL, cdpEP, extraIDs)
				_ = eng.savePersisted(ctx)
				if strings.TrimSpace(extraIDs) != "" && eng.CurrentStatus(ctx).NativeHost.Registered {
					_, _ = eng.RegisterNativeHost(ctx)
				} else {
					eng.RefreshStatus(ctx)
				}
				resp := renderBrowserView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已保存高级连接配置", "Saved advanced connection config", sdui.ToneSuccess)
				return resp, nil

			case ev.ActionID == "run_self_test":
				ok, summary := eng.RunSelfTest(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if ok {
					resp.Toast = sdui.ToastBi("自检通过："+summary, "Self-test passed: "+summary, sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("自检提示："+summary, "Self-test notice: "+summary, sdui.ToneWarning)
				}
				return resp, nil

			case ev.ActionID == "toggle_managed_headless":
				if _, running := eng.headless.RunningEndpoint(); running {
					eng.headless.Stop()
					eng.RefreshStatus(ctx)
					resp := renderBrowserView(ctx, viewReq, eng)
					resp.Toast = sdui.ToastBi("已停止托管无头浏览器实例", "Stopped managed headless browser", sdui.ToneNeutral)
					return resp, nil
				}
				ep, err := eng.headless.Start(ctx, eng.client)
				eng.RefreshStatus(ctx)
				resp := renderBrowserView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已启动托管无头浏览器："+ep, "Started managed headless Chromium: "+ep, sdui.ToneSuccess)
				}
				return resp, nil

			case ev.ActionID == "clear_audit":
				eng.ClearAudit()
				resp := renderBrowserView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已清空浏览器操作审计记录", "Cleared browser audit log", sdui.ToneNeutral)
				return resp, nil

			case ev.ActionID == "open_workbench":
				resp := renderBrowserView(ctx, viewReq, eng)
				resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: pluginID, Route: "browser"}
				return resp, nil
			}
			return renderBrowserView(ctx, viewReq, eng), nil
		},
	)
	return srv
}

func main() {
	for _, arg := range os.Args[1:] {
		if arg == nativeHostFlag {
			addr := os.Getenv("MYCODE_BROWSER_BRIDGE_ADDR")
			_ = runNativeHostBridge(context.Background(), os.Stdin, os.Stdout, addr)
			return
		}
	}
	eng := newBrowserEngine()
	defer eng.Close()
	srv := buildServer(os.Stdin, os.Stdout, eng)
	_ = srv.Serve(context.Background())
}
