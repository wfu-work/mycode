package mycodeui

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/config"
	"mycode/internal/sshremote"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *App) ensureSSHTunnels() *sshremote.TunnelManager {
	if a.sshTunnels == nil {
		a.sshTunnels = sshremote.NewTunnelManager()
	}
	return a.sshTunnels
}

func (a *App) ensureSSHAddHostSig() *ui.Signal[string] {
	if a.sshAddHostSig == nil {
		a.sshAddHostSig = ui.NewSignal(a.sshAddHostInput)
	}
	return a.sshAddHostSig
}

func toSSHRemoteServer(s config.SavedSSHServer) sshremote.Server {
	return sshremote.Server{
		ID:           s.ID,
		Name:         s.Name,
		Host:         s.Host,
		User:         s.User,
		Port:         s.Port,
		Auth:         s.Auth,
		IdentityFile: s.IdentityFile,
		RemoteDir:    s.RemoteDir,
		RemotePort:   s.RemotePort,
	}.Normalized()
}

func fromSSHRemoteServer(s sshremote.Server) config.SavedSSHServer {
	n := s.Normalized()
	return config.SavedSSHServer{
		ID:           n.ID,
		Name:         n.Name,
		Host:         n.Host,
		User:         n.User,
		Port:         n.Port,
		Auth:         n.Auth,
		IdentityFile: n.IdentityFile,
		RemoteDir:    n.RemoteDir,
		RemotePort:   n.RemotePort,
	}
}

// parseQuickSSHSpec parses user@host[:port], host[:port], or a bare alias into a validated Server.
func parseQuickSSHSpec(raw string) (sshremote.Server, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return sshremote.Server{}, fmt.Errorf("ssh host is required")
	}
	var user, hostPart string
	if u, rest, ok := strings.Cut(spec, "@"); ok {
		user = strings.TrimSpace(u)
		hostPart = strings.TrimSpace(rest)
	} else {
		hostPart = spec
	}
	host := hostPart
	port := 22
	if h, pStr, err := net.SplitHostPort(hostPart); err == nil {
		host = h
		p, perr := strconv.Atoi(pStr)
		if perr != nil || p <= 0 || p > 65535 {
			return sshremote.Server{}, fmt.Errorf("invalid ssh port %q", pStr)
		}
		port = p
	}
	srv := sshremote.Server{
		ID:   fmt.Sprintf("ssh-%d", time.Now().UnixNano()),
		Name: host,
		Host: host,
		User: user,
		Port: port,
	}.Normalized()
	if err := srv.Validate(); err != nil {
		return sshremote.Server{}, err
	}
	return srv, nil
}

// AddSSHServer parses and appends a new SSH remote server entry.
func (a *App) AddSSHServer(rawSpec string) error {
	srv, err := parseQuickSSHSpec(rawSpec)
	if err != nil {
		a.toast(err.Error())
		return err
	}
	saved := fromSSHRemoteServer(srv)
	for _, existing := range a.SSHServers {
		if strings.EqualFold(existing.Host, saved.Host) && existing.Port == saved.Port && existing.User == saved.User {
			return nil
		}
	}
	a.SSHServers = append(a.SSHServers, saved)
	a.savePreferences()
	a.markOverlays()
	return nil
}

// ImportSSHConfigServers reads ~/.ssh/config (or a.sshConfigPath in tests) and
// merges any concrete hosts not already in App.SSHServers.
func (a *App) ImportSSHConfigServers() (int, error) {
	cfgPath := strings.TrimSpace(a.sshConfigPath)
	if cfgPath == "" {
		var err error
		cfgPath, err = sshremote.DefaultSSHConfigPath()
		if err != nil {
			a.toast(err.Error())
			return 0, err
		}
	}
	parsed, err := sshremote.ParseSSHConfig(cfgPath)
	if err != nil {
		a.toast(err.Error())
		return 0, err
	}
	existingKeys := make(map[string]bool, len(a.SSHServers))
	for _, s := range a.SSHServers {
		existingKeys[strings.ToLower(s.Name)+"|"+strings.ToLower(s.Host)] = true
	}
	added := 0
	for _, srv := range parsed {
		key := strings.ToLower(srv.Name) + "|" + strings.ToLower(srv.Host)
		if existingKeys[key] {
			continue
		}
		a.SSHServers = append(a.SSHServers, fromSSHRemoteServer(srv))
		existingKeys[key] = true
		added++
	}
	if added > 0 {
		a.savePreferences()
		a.markOverlays()
	}
	return added, nil
}

// RemoveSSHServer stops any active tunnel and removes the saved SSH server.
func (a *App) RemoveSSHServer(id string) {
	if a.sshTunnels != nil {
		a.sshTunnels.Stop(id)
	}
	next := a.SSHServers[:0]
	for _, s := range a.SSHServers {
		if s.ID != id {
			next = append(next, s)
		}
	}
	a.SSHServers = next
	if a.sshProbeStatus != nil {
		delete(a.sshProbeStatus, id)
	}
	a.savePreferences()
	a.markOverlays()
}

// ProbeSSHServer checks connectivity and platform of the saved SSH server.
func (a *App) ProbeSSHServer(id string) {
	var target *config.SavedSSHServer
	for i := range a.SSHServers {
		if a.SSHServers[i].ID == id {
			target = &a.SSHServers[i]
			break
		}
	}
	if target == nil {
		return
	}
	srv := toSSHRemoteServer(*target)
	if a.sshProbeStatus == nil {
		a.sshProbeStatus = make(map[string]string)
	}
	a.sshProbeStatus[id] = "Probing..."
	a.markOverlays()

	probeFn := a.sshProbeFunc
	if probeFn == nil {
		probeFn = sshremote.ProbeRemote
	}
	runProbe := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		res := probeFn(ctx, srv)
		apply := func() {
			if a.sshProbeStatus == nil {
				a.sshProbeStatus = make(map[string]string)
			}
			if res.Reachable {
				a.sshProbeStatus[id] = fmt.Sprintf("OK · %s/%s", res.OS, res.Arch)
			} else {
				a.sshProbeStatus[id] = "Error: " + res.Error
			}
			a.markOverlays()
		}
		if a.Win == nil {
			apply()
			return
		}
		a.runOnUI(apply)
	}
	if a.Win == nil {
		runProbe()
		return
	}
	go runProbe()
}

// ToggleSSHTunnel opens or stops the supervised local-forward tunnel for server id.
func (a *App) ToggleSSHTunnel(id string) {
	mgr := a.ensureSSHTunnels()
	if st := mgr.Status(id); st.Running {
		mgr.Stop(id)
		a.markOverlays()
		return
	}
	for _, s := range a.SSHServers {
		if s.ID == id {
			if _, err := mgr.Start(context.Background(), toSSHRemoteServer(s), 0); err != nil {
				a.toast(err.Error())
			}
			a.markOverlays()
			return
		}
	}
}

func (a *App) renderSettingsSSHServers(pal components.Palette) {
	inputSig := a.ensureSSHAddHostSig()
	ui.Watch(inputSig.Get, func(v, _ string) {
		a.sshAddHostInput = v
	})

	components.GroupedSection(pal, "set-grp-remote-ssh", a.t("settings.remote.sshTitle"), a.t("settings.remote.sshDesc"), func() {
		// Quick-add bar + ~/.ssh/config one-click import.
		ui.Row().Style(
			s.Width(s.Fill),
			s.Padding(8, 0),
			s.Align(s.Center),
			s.Gap(8),
		).Children(func() {
			components.TextField(pal, "set-ssh-host-input", inputSig, a.t("settings.remote.sshHostPlaceholder")).
				OnSubmit(func() {
					if err := a.AddSSHServer(inputSig.Peek()); err == nil {
						a.sshAddHostInput = ""
						inputSig.Set("")
					}
				}).
				Style(s.Grow(1), s.MinWidth(160))
			components.SecondaryButton(pal, a.t("settings.remote.sshAdd"), icons.plus).
				Key("set-ssh-add").
				OnClick(func() {
					if err := a.AddSSHServer(inputSig.Peek()); err == nil {
						a.sshAddHostInput = ""
						inputSig.Set("")
					}
				})
			components.SecondaryButton(pal, a.t("settings.remote.sshImport"), icons.folder).
				Key("set-ssh-import").
				OnClick(func() {
					if n, err := a.ImportSSHConfigServers(); err == nil {
						a.toast(fmt.Sprintf("+%d SSH", n))
					}
				})
		})

		ui.Dynamic(func() {
			_ = a.sig.settingsRev.Get()
			if len(a.SSHServers) == 0 {
				ui.Box().Style(s.Width(s.Fill), s.Padding(8, 2)).Children(func() {
					ui.Text(a.t("settings.remote.sshEmpty")).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
				})
				return
			}

			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				for _, srv := range a.SSHServers {
					srv := srv
					targetText := srv.Host
					if srv.User != "" {
						targetText = srv.User + "@" + targetText
					}
					if srv.Port > 0 && srv.Port != 22 {
						targetText = fmt.Sprintf("%s:%d", targetText, srv.Port)
					}
					var statusLine string
					tunnelRunning := false
					if a.sshTunnels != nil {
						if st := a.sshTunnels.Status(srv.ID); st.Running {
							tunnelRunning = true
							statusLine = st.LocalURL
						}
					}
					if statusLine == "" && a.sshProbeStatus != nil {
						statusLine = a.sshProbeStatus[srv.ID]
					}
					subtitle := targetText
					if statusLine != "" {
						subtitle = targetText + " · " + statusLine
					}

					components.InsetSettingRow(pal, true, srv.Name, subtitle, func() {
						ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
							components.SecondaryButton(pal, a.t("settings.remote.sshTest"), nil).
								Key("set-ssh-test-" + srv.ID).
								OnClick(func() { a.ProbeSSHServer(srv.ID) })
							toggleLabel := a.t("settings.remote.sshConnect")
							if tunnelRunning {
								toggleLabel = a.t("settings.remote.sshDisconnect")
							}
							components.SecondaryButton(pal, toggleLabel, nil).
								Key("set-ssh-tunnel-" + srv.ID).
								OnClick(func() { a.ToggleSSHTunnel(srv.ID) })
							components.GhostButton(pal, a.t("settings.remote.sshRemove"), nil, pal.Danger, false).
								Key("set-ssh-rm-" + srv.ID).
								OnClick(func() { a.RemoveSSHServer(srv.ID) })
						})
					})
				}
			})
		})
	})
}
