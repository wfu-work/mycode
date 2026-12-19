package remote

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost"
)

// desktopLaunchLabel returns a stable LaunchAgent label keyed solely by the
// private background directory so app rebuilds and upgrades reuse the same
// daemon & Unix socket without orphaning live runs.
func desktopLaunchLabel(root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return fmt.Sprintf("com.xiaoxi.mycode.background.%x", sum)[:36]
}

func renderDesktopLaunchPlist(label, executable, root string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>serve</string>
		<string>--desktop-dir</string>
		<string>%s</string>
		<string>--plugins-dir</string>
		<string>%s</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, label, html.EscapeString(executable), html.EscapeString(root), html.EscapeString(pluginhost.DefaultDataDir()), html.EscapeString(filepath.Join(root, "serve.log")))
}

func privateDesktopDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0700) {
		return fmt.Errorf("expected a private MyCode background directory: %s", dir)
	}
	return nil
}

// launchDetachedServe starts `mycode serve --desktop-dir <root>` detached from
// the desktop app, wiring stdout/stderr to serve.log and delegating OS-specific
// process group detachment to configure.
func launchDetachedServe(executable, root string, configure func(*exec.Cmd)) error {
	if err := privateDesktopDirectory(root); err != nil {
		return err
	}
	logPath := filepath.Join(root, "serve.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("open MyCode background log: %w", err)
	}
	cmd := exec.Command(executable, "serve", "--desktop-dir", root)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if configure != nil {
		configure(cmd)
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start MyCode background service: %w", err)
	}
	_ = logFile.Close()
	go func() { _ = cmd.Wait() }()
	return nil
}

func runDesktopServe(dir, pluginsDir string, safeMode bool) error {
	if err := privateDesktopDirectory(dir); err != nil {
		return err
	}
	socket := filepath.Join(dir, "mycode.sock")
	if info, err := os.Lstat(socket); err == nil {
		if runtime.GOOS != "windows" && info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("background socket path is occupied: %s", socket)
		}
		conn, dialErr := net.DialTimeout("unix", socket, 250*time.Millisecond)
		if dialErr == nil {
			conn.Close()
			return errors.New("MyCode background service is already running")
		}
		if err := os.Remove(socket); err != nil {
			return err
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()

	agent.HydrateShellPATH()
	reg := agent.NewCoreRegistry()
	agent.SetDefaultRegistry(reg)
	runs := newDesktopRuns(filepath.Join(dir, "runs"), agent.NewExecRunnerWithRegistry(reg))
	if pluginMgr, pErr := pluginhost.NewManager(context.Background(), pluginhost.ManagerConfig{
		DataDir:     pluginsDir,
		Role:        plugin.RoleBackgroundWorker,
		SafeMode:    safeMode,
		CatalogDirs: pluginhost.DefaultCatalogDirs(),
	}); pErr == nil {
		pluginMgr.BindProviderRegistry(reg)
		if sErr := pluginMgr.Start(context.Background()); sErr == nil {
			runs.plugins = pluginMgr
			if !safeMode && filepath.Base(dir) == "background" && privateDesktopDirectory(filepath.Dir(dir)) == nil {
				if err := runs.startPush(filepath.Dir(dir), pluginMgr.BackgroundPushConfig); err != nil {
					fmt.Fprintln(os.Stderr, "MyPush: background outbox unavailable")
				}
			}
		} else {
			_ = pluginMgr.Close(context.Background())
		}
	}
	defer runs.close()
	runs.hooks, err = agent.StartHookServer("", runs.hook)
	if err != nil {
		return fmt.Errorf("start background agent hooks: %w", err)
	}
	srv := &http.Server{Handler: runs, ReadHeaderTimeout: 5 * time.Second}
	defer srv.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go runs.retireWhenIdle(ctx, stop)
	return serveWithGracefulShutdown(ctx, srv, func() error { return srv.Serve(listener) })
}
