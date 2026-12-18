package mycodeui

import (
	"context"
	"log"
	"time"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

// Opening a cold tab fetches its immutable prefix off the frame thread. Keep
// the live tail and all of its view-state pointers, even if a run finishes,
// the queue changes or a user edits the tail during the read.
func (a *App) ensureVisibleHistories() {
	if a.closing.Load() {
		return
	}
	for _, pane := range a.Panes {
		tab := pane.currentTab()
		if tab == nil || tab.ThreadID == "" {
			continue
		}
		th := a.threadByID(tab.ThreadID)
		if th == nil || th.history == nil || th.historyLoading || time.Now().Before(th.historyRetryAfter) {
			continue
		}
		path, id, h := a.PrefsPath, th.ID, th.history
		th.historyLoading = true
		if a.historyCtx == nil {
			a.historyCtx, a.cancelHistory = context.WithCancel(context.Background())
		}
		ctx := a.historyCtx
		load := func() {
			prefix, err := readHistory(ctx, path, id, h.Count)
			apply := func() {
				if a.closing.Load() || a.PrefsPath != path || a.threadByID(id) != th || th.history != h {
					return
				}
				th.historyLoading = false
				if err != nil {
					th.historyRetryAfter = time.Now().Add(30 * time.Second)
					log.Printf("open session history: %v", err)
					a.toast(a.t("chat.historyUnavailable"))
					return
				}
				a.prependHistory(th, prefix)
			}
			if ctx.Err() != nil {
				return
			}
			if a.Win == nil {
				apply()
			} else {
				a.postOnUI(apply)
			}
		}
		if a.Win == nil {
			load()
			continue
		}
		a.historyWG.Add(1)
		go func() { defer a.historyWG.Done(); load() }()
	}
}

type restoredHistory struct {
	messages []*Message
	rows     []rowStamp
}

// Only detached messages and stamps cross the UI boundary. There is no
// full-size intermediate saved or core transcript. Neither the thread nor
// the writer is accessed while the read transaction is running.
func readHistory(ctx context.Context, path, id string, count int) (restoredHistory, error) {
	// The count may originate from a corrupt ordinal. Bound the initial
	// reservation, and leave room for the usual live tail in both slices.
	n := min(max(count, 0), 65536) + 8
	prefix := restoredHistory{messages: make([]*Message, 0, n), rows: make([]rowStamp, 0, n)}
	var digest rowDigester
	var row config.SavedMessage
	err := storage.VisitPrefix(ctx, path, id, count, func(_ int, sm *config.SavedMessage) {
		cm := core.HydrateSavedMessage(*sm)
		msg := restoreMessage(&cm)
		prefix.messages = append(prefix.messages, msg)
		// Restored messages have no live timer and own their diff files.
		// The queue belongs exclusively to the live tail.
		row = projectSavedRow(nil, msg)
		prefix.rows = append(prefix.rows, digest.stamp(&row))
	})
	if err != nil {
		return restoredHistory{}, err
	}
	return prefix, nil
}

func (a *App) prependHistory(th *Thread, prefix restoredHistory) {
	seen := make(map[string]bool, len(prefix.messages)+len(th.Messages))
	for _, m := range th.Messages {
		if m != nil {
			seen[m.ID] = true
		}
	}
	repaired := false
	var digest rowDigester
	for i, m := range prefix.messages {
		if a.finishRestoringMessage(m, th.Provider, seen, &repaired) && !repaired {
			row := projectSavedRow(th, m)
			prefix.rows[i] = digest.stamp(&row)
		}
	}
	th.Messages = append(prefix.messages, th.Messages...)
	th.history = nil
	th.savePrefix += len(prefix.messages)
	th.savedActivityUnix = threadLastActiveUnix(th)
	// Merge with the last committed tail in queue order, never with a live
	// tail that could have changed while the read was outstanding.
	if writer := a.workspaceWriter; writer != nil && !repaired {
		id, rows := th.ID, prefix.rows
		a.enqueuePersist(func() { writer.prependImport(id, rows) })
	}
	a.syncThreadTurn(th)
	if repaired {
		a.saveThreads(th)
	}
}

// Keep the compact token summaries available for workspace totals even when
// the corresponding chat rows have never been opened.
func usageMessages(th *Thread) []*Message {
	if th.history == nil || len(th.history.Usage) == 0 {
		return th.Messages
	}
	messages := make([]*Message, 0, len(th.history.Usage)+len(th.Messages))
	for _, saved := range th.history.Usage {
		msg := core.HydrateSavedMessage(config.SavedMessage{ID: saved.ID, StartedAt: saved.StartedAt, FinishedAt: saved.FinishedAt, Usage: saved.Usage, UsageSteps: saved.UsageSteps})
		messages = append(messages, &Message{ID: msg.ID, startedAt: msg.StartedAt, finishedAt: msg.FinishedAt, Usage: msg.Usage, UsageSteps: msg.UsageSteps})
	}
	return append(messages, th.Messages...)
}
