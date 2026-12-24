package mycodeui

import (
	"fmt"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func TestColdHistoryLRUEvictionAndRehydration(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}

	const (
		totalThreads = maxHotHistoryThreads + 4
		msgsPerTab   = 20
	)

	p := config.DefaultPreferences()
	p.StartupBehavior = 0
	var tabs []config.SavedTab
	for i := range totalThreads {
		id := fmt.Sprintf("th-%02d", i)
		th := config.SavedThread{
			ID:        id,
			Workspace: "quick",
			Provider:  "codex",
			Title:     id,
		}
		for m := 1; m <= msgsPerTab; m++ {
			msg := config.SavedMessage{
				ID:     fmt.Sprintf("%s-msg-%02d", id, m),
				IsUser: m%2 != 0,
				Text:   fmt.Sprintf("%s turn %d", id, m),
			}
			if m == 2 {
				msg.Usage = &config.SavedUsage{TotalTokens: 100 + i, InputTokens: 60, OutputTokens: 40 + i}
				msg.Tools = []config.SavedToolItem{{ID: fmt.Sprintf("%s-tool-2", id), Kind: "command", Detail: strings.Repeat("z", 7500)}}
			}
			th.Messages = append(th.Messages, msg)
		}
		p.Threads = append(p.Threads, th)
		tabs = append(tabs, config.SavedTab{ThreadID: id})
	}
	p.ChatLayout = &config.SavedPane{Tabs: tabs, ActiveTab: 0, Focused: true}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}

	loaded, err := storage.LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()
	a.ApplyPreferences(path, loaded)

	// Mark th-01 as running so we also verify active runs are never evicted.
	runningTh := a.threadByID("th-01")
	if runningTh == nil {
		t.Fatal("missing th-01")
	}

	pane := a.Panes[0]
	for i := range totalThreads {
		id := fmt.Sprintf("th-%02d", i)
		pane.ActiveTab = pane.threadTabIndex(id)
		a.focusPane(pane)
		if id == "th-01" {
			runningTh.Status = StatusRunning
		}
	}

	// Currently visible tab (last thread) must stay hydrated.
	lastID := fmt.Sprintf("th-%02d", totalThreads-1)
	if th := a.threadByID(lastID); th == nil || th.history != nil || len(th.Messages) != msgsPerTab {
		t.Fatalf("visible thread %s should stay hydrated, got history=%v msgs=%d", lastID, th.history, len(th.Messages))
	}

	// Oldest idle thread (th-00) should have been folded back into DeferredHistory.
	evicted := a.threadByID("th-00")
	if evicted == nil || evicted.history == nil || evicted.history.Count != msgsPerTab-coldHistoryTail || len(evicted.Messages) != coldHistoryTail {
		t.Fatalf("expected th-00 evicted to cold tail=%d, got history=%+v len=%d", coldHistoryTail, evicted.history, len(evicted.Messages))
	}

	// Usage summary from the evicted prefix must stay available for workspace totals.
	usage := usageMessages(evicted)
	if len(usage) != coldHistoryTail+1 || usage[0].Usage == nil || usage[0].Usage.TotalTokens != 100 {
		t.Fatalf("evicted thread lost prefix usage summary: len=%d first=%+v", len(usage), usage[0])
	}

	// Running thread (th-01) must NOT be evicted even though it is older than maxHotHistoryThreads.
	if runningTh.history != nil || len(runningTh.Messages) != msgsPerTab {
		t.Fatalf("running thread th-01 must not be evicted, got history=%v len=%d", runningTh.history, len(runningTh.Messages))
	}

	// Reopening the evicted thread must seamlessly restore all messages and
	// preserve imported tool details on subsequent saves.
	pane.ActiveTab = pane.threadTabIndex("th-00")
	a.focusPane(pane)
	if evicted.history != nil || len(evicted.Messages) != msgsPerTab {
		t.Fatalf("reopening th-00 failed to restore full history: history=%v len=%d", evicted.history, len(evicted.Messages))
	}
	a.SavePreferences()
	saved, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, st := range saved.Threads {
		if st.ID != "th-00" {
			continue
		}
		found = true
		if len(st.Messages) != msgsPerTab || len(st.Messages[1].Tools) != 1 || len(st.Messages[1].Tools[0].Detail) != 7500 {
			t.Fatalf("rehydrated save lost messages or tool detail: msgs=%d detailLen=%d", len(st.Messages), len(st.Messages[1].Tools[0].Detail))
		}
	}
	if !found {
		t.Fatal("th-00 missing after save")
	}
}

func TestPluginViewStateAndToolViewsBoundedLRU(t *testing.T) {
	a := NewApp()
	a.DisableLiveTerminal()
	defer a.Close()

	// Persistent slot view and open popover must remain protected during LRU eviction.
	slotKey := "topbar-right:p-slot:topbar.right.actions"
	_ = a.pluginViewState(slotKey, "p-slot", "slot:topbar.right.actions")
	a.pluginUI.popover = pluginPopoverState{Open: true, PluginID: "p-pop", ViewID: "popover:live"}
	popKey := "popover:p-pop:popover:live"
	_ = a.pluginViewState(popKey, "p-pop", "popover:live")

	for i := range maxPluginViews + 20 {
		key := fmt.Sprintf("inspector:p-%d:panel:th-%d", i, i)
		_ = a.pluginViewState(key, fmt.Sprintf("p-%d", i), "panel")
	}

	if got := len(a.pluginUI.views); got != maxPluginViews {
		t.Fatalf("expected pluginUI.views bounded to %d, got %d", maxPluginViews, got)
	}
	if a.pluginUI.views[slotKey] == nil {
		t.Fatal("persistent slot view was evicted")
	}
	if a.pluginUI.views[popKey] == nil {
		t.Fatal("open popover view was evicted")
	}
	if a.pluginUI.views["inspector:p-0:panel:th-0"] != nil {
		t.Fatal("oldest unprotected plugin view should have been evicted")
	}
	newestKey := fmt.Sprintf("inspector:p-%d:panel:th-%d", maxPluginViews+19, maxPluginViews+19)
	if a.pluginUI.views[newestKey] == nil {
		t.Fatal("newest plugin view should be retained")
	}

	// Tool render view cache must also stay strictly bounded by LRU.
	a.pluginUI.toolViews = make(map[string]*toolRenderEntry)
	for i := range maxPluginToolViews + 25 {
		a.pluginUI.toolViewClock++
		key := fmt.Sprintf("pane-1:tool-%d", i)
		a.pluginUI.toolViews[key] = &toolRenderEntry{
			fingerprint: key,
			lastUsed:    a.pluginUI.toolViewClock,
			loading:     ui.NewSignal(false),
			ready:       ui.NewSignal(true),
			rawMode:     ui.NewSignal(false),
		}
		a.trimPluginToolViews(key)
	}
	if got := len(a.pluginUI.toolViews); got != maxPluginToolViews {
		t.Fatalf("expected pluginUI.toolViews bounded to %d, got %d", maxPluginToolViews, got)
	}
	if a.pluginUI.toolViews["pane-1:tool-0"] != nil {
		t.Fatal("oldest tool view should have been evicted")
	}
	newestTool := fmt.Sprintf("pane-1:tool-%d", maxPluginToolViews+24)
	if a.pluginUI.toolViews[newestTool] == nil {
		t.Fatal("newest tool view should be retained")
	}

	// Thread cleanup should drop thread-scoped views and its tool render entries.
	th := &Thread{
		ID: fmt.Sprintf("th-%d", maxPluginViews+19),
		Messages: []*Message{{
			ID: "m-1",
			Tools: &ToolCallGroup{
				Items: []*ToolCallItem{{ID: fmt.Sprintf("tool-%d", maxPluginToolViews+24)}},
			},
		}},
	}
	a.cleanupThreadViewState(th)
	if a.pluginUI.views[newestKey] != nil {
		t.Fatal("cleanupThreadViewState did not evict thread-scoped plugin view")
	}
	if a.pluginUI.toolViews[newestTool] != nil {
		t.Fatal("cleanupThreadViewState did not evict thread tool render entry")
	}
}

func TestAppendTerminalLogsBounded(t *testing.T) {
	th := &Thread{ID: "th-logs"}
	for i := range maxTerminalLogs + 200 {
		th.appendTerminalLogs("", fmt.Sprintf("line-%d", i))
	}
	if len(th.TerminalLogs) != maxTerminalLogs {
		t.Fatalf("expected %d terminal logs, got %d", maxTerminalLogs, len(th.TerminalLogs))
	}
	if cap(th.TerminalLogs) != maxTerminalLogs {
		t.Fatalf("expected tight backing array cap=%d, got %d", maxTerminalLogs, cap(th.TerminalLogs))
	}
	if th.TerminalLogs[0] != "line-200" || th.TerminalLogs[maxTerminalLogs-1] != fmt.Sprintf("line-%d", maxTerminalLogs+199) {
		t.Fatalf("unexpected log window: first=%q last=%q", th.TerminalLogs[0], th.TerminalLogs[maxTerminalLogs-1])
	}
}
