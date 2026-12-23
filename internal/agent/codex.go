package agent

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

func buildCodexArgs(req RunRequest) []string {
	if req.SessionID != "" {
		subcmd := "resume"
		if req.ForkSession {
			subcmd = "fork"
		}
		mode := NormalizePermissionMode(ProviderCodex, req.Mode)
		args := []string{"exec"}
		// Codex accepts --approve-for-me on exec, before the resume subcommand.
		if mode == ModeCodexApproveForMe && !req.ForkSession {
			args = append(args, "--approve-for-me")
		}
		args = append(args,
			subcmd,
			"--json",
			"--skip-git-repo-check",
		)
		if strings.TrimSpace(req.Model) != "" {
			args = append(args, "-m", strings.TrimSpace(req.Model))
		}
		if eff := strings.TrimSpace(req.Effort); eff != "" {
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", eff))
		}
		if req.WebSearch {
			args = append(args, "-c", `web_search="live"`)
		}
		if req.SessionMCP != nil && req.SessionMCP.Enabled {
			args = append(args, BuildCodexMCPArgs(*req.SessionMCP)...)
		}
		for _, img := range req.Images {
			if strings.TrimSpace(img) != "" {
				args = append(args, "-i", strings.TrimSpace(img))
			}
		}
		// Resume takes sandbox overrides through configuration.
		switch mode {
		case ModeCodexBypass:
			args = append(args, "--dangerously-bypass-approvals-and-sandbox")
		case ModeCodexReadOnly:
			args = append(args, "-c", `sandbox_mode="read-only"`)
		case ModeCodexFullAccess:
			args = append(args, "-c", `sandbox_mode="danger-full-access"`)
		case ModeCodexWorkspaceWrite:
			args = append(args, "-c", `sandbox_mode="workspace-write"`)
		default: // ModeCodexApproveForMe
			args = append(args, "-c", `sandbox_mode="workspace-write"`, "-c", `approval_policy="on-request"`)
		}
		args = append(args, req.SessionID, req.Prompt)
		return args
	}

	args := []string{
		"exec",
		"--json",
		"--skip-git-repo-check",
	}
	if req.WorktreePath != "" {
		args = append(args, "-C", req.WorktreePath)
	}
	if strings.TrimSpace(req.Model) != "" {
		args = append(args, "-m", strings.TrimSpace(req.Model))
	}
	if eff := strings.TrimSpace(req.Effort); eff != "" {
		args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", eff))
	}
	if req.WebSearch {
		args = append(args, "-c", `web_search="live"`)
	}
	if req.SessionMCP != nil && req.SessionMCP.Enabled {
		args = append(args, BuildCodexMCPArgs(*req.SessionMCP)...)
	}
	for _, dir := range req.AddDirs {
		if d := strings.TrimSpace(dir); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	for _, img := range req.Images {
		if strings.TrimSpace(img) != "" {
			args = append(args, "-i", strings.TrimSpace(img))
		}
	}
	switch NormalizePermissionMode(ProviderCodex, req.Mode) {
	case ModeCodexReadOnly:
		args = append(args, "-s", "read-only")
	case ModeCodexFullAccess:
		args = append(args, "-s", "danger-full-access")
	case ModeCodexBypass:
		args = append(args, "--dangerously-bypass-approvals-and-sandbox")
	case ModeCodexWorkspaceWrite:
		args = append(args, "-s", "workspace-write")
	default: // ModeCodexApproveForMe
		// Codex rejects combining --approve-for-me with --sandbox/-s because
		// --approve-for-me already enforces the workspace-write sandbox.
		args = append(args, "--approve-for-me")
	}
	args = append(args, req.Prompt)
	return args
}

type codexUsage struct {
	InputTokens       int `json:"input_tokens"`
	CachedInputTokens int `json:"cached_input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	ThinkingTokens    int `json:"reasoning_output_tokens"`
}

type codexEvent struct {
	Type     string      `json:"type"`
	ThreadID string      `json:"thread_id"`
	Message  string      `json:"message"`
	Error    *codexErr   `json:"error"`
	Item     *codexItem  `json:"item"`
	Usage    *codexUsage `json:"usage"`
}

type codexErr struct {
	Message           string `json:"message"`
	AdditionalDetails string `json:"additionalDetails"`
}

// Older streams used a string where current MCP items send a message object.
func (e *codexErr) UnmarshalJSON(raw []byte) error {
	if len(raw) > 0 && raw[0] == '"' {
		return json.Unmarshal(raw, &e.Message)
	}
	type wireError codexErr
	return json.Unmarshal(raw, (*wireError)(e))
}

func (e *codexErr) message() string {
	if e == nil {
		return ""
	}
	if e.Message != "" && e.AdditionalDetails != "" {
		return e.Message + " (" + e.AdditionalDetails + ")"
	}
	return firstNonEmpty(e.Message, e.AdditionalDetails)
}

type codexTodoItem struct {
	Text      string `json:"text"`
	Completed bool   `json:"completed"`
	Status    string `json:"status"`
}

type codexToolResult struct {
	Content         json.RawMessage `json:"content"`
	Structured      json.RawMessage `json:"structured_content"`
	StructuredCamel json.RawMessage `json:"structuredContent"`
	IsError         bool            `json:"isError"`
	Failed          bool            `json:"is_error"`
}

type codexItem struct {
	ID               string           `json:"id"`
	Type             string           `json:"type"`
	Text             string           `json:"text"`
	Command          string           `json:"command"`
	AggregatedOutput string           `json:"aggregated_output"`
	ExitCode         *int             `json:"exit_code"`
	Status           string           `json:"status"`
	Tool             string           `json:"tool"`
	Query            string           `json:"query"`
	Error            *codexErr        `json:"error"`
	Message          string           `json:"message"`
	Server           string           `json:"server"`
	Arguments        json.RawMessage  `json:"arguments"`
	Result           *codexToolResult `json:"result"`
	Action           json.RawMessage  `json:"action"`
	Results          json.RawMessage  `json:"results"`
	Prompt           string           `json:"prompt"`
	AgentsStates     json.RawMessage  `json:"agents_states"`
	Items            []codexTodoItem  `json:"items"`
	Changes          []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	} `json:"changes"`
}

func (b *browserTracker) codexTool(item *codexItem, kind EventKind) (Event, bool) {
	if item.Type == "mcp_tool_call" || item.Type == "dynamic_tool_call" {
		var payload []json.RawMessage
		if item.Result != nil {
			payload = []json.RawMessage{item.Result.Content, item.Result.Structured, item.Result.StructuredCamel}
		}
		failed := item.Result != nil && (item.Result.IsError || item.Result.Failed) || strings.EqualFold(item.Status, "cancelled") || strings.EqualFold(item.Status, "failed") || strings.EqualFold(item.Status, "error") || item.Error.message() != ""
		if ev, ok := b.event(kind, item.ID, item.Server, item.Tool, item.Arguments, failed, payload...); ok {
			return ev, true
		}
	}
	return codexRichTool(item, kind)
}

func codexRichTool(item *codexItem, kind EventKind) (Event, bool) {
	ev := Event{Kind: kind, ToolID: item.ID}
	var detail []string
	switch item.Type {
	case "mcp_tool_call":
		ev.ToolKind = "mcp"
		ev.ToolAction = ToolActionMCP
		target := item.Tool
		if item.Server != "" {
			target = item.Server + " / " + item.Tool
		}
		ev.ToolTarget = truncateLine(target, 72)
		ev.ToolLabel = buildSemanticFallbackLabel(ToolActionMCP, ev.ToolTarget, "", "MCP")
		if op, _ := GitHubTool(target); op == "search_issues" {
			var args struct{ Query, Q string }
			if json.Unmarshal(item.Arguments, &args) == nil {
				ev.ToolTarget = mcpDisplayTarget(target, firstNonEmpty(args.Query, args.Q))
			}
		}
		if item.Result != nil {
			ev.ToolError = item.Result.IsError || item.Result.Failed
			detail = append(detail, extractToolResultText(item.Result.Content), nonNullJSON(item.Result.Structured))
		}
		if strings.EqualFold(item.Status, "cancelled") {
			ev.ToolMeta = "stopped"
		}
		detail = append(detail, nonNullJSON(item.Arguments))
	case "web_search":
		ev.ToolKind = "web"
		ev.ToolAction = ToolActionWebSearch
		ev.ToolTarget = truncateLine(item.Query, 80)
		ev.ToolLabel = buildSemanticFallbackLabel(ToolActionWebSearch, ev.ToolTarget, "", "Web search")
		detail = append(detail, item.Query, nonNullJSON(item.Action), nonNullJSON(item.Results))
	case "collab_tool_call":
		ev.ToolKind = "subagent"
		ev.ToolAction = ToolActionSubagent
		ev.ToolTarget = truncateLine(firstNonEmpty(item.Prompt, item.Tool), 64)
		ev.ToolLabel = buildSemanticFallbackLabel(ToolActionSubagent, ev.ToolTarget, "", item.Tool)
		var states map[string]struct {
			Status  string
			Message string
		}
		if json.Unmarshal(item.AgentsStates, &states) == nil {
			for _, id := range slices.Sorted(maps.Keys(states)) {
				state := states[id]
				detail = append(detail, strings.TrimSpace(id+" · "+state.Status+"\n"+state.Message))
			}
		} else {
			detail = append(detail, nonNullJSON(item.AgentsStates))
		}
		detail = append(detail, item.Prompt)
	default:
		return Event{}, false
	}
	message := item.Error.message()
	ev.ToolError = ev.ToolError || strings.EqualFold(item.Status, "failed") || strings.EqualFold(item.Status, "error") || message != ""
	detail = append([]string{message}, detail...)
	detail = slices.DeleteFunc(detail, func(part string) bool { return strings.TrimSpace(part) == "" })
	ev.ToolDetail = truncateBlock(strings.Join(detail, "\n\n"), 6000)
	return ev, true
}

func nonNullJSON(raw json.RawMessage) string {
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

func newCodexParser() func(string, func(Event)) {
	textFilters := map[string]*codexTextFilter{}
	emittedThink := map[string]int{}
	var browser browserTracker
	var collab codexCollabTracker
	emittedImages := map[string]bool{}

	emitDelta := func(itemID, full string, seen map[string]int, kind EventKind, emit func(Event)) {
		if full == "" {
			return
		}
		prev := seen[itemID]
		if len(full) <= prev {
			return
		}
		delta := full[prev:]
		seen[itemID] = len(full)
		if kind == EventThinking && strings.TrimSpace(delta) == "" {
			return
		}
		emit(Event{Kind: kind, Text: delta})
	}

	emitAgentMessage := func(itemID, full string, final bool, emit func(Event)) {
		if full == "" && !final {
			return
		}
		f := textFilters[itemID]
		if f == nil {
			f = &codexTextFilter{}
			textFilters[itemID] = f
		}
		f.feed(full, final, func(chunk string) {
			if chunk != "" {
				emit(Event{Kind: EventText, Text: chunk, TextID: itemID})
			}
		}, func(dir CodexDirective) {
			if dir.Title != "" {
				emit(Event{Kind: EventStatus, Text: dir.Title})
			}
		})
	}

	emitTodoPlan := func(items []codexTodoItem, emit func(Event)) {
		if len(items) == 0 {
			return
		}
		steps := make([]PlanStep, 0, len(items))
		for _, it := range items {
			title := strings.TrimSpace(it.Text)
			if title == "" {
				continue
			}
			st := "pending"
			if it.Status != "" {
				st = normalizePlanStatus(it.Status)
			} else if it.Completed {
				st = "done"
			}
			steps = append(steps, PlanStep{Title: title, Status: st})
		}
		if len(steps) > 0 {
			emit(Event{Kind: EventPlan, PlanSteps: steps})
		}
	}

	return func(line string, emit func(Event)) {
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		var ev codexEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			emit(Event{Kind: EventLog, Text: line})
			return
		}

		switch ev.Type {
		case "thread.started":
			if ev.ThreadID != "" {
				emit(Event{Kind: EventSession, SessionID: ev.ThreadID})
			}

		case "item.started":
			if ev.Item == nil {
				return
			}
			if tool, ok := browser.codexTool(ev.Item, EventToolStart); ok {
				emit(tool)
				return
			}
			switch ev.Item.Type {
			case "command_execution":
				cleanCmd := truncateLine(UnwrapShellCommand(ev.Item.Command), 80)
				emit(Event{
					Kind:        EventToolStart,
					ToolID:      ev.Item.ID,
					ToolKind:    "command",
					ToolAction:  ToolActionCommand,
					ToolTarget:  cleanCmd,
					ToolLabel:   cleanCmd,
					ToolDetail:  ev.Item.Command,
					ToolCommand: ev.Item.Command,
				})
				emit(Event{Kind: EventLog, Text: "$ " + ev.Item.Command})
			case "file_change":
				emit(Event{
					Kind:       EventToolStart,
					ToolID:     ev.Item.ID,
					ToolKind:   "edit",
					ToolAction: ToolActionEdit,
					ToolLabel:  "Applying patch",
				})
			case "todo_list":
				emitTodoPlan(ev.Item.Items, emit)
			case "reasoning":
				emitDelta(ev.Item.ID, ev.Item.Text, emittedThink, EventThinking, emit)
			case "agent_message":
				emitAgentMessage(ev.Item.ID, ev.Item.Text, false, emit)
			}

		case "item.updated":
			if ev.Item == nil {
				return
			}
			if tool, ok := browser.codexTool(ev.Item, EventToolUpdate); ok {
				emit(tool)
				return
			}
			switch ev.Item.Type {
			case "reasoning":
				emitDelta(ev.Item.ID, ev.Item.Text, emittedThink, EventThinking, emit)
			case "agent_message":
				emitAgentMessage(ev.Item.ID, ev.Item.Text, false, emit)
			case "command_execution":
				if detail := truncateBlock(ev.Item.AggregatedOutput, 6000); detail != "" {
					cleanCmd := truncateLine(UnwrapShellCommand(ev.Item.Command), 80)
					emit(Event{
						Kind:        EventToolUpdate,
						ToolID:      ev.Item.ID,
						ToolKind:    "command",
						ToolAction:  ToolActionCommand,
						ToolTarget:  cleanCmd,
						ToolLabel:   cleanCmd,
						ToolDetail:  detail,
						ToolCommand: ev.Item.Command,
					})
				}
			case "todo_list":
				emitTodoPlan(ev.Item.Items, emit)
			}

		case "item.completed":
			if ev.Item == nil {
				return
			}
			if tool, ok := browser.codexTool(ev.Item, EventToolEnd); ok {
				collab.process(ev.Item, EventToolEnd, tool, emit)
				if tool.Browser == nil && ev.Item.Result != nil {
					for _, imgPath := range extractContentImages(ev.Item.Result.Content) {
						if !emittedImages[imgPath] {
							emittedImages[imgPath] = true
							emit(Event{Kind: EventText, Text: markdownImageBlock(imgPath)})
						}
					}
				}
				return
			}
			toolError := ev.Item.Error.message()
			failed := strings.EqualFold(ev.Item.Status, "failed") ||
				strings.EqualFold(ev.Item.Status, "error") ||
				strings.TrimSpace(toolError) != "" ||
				(ev.Item.ExitCode != nil && *ev.Item.ExitCode != 0)

			switch ev.Item.Type {
			case "reasoning":
				emitDelta(ev.Item.ID, ev.Item.Text, emittedThink, EventThinking, emit)
			case "agent_message":
				emitAgentMessage(ev.Item.ID, ev.Item.Text, true, emit)
			case "todo_list":
				emitTodoPlan(ev.Item.Items, emit)
			case "command_execution":
				detail, full := commandOutput(firstNonEmpty(ev.Item.AggregatedOutput, toolError))
				meta := ""
				if ev.Item.Status == "declined" {
					meta = "denied"
				}
				cleanCmd := truncateLine(UnwrapShellCommand(ev.Item.Command), 80)
				emit(Event{
					Kind:           EventToolEnd,
					ToolID:         ev.Item.ID,
					ToolKind:       "command",
					ToolAction:     ToolActionCommand,
					ToolTarget:     cleanCmd,
					ToolLabel:      cleanCmd,
					ToolMeta:       meta,
					ToolDetail:     detail,
					ToolCommand:    ev.Item.Command,
					ToolFullOutput: full,
					ToolExitCode:   ev.Item.ExitCode,
					ToolError:      failed,
				})
			case "file_change":
				var paths []string
				action := ToolActionEdit
				allAdd := len(ev.Item.Changes) > 0
				allDel := len(ev.Item.Changes) > 0
				for _, ch := range ev.Item.Changes {
					paths = append(paths, ch.Path)
					k := strings.ToLower(strings.TrimSpace(ch.Kind))
					if k != "add" && k != "create" && k != "created" {
						allAdd = false
					}
					if k != "delete" && k != "deleted" && k != "remove" {
						allDel = false
					}
				}
				if allAdd {
					action = ToolActionWrite
				} else if allDel {
					action = ToolActionDelete
				}
				target := ""
				if len(paths) == 1 {
					target = paths[0]
				} else if len(paths) > 1 {
					target = fmt.Sprintf("%s (+%d)", paths[0], len(paths)-1)
				}
				emit(Event{
					Kind:       EventToolEnd,
					ToolID:     ev.Item.ID,
					ToolKind:   KindForAction(action, "edit"),
					ToolAction: action,
					ToolTarget: target,
					ToolLabel:  buildSemanticFallbackLabel(action, target, "", "Edited files"),
					ToolDetail: firstNonEmpty(strings.Join(paths, "\n"), toolError),
					ToolError:  failed,
				})
			case "error":
				emit(Event{Kind: EventStatus, Text: ev.Item.Message})
			}

		case "turn.completed":
			collab.finishAll(emit, false)
			if ev.Usage != nil {
				total := ev.Usage.InputTokens + ev.Usage.OutputTokens
				emit(Event{
					Kind: EventUsage,
					Usage: &UsageStats{
						InputTokens:    ev.Usage.InputTokens,
						OutputTokens:   ev.Usage.OutputTokens,
						CachedTokens:   ev.Usage.CachedInputTokens,
						ThinkingTokens: ev.Usage.ThinkingTokens,
						TotalTokens:    total,
					},
				})
			}
			emit(Event{Kind: EventTurnCompleted})

		case "reconnecting", "turn.reconnecting":
			msg := firstNonEmpty(ev.Message, "Reconnecting…")
			emit(Event{Kind: EventStatus, Text: msg})

		case "context.compacted":
			emit(Event{Kind: EventStatus, Text: "Context compacted"})

		case "error", "turn.failed":
			msg := ev.Message
			if msg == "" && ev.Error != nil {
				msg = ev.Error.Message
			}
			if msg == "" {
				msg = "Codex turn failed"
			}
			emit(Event{Kind: EventError, Err: msg})
		}
	}
}

// CodexDirective represents a recognized Codex Markdown leaf directive
// extracted from assistant prose (such as ::browser-complete{title="..."}).
type CodexDirective struct {
	Name  string
	Title string
}

// ExtractCodexDirectives removes recognized Codex leaf directives outside
// fenced code blocks from text and returns the cleaned Markdown alongside
// the extracted directives in original order.
func ExtractCodexDirectives(text string) (string, []CodexDirective) {
	if !strings.Contains(text, "::") {
		return text, nil
	}
	var out strings.Builder
	out.Grow(len(text))
	var dirs []CodexDirective
	var filter codexTextFilter
	filter.feed(text, true, func(chunk string) {
		out.WriteString(chunk)
	}, func(dir CodexDirective) {
		dirs = append(dirs, dir)
	})
	if len(dirs) == 0 {
		return text, nil
	}
	return out.String(), dirs
}

// codexTextFilter incrementally filters recognized Codex directives from
// cumulative agent_message updates. Lines starting with ":", "`", or "~" are
// buffered until a newline or item completion so partial "::browser-..." tokens
// never flash in the UI, while ordinary prose still streams without delay.
type codexTextFilter struct {
	pos               int
	midLine           bool
	fenceChar         byte
	fenceLen          int
	emittedAny        bool
	pendingSep        string
	strippedSinceEmit bool
}

func (f *codexTextFilter) flushSep(onText func(string)) {
	if f.pendingSep == "" {
		f.strippedSinceEmit = false
		return
	}
	if !f.strippedSinceEmit {
		onText(f.pendingSep)
	} else if f.emittedAny {
		if strings.Count(f.pendingSep, "\n") >= 2 {
			onText("\n\n")
		} else if strings.Contains(f.pendingSep, "\n") {
			onText("\n")
		}
	}
	f.pendingSep = ""
	f.strippedSinceEmit = false
}

func (f *codexTextFilter) feed(full string, final bool, onText func(string), onDir func(CodexDirective)) {
	if len(full) < f.pos {
		return
	}
	for f.pos < len(full) {
		if f.midLine {
			nl := strings.IndexByte(full[f.pos:], '\n')
			if nl < 0 {
				end := len(full)
				if !final && end > f.pos && full[end-1] == '\r' {
					end--
				}
				if end > f.pos {
					onText(full[f.pos:end])
					f.pos = end
				}
				break
			}
			endText := f.pos + nl
			if endText > f.pos && full[endText-1] == '\r' {
				endText--
			}
			if endText > f.pos {
				onText(full[f.pos:endText])
			}
			f.pendingSep += full[endText : f.pos+nl+1]
			f.pos += nl + 1
			f.midLine = false
			continue
		}

		nl := strings.IndexByte(full[f.pos:], '\n')
		if nl >= 0 {
			rawLine := full[f.pos : f.pos+nl+1]
			content := strings.TrimRight(rawLine, "\r\n")
			eol := rawLine[len(content):]
			f.pos += nl + 1

			if f.fenceLen == 0 && strings.TrimSpace(content) == "" {
				f.pendingSep += rawLine
				continue
			}
			if f.fenceLen == 0 {
				if dir, ok := parseCodexDirective(content); ok {
					f.strippedSinceEmit = true
					onDir(dir)
					continue
				}
			}
			updateFenceState(content, &f.fenceChar, &f.fenceLen)
			f.flushSep(onText)
			if content != "" {
				onText(content)
				f.emittedAny = true
			}
			f.pendingSep += eol
			continue
		}

		rem := full[f.pos:]
		if !final {
			trimmed := strings.TrimLeft(rem, " \t")
			if trimmed == "" {
				break
			}
			if f.fenceLen == 0 {
				if trimmed[0] == ':' || trimmed[0] == '`' || trimmed[0] == '~' {
					break
				}
			} else if trimmed[0] == f.fenceChar {
				break
			}
			end := len(full)
			if end > f.pos && full[end-1] == '\r' {
				end--
			}
			if end > f.pos {
				f.flushSep(onText)
				onText(full[f.pos:end])
				f.emittedAny = true
				f.pos = end
				f.midLine = true
			}
			break
		}

		f.pos = len(full)
		content := strings.TrimRight(rem, "\r")
		if f.fenceLen == 0 && strings.TrimSpace(content) == "" {
			f.pendingSep += rem
			break
		}
		if f.fenceLen == 0 {
			if dir, ok := parseCodexDirective(content); ok {
				f.strippedSinceEmit = true
				onDir(dir)
				break
			}
		}
		f.flushSep(onText)
		onText(rem)
		f.emittedAny = true
		break
	}

	if final {
		if f.pendingSep != "" && !f.strippedSinceEmit {
			onText(f.pendingSep)
		}
		f.pendingSep = ""
	}
}

func updateFenceState(line string, fenceChar *byte, fenceLen *int) {
	spaces := 0
	for spaces < len(line) && spaces < 4 && line[spaces] == ' ' {
		spaces++
	}
	if spaces >= 4 || spaces >= len(line) {
		return
	}
	rest := line[spaces:]
	ch := rest[0]
	if ch != '`' && ch != '~' {
		return
	}
	n := 0
	for n < len(rest) && rest[n] == ch {
		n++
	}
	if n < 3 {
		return
	}
	tail := rest[n:]
	if *fenceLen == 0 {
		// CommonMark forbids backticks in a backtick fence's info string.
		if ch == '`' && strings.ContainsRune(tail, '`') {
			return
		}
		*fenceChar = ch
		*fenceLen = n
		return
	}
	if ch == *fenceChar && n >= *fenceLen && strings.Trim(tail, " \t") == "" {
		*fenceChar = 0
		*fenceLen = 0
	}
}

func parseCodexDirective(line string) (CodexDirective, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "::") || !strings.HasSuffix(trimmed, "}") {
		return CodexDirective{}, false
	}
	open := strings.IndexByte(trimmed, '{')
	if open <= 2 {
		return CodexDirective{}, false
	}
	name := strings.TrimSpace(trimmed[2:open])
	// Keep the directive allowlist explicit so ordinary Markdown directives in
	// user docs (e.g. VitePress/MyST containers) are never silently stripped.
	if name != "browser-complete" {
		return CodexDirective{}, false
	}
	attrs, ok := parseDirectiveAttrs(trimmed[open+1 : len(trimmed)-1])
	if !ok {
		return CodexDirective{}, false
	}
	return CodexDirective{
		Name:  name,
		Title: strings.TrimSpace(attrs["title"]),
	}, true
}

func parseDirectiveAttrs(raw string) (map[string]string, bool) {
	attrs := map[string]string{}
	i := 0
	for i < len(raw) {
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == ',') {
			i++
		}
		if i >= len(raw) {
			break
		}
		keyStart := i
		for i < len(raw) && ((raw[i] >= 'a' && raw[i] <= 'z') || (raw[i] >= 'A' && raw[i] <= 'Z') || (raw[i] >= '0' && raw[i] <= '9') || raw[i] == '_' || raw[i] == '-') {
			i++
		}
		if i == keyStart {
			return nil, false
		}
		key := raw[keyStart:i]
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= len(raw) || raw[i] != '=' {
			return nil, false
		}
		i++
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= len(raw) {
			return nil, false
		}
		if raw[i] == '"' || raw[i] == '\'' {
			quote := raw[i]
			i++
			var val strings.Builder
			closed := false
			for i < len(raw) {
				if raw[i] == '\\' && i+1 < len(raw) {
					i++
					val.WriteByte(raw[i])
					i++
					continue
				}
				if raw[i] == quote {
					closed = true
					i++
					break
				}
				val.WriteByte(raw[i])
				i++
			}
			if !closed {
				return nil, false
			}
			attrs[key] = val.String()
			continue
		}
		valStart := i
		for i < len(raw) && raw[i] != ' ' && raw[i] != '\t' && raw[i] != ',' {
			i++
		}
		attrs[key] = raw[valStart:i]
	}
	return attrs, true
}
