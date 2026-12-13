package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	miMoCodeQuietPeriod = 150 * time.Millisecond
	miMoCodeDrainLimit  = time.Second
)

type miMoCodeDrain chan struct{}

func newMiMoCodeDrain(provider Provider) miMoCodeDrain {
	if provider != ProviderMiMoCode {
		return nil
	}
	return make(miMoCodeDrain, 1)
}

func (d miMoCodeDrain) received() {
	select {
	case d <- struct{}{}:
	default:
	}
}

func (d miMoCodeDrain) wait(ctx context.Context, outputClosed <-chan struct{}) error {
	if d == nil {
		return nil
	}
	// MiMo Code ACP can send updates after end_turn (upstream #2709).
	quiet := time.NewTimer(miMoCodeQuietPeriod)
	defer quiet.Stop()
	limit := time.NewTimer(miMoCodeDrainLimit)
	defer limit.Stop()
	for {
		select {
		case <-d:
			quiet.Reset(miMoCodeQuietPeriod)
			continue
		case <-quiet.C:
		case <-limit.C:
		case <-ctx.Done():
		case <-outputClosed:
		}
		return ctx.Err()
	}
}

type acpConfig struct {
	Label            string // Short process label for logs & errors (e.g. "agy acp", "opencode acp")
	ProviderName     string // Human-readable provider name for approval prompts (e.g. "Antigravity", "OpenCode")
	Args             []string
	ExtraEnv         []string
	ModeID           string
	ModePerTurn      bool // Reapply the selected mode when the CLI can change it after processing a prompt.
	ResolveMode      func(sessRes acpSessionResult, desired string) string
	SendAddDirs      bool
	AuthMethod       func(json.RawMessage) (string, error)
	Notification     func(method, sessionID string, params json.RawMessage, emit func(Event))
	FormatToolCall   func(name string, rawInput json.RawMessage) (label, detail string)
	PreTurnHook      func(sessionID string) any
	FallbackThinking func(sessionID string, preState any) []string
}

type acpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type acpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type acpSessionResult struct {
	SessionID     string                 `json:"sessionId"`
	ConfigOptions []acpConfigOptionEntry `json:"configOptions"`
	Modes         struct {
		CurrentModeID  PermissionMode `json:"currentModeId"`
		AvailableModes []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"availableModes"`
	} `json:"modes"`
	Models *struct {
		AvailableModels []struct {
			ModelID string `json:"modelId"`
			Name    string `json:"name"`
		} `json:"availableModels"`
	} `json:"models"`
	Meta struct {
		Hermes struct {
			SessionProvenance struct {
				ACPSessionID string `json:"acpSessionId"`
			} `json:"sessionProvenance"`
		} `json:"hermes"`
	} `json:"_meta"`
	reportedMode PermissionMode
}

func (r acpSessionResult) configOptionByCategory(category string) acpConfigOptionEntry {
	for _, option := range r.ConfigOptions {
		if option.Category == category && option.ID != "" {
			return option
		}
	}
	for _, option := range r.ConfigOptions {
		if option.ID == category {
			return option
		}
	}
	return acpConfigOptionEntry{}
}

func (r acpSessionResult) configID(category string) string {
	return r.configOptionByCategory(category).ID
}

func (o acpConfigOptionEntry) acceptsValue(val string) bool {
	opts := o.allOptions()
	if len(opts) == 0 {
		return true
	}
	for _, choice := range opts {
		if choice.Value == val || (choice.Value == "" && choice.ID == val) {
			return true
		}
	}
	return false
}

func (r acpSessionResult) availableModeIDs() []string {
	var out []string
	seen := map[string]struct{}{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, m := range r.Modes.AvailableModes {
		add(m.ID)
	}
	for _, opt := range r.ConfigOptions {
		if opt.Category != "mode" {
			continue
		}
		for _, choice := range opt.allOptions() {
			if v := strings.TrimSpace(choice.Value); v != "" {
				add(v)
			} else {
				add(choice.ID)
			}
		}
	}
	return out
}

type acpPromptResult struct {
	StopReason string `json:"stopReason"`
	Usage      *struct {
		InputTokens      int `json:"inputTokens"`
		OutputTokens     int `json:"outputTokens"`
		CachedReadTokens int `json:"cachedReadTokens"`
		ThoughtTokens    int `json:"thoughtTokens"`
		TotalTokens      int `json:"totalTokens"`
	} `json:"usage"`
}

type acpUpdateEnvelope struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type acpPlanEntry struct {
	Content string `json:"content"`
	Title   string `json:"title"`
	Status  string `json:"status"`
}

type acpToolLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

type acpUsageCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

type acpCommandInput struct {
	Hint string `json:"hint"`
}

type acpAvailableCommand struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Input       *acpCommandInput `json:"input"`
}

func acpSlashCommands(list []acpAvailableCommand) []SlashCommand {
	commands := make([]SlashCommand, 0, len(list))
	for _, command := range list {
		name := slashCommandName(command.Name)
		if name == "" {
			continue
		}
		var hint string
		if command.Input != nil {
			hint = strings.TrimSpace(command.Input.Hint)
		}
		commands = append(commands, SlashCommand{Name: name, Description: strings.TrimSpace(command.Description), InputHint: hint})
	}
	return commands
}

type acpUpdate struct {
	SessionUpdate     string                `json:"sessionUpdate"`
	Text              string                `json:"text"`
	Content           json.RawMessage       `json:"content"`
	Entries           []acpPlanEntry        `json:"entries"`
	AvailableCommands []acpAvailableCommand `json:"availableCommands"`
	ToolCallID        string                `json:"toolCallId"`
	Name              string                `json:"name"`
	Title             string                `json:"title"`
	Kind              string                `json:"kind"`
	Status            string                `json:"status"`
	Args              json.RawMessage       `json:"args"`
	RawInput          json.RawMessage       `json:"rawInput"`
	RawOutput         json.RawMessage       `json:"rawOutput"`
	Locations         []acpToolLocation     `json:"locations"`
	Used              int                   `json:"used"`
	Size              int                   `json:"size"`
	Cost              *acpUsageCost         `json:"cost"`
	InputTokens       int                   `json:"inputTokens"`
	OutputTokens      int                   `json:"outputTokens"`
	CachedReadTokens  int                   `json:"cachedReadTokens"`
	ThoughtTokens     int                   `json:"thoughtTokens"`
	TotalTokens       int                   `json:"totalTokens"`

	CurrentModeID PermissionMode         `json:"currentModeId"`
	ConfigOptions []acpConfigOptionEntry `json:"configOptions"`
}

type acpPermissionParams struct {
	SessionID string                `json:"sessionId"`
	ToolCall  acpPermissionToolCall `json:"toolCall"`
	Options   []acpPermissionOption `json:"options"`
}

type acpPermissionToolCall struct {
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Args       json.RawMessage `json:"args"`
	RawInput   json.RawMessage `json:"rawInput"`
}

type acpPermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type acpToolTracker struct {
	name      string
	title     string
	kind      string
	rawInput  json.RawMessage
	locations []acpToolLocation
	action    ToolAction
	target    string
	summary   string
	label     string
	input     string
	output    string
	command   string
	toolKind  string
	startedAt time.Time
	ended     bool
}

type acpPendingPerm struct {
	options []acpPermissionOption
	ch      chan string
}

// startACP runs any ACP-compatible local coding agent (`agy acp`, `opencode acp`,
// etc.) over JSON-RPC 2.0 stdio transport, delivering normalized streaming events
// and interactive bidirectional `session/request_permission` approvals.
func startACP(
	ctx context.Context,
	binPath string,
	cfg acpConfig,
	req RunRequest,
	onEvent func(Event),
) (*RunHandle, error) {
	if strings.TrimSpace(cfg.Label) == "" {
		cfg.Label = "acp"
	}
	if strings.TrimSpace(cfg.ProviderName) == "" {
		cfg.ProviderName = "Agent"
	}
	formatTool := cfg.FormatToolCall
	if formatTool == nil {
		formatTool = formatToolCall
	}

	runCtx, cancelCtx := context.WithCancel(ctx)
	cmd, err := newCLIProcess(req, binPath, cfg.Args, cfg.ExtraEnv)
	if err != nil {
		cancelCtx()
		return nil, err
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancelCtx()
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		cancelCtx()
		return nil, err
	}

	var (
		stdinMu         sync.Mutex
		stdinClosed     bool
		rpcMu           sync.Mutex
		nextRPCID       int64
		pendingRPC      = map[int64]chan acpMessage{}
		permMu          sync.Mutex
		permSeq         int
		pendingPerms    = map[string]*acpPendingPerm{}
		sessionMu       sync.Mutex
		sessionID       string
		suppressUpdates atomic.Bool
		titles          sessionTitles
		goals           acpGoals
		commands        acpCommandSet
		emittedThought  atomic.Bool
		stdoutEOF       = make(chan struct{})
		stdoutFault     = make(chan error, 1)
		done            = make(chan struct{})
	)
	mimoDrain := newMiMoCodeDrain(req.Provider)

	writeJSON := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		stdinMu.Lock()
		defer stdinMu.Unlock()
		if stdinClosed {
			return io.ErrClosedPipe
		}
		_, err = stdin.Write(raw)
		return err
	}

	closeStdin := func() {
		stdinMu.Lock()
		if !stdinClosed {
			stdinClosed = true
			_ = stdin.Close()
		}
		stdinMu.Unlock()
	}

	var cancelOnce sync.Once
	cancelAll := func() {
		cancelOnce.Do(func() {
			sessionMu.Lock()
			sid := sessionID
			sessionMu.Unlock()
			if sid != "" {
				_ = writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/cancel",
					"params":  map[string]any{"sessionId": sid},
				})
			}
			closeStdin()
			cancelCtx()
			_ = cmd.kill()
		})
	}

	resolveApproval := func(approvalID string, decision ApprovalDecision) bool {
		permMu.Lock()
		defer permMu.Unlock()
		p, ok := pendingPerms[approvalID]
		if !ok || runCtx.Err() != nil {
			return false
		}
		id := selectACPOptionID(p.options, decision)
		if id == "" && decision != ApprovalDeny {
			return false
		}
		delete(pendingPerms, approvalID)
		p.ch <- id
		return true
	}

	callRPC := func(callCtx context.Context, method string, params any) (acpMessage, error) {
		rpcMu.Lock()
		nextRPCID++
		id := nextRPCID
		ch := make(chan acpMessage, 1)
		pendingRPC[id] = ch
		rpcMu.Unlock()

		cleanup := func() {
			rpcMu.Lock()
			delete(pendingRPC, id)
			rpcMu.Unlock()
		}

		reqObj := map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		}
		if err := writeJSON(reqObj); err != nil {
			cleanup()
			return acpMessage{}, err
		}

		select {
		case resp := <-ch:
			return resp, nil
		case <-callCtx.Done():
			cleanup()
			return acpMessage{}, callCtx.Err()
		case err := <-stdoutFault:
			cleanup()
			return acpMessage{}, err
		case <-stdoutEOF:
			cleanup()
			return acpMessage{}, fmt.Errorf("%s exited before replying to %s", cfg.Label, method)
		}
	}

	stopWatch := context.AfterFunc(runCtx, cancelAll)

	go func() {
		defer close(done)
		defer cancelCtx()
		defer cancelCtx()
		defer stopWatch()

		var (
			stderrLines   []string
			stderrMu      sync.Mutex
			toolsMu       sync.Mutex
			tools         = map[string]*acpToolTracker{}
			usageMu       sync.Mutex
			lastCostUSD   float64
			emittedImages = map[string]bool{}
			ioWG          sync.WaitGroup
		)

		emit := func(ev Event) {
			if onEvent != nil {
				onEvent(ev)
			}
		}
		emitImages := func(paths []string) {
			for _, p := range paths {
				if p == "" || emittedImages[p] {
					continue
				}
				emittedImages[p] = true
				emit(Event{Kind: EventText, Text: markdownImageBlock(p)})
			}
		}

		isExecTool := func(kind, name, title string) bool {
			return strings.EqualFold(kind, "execute") ||
				name == "run_command" ||
				strings.EqualFold(name, "bash") ||
				strings.EqualFold(name, "shell") ||
				strings.EqualFold(name, "terminal") ||
				strings.EqualFold(title, "bash") ||
				strings.EqualFold(title, "shell") ||
				strings.EqualFold(title, "terminal")
		}

		computeACPToolFields := func(rawName, rawTitle, rawKind string, rawIn json.RawMessage, locations []acpToolLocation) (name string, sem SemanticTool, input, command string) {
			name = firstNonEmpty(rawName, rawTitle, "tool")
			locPaths := make([]string, 0, len(locations))
			for _, loc := range locations {
				if p := strings.TrimSpace(loc.Path); p != "" {
					locPaths = append(locPaths, p)
				}
			}
			sem = SemanticizeToolCall(rawName, rawTitle, rawKind, rawIn, locPaths...)
			execTool := sem.Action == ToolActionCommand || isExecTool(rawKind, name, rawTitle)
			if execTool {
				command = toolCommand(rawIn)
			}
			input = formatToolInput(rawIn)
			// Preserve provider-specific formatting hooks (e.g. Hermes skill/memory)
			// when semanticization fell back to generic ToolActionTool.
			if sem.Action == ToolActionTool && formatTool != nil {
				if customLbl, _ := formatTool(name, rawIn); customLbl != "" && customLbl != name {
					sem.Label = truncateLine(customLbl, 64)
					sem.Target = sem.Label
				}
			}
			return name, sem, input, command
		}

		handleSessionUpdate := func(raw json.RawMessage) {
			var env acpUpdateEnvelope
			if err := json.Unmarshal(raw, &env); err != nil || len(env.Update) == 0 {
				return
			}
			var upd acpUpdate
			if err := json.Unmarshal(env.Update, &upd); err != nil {
				return
			}
			goals.update(req.Provider, env, upd.SessionUpdate, emit)
			// Resume can replay both old chat messages and the only available title.
			if suppressUpdates.Load() && upd.SessionUpdate != "session_info_update" && upd.SessionUpdate != "available_commands_update" {
				return
			}
			if mimoDrain != nil {
				defer mimoDrain.received()
			}

			switch upd.SessionUpdate {
			case "agent_thought_chunk":
				if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
					emittedThought.Store(true)
					emit(Event{Kind: EventThinking, Text: txt})
				}

			case "agent_message_chunk":
				if txt := extractACPTextContent(upd.Content, upd.Text); txt != "" {
					emit(Event{Kind: EventText, Text: txt})
				}
				emitImages(extractContentImages(upd.Content))

			case "plan":
				if len(upd.Entries) > 0 {
					steps := make([]PlanStep, 0, len(upd.Entries))
					for _, e := range upd.Entries {
						title := strings.TrimSpace(firstNonEmpty(e.Content, e.Title))
						if title == "" {
							continue
						}
						steps = append(steps, PlanStep{
							Title:  title,
							Status: normalizePlanStatus(e.Status),
						})
					}
					if len(steps) > 0 {
						emit(Event{Kind: EventPlan, PlanSteps: steps})
					}
				}

			case "checkpoint":
				emit(Event{Kind: EventStatus, Text: "Checkpoint saved"})

			case "compact_boundary", "compaction":
				emit(Event{Kind: EventStatus, Text: "Context compacted"})

			case "available_commands_update":
				commands.update(env.SessionID, acpCommandList{commands: upd.AvailableCommands}, emit)

			case "session_info_update":
				titles.update(env.SessionID, firstNonEmpty(upd.Title, upd.Name), emit)

			case "usage_update":
				var costUSD float64
				if upd.Cost != nil && upd.Cost.Amount > 0 && (upd.Cost.Currency == "" || strings.EqualFold(upd.Cost.Currency, "USD")) {
					costUSD = upd.Cost.Amount
					usageMu.Lock()
					lastCostUSD = costUSD
					usageMu.Unlock()
				}
				total := upd.TotalTokens
				if total == 0 {
					total = upd.InputTokens + upd.OutputTokens
				}
				if total == 0 {
					total = upd.Used
				}
				if total > 0 || costUSD > 0 || upd.Size > 0 {
					emit(Event{
						Kind: EventUsage,
						Usage: &UsageStats{
							InputTokens:    upd.InputTokens,
							OutputTokens:   upd.OutputTokens,
							CachedTokens:   upd.CachedReadTokens,
							ThinkingTokens: upd.ThoughtTokens,
							TotalTokens:    total,
							ContextUsed:    upd.Used,
							ContextWindow:  upd.Size,
							CostUSD:        costUSD,
						},
					})
				}

			case "tool_call":
				id := firstNonEmpty(upd.ToolCallID, upd.Name, upd.Title, "tool")
				rawIn := firstMeaningfulRaw(upd.RawInput, upd.Args)
				name, sem, input, command := computeACPToolFields(upd.Name, upd.Title, upd.Kind, rawIn, upd.Locations)
				if steps := parseACPToolPlan(name, rawIn); len(steps) > 0 {
					emit(Event{Kind: EventPlan, PlanSteps: steps})
				}
				status := strings.ToLower(strings.TrimSpace(upd.Status))
				isTerminal := status == "completed" || status == "failed" || status == "cancelled" || status == "error"
				partial := extractACPToolOutput(upd.Content, upd.RawOutput)
				if strings.EqualFold(name, "ask_question") || strings.EqualFold(name, "AskUserQuestion") {
					if qs := ParseStructuredQuestions(rawIn); len(qs) > 0 {
						emit(Event{Kind: EventQuestions, ToolID: id, Questions: qs})
					}
				}
				toolsMu.Lock()
				_, exists := tools[id]
				if !exists {
					tools[id] = &acpToolTracker{
						name:      strings.TrimSpace(upd.Name),
						title:     strings.TrimSpace(upd.Title),
						kind:      strings.TrimSpace(upd.Kind),
						rawInput:  append(json.RawMessage(nil), rawIn...),
						locations: append([]acpToolLocation(nil), upd.Locations...),
						action:    sem.Action,
						target:    sem.Target,
						summary:   sem.Summary,
						label:     sem.Label,
						input:     input,
						output:    partial,
						command:   command,
						toolKind:  sem.Kind,
						startedAt: time.Now(),
						ended:     isTerminal,
					}
				}
				toolsMu.Unlock()
				if !exists {
					emit(Event{
						Kind:        EventToolStart,
						ToolID:      id,
						ToolKind:    sem.Kind,
						ToolAction:  sem.Action,
						ToolTarget:  sem.Target,
						ToolSummary: sem.Summary,
						ToolLabel:   sem.Label,
						ToolDetail:  input,
						ToolCommand: command,
					})
					emit(Event{Kind: EventLog, Text: "$ " + sem.Label})
					if isTerminal {
						resDetail := firstNonEmpty(partial, input)
						exitCode := extractACPExitCode(upd.RawOutput, resDetail)
						failed := status == "failed" || status == "error" || (exitCode != nil && *exitCode != 0)
						if exitCode == nil && (status == "failed" || status == "error") {
							code := 1
							exitCode = &code
						}
						meta := ""
						if status == "cancelled" {
							meta = "stopped"
						}
						emit(Event{
							Kind:         EventToolEnd,
							ToolID:       id,
							ToolKind:     sem.Kind,
							ToolAction:   sem.Action,
							ToolTarget:   sem.Target,
							ToolSummary:  sem.Summary,
							ToolLabel:    sem.Label,
							ToolMeta:     meta,
							ToolDetail:   resDetail,
							ToolCommand:  command,
							ToolExitCode: exitCode,
							ToolError:    failed,
						})
						emitImages(extractContentImages(upd.Content))
						emitImages(extractContentImages(upd.RawOutput))
					}
				}

			case "tool_call_update":
				id := firstNonEmpty(upd.ToolCallID, upd.Name, upd.Title, "tool")
				rawIn := firstMeaningfulRaw(upd.RawInput, upd.Args)
				partial := extractACPToolOutput(upd.Content, upd.RawOutput)

				toolsMu.Lock()
				tr, exists := tools[id]
				var prevAction ToolAction
				var prevTarget, prevSummary, prevLabel, prevInput, prevCommand, prevKind string
				if !exists {
					tr = &acpToolTracker{
						name:      strings.TrimSpace(upd.Name),
						title:     strings.TrimSpace(upd.Title),
						kind:      strings.TrimSpace(upd.Kind),
						rawInput:  append(json.RawMessage(nil), rawIn...),
						locations: append([]acpToolLocation(nil), upd.Locations...),
						startedAt: time.Now(),
					}
					tools[id] = tr
				} else {
					prevAction, prevTarget, prevSummary, prevLabel, prevInput, prevCommand, prevKind =
						tr.action, tr.target, tr.summary, tr.label, tr.input, tr.command, tr.toolKind
					if strings.TrimSpace(upd.Name) != "" {
						tr.name = strings.TrimSpace(upd.Name)
					}
					tr.title = mergeACPTitle(tr.title, upd.Title)
					if strings.TrimSpace(upd.Kind) != "" {
						tr.kind = strings.TrimSpace(upd.Kind)
					}
					// Keep earlier rawInput when later updates omit it or send empty {}.
					if len(rawIn) > 0 {
						tr.rawInput = append(json.RawMessage(nil), rawIn...)
					}
					if len(upd.Locations) > 0 {
						tr.locations = append([]acpToolLocation(nil), upd.Locations...)
					}
				}
				resolvedName, sem, input, command := computeACPToolFields(tr.name, tr.title, tr.kind, tr.rawInput, tr.locations)
				if sem.Action != "" {
					tr.action = sem.Action
				}
				if sem.Target != "" {
					tr.target = sem.Target
				}
				if sem.Summary != "" {
					tr.summary = sem.Summary
				}
				if sem.Label != "" && sem.Label != "tool" {
					tr.label = sem.Label
				}
				if input != "" {
					tr.input = input
				}
				if command != "" {
					tr.command = command
				}
				if sem.Kind != "" {
					tr.toolKind = sem.Kind
				}
				if partial != "" {
					tr.output = partial
				}
				status := strings.ToLower(strings.TrimSpace(upd.Status))
				shouldEnd := !tr.ended && (status == "completed" || status == "failed" || status == "cancelled" || status == "error")
				if shouldEnd {
					tr.ended = true
				}
				metaChanged := exists && (tr.action != prevAction || tr.target != prevTarget || tr.summary != prevSummary || tr.label != prevLabel || tr.input != prevInput || tr.command != prevCommand || tr.toolKind != prevKind)
				finalAction := tr.action
				finalTarget := tr.target
				finalSummary := tr.summary
				finalLabel := tr.label
				finalInput := tr.input
				finalOutput := tr.output
				finalCommand := tr.command
				finalKind := tr.toolKind
				mergedRawIn := append(json.RawMessage(nil), tr.rawInput...)
				elapsed := time.Since(tr.startedAt)
				toolsMu.Unlock()

				if steps := parseACPToolPlan(resolvedName, mergedRawIn); len(steps) > 0 {
					emit(Event{Kind: EventPlan, PlanSteps: steps})
				}
				if strings.EqualFold(resolvedName, "ask_question") || strings.EqualFold(resolvedName, "AskUserQuestion") {
					if qs := ParseStructuredQuestions(mergedRawIn); len(qs) > 0 {
						emit(Event{Kind: EventQuestions, ToolID: id, Questions: qs})
					}
				}

				if !exists {
					emit(Event{
						Kind:        EventToolStart,
						ToolID:      id,
						ToolKind:    finalKind,
						ToolAction:  finalAction,
						ToolTarget:  finalTarget,
						ToolSummary: finalSummary,
						ToolLabel:   finalLabel,
						ToolDetail:  firstNonEmpty(partial, finalInput),
						ToolCommand: finalCommand,
					})
					emit(Event{Kind: EventLog, Text: "$ " + finalLabel})
				}

				if shouldEnd {
					resDetail := firstNonEmpty(partial, finalOutput, finalInput)
					exitCode := extractACPExitCode(upd.RawOutput, resDetail)
					failed := status == "failed" || status == "error" || (exitCode != nil && *exitCode != 0)
					if exitCode == nil && (status == "failed" || status == "error") {
						code := 1
						exitCode = &code
					}
					meta := ""
					if status == "cancelled" {
						meta = "stopped"
					} else if elapsed >= 50*time.Millisecond {
						meta = fmt.Sprintf("%.1fs", elapsed.Seconds())
					}
					emit(Event{
						Kind:         EventToolEnd,
						ToolID:       id,
						ToolKind:     finalKind,
						ToolAction:   finalAction,
						ToolTarget:   finalTarget,
						ToolSummary:  finalSummary,
						ToolLabel:    finalLabel,
						ToolMeta:     meta,
						ToolDetail:   resDetail,
						ToolCommand:  finalCommand,
						ToolExitCode: exitCode,
						ToolError:    failed,
					})
					emitImages(extractContentImages(upd.Content))
					emitImages(extractContentImages(upd.RawOutput))
				} else if partial != "" || metaChanged {
					// Emit live updates whenever in_progress resolves bare titles/rawInput
					// even before any stdout/content chunk arrives.
					emit(Event{
						Kind:        EventToolUpdate,
						ToolID:      id,
						ToolKind:    finalKind,
						ToolAction:  finalAction,
						ToolTarget:  finalTarget,
						ToolSummary: finalSummary,
						ToolLabel:   finalLabel,
						ToolDetail:  firstNonEmpty(partial, finalOutput, finalInput),
						ToolCommand: finalCommand,
					})
				}
			}
		}

		questionsHandler := acpQuestions{ctx: runCtx, emit: emit, write: writeJSON}
		handlePermissionRequest := func(rawID json.RawMessage, rawParams json.RawMessage) {
			var p acpPermissionParams
			if err := json.Unmarshal(rawParams, &p); err != nil {
				_ = writeJSON(map[string]any{
					"jsonrpc": "2.0",
					"id":      rawID,
					"result":  map[string]any{"outcome": map[string]any{"outcome": "cancelled"}},
				})
				return
			}
			if questionsHandler.permission(req.Provider, rawID, p) {
				return
			}
			permMu.Lock()
			permSeq++
			apID := fmt.Sprintf("acp-ap-%d", permSeq)
			ch := make(chan string, 1)
			pendingPerms[apID] = &acpPendingPerm{options: p.Options, ch: ch}
			permMu.Unlock()

			ev := buildACPApprovalEvent(apID, cfg.ProviderName, p, req.WorktreePath)
			emit(ev)

			// Wait for the user's ApprovalCard click in a separate goroutine so the
			// stdout scanner stays non-blocking and continues processing updates.
			go func(idCopy json.RawMessage) {
				select {
				case optID := <-ch:
					if optID != "" {
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result": map[string]any{
								"outcome": map[string]any{
									"outcome":  "selected",
									"optionId": optID,
								},
							},
						})
					} else {
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      idCopy,
							"result": map[string]any{
								"outcome": map[string]any{"outcome": "cancelled"},
							},
						})
					}
				case <-runCtx.Done():
					permMu.Lock()
					delete(pendingPerms, apID)
					permMu.Unlock()
				}
			}(append(json.RawMessage(nil), rawID...))
		}

		ioWG.Add(2)
		go func() {
			defer ioWG.Done()
			defer close(stdoutEOF)
			scanLines(stdout, func(line string) {
				line = strings.TrimSpace(line)
				if line == "" {
					return
				}
				var msg acpMessage
				if err := json.Unmarshal([]byte(line), &msg); err != nil {
					emit(Event{Kind: EventLog, Text: line})
					return
				}

				hasID := len(msg.ID) > 0 && string(msg.ID) != "null"
				if msg.Method != "" && hasID {
					if msg.Method == "session/request_permission" {
						handlePermissionRequest(msg.ID, msg.Params)
					} else if !questionsHandler.handle(req.Provider, msg) {
						_ = writeJSON(map[string]any{
							"jsonrpc": "2.0",
							"id":      msg.ID,
							"error":   map[string]any{"code": -32601, "message": "method not supported by client: " + msg.Method},
						})
					}
					return
				}
				if msg.Method != "" {
					switch msg.Method {
					case "session/update":
						handleSessionUpdate(msg.Params)
					case "$/cancel_request":
						questionsHandler.cancel(msg.Params)
					}
					if cfg.Notification != nil && !suppressUpdates.Load() {
						sessionMu.Lock()
						sid := sessionID
						sessionMu.Unlock()
						if sid != "" {
							cfg.Notification(msg.Method, sid, msg.Params, emit)
						}
					}
					return
				}
				if hasID {
					if idNum, ok := parseRPCNumericID(msg.ID); ok {
						rpcMu.Lock()
						ch, found := pendingRPC[idNum]
						if found {
							delete(pendingRPC, idNum)
						}
						rpcMu.Unlock()
						if found {
							ch <- msg
						}
					}
				}
			}, func(err error) {
				// A dropped RPC response cannot be matched to its waiting call.
				select {
				case stdoutFault <- err:
				default:
				}
				emit(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
			})
		}()

		go func() {
			defer ioWG.Done()
			scanLines(stderr, func(line string) {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" {
					return
				}
				stderrMu.Lock()
				if len(stderrLines) < 20 {
					stderrLines = append(stderrLines, trimmed)
				}
				stderrMu.Unlock()
				emit(Event{Kind: EventLog, Text: trimmed})
			}, func(err error) {
				emit(Event{Kind: EventLog, Text: err.Error()})
			})
		}()

		doneEvent := Event{Kind: EventDone}
		turnErr := func() error {
			initCtx, cancelInit := context.WithTimeout(runCtx, 30*time.Second)
			defer cancelInit()

			initResp, err := callRPC(initCtx, "initialize", map[string]any{
				"protocolVersion":    1,
				"clientCapabilities": acpClientCapabilities(),
				"clientInfo": map[string]any{
					"name":    "mycode",
					"version": "1.0.0",
				},
			})
			if err == nil && initResp.Error != nil && initResp.Error.Code == -32602 {
				// Strict ACP v1 servers predating elicitation reject unknown clientCapabilities keys.
				initResp, err = callRPC(initCtx, "initialize", map[string]any{
					"protocolVersion":    1,
					"clientCapabilities": map[string]any{},
					"clientInfo": map[string]any{
						"name":    "mycode",
						"version": "1.0.0",
					},
				})
			}
			if err != nil {
				return fmt.Errorf("%s initialize failed: %w", cfg.Label, err)
			}
			if initResp.Error != nil {
				return fmt.Errorf("%s initialize: %s", cfg.Label, initResp.Error.Message)
			}
			if cfg.AuthMethod != nil {
				method, err := cfg.AuthMethod(initResp.Result)
				if err != nil {
					return err
				}
				if method != "" {
					// Authenticate before creating or resuming a session; never open a login UI from ACP.
					auth, err := callRPC(initCtx, "authenticate", map[string]any{
						"methodId": method,
						"_meta":    map[string]bool{"headless": true},
					})
					if err != nil {
						return fmt.Errorf("%s authenticate: %w", cfg.Label, err)
					}
					if auth.Error != nil {
						return fmt.Errorf("%s authenticate: %s", cfg.Label, auth.Error.Message)
					}
				}
			}
			emit(Event{Kind: EventLog, Text: cfg.Label + " session initialized"})

			cwd := req.WorktreePath
			if cwd == "" {
				if wd, wdErr := os.Getwd(); wdErr == nil {
					cwd = wd
				} else {
					cwd = "."
				}
			}

			sessRes, err := startACPSession(initCtx, callRPC, cfg.Label, cwd, cfg.SendAddDirs, req, &suppressUpdates)
			if err != nil {
				return err
			}
			sid := sessRes.SessionID
			sessionMu.Lock()
			sessionID = sid
			sessionMu.Unlock()

			targetMode := cfg.ModeID
			if cfg.ResolveMode != nil {
				targetMode = cfg.ResolveMode(sessRes, targetMode)
			}
			if err := configureACPSession(initCtx, callRPC, &sessRes, cfg.Label, targetMode, req); err != nil {
				return err
			}
			emit(Event{Kind: EventSession, SessionID: sid})
			titles.bind(sid, "", emit)
			goals.bind(sid, emit)
			commands.bind(sid, nil, emit)
			if !commands.prepareGoal(initCtx, &req, emit) {
				return runCtx.Err()
			}
			if req.Provider == ProviderHermes {
				emit(sessRes.configEvent(req.Provider))
			}

			var preTurnState any
			if cfg.PreTurnHook != nil {
				preTurnState = cfg.PreTurnHook(sid)
			}

			promptBlocks := acpPromptBlocks(req)
			promptResp, err := callRPC(runCtx, "session/prompt", map[string]any{
				"sessionId": sid,
				"prompt":    promptBlocks,
			})
			if err != nil {
				return err
			}
			if promptResp.Error != nil {
				return fmt.Errorf("%s", promptResp.Error.Message)
			}

			var pr acpPromptResult
			if err := json.Unmarshal(promptResp.Result, &pr); err != nil {
				return fmt.Errorf("decode ACP prompt result: %w", err)
			}
			switch pr.StopReason {
			case "end_turn", "":
				if err := mimoDrain.wait(runCtx, stdoutEOF); err != nil {
					return err
				}
			case "cancelled":
				doneEvent.Outcome = TurnCancelled
			default:
				doneEvent.Outcome = TurnInterrupted
				doneEvent.Text = pr.StopReason
			}
			if pr.Usage != nil {
				if pr.Usage.ThoughtTokens > 0 && !emittedThought.Load() {
					var fallback []string
					if cfg.FallbackThinking != nil {
						fallback = cfg.FallbackThinking(sid, preTurnState)
					}
					if len(fallback) > 0 {
						for _, th := range fallback {
							emit(Event{Kind: EventThinking, Text: th})
						}
					} else {
						emit(Event{
							Kind: EventThinking,
							Text: fmt.Sprintf("Reasoning completed (%d thinking tokens)", pr.Usage.ThoughtTokens),
						})
					}
				}
				totalTokens := pr.Usage.TotalTokens
				if totalTokens == 0 {
					totalTokens = pr.Usage.InputTokens + pr.Usage.OutputTokens
				}
				usageMu.Lock()
				costUSD := lastCostUSD
				usageMu.Unlock()
				if totalTokens > 0 || costUSD > 0 {
					emit(Event{
						Kind: EventUsage,
						Usage: &UsageStats{
							InputTokens:    pr.Usage.InputTokens,
							OutputTokens:   pr.Usage.OutputTokens,
							CachedTokens:   pr.Usage.CachedReadTokens,
							ThinkingTokens: pr.Usage.ThoughtTokens,
							TotalTokens:    totalTokens,
							CostUSD:        costUSD,
						},
					})
					if totalTokens > 0 {
						emit(Event{Kind: EventLog, Text: fmt.Sprintf("✓ %d tokens", totalTokens)})
					}
				}
			}
			if doneEvent.Outcome == "" {
				emit(Event{Kind: EventTurnCompleted})
			}
			return nil
		}()

		// Signal clean EOF to the ACP server so it shuts down promptly after the
		// turn, and force-kill its process group if it lingers beyond 2 seconds.
		closeStdin()
		waitDone := make(chan error, 1)
		go func() {
			ioWG.Wait()
			waitDone <- cmd.Wait()
		}()

		var waitErr error
		select {
		case waitErr = <-waitDone:
		case <-time.After(2 * time.Second):
			_ = cmd.kill()
			waitErr = <-waitDone
		}

		if runCtx.Err() == nil {
			if turnErr != nil {
				msg := turnErr.Error()
				stderrMu.Lock()
				if summary := summarizeStderr(stderrLines); summary != "" && strings.Contains(msg, "exited before replying") {
					msg = summary
				}
				stderrMu.Unlock()
				emit(Event{Kind: EventError, Err: msg})
			} else if waitErr != nil && !strings.Contains(waitErr.Error(), "signal: killed") {
				// Ignore SIGKILL from post-turn shutdown timeout; report only unexpected crashes.
				stderrMu.Lock()
				summary := summarizeStderr(stderrLines)
				stderrMu.Unlock()
				if summary != "" {
					emit(Event{Kind: EventLog, Text: summary})
				}
			}
		}
		if runCtx.Err() != nil {
			doneEvent.Outcome = TurnCancelled
		}
		emit(doneEvent)
	}()

	return NewInteractiveRunHandle(cancelAll, done, resolveApproval), nil
}

func acpHasModel(res acpSessionResult, modelID string) bool {
	if res.Models != nil {
		for _, m := range res.Models.AvailableModels {
			if m.ModelID == modelID {
				return true
			}
		}
	}
	for _, opt := range res.ConfigOptions {
		if opt.Category != "model" && opt.ID != "model" {
			continue
		}
		for _, choice := range opt.allOptions() {
			if choice.Value == modelID || (choice.Value == "" && choice.ID == modelID) {
				return true
			}
		}
	}
	return false
}

func acpMCPServers(explicit []map[string]any, session *SessionMCPConfig) []any {
	out := make([]any, 0, len(explicit)+1)
	for _, s := range explicit {
		if len(s) > 0 {
			out = append(out, s)
		}
	}
	if session != nil && session.Enabled {
		if spec := BuildACPMCPServer(*session); len(spec) > 0 {
			out = append(out, spec)
		}
	}
	return out
}

func callACPSetup(ctx context.Context, callRPC func(context.Context, string, any) (acpMessage, error), method string, params map[string]any, result *acpSessionResult) error {
	resp, err := callRPC(ctx, method, params)
	if err == nil && resp.Error != nil && resp.Error.Code == -32602 {
		if _, hasAddDirs := params["additionalDirectories"]; hasAddDirs {
			// Retry without the non-standard additionalDirectories key on strict ACP servers.
			trimmed := make(map[string]any, len(params)-1)
			for k, v := range params {
				if k != "additionalDirectories" {
					trimmed[k] = v
				}
			}
			resp, err = callRPC(ctx, method, trimmed)
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("%s: %s", method, resp.Error.Message)
	}
	if result != nil {
		if strings.TrimSpace(string(resp.Result)) == "null" {
			return fmt.Errorf("%s returned no session", method)
		}
		if err := json.Unmarshal(resp.Result, result); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
	}
	return nil
}

func cleanUniqueDirs(dirs []string) []string {
	if len(dirs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(dirs))
	out := make([]string, 0, len(dirs))
	for _, raw := range dirs {
		d := strings.TrimSpace(raw)
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	return out
}

func startACPSession(ctx context.Context, callRPC func(context.Context, string, any) (acpMessage, error), label, cwd string, sendAddDirs bool, req RunRequest, suppressUpdates *atomic.Bool) (acpSessionResult, error) {
	var session acpSessionResult
	sid := strings.TrimSpace(req.SessionID)
	params := map[string]any{"cwd": cwd, "mcpServers": acpMCPServers(req.MCPServers, req.SessionMCP)}
	if sendAddDirs {
		if extra := cleanUniqueDirs(req.AddDirs); len(extra) > 0 {
			params["additionalDirectories"] = extra
		}
	}
	if sid == "" {
		if err := callACPSetup(ctx, callRPC, "session/new", params, &session); err != nil {
			return session, fmt.Errorf("%s: %w", label, err)
		}
		if session.SessionID == "" {
			return session, fmt.Errorf("%s session/new returned empty sessionId", label)
		}
		return session, nil
	}

	params["sessionId"] = sid
	if req.ForkSession {
		method := "session/fork"
		if req.Provider == ProviderOhMyPi {
			method = "unstable_session/fork"
		}
		err := callACPSetup(ctx, callRPC, method, params, &session)
		if err == nil && session.SessionID != "" && session.SessionID != sid {
			return session, nil
		}
		if supportsACPCLISessions(req.Provider) {
			// A forked turn requires its own session before it can send a prompt.
			if err == nil {
				err = errors.New("fork returned no new session ID")
			}
			return acpSessionResult{}, fmt.Errorf("%s could not fork session %s: %w", label, sid, err)
		}
		session = acpSessionResult{}
	}
	// Resume and load may replay messages already persisted by MyCode.
	suppressUpdates.Store(true)
	defer suppressUpdates.Store(false)
	if resumeErr := callACPSetup(ctx, callRPC, "session/resume", params, &session); resumeErr != nil {
		session = acpSessionResult{}
		if loadErr := callACPSetup(ctx, callRPC, "session/load", params, &session); loadErr != nil {
			return session, fmt.Errorf("%s could not resume session %s: %w", label, sid, errors.Join(resumeErr, loadErr))
		}
	}
	// Hermes can substitute a new session and report its ID in provenance.
	if (session.SessionID != "" && session.SessionID != sid) ||
		(session.Meta.Hermes.SessionProvenance.ACPSessionID != "" && session.Meta.Hermes.SessionProvenance.ACPSessionID != sid) {
		return session, fmt.Errorf("%s returned a different session ID while resuming %s", label, sid)
	}
	session.SessionID = sid
	return session, nil
}

func configureACPSession(ctx context.Context, callRPC func(context.Context, string, any) (acpMessage, error), sessRes *acpSessionResult, label, mode string, req RunRequest) error {
	sid := sessRes.SessionID
	callSetup := func(method string, params map[string]any) error {
		return callACPSetup(ctx, callRPC, method, params, nil)
	}
	setConfig := func(configID, value string) error {
		const method = "session/set_config_option"
		params := map[string]any{
			"sessionId": sid, "configId": configID, "value": value,
		}
		resp, err := callRPC(ctx, method, params)
		if req.Provider == ProviderGrok && err == nil && resp.Error != nil && resp.Error.Code == -32602 {
			// Grok releases accept either a bare selection or ACP's typed value object.
			params["value"] = map[string]string{"value": value}
			resp, err = callRPC(ctx, method, params)
		}
		if err != nil {
			return fmt.Errorf("%s %q: %s: %w", configID, value, method, err)
		}
		if resp.Error != nil {
			return fmt.Errorf("%s %q: %s: %s", configID, value, method, resp.Error.Message)
		}
		var changed acpSessionResult
		if json.Unmarshal(resp.Result, &changed) == nil && changed.ConfigOptions != nil {
			sessRes.setConfigOptions(changed.ConfigOptions)
		}
		return nil
	}

	if mode != "" {
		var err error
		// Some ACP servers (e.g. Hermes gateway mode) expose a category="mode" config
		// option whose allowed values differ from session/set_mode mode IDs
		// (edit_approval_policy uses ask/workspace_session/session while set_mode uses
		// default/accept_edits/dont_ask). Only use set_config_option when the option
		// accepts mode; otherwise call session/set_mode directly.
		modeOpt := sessRes.configOptionByCategory("mode")
		if modeOpt.ID != "" && modeOpt.acceptsValue(mode) {
			err = setConfig(modeOpt.ID, mode)
		} else {
			err = callSetup("session/set_mode", map[string]any{
				"sessionId": sid, "modeId": mode,
			})
			if err == nil {
				sessRes.reportedMode = PermissionMode(mode)
			}
		}
		if err != nil {
			return fmt.Errorf("%s could not apply permission mode %q: %w", label, mode, err)
		}
	}

	model := strings.TrimSpace(req.Model)
	effort := strings.TrimSpace(req.Effort)
	if req.Provider == ProviderAntigravity {
		effort = antigravityReasoningEffort(model, effort)
	}
	if model != "" {
		if effort != "" && !strings.HasSuffix(model, "-"+effort) && !strings.HasSuffix(model, "#"+effort) {
			switch {
			case acpHasModel(*sessRes, model+"-"+effort):
				model += "-" + effort
			case acpHasModel(*sessRes, model+"#"+effort):
				model += "#" + effort
			}
		}
		if id := sessRes.configID("model"); id != "" {
			if err := setConfig(id, model); err != nil {
				return fmt.Errorf("%s could not apply model %q: %w", label, model, err)
			}
		} else if err := callSetup("session/set_model", map[string]any{
			"sessionId": sid, "modelId": model,
		}); err != nil {
			// ACP servers can expose model selection as a session config option.
			if configErr := setConfig("model", model); configErr != nil {
				return fmt.Errorf("%s could not apply model %q: %w", label, model, errors.Join(err, configErr))
			}
		}
	}
	// OpenCode refreshes the allowed efforts when switching models. Keep its
	// active level when a saved or inferred choice is absent from the new list.
	if req.Provider == ProviderOpenCode && !sessRes.configOptionByCategory("thought_level").acceptsValue(effort) {
		effort = ""
	}
	if effort != "" && !strings.HasSuffix(model, "-"+effort) && !strings.HasSuffix(model, "#"+effort) {
		// Antigravity and Hermes use different configuration IDs for reasoning.
		id := sessRes.configID("thought_level")
		if req.Provider == ProviderCursor {
			id = cursorEffortOption(sessRes.ConfigOptions).ID
		}
		if id != "" {
			if err := setConfig(id, effort); err != nil {
				return fmt.Errorf("%s could not apply reasoning effort: %w", label, err)
			}
		} else {
			// When configOptions were omitted (e.g. standard session/load), try provider-appropriate IDs.
			candidates := []string{"thought_level", "reasoning_effort"}
			if req.Provider == ProviderCursor {
				candidates = []string{"effort", "thought_level", "reasoning_effort"}
			}
			var errs []error
			applied := false
			for _, cid := range candidates {
				if err := setConfig(cid, effort); err == nil {
					applied = true
					break
				} else {
					errs = append(errs, err)
				}
			}
			if !applied {
				return fmt.Errorf("%s could not apply reasoning effort: %w", label, errors.Join(errs...))
			}
		}
	}
	// Hermes recomputes the offered tiers when the model changes.
	if tier := req.ServiceTier; req.Provider == ProviderHermes && tier != "" {
		if tier != sessRes.configOption("service_tier").value() && HasServiceTier(sessRes.hermesTiers(), tier) {
			if err := setConfig("service_tier", tier); err != nil {
				return err
			}
		}
	}
	if req.Provider == ProviderCodeBuddy && req.ContextWindow != "" {
		// The model selection can replace the available budgets in its config response.
		window := sessRes.contextWindow()
		if window.Current != req.ContextWindow {
			for _, choice := range window.Choices {
				if choice.Value == req.ContextWindow {
					if err := setConfig("context_window", choice.Value); err != nil {
						return fmt.Errorf("%s could not apply context window: %w", label, err)
					}
					break
				}
			}
		}
	}
	return nil
}

func buildACPPromptBlocks(prompt string, images []string, files ...[]string) []map[string]any {
	blocks := []map[string]any{
		{"type": "text", "text": prompt},
	}
	for _, path := range images {
		mime, raw, err := readPromptImage(path)
		if err != nil {
			continue
		}
		blocks = append(blocks, map[string]any{
			"type": "image", "mimeType": mime, "data": raw,
		})
	}
	for _, list := range files {
		for _, fp := range list {
			if link := acpFileLink(fp, ""); link != nil {
				blocks = append(blocks, link)
			}
		}
	}
	return blocks
}

func acpPromptBlocks(req RunRequest) []map[string]any {
	if req.wsl == nil {
		return buildACPPromptBlocks(req.Prompt, req.Images, req.Files)
	}
	blocks := buildACPPromptBlocks(req.Prompt, req.Images)
	for i, file := range req.Files {
		if link := acpFileLink(file, req.wsl.files[i]); link != nil {
			blocks = append(blocks, link)
		}
	}
	return blocks
}

func acpFileLink(file, linuxPath string) map[string]any {
	p := strings.TrimSpace(file)
	if p == "" {
		return nil
	}
	if st, err := os.Stat(p); err != nil || st.IsDir() {
		return nil
	}
	uriPath := linuxPath
	if uriPath == "" {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		uriPath = filepath.ToSlash(abs)
	}
	if !strings.HasPrefix(uriPath, "/") {
		// RFC 8089 requires a leading slash before Windows drive letters (file:///C:/...).
		uriPath = "/" + uriPath
	}
	uri := (&url.URL{Scheme: "file", Path: uriPath}).String()
	return map[string]any{"type": "resource_link", "uri": uri, "name": filepath.Base(p)}
}

func firstNonEmptyRaw(vals ...json.RawMessage) json.RawMessage {
	for _, v := range vals {
		trimmed := strings.TrimSpace(string(v))
		if trimmed != "" && trimmed != "null" {
			return v
		}
	}
	return nil
}

func firstMeaningfulRaw(vals ...json.RawMessage) json.RawMessage {
	for _, v := range vals {
		if isMeaningfulRawJSON(v) {
			return v
		}
	}
	return nil
}

func mergeACPTitle(prev, next string) string {
	prev = strings.TrimSpace(prev)
	next = strings.TrimSpace(next)
	if next == "" {
		return prev
	}
	// Do not let a bare completion title ("shell", "grep") overwrite a more
	// descriptive title already received during in_progress.
	if prev != "" && strings.ContainsAny(prev, " \t") && !strings.ContainsAny(next, " \t") {
		return prev
	}
	return next
}

func formatBareACPToolLabel(tool string, rawIn json.RawMessage, locations []acpToolLocation) string {
	if isMeaningfulRawJSON(rawIn) {
		var m map[string]any
		if json.Unmarshal(rawIn, &m) == nil {
			var primaryKey, primaryVal string
			for _, key := range []string{"command", "CommandLine", "cmd", "pattern", "Query", "query", "filePath", "file_path", "path", "Path", "AbsolutePath", "TargetFile", "url", "glob", "include", "description"} {
				if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
					primaryKey = key
					primaryVal = strings.TrimSpace(v)
					break
				}
			}
			if primaryVal != "" {
				arg := primaryVal
				if primaryKey == "pattern" || primaryKey == "Query" || primaryKey == "query" || primaryKey == "glob" {
					for _, scopeKey := range []string{"path", "Path", "filePath", "file_path", "include"} {
						if sv, ok := m[scopeKey].(string); ok && strings.TrimSpace(sv) != "" && strings.TrimSpace(sv) != primaryVal {
							arg = primaryVal + " · " + strings.TrimSpace(sv)
							break
						}
					}
				}
				return truncateLine(tool+" "+arg, 64)
			}
		}
	}
	for _, loc := range locations {
		if p := strings.TrimSpace(loc.Path); p != "" {
			return truncateLine(tool+" "+p, 64)
		}
	}
	return ""
}

func extractACPTextContent(content json.RawMessage, fallback string) string {
	if len(content) > 0 {
		var obj struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &obj) == nil && obj.Text != "" {
			return obj.Text
		}
		var arr []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(content, &arr) == nil && len(arr) > 0 {
			var parts []string
			for _, it := range arr {
				if it.Text != "" {
					parts = append(parts, it.Text)
				}
			}
			if len(parts) > 0 {
				return strings.Join(parts, "")
			}
		}
		var s string
		if json.Unmarshal(content, &s) == nil && s != "" {
			return s
		}
	}
	return fallback
}

func parseACPToolPlan(name string, rawIn json.RawMessage) []PlanStep {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "update_steps":
		return parseUpdateStepsPlan(rawIn)
	case "todo", "todowrite":
		return parseTodoPlan(rawIn)
	default:
		return nil
	}
}

func extractACPToolOutput(content json.RawMessage, rawOutput json.RawMessage) string {
	if isMeaningfulRawJSON(rawOutput) {
		var s string
		if json.Unmarshal(rawOutput, &s) == nil && strings.TrimSpace(s) != "" {
			return truncateBlock(s, 6000)
		}
		var obj map[string]any
		if json.Unmarshal(rawOutput, &obj) == nil {
			stdout, _ := obj["stdout"].(string)
			stderr, _ := obj["stderr"].(string)
			if strings.TrimSpace(stdout) != "" && strings.TrimSpace(stderr) != "" {
				return truncateBlock(strings.TrimRight(stdout, "\n")+"\n"+stderr, 6000)
			}
			for _, key := range []string{"output", "content", "stdout", "stderr", "output_for_prompt", "text", "summary", "error", "message", "result"} {
				if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
					return truncateBlock(v, 6000)
				}
			}
			if errObj, ok := obj["error"].(map[string]any); ok {
				if msg, ok := errObj["message"].(string); ok && strings.TrimSpace(msg) != "" {
					return truncateBlock(msg, 6000)
				}
			}
		}
	}
	if len(content) > 0 {
		var items []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Path     string `json:"path"`
			NewText  string `json:"newText"`
			Resource *struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
			Content *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(content, &items) == nil && len(items) > 0 {
			var parts []string
			for _, it := range items {
				if it.Content != nil && it.Content.Text != "" {
					parts = append(parts, it.Content.Text)
				} else if it.Text != "" {
					parts = append(parts, it.Text)
				} else if it.Resource != nil && strings.TrimSpace(it.Resource.Text) != "" {
					parts = append(parts, it.Resource.Text)
				} else if it.Type == "diff" && strings.TrimSpace(it.Path) != "" {
					if strings.TrimSpace(it.NewText) != "" {
						parts = append(parts, it.Path+"\n"+it.NewText)
					} else {
						parts = append(parts, it.Path)
					}
				}
			}
			if len(parts) > 0 {
				return truncateBlock(strings.Join(parts, "\n"), 6000)
			}
		}
		var single struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Path     string `json:"path"`
			NewText  string `json:"newText"`
			Resource *struct {
				Text string `json:"text"`
			} `json:"resource"`
			Content *struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(content, &single) == nil {
			switch {
			case single.Content != nil && strings.TrimSpace(single.Content.Text) != "":
				return truncateBlock(single.Content.Text, 6000)
			case strings.TrimSpace(single.Text) != "":
				return truncateBlock(single.Text, 6000)
			case single.Resource != nil && strings.TrimSpace(single.Resource.Text) != "":
				return truncateBlock(single.Resource.Text, 6000)
			case single.Type == "diff" && strings.TrimSpace(single.Path) != "":
				if strings.TrimSpace(single.NewText) != "" {
					return truncateBlock(single.Path+"\n"+single.NewText, 6000)
				}
				return truncateBlock(single.Path, 6000)
			}
		}
		if txt := extractToolResultText(content); txt != "" && txt != "[]" && txt != "{}" {
			return txt
		}
	}
	if isMeaningfulRawJSON(rawOutput) {
		var obj map[string]any
		if json.Unmarshal(rawOutput, &obj) == nil {
			// Avoid dumping empty/metadata-only envelopes like {"output":"","metadata":{"exit":0}}.
			if isACPMetadataOnlyOutput(obj) {
				return ""
			}
			if pretty, err := json.MarshalIndent(obj, "", "  "); err == nil {
				return truncateBlock(string(pretty), 6000)
			}
		}
		return extractToolResultText(rawOutput)
	}
	return ""
}

func isACPMetadataOnlyOutput(obj map[string]any) bool {
	if len(obj) == 0 {
		return true
	}
	for k, v := range obj {
		switch k {
		case "metadata", "exit", "exitCode", "exit_code", "code", "title", "truncated":
			continue
		case "output", "stdout", "stderr", "output_for_prompt", "content", "text", "result", "error", "message":
			if v == nil {
				continue
			}
			if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func extractACPExitCode(rawOutput json.RawMessage, text string) *int {
	if isMeaningfulRawJSON(rawOutput) {
		var obj map[string]any
		if json.Unmarshal(rawOutput, &obj) == nil {
			if code := readExitCodeField(obj); code != nil {
				return code
			}
			if meta, ok := obj["metadata"].(map[string]any); ok {
				if code := readExitCodeField(meta); code != nil {
					return code
				}
			}
		}
	}
	return extractExitCode(text)
}

func readExitCodeField(obj map[string]any) *int {
	for _, key := range []string{"exitCode", "exit_code", "exit", "code"} {
		if raw, ok := obj[key]; ok {
			if f, ok := raw.(float64); ok {
				n := int(f)
				return &n
			}
		}
	}
	return nil
}

func buildACPApprovalEvent(apID, providerName string, p acpPermissionParams, worktreePath string) Event {
	tc := p.ToolCall
	toolName := firstNonEmpty(tc.Name, tc.Kind, "tool")
	rawIn := firstNonEmptyRaw(tc.RawInput, tc.Args)

	cmdStr := toolCommand(rawIn)
	var pathStr, summary string
	if len(rawIn) > 0 {
		var m map[string]any
		if json.Unmarshal(rawIn, &m) == nil {
			for _, k := range []string{"Path", "path", "file_path", "filePath", "TargetFile", "AbsolutePath"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					pathStr = strings.TrimSpace(v)
					break
				}
			}
			if v, ok := m["toolSummary"].(string); ok && strings.TrimSpace(v) != "" {
				summary = strings.TrimSpace(v)
			}
		}
	}

	headline := toolName
	switch {
	case cmdStr != "":
		headline = "Run " + truncateLine(cmdStr, 120)
	case strings.TrimSpace(tc.Title) != "" && tc.Title != toolName:
		headline = toolName + " · " + truncateLine(tc.Title, 100)
	case pathStr != "":
		headline = toolName + " " + truncateLine(pathStr, 100)
	}

	note := summary
	if note == "" {
		note = providerName + " requires your confirmation before executing this action."
	}

	var params []ApprovalParam
	params = append(params, ApprovalParam{Key: "Tool", Value: toolName})
	if cmdStr != "" {
		params = append(params, ApprovalParam{Key: "Command", Value: cmdStr})
	}
	if pathStr != "" {
		params = append(params, ApprovalParam{Key: "Path", Value: pathStr})
	}
	if strings.TrimSpace(worktreePath) != "" {
		params = append(params, ApprovalParam{Key: "Worktree", Value: worktreePath})
	}
	if len(params) == 1 && len(rawIn) > 0 {
		params = append(params, ApprovalParam{Key: "Input", Value: truncateLine(string(rawIn), 180)})
	}

	options := []ApprovalDecision{ApprovalDeny}
	for _, decision := range []ApprovalDecision{ApprovalAllowOnce, ApprovalAllowAlways} {
		if selectACPOptionID(p.Options, decision) != "" {
			options = append(options, decision)
		}
	}

	return Event{
		Kind:             EventApproval,
		ToolID:           tc.ToolCallID,
		ApprovalID:       apID,
		ApprovalHeadline: headline,
		ApprovalRisk:     classifyACPApprovalRisk(toolName, tc.Kind, cmdStr),
		ApprovalNote:     note,
		ApprovalParams:   params,
		ApprovalOptions:  options,
	}
}

func classifyACPToolKind(name, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "edit", "delete", "move":
		return "edit"
	case "execute":
		return "command"
	case "search", "fetch":
		return "search"
	case "read":
		return "file"
	case "think":
		return "reasoning"
	}
	return classifyToolKind(name)
}

func classifyACPApprovalRisk(toolName, kind, cmd string) string {
	lowCmd := strings.ToLower(cmd)
	lowName := strings.ToLower(toolName)
	lowKind := strings.ToLower(kind)

	for _, tok := range []string{
		"rm ", "rm -", "git push", "git reset", "gh pr ", "gh issue ", "gh release",
		"curl ", "wget ", "sudo ", "chmod ", "chown ", "docker ", "kubectl ", "npm publish",
		"drop table", "delete ",
	} {
		if strings.Contains(lowCmd, tok) {
			return "high"
		}
	}
	if lowKind == "delete" || lowKind == "execute" || strings.Contains(lowName, "command") || strings.Contains(lowName, "bash") || strings.Contains(lowName, "shell") || strings.Contains(lowName, "terminal") {
		return "high"
	}
	if lowKind == "edit" || strings.Contains(lowName, "edit") || strings.Contains(lowName, "write") || strings.Contains(lowName, "replace") || strings.Contains(lowName, "patch") {
		return "medium"
	}
	return "low"
}

func selectACPOptionID(options []acpPermissionOption, decision ApprovalDecision) string {
	var kind string
	switch decision {
	case ApprovalAllowAlways:
		kind = "allow_always"
	case ApprovalAllowOnce:
		kind = "allow_once"
	case ApprovalDeny:
		kind = "reject_once"
	default:
		return ""
	}
	// A differently scoped option must never replace the user's decision.
	for _, option := range options {
		if option.Kind == kind {
			return option.OptionID
		}
	}
	return ""
}

// parseRPCNumericID is kept explicit for clean error handling if callers ever
// need string-or-int matching.
func parseRPCNumericID(raw json.RawMessage) (int64, bool) {
	var n int64
	if json.Unmarshal(raw, &n) == nil {
		return n, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if parsed, err := strconv.ParseInt(s, 10, 64); err == nil {
			return parsed, true
		}
	}
	return 0, false
}
