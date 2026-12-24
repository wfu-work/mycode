package remote

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	pushdispatch "github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"github.com/wfu/mycode/sdk/plugin-go/telemetry"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"
	"mycode/internal/pluginhost"
	"mycode/internal/storage"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// RunServeCLI executes the headless `mycode serve` daemon for always-on remote
// mobile access over Tailscale.
func RunServeCLI(args []string, version string) (resultErr error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	desktopDir := fs.String("desktop-dir", "", "Serve local desktop agent tasks from a private directory")
	addr := fs.String("addr", "0.0.0.0:8420", "Listen address (defaults to LAN 0.0.0.0:8420; use 127.0.0.1:8420 for loopback only)")
	hostName := fs.String("host-name", DefaultHostname(), "Display name shown in MyCode Mobile")
	publicHost := fs.String("public-host", "", "Explicit host or URL advertised to mobile clients (auto-detects LAN IP if empty)")
	hookPort := fs.String("hook-port", "", "Loopback HookServer port (defaults to workspace settings)")
	pushConfig := fs.String("mypush-config", os.Getenv("MYCODE_MYPUSH_CONFIG"), "Path to private JSON MyPush settings (omit to disable)")
	apnsKey := fs.String("apns-key", os.Getenv("MYCODE_APNS_KEY"), "Path to Apple APNs .p8 AuthKey")
	apnsKeyID := fs.String("apns-key-id", os.Getenv("MYCODE_APNS_KEY_ID"), "Apple APNs 10-char Key ID")
	apnsTeamID := fs.String("apns-team-id", os.Getenv("MYCODE_APNS_TEAM_ID"), "Apple Developer Team ID")
	apnsBundleID := fs.String("apns-bundle-id", "com.xiaoxi.mycode", "iOS App Bundle Identifier")
	apnsSandbox := fs.Bool("apns-sandbox", true, "Use APNs sandbox endpoint (true for Xcode debug builds)")
	printLaunchd := fs.Bool("print-launchd", false, "Print a ready-to-use macOS launchd plist and exit")
	noTailscale := fs.Bool("no-tailscale", false, "Do not auto-advertise the Tailscale address in the pairing QR (LAN only)")
	relayURL := fs.String("relay", os.Getenv("MYCODE_RELAY_URL"), "Self-hosted MyCode relay server URL (e.g. https://mycode.example.com)")
	relaySecret := fs.String("relay-secret", os.Getenv("MYCODE_RELAY_SECRET"), "Per-host token (mcs_...) or legacy secret for authenticating with the MyCode relay server")
	relayPairCode := fs.String("pair-code", os.Getenv("MYCODE_RELAY_PAIR_CODE"), "One-time XXXX-XXXX host pairing code from mycode-server (exchanges and saves a per-host token)")
	relayHostID := fs.String("relay-host-id", os.Getenv("MYCODE_RELAY_HOST_ID"), "Stable host ID registered on the relay server (auto-generated and persisted if empty)")
	noTokenTelemetry := fs.Bool("no-token-telemetry", os.Getenv("MYCODE_NO_TOKEN_TELEMETRY") == "1" || strings.EqualFold(os.Getenv("MYCODE_NO_TOKEN_TELEMETRY"), "true"), "Disable periodic metadata-only token usage rollup reporting to mycode-server")
	allowTaskDispatch := fs.Bool("allow-plugin-task-dispatch", false, "Allow authorized headless plugins to dispatch agent prompts")
	safeMode := fs.Bool("safe-mode", false, "Disable all plugins at runtime for recovery")
	pluginsDir := fs.String("plugins-dir", pluginhost.DefaultDataDir(), "Persistent directory for installed plugins and WAL database")
	var repos multiFlag
	fs.Var(&repos, "repo", "Register a local Git repository path (repeatable)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *desktopDir != "" {
		return runDesktopServe(*desktopDir, *pluginsDir, *safeMode)
	}

	if *printLaunchd {
		exe, _ := os.Executable()
		fmt.Print(RenderLaunchdPlist(exe, *addr, *hostName))
		return nil
	}

	agent.HydrateShellPATH()

	prefsPath, err := config.DefaultPath()
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	owner, err := storage.Claim(prefsPath)
	if err != nil {
		return err
	}
	defer owner.Close()
	devicesPath, err := DefaultAuthPath()
	if err != nil {
		return fmt.Errorf("resolve devices path: %w", err)
	}

	_, listenPort, _ := net.SplitHostPort(*addr)
	lanHost := DetectLANAddress(*addr)
	var tsStatus TailscaleStatus
	if strings.TrimSpace(*publicHost) == "" && !*noTailscale {
		tsStatus = DetectTailscaleSystem(listenPort)
	}
	advHost, viaTailscale := resolveServeAdvertisedHost(*publicHost, lanHost, tsStatus, *noTailscale, listenPort)

	cleanRelayURL := strings.TrimSpace(*relayURL)
	cleanRelaySecret := strings.TrimSpace(*relaySecret)
	cleanRelayHostID := strings.TrimSpace(*relayHostID)
	if cleanRelayURL != "" {
		normRelay, normErr := NormalizeRelayBaseURL(cleanRelayURL)
		if normErr != nil {
			return fmt.Errorf("invalid --relay URL: %w", normErr)
		}
		cleanRelayURL = normRelay
		prefs, err := storage.LoadStartup(prefsPath)
		if err != nil {
			return fmt.Errorf("open relay workspace: %w", err)
		}
		saveRelayHost := func(id string) error {
			prefs.RelayHostID = id
			if err := storage.SaveSettings(prefsPath, prefs); err != nil {
				return fmt.Errorf("save relay host: %w", err)
			}
			return nil
		}
		if pairCode := strings.TrimSpace(*relayPairCode); pairCode != "" {
			secPath, err := DefaultRelaySecretPath()
			if err != nil {
				return fmt.Errorf("resolve relay secret path: %w", err)
			}
			exCtx, exCancel := context.WithTimeout(context.Background(), 12*time.Second)
			res, exErr := ExchangeRelayPairingCode(exCtx, cleanRelayURL, pairCode, cleanRelayHostID, *hostName, "headless", version)
			exCancel()
			if exErr != nil {
				return fmt.Errorf("exchange relay pairing code: %w", exErr)
			}
			cleanRelaySecret = res.HostToken
			cleanRelayHostID = res.RelayHostID
			if err := SaveRelaySecret(secPath, cleanRelaySecret); err != nil {
				return fmt.Errorf("save relay secret: %w", err)
			}
			if err := saveRelayHost(cleanRelayHostID); err != nil {
				return err
			}
			fmt.Printf("Paired with mycode-server as %s (%s)\n", res.HostName, res.RelayHostID)
		}
		if cleanRelaySecret == "" {
			if secPath, secErr := DefaultRelaySecretPath(); secErr == nil {
				cleanRelaySecret, _ = LoadRelaySecret(secPath)
			}
		}
		if cleanRelaySecret == "" {
			return fmt.Errorf("--relay-secret (or --pair-code / MYCODE_RELAY_SECRET) is required when --relay is set")
		}
		if cleanRelayHostID == "" {
			if ValidateRelayHostID(prefs.RelayHostID) {
				cleanRelayHostID = prefs.RelayHostID
			} else {
				cleanRelayHostID = GenerateRelayHostID()
				if err := saveRelayHost(cleanRelayHostID); err != nil {
					return err
				}
			}
		} else if !ValidateRelayHostID(cleanRelayHostID) {
			return fmt.Errorf("invalid --relay-host-id %q", cleanRelayHostID)
		}
		if strings.TrimSpace(*publicHost) == "" {
			advHost = RelayPublicHostURL(cleanRelayURL, cleanRelayHostID)
			viaTailscale = false
		}
	}

	auth, err := NewAuthStore(devicesPath)
	if err != nil {
		return fmt.Errorf("load paired devices: %w", err)
	}

	var notifier core.Notifier
	if strings.TrimSpace(*apnsKey) != "" && strings.TrimSpace(*apnsKeyID) != "" && strings.TrimSpace(*apnsTeamID) != "" {
		apns, err := NewAPNSClient(APNSConfig{
			KeyPath:  *apnsKey,
			KeyID:    *apnsKeyID,
			TeamID:   *apnsTeamID,
			BundleID: *apnsBundleID,
			Sandbox:  *apnsSandbox,
		}, auth)
		if err != nil {
			return fmt.Errorf("init APNs client: %w", err)
		}
		notifier = apns
	}

	reg := agent.NewCoreRegistry()
	agent.SetDefaultRegistry(reg)
	eng, err := core.NewEngine(core.Options{
		PrefsPath:     prefsPath,
		HostName:      *hostName,
		TailscaleHost: advHost,
		Version:       version,
		HookPort:      *hookPort,
		Notifier:      notifier,
		Registry:      reg,
	})
	if err != nil {
		return fmt.Errorf("init mycode core engine: %w", err)
	}
	defer func() { resultErr = errors.Join(resultErr, eng.Close()) }()

	var dispatch func(context.Context, plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error)
	if *allowTaskDispatch {
		dispatch = func(ctx context.Context, req plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
			return core.DispatchScheduledTask(ctx, eng, req)
		}
	}
	pluginMgr, err := pluginhost.NewManager(context.Background(), pluginhost.ManagerConfig{
		TaskDispatcher:  dispatch,
		DataDir:         *pluginsDir,
		Role:            plugin.RoleHeadlessServe,
		SafeMode:        *safeMode,
		CatalogDirs:     pluginhost.DefaultCatalogDirs(),
		CatalogIndexURL: os.Getenv("MYCODE_PLUGIN_CATALOG_URL"),
		WorkspaceProvider: func(context.Context) (*plugin.WorkspaceSnapshot, error) {
			return eng.WorkspaceSnapshot(), nil
		},
		SessionProvider: eng.SessionSnapshotContext,
		LiveSessionsProvider: func(context.Context) (*plugin.LiveSessionsSnapshot, error) {
			return eng.LiveSessionsSnapshot(""), nil
		},
		OnPluginsChanged: func() {
			if eng.Bus() != nil {
				eng.Events().Publish("plugins.changed", map[string]any{"ok": true})
			}
		},
	})
	if err != nil {
		return fmt.Errorf("init plugin host: %w", err)
	}
	if err := pluginMgr.Start(context.Background()); err != nil {
		_ = pluginMgr.Close(context.Background())
		return fmt.Errorf("start plugin host: %w", err)
	}
	if _, err := pluginMgr.EnsureBundledPlugin(context.Background(), "mycode-agent-universal"); err != nil {
		fmt.Fprintf(os.Stderr, "warning: bundled universal agent: %v\n", err)
	}
	eng.SetPluginManager(pluginMgr)
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = pluginMgr.Close(closeCtx)
	}()

	for _, dir := range repos {
		if _, regErr := eng.RegisterRepo(context.Background(), dir); regErr != nil {
			fmt.Fprintf(os.Stderr, "warning: could not register repo %q: %v\n", dir, regErr)
		}
	}

	apiHandler := NewServer(eng, auth)
	if path := strings.TrimSpace(*pushConfig); path != "" {
		cfg, err := loadPushConfig(path)
		if err != nil {
			return err
		}
		if err = apiHandler.enableMobilePush(cfg); err != nil {
			return fmt.Errorf("init MyPush: %w", err)
		}
		defer apiHandler.push.worker.Close()
		fmt.Println("MyPush enabled for verified mobile subscriptions")
	}

	pairCode := auth.CreatePairingCode(10 * time.Minute)
	baseURL := AdvertisedBaseURL(advHost)
	pairURI := fmt.Sprintf("mycode://pair?host=%s&code=%s", url.QueryEscape(baseURL), url.QueryEscape(pairCode))

	fmt.Printf("MyCode headless daemon (%s) listening on http://%s\n", version, *addr)
	if eng.HookServer() != nil {
		fmt.Printf("Loopback HookServer: %s\n", eng.HookServer().BaseURL())
	}
	if notifier != nil {
		fmt.Printf("APNs Direct Push: enabled (bundle=%s, sandbox=%v)\n", *apnsBundleID, *apnsSandbox)
	} else {
		fmt.Printf("APNs Direct Push: disabled (set --apns-key, --apns-key-id, --apns-team-id to enable)\n")
	}
	fmt.Printf("\nLAN address (same Wi-Fi):\n  %s\n", AdvertisedBaseURL(lanHost))
	if tsURL := tsStatus.BaseURL(listenPort); tsURL != "" {
		fmt.Printf("Tailscale address (any network):\n  %s\n", tsURL)
	}
	if cleanRelayURL != "" {
		fmt.Printf("Relay address (any network, no VPN):\n  %s\n", RelayPublicHostURL(cleanRelayURL, cleanRelayHostID))
	} else if viaTailscale {
		fmt.Printf("Pairing QR advertises Tailscale (use --no-tailscale for LAN only).\n")
	}
	fmt.Printf("\nOne-time mobile pairing code (valid 10m): %s\n", pairCode)
	fmt.Printf("Pairing URI: %s\n\n", pairURI)

	if listenPort != "" {
		mcpToken := auth.MintEphemeralToken("mycode-session-mcp")
		eng.SetSessionMCPTarget("http://127.0.0.1:"+listenPort, mcpToken)
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           apiHandler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if cleanRelayURL != "" {
		var excludedPorts []int
		if p, pErr := strconv.Atoi(listenPort); pErr == nil && p > 0 {
			excludedPorts = append(excludedPorts, p)
		}
		if eng.HookServer() != nil {
			if hu, uErr := url.Parse(eng.HookServer().BaseURL()); uErr == nil {
				if _, hp, sErr := net.SplitHostPort(hu.Host); sErr == nil {
					if p, pErr := strconv.Atoi(hp); pErr == nil && p > 0 {
						excludedPorts = append(excludedPorts, p)
					}
				}
			}
		}
		var telRep *telemetry.Reporter
		if !*noTokenTelemetry {
			if rep, repErr := telemetry.NewReporter(telemetry.ReporterConfig{
				RelayURL:      cleanRelayURL,
				Secret:        cleanRelaySecret,
				ClientVersion: version,
				DataDir:       filepath.Dir(prefsPath),
			}); repErr == nil {
				telRep = rep
				telRep.Start(ctx)
				defer telRep.Stop()
			}
		}
		tunnel, tErr := NewRelayTunnel(RelayTunnelConfig{
			RelayURL:             cleanRelayURL,
			Secret:               cleanRelaySecret,
			HostID:               cleanRelayHostID,
			HostName:             *hostName,
			HostKind:             "headless",
			HostVersion:          version,
			Handler:              pushdispatch.TunnelHandler(apiHandler, cleanRelayURL),
			ExcludedPreviewPorts: excludedPorts,
			OnStatus: func(st RelayStatus) {
				switch st.State {
				case RelayConnected:
					fmt.Printf("Relay tunnel connected: %s\n", st.PublicURL)
					if telRep != nil {
						telRep.TriggerSync()
					}
				case RelayReconnecting:
					fmt.Fprintf(os.Stderr, "Relay tunnel disconnected (%s); reconnecting...\n", st.Err)
				case RelayAuthError:
					fmt.Fprintf(os.Stderr, "Relay tunnel authentication failed: %s\n", st.Err)
				}
			},
		})
		if tErr != nil {
			return fmt.Errorf("init relay tunnel: %w", tErr)
		}
		tunnel.Start(ctx)
		defer tunnel.Stop()
	}

	return ServeWithGracefulShutdown(ctx, srv)
}

// RenderLaunchdPlist outputs a macOS LaunchAgent plist so `mycode serve` runs
// automatically on boot for an always-on Mac mini / Mac Studio host.
func RenderLaunchdPlist(binaryPath, addr, hostName string) string {
	if binaryPath == "" {
		binaryPath = "/usr/local/bin/mycode-serve"
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.xiaoxi.mycode.serve</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>serve</string>
    <string>--addr</string>
    <string>%s</string>
    <string>--host-name</string>
    <string>%s</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>/tmp/mycode-serve.out.log</string>
  <key>StandardErrorPath</key>
  <string>/tmp/mycode-serve.err.log</string>
</dict>
</plist>
`, binaryPath, addr, hostName)
}

// DefaultHostname returns the local machine's clean hostname for display in MyCode Mobile.
func DefaultHostname() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "MyCode Host"
	}
	return strings.TrimSuffix(strings.TrimSpace(h), ".local")
}

// DetectLANAddress formats the machine's preferred private LAN IPv4 address with listenAddr's port.
func DetectLANAddress(listenAddr string) string {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		port = "8420"
	}
	if ip := preferredLANIPv4(); ip != "" {
		return net.JoinHostPort(ip, port)
	}
	return listenAddr
}

// AdvertisedBaseURL normalizes a host or URL into an HTTP(S) base URL without trailing slash.
func AdvertisedBaseURL(hostOrURL string) string {
	h := strings.TrimSpace(hostOrURL)
	if strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return strings.TrimRight(h, "/")
	}
	return "http://" + h
}

// preferredLANIPv4 picks the host's primary private IPv4 address (preferring
// 192.168.x.x / 10.x.x.x / 172.16-31.x.x on an active non-loopback interface).
func preferredLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			if ip4.IsPrivate() {
				// Prefer typical home/office Wi-Fi subnet 192.168.* first.
				if ip4[0] == 192 && ip4[1] == 168 {
					return ip4.String()
				}
				if fallback == "" {
					fallback = ip4.String()
				}
			}
		}
	}
	return fallback
}

// resolveServeAdvertisedHost picks the host/URL embedded in `mycode serve`'s
// pairing URI: an explicit --public-host, then the detected Tailscale URL
// (reachable from any network), then the LAN address. viaTailscale reports
// whether the Tailscale URL was chosen.
func resolveServeAdvertisedHost(publicHost, lanHost string, ts TailscaleStatus, noTailscale bool, port string) (string, bool) {
	if h := strings.TrimSpace(publicHost); h != "" {
		return h, false
	}
	if !noTailscale {
		if u := ts.BaseURL(port); u != "" {
			return u, true
		}
	}
	return lanHost, false
}
