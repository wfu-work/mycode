package agent

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func buildAntigravityArgs(req RunRequest) []string {
	args := []string{
		"--output-format", "stream-json",
	}
	if req.SessionID != "" {
		args = append(args, "--conversation", req.SessionID)
	}
	model := strings.TrimSpace(req.Model)
	if model != "" {
		args = append(args, "--model", model)
	}
	if eff := antigravityReasoningEffort(model, req.Effort); eff != "" {
		args = append(args, "--effort", eff)
	}
	switch NormalizePermissionMode(ProviderAntigravity, req.Mode) {
	case ModeAgyBypass:
		args = append(args, "--dangerously-skip-permissions")
	case ModeAgyPlan:
		args = append(args, "--mode", "plan")
	case ModeAgyAcceptEdits:
		args = append(args, "--mode", "accept-edits")
	default: // ModeAgyAuto
		args = append(args, "--mode", "auto")
	}
	// agy's -p/--print is a string flag (unlike claude's bool -p); attaching
	// with "=" prevents prompts starting with "-" from being parsed as flags.
	args = append(args, "-p="+req.Prompt)
	return args
}

// antigravityReasoningEffort filters out effort strings that are already encoded
// in the model ID or represent Orchestrator variant labels (e.g. "carbon",
// "neon", "argon") from ParseTabModels rather than valid `agy --effort` levels.
func antigravityReasoningEffort(model, effort string) string {
	eff := strings.TrimSpace(effort)
	if eff == "" || strings.HasSuffix(model, "-"+eff) || strings.HasPrefix(model, "gemini-pro-orchestrator") {
		return ""
	}
	switch strings.ToLower(eff) {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max":
		return eff
	default:
		return ""
	}
}

// agyWireEnvelope decodes Antigravity CLI's `--output-format stream-json`
// NDJSON format:
//   - {"event":"init","conversation_id":"...","init":{...}}
//   - {"event":"step_update","step_update":{"step_index":N,"state":"ACTIVE|DONE","step_type":"user_input|agent_response|tool",...}}
//   - {"event":"result","result":{"conversation_id":"...","status":"SUCCESS","response":"...","duration_seconds":...,"usage":{...}}}
//
// It also tolerates legacy "type"-keyed envelopes so parser tests and older
// CLI builds remain compatible.
type agyWireEnvelope struct {
	Event          string          `json:"event"`
	Type           string          `json:"type"`
	ConversationID string          `json:"conversation_id"`
	SessionID      string          `json:"session_id"`
	StepUpdate     *agyStepUpdate  `json:"step_update"`
	Result         json.RawMessage `json:"result"`
	Error          string          `json:"error"`
	IsError        bool            `json:"is_error"`

	// Legacy / alternate flat fields
	Text     string          `json:"text"`
	Delta    string          `json:"delta"`
	Thinking string          `json:"thinking"`
	Content  string          `json:"content"`
	ID       string          `json:"id"`
	ToolID   string          `json:"tool_id"`
	ToolName string          `json:"tool_name"`
	Name     string          `json:"name"`
	Input    json.RawMessage `json:"input"`
	Output   json.RawMessage `json:"output"`
	Message  *claudeMessage  `json:"message"`
}

type agyStepUpdate struct {
	ConversationID  string           `json:"conversation_id"`
	StepIndex       int              `json:"step_index"`
	State           string           `json:"state"`
	StepType        string           `json:"step_type"`
	TextDelta       string           `json:"text_delta"`
	ThinkingDelta   string           `json:"thinking_delta"`
	Thinking        string           `json:"thinking"`
	ThoughtDelta    string           `json:"thought_delta"`
	Thought         string           `json:"thought"`
	ReasoningDelta  string           `json:"reasoning_delta"`
	Reasoning       string           `json:"reasoning"`
	ToolName        string           `json:"tool_name"`
	DurationSeconds float64          `json:"duration_seconds"`
	Error           string           `json:"error"`
	ToolInfo        *agyToolInfo     `json:"tool_info"`
	SubagentInfo    *agySubagentInfo `json:"subagent_info"`
	Usage           *agyUsage        `json:"usage"`
}

type agySubagentInfo struct {
	Role           string `json:"role"`
	TypeName       string `json:"type_name"`
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
}

type agyToolInfo struct {
	Name       string          `json:"name"`
	Parameters json.RawMessage `json:"parameters"`
	Output     json.RawMessage `json:"output"`
	Error      json.RawMessage `json:"error"`
}

type agyResultPayload struct {
	ConversationID  string    `json:"conversation_id"`
	Status          string    `json:"status"`
	Response        string    `json:"response"`
	Error           string    `json:"error"`
	DurationSeconds float64   `json:"duration_seconds"`
	NumTurns        int       `json:"num_turns"`
	Usage           *agyUsage `json:"usage"`
}

type agyUsage struct {
	InputTokens     int `json:"input_tokens"`
	OutputTokens    int `json:"output_tokens"`
	ThinkingTokens  int `json:"thinking_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
	TotalTokens     int `json:"total_tokens"`
}

func newAntigravityParser() func(string, func(Event)) {
	var browser browserTracker
	var subagents bgSubagentTracker
	var streamedText bool
	var emittedRealThinking bool
	var lastConvID string
	emittedThinkingSteps := map[int]bool{}
	startedTools := map[string]bool{}

	return func(line string, emit func(Event)) {
		line = strings.TrimSpace(line)
		if line == "" {
			return
		}
		var env agyWireEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			// Never leak malformed/partial JSON blobs into the chat bubble; route
			// unrecognized lines to the terminal log instead.
			if strings.HasPrefix(line, "{") {
				emit(Event{Kind: EventLog, Text: line})
			} else {
				emit(Event{Kind: EventText, Text: line + "\n"})
			}
			return
		}

		sid := firstNonEmpty(env.ConversationID, env.SessionID)
		if env.StepUpdate != nil && sid == "" {
			sid = env.StepUpdate.ConversationID
		}
		if sid != "" {
			lastConvID = sid
			subagents.bindSession(sid)
			emit(Event{Kind: EventSession, SessionID: sid})
		}

		kind := firstNonEmpty(env.Event, env.Type)
		switch kind {
		case "init":
			emit(Event{Kind: EventLog, Text: "agy session initialized"})

		case "step_update":
			if env.StepUpdate == nil {
				return
			}
			su := env.StepUpdate
			switch su.StepType {
			case "user_input":
				return

			case "agent_response":
				thinkBlock := fmt.Sprintf("agy-%06d-0-think", max(0, su.StepIndex))
				textBlock := fmt.Sprintf("agy-%06d-1-text", max(0, su.StepIndex))
				if th := firstNonEmpty(su.ThinkingDelta, su.Thinking, su.ThoughtDelta, su.Thought, su.ReasoningDelta, su.Reasoning); th != "" {
					emittedRealThinking = true
					emittedThinkingSteps[su.StepIndex] = true
					emit(Event{Kind: EventThinking, BlockID: thinkBlock, Text: th})
				}
				if su.TextDelta != "" {
					streamedText = true
					emit(Event{Kind: EventText, BlockID: textBlock, Text: su.TextDelta})
				}
				// Antigravity CLI's `--output-format stream-json` omits thought prose from
				// `step_update` and only reports `usage.thinking_tokens`, while writing the
				// full `thinking` text to the conversation's `transcript.jsonl` on step DONE.
				// Emitting with thinkBlock (< textBlock) anchors retroactive thinking before
				// this step's streamed reply prose instead of at the end of the reply.
				if strings.EqualFold(su.State, "DONE") && su.Usage != nil && su.Usage.ThinkingTokens > 0 && !emittedThinkingSteps[su.StepIndex] {
					emittedThinkingSteps[su.StepIndex] = true
					convID := firstNonEmpty(su.ConversationID, lastConvID)
					if realThinking := readAgyStepThinking(convID, su.StepIndex); realThinking != "" {
						emittedRealThinking = true
						emit(Event{Kind: EventThinking, BlockID: thinkBlock, Text: realThinking})
					} else if !emittedRealThinking {
						emit(Event{
							Kind:    EventThinking,
							BlockID: thinkBlock,
							Text:    fmt.Sprintf("Reasoning completed (%.1fs · %d thinking tokens)", su.DurationSeconds, su.Usage.ThinkingTokens),
						})
					}
				}

			case "checkpoint":
				emit(Event{Kind: EventStatus, Text: "Checkpoint saved"})

			case "subagent":
				toolID := fmt.Sprintf("agy-sub-%d", su.StepIndex)
				role := "Subagent"
				detail := ""
				if su.SubagentInfo != nil {
					role = firstNonEmpty(su.SubagentInfo.Role, su.SubagentInfo.TypeName, role)
					detail = su.SubagentInfo.ConversationID
				}
				target := truncateLine(role, 64)
				lbl := buildSemanticFallbackLabel(ToolActionSubagent, target, "", "Subagent")
				if !startedTools[toolID] {
					startedTools[toolID] = true
					emit(Event{
						Kind:       EventToolStart,
						BlockID:    fmt.Sprintf("agy-%06d-0-tool", max(0, su.StepIndex)),
						ToolID:     toolID,
						ToolKind:   "subagent",
						ToolAction: ToolActionSubagent,
						ToolTarget: target,
						ToolLabel:  lbl,
						ToolDetail: detail,
					})
				}
				if strings.EqualFold(su.State, "DONE") || strings.EqualFold(su.State, "ERROR") {
					failed := strings.EqualFold(su.State, "ERROR") || strings.TrimSpace(su.Error) != ""
					if su.SubagentInfo != nil && su.SubagentInfo.ConversationID != "" &&
						subagents.onSubagentStepDone(su.SubagentInfo.ConversationID, failed, firstNonEmpty(su.Error, detail), emit) {
						return
					}
					meta := ""
					if su.DurationSeconds > 0 {
						meta = fmt.Sprintf("%.1fs", su.DurationSeconds)
					}
					emit(Event{
						Kind:       EventToolEnd,
						ToolID:     toolID,
						ToolKind:   "subagent",
						ToolAction: ToolActionSubagent,
						ToolTarget: target,
						ToolLabel:  lbl,
						ToolMeta:   meta,
						ToolDetail: firstNonEmpty(su.Error, detail),
						ToolError:  failed,
					})
				}

			case "tool":
				toolID := fmt.Sprintf("agy-step-%d", su.StepIndex)
				toolName := su.ToolName
				var params, out, toolErrRaw json.RawMessage
				if su.ToolInfo != nil {
					toolName = firstNonEmpty(su.ToolInfo.Name, toolName)
					params = su.ToolInfo.Parameters
					out = su.ToolInfo.Output
					toolErrRaw = su.ToolInfo.Error
				}
				if toolName == "" {
					toolName = "tool"
				}
				if !startedTools[toolID] {
					if ev, ok := browser.event(EventToolStart, toolID, "", toolName, params, false); ok {
						ev.BlockID = fmt.Sprintf("agy-%06d-0-tool", max(0, su.StepIndex))
						startedTools[toolID] = true
						emit(ev)
					}
				}
				state := EventToolUpdate
				if strings.EqualFold(su.State, "DONE") || strings.EqualFold(su.State, "ERROR") {
					state = EventToolEnd
				}
				if ev, ok := browser.event(state, toolID, "", toolName, params, strings.EqualFold(su.State, "ERROR") || su.Error != "" || extractAgyToolError(toolErrRaw) != "", out); ok {
					if state == EventToolEnd || len(out) > 0 {
						emit(ev)
					}
					return
				}
				if toolName == "update_steps" {
					if steps := parseUpdateStepsPlan(params); len(steps) > 0 {
						emit(Event{Kind: EventPlan, PlanSteps: steps})
					}
				}
				if strings.EqualFold(toolName, "ask_question") {
					if qs := ParseStructuredQuestions(params); len(qs) > 0 {
						emit(Event{Kind: EventQuestions, Questions: qs})
					}
				}
				sem := SemanticizeToolCall(toolName, "", "", params)
				detail := formatToolInput(params)
				var command string
				if sem.Action == ToolActionCommand {
					command = toolCommand(params)
				}

				if !startedTools[toolID] {
					startedTools[toolID] = true
					emit(Event{
						Kind:        EventToolStart,
						BlockID:     fmt.Sprintf("agy-%06d-0-tool", max(0, su.StepIndex)),
						ToolID:      toolID,
						ToolKind:    sem.Kind,
						ToolAction:  sem.Action,
						ToolTarget:  sem.Target,
						ToolSummary: sem.Summary,
						ToolLabel:   sem.Label,
						ToolDetail:  detail,
						ToolCommand: command,
					})
					emit(Event{Kind: EventLog, Text: "$ " + sem.Label})
				}

				if strings.EqualFold(su.State, "DONE") || strings.EqualFold(su.State, "ERROR") {
					toolErr := extractAgyToolError(toolErrRaw)
					resDetail := firstNonEmpty(extractToolResultText(out), toolErr, su.Error, detail)
					meta := ""
					if su.DurationSeconds > 0 {
						meta = fmt.Sprintf("%.1fs", su.DurationSeconds)
					}
					exitCode := extractExitCode(resDetail)
					failed := strings.EqualFold(su.State, "ERROR") ||
						strings.TrimSpace(su.Error) != "" ||
						toolErr != "" ||
						(exitCode != nil && *exitCode != 0)
					if subagents.onToolComplete(nil, toolName, params, out, toolID, sem.Target, sem.Summary, sem.Label, resDetail, failed, emit) {
						return
					}
					emit(Event{
						Kind:         EventToolEnd,
						ToolID:       toolID,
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
				}
			}

		case "result":
			subagents.finishAll(emit, false)
			var rp agyResultPayload
			if len(env.Result) > 0 && json.Unmarshal(env.Result, &rp) == nil && (rp.Status != "" || rp.Response != "" || rp.ConversationID != "" || rp.Error != "") {
				if rp.ConversationID != "" {
					emit(Event{Kind: EventSession, SessionID: rp.ConversationID})
				}
				if rp.Status != "" && !strings.EqualFold(rp.Status, "SUCCESS") {
					emit(Event{Kind: EventError, Err: firstNonEmpty(rp.Error, rp.Response, "Antigravity status: "+rp.Status)})
					return
				}
				if rp.Usage != nil && rp.Usage.ThinkingTokens > 0 && !emittedRealThinking && len(emittedThinkingSteps) == 0 {
					emit(Event{
						Kind:    EventThinking,
						BlockID: "agy-000000-0-think",
						Text:    fmt.Sprintf("Reasoning completed (%.1fs · %d thinking tokens)", rp.DurationSeconds, rp.Usage.ThinkingTokens),
					})
				}
				if rp.Response != "" && !streamedText {
					streamedText = true
					emit(Event{Kind: EventText, BlockID: "agy-000000-1-text", Text: rp.Response})
				}
				if rp.Usage != nil && rp.Usage.TotalTokens > 0 {
					emit(Event{
						Kind: EventUsage,
						Usage: &UsageStats{
							InputTokens:    rp.Usage.InputTokens,
							OutputTokens:   rp.Usage.OutputTokens,
							CachedTokens:   rp.Usage.CacheReadTokens,
							ThinkingTokens: rp.Usage.ThinkingTokens,
							TotalTokens:    rp.Usage.TotalTokens,
						},
					})
					emit(Event{Kind: EventLog, Text: fmt.Sprintf("✓ %.1fs · %d tokens", rp.DurationSeconds, rp.Usage.TotalTokens)})
				}
				return
			}
			// Fallback for string-typed result field.
			var resStr string
			_ = json.Unmarshal(env.Result, &resStr)
			if env.IsError {
				emit(Event{Kind: EventError, Err: firstNonEmpty(env.Error, resStr, "Antigravity returned an error")})
				return
			}
			if resStr != "" && !streamedText {
				streamedText = true
				emit(Event{Kind: EventText, Text: resStr})
			}

		case "thinking", "reasoning":
			if txt := firstNonEmpty(env.Thinking, env.Text, env.Delta, env.Content); txt != "" {
				emittedRealThinking = true
				emit(Event{Kind: EventThinking, Text: txt})
			}

		case "text", "text_delta", "assistant_delta", "message_delta":
			if txt := firstNonEmpty(env.Delta, env.Text, env.Content); txt != "" {
				streamedText = true
				emit(Event{Kind: EventText, Text: txt})
			}

		case "assistant":
			if env.Message != nil {
				for _, blk := range env.Message.Content {
					switch blk.Type {
					case "thinking":
						if s := strings.TrimSpace(blk.Thinking); s != "" {
							emittedRealThinking = true
							emit(Event{Kind: EventThinking, Text: s})
						}
					case "text":
						if blk.Text != "" {
							streamedText = true
							emit(Event{Kind: EventText, Text: blk.Text})
						}
					case "tool_use":
						sem := SemanticizeToolCall(blk.Name, "", "", blk.Input)
						emit(Event{
							Kind:        EventToolStart,
							ToolID:      blk.ID,
							ToolKind:    sem.Kind,
							ToolAction:  sem.Action,
							ToolTarget:  sem.Target,
							ToolSummary: sem.Summary,
							ToolLabel:   sem.Label,
							ToolDetail:  formatToolInput(blk.Input),
						})
					}
				}
			} else if txt := firstNonEmpty(env.Text, env.Content); txt != "" {
				streamedText = true
				emit(Event{Kind: EventText, Text: txt})
			}

		case "tool_use", "tool_call", "tool_start":
			name := firstNonEmpty(env.ToolName, env.Name, "tool")
			id := firstNonEmpty(env.ToolID, env.ID, name)
			if ev, ok := browser.event(EventToolStart, id, "", name, env.Input, false); ok {
				emit(ev)
				return
			}
			sem := SemanticizeToolCall(name, "", "", env.Input)
			emit(Event{
				Kind:        EventToolStart,
				ToolID:      id,
				ToolKind:    sem.Kind,
				ToolAction:  sem.Action,
				ToolTarget:  sem.Target,
				ToolSummary: sem.Summary,
				ToolLabel:   sem.Label,
				ToolDetail:  formatToolInput(env.Input),
			})
			emit(Event{Kind: EventLog, Text: "$ " + sem.Label})

		case "tool_result", "tool_end":
			id := firstNonEmpty(env.ToolID, env.ID)
			if ev, ok := browser.event(EventToolEnd, id, "", "", nil, env.Error != "", env.Output); ok {
				emit(ev)
				return
			}
			detail := firstNonEmpty(extractToolResultText(env.Output), env.Text, env.Content)
			emit(Event{
				Kind:       EventToolEnd,
				ToolID:     id,
				ToolDetail: detail,
			})

		case "error":
			emit(Event{Kind: EventError, Err: firstNonEmpty(env.Error, env.Text, "Antigravity error")})

		default:
			emit(Event{Kind: EventLog, Text: line})
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func formatAgyToolCall(name string, rawInput json.RawMessage) (string, string) {
	if strings.Contains(strings.ToLower(name), "subagent") && len(rawInput) > 0 {
		var m map[string]any
		if json.Unmarshal(rawInput, &m) == nil {
			role, _ := m["Role"].(string)
			typeName, _ := m["TypeName"].(string)
			if lbl := firstNonEmpty(role, typeName); lbl != "" {
				return "subagent · " + truncateLine(lbl, 54), truncateLine(string(rawInput), 260)
			}
		}
	}
	return formatToolCall(name, rawInput)
}

func extractAgyToolError(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		msg := firstNonEmpty(obj.Message, obj.Error)
		if obj.Type != "" && msg != "" {
			return obj.Type + ": " + msg
		}
		return firstNonEmpty(msg, obj.Type)
	}
	return trimmed
}

// agyBrainRootsOverride allows tests to point transcript lookup at a temp dir.
var agyBrainRootsOverride []string

func agyBrainRoots() []string {
	if len(agyBrainRootsOverride) > 0 {
		return agyBrainRootsOverride
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "brain"),
		filepath.Join(home, ".gemini", "antigravity", "brain"),
	}
}

type agyTranscriptEntry struct {
	StepIndex       int      `json:"step_index"`
	Thinking        string   `json:"thinking"`
	TruncatedFields []string `json:"truncated_fields"`
}

func readAgyStepThinking(convID string, stepIndex int) string {
	convID = strings.TrimSpace(convID)
	if convID == "" || stepIndex < 0 || strings.ContainsAny(convID, `/\`) || convID == "." || convID == ".." {
		return ""
	}
	var logDir string
	for _, root := range agyBrainRoots() {
		cand := filepath.Join(root, convID, ".system_generated", "logs")
		if st, err := os.Stat(filepath.Join(cand, "transcript.jsonl")); err == nil && !st.IsDir() {
			logDir = cand
			break
		}
	}
	if logDir == "" {
		return ""
	}

	compactPath := filepath.Join(logDir, "transcript.jsonl")
	fullPath := filepath.Join(logDir, "transcript_full.jsonl")

	if entry, found := findAgyTranscriptStep(compactPath, stepIndex); found {
		return resolveAgyThinking(entry, fullPath, stepIndex)
	}
	// Tolerate a brief async flush race between stdout DONE and transcript write.
	time.Sleep(40 * time.Millisecond)
	if entry, found := findAgyTranscriptStep(compactPath, stepIndex); found {
		return resolveAgyThinking(entry, fullPath, stepIndex)
	}
	return ""
}

func resolveAgyThinking(entry agyTranscriptEntry, fullPath string, stepIndex int) string {
	if slices.Contains(entry.TruncatedFields, "thinking") {
		if full, ok := findAgyTranscriptStep(fullPath, stepIndex); ok && strings.TrimSpace(full.Thinking) != "" {
			return strings.TrimSpace(full.Thinking)
		}
	}
	return strings.TrimSpace(entry.Thinking)
}

const maxAgyTranscriptCacheFiles = 32

type agyTranscriptFileIndex struct {
	size        int64
	modTime     time.Time
	offset      int64
	maxStep     int
	stepOffsets map[int]int64
	lastUsed    uint64
}

var (
	agyTranscriptMu    sync.Mutex
	agyTranscriptFiles = make(map[string]*agyTranscriptFileIndex)
	agyTranscriptClock uint64
)

// extractAgyStepIndexFast finds the top-level JSON integer field "step_index"
// without deserializing multi-megabyte tool payloads or thinking bodies.
func extractAgyStepIndexFast(line []byte) (int, bool) {
	depth := 0
	inStr := false
	escaped := false
	i := 0
	n := len(line)
	for i < n {
		b := line[i]
		if inStr {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				inStr = false
			}
			i++
			continue
		}
		switch b {
		case '{':
			depth++
			i++
		case '}':
			depth--
			i++
		case '"':
			if depth == 1 && i+12 < n && bytes.Equal(line[i:i+12], []byte(`"step_index"`)) {
				j := i + 12
				for j < n && (line[j] == ' ' || line[j] == '\t') {
					j++
				}
				if j < n && line[j] == ':' {
					j++
					for j < n && (line[j] == ' ' || line[j] == '\t') {
						j++
					}
					start := j
					if j < n && line[j] == '-' {
						j++
					}
					digitsStart := j
					for j < n && line[j] >= '0' && line[j] <= '9' {
						j++
					}
					if j > digitsStart {
						v, err := strconv.Atoi(string(line[start:j]))
						if err == nil {
							return v, true
						}
					}
				}
			}
			inStr = true
			i++
		default:
			i++
		}
	}
	return 0, false
}

func invalidateAgyTranscriptIndex(path string) {
	agyTranscriptMu.Lock()
	delete(agyTranscriptFiles, path)
	agyTranscriptMu.Unlock()
}

func scanAgyTranscriptIncremental(path string) (maxStep int, offsets map[int]int64, ok bool) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return -1, nil, false
	}

	agyTranscriptMu.Lock()
	idx := agyTranscriptFiles[path]
	var startOffset int64
	if idx != nil {
		if fi.Size() == idx.size && fi.ModTime().Equal(idx.modTime) {
			agyTranscriptClock++
			idx.lastUsed = agyTranscriptClock
			cp := make(map[int]int64, len(idx.stepOffsets))
			for k, v := range idx.stepOffsets {
				cp[k] = v
			}
			maxStep = idx.maxStep
			agyTranscriptMu.Unlock()
			return maxStep, cp, true
		}
		if fi.Size() >= idx.offset {
			startOffset = idx.offset
		} else {
			idx = nil
		}
	}
	agyTranscriptMu.Unlock()

	f, err := os.Open(path)
	if err != nil {
		return -1, nil, false
	}
	defer f.Close()

	if startOffset > 0 {
		if _, err := f.Seek(startOffset, io.SeekStart); err != nil {
			startOffset = 0
			idx = nil
		}
	}

	newOffsets := make(map[int]int64)
	newMax := -1
	pos := startOffset
	committedPos := startOffset
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		lineStart := pos
		line, rerr := br.ReadBytes('\n')
		if len(line) > 0 {
			pos += int64(len(line))
			completeLine := line[len(line)-1] == '\n'
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				if step, found := extractAgyStepIndexFast(trimmed); found {
					newOffsets[step] = lineStart
					if step > newMax {
						newMax = step
					}
					if completeLine {
						committedPos = pos
					}
				} else if completeLine {
					committedPos = pos
				}
			} else if completeLine {
				committedPos = pos
			}
		}
		if rerr != nil {
			break
		}
	}

	agyTranscriptMu.Lock()
	cur := agyTranscriptFiles[path]
	if cur == nil || startOffset == 0 || fi.Size() < cur.offset {
		cur = &agyTranscriptFileIndex{
			maxStep:     -1,
			stepOffsets: make(map[int]int64, len(newOffsets)),
		}
		if len(agyTranscriptFiles) >= maxAgyTranscriptCacheFiles {
			var oldestKey string
			var oldestUsed uint64
			for k, v := range agyTranscriptFiles {
				if oldestKey == "" || v.lastUsed < oldestUsed {
					oldestKey, oldestUsed = k, v.lastUsed
				}
			}
			delete(agyTranscriptFiles, oldestKey)
		}
		agyTranscriptFiles[path] = cur
	}
	for k, v := range newOffsets {
		cur.stepOffsets[k] = v
	}
	if newMax > cur.maxStep {
		cur.maxStep = newMax
	}
	cur.offset = committedPos
	cur.size = fi.Size()
	cur.modTime = fi.ModTime()
	agyTranscriptClock++
	cur.lastUsed = agyTranscriptClock

	cp := make(map[int]int64, len(cur.stepOffsets))
	for k, v := range cur.stepOffsets {
		cp[k] = v
	}
	maxStep = cur.maxStep
	agyTranscriptMu.Unlock()
	return maxStep, cp, true
}

func readAgyTranscriptEntryAt(f *os.File, off int64) (agyTranscriptEntry, bool) {
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return agyTranscriptEntry{}, false
	}
	br := bufio.NewReaderSize(f, 16*1024)
	line, _ := br.ReadBytes('\n')
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return agyTranscriptEntry{}, false
	}
	var entry agyTranscriptEntry
	if json.Unmarshal(trimmed, &entry) != nil {
		return agyTranscriptEntry{}, false
	}
	return entry, true
}

func findAgyTranscriptStep(path string, stepIndex int) (agyTranscriptEntry, bool) {
	for attempt := 0; attempt < 2; attempt++ {
		_, offsets, ok := scanAgyTranscriptIncremental(path)
		if !ok {
			return agyTranscriptEntry{}, false
		}
		off, found := offsets[stepIndex]
		if !found {
			return agyTranscriptEntry{}, false
		}
		f, err := os.Open(path)
		if err != nil {
			return agyTranscriptEntry{}, false
		}
		entry, okRead := readAgyTranscriptEntryAt(f, off)
		f.Close()
		if okRead && entry.StepIndex == stepIndex {
			return entry, true
		}
		// File may have been rewritten in-place; drop cached index and rescan once.
		invalidateAgyTranscriptIndex(path)
	}
	return agyTranscriptEntry{}, false
}

func findAgyTranscriptDir(convID string) string {
	convID = strings.TrimSpace(convID)
	if convID == "" || strings.ContainsAny(convID, `/\`) || convID == "." || convID == ".." {
		return ""
	}
	for _, root := range agyBrainRoots() {
		cand := filepath.Join(root, convID, ".system_generated", "logs")
		if st, err := os.Stat(filepath.Join(cand, "transcript.jsonl")); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// maxAgyTranscriptStep returns the highest step_index currently present in
// convID's transcript.jsonl (or -1 if no transcript exists yet).
func maxAgyTranscriptStep(convID string) int {
	logDir := findAgyTranscriptDir(convID)
	if logDir == "" {
		return -1
	}
	maxStep, _, ok := scanAgyTranscriptIncremental(filepath.Join(logDir, "transcript.jsonl"))
	if !ok {
		return -1
	}
	return maxStep
}

// readAgyThinkingSince collects all non-empty thinking prose written to
// transcript.jsonl (falling back to transcript_full.jsonl for truncated fields)
// strictly after afterStep.
func readAgyThinkingSince(convID string, afterStep int) []string {
	logDir := findAgyTranscriptDir(convID)
	if logDir == "" {
		return nil
	}
	compactPath := filepath.Join(logDir, "transcript.jsonl")
	fullPath := filepath.Join(logDir, "transcript_full.jsonl")
	_, offsets, ok := scanAgyTranscriptIncremental(compactPath)
	if !ok || len(offsets) == 0 {
		return nil
	}
	var steps []int
	for step := range offsets {
		if step > afterStep {
			steps = append(steps, step)
		}
	}
	if len(steps) == 0 {
		return nil
	}
	slices.Sort(steps)

	f, err := os.Open(compactPath)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []string
	for _, step := range steps {
		entry, okRead := readAgyTranscriptEntryAt(f, offsets[step])
		if !okRead || entry.StepIndex != step {
			// Fallback to full scan on rewrite.
			invalidateAgyTranscriptIndex(compactPath)
			entry, okRead = findAgyTranscriptStep(compactPath, step)
			if !okRead {
				continue
			}
		}
		if th := resolveAgyThinking(entry, fullPath, entry.StepIndex); th != "" {
			out = append(out, th)
		}
	}
	return out
}
