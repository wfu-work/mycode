package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

func fetchCodexAppServerModels(ctx context.Context, bin, workDir string) ([]ModelChoice, error) {
	req := RunRequest{Provider: ProviderCodex, WorktreePath: workDir}
	cmd, err := newCLIProcess(req, bin, buildCodexAppServerArgs(req), nil)
	if err != nil {
		return nil, err
	}
	return withModelProbe(ctx, cmd, func(rpc modelProbeRPC) ([]ModelChoice, error) {
		if _, err := rpc.call("initialize", map[string]any{
			"clientInfo": map[string]any{"name": "mycode", "version": "1.0.0"},
		}); err != nil {
			return nil, err
		}
		if err := rpc.notify("initialized"); err != nil {
			return nil, err
		}

		models := []ModelChoice{{Label: "Default (CLI)", IconKind: "codex"}}
		seen := map[string]bool{"": true}
		cursors := map[string]bool{"": true}
		params := map[string]any{"limit": 100, "includeHidden": false}
		for {
			raw, err := rpc.call("model/list", params)
			if err != nil {
				return nil, err
			}
			var page codexModelPage
			if err := json.Unmarshal(raw, &page); err != nil {
				return nil, err
			}
			for _, row := range page.Data {
				id := strings.TrimSpace(firstNonEmpty(row.Model, row.ID))
				if row.Hidden || seen[id] {
					continue
				}
				seen[id] = true
				model := ModelChoice{ID: id, Label: firstNonEmpty(row.DisplayName, id), IconKind: "codex", DefaultEffort: row.DefaultReasoningEffort}
				for _, choice := range row.SupportedReasoningEfforts {
					if level := strings.TrimSpace(choice.ReasoningEffort); level != "" {
						model.Efforts = append(model.Efforts, EffortOption{Level: level, Label: EffortDisplayLabel(level)})
					}
				}
				slices.SortStableFunc(model.Efforts, func(a, b EffortOption) int { return effortRank(a.Level) - effortRank(b.Level) })
				model.ServiceTiers = codexServiceTiers(row.ServiceTiers, row.AdditionalSpeedTiers)
				if row.IsDefault {
					models[0].ServiceTiers = model.ServiceTiers
				}
				models = append(models, model)
			}
			if cursors[page.NextCursor] {
				break
			}
			cursors[page.NextCursor] = true
			params["cursor"] = page.NextCursor
		}
		if len(models) == 1 {
			return nil, nil
		}
		// The provider's recommended model may differ from the workspace default.
		var result struct {
			Config struct {
				Model string `json:"model"`
				Tier  string `json:"service_tier"`
			} `json:"config"`
		}
		if raw, err := rpc.call("config/read", map[string]string{"cwd": workDir}); err == nil && json.Unmarshal(raw, &result) == nil {
			if result.Config.Model != "" {
				models[0].ServiceTiers = nil
				for _, m := range models[1:] {
					if m.ID == result.Config.Model {
						models[0].ServiceTiers = m.ServiceTiers
						break
					}
				}
			}
			for i, m := range models {
				if HasServiceTier(m.ServiceTiers, result.Config.Tier) {
					models[i].ConfiguredTier = result.Config.Tier
				}
			}
		}
		return models, nil
	})
}

type codexModelPage struct {
	NextCursor string `json:"nextCursor"`
	Data       []struct {
		IsDefault                 bool          `json:"isDefault"`
		ServiceTiers              []ServiceTier `json:"serviceTiers"`
		AdditionalSpeedTiers      []string      `json:"additionalSpeedTiers"`
		ID                        string        `json:"id"`
		Model                     string        `json:"model"`
		DisplayName               string        `json:"displayName"`
		Hidden                    bool          `json:"hidden"`
		DefaultReasoningEffort    string        `json:"defaultReasoningEffort"`
		SupportedReasoningEfforts []struct {
			ReasoningEffort string `json:"reasoningEffort"`
		} `json:"supportedReasoningEfforts"`
	} `json:"data"`
}
