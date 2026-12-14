package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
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
