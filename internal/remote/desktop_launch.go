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

func (c *DesktopClient) launch(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return errors.New("background agent service requires macOS")
	}
	if err := privateDesktopDirectory(c.root); err != nil {
		return err
	}
	label := fmt.Sprintf("com.xiaoxi.mycode.background.%x", sha256.Sum256([]byte(c.root+"\x00"+c.executable)))[:36]
	target := fmt.Sprintf("gui/%d", os.Getuid())
	plist := filepath.Join(c.root, "LaunchAgent.plist")
	data := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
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
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, label, html.EscapeString(c.executable), html.EscapeString(c.root), html.EscapeString(filepath.Join(c.root, "serve.log")))
	if err := os.WriteFile(plist, []byte(data), 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", target, plist)
	if output, err := cmd.CombinedOutput(); err != nil {
		// A previous MyCode instance may already have registered the job. Without
		// -k, kickstart preserves any agent tasks in the existing process.
		restart := exec.CommandContext(ctx, "/bin/launchctl", "kickstart", target+"/"+label)
		if restartOutput, kickErr := restart.CombinedOutput(); kickErr != nil && c.ping(ctx) != nil {
			return fmt.Errorf("start MyCode background service: %s%s%w", output, restartOutput, kickErr)
		}
	}
	return nil
}

func privateDesktopDirectory(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 {
		return fmt.Errorf("expected a private MyCode background directory: %s", dir)
	}
	return nil
}

func runDesktopServe(dir, pluginsDir string, safeMode bool) error {
	if err := privateDesktopDirectory(dir); err != nil {
		return err
	}
	socket := filepath.Join(dir, "mycode.sock")
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("background socket path is occupied: %s", socket)
		}
		conn, err := net.DialTimeout("unix", socket, 250*time.Millisecond)
		if err == nil {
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
