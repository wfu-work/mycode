package agent

import (
	"bytes"
	"context"
	"encoding/json"
)

func zcodeCommands(ctx context.Context, binPath string, req RunRequest) ([]SlashCommand, error) {
	ctx, cancel := context.WithTimeout(ctx, slashCommandListTimeout)
	defer cancel()
	cmd, err := newCLIProcess(req, binPath, []string{"commands", "list", "--json"}, nil)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.kill() })
	defer stop()
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	var result struct {
		Commands []struct {
			Name                  string `json:"name"`
			Description           string `json:"description"`
			ArgumentHint          string `json:"argumentHint"`
			DisableNonInteractive bool   `json:"disableNonInteractive"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		return nil, err
	}
	var commands []SlashCommand
	for _, command := range result.Commands {
		if name := slashCommandName(command.Name); name != "" && !command.DisableNonInteractive {
			commands = append(commands, SlashCommand{Name: name, Description: command.Description, InputHint: command.ArgumentHint})
		}
	}
	return commands, nil
}
