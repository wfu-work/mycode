package mycodeui

import (
	"context"
	"log"
	"slices"
	"time"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

const (
	// coldHistoryTail matches storage.startupTail so evicted inactive threads
	// retain the same compact live tail as startup lazy-loaded threads.
	coldHistoryTail = 8
	// maxHotHistoryThreads bounds how many non-visible recently visited threads
	// keep their full message history hydrated in memory at once.
	maxHotHistoryThreads = 6
)

func (a *App) touchThreadHistory(th *Thread) {
	if a == nil || th == nil {
		return
	}
	a.historyTouchSeq++
	th.historyTouchedSeq = a.historyTouchSeq
}

// Opening a cold tab fetches its immutable prefix off the frame thread. Keep
// the live tail and all of its view-state pointers, even if a run finishes,
// the queue changes or a user edits the tail during the read.
func (a *App) ensureVisibleHistories() {
	if a.closing.Load() {
		return
	}
	visible := make(map[string]bool, len(a.Panes))
	for _, pane := range a.Panes {
		tab := pane.currentTab()
		if tab == nil || tab.ThreadID == "" {
			continue
		}
		visible[tab.ThreadID] = true
		th := a.threadByID(tab.ThreadID)
		if th == nil {
			continue
		}
		a.touchThreadHistory(th)
		if th.history == nil || th.historyLoading || time.Now().Before(th.historyRetryAfter) {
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
	a.evictColdHistories(visible)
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
	a.touchThreadHistory(th)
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

// evictColdHistories folds inactive, fully persisted threads beyond the recent
// hot LRU budget back into DeferredHistory so long-running sessions do not
// accumulate every previously opened conversation's full transcript in RAM.
func (a *App) evictColdHistories(visible map[string]bool) {
	if a == nil || a.PrefsPath == "" || a.workspaceWriter == nil || a.workspaceWriter.Path() != a.PrefsPath {
		return
	}
	var candidates []*Thread
	for _, th := range a.Threads {
		if th == nil || th.IsDemo || visible[th.ID] || th.history != nil || th.historyLoading {
			continue
		}
		if len(th.Messages) <= coldHistoryTail {
			continue
		}
		candidates = append(candidates, th)
	}
	if len(candidates) <= maxHotHistoryThreads {
		return
	}
	slices.SortFunc(candidates, func(x, y *Thread) int {
		if x.historyTouchedSeq != y.historyTouchedSeq {
			if x.historyTouchedSeq > y.historyTouchedSeq {
				return -1
			}
			return 1
		}
		if !x.LastActiveAt.Equal(y.LastActiveAt) {
			if x.LastActiveAt.After(y.LastActiveAt) {
				return -1
			}
			return 1
		}
		return 0
	})
	for _, th := range candidates[maxHotHistoryThreads:] {
		if a.canEvictThreadHistory(th) {
			a.evictThreadHistory(th)
		}
	}
}

func (a *App) canEvictThreadHistory(th *Thread) bool {
	if th == nil || th.IsDemo || th.history != nil || th.historyLoading {
		return false
	}
	evictCount := len(th.Messages) - coldHistoryTail
	if evictCount <= 0 {
		return false
	}
	if th.Status != StatusReady || th.RunHandle != nil || th.runningMessage != nil || th.background != nil {
		return false
	}
	if th.WorktreeCreating || len(th.Queue) > 0 || len(th.tasks) > 0 {
		return false
	}
	if a.handoff != nil && a.handoff.src == th {
		return false
	}
	if len(th.dirtyRows) > 0 || th.savePrefix < evictCount {
		return false
	}
	if !a.workspaceWriter.canEvictPrefix(th.ID, len(th.Messages)) {
		return false
	}
	for _, m := range th.Messages[:evictCount] {
		if m == nil || m.ThinkingLive || m.reconciling || m.workflow != nil {
			return false
		}
		if a.viewState.mounted != nil {
			if _, mounted := a.viewState.mounted[m]; mounted {
				return false
			}
		}
		if a.sig.streamMessages != nil {
			if _, streaming := a.sig.streamMessages[m]; streaming {
				return false
			}
		}
		if m.Questions != nil && !m.Questions.Submitted {
			return false
		}
		if len(m.LiveQuestions) > 0 {
			return false
		}
		for _, ap := range m.Approvals {
			if ap != nil && ap.State == ApprovalPending {
				return false
			}
		}
	}
	return true
}

func (a *App) evictThreadHistory(th *Thread) {
	evictCount := len(th.Messages) - coldHistoryTail
	if evictCount <= 0 {
		return
	}
	prefix := th.Messages[:evictCount]
	var usage []config.SavedMessageUsage
	for _, m := range prefix {
		if m.Usage != nil || len(m.UsageSteps) > 0 {
			row := projectSavedRow(th, m)
			usage = append(usage, config.SavedMessageUsage{
				ID:         row.ID,
				StartedAt:  row.StartedAt,
				FinishedAt: row.FinishedAt,
				Usage:      row.Usage,
				UsageSteps: row.UsageSteps,
			})
		}
		if m.ID != "" {
			a.viewState.dropMessage(m.ID)
		}
		m.textSig, m.doneSig, m.activityRev = nil, nil, nil
	}
	th.history = &config.DeferredHistory{
		Count: evictCount,
		Usage: usage,
	}
	th.Messages = slices.Clone(th.Messages[evictCount:])
	th.savePrefix = max(0, th.savePrefix-evictCount)
	if writer := a.workspaceWriter; writer != nil {
		id := th.ID
		a.enqueuePersist(func() { writer.trimImport(id, evictCount) })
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
