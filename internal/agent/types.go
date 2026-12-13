// Package agent provides pure-Go streaming runners for local CLI coding agents
// (Claude Code, OpenAI Codex, and Antigravity), CLI binary detection, and a
// loopback HTTP hook server for Orca-style permission and completion events.
package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Provider identifies a supported local CLI coding agent.
type Provider string

const (
	ProviderClaude      Provider = "claude"
	ProviderCodex       Provider = "codex"
	ProviderAntigravity Provider = "antigravity"
	ProviderOpenCode    Provider = "opencode"
	ProviderHermes      Provider = "hermes"
	ProviderZCode       Provider = "zcode"
	ProviderPi          Provider = "pi"
	ProviderGrok        Provider = "grok"
	ProviderMiMoCode    Provider = "mimocode"
	ProviderKimi        Provider = "kimi"
	ProviderDSH         Provider = "dsh"
	ProviderDroid       Provider = "droid"
	ProviderOhMyPi      Provider = "ohmypi"
	ProviderCodeBuddy   Provider = "codebuddy"
	ProviderCursor      Provider = "cursor"
	ProviderCopilot     Provider = "copilot"
	ProviderQwen        Provider = "qwen"
	ProviderKiro        Provider = "kiro"
	ProviderCline       Provider = "cline"
)

// EventKind classifies a normalized streaming event emitted by an agent turn.
type EventKind int

const (
	EventSession EventKind = iota
	EventThinking
	EventText
	EventToolStart
	EventToolUpdate
	EventToolEnd
	EventPlan
	EventQuestions
	EventUsage
	EventStatus
	EventApproval
	EventLog
	EventDone
	EventError
	EventTurnCompleted   // Provider reported success while subprocess cleanup may still be pending.
	EventCommands        // Current slash command list for an agent session, including an empty replacement.
	EventSessionInfo     // Session metadata updates (e.g. auto-generated title from ACP / Codex app-server).
	EventSuggestions     // Predicted next user prompts (e.g. Claude prompt_suggestion).
	EventToolDiscard     // Discard a proposed tool call that never executed.
	EventSessionConfig   // Current session settings reported by the CLI.
	EventBackgroundTasks // Replacement snapshot scoped to a live provider run.
	EventGoal            // Session goal changed or cleared.
	EventGoalFallback    // Text holds a goal command not sent to the model.
)

// SlashCommand describes a slash command available through a CLI agent.
type SlashCommand struct {
	Name        string
	Description string
	InputHint   string
}

// TurnOutcome describes a turn that ended without completing normally.
type TurnOutcome string

const (
	TurnFailed      TurnOutcome = "failed"
	TurnCancelled   TurnOutcome = "cancelled"
	TurnInterrupted TurnOutcome = "interrupted"
)

// PlanStep is one step in an agent's live task / plan checklist.
type PlanStep struct {
	Title  string
	Status string // "pending", "in_progress", "done", "failed", "skipped"
}

// UsageStats reports token accounting and optional USD cost for a turn.
type UsageStats struct {
	InputTokens    int
	OutputTokens   int
	CachedTokens   int
	ThinkingTokens int
	TotalTokens    int
	ContextUsed    int
	ContextWindow  int
	CostUSD        float64
}

type ContextWindowChoice struct {
	Value string
	Label string
}

type ContextWindowConfig struct {
	Current string
	Choices []ContextWindowChoice
}

// ServiceTier keeps provider-specific wire IDs separate from display names.
type ServiceTier struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type SessionConfig struct {
	ServiceTiers  []ServiceTier
	CurrentTier   string
	Mode          PermissionMode
	ContextWindow *ContextWindowConfig
}

// ApprovalParam is one key-value pair rendered inside an inline ApprovalCard.
type ApprovalParam struct {
	Key   string
	Value string
}

// ApprovalDecision represents the user's choice on an interactive tool
// permission prompt emitted by a bidirectional runner (such as Antigravity ACP).
type ApprovalDecision int

const (
	ApprovalAllowOnce ApprovalDecision = iota
	ApprovalAllowAlways
	ApprovalDeny
)

// Event is a normalized streaming message delivered from an agent runner or hook.
type Event struct {
	Kind             EventKind
	Goal             *Goal            `json:",omitempty"`
	Tasks            []BackgroundTask `json:",omitempty"`
	SessionID        string
	Text             string
	TextID           string `json:",omitempty"` // Opaque provider message ID shared by its text deltas.
	BlockID          string // Ordered content position for streamed text, reasoning, or a tool preview.
	ReplaceBlock     bool
	StatusKey        string
	StatusArgs       map[string]any
	ToolID           string
	ToolParentID     string
	ToolKind         string     // "file", "edit", "delete", "search", "find", "command", "web", "subagent", "plan", "mcp", "status"
	ToolAction       ToolAction // Canonical semantic action ("read", "edit", "write", "search", "command", etc.)
	ToolTarget       string     // Primary subject (path, pattern · scope, unwrapped command, URL, role, etc.)
	ToolSummary      string     // Optional human-readable intent (e.g. Bash description / run_command toolSummary)
	ToolLabel        string
	ToolHookName     string // Hook name used to group adjacent invocations in the work log.
	ToolMeta         string // Optional duration or status label, e.g. "0.3s"
	ToolDetail       string
	ToolFullOutput   string   `json:",omitempty"`
	ToolImages       []string // Local paths to a snapshot of the tool's image results.
	ToolCommand      string   // Command input from an execution tool, separate from its output.
	ToolExitCode     *int
	ToolError        bool
	PlanSteps        []PlanStep
	QuestionID       string
	AsyncQuestionID  string // Non-blocking message item, answered with a follow-up instead of an RPC response.
	Questions        []QuestionItem
	QuestionRequest  QuestionResponder
	Usage            *UsageStats
	ApprovalID       string
	ApprovalHeadline string
	ApprovalRisk     string // "high", "medium", "low"
	ApprovalNote     string
	ApprovalParams   []ApprovalParam
	ApprovalOptions  []ApprovalDecision // nil means the caller provides the default controls
	Commands         []SlashCommand
	SessionTitle     string
	SessionConfig    *SessionConfig
	Suggestions      []string
	Err              string
	Outcome          TurnOutcome
}

// TitleForSession ignores metadata from other sessions multiplexed on this stream.
// Some CLIs (including Pi) omit the ID on their own title updates.
func (e Event) TitleForSession(sessionID string) string {
	if e.SessionID != "" && sessionID != "" && e.SessionID != sessionID {
		return ""
	}
	return truncateLine(strings.Join(strings.Fields(e.SessionTitle), " "), 48)
}

// A CLI can announce names before the RPC that identifies the primary session
// returns. Keep only the last name per ID until setup succeeds, including on forks.
type sessionTitles struct {
	mu      sync.Mutex
	id      string
	pending map[string]string
}

func (t *sessionTitles) update(id, title string, emit func(Event)) {
	title = strings.TrimSpace(title)
	if id == "" || title == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.id == "" {
		if t.pending == nil {
			t.pending = make(map[string]string)
		}
		t.pending[id] = title
	} else if id == t.id {
		emit(Event{Kind: EventSessionInfo, SessionID: id, SessionTitle: title})
	}
}

func (t *sessionTitles) bind(id, initial string, emit func(Event)) {
	// Serialize the setup snapshot with live notifications from the stdout reader.
	t.mu.Lock()
	defer t.mu.Unlock()
	t.id = id
	title := firstNonEmpty(t.pending[id], initial)
	t.pending = nil
	if title != "" {
		emit(Event{Kind: EventSessionInfo, SessionID: id, SessionTitle: title})
	}
}

// RunRequest describes one prompt turn to execute inside a worktree.
type RunRequest struct {
	SessionGoal  *Goal `json:",omitempty"` // Last snapshot for this session, never prompt text.
	MonitorTasks bool  // Desktop can keep the provider attached and stop individual tasks.
	Provider     Provider
	WorktreePath string
	Prompt       string
	Images       []string
	Files        []string // Non-image local file attachments (e.g. ACP resource_link)
	SessionID    string
	ForkSession  bool // Fork SessionID into a new session when supported
	Model        string
	ServiceTier  string // Empty leaves speed to the CLI.
	Effort       string // "", "low", "medium", "high", "xhigh", "max"
	Mode         PermissionMode
	AddDirs      []string // Additional workspace directories the agent may access
	WebSearch    bool     // Enable native live web search where opt-in (e.g. Codex --search)
	HookURL      string
	ThreadID     string
	MCPServers   []map[string]any
	AuthMode     string // Optional host auth mode override (e.g. ZCODE_APP_SERVER_AUTH_MODE="host")

	Environment []string `json:"-"` // Optional inherited environment supplied by the desktop over its private socket.

	// Optional history is materialized only on the host running the CLI.
	HandoffSnapshot string `json:"handoff_snapshot,omitempty"`

	SessionCacheGeneration string `json:"session_cache_generation,omitempty"` // A new generation reloads the same provider session in a fresh process.

	ContextWindow string // Explicit CodeBuddy context-window option, when advertised.

	wsl *wslRun
}

// RunHandle controls an active background agent process.
type RunHandle struct {
	cancel           func()
	done             chan struct{}
	resolveApproval  func(approvalID string, decision ApprovalDecision) bool
	resolveUserInput func(questionID string, answer string) bool
	steer            func(prompt string, images []string) bool
	canSteer         func() bool
	stopTask         func(string) bool
}

// NewRunHandle constructs a RunHandle with custom cancellation and completion
// signaling (for example, wrapping pre-launch setup before Runner.Start returns).
func NewRunHandle(cancel func(), done chan struct{}) *RunHandle {
	return &RunHandle{
		cancel: cancel,
		done:   done,
	}
}

// NewInteractiveRunHandle constructs a RunHandle that also supports answering
// interactive tool permission prompts (e.g. Antigravity ACP session/request_permission).
func NewInteractiveRunHandle(cancel func(), done chan struct{}, resolveApproval func(approvalID string, decision ApprovalDecision) bool) *RunHandle {
	return &RunHandle{
		cancel:          cancel,
		done:            done,
		resolveApproval: resolveApproval,
	}
}

// ResolveApproval delivers the user's permission decision for approvalID to the
// active runner. Returns true if approvalID matched an open waiting prompt.
func (h *RunHandle) ResolveApproval(approvalID string, decision ApprovalDecision) bool {
	if h == nil || h.resolveApproval == nil || approvalID == "" {
		return false
	}
	return h.resolveApproval(approvalID, decision)
}

// WithUserInputResolver attaches a callback for answering interactive user-input
// reverse RPC prompts (such as ZCode's `interaction/requestUserInput`).
func (h *RunHandle) WithUserInputResolver(fn func(questionID string, answer string) bool) *RunHandle {
	if h != nil {
		h.resolveUserInput = fn
	}
	return h
}

// ResolveUserInput delivers the user's submitted questionnaire answer to the
// active runner. Returns true if questionID matched an open waiting prompt.
func (h *RunHandle) ResolveUserInput(questionID string, answer string) bool {
	if h == nil || h.resolveUserInput == nil || questionID == "" {
		return false
	}
	return h.resolveUserInput(questionID, answer)
}

// WithSteer attaches a callback for injecting mid-flight steering prompts into
// an active persistent runner (such as ZCode's `session/steer`).
func (h *RunHandle) WithSteer(fn func(prompt string, images []string) bool) *RunHandle {
	if h != nil {
		h.steer = fn
	}
	return h
}

// WithSteerCheck attaches a dynamic predicate used by wrapper handles to report
// whether the underlying runner currently supports live mid-flight steering.
func (h *RunHandle) WithSteerCheck(fn func() bool) *RunHandle {
	if h != nil {
		h.canSteer = fn
	}
	return h
}

// CanSteer reports whether this RunHandle supports live mid-flight steering.
func (h *RunHandle) CanSteer() bool {
	if h == nil || h.steer == nil {
		return false
	}
	if h.canSteer != nil {
		return h.canSteer()
	}
	return true
}

// Steer injects a follow-up steering prompt directly into the active turn when
// the runner supports mid-flight steering. Returns false if unsupported or idle.
func (h *RunHandle) Steer(prompt string, images []string) bool {
	if h == nil || h.steer == nil {
		return false
	}
	return h.steer(prompt, images)
}

// WithTaskStop binds a provider-specific stop operation for this run.
func (h *RunHandle) WithTaskStop(fn func(string) bool) *RunHandle {
	if h != nil {
		h.stopTask = fn
	}
	return h
}

// StopTask requests termination of one confirmed background task.
func (h *RunHandle) StopTask(id string) bool {
	return id != "" && h != nil && h.stopTask != nil && h.stopTask(id)
}

// Cancel terminates the running agent process group immediately.
func (h *RunHandle) Cancel() {
	if h != nil && h.cancel != nil {
		h.cancel()
	}
}

// Done closes when the agent turn has finished and all events have been emitted.
func (h *RunHandle) Done() <-chan struct{} {
	if h == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return h.done
}

// Runner starts a streaming agent turn in the background.
type Runner interface {
	Start(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error)
}

// CLIStatus reports whether a local CLI binary is available.
type CLIStatus struct {
	Provider  Provider
	Binary    string
	Installed bool
	Path      string
	wsl       *wslCLI
}

// InWSL reports whether the CLI runs inside a Windows Subsystem for Linux distribution.
func (s CLIStatus) InWSL() bool { return s.wsl != nil }

// BinaryName returns the executable name for a provider.
func BinaryName(p Provider) string {
	if prov, ok := DefaultRegistry().Get(p); ok && isExternalProvider(prov) {
		if bin := strings.TrimSpace(prov.Descriptor().Binary); bin != "" {
			return bin
		}
	}
	return builtinBinaryName(p)
}

func builtinBinaryName(p Provider) string {
	switch p {
	case ProviderCodex:
		return "codex"
	case ProviderAntigravity:
		return "agy"
	case ProviderOpenCode:
		return "opencode"
	case ProviderHermes:
		return "hermes"
	case ProviderZCode:
		return "zcode"
	case ProviderPi:
		return "pi"
	case ProviderGrok:
		return "grok"
	case ProviderMiMoCode:
		return "mimo"
	case ProviderKimi:
		return "kimi"
	case ProviderDSH:
		return "dsh"
	case ProviderDroid:
		return "droid"
	case ProviderOhMyPi:
		return "omp"
	case ProviderCodeBuddy:
		return "codebuddy"
	case ProviderCursor:
		return "cursor-agent"
	case ProviderKiro:
		return "kiro-cli"
	case ProviderCopilot, ProviderQwen, ProviderCline:
		return string(p)
	default:
		return "claude"
	}
}

// ResolveCLI looks on PATH first. On Windows it also tries explicit executable
// suffixes for customized PATHEXT and checks Codex's local installation paths.
func ResolveCLI(bin string) (string, error) {
	return resolveCLI(bin, exec.LookPath, os.Getenv("PATH"))
}

func resolveCLI(bin string, lookPath func(string) (string, error), path string) (string, error) {
	resolved, err := lookupCLI(bin, lookPath, path)
	if err != nil || bin != "cursor-agent" {
		return resolved, err
	}
	// After migration the two names can point to one Grok Build binary.
	// Only Grok's ACP command works in that case.
	grok, err := lookupCLI("grok", lookPath, path)
	if err == nil {
		cursorFile, cursorErr := os.Stat(resolved)
		grokFile, grokErr := os.Stat(grok)
		if cursorErr == nil && grokErr == nil && os.SameFile(cursorFile, grokFile) {
			return "", fmt.Errorf("cursor-agent is a Grok Build alias, use grok")
		}
	}
	return resolved, nil
}

func lookupCLI(bin string, lookPath func(string) (string, error), path string) (string, error) {
	if p, err := lookPath(bin); err == nil && p != "" {
		return p, nil
	}
	if runtime.GOOS == "windows" && filepath.Ext(bin) == "" {
		for _, ext := range []string{".exe", ".cmd", ".bat"} {
			if p, err := lookPath(bin + ext); err == nil && p != "" {
				return p, nil
			}
		}
		if bin == "codex" {
			if p := windowsCodexPath(); p != "" {
				return p, nil
			}
		}
	}
	// ZCode desktop bundles ship `zcode.cjs` (not an executable `zcode` binary)
	// inside directories hydrated onto PATH (e.g. ZCode.app/Contents/Resources/glm).
	// Only treat `zcode.cjs` as installed when `node` is also available to run it.
	if bin == "zcode" {
		if _, nodeErr := resolveCLI("node", lookPath, path); nodeErr == nil {
			for _, dir := range filepath.SplitList(path) {
				if strings.TrimSpace(dir) == "" {
					continue
				}
				cand := filepath.Join(dir, "zcode.cjs")
				if st, err := os.Stat(cand); err == nil && !st.IsDir() {
					return cand, nil
				}
			}
		}
	}
	return "", fmt.Errorf("%s CLI not found in PATH", bin)
}

// DetectCLIs checks for all supported local agent CLIs.
func DetectCLIs() map[Provider]CLIStatus {
	return detectCLIs(ResolveCLI, func() map[Provider]CLIStatus {
		return detectWSLCLIs(context.Background())
	})
}

var cliProviders = [...]Provider{
	ProviderClaude, ProviderCodex, ProviderAntigravity, ProviderOpenCode, ProviderHermes,
	ProviderZCode, ProviderPi, ProviderGrok, ProviderMiMoCode, ProviderKimi,
	ProviderDSH, ProviderDroid, ProviderOhMyPi, ProviderCodeBuddy, ProviderCursor,
	ProviderCopilot, ProviderQwen, ProviderKiro, ProviderCline,
}

func detectCLIs(resolve func(string) (string, error), probeWSL func() map[Provider]CLIStatus) map[Provider]CLIStatus {
	return DefaultRegistry().DetectCLIs(context.Background(), resolve, probeWSL)
}

// ExecRunner spawns real local CLI agent subprocesses (or delegates to plugin
// AgentProviders via ProviderRegistry) and streams normalized Events.
type ExecRunner struct {
	acpPool  *acpSessionPool
	registry *ProviderRegistry
}

// NewExecRunner creates a production Runner backed by DefaultRegistry and
// a reusable ACP persistent-session pool.
func NewExecRunner() *ExecRunner {
	return NewExecRunnerWithRegistry(DefaultRegistry())
}

// NewExecRunnerWithRegistry creates a Runner bound to a specific ProviderRegistry.
func NewExecRunnerWithRegistry(reg *ProviderRegistry) *ExecRunner {
	if reg == nil {
		reg = DefaultRegistry()
	}
	return &ExecRunner{
		acpPool:  newACPSessionPool(),
		registry: reg,
	}
}

// Registry returns the ProviderRegistry used by this ExecRunner.
func (r *ExecRunner) Registry() *ProviderRegistry {
	if r != nil && r.registry != nil {
		return r.registry
	}
	return DefaultRegistry()
}

// Close shuts down any idle persistent ACP worker processes held by ExecRunner.
func (r *ExecRunner) Close() {
	if r != nil && r.acpPool != nil {
		r.acpPool.CloseAll()
	}
}

// CloseThread terminates any cached persistent worker bound to threadID.
func (r *ExecRunner) CloseThread(threadID string) {
	if r != nil && r.acpPool != nil {
		r.acpPool.CloseThread(threadID)
	}
	for _, p := range r.Registry().List() {
		if tc, ok := p.(threadCloser); ok {
			tc.CloseThread(threadID)
		}
	}
}

// Start launches the provider in req.WorktreePath via ProviderRegistry and
// streams events until completion or cancellation.
func (r *ExecRunner) Start(ctx context.Context, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	prov, ok := r.Registry().Get(req.Provider)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotInstalled, req.Provider)
	}

	// Non-builtin external sidecar providers may manage their own binary/API directly
	// without requiring a local binary on PATH (they still receive detected CLIStatus if found).
	desc := prov.Descriptor()
	var cli CLIStatus
	if desc.Binary != "" {
		binPath, err := req.resolveCLI(desc.Binary)
		if err == nil {
			cli = CLIStatus{Provider: req.Provider, Binary: desc.Binary, Installed: true, Path: binPath}
		} else if status, wslOK := detectWSLCLIs(ctx)[req.Provider]; wslOK {
			cli = status
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else if _, needsLocalCLI := prov.(pooledStarter); needsLocalCLI {
			return nil, err
		}
	}
	return r.startCLIWithProvider(ctx, prov, cli, req, onEvent)
}

func (r *ExecRunner) startCLI(ctx context.Context, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	prov, ok := r.Registry().Get(req.Provider)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrProviderNotInstalled, req.Provider)
	}
	return r.startCLIWithProvider(ctx, prov, cli, req, onEvent)
}

func (r *ExecRunner) startCLIWithProvider(ctx context.Context, prov AgentProvider, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	run := func() (*RunHandle, error) {
		if cli.InWSL() {
			var err error
			req, err = cli.wsl.linuxRequest(ctx, req)
			if err != nil {
				return nil, err
			}
		}
		var pool *acpSessionPool
		if r != nil {
			pool = r.acpPool
		}
		if ps, ok := prov.(pooledStarter); ok {
			return ps.startWithPool(ctx, pool, cli, req, onEvent)
		}
		return prov.Start(ctx, cli, req, onEvent)
	}
	if req.HandoffSnapshot != "" {
		cleanup, err := req.attachHandoffSnapshot()
		if err != nil {
			return nil, err
		}
		handle, err := run()
		if err != nil || handle == nil {
			cleanup()
		} else {
			go func() { <-handle.Done(); cleanup() }()
		}
		return handle, err
	}
	return run()
}

func builtinStartProvider(ctx context.Context, pool *acpSessionPool, cli CLIStatus, req RunRequest, onEvent func(Event)) (*RunHandle, error) {
	binPath := cli.Path

	if supportsACPCLISessions(req.Provider) {
		return startACPWithPool(ctx, pool, binPath, acpCLIConfig(req), req, onEvent)
	}
	switch req.Provider {
	case ProviderAntigravity:
		return startAntigravityACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderOpenCode:
		return startOpenCodeACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderMiMoCode:
		return startACPWithPool(ctx, pool, binPath, miMoCodeACPConfig(req), req, onEvent)
	case ProviderHermes:
		return startHermesACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderZCode:
		return startZCodeAppServer(ctx, binPath, req, onEvent)
	case ProviderPi:
		return startPi(ctx, binPath, req, onEvent)
	case ProviderGrok:
		return startACP(ctx, binPath, grokACPConfig(req), req, onEvent)
	case ProviderKimi:
		return startKimiACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderDSH:
		return startDSHACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderDroid:
		return startDroidACPWithPool(ctx, pool, binPath, req, onEvent)
	case ProviderCodex:
		return startCodexAppServer(ctx, binPath, req, onEvent)
	default:
		return startClaudeStream(ctx, binPath, req, onEvent)
	}
}

func startSubprocess(
	ctx context.Context,
	binPath string,
	args []string,
	req RunRequest,
	stdin io.Reader,
	parseLine func(line string, emit func(Event)),
	onEvent func(Event),
) (*RunHandle, error) {
	runCtx, cancelCtx := context.WithCancel(ctx)
	cmd, err := newCLIProcess(req, binPath, args, nil)
	if err != nil {
		cancelCtx()
		return nil, err
	}
	cmd.Stdin = stdin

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

	done := make(chan struct{})
	var cancelOnce sync.Once
	killAll := func() {
		cancelOnce.Do(func() {
			cancelCtx()
			// Pi starts shell tools in separate groups and cleans them up on SIGTERM.
			if req.Provider == ProviderPi && cmd.terminate() {
				time.AfterFunc(3*time.Second, func() {
					select {
					case <-done:
					default:
						_ = cmd.kill()
					}
				})
				return
			}
			_ = cmd.kill()
		})
	}

	// Ensure parent context cancellation also terminates the entire process group.
	stopWatch := context.AfterFunc(runCtx, killAll)

	go func() {
		defer close(done)
		defer stopWatch()

		var wg sync.WaitGroup
		wg.Add(2)

		var stderrLines []string
		var stderrMu sync.Mutex

		go func() {
			defer wg.Done()
			limit := defaultAgentLineLimit
			if req.Provider == ProviderPi {
				// Pi embeds tool images in JSONL; a 15 MiB image alone takes 20 MiB in base64.
				limit = 24 * 1024 * 1024
			}
			scanLinesWithLimit(stdout, limit, func(line string) {
				if onEvent != nil {
					parseLine(line, onEvent)
				}
			}, func(err error) {
				if onEvent != nil {
					onEvent(Event{Kind: EventError, Err: err.Error(), Outcome: TurnInterrupted})
				}
			})
		}()

		go func() {
			defer wg.Done()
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
				if onEvent != nil {
					onEvent(Event{Kind: EventLog, Text: trimmed})
				}
			}, func(err error) {
				if onEvent != nil {
					onEvent(Event{Kind: EventLog, Text: err.Error()})
				}
			})
		}()

		wg.Wait()
		waitErr := cmd.Wait()

		if onEvent != nil {
			if waitErr != nil && runCtx.Err() == nil {
				msg := waitErr.Error()
				stderrMu.Lock()
				if summary := summarizeStderr(stderrLines); summary != "" {
					msg = summary
				}
				stderrMu.Unlock()
				onEvent(Event{Kind: EventError, Err: msg})
			}
			done := Event{Kind: EventDone}
			if runCtx.Err() != nil {
				done.Outcome = TurnCancelled
			} else if waitErr != nil && req.Provider == ProviderPi {
				// Pi may report both a model error in JSON and a failing exit status.
				done.Outcome = TurnFailed
			}
			onEvent(done)
		}
	}()

	return &RunHandle{
		cancel: killAll,
		done:   done,
	}, nil
}

const defaultAgentLineLimit = 4 * 1024 * 1024

func scanLines(r io.Reader, handle func(string), report func(error)) {
	scanLinesWithLimit(r, defaultAgentLineLimit, handle, report)
}

// scanLinesWithLimit discards oversized frames up to the next newline so the remaining
// stream can still be drained and the CLI can finish writing to its pipe.
func scanLinesWithLimit(r io.Reader, maxLine int, handle func(string), report func(error)) {
	reader := bufio.NewReaderSize(r, 64*1024)
	var line []byte
	skipping := false
	for {
		part, err := reader.ReadSlice('\n')
		if !skipping {
			if len(line)+len(part) > maxLine {
				skipping = true
				report(fmt.Errorf("agent output line exceeded %d bytes and was skipped", maxLine))
			} else {
				line = append(line, part...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if !skipping && len(line) > 0 {
			handle(strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r"))
		}
		line = line[:0]
		skipping = false
		if err != nil {
			if err != io.EOF {
				report(err)
			}
			return
		}
	}
}

// classifyToolKind maps tool names across Claude, Codex, Antigravity, OpenCode,
// and Hermes into MyCode's semantic UI icon kinds.
func classifyToolKind(name string) string {
	return KindForAction(classifyToolAction(name, ""), "file")
}

// normalizePlanStatus maps provider-specific checklist statuses (Claude, Codex,
// Antigravity ACP/stream) into MyCode's canonical five states.
func normalizePlanStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "done", "complete", "finished", "success":
		return "done"
	case "in_progress", "in-progress", "running", "active", "working":
		return "in_progress"
	case "failed", "error":
		return "failed"
	case "skipped", "cancelled", "canceled":
		return "skipped"
	default:
		return "pending"
	}
}

// parseUpdateStepsPlan extracts PlanSteps from Antigravity's `update_steps`
// tool parameters (`{"steps":[{"title":"...","status":"..."}]}`).
func parseUpdateStepsPlan(raw json.RawMessage) []PlanStep {
	if len(raw) == 0 {
		return nil
	}
	var payload struct {
		Steps []struct {
			Title   string `json:"title"`
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"steps"`
	}
	if json.Unmarshal(raw, &payload) != nil || len(payload.Steps) == 0 {
		return nil
	}
	out := make([]PlanStep, 0, len(payload.Steps))
	for _, s := range payload.Steps {
		title := strings.TrimSpace(firstNonEmpty(s.Title, s.Content))
		if title == "" {
			continue
		}
		out = append(out, PlanStep{
			Title:  title,
			Status: normalizePlanStatus(s.Status),
		})
	}
	return out
}

// parseTodoPlan extracts PlanSteps from `todo` / `TodoWrite` tool parameters
// (`{"todos":[{"content":"...","title":"...","status":"..."}]}`).
func parseTodoPlan(raw json.RawMessage) []PlanStep {
	if len(raw) == 0 {
		return nil
	}
	var payload struct {
		Todos []struct {
			Title   string `json:"title"`
			Content string `json:"content"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		} `json:"todos"`
	}
	if json.Unmarshal(raw, &payload) != nil || len(payload.Todos) == 0 {
		return nil
	}
	out := make([]PlanStep, 0, len(payload.Todos))
	for _, s := range payload.Todos {
		title := strings.TrimSpace(firstNonEmpty(s.Content, s.Title, s.Subject))
		if title == "" {
			continue
		}
		out = append(out, PlanStep{
			Title:  title,
			Status: normalizePlanStatus(s.Status),
		})
	}
	return out
}

// summarizeStderr extracts the most informative error line(s) from CLI stderr,
// avoiding Clap/flag-parser footers like "For more information, try '--help'."
func summarizeStderr(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	for _, l := range lines {
		low := strings.ToLower(l)
		if strings.Contains(low, "error:") || strings.Contains(low, "fatal:") {
			return l
		}
	}
	n := min(len(lines), 3)
	return strings.Join(lines[:n], " | ")
}

// WorkerPreview keeps the latest deltas and the final result within the
// display budget, even after the worker has filled the entire preview.
func WorkerPreview(text string) string {
	const limit = 6000
	if len(text) <= limit {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return "…\n" + string(runes[len(runes)-(limit-2):])
}

func truncateLine(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "…"
}

// truncateBlock preserves multi-line formatting for expanded tool outputs
// (file reads, command stdout/stderr) while capping total rune count so huge
// outputs never bloat UI layout or persisted preferences.
func truncateBlock(s string, maxRunes int) string {
	return clipBlock(normalizeBlock(s), maxRunes)
}

func normalizeBlock(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimRight(s, " \t\n")
	return strings.TrimLeft(s, "\n")
}

func clipBlock(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	// A compiler or test runner usually writes the diagnosis last.
	if maxRunes < 5 {
		return string(r[:maxRunes])
	}
	head := (maxRunes - 3) / 2
	return string(r[:head]) + "\n…\n" + string(r[len(r)-(maxRunes-3-head):])
}

// extractExitCode scans tool output text for common shell exit-code footers
// (e.g. "Command exited with code 1") so UI rows can render semantic exit pills.
func extractExitCode(text string) *int {
	for _, prefix := range []string{"Command exited with code ", "exit code ", "Exit code: "} {
		idx := strings.Index(text, prefix)
		if idx < 0 {
			continue
		}
		rest := text[idx+len(prefix):]
		var n int
		var neg bool
		if strings.HasPrefix(rest, "-") {
			neg = true
			rest = rest[1:]
		}
		digits := 0
		for _, ch := range rest {
			if ch < '0' || ch > '9' {
				break
			}
			n = n*10 + int(ch-'0')
			digits++
		}
		if digits > 0 {
			if neg {
				n = -n
			}
			return &n
		}
	}
	return nil
}
