package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func buildServer(in io.Reader, out io.Writer, eng *sshEngine) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	if eng.kv == nil {
		eng.AttachKV(srv.Host())
	}

	srv.OnInit(func(ctx context.Context, _ sidecar.InitParams) error {
		eng.LoadPersisted(ctx)
		eng.RefreshLocalEnv(ctx, false)
		return nil
	})

	srv.OnShutdown(func() {
		eng.Close()
	})

	// JSON-RPC programmatic API for tools/automation.
	srv.Handle("ssh.status", func(ctx context.Context, _ json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		return eng.Snapshot(ctx), nil
	})

	srv.Handle("ssh.hosts.list", func(ctx context.Context, _ json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		snap := eng.Snapshot(ctx)
		return map[string]any{"hosts": snap.Hosts, "active_tunnels": snap.ActiveTunnels}, nil
	})

	srv.Handle("ssh.hosts.upsert", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var entry HostEntry
		if err := json.Unmarshal(params, &entry); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return eng.UpsertHost(ctx, entry)
	})

	srv.Handle("ssh.hosts.remove", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return map[string]any{"removed": eng.RemoveHost(ctx, p.ID)}, nil
	})

	srv.Handle("ssh.config.import", func(ctx context.Context, _ json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		added, total, err := eng.ImportSSHConfig(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"added": added, "total": total}, nil
	})

	srv.Handle("ssh.probe", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return eng.ProbeHost(ctx, p.ID)
	})

	srv.Handle("ssh.tunnel.add", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			HostID string          `json:"host_id"`
			Rule   PortForwardRule `json:"rule"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return eng.AddPortForward(ctx, p.HostID, p.Rule)
	})

	srv.Handle("ssh.tunnel.toggle", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			HostID string `json:"host_id"`
			RuleID string `json:"rule_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		st, running, err := eng.TogglePortForward(ctx, p.HostID, p.RuleID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"running": running, "status": st}, nil
	})

	srv.Handle("ssh.serve.deploy", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			HostID      string `json:"host_id"`
			LocalBinary string `json:"local_binary,omitempty"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		return eng.DeployServe(ctx, p.HostID, p.LocalBinary)
	})

	srv.Handle("ssh.serve.start", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			HostID string `json:"host_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		pid, err := eng.StartServe(ctx, p.HostID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"pid": pid}, nil
	})

	srv.Handle("ssh.serve.stop", func(ctx context.Context, params json.RawMessage) (any, error) {
		eng.LoadPersisted(ctx)
		var p struct {
			HostID string `json:"host_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &sidecar.RPCError{Code: sidecar.CodeInvalidParams, Message: err.Error()}
		}
		if err := eng.StopServe(ctx, p.HostID); err != nil {
			return nil, err
		}
		return map[string]any{"stopped": true}, nil
	})

	// Composer /ssh slash command.
	srv.HandleComposerCommand(func(ctx context.Context, req sidecar.ComposerCommandInvokeRequest) (*sidecar.ComposerCommandInvokeResponse, error) {
		if req.Name != "ssh" {
			return &sidecar.ComposerCommandInvokeResponse{Handled: false}, nil
		}
		eng.LoadPersisted(ctx)
		args := strings.TrimSpace(req.Args)
		fields := strings.Fields(args)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "probe") {
			eng.mu.RLock()
			h := eng.findHostByQueryLocked(fields[1])
			var hid, hname string
			if h != nil {
				hid, hname = h.ID, h.Name
			}
			eng.mu.RUnlock()
			if hid != "" {
				res, _ := eng.ProbeHost(ctx, hid)
				toast := sdui.ToastBi("探测失败："+res.Error, "Probe failed: "+res.Error, sdui.ToneDanger)
				if res.Reachable {
					toast = sdui.ToastBi(
						fmt.Sprintf("%s 在线（%s/%s · %dms）", hname, res.OS, res.Arch, res.LatencyMs),
						fmt.Sprintf("%s online (%s/%s · %dms)", hname, res.OS, res.Arch, res.LatencyMs),
						sdui.ToneSuccess,
					)
				}
				return &sidecar.ComposerCommandInvokeResponse{
					Handled:       true,
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "ssh-remote"},
					Toast:         toast,
				}, nil
			}
		}
		return &sidecar.ComposerCommandInvokeResponse{
			Handled:       true,
			OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "ssh-remote"},
			Toast:         sdui.ToastBi("已打开 SSH 远程开发工作台", "Opened SSH Remote Dev workbench", sdui.ToneAccent),
		}, nil
	})

	// Composer @ssh mention provider.
	srv.HandleMentions(
		func(ctx context.Context, req sidecar.MentionSearchRequest) ([]sidecar.MentionItem, error) {
			eng.LoadPersisted(ctx)
			return eng.SearchMentions(req.Query, req.Limit), nil
		},
		func(ctx context.Context, req sidecar.MentionResolveRequest) (*sidecar.MentionResolveResponse, error) {
			eng.LoadPersisted(ctx)
			key := strings.TrimSpace(req.ID)
			if key == "" {
				key = strings.TrimPrefix(strings.TrimSpace(req.Token), "@ssh:")
			}
			return eng.ResolveMention(key)
		},
	)

	// Arc SDUI render & event handlers (Settings Tab, Full-Page Workbench, Right Sidebar Inspector).
	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			eng.LoadPersisted(ctx)
			return renderSSHView(ctx, req, eng), nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			eng.LoadPersisted(ctx)
			viewReq := sdui.ViewRequest{ViewID: ev.ViewID}
			switch {
			case strings.HasPrefix(ev.ViewID, "settings:"):
				viewReq.Kind = "settings"
			case strings.HasPrefix(ev.ViewID, "inspector:"):
				viewReq.Kind = "inspector"
				viewReq.PanelID = "ssh_panel"
			default:
				viewReq.Kind = "page"
				viewReq.Route = "ssh-remote"
			}

			switch {
			case ev.ActionID == "refresh_env":
				env := eng.RefreshLocalEnv(ctx, true)
				resp := renderSSHView(ctx, viewReq, eng)
				if env.AgentAvailable {
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("已刷新本机环境：SSH Agent 已加载 %d 把密钥", env.AgentKeyCount),
						fmt.Sprintf("Refreshed: SSH Agent has %d key(s) loaded", env.AgentKeyCount),
						sdui.ToneSuccess,
					)
				} else {
					resp.Toast = sdui.ToastBi("已刷新本机 SSH 环境", "Refreshed local SSH environment", sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "set_preferred_terminal":
				termOpts := []string{"auto", "ghostty", "iterm", "warp", "terminal"}
				idx := parseIntDefault(ev.FormValues["preferred_terminal_idx"], 0)
				if idx < 0 || idx >= len(termOpts) {
					idx = 0
				}
				eng.SetPreferredTerminal(ctx, termOpts[idx])
				resp := renderSSHView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已更新默认 SSH 终端设置", "Updated default SSH terminal", sdui.ToneSuccess)
				return resp, nil

			case ev.ActionID == "quick_add_host":
				spec := strParam(ev.FormValues, "quick_spec")
				entry, added, err := eng.QuickAddHost(ctx, spec)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if added {
					resp.Toast = sdui.ToastBi("已添加远程主机："+entry.Name, "Added remote host: "+entry.Name, sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("该主机已存在，无需重复添加", "Host already exists", sdui.ToneNeutral)
				}
				return resp, nil

			case ev.ActionID == "import_ssh_config":
				added, total, err := eng.ImportSSHConfig(ctx)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if added > 0 {
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("成功导入 %d 台新主机（共解析 %d 台）", added, total),
						fmt.Sprintf("Imported %d new host(s) (%d parsed)", added, total),
						sdui.ToneSuccess,
					)
				} else {
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("配置中的 %d 台主机均已存在", total),
						fmt.Sprintf("All %d host(s) from ~/.ssh/config already imported", total),
						sdui.ToneNeutral,
					)
				}
				return resp, nil

			case ev.ActionID == "toggle_host_form":
				eng.mu.Lock()
				if eng.showHostForm && eng.editingHostID == "" {
					eng.showHostForm = false
				} else {
					eng.showHostForm = true
					eng.editingHostID = ""
				}
				eng.mu.Unlock()
				return renderSSHView(ctx, viewReq, eng), nil

			case ev.ActionID == "open_new_host_form":
				eng.mu.Lock()
				eng.showHostForm = true
				eng.editingHostID = ""
				eng.mu.Unlock()
				return renderSSHView(ctx, viewReq, eng), nil

			case ev.ActionID == "cancel_host_form":
				eng.mu.Lock()
				eng.showHostForm = false
				eng.editingHostID = ""
				eng.mu.Unlock()
				return renderSSHView(ctx, viewReq, eng), nil

			case ev.ActionID == "save_host_form":
				eng.mu.RLock()
				editID := eng.editingHostID
				eng.mu.RUnlock()
				entry, err := validateFormHost(ev.FormValues, editID)
				if err == nil {
					entry, err = eng.UpsertHost(ctx, entry)
				}
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已保存主机配置："+entry.Name, "Saved host: "+entry.Name, sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "select_host:"):
				id := strings.TrimPrefix(ev.ActionID, "select_host:")
				eng.mu.Lock()
				eng.selectedHostID = id
				eng.mu.Unlock()
				return renderSSHView(ctx, viewReq, eng), nil

			case strings.HasPrefix(ev.ActionID, "edit_host:"):
				id := strings.TrimPrefix(ev.ActionID, "edit_host:")
				eng.mu.Lock()
				eng.selectedHostID = id
				eng.editingHostID = id
				eng.showHostForm = true
				eng.mu.Unlock()
				return renderSSHView(ctx, viewReq, eng), nil

			case strings.HasPrefix(ev.ActionID, "remove_host:"):
				id := strings.TrimPrefix(ev.ActionID, "remove_host:")
				removed := eng.RemoveHost(ctx, id)
				resp := renderSSHView(ctx, viewReq, eng)
				if removed {
					resp.Toast = sdui.ToastBi("已移除远程主机并停止关联隧道", "Removed host and stopped tunnels", sdui.ToneNeutral)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "probe_host:"):
				id := strings.TrimPrefix(ev.ActionID, "probe_host:")
				res, err := eng.ProbeHost(ctx, id)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if res.Reachable {
					resp.Toast = sdui.ToastBi(
						fmt.Sprintf("诊断通过：%s/%s · %dms · 发现 %d 个开发工具", res.OS, res.Arch, res.LatencyMs, countInstalledTools(res.Tools)),
						fmt.Sprintf("Healthy: %s/%s · %dms · %d dev tools", res.OS, res.Arch, res.LatencyMs, countInstalledTools(res.Tools)),
						sdui.ToneSuccess,
					)
				} else {
					resp.Toast = sdui.ToastBi("诊断失败："+res.Error, "Probe failed: "+res.Error, sdui.ToneDanger)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "open_terminal:"):
				id := strings.TrimPrefix(ev.ActionID, "open_terminal:")
				appName, sshCmd, err := eng.OpenTerminal(id)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.CopyText = sshCmd
					resp.Toast = sdui.ToastBi("终端拉起失败，已复制 SSH 命令："+err.Error(), "Terminal launch failed; SSH command copied: "+err.Error(), sdui.ToneWarning)
				} else {
					resp.Toast = sdui.ToastBi("已在 "+appName+" 中打开 SSH 会话", "Opened SSH session in "+appName, sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "copy_ssh_cmd:"):
				id := strings.TrimPrefix(ev.ActionID, "copy_ssh_cmd:")
				eng.mu.RLock()
				h := eng.findHostLocked(id)
				var cmdStr string
				if h != nil {
					cmdStr, _ = h.BuildInteractiveSSHCommand()
				}
				eng.mu.RUnlock()
				resp := renderSSHView(ctx, viewReq, eng)
				if cmdStr != "" {
					resp.CopyText = cmdStr
					resp.Toast = sdui.ToastBi("已复制 SSH 连接命令", "Copied SSH command", sdui.ToneAccent)
				}
				return resp, nil

			case ev.ActionID == "set_detail_tab":
				idx := parseIntDefault(ev.FormValues["detail_tab_idx"], 0)
				if idx < 0 || idx > 2 {
					idx = 0
				}
				eng.mu.Lock()
				eng.detailTab = idx
				eng.mu.Unlock()
				return renderSSHView(ctx, viewReq, eng), nil

			case strings.HasPrefix(ev.ActionID, "preset_tunnel:"):
				// Format: preset_tunnel:<hostID>:<label>:<remotePort>
				rest := strings.TrimPrefix(ev.ActionID, "preset_tunnel:")
				parts := strings.SplitN(rest, ":", 3)
				if len(parts) == 3 {
					rPort, _ := strconv.Atoi(parts[2])
					rule, err := eng.AddPortForward(ctx, parts[0], PortForwardRule{
						Label:      parts[1],
						LocalPort:  0,
						RemoteHost: defaultRemoteTarget,
						RemotePort: rPort,
					})
					resp := renderSSHView(ctx, viewReq, eng)
					if err != nil {
						resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					} else {
						resp.Toast = sdui.ToastBi(
							fmt.Sprintf("已添加端口转发：%s (→ :%d)", rule.Label, rule.RemotePort),
							fmt.Sprintf("Added port forward: %s (→ :%d)", rule.Label, rule.RemotePort),
							sdui.ToneSuccess,
						)
					}
					return resp, nil
				}
				return renderSSHView(ctx, viewReq, eng), nil

			case strings.HasPrefix(ev.ActionID, "add_tunnel:"):
				hostID := strings.TrimPrefix(ev.ActionID, "add_tunnel:")
				rPort := parseIntDefault(ev.FormValues["pf_remote_port"], 0)
				lPort := parseIntDefault(ev.FormValues["pf_local_port"], 0)
				label := strParam(ev.FormValues, "pf_label")
				rule, err := eng.AddPortForward(ctx, hostID, PortForwardRule{
					Label:      label,
					LocalPort:  lPort,
					RemoteHost: defaultRemoteTarget,
					RemotePort: rPort,
				})
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已添加转发规则："+rule.Label, "Added port forward: "+rule.Label, sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "toggle_tunnel:"):
				rest := strings.TrimPrefix(ev.ActionID, "toggle_tunnel:")
				hostID, ruleID, ok := strings.Cut(rest, ":")
				if ok {
					st, running, err := eng.TogglePortForward(ctx, hostID, ruleID)
					resp := renderSSHView(ctx, viewReq, eng)
					if err != nil {
						resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
					} else if running {
						resp.Toast = sdui.ToastBi("隧道已建立："+st.LocalURL, "Tunnel active: "+st.LocalURL, sdui.ToneSuccess)
					} else {
						resp.Toast = sdui.ToastBi("已断开端口转发隧道", "Tunnel stopped", sdui.ToneNeutral)
					}
					return resp, nil
				}
				return renderSSHView(ctx, viewReq, eng), nil

			case strings.HasPrefix(ev.ActionID, "remove_tunnel:"):
				rest := strings.TrimPrefix(ev.ActionID, "remove_tunnel:")
				hostID, ruleID, ok := strings.Cut(rest, ":")
				if ok {
					eng.RemovePortForward(ctx, hostID, ruleID)
				}
				resp := renderSSHView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已删除端口转发规则", "Removed port forward rule", sdui.ToneNeutral)
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "open_tunnel_url:"):
				rest := strings.TrimPrefix(ev.ActionID, "open_tunnel_url:")
				hostID, ruleID, ok := strings.Cut(rest, ":")
				resp := renderSSHView(ctx, viewReq, eng)
				if ok {
					if st := eng.tunnels.Status(hostID, ruleID); st.Running && st.LocalURL != "" {
						resp.OpenExternalURL = st.LocalURL
					}
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "copy_tunnel_url:"):
				rest := strings.TrimPrefix(ev.ActionID, "copy_tunnel_url:")
				hostID, ruleID, ok := strings.Cut(rest, ":")
				resp := renderSSHView(ctx, viewReq, eng)
				if ok {
					if st := eng.tunnels.Status(hostID, ruleID); st.Running && st.LocalURL != "" {
						resp.CopyText = st.LocalURL
						resp.Toast = sdui.ToastBi("已复制本地转发地址："+st.LocalURL, "Copied local URL: "+st.LocalURL, sdui.ToneAccent)
					}
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "deploy_serve:"):
				hostID := strings.TrimPrefix(ev.ActionID, "deploy_serve:")
				res, err := eng.DeployServe(ctx, hostID, "")
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else if res.Uploaded {
					resp.Toast = sdui.ToastBi("已部署最新 mycode-serve ("+shortSHA(res.LocalSHA256)+")", "Deployed mycode-serve ("+shortSHA(res.LocalSHA256)+")", sdui.ToneSuccess)
				} else {
					resp.Toast = sdui.ToastBi("远端 mycode-serve 已是最新版本（SHA-256 一致）", "Remote mycode-serve already up to date", sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "start_serve:"):
				hostID := strings.TrimPrefix(ev.ActionID, "start_serve:")
				pid, err := eng.StartServe(ctx, hostID)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi(fmt.Sprintf("远端 mycode-serve 已启动（PID %d）", pid), fmt.Sprintf("Remote mycode-serve started (PID %d)", pid), sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "stop_serve:"):
				hostID := strings.TrimPrefix(ev.ActionID, "stop_serve:")
				err := eng.StopServe(ctx, hostID)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已停止远端 mycode-serve", "Stopped remote mycode-serve", sdui.ToneNeutral)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "forward_serve:"):
				hostID := strings.TrimPrefix(ev.ActionID, "forward_serve:")
				st, err := eng.EnsureAndStartServeTunnel(ctx, hostID)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.CopyText = st.LocalURL
					resp.Toast = sdui.ToastBi("已建立 mycode-serve 隧道并复制地址："+st.LocalURL, "Serve tunnel active & copied: "+st.LocalURL, sdui.ToneSuccess)
				}
				return resp, nil

			case strings.HasPrefix(ev.ActionID, "fetch_serve_log:"):
				hostID := strings.TrimPrefix(ev.ActionID, "fetch_serve_log:")
				_, err := eng.FetchServeLog(ctx, hostID)
				resp := renderSSHView(ctx, viewReq, eng)
				if err != nil {
					resp.Toast = &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}
				} else {
					resp.Toast = sdui.ToastBi("已拉取远端 serve.log 最新日志", "Fetched remote serve.log", sdui.ToneAccent)
				}
				return resp, nil

			case ev.ActionID == "save_local_serve_bin":
				eng.SetLocalServeBin(ctx, strParam(ev.FormValues, "local_serve_bin"))
				resp := renderSSHView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已保存本地 mycode-serve 二进制路径", "Saved local mycode-serve path", sdui.ToneSuccess)
				return resp, nil

			case ev.ActionID == "clear_audit":
				eng.ClearAudit()
				resp := renderSSHView(ctx, viewReq, eng)
				resp.Toast = sdui.ToastBi("已清空 SSH 操作审计记录", "Cleared SSH audit log", sdui.ToneNeutral)
				return resp, nil

			case ev.ActionID == "open_workbench":
				resp := renderSSHView(ctx, viewReq, eng)
				resp.OpenPluginTab = &sdui.PluginTabTarget{PluginID: pluginID, Route: "ssh-remote"}
				return resp, nil
			}
			return renderSSHView(ctx, viewReq, eng), nil
		},
	)

	return srv
}

func main() {
	eng := newSSHEngine()
	defer eng.Close()
	srv := buildServer(os.Stdin, os.Stdout, eng)
	_ = srv.Serve(context.Background())
}
