package remote

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"mycode/internal/config"
	"mycode/internal/mcp"
)

// SavedCLIDevice stores an optional named remote MyCode host endpoint for `--device <name>`.
type SavedCLIDevice struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// RunMCPCLI launches the built-in stdio JSON-RPC 2.0 MCP server (`mycode mcp`).
func RunMCPCLI(args []string, version string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runMCPCLIWithIO(ctx, args, version, os.Stdin, os.Stdout, os.Stderr)
}

func runMCPCLIWithIO(ctx context.Context, args []string, version string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(errOut)
	tasksOnly := fs.Bool("tasks-only", false, "Restrict exposed MCP tools to workspace/thread task operations")
	withPeers := fs.Bool("with-peers", false, "Expose list_peers and cycle-guarded ask_peer delegation tools")
	withBrowser := fs.Bool("with-browser", false, "Enable scoped Browser Use headless tools with action previews")
	withMobile := fs.Bool("with-mobile", false, "Expose Mobile Use (mobile_*) automation tools via mycode-device-mirror plugin")
	threadID := fs.String("thread", "", "Scoped current thread ID (defaults to $MYCODE_THREAD)")
	fromAgent := fs.String("from", "", "Calling agent name for cycle prevention (defaults to $MYCODE_FROM_AGENT)")
	accessMode := fs.String("access", "", "Access policy (workspace, readonly, full; defaults to $MYCODE_ACCESS)")
	serverURL := fs.String("server", "", "MyCode server base URL (defaults to $MYCODE_SERVER_URL or http://127.0.0.1:9420)")
	token := fs.String("token", "", "Bearer auth token (defaults to $MYCODE_TOKEN)")
	device := fs.String("device", "", "Named device endpoint from cli-devices.json")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	backend := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	srv := mcp.NewServer(backend, mcp.Options{
		Version:     version,
		TasksOnly:   *tasksOnly,
		WithPeers:   *withPeers,
		WithBrowser: *withBrowser,
		WithMobile:  *withMobile,
		ThreadID:    *threadID,
		FromAgent:   *fromAgent,
		AccessMode:  *accessMode,
	})
	return srv.ServeStdio(ctx, in, out)
}

// RunThreadsCLI handles `mycode threads [--json] [--device <name>] [--project <name>] [--status <st>]`.
func RunThreadsCLI(args []string) error {
	return runThreadsCLIWithIO(context.Background(), args, os.Stdout, os.Stderr)
}

func runThreadsCLIWithIO(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("threads", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "Output JSON")
	device := fs.String("device", "", "Target named device")
	project := fs.String("project", "", "Filter by project name or path")
	status := fs.String("status", "", "Filter by thread status")
	serverURL := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	be := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	threads, err := be.ListThreads(ctx, *project, *status)
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(out, threads)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tAGENT\tPROJECT\tTITLE")
	for _, th := range threads {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", th.ID, th.Status, th.Provider, th.RepoName, th.Title)
	}
	return tw.Flush()
}

// RunRunCLI handles `mycode run [--device ...] --project <dir> [--agent <p>] [--wait] <prompt>`.
func RunRunCLI(args []string) error {
	return runRunCLIWithIO(context.Background(), args, os.Stdout, os.Stderr)
}

func runRunCLIWithIO(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "Output JSON")
	device := fs.String("device", "", "Target named device")
	project := fs.String("project", "", "Project directory or registered name")
	agentName := fs.String("agent", "claude", "Coding agent provider (claude, codex, antigravity, gemini, ...)")
	model := fs.String("model", "", "Optional model ID")
	mode := fs.String("mode", "", "Workspace mode: worktree, main, or quick")
	wait := fs.Bool("wait", false, "Wait for the agent turn to finish")
	timeout := fs.Duration("timeout", 5*time.Minute, "Maximum wait duration when --wait is set")
	serverURL := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	prompt := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if prompt == "" {
		return errors.New("usage: mycode run [--project <dir>] [--agent <provider>] [--wait] <prompt>")
	}

	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	be := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	be.WaitTimeout = *timeout
	detail, err := be.RunThread(ctx, mcp.RunThreadRequest{
		Project:       *project,
		Prompt:        prompt,
		Agent:         *agentName,
		Model:         *model,
		WorkspaceMode: *mode,
		Wait:          *wait,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(out, detail)
	}
	fmt.Fprintf(out, "thread: %s (%s · %s)\n", detail.ID, detail.Provider, detail.Status)
	if reply := lastAssistantReply(detail.Messages); reply != "" {
		fmt.Fprintln(out, reply)
	}
	return nil
}

// RunSayCLI handles `mycode say [--device ...] [--wait] <thread-id> <prompt>`.
func RunSayCLI(args []string) error {
	return runSayCLIWithIO(context.Background(), args, os.Stdout, os.Stderr)
}

func runSayCLIWithIO(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("say", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "Output JSON")
	device := fs.String("device", "", "Target named device")
	wait := fs.Bool("wait", false, "Wait for the agent turn to finish")
	timeout := fs.Duration("timeout", 5*time.Minute, "Maximum wait duration when --wait is set")
	serverURL := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest := fs.Args()
	if len(rest) < 2 {
		return errors.New("usage: mycode say [--wait] <thread-id> <prompt>")
	}
	threadID := strings.TrimSpace(rest[0])
	prompt := strings.TrimSpace(strings.Join(rest[1:], " "))

	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	be := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	be.WaitTimeout = *timeout
	detail, err := be.SayThread(ctx, mcp.SayThreadRequest{
		ThreadID: threadID,
		Prompt:   prompt,
		Wait:     *wait,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(out, detail)
	}
	fmt.Fprintf(out, "thread: %s (%s)\n", detail.ID, detail.Status)
	if reply := lastAssistantReply(detail.Messages); reply != "" {
		fmt.Fprintln(out, reply)
	}
	return nil
}

// RunDevicesCLI handles `mycode devices [--json]`.
func RunDevicesCLI(args []string) error {
	return runDevicesCLIWithIO(context.Background(), args, os.Stdout, os.Stderr)
}

func runDevicesCLIWithIO(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("devices", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "Output JSON")
	device := fs.String("device", "", "Target named device")
	serverURL := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	be := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	devices, err := be.ListDevices(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(out, devices)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tLAST SEEN")
	for _, d := range devices {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", d.ID, d.Name, d.LastSeenAt)
	}
	return tw.Flush()
}

// RunPeersCLI handles `mycode peers [--json]`.
func RunPeersCLI(args []string) error {
	return runPeersCLIWithIO(context.Background(), args, os.Stdout, os.Stderr)
}

func runPeersCLIWithIO(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("peers", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "Output JSON")
	device := fs.String("device", "", "Target named device")
	serverURL := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	be := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	peers, err := be.ListPeers(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(out, peers)
	}
	tw := tabwriter.NewWriter(out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tINSTALLED\tVERSION")
	for _, p := range peers {
		fmt.Fprintf(tw, "%s\t%s\t%t\t%s\n", p.ID, p.Name, p.Installed, p.Version)
	}
	return tw.Flush()
}

// RunAskCLI handles `mycode ask [--device ...] [--project <dir>] [--wait] <peer> <prompt>`.
func RunAskCLI(args []string) error {
	return runAskCLIWithIO(context.Background(), args, os.Stdout, os.Stderr)
}

func runAskCLIWithIO(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("ask", flag.ContinueOnError)
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "Output JSON")
	device := fs.String("device", "", "Target named device")
	project := fs.String("project", "", "Optional project path or name")
	wait := fs.Bool("wait", true, "Wait for peer answer")
	timeout := fs.Duration("timeout", 5*time.Minute, "Maximum wait duration")
	serverURL := fs.String("server", "", "MyCode server base URL")
	token := fs.String("token", "", "Bearer auth token")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest := fs.Args()
	if len(rest) < 2 {
		return errors.New("usage: mycode ask [--project <dir>] [--wait=true|false] <peer> <prompt>")
	}
	peer := strings.TrimSpace(rest[0])
	prompt := strings.TrimSpace(strings.Join(rest[1:], " "))

	resolvedURL, resolvedToken, err := resolveCLITarget(*serverURL, *token, *device)
	if err != nil {
		return err
	}
	be := mcp.NewHTTPBackend(resolvedURL, resolvedToken)
	be.WaitTimeout = *timeout
	resp, err := be.AskPeer(ctx, mcp.AskPeerRequest{
		Peer:    peer,
		Prompt:  prompt,
		Project: *project,
		Wait:    *wait,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(out, resp)
	}
	if resp.Reply != "" {
		fmt.Fprintln(out, resp.Reply)
	} else {
		fmt.Fprintf(out, "thread: %s (%s · %s)\n", resp.Thread.ID, resp.Thread.Provider, resp.Thread.Status)
	}
	return nil
}

func resolveCLITarget(flagURL, flagToken, deviceName string) (string, string, error) {
	url := strings.TrimSpace(flagURL)
	token := strings.TrimSpace(flagToken)
	if name := strings.TrimSpace(deviceName); name != "" {
		devs, err := loadSavedCLIDevices()
		if err != nil {
			return "", "", fmt.Errorf("load saved CLI devices: %w", err)
		}
		matched := false
		for _, d := range devs {
			if strings.EqualFold(strings.TrimSpace(d.Name), name) {
				if url == "" {
					url = strings.TrimSpace(d.URL)
				}
				if token == "" {
					token = strings.TrimSpace(d.Token)
				}
				matched = true
				break
			}
		}
		if !matched {
			return "", "", fmt.Errorf("unknown device %q (configure it in cli-devices.json or pass --server)", name)
		}
	}
	if url == "" {
		url = strings.TrimSpace(os.Getenv("MYCODE_SERVER_URL"))
	}
	if url == "" {
		url = "http://127.0.0.1:9420"
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("MYCODE_TOKEN"))
	}
	return url, token, nil
}

func loadSavedCLIDevices() ([]SavedCLIDevice, error) {
	dataDir, err := config.DataDir()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "cli-devices.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var devs []SavedCLIDevice
	if err := json.Unmarshal(raw, &devs); err != nil {
		return nil, err
	}
	return devs, nil
}

func writePrettyJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func lastAssistantReply(msgs []mcp.MessageSummary) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Text) != "" {
			return msgs[i].Text
		}
	}
	return ""
}
