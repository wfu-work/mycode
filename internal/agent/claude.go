package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

func buildClaudeArgs(req RunRequest) []string {
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--include-hook-events",
		"--forward-subagent-text",
		"--prompt-suggestions",
	}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
		if req.ForkSession {
			args = append(args, "--fork-session")
		}
	}
	if strings.TrimSpace(req.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(req.Model))
	}
	if eff := strings.TrimSpace(req.Effort); eff != "" {
		args = append(args, "--effort", eff)
	}
	for _, dir := range req.AddDirs {
		if d := strings.TrimSpace(dir); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	args = appendClaudeSettings(args, req.ServiceTier, "")
	if req.SessionMCP != nil && req.SessionMCP.Enabled {
		if mcpArgs, err := BuildClaudeMCPArgs(*req.SessionMCP); err == nil {
			args = append(args, mcpArgs...)
		}
	}
	mode := NormalizePermissionMode(ProviderClaude, req.Mode)
	args = append(args, "--permission-mode", string(mode))
	args = append(args, "--", req.Prompt)
	return args
}

func buildClaudeStreamArgs(req RunRequest) []string {
	args := []string{
		"-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--include-hook-events",
		"--forward-subagent-text",
		"--prompt-suggestions",
		"--permission-prompt-tool", "stdio",
	}
	if req.SessionID != "" {
		args = append(args, "--resume", req.SessionID)
		if req.ForkSession {
			args = append(args, "--fork-session")
		}
	}
	if strings.TrimSpace(req.Model) != "" {
		args = append(args, "--model", strings.TrimSpace(req.Model))
	}
	if eff := strings.TrimSpace(req.Effort); eff != "" {
		args = append(args, "--effort", eff)
	}
	for _, dir := range req.AddDirs {
		if d := strings.TrimSpace(dir); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	args = appendClaudeSettings(args, req.ServiceTier, "")
	if req.SessionMCP != nil && req.SessionMCP.Enabled {
		if mcpArgs, err := BuildClaudeMCPArgs(*req.SessionMCP); err == nil {
			args = append(args, mcpArgs...)
		}
	}
	mode := NormalizePermissionMode(ProviderClaude, req.Mode)
	args = append(args, "--permission-mode", string(mode))
	return args
}

type claudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
}

type claudeModelUsage struct {
	InputTokens              int `json:"inputTokens"`
	OutputTokens             int `json:"outputTokens"`
	CacheReadInputTokens     int `json:"cacheReadInputTokens"`
	CacheCreationInputTokens int `json:"cacheCreationInputTokens"`
	ContextWindow            int `json:"contextWindow"`
}

type claudeEnvelope struct {
	IsSynthetic    bool   `json:"isSynthetic"`
	TerminalReason string `json:"terminal_reason"`
	Attempt        int    `json:"attempt"`
	MaxRetries     int    `json:"max_retries"`
	RetryDelay     int    `json:"retry_delay_ms"`
	ErrorStatus    int    `json:"error_status"`

	Type            string                      `json:"type"`
	Subtype         string                      `json:"subtype"`
	SessionID       string                      `json:"session_id"`
	Title           string                      `json:"title"`
	ParentToolUseID string                      `json:"parent_tool_use_id"`
	Result          string                      `json:"result"`
	Errors          []string                    `json:"errors"`
	IsError         bool                        `json:"is_error"`
	TotalCostUSD    float64                     `json:"total_cost_usd"`
	Usage           *claudeUsage                `json:"usage"`
	ModelUsage      map[string]claudeModelUsage `json:"modelUsage"`
	HookName        string                      `json:"hook_name"`
	HookID          string                      `json:"hook_id"`
	Output          string                      `json:"output"`
	Stdout          string                      `json:"stdout"`
	Stderr          string                      `json:"stderr"`
	ExitCode        *int                        `json:"exit_code"`
	Outcome         string                      `json:"outcome"`
	ToolUseID       string                      `json:"tool_use_id"`
	ElapsedSeconds  float64                     `json:"elapsed_time_seconds"`
	Tasks           []BackgroundTask            `json:"tasks"`
	TaskID          string                      `json:"task_id"`
	TaskType        string                      `json:"task_type"`
	Status          string                      `json:"status"`
	Description     string                      `json:"description"`
	Summary         string                      `json:"summary"`
	OutputFile      string                      `json:"output_file"`
	Suggestion      string                      `json:"suggestion"`
	Suggestions     []string                    `json:"suggestions"`
	Text            string                      `json:"text"`
	Message         *claudeMessage              `json:"message"`
	Event           json.RawMessage             `json:"event"`

	SlashCommands    []string `json:"slash_commands"`
	TerminalCommands []string `json:"terminal_slash_commands"`
}

type claudeMessage struct {
	ID         string        `json:"id"`
	StopReason string        `json:"stop_reason"`
	Model      string        `json:"model"`
	Content    []claudeBlock `json:"content"`
	Usage      *claudeUsage  `json:"usage"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func newClaudeParser() func(string, func(Event)) {
	return claudeParserForSession(RunRequest{})
}

func claudeParserForSession(req RunRequest) func(string, func(Event)) {
	type stream struct {
		text, thought    bool
		transcript       string
		tasks            []PlanStep
		stepStartedAt    time.Time
		stepFirstTokenAt time.Time
		nextCompact      bool
	}
	streams := map[string]*stream{}
	var (
		streamedTextAny bool
		emittedImages   = map[string]bool{}
	)
	var browser browserTracker
	commands := make(map[string]bool)

	var background []BackgroundTask
	var goal claudeGoal
	if req.Provider == ProviderClaude && req.SessionGoal != nil && !req.ForkSession && req.SessionID != "" {
		goal.session = req.SessionID
		goal.current = *req.SessionGoal
		goal.current.TimeUsedSeconds = 0
	}
	return func(line string, emit func(Event)) {
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		var env claudeEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			emit(Event{Kind: EventLog, Text: line})
			return
		}
		// Title metadata can arrive from a subagent and must never rebind the session.
		if env.Type == "system" && env.Subtype == "session_title_changed" {
			if title := strings.TrimSpace(env.Title); title != "" && env.ParentToolUseID == "" {
				emit(Event{Kind: EventSessionInfo, SessionID: env.SessionID, SessionTitle: title})
			}
			return
		}
		// Forwarded subagents interleave message_start, deltas and snapshots.
		// Dedupe independently so a child never consumes the parent snapshot.
		parent := env.ParentToolUseID
		state := streams[parent]
		if state == nil {
			state = &stream{}
			streams[parent] = state
		}
		if parent == "" && env.SessionID != "" {
			emit(Event{Kind: EventSession, SessionID: env.SessionID})
			goal.observe(env, len(background) > 0, emit)
		}
		if parent != "" {
			if env.Type == "result" {
				return
			}
			publish := emit
			emit = func(e Event) {
				switch e.Kind {
				case EventText, EventThinking:
					state.transcript = WorkerPreview(state.transcript + e.Text)
					publish(Event{Kind: EventToolUpdate, ToolID: parent, ToolKind: "subagent", ToolAction: ToolActionSubagent, ToolDetail: state.transcript})
				case EventToolStart, EventToolUpdate, EventToolEnd:
					e.ToolParentID = parent
					publish(e)
				}
			}
		}
		switch env.Type {
		case "system":
			switch env.Subtype {
			case "init":
				if env.SlashCommands != nil {
					terminal := make(map[string]bool, len(env.TerminalCommands))
					for _, raw := range env.TerminalCommands {
						terminal[slashCommandName(raw)] = true
					}
					commands := make([]SlashCommand, 0, len(env.SlashCommands))
					for _, raw := range env.SlashCommands {
						if name := slashCommandName(raw); name != "" && !terminal[name] {
							commands = append(commands, SlashCommand{Name: name})
						}
					}
					emit(Event{Kind: EventCommands, Commands: commands})
				}
			case "api_retry":
				key := "chat.retryDelay"
				if env.ErrorStatus == 429 {
					key = "chat.rateRetry"
				}
				if env.MaxRetries <= 0 {
					key = "chat.retrying"
				}
				emit(Event{Kind: EventStatus, StatusKey: key, StatusArgs: map[string]any{"attempt": env.Attempt, "max": env.MaxRetries, "delay": (time.Duration(env.RetryDelay) * time.Millisecond).String()}})
			case "compact_boundary", "compaction":
				state.nextCompact = true
				emit(Event{Kind: EventStatus, Text: "Context compacted"})
			case "hook_started", "hook_progress", "hook_response":
				ev := Event{
					Kind:         EventToolStart,
					ToolID:       env.HookID,
					ToolKind:     "status",
					ToolLabel:    env.HookName,
					ToolHookName: env.HookName,
				}
				switch env.Subtype {
				case "hook_progress":
					ev.Kind = EventToolUpdate
				case "hook_response":
					ev.Kind = EventToolEnd
					ev.ToolError = env.Outcome == "error" || (env.ExitCode != nil && *env.ExitCode != 0)
					ev.ToolExitCode = env.ExitCode
					if env.Outcome == "cancelled" {
						ev.ToolMeta = "stopped"
					}
				}
				ev.ToolDetail = truncateBlock(firstNonEmpty(env.Output, strings.TrimSpace(env.Stdout+"\n"+env.Stderr)), 6000)
				emit(ev)
			case "background_tasks_changed":
				if env.ParentToolUseID == "" && env.Tasks != nil {
					background = uniqueTasks(env.Tasks)
					emit(Event{Kind: EventBackgroundTasks, Tasks: background})
				}
			case "task_started", "task_progress", "task_notification":
				if env.TaskID == "" {
					return
				}
				ev := Event{
					Kind: EventToolStart, ToolID: "task-" + env.TaskID,
					ToolKind: classifyToolKind(env.TaskType), ToolAction: classifyToolAction(env.TaskType, ""), ToolLabel: env.Description,
				}
				ev.ToolDetail = truncateBlock(strings.TrimSpace(env.Summary+"\n"+env.OutputFile), 6000)
				switch env.Subtype {
				case "task_progress":
					ev.Kind = EventToolUpdate
				case "task_notification":
					ev.Kind = EventToolEnd
					ev.ToolError = env.Status == "failed"
					if env.Status == "stopped" {
						ev.ToolMeta = "stopped"
					}
				}
				emit(ev)
				if env.ParentToolUseID == "" && ev.Kind == EventToolEnd {
					// A final notification can arrive without another task snapshot.
					for i, task := range background {
						if task.ID == env.TaskID {
							background = slices.Delete(slices.Clone(background), i, i+1)
							emit(Event{Kind: EventBackgroundTasks, Tasks: background})
							break
						}
					}
				}
			}

		case "tool_progress":
			if env.ToolUseID != "" && env.ElapsedSeconds > 0 {
				emit(Event{Kind: EventToolUpdate, ToolID: env.ToolUseID, ToolMeta: fmt.Sprintf("%.0fs", env.ElapsedSeconds)})
			}

		case "assistant":
			if env.Message == nil {
				return
			}
			for _, blk := range env.Message.Content {
				switch blk.Type {
				case "thinking":
					if !state.thought {
						if s := strings.TrimSpace(blk.Thinking); s != "" {
							emit(Event{Kind: EventThinking, Text: s})
						}
					}
				case "text":
					if !state.text && blk.Text != "" {
						if parent == "" {
							streamedTextAny = true
						}
						emit(Event{Kind: EventText, Text: blk.Text})
					}
				case "tool_use":
					if ev, ok := browser.event(EventToolStart, blk.ID, "", blk.Name, blk.Input, false); ok {
						ev.ToolParentID = env.ParentToolUseID
						emit(ev)
						continue
					}
					if steps := parseClaudePlanTool(blk.Name, blk.Input, &state.tasks); len(steps) > 0 {
						emit(Event{Kind: EventPlan, PlanSteps: steps})
					}
					if strings.EqualFold(blk.Name, "AskUserQuestion") {
						if qs := ParseStructuredQuestions(blk.Input); len(qs) > 0 {
							emit(Event{Kind: EventQuestions, Questions: qs})
						}
					}
					sem := SemanticizeToolCall(blk.Name, "", "", blk.Input)
					detail := formatToolInput(blk.Input)
					var command string
					if sem.Action == ToolActionCommand {
						command = toolCommand(blk.Input)
						if blk.ID != "" {
							commands[blk.ID] = true
						}
					}
					emit(Event{
						Kind:         EventToolStart,
						ToolID:       blk.ID,
						ToolParentID: env.ParentToolUseID,
						ToolKind:     sem.Kind,
						ToolAction:   sem.Action,
						ToolTarget:   sem.Target,
						ToolSummary:  sem.Summary,
						ToolLabel:    sem.Label,
						ToolDetail:   detail,
						ToolCommand:  command,
					})
					emit(Event{Kind: EventLog, Text: "$ " + sem.Label})
				}
			}
			// Emit per-step LLM usage when present on the primary assistant turn snapshot.
			if parent == "" && env.Message.Usage != nil {
				u := env.Message.Usage
				ctxUsed := u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
				total := ctxUsed + u.OutputTokens
				if total > 0 {
					now := time.Now()
					var durMs, ttftMs int64
					var tps float64
					if !state.stepStartedAt.IsZero() && now.After(state.stepStartedAt) {
						durMs = now.Sub(state.stepStartedAt).Milliseconds()
						if !state.stepFirstTokenAt.IsZero() && state.stepFirstTokenAt.After(state.stepStartedAt) {
							ttftMs = state.stepFirstTokenAt.Sub(state.stepStartedAt).Milliseconds()
						}
						if u.OutputTokens > 0 {
							genDur := now.Sub(state.stepStartedAt)
							if !state.stepFirstTokenAt.IsZero() && now.After(state.stepFirstTokenAt) {
								genDur = now.Sub(state.stepFirstTokenAt)
							}
							if genDur >= 50*time.Millisecond {
								tps = float64(u.OutputTokens) / genDur.Seconds()
							}
						}
					}
					step := &StepUsage{
						StepID:       strings.TrimSpace(env.Message.ID),
						Model:        strings.TrimSpace(env.Message.Model),
						InputTokens:  u.InputTokens + u.CacheCreationInputTokens,
						OutputTokens: u.OutputTokens,
						CachedTokens: u.CacheReadInputTokens,
						TotalTokens:  total,
						ContextUsed:  ctxUsed,
						DurationMs:   durMs,
						TTFTMs:       ttftMs,
						TokensPerSec: tps,
						IsCompact:    state.nextCompact,
					}
					emit(Event{
						Kind: EventUsage,
						Usage: &UsageStats{
							InputTokens:  step.InputTokens,
							OutputTokens: step.OutputTokens,
							CachedTokens: step.CachedTokens,
							TotalTokens:  step.TotalTokens,
							ContextUsed:  step.ContextUsed,
							Step:         step,
							StepOnly:     true,
						},
					})
					state.nextCompact = false
				}
			}
			// Reset per-message dedupe guards after consuming the complete assistant snapshot.
			state.text = false
			state.thought = false
			state.stepStartedAt = time.Time{}
			state.stepFirstTokenAt = time.Time{}

		case "user":
			state.text = false
			state.thought = false
			if env.Message == nil {
				return
			}
			for _, blk := range env.Message.Content {
				if blk.Type == "tool_result" {
					if ev, ok := browser.event(EventToolEnd, blk.ToolUseID, "", "", nil, blk.IsError, blk.Content); ok {
						ev.ToolParentID = env.ParentToolUseID
						emit(ev)
						continue
					}
					raw := rawToolResultText(blk.Content)
					var detail, full string
					if commands[blk.ToolUseID] {
						detail, full = commandOutput(raw)
						delete(commands, blk.ToolUseID)
					} else {
						detail = truncateBlock(raw, 6000)
					}
					emit(Event{
						Kind:           EventToolEnd,
						ToolID:         blk.ToolUseID,
						ToolParentID:   env.ParentToolUseID,
						ToolDetail:     detail,
						ToolFullOutput: full,
						ToolExitCode:   extractExitCode(detail),
						ToolError:      blk.IsError,
					})
					for _, imgPath := range extractContentImages(blk.Content) {
						if !emittedImages[imgPath] {
							emittedImages[imgPath] = true
							emit(Event{Kind: EventText, Text: markdownImageBlock(imgPath)})
						}
					}
				}
			}

		case "stream_event":
			var se struct {
				Type  string `json:"type"`
				Delta struct {
					Type     string `json:"type"`
					Text     string `json:"text"`
					Thinking string `json:"thinking"`
				} `json:"delta"`
			}
			if json.Unmarshal(env.Event, &se) != nil {
				return
			}
			switch se.Type {
			case "message_start":
				state.text = false
				state.thought = false
				state.stepStartedAt = time.Now()
				state.stepFirstTokenAt = time.Time{}
			case "content_block_delta":
				if se.Delta.Type == "text_delta" && se.Delta.Text != "" {
					if state.stepFirstTokenAt.IsZero() {
						state.stepFirstTokenAt = time.Now()
					}
					if parent == "" {
						streamedTextAny = true
					}
					state.text = true
					emit(Event{Kind: EventText, Text: se.Delta.Text})
				} else if se.Delta.Type == "thinking_delta" && se.Delta.Thinking != "" {
					if state.stepFirstTokenAt.IsZero() {
						state.stepFirstTokenAt = time.Now()
					}
					state.thought = true
					emit(Event{Kind: EventThinking, Text: se.Delta.Thinking})
				}
			}

		case "prompt_suggestion":
			var list []string
			if s := strings.TrimSpace(firstNonEmpty(env.Suggestion, env.Text)); s != "" {
				list = append(list, s)
			}
			for _, item := range env.Suggestions {
				if s := strings.TrimSpace(item); s != "" {
					list = append(list, s)
				}
			}
			if len(list) > 0 {
				emit(Event{Kind: EventSuggestions, Suggestions: list})
			}

		case "result":
			// A task monitor may keep this parser alive across multiple turns.
			hadText := streamedTextAny
			streamedTextAny = false
			if env.Usage != nil || env.TotalCostUSD > 0 || len(env.ModelUsage) > 0 {
				var u UsageStats
				if env.Usage != nil {
					u.InputTokens = env.Usage.InputTokens
					u.OutputTokens = env.Usage.OutputTokens
					u.CachedTokens = env.Usage.CacheReadInputTokens
					u.ContextUsed = env.Usage.InputTokens + env.Usage.CacheReadInputTokens + env.Usage.CacheCreationInputTokens
					u.TotalTokens = u.ContextUsed + env.Usage.OutputTokens
				}
				for _, mu := range env.ModelUsage {
					if mu.ContextWindow > u.ContextWindow {
						u.ContextWindow = mu.ContextWindow
					}
				}
				u.CostUSD = env.TotalCostUSD
				emit(Event{Kind: EventUsage, Usage: &u})
			}
			if env.IsError || strings.HasPrefix(env.Subtype, "error_") {
				msg := firstNonEmpty(strings.Join(env.Errors, "\n"), env.Result)
				if msg == "" {
					msg = "Claude returned an error result"
				}
				emit(Event{Kind: EventError, Err: msg})
				return
			}
			if env.Result != "" && !hadText {
				emit(Event{Kind: EventText, Text: env.Result})
			}
			emit(Event{Kind: EventTurnCompleted})
		}
	}
}

func formatClaudeToolCall(name string, rawInput json.RawMessage) (string, string) {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "agent" || low == "task" {
		var m map[string]any
		if json.Unmarshal(rawInput, &m) == nil {
			desc, _ := m["description"].(string)
			subType, _ := m["subagent_type"].(string)
			if label := firstNonEmpty(desc, subType); label != "" {
				return "subagent · " + truncateLine(label, 54), truncateLine(string(rawInput), 260)
			}
		}
	}
	return formatToolCall(name, rawInput)
}

func parseClaudePlanTool(name string, rawInput json.RawMessage, tasks *[]PlanStep) []PlanStep {
	if len(rawInput) == 0 {
		return nil
	}
	switch name {
	case "TodoWrite":
		var payload struct {
			Todos []struct {
				Content string `json:"content"`
				Subject string `json:"subject"`
				Status  string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(rawInput, &payload) != nil || len(payload.Todos) == 0 {
			return nil
		}
		out := make([]PlanStep, 0, len(payload.Todos))
		for _, td := range payload.Todos {
			title := strings.TrimSpace(firstNonEmpty(td.Content, td.Subject))
			if title == "" {
				continue
			}
			out = append(out, PlanStep{
				Title:  title,
				Status: normalizePlanStatus(td.Status),
			})
		}
		*tasks = out
		return append([]PlanStep(nil), out...)

	case "TaskCreate":
		var payload struct {
			Subject     string `json:"subject"`
			Description string `json:"description"`
		}
		if json.Unmarshal(rawInput, &payload) != nil {
			return nil
		}
		title := strings.TrimSpace(firstNonEmpty(payload.Subject, payload.Description))
		if title == "" {
			return nil
		}
		*tasks = append(*tasks, PlanStep{Title: title, Status: "pending"})
		return append([]PlanStep(nil), *tasks...)

	case "TaskUpdate":
		var payload struct {
			TaskID  json.RawMessage `json:"taskId"`
			Subject string          `json:"subject"`
			Status  string          `json:"status"`
		}
		if json.Unmarshal(rawInput, &payload) != nil || len(*tasks) == 0 {
			return nil
		}
		idx := -1
		if idNum, ok := parseRPCNumericID(payload.TaskID); ok && idNum >= 1 && int(idNum) <= len(*tasks) {
			idx = int(idNum) - 1
		} else if payload.Subject != "" {
			for i := range *tasks {
				if (*tasks)[i].Title == payload.Subject {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			return nil
		}
		if strings.TrimSpace(payload.Subject) != "" {
			(*tasks)[idx].Title = strings.TrimSpace(payload.Subject)
		}
		if strings.TrimSpace(payload.Status) != "" {
			(*tasks)[idx].Status = normalizePlanStatus(payload.Status)
		}
		return append([]PlanStep(nil), *tasks...)
	}
	return nil
}

func formatToolCall(name string, rawInput json.RawMessage) (string, string) {
	if !isMeaningfulRawJSON(rawInput) {
		return name, ""
	}
	var m map[string]any
	if err := json.Unmarshal(rawInput, &m); err != nil {
		return name, truncateLine(string(rawInput), 200)
	}
	for _, key := range []string{"command", "CommandLine", "cmd", "file_path", "filePath", "path", "Path", "AbsolutePath", "TargetFile", "pattern", "glob", "include", "Query", "query", "url"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return fmt.Sprintf("%s %s", name, truncateLine(v, 54)), truncateLine(string(rawInput), 260)
		}
	}
	return name, truncateLine(string(rawInput), 260)
}

func isMeaningfulRawJSON(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null" && trimmed != "{}" && trimmed != "[]"
}

var toolInputKeyPriority = []string{
	"command", "CommandLine", "cmd",
	"pattern", "Query", "query", "include", "glob",
	"filePath", "file_path", "path", "Path", "AbsolutePath", "TargetFile",
	"url", "workdir", "cwd", "description", "toolSummary",
	"offset", "limit",
}

// formatToolInput renders raw JSON tool arguments into a compact, readable
// multi-line block so parameters remain inspectable alongside tool output.
func formatToolInput(raw json.RawMessage) string {
	if !isMeaningfulRawJSON(raw) {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err == nil {
		if len(obj) == 0 {
			return ""
		}
		priority := make(map[string]int, len(toolInputKeyPriority))
		for i, k := range toolInputKeyPriority {
			priority[k] = i
		}
		keys := make([]string, 0, len(obj))
		for k, v := range obj {
			if v == nil {
				continue
			}
			if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 {
			return ""
		}
		sort.Slice(keys, func(i, j int) bool {
			pi, oki := priority[keys[i]]
			pj, okj := priority[keys[j]]
			if oki && okj {
				return pi < pj
			}
			if oki != okj {
				return oki
			}
			return keys[i] < keys[j]
		})
		var lines []string
		for _, k := range keys {
			v := obj[k]
			switch val := v.(type) {
			case string:
				clean := strings.ReplaceAll(val, "\r\n", "\n")
				if strings.Contains(clean, "\n") {
					indented := strings.ReplaceAll(strings.TrimRight(clean, "\n"), "\n", "\n  ")
					lines = append(lines, k+":\n  "+indented)
				} else {
					lines = append(lines, fmt.Sprintf("%s: %s", k, strings.TrimSpace(clean)))
				}
			case float64, bool:
				lines = append(lines, fmt.Sprintf("%s: %v", k, val))
			default:
				if compact, err := json.Marshal(val); err == nil && len(compact) <= 80 {
					lines = append(lines, fmt.Sprintf("%s: %s", k, string(compact)))
				} else if pretty, err := json.MarshalIndent(val, "  ", "  "); err == nil {
					lines = append(lines, k+":\n  "+string(pretty))
				} else {
					lines = append(lines, fmt.Sprintf("%s: %v", k, val))
				}
			}
		}
		return truncateBlock(strings.Join(lines, "\n"), 4000)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return truncateBlock(s, 4000)
	}
	var anyVal any
	if err := json.Unmarshal(raw, &anyVal); err == nil {
		if pretty, err := json.MarshalIndent(anyVal, "", "  "); err == nil {
			return truncateBlock(string(pretty), 4000)
		}
	}
	return truncateBlock(string(raw), 4000)
}

func toolCommand(raw json.RawMessage) string {
	var input map[string]any
	if json.Unmarshal(raw, &input) == nil {
		for _, key := range []string{"CommandLine", "command", "cmd"} {
			if command, ok := input[key].(string); ok && strings.TrimSpace(command) != "" {
				return strings.TrimSpace(command)
			}
		}
	}
	return ""
}

func extractToolResultText(raw json.RawMessage) string {
	return truncateBlock(rawToolResultText(raw), 6000)
}

func rawToolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var arr []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		var parts []string
		for _, a := range arr {
			if a.Text != "" {
				parts = append(parts, a.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return string(raw)
}
