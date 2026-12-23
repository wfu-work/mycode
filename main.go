package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/contract/plugin"
	"mycode/internal/i18n"
	"mycode/internal/pluginhost"
	"mycode/internal/remote"
	"mycode/internal/storage"
	"mycode/internal/ui"
	"mycode/internal/updater"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// version is overridden at release build time via -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

//go:embed assets/icon.png
var appIconPNG []byte

func buildMenu(app *mycodeui.App, locale string) *mygo.Menu {
	t := func(k string) string { return i18n.T(locale, k) }
	langItems := []*mygo.MenuItem{
		{
			Label: t("app.menu.langSystem"),
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if app.Win != nil {
					app.Win.Update(func() {
						app.SetLocale("")
						app.SaveSettings()
						app.Sync()
					})
				} else {
					app.SetLocale("")
				}
			},
		},
		mygo.Separator(),
	}
	for _, loc := range i18n.AllLocales() {
		tag := loc.Tag
		langItems = append(langItems, &mygo.MenuItem{
			Label: loc.NativeName,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				if app.Win != nil {
					app.Win.Update(func() {
						app.SetLocale(tag)
						app.SaveSettings()
						app.Sync()
					})
				} else {
					app.SetLocale(tag)
				}
			},
		})
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Role: mygo.RoleEditMenu},
		{Label: t("app.menu.workspace"), Submenu: []*mygo.MenuItem{
			{
				Label:       t("app.menu.newTab"),
				Accelerator: app.ShortcutAccelerator("new_tab"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.NewTab()
							app.Sync()
						})
					}
				},
			},
			{
				Label:       t("app.menu.toggleSplit"),
				Accelerator: app.ShortcutAccelerator("toggle_split"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.ToggleSplit()
							app.Sync()
						})
					}
				},
			},
			{
				Label:       t("app.menu.toggleSidebar"),
				Accelerator: app.ShortcutAccelerator("toggle_sidebar"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(app.ToggleSidebar)
					}
				},
			},
			{
				Label:       t("app.menu.toggleDiff"),
				Accelerator: app.ShortcutAccelerator("toggle_diff"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(app.ToggleDiffPanel)
					}
				},
			},
			mygo.Separator(),
			{
				Label:       t("app.menu.fontSizeIncrease"),
				Accelerator: app.ShortcutAccelerator("zoom_in"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.AdjustFontSize(1)
							app.Sync()
						})
					}
				},
			},
			{
				Label:       t("app.menu.fontSizeDecrease"),
				Accelerator: app.ShortcutAccelerator("zoom_out"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.AdjustFontSize(-1)
							app.Sync()
						})
					}
				},
			},
			{
				Label:       t("app.menu.fontSizeReset"),
				Accelerator: app.ShortcutAccelerator("zoom_reset"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.ResetFontSize()
							app.Sync()
						})
					}
				},
			},
			mygo.Separator(),
			{Label: t("app.menu.language"), Submenu: langItems},
			{
				Label: t("app.menu.checkUpdates"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.CheckForUpdates(true)
							app.Sync()
						})
					}
				},
			},
			{
				Label: t("app.menu.checkAgentUpdates"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.OpenAgentSettingsAndCheckUpdates()
							app.Sync()
						})
					}
				},
			},
			{
				Label:       t("app.menu.settings"),
				Accelerator: app.ShortcutAccelerator("open_settings"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.OpenSettings()
							app.Sync()
						})
					}
				},
			},
			{
				Label: t("app.menu.setupGuide"),
				Click: func(*mygo.MenuItem, *mygo.Window) {
					if app.Win != nil {
						app.Win.Update(func() {
							app.OpenOnboarding()
							app.Sync()
						})
					}
				},
			},
		}},
		{Role: mygo.RoleWindowMenu},
	})
}

func main() {
	// Keep Go's runtime heap compact for a long-running desktop GUI without
	// overriding an explicit operator GOMEMLIMIT.
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(512 << 20)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-version", "-v":
			fmt.Printf("mycode %s\n", version)
			return
		case "serve":
			if err := remote.RunServeCLI(os.Args[2:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "workspace":
			if err := remote.RunWorkspaceCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "relay":
			if err := remote.RunRelayCLI(os.Args[2:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "plugin":
			if err := remote.RunPluginCLI(os.Args[2:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "mcp":
			if err := remote.RunMCPCLI(os.Args[2:], version); err != nil {
				log.Fatal(err)
			}
			return
		case "workflow":
			if err := remote.RunWorkflowCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "threads":
			if err := remote.RunThreadsCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "run":
			if err := remote.RunRunCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "say":
			if err := remote.RunSayCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "devices":
			if err := remote.RunDevicesCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "peers":
			if err := remote.RunPeersCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "ask":
			if err := remote.RunAskCLI(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		}
	}

	prefsPath, err := config.DefaultPath()
	if err != nil {
		log.Fatal(err)
	}
	owner, err := storage.Claim(prefsPath)
	if err != nil {
		log.Fatal(err)
	}
	defer owner.Close()
	prefs, err := storage.LoadStartup(prefsPath)
	if err != nil {
		log.Fatalf("open workspace: %v", err)
	}

	if err := cacheBundledTerminal(); err != nil {
		log.Printf("prepare bundled terminal library: %v", err)
	}

	// Enrich PATH with well-known local CLI dirs synchronously (<1ms) before
	// opening the window; the full login-shell PATH probe runs asynchronously in
	// WhenReady so launching from Finder/Dock never waits on ~/.zshrc.
	agent.HydrateCommonPATH()

	safeMode := slices.Contains(os.Args[1:], "--safe-mode")

	app := mycodeui.NewApp()
	app.AppVersion = version
	coreReg := agent.NewCoreRegistry()
	app.SetRegistry(coreReg)
	agent.SetDefaultRegistry(coreReg)
	app.Updater = updater.NewClient()
	app.ApplyPreferences(prefsPath, prefs)
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" || runtime.GOOS == "windows" {
		if executable, err := os.Executable(); err == nil {
			app.EnableBackgroundRuns(remote.NewDesktopClient(prefsPath, executable))
		}
	}

	// Register before mygo.App.Run so clicking a notification (including one
	// that launches or reactivates MyCode on macOS) routes directly to its thread.
	mygo.App.OnNotificationClick(func(id string) {
		app.HandleNotificationClick(id)
	})

	bootstrapCtx, cancelBootstrap := context.WithCancel(context.Background())
	var bootstrapMu sync.Mutex
	var appClosed bool
	var pmAttached bool

	var quitting atomic.Bool
	var closeOnce sync.Once
	closeApp := func() {
		closeOnce.Do(func() {
			bootstrapMu.Lock()
			appClosed = true
			bootstrapMu.Unlock()
			cancelBootstrap()
			app.Close()
		})
	}
	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if !e.SessionEnding && app.ShouldPromptBeforeQuit() {
			e.PreventDefault()
			quitting.Store(false)
			if app.Win != nil {
				app.Win.Show()
				app.Win.Focus()
				app.Win.Update(func() {
					app.OpenConfirmQuitModal()
					app.Sync()
				})
			}
			return
		}
		quitting.Store(true)
	})
	mygo.App.OnQuitCanceled(func() {
		quitting.Store(false)
	})
	mygo.App.OnQuit(func() {
		closeApp()
	})
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows && app.Win != nil {
			app.Win.Show()
			app.Win.Focus()
		}
	})

	mygo.App.WhenReady(func() {
		if app.LocaleOverride != "" {
			mygo.App.SetLocale(app.LocaleOverride)
		}
		tray := setupDesktopTray(app, &quitting)
		app.OnKeepInMenuBarChange = func(on bool) {
			tray.SetVisible(on)
		}
		app.OnLocaleChanged = func(locale string) {
			mygo.App.SetMenu(buildMenu(app, locale))
			tray.RefreshLocale()
		}
		app.OnShortcutsChanged = func() {
			loc := app.LocaleOverride
			if loc == "" {
				loc = mygo.App.Locale()
			}
			mygo.App.SetMenu(buildMenu(app, loc))
		}
		mygo.App.SetMenu(buildMenu(app, mygo.App.Locale()))
		_ = mygo.App.Dock.SetIcon(appIconPNG)

		app.Win = mygo.NewWindow(mygo.WindowOptions{
			Title:                "MyCode",
			Width:                1320,
			Height:               840,
			MinWidth:             880,
			MinHeight:            580,
			TitleBarStyle:        mygo.TitleBarHiddenInset,
			TrafficLightPosition: &mygo.Point{X: 14, Y: 11},
			TitleBarHeight:       34,
			StateKey:             "mycode-main",
			Content:              ui.View(app.View),
		})
		_ = app.Win.SetIcon(appIconPNG)
		app.SyncDockBadge()
		app.Win.OnClose(func(e *mygo.CloseEvent) {
			if !quitting.Load() && app.KeepInMenuBar {
				e.PreventDefault()
				app.Win.Hide()
			}
		})
		app.Win.OnClosed(func() {
			tray.Destroy()
			closeApp()
		})
		app.EnableLiveRuntime()
		app.RefreshModelCatalogs()
		app.ResumeBackgroundRuns()
		app.StartAutoUpdateCheck()
		app.StartAutoAgentUpdateCheck()
		app.StartQuotaPolling()
		app.StartPRPolling()
		app.StartOverlapPolling()

		// Run login-shell PATH hydration and PluginHost startup off the UI thread
		// after the window is visible so Dock launch opens the window immediately.
		go func() {
			agent.HydrateShellPATH()
			if bootstrapCtx.Err() != nil {
				return
			}

			var pm *pluginhost.Manager
			if created, err := pluginhost.NewManager(bootstrapCtx, pluginhost.ManagerConfig{
				Role:                 plugin.RoleDesktop,
				SafeMode:             safeMode,
				CatalogDirs:          pluginhost.DefaultCatalogDirs(),
				CatalogIndexURL:      os.Getenv("MYCODE_PLUGIN_CATALOG_URL"),
				WorkspaceProvider:    app.WorkspaceSnapshot,
				SessionProvider:      app.SessionSnapshot,
				LiveSessionsProvider: app.LiveSessionsSnapshot,
				RemoteBridgeProvider: app.EnsureLocalCoreBridge,
				OnNotify:             app.HandleDesktopNotice,
				TaskDispatcher:       app.DispatchScheduledTask,
			}); err != nil {
				log.Printf("plugin host disabled: %v", err)
			} else {
				pm = created
				if err := pm.Start(bootstrapCtx); err != nil {
					log.Printf("plugin host start warning: %v", err)
				}
				if !safeMode && bootstrapCtx.Err() == nil {
					for _, bundledID := range []string{"mycode-file-explorer", "mycode-device-mirror", "mycode-live-tasks", "mycode-ssh-remote", "mycode-model-catalog", "mycode-mobile-sync", "mycode-workflow-templates"} {
						if _, err := pm.EnsureBundledPlugin(bootstrapCtx, bundledID); err != nil {
							log.Printf("bundled %s plugin warning: %v", bundledID, err)
						}
					}
					if _, err := pm.UpgradeOfficialBundledPlugins(bootstrapCtx); err != nil {
						log.Printf("bundled plugin upgrade warning: %v", err)
					}
				}
			}

			closeUnattached := func() {
				if pm != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = pm.Close(ctx)
					cancel()
				}
			}

			if bootstrapCtx.Err() != nil {
				closeUnattached()
				return
			}

			attached := make(chan bool, 1)
			app.Win.Update(func() {
				bootstrapMu.Lock()
				closed := appClosed || bootstrapCtx.Err() != nil
				if !closed && pm != nil {
					pmAttached = true
				}
				bootstrapMu.Unlock()
				if closed {
					attached <- false
					return
				}
				if pm != nil {
					app.AttachPluginManager(pm)
				}
				app.RefreshLegacyMigrationAsync()
				app.RefreshCLIStatus()
				app.RecoverInterruptedSessions()
				// Mobile LAN sync (0.0.0.0:8420) is now provided by the optional official
				// `mycode-mobile-sync` L2 Sidecar plugin so zero external ports open by default.
				// Fall back to the embedded LAN server only if PluginHost is unavailable or
				// MYCODE_LEGACY_MOBILE_SYNC=1 is explicitly requested.
				if (pm == nil || os.Getenv("MYCODE_LEGACY_MOBILE_SYNC") == "1") && app.MobileSyncEnabled {
					if err := app.StartRemoteServer("0.0.0.0:8420", ""); err != nil {
						log.Printf("mobile LAN sync disabled: %v", err)
					} else {
						log.Printf("mobile LAN sync listening on %s (pairing code: %s)", app.RemoteLANURL(), app.RemotePairingCode())
					}
				}
				app.Sync()
				attached <- true
			})

			select {
			case ok := <-attached:
				if !ok {
					closeUnattached()
				}
			case <-bootstrapCtx.Done():
				// If the window closed before Win.Update drained, ensure pm is not leaked
				// unless AttachPluginManager already handed ownership to app.Close().
				bootstrapMu.Lock()
				alreadyOwned := pmAttached
				bootstrapMu.Unlock()
				if !alreadyOwned {
					closeUnattached()
				}
			}
		}()
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
