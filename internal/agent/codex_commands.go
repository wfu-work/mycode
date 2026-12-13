package agent

import (
	"encoding/json"
	"strings"
)

const codexSkillCommandPrefix = "skill:"

type codexSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Enabled     *bool  `json:"enabled"`
}

func codexSkillCommands(raw json.RawMessage) ([]SlashCommand, map[string]codexSkill, error) {
	var result struct {
		Data []struct {
			Skills []codexSkill `json:"skills"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, nil, err
	}
	var commands []SlashCommand
	skills := make(map[string]codexSkill)
	for _, entry := range result.Data {
		for _, skill := range entry.Skills {
			if skill.Name == "" || slashCommandName(skill.Name) != skill.Name || skill.Path == "" || (skill.Enabled != nil && !*skill.Enabled) {
				continue
			}
			name := codexSkillCommandPrefix + skill.Name
			if _, exists := skills[name]; exists {
				continue
			}
			skills[name] = skill
			commands = append(commands, SlashCommand{Name: name, Description: skill.Description})
		}
	}
	return commands, skills, nil
}

func codexSlashTurn(req RunRequest, sessionID string, skills map[string]codexSkill, params map[string]any) (string, map[string]any) {
	name, args := SplitSlashCommand(req.Prompt)
	if len(req.Images) == 0 {
		switch name {
		case "goal":
			return codexGoalRequest(args, sessionID)
		case "compact":
			if args == "" {
				return "thread/compact/start", map[string]any{"threadId": sessionID}
			}
		case "review":
			target := map[string]string{"type": "uncommittedChanges"}
			if args != "" {
				target = map[string]string{"type": "custom", "instructions": args}
			}
			return "review/start", map[string]any{"threadId": sessionID, "target": target}
		}
	}
	if skill, ok := skills[name]; ok {
		text := strings.TrimSpace("$" + skill.Name + " " + args)
		input := buildCodexAppServerInput(text, req.Images)
		params["input"] = append(input, map[string]any{"type": "skill", "name": skill.Name, "path": skill.Path})
	}
	if req.ServiceTier != "" {
		params["serviceTier"] = req.ServiceTier
	}
	return "turn/start", params
}
