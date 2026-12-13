package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

func piCommands(ctx context.Context, bin string, req RunRequest) ([]SlashCommand, error) {
	ctx, cancel := context.WithTimeout(ctx, slashCommandListTimeout)
	defer cancel()
	var result struct {
		Commands []SlashCommand `json:"commands"`
	}
	if err := callPiCommand(ctx, bin, req, "get_commands", nil, &result, nil); err != nil {
		return nil, err
	}
	var commands []SlashCommand
	for _, command := range result.Commands {
		if command.Name = slashCommandName(command.Name); command.Name != "" {
			commands = append(commands, command)
		}
	}
	return commands, nil
}

func startPiCompact(ctx context.Context, bin string, req RunRequest, instructions string, emit func(Event)) *RunHandle {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		params := map[string]string{"customInstructions": instructions}
		err := callPiCommand(ctx, bin, req, "compact", params, nil, emit)
		if emit == nil {
			return
		}
		finish := Event{Kind: EventDone}
		switch {
		case ctx.Err() != nil:
			finish.Outcome = TurnCancelled
		case err != nil:
			finish.Outcome = TurnFailed
			emit(Event{Kind: EventError, Err: err.Error()})
		default:
			emit(Event{Kind: EventStatus, StatusKey: "chat.statusContextCompacted"})
		}
		emit(finish)
	}()
	return NewRunHandle(cancel, done)
}

func callPiCommand(ctx context.Context, bin string, req RunRequest, method string, params map[string]string, result any, emit func(Event)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	args := buildPiArgs(req, true)
	if req.SessionID == "" {
		args = append(args, "--no-session")
	}
	cmd, err := newCLIProcess(req, bin, args, nil)
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.kill() })
	defer stop()
	defer func() {
		// Pi tears down its RPC runtime when stdin closes. Keep it open until we have the reply.
		_ = stdin.Close()
		kill := time.AfterFunc(slashCommandListTimeout, func() { _ = cmd.kill() })
		defer kill.Stop()
		_, _ = io.Copy(io.Discard, stdout)
		_ = cmd.Wait()
	}()
	if params == nil {
		params = make(map[string]string)
	}
	params["type"] = method
	if err := json.NewEncoder(stdin).Encode(params); err != nil {
		return err
	}
	scan := bufio.NewScanner(stdout)
	scan.Buffer(make([]byte, 64*1024), defaultAgentLineLimit)
	for scan.Scan() {
		var reply struct {
			Type    string          `json:"type"`
			Command string          `json:"command"`
			Success bool            `json:"success"`
			Error   string          `json:"error"`
			Data    json.RawMessage `json:"data"`
		}
		if json.Unmarshal(scan.Bytes(), &reply) != nil {
			continue
		}
		if reply.Type == "extension_ui_request" {
			handlePiDialog(ctx, stdin, scan.Bytes(), emit)
			continue
		}
		if reply.Type != "response" || reply.Command != method {
			continue
		}
		if !reply.Success {
			return fmt.Errorf("Pi %s: %s", method, firstNonEmpty(reply.Error, "command failed"))
		}
		if result != nil {
			return json.Unmarshal(reply.Data, result)
		}
		return nil
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return fmt.Errorf("Pi exited before replying to %s", method)
}
