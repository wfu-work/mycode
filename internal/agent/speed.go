package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"time"

	"mycode/internal/process"
)

func HasServiceTier(tiers []ServiceTier, id string) bool {
	return slices.ContainsFunc(tiers, func(t ServiceTier) bool { return t.ID == id })
}

func appendTier(tiers []ServiceTier, tier ServiceTier) []ServiceTier {
	tier.ID = strings.TrimSpace(tier.ID)
	if tier.ID == "" || HasServiceTier(tiers, tier.ID) {
		return tiers
	}
	return append(tiers, tier)
}

func codexServiceTiers(list []ServiceTier, legacy []string) []ServiceTier {
	// Legacy names can differ from IDs for the same tier (fast vs priority).
	if len(list) == 0 {
		for _, id := range legacy {
			list = append(list, ServiceTier{ID: id})
		}
	}
	tiers := []ServiceTier{{ID: "default"}}
	for _, tier := range list {
		tiers = appendTier(tiers, tier)
	}
	if len(tiers) == 1 {
		return nil
	}
	return tiers
}

func appendClaudeSettings(args []string, tier, hookURL string) []string {
	settings := map[string]any{}
	if tier == "fast" || tier == "default" {
		settings["fastMode"] = tier == "fast"
	}
	if hookURL != "" {
		// Stop runs after the turn, when the transcript can be resumed on disk.
		settings["hooks"] = map[string]any{"Stop": []any{map[string]any{
			"hooks": []any{map[string]any{"type": "http", "url": hookURL, "timeout": 3}},
		}}}
	}
	if len(settings) == 0 {
		return args
	}
	data, _ := json.Marshal(settings)
	return append(args, "--settings", string(data))
}

// list_models is a control request, never a prompt. Older CLIs can reject
// it, in which case the existing settings-based catalog stays intact.
func probeClaudeSpeed(ctx context.Context, bin, dir string, models []ModelChoice) bool {
	if bin == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, acpModelProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-p",
		"--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`)
	process.HideConsoleWindow(cmd)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	cmd.Stdin = strings.NewReader(`{"type":"control_request","request_id":"mycode-models","request":{"subtype":"list_models"}}` + "\n")
	output, err := cmd.Output()
	if err != nil {
		return false
	}
	for line := range bytes.Lines(output) {
		var msg struct {
			Type     string
			Response struct {
				Subtype  string
				Response struct {
					Models []struct {
						Value, ResolvedModel       string
						SupportsFastMode, Disabled bool
					}
				}
			}
		}
		if json.Unmarshal(line, &msg) != nil || msg.Type != "control_response" || msg.Response.Subtype != "success" || len(msg.Response.Response.Models) == 0 {
			continue
		}
		fast := map[string]bool{}
		var defaultModel string
		for _, row := range msg.Response.Response.Models {
			if row.Disabled {
				continue
			}
			if row.Value == "default" {
				defaultModel = row.ResolvedModel
			}
			if row.SupportsFastMode {
				fast[row.Value] = true
				if row.ResolvedModel != "" {
					fast[row.ResolvedModel] = true
				}
			}
		}
		for i, model := range models {
			if fast[model.ID] || model.ID == "" && (fast["default"] || fast[defaultModel]) {
				models[i].ServiceTiers = []ServiceTier{{ID: "default"}, {ID: "fast"}}
			}
		}
		return true
	}
	return false
}
