package mycodeui

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
)

type cmdCategory int

const (
	cmdCatVisual cmdCategory = iota
	cmdCatBuild
	cmdCatTest
	cmdCatGitWrite
	cmdCatNetwork
	cmdCatModify
	cmdCatGitRead
	cmdCatInspect
)

// formatToolElapsed formats a locally measured command runtime into a concise
// duration token (1s minimum for completed live commands).
func formatToolElapsed(d time.Duration) string {
	if d < 0 {
		return ""
	}
	sec := int(math.Round(d.Seconds()))
	if sec < 1 {
		sec = 1
	}
	if sec >= 60 {
		return fmt.Sprintf("%dm %ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%ds", sec)
}

func isDurationMeta(meta string) bool {
	s := strings.TrimSpace(meta)
	if s == "" {
		return false
	}
	switch strings.ToLower(s) {
	case "running", "done", "stopped", "denied", "failed", "ok":
		return false
	}
	_, ok := parseWorkDuration(s)
	return ok
}

func commandDurationText(item *ToolCallItem) string {
	if item == nil {
		return ""
	}
	if isDurationMeta(item.Meta) {
		return strings.TrimSpace(item.Meta)
	}
	return ""
}

// slowCommandDurationText returns the command's duration string when it took at
// least 2 seconds, so multi-command rails highlight slower commands ("已在 10s 内运行 ...")
// without cluttering fast sub-second commands.
func slowCommandDurationText(item *ToolCallItem) string {
	durStr := commandDurationText(item)
	if durStr == "" {
		return ""
	}
	d, ok := parseWorkDuration(durStr)
	if !ok || d < 2*time.Second {
		return ""
	}
	return durStr
}

// singleDirectCommand returns the sole command item when a group contains only
// one top-level command (no reasoning siblings or legacy reasoning) so clicking
// the group header discloses the Shell detail card directly with no extra layer.
func singleDirectCommand(items []*ToolCallItem, hasLegacyReasoning bool) *ToolCallItem {
	if hasLegacyReasoning || len(items) != 1 {
		return nil
	}
	it := items[0]
	if it == nil || it.ParentID != "" || !isCommandTool(it) {
		return nil
	}
	return it
}

// toolGroupState derives a lightweight tint state purely from the items and
// pending approvals in a group, without scraping prose or adding extra headers.
func (a *App) toolGroupState(m *Message, g ToolCallGroup) string {
	if m != nil {
		for _, ap := range m.Approvals {
			if ap == nil || ap.State != ApprovalPending {
				continue
			}
			if (ap.ToolID == "" && m.Tools != nil && len(m.Tools.Items) > 0 && slices.Contains(g.Items, m.Tools.Items[len(m.Tools.Items)-1])) ||
				slices.ContainsFunc(g.Items, func(it *ToolCallItem) bool { return ap.ToolID != "" && it.ID == ap.ToolID }) {
				return "waiting"
			}
		}
	}
	var running, failed, denied, stopped, retrying bool
	for _, it := range g.Items {
		if it == nil || it.Kind == "reasoning" {
			continue
		}
		if it.Kind == "status" {
			if it.Retry && it.Running {
				retrying = true
			}
			continue
		}
		switch {
		case it.Running:
			running = true
		case it.Approval == "denied" || it.Meta == "denied":
			denied = true
		case it.Meta == "stopped":
			stopped = true
		case it.Failed || (it.ExitCode != nil && *it.ExitCode != 0):
			failed = true
		}
	}
	switch {
	case running:
		return "running"
	case retrying:
		return "retrying"
	case denied:
		return "denied"
	case failed:
		return "failed"
	case stopped:
		return "stopped"
	default:
		return "done"
	}
}

func isVisualizationText(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	if lower == "" {
		return false
	}
	for _, kw := range []string{
		"visualize", "visualization", "show_widget", "htmlpreview", "html_preview",
		"render_html", "graphviz", "mermaid", "plotly", "matplotlib", "echarts",
		"chart.js", "d3.js", "screencapture", "screenshot",
		"可视化", "图表渲染", "更新可视化", "渲染预览",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func isVisualizationPath(target string) bool {
	clean := strings.TrimSpace(target)
	if clean == "" {
		return false
	}
	if isVisualizationText(clean) {
		return true
	}
	// Strip optional line/range suffix before checking extension.
	if idx := strings.IndexAny(clean, ":# "); idx > 0 {
		clean = clean[:idx]
	}
	ext := strings.ToLower(filepath.Ext(clean))
	switch ext {
	case ".mmd", ".mermaid", ".dot":
		return true
	case ".html", ".htm":
		lower := strings.ToLower(clean)
		return strings.Contains(lower, "preview") || strings.Contains(lower, "visual") ||
			strings.Contains(lower, "chart") || strings.Contains(lower, "diagram") ||
			strings.Contains(lower, "dashboard") || strings.Contains(lower, "report") ||
			strings.Contains(lower, "预览") || strings.Contains(lower, "可视化")
	}
	return false
}

// isVisualizationTool reports whether a non-command tool updates or renders
// visualization/preview content (matching the Screenshot 3 visual activity UX).
func isVisualizationTool(it *ToolCallItem) bool {
	if it == nil || it.Kind == "reasoning" || it.Kind == "status" || isCommandTool(it) {
		return false
	}
	sem := resolveToolSemantic(it)
	switch sem.Action {
	case agent.ToolActionEdit, agent.ToolActionWrite:
		return isVisualizationPath(sem.Target) || isVisualizationText(sem.Summary) || isVisualizationText(it.Label)
	case agent.ToolActionMCP:
		if op, _ := agent.GitHubTool(sem.Target); op != "" {
			return false
		}
		return isVisualizationText(sem.Target) || isVisualizationText(sem.Summary) || isVisualizationText(it.Label)
	case agent.ToolActionTool:
		return isVisualizationText(sem.Target) || isVisualizationText(sem.Summary) || isVisualizationText(it.Label)
	}
	return false
}

func splitShellSegments(raw string) []string {
	var segs []string
	var cur strings.Builder
	var quote byte
	escaped := false
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			segs = append(segs, s)
		}
		cur.Reset()
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && quote != '\'' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			cur.WriteByte(ch)
		case ';', '\n':
			flush()
		case '&':
			if i+1 < len(raw) && raw[i+1] == '&' {
				flush()
				i++
			} else {
				cur.WriteByte(ch)
			}
		case '|':
			flush()
			if i+1 < len(raw) && raw[i+1] == '|' {
				i++
			}
		default:
			cur.WriteByte(ch)
		}
	}
	flush()
	return segs
}

func isEnvAssignment(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := tok[i]
		if !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (i > 0 && c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func commandBaseName(tok string) string {
	tok = strings.Trim(tok, `"'`)
	if tok == "" {
		return ""
	}
	return strings.ToLower(filepath.Base(tok))
}

func classifyCommandString(rawCmd, summary, label string) uint32 {
	var mask uint32
	set := func(c cmdCategory) { mask |= 1 << uint(c) }

	if isVisualizationText(summary) || isVisualizationText(label) {
		set(cmdCatVisual)
	}

	unwrapped := strings.TrimSpace(agent.UnwrapShellCommand(rawCmd))
	if unwrapped == "" {
		return mask
	}

	for _, seg := range splitShellSegments(unwrapped) {
		fields := strings.Fields(seg)
		// Strip leading env vars and wrapper commands.
		for len(fields) > 0 {
			tok := fields[0]
			if isEnvAssignment(tok) {
				fields = fields[1:]
				continue
			}
			base := commandBaseName(tok)
			if base == "sudo" || base == "env" || base == "time" || base == "command" || base == "nohup" {
				fields = fields[1:]
				continue
			}
			break
		}
		if len(fields) == 0 {
			continue
		}
		cmd := commandBaseName(fields[0])
		// Ignore pure shell setup/navigation boilerplate.
		if cmd == "export" || cmd == "unset" || cmd == "cd" || cmd == "set" || cmd == "true" || cmd == "false" || cmd == "source" || cmd == "." || cmd == "sleep" {
			continue
		}
		sub := ""
		if len(fields) > 1 {
			sub = strings.ToLower(strings.Trim(fields[1], `"'`))
		}
		sub2 := ""
		if len(fields) > 2 {
			sub2 = strings.ToLower(strings.Trim(fields[2], `"'`))
		}
		segLower := strings.ToLower(seg)

		isSearchCmd := cmd == "rg" || cmd == "grep" || cmd == "egrep" || cmd == "fgrep" || cmd == "ag" || cmd == "ack"
		if !isSearchCmd && isVisualizationText(segLower) {
			set(cmdCatVisual)
			continue
		}

		switch cmd {
		case "git":
			switch sub {
			case "status", "diff", "log", "branch", "remote", "show", "rev-parse", "fetch", "ls-files", "blame", "shortlog", "describe", "config":
				set(cmdCatGitRead)
			default:
				if sub != "" {
					set(cmdCatGitWrite)
				} else {
					set(cmdCatGitRead)
				}
			}
		case "gh":
			switch sub {
			case "pr", "issue", "run", "release":
				if sub2 == "view" || sub2 == "list" || sub2 == "status" || sub2 == "checks" || sub2 == "diff" {
					set(cmdCatGitRead)
				} else {
					set(cmdCatGitWrite)
				}
			default:
				set(cmdCatGitRead)
			}
		case "go":
			switch sub {
			case "test", "vet":
				set(cmdCatTest)
			case "build", "install", "mod", "get", "generate":
				set(cmdCatBuild)
			case "list", "env", "version", "doc":
				set(cmdCatInspect)
			}
		case "make", "just", "cmake", "ninja":
			switch {
			case strings.Contains(sub, "test") || strings.Contains(sub, "vet") || strings.Contains(sub, "lint") || strings.Contains(sub, "check"):
				set(cmdCatTest)
			case strings.Contains(sub, "build") || strings.Contains(sub, "install") || strings.Contains(sub, "package") || strings.Contains(sub, "release") || strings.Contains(sub, "bundle") || strings.Contains(sub, "apk") || strings.Contains(sub, "dist") || sub == "":
				set(cmdCatBuild)
			}
		case "npm", "pnpm", "yarn", "bun":
			script := sub
			if sub == "run" && sub2 != "" {
				script = sub2
			}
			switch {
			case script == "test" || strings.Contains(script, "test") || strings.Contains(script, "lint") || strings.Contains(script, "check") || strings.Contains(script, "typecheck"):
				set(cmdCatTest)
			case script == "build" || script == "install" || script == "ci" || script == "add" || strings.Contains(script, "build") || strings.Contains(script, "bundle"):
				set(cmdCatBuild)
			}
		case "cargo":
			switch sub {
			case "test", "check", "clippy":
				set(cmdCatTest)
			case "build", "install", "run":
				set(cmdCatBuild)
			}
		case "gradle", "gradlew", "mvn", "mvnw":
			switch {
			case strings.Contains(segLower, "test") || strings.Contains(segLower, "lint") || strings.Contains(segLower, "check"):
				set(cmdCatTest)
			default:
				set(cmdCatBuild)
			}
		case "xcodebuild", "swift", "flutter", "dotnet", "docker", "pod", "brew", "pip", "pip3", "uv", "adb", "xcrun":
			switch {
			case sub == "test" || strings.Contains(segLower, " test"):
				set(cmdCatTest)
			case cmd == "docker" && (sub == "ps" || sub == "logs" || sub == "inspect"):
				set(cmdCatNetwork)
			case cmd == "adb" && (sub == "devices" || sub == "logcat"):
				set(cmdCatInspect)
			case cmd == "docker" || sub == "build" || sub == "install" || sub == "archive" || sub == "run" || strings.Contains(sub, "build") || strings.Contains(sub, "install"):
				set(cmdCatBuild)
			}
		case "pytest", "jest", "vitest", "mocha", "rspec", "phpunit", "golangci-lint", "eslint", "ruff", "flake8", "mypy", "tsc", "prettier", "biome", "shellcheck":
			set(cmdCatTest)
		case "curl", "wget", "http", "ssh", "scp", "rsync", "sftp", "kubectl", "helm", "systemctl", "launchctl", "ping", "dig", "nc":
			set(cmdCatNetwork)
		case "rg", "grep", "egrep", "fgrep", "ag", "ack", "fd", "find", "ls", "ll", "tree", "cat", "head", "tail", "less", "awk", "wc", "stat", "file", "du", "df", "pwd", "which", "where", "ps", "pgrep", "printenv", "uname", "date", "jq", "yq", "readlink", "realpath", "diff", "cmp", "shasum", "md5":
			set(cmdCatInspect)
		case "sed", "perl":
			if strings.Contains(segLower, " -i") {
				set(cmdCatModify)
			} else {
				set(cmdCatInspect)
			}
		case "cp", "mv", "rm", "mkdir", "touch", "chmod", "chown", "ln", "patch", "tar", "zip", "unzip", "tee":
			set(cmdCatModify)
		}
	}
	return mask
}

// pickCommandCategories chooses up to 2 concise, high-signal command intent
// categories from a bitmask, falling back to cmdCatInspect only when no higher-
// signal intent was found.
func pickCommandCategories(mask uint32) []cmdCategory {
	highSignal := []cmdCategory{
		cmdCatVisual,
		cmdCatBuild,
		cmdCatTest,
		cmdCatGitWrite,
		cmdCatNetwork,
		cmdCatModify,
		cmdCatGitRead,
	}
	var picked []cmdCategory
	for _, cat := range highSignal {
		if mask&(1<<uint(cat)) != 0 {
			// When gitWrite is present, omit redundant gitRead.
			if cat == cmdCatGitRead && mask&(1<<uint(cmdCatGitWrite)) != 0 {
				continue
			}
			// When visual is present, omit low-level file-modify noise.
			if cat == cmdCatModify && mask&(1<<uint(cmdCatVisual)) != 0 {
				continue
			}
			picked = append(picked, cat)
			if len(picked) == 2 {
				return picked
			}
		}
	}
	if len(picked) == 0 && mask&(1<<uint(cmdCatInspect)) != 0 {
		picked = append(picked, cmdCatInspect)
	}
	return picked
}

func cmdCategoryPhraseKey(cat cmdCategory) string {
	switch cat {
	case cmdCatVisual:
		return "chat.cmdCatPhrase.visual"
	case cmdCatBuild:
		return "chat.cmdCatPhrase.build"
	case cmdCatTest:
		return "chat.cmdCatPhrase.test"
	case cmdCatGitWrite:
		return "chat.cmdCatPhrase.gitWrite"
	case cmdCatGitRead:
		return "chat.cmdCatPhrase.gitRead"
	case cmdCatNetwork:
		return "chat.cmdCatPhrase.network"
	case cmdCatModify:
		return "chat.cmdCatPhrase.modify"
	case cmdCatInspect:
		return "chat.cmdCatPhrase.inspect"
	default:
		return ""
	}
}

func cmdCategoryShortKey(cat cmdCategory) string {
	switch cat {
	case cmdCatVisual:
		return "chat.cmdCatShort.visual"
	case cmdCatBuild:
		return "chat.cmdCatShort.build"
	case cmdCatTest:
		return "chat.cmdCatShort.test"
	case cmdCatGitWrite:
		return "chat.cmdCatShort.gitWrite"
	case cmdCatGitRead:
		return "chat.cmdCatShort.gitRead"
	case cmdCatNetwork:
		return "chat.cmdCatShort.network"
	case cmdCatModify:
		return "chat.cmdCatShort.modify"
	case cmdCatInspect:
		return "chat.cmdCatShort.inspect"
	default:
		return ""
	}
}

func (a *App) formatClassifiedCommands(cmdCount int, cats []cmdCategory) string {
	if cmdCount <= 0 {
		return ""
	}
	if len(cats) == 1 {
		key := "chat.cmdGroupWithCat"
		if cmdCount == 1 {
			key = "chat.cmdGroupWithCatOne"
		}
		return a.tf(key, map[string]any{
			"category": a.t(cmdCategoryPhraseKey(cats[0])),
			"count":    cmdCount,
		})
	}
	if len(cats) >= 2 {
		joined := a.tf("chat.cmdCatJoin", map[string]any{
			"first":  a.t(cmdCategoryShortKey(cats[0])),
			"second": a.t(cmdCategoryShortKey(cats[1])),
		})
		key := "chat.cmdGroupWithMultiCat"
		if cmdCount == 1 {
			key = "chat.cmdGroupWithMultiCatOne"
		}
		return a.tf(key, map[string]any{
			"categories": joined,
			"count":      cmdCount,
		})
	}
	if cmdCount == 1 {
		return a.t("chat.summaryRanCmdOne")
	}
	return a.tf("chat.summaryRanCmds", map[string]any{"count": cmdCount})
}

func (a *App) singleCommandGroupLabel(cmd *ToolCallItem) string {
	if cmd == nil {
		return a.t("chat.summaryRanCmdOne")
	}
	if cmd.Running {
		return a.t("chat.cmdRunning")
	}
	if cmd.Approval == "denied" || cmd.Meta == "denied" {
		return a.t("chat.cmdDenied")
	}
	if cmd.Meta == "stopped" {
		return a.t("chat.cmdStopped")
	}
	if cmd.Failed || (cmd.ExitCode != nil && *cmd.ExitCode != 0) {
		if cmd.ExitCode != nil && *cmd.ExitCode != 0 {
			return a.tf("chat.cmdFailedExit", map[string]any{"code": *cmd.ExitCode})
		}
		return a.t("chat.cmdFailed")
	}
	if dur := commandDurationText(cmd); dur != "" {
		return a.tf("chat.cmdFinishedIn", map[string]any{"duration": dur})
	}
	return a.t("chat.summaryRanCmdOne")
}
