package remote

import (
	"context"
	"path/filepath"

	"mycode/internal/config"
	"mycode/internal/core"
)

// WorkspaceBackend is the minimal interface required by remote.Server.
// Both headless *core.Engine (`mycode serve`) and desktop MyCode's live in-process
// bridge implement this interface so mobile clients can sync directly with
// whichever host runtime is active.
type WorkspaceBackend interface {
	Bus() *core.EventBus
	Snapshot() core.Snapshot
	RefreshAllThreadDiffs(ctx context.Context)
	ListDirectory(dir string) (core.DirListing, error)
	RegisterRepo(ctx context.Context, path string) (core.Repo, error)
	CreateThread(ctx context.Context, in core.CreateThreadInput) (core.Thread, error)
	UpdateThread(ctx context.Context, id string, in core.UpdateThreadInput) (core.Thread, error)
	DeleteThread(ctx context.Context, id string, removeWorktree, discardIgnored bool) error
	ThreadByID(id string) (core.Thread, error)
	RefreshThreadDiffs(ctx context.Context, id string) ([]core.DiffFile, error)
	ThreadFileDiff(ctx context.Context, id, file string) (core.DiffFile, error)
	SendMessage(ctx context.Context, threadID string, in core.SendMessageInput) (core.Message, error)
	CancelThread(id string) error
	AnswerQuestion(ctx context.Context, threadID, questionID string, in core.AnswerQuestionInput) error
	ResolveApproval(id, decision string) (core.Approval, error)
	CommitAndPush(ctx context.Context, threadID, message string) (string, error)
	CreatePR(ctx context.Context, threadID, title, body string) (core.PRResult, error)
}

// Desktop hosts support editing the queue shared with the local workspace.
type queueBackend interface {
	UpdateQueue(ctx context.Context, threadID, messageID, action string) (bool, error)
}

type pagedDiffBackend interface {
	ThreadFileDiffPage(ctx context.Context, id, file string, offset, limit int) (core.DiffFile, error)
}

type listEntriesBackend interface {
	ListDirectoryEntries(dir string, includeFiles bool) (core.DirListing, error)
}

type quotaBackend interface {
	AccountQuotas(ctx context.Context, refresh bool) core.AccountQuotasSnapshot
}

var (
	_ WorkspaceBackend   = (*core.Engine)(nil)
	_ queueBackend       = (*core.Engine)(nil)
	_ pagedDiffBackend   = (*core.Engine)(nil)
	_ listEntriesBackend = (*core.Engine)(nil)
	_ quotaBackend       = (*core.Engine)(nil)
)

// DefaultAuthPath returns the shared paired-devices store path used by both
// desktop MyCode and headless `mycode serve` so paired phones stay authenticated.
func DefaultAuthPath() (string, error) {
	prefsPath, err := config.DefaultPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(prefsPath), "remote-devices.json"), nil
}
