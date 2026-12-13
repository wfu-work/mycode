package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"mycode/internal/process"
)

func buildPiArgs(req RunRequest, rpc bool) []string {
	var args []string
	if rpc {
		args = append(args, "--mode", "rpc")
	}
	if req.SessionID != "" {
		args = append(args, "--session", req.SessionID)
	}
	if model := strings.TrimSpace(req.Model); model != "" {
		args = append(args, "--model", model)
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		args = append(args, "--thinking", effort)
	}
	return args
}

func startPi(ctx context.Context, bin string, req RunRequest, emit func(Event)) (*RunHandle, error) {
	if name, args := SplitSlashCommand(req.Prompt); name == "compact" && len(req.Images) == 0 {
		return startPiCompact(ctx, bin, req, args, emit), nil
	}
	if h := discoverGoalCommands(ctx, bin, req, emit, piCommands); h != nil {
		return h, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return startPiRPC(ctx, bin, req, emit)
}

func piCommand(bin string, args []string) (string, []string, error) {
	if runtime.GOOS != "windows" || !strings.EqualFold(filepath.Ext(bin), ".cmd") {
		return bin, args, nil
	}
	// Use the official launcher or npm entry point directly so argv doesn't go through cmd.exe.
	dir := filepath.Dir(bin)
	for _, script := range []string{
		filepath.Join(dir, "pi-launcher.js"),
		filepath.Join(dir, "node_modules", "@earendil-works", "pi-coding-agent", "dist", "cli.js"),
		filepath.Join(dir, "node_modules", "@mariozechner", "pi-coding-agent", "dist", "cli.js"),
	} {
		if info, err := os.Stat(script); err == nil && info.Mode().IsRegular() {
			node := filepath.Join(dir, "node.exe")
			if info, err := os.Stat(node); err != nil || !info.Mode().IsRegular() {
				node, err = ResolveCLI("node")
				if err != nil {
					return "", nil, err
				}
			}
			return node, append([]string{script}, args...), nil
		}
	}
	return "", nil, fmt.Errorf("Pi launcher not found next to %s", bin)
}

// FetchPiModels lists models available to the installed Pi CLI.
func FetchPiModels(ctx context.Context, bin string) ([]ModelChoice, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	bin, args, err := piCommand(bin, []string{"--list-models"})
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	process.HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parsePiModels(string(out)), nil
}

func parsePiModels(out string) []ModelChoice {
	models := DefaultModels(ProviderPi)
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || (fields[4] != "yes" && fields[4] != "no") {
			continue
		}
		id := fields[0] + "/" + fields[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		model := ModelChoice{ID: id, Label: id, IconKind: inferIconKindWithFallback(id, "", "pi")}
		if fields[4] == "yes" {
			model.Efforts = standardEfforts(false)
		}
		models = append(models, model)
	}
	return models
}
