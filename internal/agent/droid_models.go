package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
)

// Stream JSON-RPC exposes tokenMultiplier without creating a chat session.
// Only model discovery uses this protocol. Chat still runs over ACP.
func probeDroidModels(ctx context.Context, bin, workDir string) ([]ModelChoice, error) {
	if workDir == "" {
		workDir = os.TempDir()
	}
	req := RunRequest{Provider: ProviderDroid, WorktreePath: workDir}
	args := []string{"exec", "--input-format", "stream-jsonrpc", "--output-format", "stream-jsonrpc"}
	cmd, err := newCLIProcess(req, bin, args, nil)
	if err != nil {
		return nil, err
	}
	return withModelProbe(ctx, cmd, func(rpc modelProbeRPC) ([]ModelChoice, error) {
		raw, err := rpc.request(droidListModelsRequest)
		if err != nil {
			return nil, err
		}
		return parseDroidModels(raw)
	})
}

func droidListModelsRequest(id int64) map[string]any {
	// Factory requires string request IDs and version fields in the JSON-RPC envelope.
	return map[string]any{
		"jsonrpc": "2.0", "type": "request", "id": strconv.FormatInt(id, 10),
		"factoryApiVersion": "1.0.0", "factoryProtocolVersion": "1.406.0",
		"method": "droid.list_models", "params": map[string]any{},
	}
}

func parseDroidModels(raw []byte) ([]ModelChoice, error) {
	var catalog struct {
		Models []struct {
			ID              string   `json:"id"`
			DisplayName     string   `json:"displayName"`
			Disabled        bool     `json:"disabled"`
			Custom          bool     `json:"isCustom"`
			Multiplier      float64  `json:"tokenMultiplier"`
			Efforts         []string `json:"supportedReasoningEfforts"`
			Default         string   `json:"defaultReasoningEffort"`
			DisabledEfforts []string `json:"disabledReasoningEfforts"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &catalog); err != nil {
		return nil, err
	}
	var models []ModelChoice
	for _, row := range catalog.Models {
		id := strings.TrimSpace(row.ID)
		if id == "" || row.Disabled {
			continue
		}
		label := strings.TrimSpace(firstNonEmpty(row.DisplayName, id))
		model := ModelChoice{ID: id, Label: label, IconKind: inferIconKindWithFallback(id, label, "droid")}
		if !row.Custom && !strings.HasPrefix(id, "custom:") && row.Multiplier > 0 {
			model.TokenMultiplier = row.Multiplier
		}
		for i, level := range row.Efforts {
			if level == "" || level == "off" || level == "none" || slices.Contains(row.DisabledEfforts, level) {
				continue
			}
			// The effort level is also the submenu item key.
			if slices.Contains(row.Efforts[:i], level) {
				continue
			}
			model.Efforts = append(model.Efforts, EffortOption{Level: level, Label: EffortDisplayLabel(level)})
			if level == row.Default {
				model.DefaultEffort = level
			}
		}
		models = append(models, model)
	}
	return models, nil
}
