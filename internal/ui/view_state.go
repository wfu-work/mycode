package mycodeui

import (
	"github.com/egoist/mygo/ui"
)

// threadViewState holds desktop-only UI view-model state (scroll states,
// targeted UI signals) kept outside the canonical domain Thread struct.
type threadViewState struct {
	diffScroll *ui.ScrollState
	goalRev    *ui.Signal[int]
}

// messageViewState holds desktop-only render caches for a chat message kept
// outside the canonical domain Message struct.
type messageViewState struct {
	mdDisplayIn        string
	mdDisplayWorktree  string
	mdDisplayStreaming bool
	mdDisplayOut       string
}

// uiViewStateStore is a lazy side-table owned by AppFrameState that stores
// UI-only view-model state keyed by domain Thread ID and Message ID.
type uiViewStateStore struct {
	threads  map[string]*threadViewState
	messages map[string]*messageViewState
}

func (s *uiViewStateStore) thread(threadID string) *threadViewState {
	if threadID == "" {
		return nil
	}
	if s.threads == nil {
		s.threads = make(map[string]*threadViewState)
	}
	vs := s.threads[threadID]
	if vs == nil {
		vs = &threadViewState{}
		s.threads[threadID] = vs
	}
	return vs
}

func (s *uiViewStateStore) message(msgID string) *messageViewState {
	if msgID == "" {
		return nil
	}
	if s.messages == nil {
		s.messages = make(map[string]*messageViewState)
	}
	vs := s.messages[msgID]
	if vs == nil {
		vs = &messageViewState{}
		s.messages[msgID] = vs
	}
	return vs
}

func (s *uiViewStateStore) deleteThread(th *Thread) {
	if th == nil {
		return
	}
	if th.ID != "" && s.threads != nil {
		delete(s.threads, th.ID)
	}
	if s.messages != nil {
		for _, m := range th.Messages {
			if m != nil && m.ID != "" {
				delete(s.messages, m.ID)
			}
		}
	}
}

func (s *uiViewStateStore) reset() {
	s.threads = nil
	s.messages = nil
}

// threadView returns the UI view-model side-table entry for th.
func (a *App) threadView(th *Thread) *threadViewState {
	if a == nil || th == nil || th.ID == "" {
		return nil
	}
	return a.viewState.thread(th.ID)
}

// messageView returns the UI render-cache side-table entry for m.
func (a *App) messageView(m *Message) *messageViewState {
	if a == nil || m == nil || m.ID == "" {
		return nil
	}
	return a.viewState.message(m.ID)
}

// threadDiffScroll returns the retained Diff file-list ScrollState for th.
func (a *App) threadDiffScroll(th *Thread) *ui.ScrollState {
	vs := a.threadView(th)
	if vs == nil {
		return ui.NewScrollState()
	}
	if vs.diffScroll == nil {
		vs.diffScroll = ui.NewScrollState()
	}
	return vs.diffScroll
}

// trackThreadGoalRev subscribes the current reactive scope to th's goal UI revision.
func (a *App) trackThreadGoalRev(th *Thread) {
	vs := a.threadView(th)
	if vs == nil {
		return
	}
	trackRev(&vs.goalRev)
}

// bumpThreadGoalRev invalidates reactive UI views watching th's goal banner.
func (a *App) bumpThreadGoalRev(th *Thread) {
	if a == nil || th == nil || th.ID == "" || a.viewState.threads == nil {
		return
	}
	if vs := a.viewState.threads[th.ID]; vs != nil {
		bumpSig(vs.goalRev)
	}
}

// formatMessageDisplayMarkdown formats markdown links for m using the message
// view-state side-table cache to avoid re-parsing unchanged text every frame.
func (a *App) formatMessageDisplayMarkdown(m *Message, raw, worktreePath string, streaming bool) string {
	vs := a.messageView(m)
	if vs == nil {
		return formatMarkdownLinks(raw, worktreePath, streaming)
	}
	if vs.mdDisplayIn == raw && vs.mdDisplayWorktree == worktreePath && vs.mdDisplayStreaming == streaming && (raw == "" || vs.mdDisplayOut != "") {
		return vs.mdDisplayOut
	}
	vs.mdDisplayIn = raw
	vs.mdDisplayWorktree = worktreePath
	vs.mdDisplayStreaming = streaming
	vs.mdDisplayOut = formatMarkdownLinks(raw, worktreePath, streaming)
	return vs.mdDisplayOut
}

// cleanupThreadViewState evicts th's thread and message view-state side-table entries.
func (a *App) cleanupThreadViewState(th *Thread) {
	if a == nil || th == nil {
		return
	}
	a.viewState.deleteThread(th)
}

// resetViewStates clears all thread and message view-state side-table entries.
func (a *App) resetViewStates() {
	if a == nil {
		return
	}
	a.viewState.reset()
}
