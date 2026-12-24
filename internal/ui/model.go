package mycodeui

import (
	"context"
	"crypto/sha256"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/core/lifecycle"
	"mycode/internal/ui/diff"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Provider identifies the underlying local CLI coding agent attached to a worktree.
type Provider string

const (
	ProviderClaude      Provider = "claude"
	ProviderCodex       Provider = "codex"
	ProviderAntigravity Provider = "antigravity"
	ProviderOpenCode    Provider = "opencode"
	ProviderHermes      Provider = "hermes"
	ProviderZCode       Provider = "zcode"
	ProviderPi          Provider = "pi"
	ProviderGrok        Provider = Provider(agent.ProviderGrok)
	ProviderMiMoCode    Provider = Provider(agent.ProviderMiMoCode)
	ProviderKimi        Provider = Provider(agent.ProviderKimi)
	ProviderDSH         Provider = Provider(agent.ProviderDSH)
	ProviderDroid       Provider = Provider(agent.ProviderDroid)
	ProviderOhMyPi      Provider = Provider(agent.ProviderOhMyPi)
	ProviderCodeBuddy   Provider = Provider(agent.ProviderCodeBuddy)
	ProviderCursor      Provider = Provider(agent.ProviderCursor)
	ProviderCopilot     Provider = Provider(agent.ProviderCopilot)
	ProviderQwen        Provider = Provider(agent.ProviderQwen)
	ProviderKiro        Provider = Provider(agent.ProviderKiro)
	ProviderCline       Provider = Provider(agent.ProviderCline)
)

type modelOption struct {
	Provider Provider
	PluginID string
	BuiltIn  bool
	Core     bool
	Name     string
	Label    string
	CLI      string
	DescKey  string
	DescText string
}

var availableModels = []modelOption{
	{Provider: ProviderClaude, Name: "Claude", Label: "Claude Code", CLI: "claude", DescKey: "onboarding.agentClaudeDesc"},
	{Provider: ProviderCodex, Name: "Codex", Label: "Codex CLI", CLI: "codex", DescKey: "onboarding.agentCodexDesc"},
	{Provider: ProviderAntigravity, Name: "Antigravity", Label: "Antigravity", CLI: "agy", DescKey: "onboarding.agentAntigravityDesc"},
	{Provider: ProviderOpenCode, Name: "OpenCode", Label: "OpenCode", CLI: "opencode", DescKey: "onboarding.agentOpenCodeDesc"},
	{Provider: ProviderHermes, Name: "Hermes", Label: "Hermes", CLI: "hermes", DescKey: "onboarding.agentHermesDesc"},
	{Provider: ProviderZCode, Name: "ZCode", Label: "ZCode", CLI: "zcode", DescKey: "onboarding.agentZCodeDesc"},
	{Provider: ProviderPi, Name: "Pi", Label: "Pi", CLI: "pi", DescKey: "onboarding.agentPiDesc"},
	{Provider: ProviderGrok, Name: "Grok Build", Label: "Grok Build", CLI: "grok", DescKey: "onboarding.agentGrokDesc"},
	{Provider: ProviderMiMoCode, Name: "MiMo Code", Label: "MiMo Code", CLI: "mimo", DescKey: "onboarding.agentMiMoCodeDesc"},
	{Provider: ProviderKimi, Name: "Kimi", Label: "Kimi Code", CLI: "kimi", DescKey: "onboarding.agentKimiDesc"},
	{Provider: ProviderDSH, Name: "DSH", Label: "DeepSeek Harness", CLI: "dsh", DescKey: "onboarding.agentDSHDesc"},
	{Provider: ProviderDroid, Name: "Droid", Label: "Factory Droid", CLI: "droid", DescKey: "onboarding.agentDroidDesc"},
	{Provider: ProviderOhMyPi, Name: "Oh My Pi", Label: "Oh My Pi", CLI: "omp", DescKey: "onboarding.agentOhMyPiDesc"},
	{Provider: ProviderCodeBuddy, Name: "CodeBuddy", Label: "CodeBuddy", CLI: "codebuddy", DescKey: "onboarding.agentCodeBuddyDesc"},
	{Provider: ProviderCursor, Name: "Cursor Agent", Label: "Cursor Agent", CLI: "cursor-agent", DescKey: "onboarding.agentCursorDesc"},
	{Provider: ProviderCopilot, Name: "GitHub Copilot CLI", Label: "GitHub Copilot CLI", CLI: "copilot", DescKey: "onboarding.agentCopilotDesc"},
	{Provider: ProviderQwen, Name: "Qwen Code", Label: "Qwen Code", CLI: "qwen", DescKey: "onboarding.agentQwenDesc"},
	{Provider: ProviderKiro, Name: "Kiro", Label: "Kiro", CLI: "kiro-cli", DescKey: "onboarding.agentKiroDesc"},
	{Provider: ProviderCline, Name: "Cline", Label: "Cline", CLI: "cline", DescKey: "onboarding.agentClineDesc"},
}

// ThreadStatus summarizes the live state of an agent running in a worktree.
type ThreadStatus = lifecycle.Status

const (
	StatusRunning = lifecycle.Running
	StatusWaiting = lifecycle.Waiting
	StatusReady   = lifecycle.Ready
)

// Repo represents a registered local Git repository, multi-repo parent folder,
// or plain non-Git directory.
type Repo struct {
	ProjectMemory string
	ID            string
	Name          string
	Path          string
	BaseBranch    string
	Branches      []string
	NonGit        bool     // True when Path is not itself a Git repository
	SubRepos      []string // Slash-separated relative paths of child Git repos when NonGit is true
	RemoteHost    string
	RemoteSlug    string
	AvatarPath    string
	IsDemo        bool
}

func (r Repo) isGitRepo() bool {
	return !r.NonGit
}

func (r Repo) isMultiRepo() bool {
	return r.NonGit && len(r.SubRepos) > 0
}

// DiffFile holds metadata, a compressed snapshot for lazy buffer materialization,
// and an on-demand PanelDiff for the right-hand inspector.
type DiffFile struct {
	snapshot    *diff.Snapshot
	oldHash     [32]byte
	newHash     [32]byte
	hasHashes   bool
	Name        string
	Path        string
	ChangeKind  string // "A", "M", "D"
	Added       int
	Deleted     int
	InlineDiff  *editor.DiffState
	PanelDiff   *editor.DiffState
	previewLine int // 1-based source line referenced by a file link
}

func normalizeDiffEOL(s string) string {
	if strings.IndexByte(s, '\r') < 0 {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func countDiffPatchLines(path, oldText, newText string) (added, deleted int) {
	for _, h := range editor.DiffPatch(path, path, normalizeDiffEOL(oldText), normalizeDiffEOL(newText)).Hunks {
		for _, line := range h.Lines {
			switch line[0] {
			case '+':
				added++
			case '-':
				deleted++
			}
		}
	}
	return added, deleted
}

func buildPanelDiffState(name, oldText, newText string) *editor.DiffState {
	oldBuf := editor.NewBuffer(oldText)
	newBuf := editor.NewBuffer(newText)
	if lang := editor.LanguageForText(name, newText); lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	return &editor.DiffState{
		Old:           oldBuf,
		New:           newBuf,
		Layout:        editor.DiffUnified,
		Inline:        editor.DiffInlineWordAlt,
		Indicators:    editor.DiffClassic,
		LineSelection: true,
		Wrap:          true,
	}
}

func newDiffFile(name, path, kind, oldText, newText string) *DiffFile {
	panel := buildPanelDiffState(name, oldText, newText)
	added, deleted := countDiffPatchLines(path, oldText, newText)
	return &DiffFile{
		oldHash:    sha256.Sum256([]byte(oldText)),
		newHash:    sha256.Sum256([]byte(newText)),
		hasHashes:  true,
		Name:       name,
		Path:       path,
		ChangeKind: kind,
		Added:      added,
		Deleted:    deleted,
		PanelDiff:  panel,
	}
}

// newLazyDiffFile stores only diff line stats, SHA-256 content hashes, and a
// compressed diff.Snapshot so hundreds of background/unselected changed files
// do not allocate editor.Buffer ropes or editor.DiffState structs until viewed.
func newLazyDiffFile(enc *diff.Encoder, name, path, kind, oldText, newText string) *DiffFile {
	added, deleted := countDiffPatchLines(path, oldText, newText)
	return &DiffFile{
		snapshot:   enc.Capture(oldText, newText),
		oldHash:    sha256.Sum256([]byte(oldText)),
		newHash:    sha256.Sum256([]byte(newText)),
		hasHashes:  true,
		Name:       name,
		Path:       path,
		ChangeKind: kind,
		Added:      added,
		Deleted:    deleted,
	}
}

func (f *DiffFile) diffTexts() (oldText, newText string, ok bool) {
	if f == nil {
		return "", "", false
	}
	if f.PanelDiff != nil && f.PanelDiff.Old != nil && f.PanelDiff.New != nil {
		return f.PanelDiff.Old.String(), f.PanelDiff.New.String(), true
	}
	if f.InlineDiff != nil && f.InlineDiff.Old != nil && f.InlineDiff.New != nil {
		return f.InlineDiff.Old.String(), f.InlineDiff.New.String(), true
	}
	if f.snapshot != nil {
		return f.snapshot.Restore()
	}
	return "", "", false
}

func (f *DiffFile) contentHashes() ([32]byte, [32]byte, bool) {
	if f == nil {
		return [32]byte{}, [32]byte{}, false
	}
	if f.hasHashes {
		return f.oldHash, f.newHash, true
	}
	oldText, newText, ok := f.diffTexts()
	if !ok {
		return [32]byte{}, [32]byte{}, false
	}
	return sha256.Sum256([]byte(oldText)), sha256.Sum256([]byte(newText)), true
}

func (f *DiffFile) matchesContent(oldText, newText string) bool {
	if f == nil {
		return false
	}
	oh, nh, ok := f.contentHashes()
	if !ok {
		return false
	}
	return oh == sha256.Sum256([]byte(oldText)) && nh == sha256.Sum256([]byte(newText))
}

func (f *DiffFile) ensurePanelDiff() *editor.DiffState {
	if f == nil {
		return nil
	}
	if f.PanelDiff != nil {
		return f.PanelDiff
	}
	if f.snapshot == nil {
		return nil
	}
	oldText, newText, ok := f.snapshot.Restore()
	if !ok {
		return nil
	}
	f.PanelDiff = buildPanelDiffState(f.Name, oldText, newText)
	return f.PanelDiff
}

// releasePanelDiff drops heavy editor buffers when the file can be restored
// cleanly from its compressed snapshot on demand.
func (f *DiffFile) releasePanelDiff() {
	if f != nil && f.snapshot != nil && f.PanelDiff != nil {
		f.PanelDiff = nil
	}
}

func releaseOtherPanelDiffs(files []*DiffFile, keep *DiffFile) {
	for _, f := range files {
		if f != nil && f != keep {
			f.releasePanelDiff()
		}
	}
}

// newPreviewFile creates a read-only full-file DiffFile for inspecting an
// unchanged file inside the right-hand panel without adding it to Thread.Files
// (keeping Diff counts, sidebar stats, and Commit dialogs accurate).
func newPreviewFile(name, path, content string) *DiffFile {
	oldBuf := editor.NewBuffer(content)
	newBuf := editor.NewBuffer(content)
	lang := editor.LanguageForText(name, content)
	if lang != nil {
		oldBuf.SetLanguage(lang)
		newBuf.SetLanguage(lang)
	}
	panel := &editor.DiffState{
		Old:             oldBuf,
		New:             newBuf,
		Layout:          editor.DiffUnified,
		Inline:          editor.DiffInlineWordAlt,
		Indicators:      editor.DiffClassic,
		LineSelection:   true,
		Wrap:            true,
		ExpandUnchanged: true,
	}
	return &DiffFile{
		Name:      name,
		Path:      path,
		PanelDiff: panel,
	}
}

// ReasoningBlock mirrors Arc UI's collapsible thinking block inside a chat turn.
type ReasoningBlock struct {
	ID       string
	Duration string
	Steps    []string
	Open     bool
}

// ToolCallItem is one tool execution row inside a grouped ToolCallGroup.
type ToolCallItem struct {
	StagePlan      string
	PublicSummary  bool
	summaryPending bool
	Retry          bool
	Browser        *agent.BrowserActivity
	ID             string
	ParentID       string
	Kind           string           // "reasoning", "file", "edit", "delete", "search", "find", "command", "web", "subagent", "plan", "mcp", "status"
	Action         agent.ToolAction // Canonical semantic action ("read", "edit", "write", "search", "command", etc.)
	Target         string           // Clean primary subject (path, pattern · scope, unwrapped command, URL, role, etc.)
	Summary        string           // Optional human-readable intent (e.g. Bash description / run_command toolSummary)
	Label          string
	HookName       string
	Meta           string
	Approval       string // "", "approved", "denied"
	Running        bool
	Failed         bool
	Detail         string
	Images         []string
	ExitCode       *int
	Open           bool
	command        string
	startedAt      time.Time

	importedOutput string
	fullOutput     string
	textOffset     int    // Byte offset in the turn's text where the activity first appeared.
	afterBlock     string // Text position anchor, including for activities without a provider block.
	blockID        string // Provider content order, when supplied.
	groupOpen      *bool  // Nil uses the group's default for the current turn state.

	workerText    string
	hookGroupOpen bool

	cmdClassCached  bool
	cmdClassCmd     string
	cmdClassSummary string
	cmdClassLabel   string
	cmdClassMask    uint32

	visCached  bool
	visKind    string
	visAction  agent.ToolAction
	visTarget  string
	visSummary string
	visLabel   string
	visResult  bool
}

// PlanStep is one item in a turn's live task / plan checklist.
type PlanStep struct {
	Title  string
	Status string // "pending", "in_progress", "done", "failed", "skipped"
}

// MessageUsage stores token accounting and optional USD cost for an assistant turn.
// Aliased to core.MessageUsage so desktop and headless share one canonical type.
type MessageUsage = core.MessageUsage

// UsageStep records one individual LLM API call step inside an assistant turn.
// Aliased to core.UsageStep so desktop and headless share one canonical type.
type UsageStep = core.UsageStep

// PRBadge summarizes a newly created pull request detected from a turn's tool output.
// Aliased to core.PRBadge so desktop and headless share one canonical type.
type PRBadge = core.PRBadge

// ToolCallGroup mirrors Arc UI's grouped collapsible Tool call card.
type ToolCallGroup struct {
	prose string
	ID    string
	Label string
	Open  bool
	Items []*ToolCallItem
}

// InlineDiffBlock attaches a compact changed-files summary card directly to an
// assistant turn. Files stores a self-contained snapshot of that turn's edits
// so the card remains visible even after commits or app restarts.
type InlineDiffBlock struct {
	Active    int
	Paths     []string
	Files     []*DiffFile
	Collapsed bool

	// listScroll keeps per-pane scroll positions across layout reparenting (e.g.,
	// toggling the right Diff drawer) without sharing one ScrollState across split panes.
	listScroll map[string]*ui.ScrollState
}

func (b *InlineDiffBlock) scrollState(paneID string) *ui.ScrollState {
	if b.listScroll == nil {
		b.listScroll = make(map[string]*ui.ScrollState)
	}
	if st := b.listScroll[paneID]; st != nil {
		return st
	}
	st := ui.NewScrollState()
	b.listScroll[paneID] = st
	return st
}

// ApprovalState tracks whether an inline permission gate is still pending.
type ApprovalState int

const (
	ApprovalPending ApprovalState = iota
	ApprovalApproved
	ApprovalDenied
	ApprovalCancelled
)

// ApprovalParam is a key-value entry in the muted inset block of an ApprovalCard.
type ApprovalParam struct {
	Key   string
	Value string
}

// ApprovalCard embeds an interactive permission gate inline in chat.
type ApprovalCard struct {
	RequestedAt    time.Time
	ID             string
	HookApprovalID string
	ToolID         string
	Risk           string // "high", "medium", "low"
	Headline       string
	Note           string
	Params         []ApprovalParam
	Options        []agent.ApprovalDecision
	State          ApprovalState
}

// Message is one user or assistant turn in a worktree conversation.
type Message struct {
	workflow          *core.WorkflowTurn
	execution         config.SavedExecution
	HandoffFrom       Provider
	HandoffTo         Provider
	autoHandoff       bool
	handoff           *handoffInput
	ID                string
	IsUser            bool
	Text              string
	SentAt            time.Time
	Attachments       []Attachment
	ThinkingLive      bool
	WorkOpen          bool   // Expands the outer "Worked for Xs" work-log section after completion
	WorkLiveCollapsed bool   // Tracks explicit user collapse while ThinkingLive is true without mutating post-turn default
	WorkDuration      string // Elapsed duration displayed in the work-log header
	Reasoning         *ReasoningBlock
	Tools             *ToolCallGroup
	retry             *ToolCallItem
	retryNeedsResult  bool
	PlanSteps         []PlanStep
	PlanOpen          bool

	linkedImgCachedText string
	linkedImgInline     []string
	linkedImgCandidates []string
	Questions         *QuestionCardState
	LiveQuestions     []*QuestionCardState
	Usage             *MessageUsage
	UsageSteps        []UsageStep
	startedAt         time.Time
	firstTokenAt      time.Time
	finishedAt        time.Time
	stepStartedAt     time.Time
	stepFirstTokenAt  time.Time
	Suggestions       []string
	InlineDiff        *InlineDiffBlock
	CreatedPR         *PRBadge
	CI                []config.SavedCI
	Approvals         []*ApprovalCard
	activityComplete  bool
	outcome           agent.TurnOutcome
	lastError         string
	backgroundRun     *config.SavedAgentRun
	recovery          *config.SavedTurnRecovery
	reconciling       bool
	textStream        agent.TextStream
	timelineRecorded  bool
	textBlocks        agent.TextBlocks

	textSig     *ui.Signal[string]
	doneSig     *ui.Signal[bool]
	activityRev *ui.Signal[int]
}

func (m *Message) ensureTextSig() *ui.Signal[string] {
	if m.textSig == nil {
		m.textSig = ui.NewSignal(m.Text)
	}
	return m.textSig
}

func (m *Message) ensureDoneSig() *ui.Signal[bool] {
	if m.doneSig == nil {
		m.doneSig = ui.NewSignal(!m.ThinkingLive)
	}
	return m.doneSig
}

func (m *Message) syncSignals() {
	if m.textSig != nil && m.textSig.Peek() != m.Text {
		m.textSig.Set(m.Text)
	}
	done := !m.ThinkingLive
	if m.doneSig != nil && m.doneSig.Peek() != done {
		m.doneSig.Set(done)
	}
}

// QueuedMessage is a pending user prompt waiting to execute once the active
// agent turn finishes, or ready to interrupt/steer immediately.
type QueuedMessage struct {
	workflow       *core.WorkflowTurn
	paused         bool
	needsContext   bool
	retryOf        string
	handoff        *handoffInput
	ID             string
	Text           string
	QuotedRefs     []string
	MentionChips   []AttachedMention
	Attachments    []Attachment
	PermissionMode agent.PermissionMode
	asyncAnswer    *QuestionCardState
}

// WorkspaceMode identifies where a Thread runs on disk.
type WorkspaceMode string

const (
	// WorkspaceWorktree runs in an isolated linked Git worktree (default when empty).
	WorkspaceWorktree WorkspaceMode = "worktree"
	// WorkspaceMainRepo runs directly inside the registered repository's main checkout.
	WorkspaceMainRepo WorkspaceMode = "main"
	// WorkspaceQuick is a lightweight standalone conversation without a repo or worktree.
	WorkspaceQuick WorkspaceMode = "quick"
)

// Thread maps an agent conversation (and optional native terminal) to either an
// isolated Git worktree, a repository's main directory, or a lightweight quick chat.
type Thread struct {
	history           *config.DeferredHistory
	historyLoading    bool
	historyRetryAfter time.Time
	historyTouchedSeq uint64
	restoredModTime   time.Time
	dirtyRows         map[int]bool // absolute ordinals before the staged suffix
	savePrefix        int          // leading resident messages covered by the last staged snapshot, excluding the queue owner
	savedActivityUnix int64        // fallback for legacy sessions without explicit activity timestamps
	HandoffSource     string
	HandoffGoal       string
	cacheGeneration   string
	Unread            bool
	manualUnread      bool // Runtime-only: true when explicitly marked unread by the user.
	ID                string
	RepoID            string
	Title             string
	CustomTitle       string
	Branch            string
	BaseBranch        string
	WorktreePath      string
	Workspace         WorkspaceMode
	Provider          Provider
	ModelID           string
	Effort            string
	ServiceTier       string
	ServiceTiers      []agent.ServiceTier
	CurrentTier       string
	ModelLabel        string
	SessionID         string
	ForkPending       bool // Next turn forks SessionID into a new child session
	Mode              agent.PermissionMode
	SessionMode       agent.PermissionMode
	ContextWindowID   string
	ContextOptions    *agent.ContextWindowConfig
	AvailableCommands []agent.SlashCommand
	goal              *agent.Goal
	goalAt            time.Time
	pendingGoal       string
	resumeOnQuota     bool
	goalUnsupported   bool
	goalFallback      string
	ContextUsed       int
	ContextWindow     int
	Status            ThreadStatus
	Elapsed           string
	StartedAt         time.Time
	LastActiveAt      time.Time
	Pinned            bool
	IsDemo            bool
	SidebarGroup      string // Optional plugin sidebar section ID (e.g. "bot")
	SidebarBadge      string // Optional right-side sidebar/subheader badge (e.g. "@architect")
	SourcePlugin      string // Owning plugin ID when created via plugin workflow
	PersonaEntityID   string // Optional plugin persona/entity identifier for hook correlation
	HiddenFromSidebar bool   // True for hidden background plugin runs (e.g. group room turns)
	WorktreeCreating  bool   // True while git worktree add is still running on disk
	diffsLoaded       bool   // Runtime-only: true once initial live git diff refresh finished
	diffsLoading      bool   // Runtime-only: true while an initial lazy git diff refresh is in flight
	Files             []*DiffFile
	ReviewNotes       []config.SavedReviewNote
	Messages          []*Message
	Queue             []QueuedMessage
	TerminalLogs      []string
	Term              *terminal.Terminal
	TermErr           string
	AgentTerm         *terminal.Terminal
	cancelTUIStart    context.CancelFunc
	sessionRelease    <-chan struct{} // A stopped chat or closing PTY may still be writing the session.
	agentTermToken    string
	AgentTermCmd      string
	AgentTermErr      string
	RunHandle         *agent.RunHandle
	runningMessage    *Message
	nextPrompt        *core.NextPrompt
	tasks             []agent.BackgroundTask
	statusSig         *ui.Signal[ThreadStatus]
	turnRev           *ui.Signal[int]
	filesRev          *ui.Signal[int]
	sessionRev        *ui.Signal[int]
	outputRev         *ui.Signal[int]
	terminalRev       *ui.Signal[int]
	background        *backgroundRun
}

func (t *Thread) workspaceMode() WorkspaceMode {
	if t == nil {
		return WorkspaceWorktree
	}
	switch t.Workspace {
	case WorkspaceMainRepo, WorkspaceQuick, WorkspaceWorktree:
		return t.Workspace
	default:
		if t.RepoID == "" && strings.TrimSpace(t.WorktreePath) == "" {
			return WorkspaceQuick
		}
		return WorkspaceWorktree
	}
}

func (t *Thread) isWorktree() bool {
	return t.workspaceMode() == WorkspaceWorktree
}

const maxTerminalLogs = 300

// appendTerminalLogs appends lines to t.TerminalLogs while keeping the buffer
// strictly bounded to the most recent maxTerminalLogs lines and releasing old
// backing arrays so evicted log strings are promptly reclaimed by GC.
func (t *Thread) appendTerminalLogs(lines ...string) {
	if t == nil || len(lines) == 0 {
		return
	}
	for _, line := range lines {
		if line == "" {
			continue
		}
		t.TerminalLogs = append(t.TerminalLogs, line)
	}
	if len(t.TerminalLogs) > maxTerminalLogs {
		trimmed := make([]string, maxTerminalLogs)
		copy(trimmed, t.TerminalLogs[len(t.TerminalLogs)-maxTerminalLogs:])
		t.TerminalLogs = trimmed
	}
}

func (t *Thread) isMainRepo() bool {
	return t.workspaceMode() == WorkspaceMainRepo
}

func (t *Thread) isQuickChat() bool {
	return t.workspaceMode() == WorkspaceQuick
}

func (t *Thread) hasWorkspaceDir() bool {
	return t != nil && !t.isQuickChat() && strings.TrimSpace(t.WorktreePath) != ""
}

func (t *Thread) hasGitRepo() bool {
	return t.hasWorkspaceDir()
}

func (t *Thread) diffStats() (added, deleted int) {
	for _, f := range t.Files {
		added += f.Added
		deleted += f.Deleted
	}
	return added, deleted
}

// Keep the latest agent title underneath the user's name so clearing it restores automatic updates.
func (t *Thread) displayTitle() string {
	if t.CustomTitle != "" {
		return t.CustomTitle
	}
	return t.Title
}

func shortBranchName(branch string) string {
	for _, prefix := range []string{"feat/", "fix/", "chore/", "task/"} {
		if strings.HasPrefix(branch, prefix) {
			return strings.TrimPrefix(branch, prefix)
		}
	}
	return branch
}

func (t *Thread) shortBranch() string {
	return shortBranchName(t.Branch)
}

func seedData() ([]Repo, []*Thread) {
	repos := []Repo{
		{ID: "repo-1", Name: "acme/api-server", Path: "~/code/api-server", BaseBranch: "main", Branches: []string{"main", "develop"}, IsDemo: true},
		{ID: "repo-2", Name: "acme/web-console", Path: "~/code/web-console", BaseBranch: "main", Branches: []string{"main", "release/v2"}, IsDemo: true},
	}

	rateLimitNew := strings.TrimLeft(`
package middleware

import (
	"context"
	"net/http"
	"strconv"
	"time"
)

const (
	window = 60 * time.Second
	limit  = 60
)

func RateLimit(store CounterStore) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := "rate:" + apiKeyOrIP(r)
			count, err := store.Incr(r.Context(), key, window)
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			rem := max(0, limit-count)
			w.Header().Set("RateLimit-Remaining", strconv.Itoa(rem))
			if count <= limit {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", "60")
			http.Error(w, "too many requests", http.StatusTooManyRequests)
		})
	}
}
`, "\n")

	routesOld := strings.TrimLeft(`
package api

import "net/http"

func NewRouter() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/orders", handleOrders)
	return mux
}
`, "\n")

	routesNew := strings.TrimLeft(`
package api

import (
	"net/http"

	"acme/api-server/internal/middleware"
)

func NewRouter(store middleware.CounterStore) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/orders", handleOrders)
	return middleware.RateLimit(store)(mux)
}
`, "\n")

	jwtOld := strings.TrimLeft(`
package auth

import (
	"context"
	"sync"
)

type TokenManager struct {
	store TokenStore
	mu    sync.Mutex
}

func (m *TokenManager) Refresh(ctx context.Context, uid string) (Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.issueFresh(ctx, uid)
}
`, "\n")

	jwtNew := strings.TrimLeft(`
package auth

import (
	"context"

	"golang.org/x/sync/singleflight"
)

type TokenManager struct {
	store TokenStore
	sf    singleflight.Group
}

func (m *TokenManager) Refresh(ctx context.Context, uid string) (Token, error) {
	v, err, _ := m.sf.Do(uid, func() (any, error) {
		if tok, ok := m.store.GetFresh(uid); ok {
			return tok, nil
		}
		return m.issueFresh(ctx, uid)
	})
	if err != nil {
		return Token{}, err
	}
	return v.(Token), nil
}
`, "\n")

	tableOld := `<tr className="border-b border-zinc-800 hover:bg-zinc-900">
  {row.cells.map(renderCell)}
</tr>
`
	tableNew := `<tr className="border-b border-[var(--border-subtle)] hover:bg-[var(--surface-hover)]">
  {row.cells.map(renderCell)}
</tr>
`

	threads := []*Thread{
		{
			ID:           "th-1",
			RepoID:       "repo-1",
			Title:        "Add rate limiting to the public API",
			Branch:       "feat/api-rate-limit",
			BaseBranch:   "main",
			WorktreePath: "~/code/api-server/.worktrees/api-rate-limit",
			Provider:     ProviderClaude,
			ModelLabel:   "Claude Sonnet 5.5",
			Status:       StatusWaiting,
			Elapsed:      "6m 40s",
			IsDemo:       true,
			Files: []*DiffFile{
				newDiffFile("rate_limit.go", "internal/middleware/rate_limit.go", "A", "", rateLimitNew),
				newDiffFile("routes.go", "internal/api/routes.go", "M", routesOld, routesNew),
			},
			Messages: []*Message{
				{
					ID:     "m-1",
					IsUser: true,
					Text:   "给公开 API 加上 Redis 固定窗口限流中间件，按 X-API-Key 每分钟限制 60 次请求，并在 routes.go 里统一挂载。",
				},
				{
					ID: "m-2",
					Reasoning: &ReasoningBlock{
						ID:       "rs-1",
						Duration: "4s",
						Steps: []string{
							"检查 `internal/api/routes.go`，确认所有 `/v1` 路由共用同一个 `ServeMux`，准备新增 `internal/middleware/rate_limit.go` 并使用固定 60 秒窗口计数与 `CounterStore` 接口以便无 Redis 单测。",
						},
					},
					Text: "已经梳理完公开路由结构，我新建了固定窗口限流中间件 `internal/middleware/rate_limit.go` 并挂载到了 `NewRouter` 上。",
					Tools: &ToolCallGroup{
						ID:    "tg-1",
						Label: "Used 4 tools",
						Open:  true,
						Items: []*ToolCallItem{
							{ID: "tc-1", Kind: "file", Label: "Read internal/api/routes.go", Meta: "0.9s", Detail: "Showing lines 1-14 of 14\n1: package api\n2:\n3: import \"net/http\"\n4:\n5: func NewRouter() http.Handler {\n6: \tmux := http.NewServeMux()\n7: \tmux.HandleFunc(\"/v1/orders\", handleOrders)\n8: \treturn mux\n9: }"},
							{ID: "tc-2", Kind: "search", Label: "Searched for rate limit middleware", Meta: "1.0s", Detail: "0 existing rate limit handlers found."},
							{ID: "tc-3", Kind: "edit", Label: "Created internal/middleware/rate_limit.go", Meta: "1.2s", Detail: "Added 60 req/min CounterStore middleware."},
							{ID: "tc-4", Kind: "edit", Label: "Edited internal/api/routes.go", Meta: "0.6s", Detail: "Wrapped mux with middleware.RateLimit(store)."},
						},
					},
					InlineDiff: &InlineDiffBlock{},
					Approvals: []*ApprovalCard{{
						ID:       "ap-1",
						Risk:     "high",
						Headline: "Run go test ./internal/middleware/... -race",
						Note:     "将在当前独立 Worktree 中执行限流中间件的竞态单元测试。",
						Params: []ApprovalParam{
							{Key: "Worktree", Value: "~/code/api-server/.worktrees/api-rate-limit"},
							{Key: "Branch", Value: "feat/api-rate-limit"},
							{Key: "Hook", Value: "PreToolUse · Bash"},
						},
						State: ApprovalPending,
					}},
				},
			},
			TerminalLogs: []string{
				"[worktree] git worktree add -b feat/api-rate-limit .worktrees/api-rate-limit origin/main",
				"[setup] linked .env -> .worktrees/api-rate-limit/.env (14ms)",
				"$ claude --hook-url http://127.0.0.1:54912/hook/th-1",
				"Waiting for tool approval: go test ./internal/middleware/... -race",
			},
		},
		{
			ID:           "th-2",
			RepoID:       "repo-1",
			Title:        "Fix concurrent JWT refresh race condition",
			Branch:       "fix/jwt-refresh-lock",
			BaseBranch:   "main",
			WorktreePath: "~/code/api-server/.worktrees/jwt-refresh-lock",
			Provider:     ProviderCodex,
			ModelLabel:   "Codex · GPT-6.1",
			Status:       StatusRunning,
			Elapsed:      "1m 54s",
			IsDemo:       true,
			Files: []*DiffFile{
				newDiffFile("token_manager.go", "internal/auth/token_manager.go", "M", jwtOld, jwtNew),
			},
			Messages: []*Message{
				{
					ID:     "m-21",
					IsUser: true,
					Text:   "并发刷新 JWT 时偶尔会触发旧 token 提前失效，用 singleflight 合并同一用户的并发刷新请求，并跑 -race 测试。",
				},
				{
					ID:           "m-22",
					ThinkingLive: true,
					Text:         "正在将 `TokenManager` 的互斥锁替换为 `singleflight.Group`，并运行 16 并发协程的竞态测试。",
					Tools: &ToolCallGroup{
						ID:    "tg-2",
						Label: "Using 2 tools",
						Open:  true,
						Items: []*ToolCallItem{
							{ID: "tc-21", Kind: "edit", Label: "Edited internal/auth/token_manager.go", Meta: "1.4s", Detail: "Switched sync.Mutex to singleflight.Group."},
							{ID: "tc-22", Kind: "search", Label: "Running go test ./internal/auth/... -race", Meta: "running", Running: true, Detail: "Checking concurrent refresh path under race detector."},
						},
					},
				},
			},
			TerminalLogs: []string{
				"[worktree] git worktree add -b fix/jwt-refresh-lock .worktrees/jwt-refresh-lock origin/main",
				"$ codex --cwd .worktrees/jwt-refresh-lock",
				"$ go test ./internal/auth/... -race",
			},
		},
		{
			ID:           "th-3",
			RepoID:       "repo-2",
			Title:        "Align DataTable hairlines to Arc foundation",
			Branch:       "chore/table-hairlines",
			BaseBranch:   "main",
			WorktreePath: "~/code/web-console/.worktrees/table-hairlines",
			Provider:     ProviderAntigravity,
			ModelLabel:   "Antigravity",
			Status:       StatusReady,
			Elapsed:      "4m 12s",
			IsDemo:       true,
			Files: []*DiffFile{
				newDiffFile("DataTable.tsx", "src/components/DataTable.tsx", "M", tableOld, tableNew),
			},
			Messages: []*Message{
				{
					ID:     "m-31",
					IsUser: true,
					Text:   "把 DataTable.tsx 里的硬编码边框统一换成 Arc 的语义变量 --border-subtle。",
				},
				{
					ID: "m-32",
					Reasoning: &ReasoningBlock{
						ID:       "rs-3",
						Duration: "2s",
						Steps:    []string{"替换 border-zinc-800 为语义 token，确保亮暗主题对比度一致。"},
					},
					Text: "已完成替换，14 项 UI 测试全部通过。",
					Tools: &ToolCallGroup{
						ID:    "tg-3",
						Label: "Used 2 tools",
						Open:  false,
						Items: []*ToolCallItem{
							{ID: "tc-31", Kind: "edit", Label: "Edited src/components/DataTable.tsx", Meta: "0.7s", Detail: "Updated hairline and hover background classes."},
							{ID: "tc-32", Kind: "file", Label: "Verified pnpm test --run (14/14)", Meta: "2.1s", Detail: "All snapshot and unit tests passed."},
						},
					},
				},
			},
			TerminalLogs: []string{
				"$ agy \"align table hairlines\"",
				"✓ pnpm test --run (14/14 passed)",
			},
		},
	}

	return repos, threads
}
