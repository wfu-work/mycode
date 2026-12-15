package core

import (
	"errors"
	"slices"
	"strings"

	"mycode/internal/config"
	"mycode/internal/storage"
)

var ErrQueueBusy = errors.New("wait for the active run and outstanding approvals before sending a recovered draft")
var ErrQueueContextLost = errors.New("edit the recovered prompt and reattach its files or mentions before sending")

// QueueCheckpoint is written atomically with the last retained message. Only
// user-visible drafts are portable across hosts. In particular, no permission
// override, plugin context, upload path or executable request is restored.
func QueueCheckpoint(th *Thread) []config.SavedQueuedPrompt {
	var out []config.SavedQueuedPrompt
	for _, q := range th.queue {
		out = append(out, config.SavedQueuedPrompt{
			ID: q.message.ID, Text: q.message.Text, SentAt: q.message.SentAt,
			QuotedFiles:  slices.Clone(q.input.QuotedFiles),
			NeedsContext: q.message.NeedsContext || len(q.input.Mentions) > 0 || len(q.attachments) > 0,
		})
	}
	return out
}

// RestoreQueue installs drafts behind an explicit send gate. This also
// handles an interrupted process being reattached and finishing successfully.
func RestoreQueue(th *Thread, drafts []config.SavedQueuedPrompt) {
	th.queue = nil
	seen := make(map[string]bool, len(drafts))
	for _, q := range drafts {
		if q.ID == "" || seen[q.ID] || strings.TrimSpace(q.Text) == "" && !q.NeedsContext {
			continue
		}
		seen[q.ID] = true
		th.queue = append(th.queue, queuedMessage{
			message: Message{ID: q.ID, Role: "user", Text: q.Text, SentAt: q.SentAt, QueuePaused: true, NeedsContext: q.NeedsContext},
			input:   SendMessageInput{Text: q.Text, QuotedFiles: slices.Clone(q.QuotedFiles)},
		})
	}
}

// replaceQueueLocked restores the previous checkpoint on a failed transaction.
func (e *Engine) replaceQueueLocked(th *Thread, next []queuedMessage) error {
	previous := th.queue
	th.queue = next
	e.stageThreadLocked(th)
	if err := e.persistLocked(); !storage.Committed(err) {
		th.queue = previous
		e.stageThreadLocked(th)
		return err
	}
	return nil
}
