package core

import (
	"context"

	"mycode/internal/contract/task"
)

// Workspace is the complete host API shared by the embedded desktop adapter
// and the standalone engine. Keep transports and UI types out of this package.
type Workspace interface {
	WorkspaceBackend
	QueueBackend
	PagedDiffBackend
	ThreadPageBackend
	ListEntriesBackend
	QuotaBackend
	ModelBackend
	ExecutionBackend
	HandoffBackend
}

var _ Workspace = (*Engine)(nil)

// WorkspaceBackend is the minimal interface required by remote.Server.
// Both headless *Engine (`mycode serve`) and desktop MyCode's live in-process
// bridge implement this interface so mobile clients can sync directly with
// whichever host runtime is active.
type WorkspaceBackend interface {
	Bus() *EventBus
	Snapshot() Snapshot
	RefreshAllThreadDiffs(ctx context.Context)
	ListDirectory(dir string) (DirListing, error)
	RegisterRepo(ctx context.Context, path string) (Repo, error)
	CreateThread(ctx context.Context, in CreateThreadInput) (Thread, error)
	UpdateThread(ctx context.Context, id string, in UpdateThreadInput) (Thread, error)
	DeleteThread(ctx context.Context, id string, removeWorktree, discardIgnored bool) error
	ThreadByID(id string) (Thread, error)
	RefreshThreadDiffs(ctx context.Context, id string) ([]DiffFile, error)
	ThreadFileDiff(ctx context.Context, id, file string) (DiffFile, error)
	SendMessage(ctx context.Context, threadID string, in SendMessageInput) (Message, error)
	CancelThread(id string) error
	AnswerQuestion(ctx context.Context, threadID, questionID string, in AnswerQuestionInput) error
	ResolveApproval(id, decision string) (Approval, error)
	CommitAndPush(ctx context.Context, threadID, message string) (string, error)
	CreatePR(ctx context.Context, threadID, title, body string) (PRResult, error)
}

// Optional capabilities remain individually discoverable by older transports.
type QueueBackend interface {
	UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error)
}

type PagedDiffBackend interface {
	ThreadFileDiffPage(ctx context.Context, id, file string, offset, limit int) (DiffFile, error)
}

type ListEntriesBackend interface {
	ListDirectoryEntries(dir string, includeFiles bool) (DirListing, error)
}

type ModelBackend interface {
	Models(ctx context.Context, query ModelQuery) ([]ModelOption, error)
}

type QuotaBackend interface {
	AccountQuotas(ctx context.Context, refresh bool) AccountQuotasSnapshot
}

// ExecutionBackend provides a read-only task summary to authenticated clients.
type ExecutionBackend interface {
	ExecutionTask(context.Context, string) (task.Task, error)
}

type ThreadPageBackend interface {
	ThreadPage(context.Context, string, int, string) (Thread, error)
}

// HandoffBackend prepares and launches cross-agent conversation handoffs
// (continue, review changes, verify requirements) in the source thread's workspace.
type HandoffBackend interface {
	PreviewHandoff(ctx context.Context, threadID string, in HandoffPreviewInput) (HandoffPreview, error)
	CreateHandoff(ctx context.Context, threadID string, in HandoffInput) (Thread, error)
}
