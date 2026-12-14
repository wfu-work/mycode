package agent

import (
	"encoding/json"
	"strconv"
	"strings"
)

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
