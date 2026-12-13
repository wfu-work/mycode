package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
)

// A CLI may publish commands before session/new returns its ID. Keep those
// snapshots separate until we know which session belongs to this thread.
type acpCommandSet struct {
	mu        sync.Mutex
	ready     chan struct{}
	sessionID string
	pending   map[string]acpCommandList
	current   acpCommandList
	modes     []acpAvailableCommand
}

type acpCommandList struct {
	commands []acpAvailableCommand
	kiro     bool
}

func (c *acpCommandSet) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ready = nil
	c.sessionID = ""
	c.current = acpCommandList{}
	c.pending = nil
	c.modes = nil
}

func (c *acpCommandSet) publish(emit func(Event)) {
	commands := c.current.commands
	if len(c.modes) > 0 {
		commands = append(slices.Clone(commands), c.modes...)
	}
	if commands != nil {
		emit(Event{Kind: EventCommands, Commands: acpSlashCommands(commands)})
	}
}

func (c *acpCommandSet) update(id string, list acpCommandList, emit func(Event)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionID == "" {
		if c.pending == nil {
			c.pending = make(map[string]acpCommandList)
		}
		c.pending[id] = list
		return
	}
	if id != "" && id != c.sessionID {
		return
	}
	c.current = list
	if c.ready != nil {
		close(c.ready)
		c.ready = nil
	}
	c.publish(emit)
}

func (c *acpCommandSet) bind(id string, modes []acpAvailableCommand, emit func(Event)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessionID == id {
		return
	}
	c.sessionID = id
	c.modes = modes
	list, ok := c.pending[id]
	if !ok {
		list, ok = c.pending[""]
	}
	if !ok {
		c.ready = make(chan struct{})
	}
	c.pending = nil
	// Clear the previous menu even when the new session advertises nothing.
	if list.commands == nil {
		list.commands = []acpAvailableCommand{}
	}
	c.current = list
	c.publish(emit)
}

func (c *acpCommandSet) kiroCommand(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return name != "" && c.current.kiro && slices.ContainsFunc(c.current.commands, func(cmd acpAvailableCommand) bool {
		return slashCommandName(cmd.Name) == name
	})
}

func (c *acpCommandSet) kiroAvailable(raw json.RawMessage, emit func(Event)) {
	var p struct {
		SessionID string
		Commands  []struct {
			Name, Description string
			Meta              struct {
				Local bool
				Hint  string
			}
		}
	}
	if json.Unmarshal(raw, &p) != nil || p.Commands == nil {
		return
	}
	list := make([]acpAvailableCommand, 0, len(p.Commands))
	for _, cmd := range p.Commands {
		if cmd.Meta.Local {
			continue
		}
		list = append(list, acpAvailableCommand{Name: cmd.Name, Description: cmd.Description, Input: &acpCommandInput{Hint: cmd.Meta.Hint}})
	}
	c.update(p.SessionID, acpCommandList{commands: list, kiro: true}, emit)
}

func (w *acpPersistentWorker) executeKiroCommand(ctx context.Context, id, name, args string, emit func(Event)) error {
	values := map[string]string{}
	if args != "" {
		values["value"] = args
	}
	resp, err := w.callRPC(ctx, "_kiro.dev/commands/execute", map[string]any{
		"sessionId": id, "command": map[string]any{"command": name, "args": values},
	})
	if err != nil {
		return err
	}
	if resp.Error != nil {
		return errors.New(resp.Error.Message)
	}
	var result struct {
		Message string
		Data    json.RawMessage
		Success *bool
	}
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		return err
	}
	body := result.Message
	if len(result.Data) > 0 && string(result.Data) != "null" {
		body = strings.TrimSpace(body + "\n" + string(result.Data))
	}
	if result.Success != nil && !*result.Success {
		return errors.New(firstNonEmpty(body, "Kiro command failed"))
	}
	if body != "" {
		emit(Event{Kind: EventText, Text: body})
	}
	return nil
}

// Cline exposes Plan and Act as session modes. Only offer modes advertised
// by this session, and pass any trailing instructions as a separate prompt.
func clineModeCommands(session acpSessionResult, prompt string) ([]acpAvailableCommand, string, string) {
	name, args := SplitSlashCommand(prompt)
	var mode string
	var commands []acpAvailableCommand
	for _, id := range session.availableModeIDs() {
		if id != "plan" && id != "act" {
			continue
		}
		commands = append(commands, acpAvailableCommand{Name: id})
		if name == id {
			mode = id
			prompt = args
		}
	}
	return commands, mode, prompt
}
