package agent

import (
	"encoding/json"
	"slices"
	"strings"
)

func buildCodexAppServerArgs(req RunRequest) []string {
	var args []string
	if req.SessionMCP != nil && req.SessionMCP.Enabled {
		args = append(args, BuildCodexMCPArgs(*req.SessionMCP)...)
	}
	args = append(args, "app-server", "--stdio")
	return args
}

func codexTurnRequest(req RunRequest, sid string, skills map[string]codexSkill) (string, map[string]any) {
	_, approvalPolicy, reviewer := codexAppServerPolicy(req.Mode)
	turnParams := map[string]any{
		"threadId":          sid,
		"input":             buildCodexAppServerInput(req.Prompt, req.Images),
		"approvalPolicy":    approvalPolicy,
		"approvalsReviewer": reviewer,
	}
	if req.WorktreePath != "" {
		turnParams["cwd"] = req.WorktreePath
	}
	if m := strings.TrimSpace(req.Model); m != "" {
		turnParams["model"] = m
	}
	if eff := strings.TrimSpace(req.Effort); eff != "" {
		turnParams["effort"] = eff
	}

	return codexSlashTurn(req, sid, skills, turnParams)
}

func codexAppServerPolicy(mode PermissionMode) (sandbox, approvalPolicy, reviewer string) {
	switch NormalizePermissionMode(ProviderCodex, mode) {
	case ModeCodexReadOnly:
		return "read-only", "on-request", "user"
	case ModeCodexWorkspaceWrite:
		return "workspace-write", "on-request", "user"
	case ModeCodexFullAccess:
		return "danger-full-access", "on-request", "user"
	case ModeCodexBypass:
		return "danger-full-access", "never", "user"
	default: // ModeCodexApproveForMe
		return "workspace-write", "on-request", "auto_review"
	}
}

type codexRPCMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *acpRPCError    `json:"error,omitempty"`
}

type codexPendingRPC struct {
	method string
	reply  chan codexRPCMessage
}

type codexPendingApproval struct {
	method      string
	permissions json.RawMessage
	ch          chan ApprovalDecision
}

type codexPendingQuestion struct {
	questionIDs []string
	reply       *questionRequest
}

// CodexHookToolIDPrefix identifies hook rows in live and saved work logs.
const CodexHookToolIDPrefix = "codex-hook-"

type codexHookRun struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	EventName     string `json:"eventName"`
	Source        string `json:"source"`
	SourcePath    string `json:"sourcePath"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage"`
	Output        string `json:"output"`
	Entries       []struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	} `json:"entries"`
}

func (run codexHookRun) toolEvent(rowID string, completed bool) Event {
	hookName := firstNonEmpty(run.Name, "Hook")
	if name := run.EventName; name != "" {
		hookName = strings.ToUpper(name[:1]) + name[1:]
	}
	path := strings.ReplaceAll(run.SourcePath, `\`, "/")
	parts := strings.Split(path, "/")
	source := firstNonEmpty(parts[len(parts)-1], run.Source)
	if run.Source == "plugin" && len(parts) >= 2 {
		source = parts[len(parts)-2]
		if _, tail, ok := strings.Cut(path, "/plugins/cache/"); ok {
			if segments := strings.SplitN(tail, "/", 3); len(segments) == 3 {
				source = segments[1]
			}
		}
	}
	label := hookName
	if source != "" {
		label += " · " + source
	}
	details := []string{run.StatusMessage, run.SourcePath, run.ID, run.Output}
	for _, entry := range run.Entries {
		if entry.Kind != "context" {
			details = append(details, entry.Text)
		}
	}
	details = slices.DeleteFunc(details, func(s string) bool { return strings.TrimSpace(s) == "" })
	event := Event{
		Kind:         EventToolStart,
		ToolID:       rowID,
		ToolKind:     "status",
		ToolTarget:   path,
		ToolLabel:    truncateLine(label, 100),
		ToolHookName: hookName,
		ToolDetail:   truncateBlock(strings.Join(details, "\n"), 6000),
	}
	if completed {
		event.Kind = EventToolEnd
		switch strings.ToLower(run.Status) {
		case "failed", "error":
			event.ToolError = true
		case "blocked":
			event.ToolMeta = "denied"
		case "stopped":
			event.ToolMeta = "stopped"
		}
	}
	return event
}

func extractCodexThread(raw json.RawMessage) (id, name, model string) {
	var res struct {
		Thread struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"thread"`
		ThreadID   string `json:"threadId"`
		ThreadName string `json:"threadName"`
		Model      string `json:"model"`
		Name       string `json:"name"`
	}
	if json.Unmarshal(raw, &res) != nil {
		return "", "", ""
	}
	return firstNonEmpty(res.Thread.ID, res.ThreadID), strings.TrimSpace(firstNonEmpty(res.Thread.Name, res.ThreadName, res.Name)), strings.TrimSpace(res.Model)
}

func buildCodexAppServerInput(prompt string, images []string) []map[string]any {
	items := []map[string]any{
		{"type": "text", "text": prompt},
	}
	for _, img := range images {
		p := strings.TrimSpace(img)
		if p == "" {
			continue
		}
		items = append(items, map[string]any{
			"type": "localImage",
			"path": p,
		})
	}
	return items
}

func codexAsyncQuestions(raw json.RawMessage) []QuestionItem {
	var questions []struct {
		Title   string   `json:"title"`
		Options []string `json:"options"`
	}
	if json.Unmarshal(raw, &questions) != nil {
		return nil
	}
	var items []QuestionItem
	for _, q := range questions {
		item := QuestionItem{Prompt: strings.TrimSpace(q.Title)}
		if item.Prompt == "" {
			continue
		}
		for _, label := range q.Options {
			if label = strings.TrimSpace(label); label != "" {
				item.Options = append(item.Options, QuestionOption{Number: len(item.Options) + 1, Label: label})
			}
		}
		items = append(items, item)
	}
	return items
}

// Codex also sends a Markdown copy for text-only clients. Only mark the
// exact generated list as redundant so extra instructions remain visible.
func codexQuestionEcho(text string, questions []QuestionItem) string {
	var blocks []string
	for _, q := range questions {
		lines := []string{q.Prompt}
		for _, option := range q.Options {
			lines = append(lines, "- "+option.Label)
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	if strings.TrimSpace(text) == strings.Join(blocks, "\n\n") {
		return text
	}
	return ""
}

func codexQuestionAnswers(ids []string, items []QuestionItem, answers []QuestionAnswer) (map[string]any, bool) {
	out := make(map[string]any, len(ids))
	if answers == nil {
		return out, true
	}
	if len(answers) != len(items) {
		return nil, false
	}
	for i, answer := range answers {
		item := items[i]
		value := strings.TrimSpace(answer.Other)
		switch {
		case value != "" && !item.HasOther && len(answer.Selected) == 0:
		case value == "" && len(answer.Selected) == 1:
			choice := answer.Selected[0]
			if choice < 0 || choice >= len(item.Options) {
				return nil, false
			}
			// Codex matches the label from the request, including any display suffix.
			value = item.Options[choice].Value
		default:
			return nil, false
		}
		out[ids[i]] = map[string]any{"answers": []string{value}}
	}
	return out, true
}

func buildCodexUserInputAnswers(questionIDs []string, answer string) map[string]any {
	out := make(map[string]any, len(questionIDs))
	trimmed := strings.TrimSpace(answer)
	if len(questionIDs) == 1 {
		out[questionIDs[0]] = map[string]any{"answers": []string{trimmed}}
		return out
	}
	blocks := strings.Split(trimmed, "\n\n")
	for i, qid := range questionIDs {
		val := trimmed
		if i < len(blocks) {
			b := strings.TrimSpace(blocks[i])
			if nl := strings.IndexByte(b, '\n'); nl >= 0 {
				b = strings.TrimSpace(b[nl+1:])
			}
			val = b
		}
		out[qid] = map[string]any{"answers": []string{val}}
	}
	return out
}
