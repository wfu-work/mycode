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
			rows, err := storage.LoadPrefix(ctx, path, id, h.Count)
			var messages []core.Message
			if err == nil {
				messages = make([]core.Message, 0, len(rows))
				for _, row := range rows {
					if ctx.Err() != nil {
						return
					}
					messages = append(messages, core.HydrateSavedMessage(row))
				}
			}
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
				a.prependHistory(th, messages)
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

func (a *App) prependHistory(th *Thread, prefix []core.Message) {
	seen := make(map[string]bool, len(prefix)+len(th.Messages))
	for _, m := range th.Messages {
		if m != nil {
			seen[m.ID] = true
		}
	}
	repaired := false
	old := a.restoreMessages(prefix, th.Provider, seen, &repaired)
	th.Messages = append(old, th.Messages...)
	th.history = nil
	// Rebase the persisted projection in the same queue as saves. Loading
	// history is not an edit, and UI projections can be lossy for e.g. tool
	// details. Never hide a tail changed while the read was outstanding.
	if writer := a.workspaceWriter; writer != nil && !repaired {
		id, snapshot, offset := th.ID, buildSavedMessages(th), len(old)
		a.enqueuePersist(func() {
			if baseline, ok := writer.saved[id]; ok && baseline == core.SavedMessagesFingerprint(snapshot[offset:]) {
				writer.saved[id] = core.SavedMessagesFingerprint(snapshot)
			}
		})
	}
	a.syncThreadTurn(th)
	if repaired {
		a.savePreferences()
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
