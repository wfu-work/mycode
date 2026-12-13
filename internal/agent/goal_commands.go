package agent

import (
	"context"
	"slices"
	"strings"
)

// GoalControl keeps the UI action separate from the provider's command grammar.
type GoalControl struct {
	LabelKey string
	Prompt   string
}

func GoalControls(provider Provider) []GoalControl {
	status := GoalControl{"goal.status", "/goal"}
	pause := GoalControl{"goal.pause", "/goal pause"}
	resume := GoalControl{"goal.resume", "/goal resume"}
	clearGoal := GoalControl{"goal.clear", "/goal clear"}
	off := GoalControl{"goal.off", "/goal off"}
	switch provider {
	case ProviderClaude, ProviderCodeBuddy:
		return []GoalControl{status, clearGoal}
	case ProviderCodex, ProviderOpenCode, ProviderHermes, ProviderQwen, ProviderDSH, ProviderOhMyPi, ProviderPi:
		return []GoalControl{status, pause, resume, clearGoal}
	case ProviderKimi:
		return []GoalControl{status, pause, resume, {"goal.clear", "/goal cancel"}}
	case ProviderGrok:
		return []GoalControl{status, pause, resume}
	case ProviderKiro, ProviderMiMoCode:
		return []GoalControl{clearGoal}
	case ProviderZCode:
		return []GoalControl{resume}
	case ProviderCline:
		return []GoalControl{{"goal.status", "/goal status"}, off}
	case ProviderCopilot:
		return []GoalControl{off}
	}
	return nil
}

// GoalCommand returns the advertised spelling, including native aliases.
// Droid enters mission planning first and takes the objective separately.
func GoalCommand(p Provider, commands []SlashCommand) string {
	has := func(name string) bool {
		return slices.ContainsFunc(commands, func(c SlashCommand) bool { return c.Name == name })
	}
	if has("goal") {
		return "goal"
	}
	if p == ProviderCopilot && has("autopilot") {
		return "autopilot"
	}
	if p == ProviderDroid {
		for _, name := range []string{"missions", "mission", "enter-mission"} {
			if has(name) {
				return name
			}
		}
	}
	return ""
}

func goalFallback(prompt string, emit func(Event)) {
	if emit != nil {
		emit(Event{Kind: EventGoalFallback, Text: prompt})
	}
}

func IsGoalCommand(provider Provider, prompt string) bool {
	name, _ := SplitSlashCommand(prompt)
	if name == "goal" {
		return true
	}
	return provider == ProviderCopilot && name == "autopilot" || provider == ProviderDroid && (name == "missions" || name == "mission" || name == "enter-mission")
}

// Some ACP servers send unrecognized slash commands to the model as plain
// prompts. Wait for this session's list only when invoking a goal command.
func (c *acpCommandSet) prepareGoal(ctx context.Context, req *RunRequest, emit func(Event)) bool {
	if !IsGoalCommand(req.Provider, req.Prompt) {
		return true
	}
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	if ready != nil {
		wait, cancel := context.WithTimeout(ctx, slashCommandListTimeout)
		defer cancel()
		select {
		case <-ready:
		case <-wait.Done():
		}
	}
	if ctx.Err() != nil {
		return false
	}
	c.mu.Lock()
	list := c.current.commands
	c.mu.Unlock()
	commands := acpSlashCommands(list)
	name, args := SplitSlashCommand(req.Prompt)
	command := GoalCommand(req.Provider, commands)
	if slices.ContainsFunc(commands, func(c SlashCommand) bool { return c.Name == name }) {
		command = name
	}
	if command == "" || req.Provider == ProviderDroid && command != "goal" && args != "" {
		goalFallback(req.Prompt, emit)
		return false
	}
	if name != command {
		req.Prompt = "/" + command + strings.TrimPrefix(strings.TrimSpace(req.Prompt), "/"+name)
	}
	return true
}

// Pi and ZCode discover commands in a separate process before submitting input.
func discoverGoalCommands(ctx context.Context, bin string, req RunRequest, emit func(Event), discover func(context.Context, string, RunRequest) ([]SlashCommand, error)) *RunHandle {
	if emit == nil && !IsGoalCommand(req.Provider, req.Prompt) {
		return nil
	}
	commands, err := discover(ctx, bin, req)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		commands = nil
	} else if emit != nil {
		emit(Event{Kind: EventCommands, Commands: commands})
	}
	return unsupportedGoal(req, commands, emit)
}

func unsupportedGoal(req RunRequest, commands []SlashCommand, emit func(Event)) *RunHandle {
	name, _ := SplitSlashCommand(req.Prompt)
	if name != "goal" || GoalCommand(req.Provider, commands) != "" {
		return nil
	}
	goalFallback(req.Prompt, emit)
	if emit != nil {
		emit(Event{Kind: EventDone})
	}
	done := make(chan struct{})
	close(done)
	return NewRunHandle(nil, done)
}
